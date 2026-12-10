package task

import (
	"bytes"
	"encoding/gob"
	"errors"
	"io"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the secrets rotation schedule.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrSecretQuota     = errors.New("secret quota exhausted")
	ErrOwnerQuota      = errors.New("owner quota exhausted")
	ErrMaterialBudget  = errors.New("material budget exhausted")
	ErrSecretMissing   = errors.New("secret not tracked")
	ErrOwnerMissing    = errors.New("owner not tracked")
	ErrVersionConflict = errors.New("secret version conflict")
	ErrSecretRevoked   = errors.New("secret is revoked")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// Lifecycle states of one secret.
const (
	StatusActive  = "active"
	StatusRevoked = "revoked"
)

const snapshotMagic = "gsb-secrets-rotation-schedule-v1"

// Config bounds one secrets rotation schedule instance.
type Config struct {
	MaxSecrets     int
	MaxOwners      int
	MaxSecretBytes int
	BatchLimit     int
	RetainRevoked  int
	ByteBudget     int
}

// Stats counts the activity of one secrets rotation schedule instance.
type Stats struct {
	Secrets    int
	Registered int
	Rotated    int
	Revoked    int
	Purged     int
	Restored   int
	Batches    int
	Owners     int
	Bytes      int
	Generation uint64
}

// SecretInput is one secret registered for periodic rotation.
type SecretInput struct {
	Owner    string
	Material []byte
	Interval uint64
}

// Registration is the disposition of one registered secret.
type Registration struct {
	SecretID string
	Owner    string
	Version  int
	Due      uint64
	Status   string
	Secrets  int
	Owners   int
	Bytes    int
}

// BatchResult summarises one batch registration.
type BatchResult struct {
	Submitted     int
	Created       int
	Rejected      int
	Secrets       int
	Registrations []Registration
}

// Rotation is the outcome of one rotation request.
type Rotation struct {
	SecretID     string
	Owner        string
	PriorVersion int
	Version      int
	Due          uint64
	Status       string
	Rotated      bool
	Bytes        int
}

// Revocation is the outcome of one revoke request.
type Revocation struct {
	SecretID string
	Owner    string
	Status   string
	Revoked  bool
	Version  int
	Bytes    int
}

// Secret is the externally visible shape of one scheduled secret.
type Secret struct {
	ID        string
	Owner     string
	Version   int
	Status    string
	Due       uint64
	Rotations int
	Bytes     int
}

// OwnerBucket is the visible aggregate of one owner group in the schedule.
type OwnerBucket struct {
	Owner   string
	Secrets int
	Active  int
	Revoked int
	Bytes   int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Owners  int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Secrets    int
	Owners     int
	Bytes      int
}

type secretRecord struct {
	id        string
	owner     string
	status    string
	version   int
	due       uint64
	interval  uint64
	rotations int
	bytes     int
	seq       uint64
	dueOrder  uint64
	revokedAt uint64
	material  []byte

	ownerBucket *ownerBucket
	ownerPrev   *secretRecord
	ownerNext   *secretRecord

	dueBucket *dueBucket
	duePrev   *secretRecord
	dueNext   *secretRecord

	revokedPrev *secretRecord
	revokedNext *secretRecord
}

type ownerBucket struct {
	owner   string
	secrets int
	active  int
	revoked int
	bytes   int
	head    *secretRecord
	tail    *secretRecord
}

// dueBucket is both a bucket for one due generation and a node in a treap
// ordered by due generation. The treap keeps ordered queries and next-due
// lookup logarithmic without keeping a second copy of every secret.
type dueBucket struct {
	due       uint64
	count     int
	head      *secretRecord
	tail      *secretRecord
	priority  uint64
	left      *dueBucket
	right     *dueBucket
	parent    *dueBucket
	aggregate int
}

type scheduleState struct {
	cfg        Config
	generation uint64
	seq        uint64
	dueSeq     uint64
	revokeSeq  uint64

	secrets map[string]*secretRecord
	byOwner map[string]*ownerBucket
	dueRoot *dueBucket
	dueBy   map[uint64]*dueBucket

	bytes        int
	activeCount  int
	revokedCount int

	revokedHead *secretRecord
	revokedTail *secretRecord

	registered int
	rotated    int
	revoked    int
	purged     int
	restored   int
	batches    int

	mark   Watermark
	marked bool
}

// SecretsRotationSchedule keeps scheduled secrets, the expiry index that
// orders them by due generation and one shared material budget.
type SecretsRotationSchedule struct {
	mu    sync.Mutex
	state scheduleState
}

// NewSecretsRotationSchedule builds an empty schedule with the given bounds.
func NewSecretsRotationSchedule(cfg Config) *SecretsRotationSchedule {
	return &SecretsRotationSchedule{
		state: scheduleState{
			cfg:        cfg,
			generation: 1,
			secrets:    make(map[string]*secretRecord),
			byOwner:    make(map[string]*ownerBucket),
			dueBy:      make(map[uint64]*dueBucket),
		},
	}
}

// Config returns the bounds the instance was built with.
func (s *SecretsRotationSchedule) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.cfg
}

// Configure replaces the bounds after validating them.
func (s *SecretsRotationSchedule) Configure(cfg Config) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.state.secrets) > cfg.MaxSecrets {
		return ErrSecretQuota
	}
	if len(s.state.byOwner) > cfg.MaxOwners {
		return ErrOwnerQuota
	}
	if s.state.bytes > cfg.ByteBudget {
		return ErrMaterialBudget
	}
	for _, rec := range s.state.secrets {
		if rec.bytes > cfg.MaxSecretBytes {
			return ErrInvalidInput
		}
	}
	s.state.cfg = cfg
	return nil
}

// Register schedules one new secret for rotation.
func (s *SecretsRotationSchedule) Register(in SecretInput) (Registration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.validateSecretInputLocked(in); err != nil {
		return Registration{}, err
	}
	if len(s.state.secrets) >= s.state.cfg.MaxSecrets {
		return Registration{}, ErrSecretQuota
	}
	if _, exists := s.state.byOwner[in.Owner]; !exists && len(s.state.byOwner) >= s.state.cfg.MaxOwners {
		return Registration{}, ErrOwnerQuota
	}
	if s.state.bytes+len(in.Material) > s.state.cfg.ByteBudget {
		return Registration{}, ErrMaterialBudget
	}

	rec := s.newRecordLocked(in)
	s.addRecordLocked(rec)
	s.state.registered++
	return s.registrationLocked(rec), nil
}

// RegisterBatch schedules a run of new secrets in one call.
func (s *SecretsRotationSchedule) RegisterBatch(items []SecretInput) (BatchResult, error) {
	if len(items) == 0 {
		return BatchResult{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(items) > s.state.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	totalBytes := int64(0)
	newOwners := make(map[string]struct{}, len(items))
	for _, in := range items {
		if err := s.validateSecretInputLocked(in); err != nil {
			return BatchResult{Submitted: len(items), Rejected: len(items)}, err
		}
		totalBytes += int64(len(in.Material))
		if _, exists := s.state.byOwner[in.Owner]; !exists {
			newOwners[in.Owner] = struct{}{}
		}
	}

	if len(s.state.secrets)+len(items) > s.state.cfg.MaxSecrets {
		return BatchResult{Submitted: len(items), Rejected: len(items)}, ErrSecretQuota
	}
	if len(s.state.byOwner)+len(newOwners) > s.state.cfg.MaxOwners {
		return BatchResult{Submitted: len(items), Rejected: len(items)}, ErrOwnerQuota
	}
	if int64(s.state.bytes)+totalBytes > int64(s.state.cfg.ByteBudget) {
		return BatchResult{Submitted: len(items), Rejected: len(items)}, ErrMaterialBudget
	}

	result := BatchResult{
		Submitted:     len(items),
		Created:       len(items),
		Registrations: make([]Registration, 0, len(items)),
	}
	for _, in := range items {
		rec := s.newRecordLocked(in)
		s.addRecordLocked(rec)
		result.Registrations = append(result.Registrations, s.registrationLocked(rec))
	}
	s.state.registered += len(items)
	s.state.batches++
	result.Secrets = len(s.state.secrets)
	return result, nil
}

// Rotate replaces the material of one secret if the expected version still
// matches.
func (s *SecretsRotationSchedule) Rotate(secretID string, expectedVersion int, material []byte) (Rotation, error) {
	if secretID == "" || expectedVersion <= 0 || len(material) == 0 {
		return Rotation{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.state.secrets[secretID]
	if !ok {
		return Rotation{}, ErrSecretMissing
	}
	if rec.status == StatusRevoked {
		return Rotation{}, ErrSecretRevoked
	}
	if rec.version != expectedVersion {
		return Rotation{}, ErrVersionConflict
	}
	if len(material) > s.state.cfg.MaxSecretBytes {
		return Rotation{}, ErrInvalidInput
	}
	if s.state.generation > ^uint64(0)-rec.interval {
		return Rotation{}, ErrInvalidInput
	}
	newDue := s.state.generation + rec.interval
	newBytes := len(material)
	if s.state.bytes-rec.bytes+newBytes > s.state.cfg.ByteBudget {
		return Rotation{}, ErrMaterialBudget
	}

	oldBytes := rec.bytes
	oldDue := rec.due
	rec.material = cloneBytes(material)
	rec.bytes = newBytes
	rec.version++
	rec.rotations++
	rec.due = newDue
	s.state.bytes += newBytes - oldBytes
	rec.ownerBucket.bytes += newBytes - oldBytes

	if oldDue != newDue {
		s.removeDueMemberLocked(rec)
		s.state.addDueMemberLocked(rec, true)
	}
	s.state.rotated++

	return Rotation{
		SecretID:     rec.id,
		Owner:        rec.owner,
		PriorVersion: expectedVersion,
		Version:      rec.version,
		Due:          rec.due,
		Status:       rec.status,
		Rotated:      true,
		Bytes:        rec.bytes,
	}, nil
}

// Revoke marks one active secret as revoked.
func (s *SecretsRotationSchedule) Revoke(secretID string) (Revocation, error) {
	if secretID == "" {
		return Revocation{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.state.secrets[secretID]
	if !ok {
		return Revocation{}, ErrSecretMissing
	}
	if rec.status == StatusRevoked {
		return Revocation{}, ErrSecretRevoked
	}

	s.removeDueMemberLocked(rec)
	rec.status = StatusRevoked
	rec.ownerBucket.active--
	rec.ownerBucket.revoked++
	s.state.activeCount--
	s.state.revokedCount++
	s.state.revokeSeq++
	rec.revokedAt = s.state.revokeSeq
	rec.revokedPrev = s.state.revokedTail
	rec.revokedNext = nil
	if s.state.revokedTail == nil {
		s.state.revokedHead = rec
	} else {
		s.state.revokedTail.revokedNext = rec
	}
	s.state.revokedTail = rec
	s.state.revoked++

	return Revocation{
		SecretID: rec.id,
		Owner:    rec.owner,
		Status:   rec.status,
		Revoked:  true,
		Version:  rec.version,
		Bytes:    rec.bytes,
	}, nil
}

// PurgeRevoked drops the oldest revoked secrets beyond the retention count.
func (s *SecretsRotationSchedule) PurgeRevoked(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	drop := s.state.revokedCount - keep
	if drop <= 0 {
		return PurgeResult{}, nil
	}

	result := PurgeResult{}
	for i := 0; i < drop; i++ {
		rec := s.state.revokedHead
		if rec == nil {
			break
		}
		result.Dropped++
		result.Bytes += rec.bytes
		if s.dropRecordLocked(rec) {
			result.Owners++
		}
	}
	s.state.purged += result.Dropped
	return result, nil
}

// DropOwner drops every secret scheduled for one owner.
func (s *SecretsRotationSchedule) DropOwner(owner string) (PurgeResult, error) {
	if owner == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	bucket, ok := s.state.byOwner[owner]
	if !ok {
		return PurgeResult{}, ErrOwnerMissing
	}

	result := PurgeResult{Owners: 1}
	for rec := bucket.head; rec != nil; {
		next := rec.ownerNext
		result.Dropped++
		result.Bytes += rec.bytes
		s.dropRecordLocked(rec)
		rec = next
	}
	s.state.purged += result.Dropped
	return result, nil
}

// Secret reports one scheduled secret by identifier.
func (s *SecretsRotationSchedule) Secret(secretID string) (Secret, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.state.secrets[secretID]
	if !ok {
		return Secret{}, false
	}
	return toSecret(rec), true
}

// SecretIDs reports the scheduled secret identifiers in lexical order.
func (s *SecretsRotationSchedule) SecretIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := make([]string, 0, len(s.state.secrets))
	for id := range s.state.secrets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// OwnerBucket reports the schedule aggregate of one owner.
func (s *SecretsRotationSchedule) OwnerBucket(owner string) (OwnerBucket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket, ok := s.state.byOwner[owner]
	if !ok {
		return OwnerBucket{}, false
	}
	return OwnerBucket{
		Owner:   bucket.owner,
		Secrets: bucket.secrets,
		Active:  bucket.active,
		Revoked: bucket.revoked,
		Bytes:   bucket.bytes,
	}, true
}

// Owners reports the owner names present in the schedule in lexical order.
func (s *SecretsRotationSchedule) Owners() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	owners := make([]string, 0, len(s.state.byOwner))
	for owner := range s.state.byOwner {
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	return owners
}

// OwnerSecretIDs reports the secret identifiers filed under one owner,
// ordered by registration sequence.
func (s *SecretsRotationSchedule) OwnerSecretIDs(owner string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket, ok := s.state.byOwner[owner]
	if !ok {
		return nil
	}
	ids := make([]string, 0, bucket.secrets)
	for rec := bucket.head; rec != nil; rec = rec.ownerNext {
		ids = append(ids, rec.id)
	}
	return ids
}

// ActiveCount reports how many scheduled secrets are active.
func (s *SecretsRotationSchedule) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.activeCount
}

// RevokedCount reports how many scheduled secrets are revoked.
func (s *SecretsRotationSchedule) RevokedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.revokedCount
}

// DueCount reports how many active secrets are due by one generation.
func (s *SecretsRotationSchedule) DueCount(at uint64) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.state.activeCount == 0 {
		return 0
	}
	if max := rightmostDue(s.state.dueRoot); max != nil && at >= max.due {
		return s.state.activeCount
	}
	if min := leftmostDue(s.state.dueRoot); min != nil && at < min.due {
		return 0
	}
	return dueCountLE(s.state.dueRoot, at)
}

// DueSecrets reports the active secret identifiers due by one generation,
// ordered by due generation.
func (s *SecretsRotationSchedule) DueSecrets(at uint64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]string, 0)
	appendDueSecrets(s.state.dueRoot, at, &out)
	return out
}

// NextDue reports the active secret with the earliest due generation.
func (s *SecretsRotationSchedule) NextDue() (Secret, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := leftmostDue(s.state.dueRoot)
	if bucket == nil || bucket.head == nil {
		return Secret{}, false
	}
	return toSecret(bucket.head), true
}

// Bytes reports the retained material bytes of the instance.
func (s *SecretsRotationSchedule) Bytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.bytes
}

// Budget reports the current material byte budget.
func (s *SecretsRotationSchedule) Budget() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.cfg.ByteBudget
}

// SetBudget replaces the material byte budget after validating it.
func (s *SecretsRotationSchedule) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.bytes > bytes {
		return ErrMaterialBudget
	}
	s.state.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the revoked secret retention count after validating
// it.
func (s *SecretsRotationSchedule) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.cfg.RetainRevoked = keep
	return nil
}

// Checkpoint advances the schedule generation and returns the new marker.
func (s *SecretsRotationSchedule) Checkpoint() (Watermark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.state.generation == ^uint64(0) {
		return Watermark{}, ErrInvalidInput
	}
	s.state.generation++
	s.state.mark = Watermark{
		Generation: s.state.generation,
		Secrets:    len(s.state.secrets),
		Owners:     len(s.state.byOwner),
		Bytes:      s.state.bytes,
	}
	s.state.marked = true
	return s.state.mark, nil
}

// Watermark reports the current checkpoint marker.
func (s *SecretsRotationSchedule) Watermark() (Watermark, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.mark, s.state.marked
}

// Generation reports the current schedule generation.
func (s *SecretsRotationSchedule) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.generation
}

// Stats reports the counters of the instance.
func (s *SecretsRotationSchedule) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statsLocked()
}

func (s *SecretsRotationSchedule) statsLocked() Stats {
	return Stats{
		Secrets:    len(s.state.secrets),
		Registered: s.state.registered,
		Rotated:    s.state.rotated,
		Revoked:    s.state.revoked,
		Purged:     s.state.purged,
		Restored:   s.state.restored,
		Batches:    s.state.batches,
		Owners:     len(s.state.byOwner),
		Bytes:      s.state.bytes,
		Generation: s.state.generation,
	}
}

// Snapshot exports an opaque copy of the whole instance.
func (s *SecretsRotationSchedule) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload := snapshotPayload{
		Magic:      snapshotMagic,
		Config:     s.state.cfg,
		Generation: s.state.generation,
		Seq:        s.state.seq,
		DueSeq:     s.state.dueSeq,
		RevokeSeq:  s.state.revokeSeq,
		Stats:      s.statsLocked(),
		Mark:       s.state.mark,
		Marked:     s.state.marked,
		Secrets:    make([]snapshotSecret, 0, len(s.state.secrets)),
	}
	for _, rec := range s.state.secrets {
		payload.Secrets = append(payload.Secrets, snapshotSecret{
			ID:        rec.id,
			Owner:     rec.owner,
			Status:    rec.status,
			Version:   rec.version,
			Due:       rec.due,
			Interval:  rec.interval,
			Rotations: rec.rotations,
			Bytes:     rec.bytes,
			Seq:       rec.seq,
			DueOrder:  rec.dueOrder,
			RevokedAt: rec.revokedAt,
			Material:  cloneBytes(rec.material),
		})
	}
	sort.Slice(payload.Secrets, func(i, j int) bool {
		return payload.Secrets[i].Seq < payload.Secrets[j].Seq
	})

	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(payload); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Restore replaces the instance state with a snapshot.
func (s *SecretsRotationSchedule) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrCorruptSnapshot
	}
	next, err := rebuildState(payload)
	if err != nil {
		return ErrCorruptSnapshot
	}
	next.restored++

	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = next
	return nil
}

type snapshotPayload struct {
	Magic      string
	Config     Config
	Generation uint64
	Seq        uint64
	DueSeq     uint64
	RevokeSeq  uint64
	Stats      Stats
	Mark       Watermark
	Marked     bool
	Secrets    []snapshotSecret
}

type snapshotSecret struct {
	ID        string
	Owner     string
	Status    string
	Version   int
	Due       uint64
	Interval  uint64
	Rotations int
	Bytes     int
	Seq       uint64
	DueOrder  uint64
	RevokedAt uint64
	Material  []byte
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	decoder := gob.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&payload); err != nil {
		return snapshotPayload{}, err
	}
	var extra struct{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return snapshotPayload{}, ErrCorruptSnapshot
	}
	if payload.Magic != snapshotMagic {
		return snapshotPayload{}, ErrCorruptSnapshot
	}
	return payload, nil
}

func rebuildState(payload snapshotPayload) (scheduleState, error) {
	if err := validateConfig(payload.Config); err != nil {
		return scheduleState{}, err
	}
	if payload.Generation == 0 || payload.Stats.Generation != payload.Generation {
		return scheduleState{}, ErrCorruptSnapshot
	}
	if !validStats(payload.Stats) {
		return scheduleState{}, ErrCorruptSnapshot
	}

	st := scheduleState{
		cfg:        payload.Config,
		generation: payload.Generation,
		seq:        payload.Seq,
		dueSeq:     payload.DueSeq,
		revokeSeq:  payload.RevokeSeq,
		secrets:    make(map[string]*secretRecord, len(payload.Secrets)),
		byOwner:    make(map[string]*ownerBucket),
		dueBy:      make(map[uint64]*dueBucket),
		registered: payload.Stats.Registered,
		rotated:    payload.Stats.Rotated,
		revoked:    payload.Stats.Revoked,
		purged:     payload.Stats.Purged,
		restored:   payload.Stats.Restored,
		batches:    payload.Stats.Batches,
		mark:       payload.Mark,
		marked:     payload.Marked,
	}
	if st.marked {
		if st.mark.Generation == 0 || st.mark.Generation > st.generation ||
			st.mark.Secrets < 0 || st.mark.Owners < 0 || st.mark.Bytes < 0 {
			return scheduleState{}, ErrCorruptSnapshot
		}
	}

	records := make([]*secretRecord, 0, len(payload.Secrets))
	ids := make(map[string]struct{}, len(payload.Secrets))
	seqs := make(map[uint64]struct{}, len(payload.Secrets))
	activeOrders := make(map[uint64]struct{})
	revokedOrders := make(map[uint64]struct{})

	for _, snap := range payload.Secrets {
		if snap.ID == "" || snap.Owner == "" || snap.Seq == 0 ||
			snap.Version < 1 || snap.Rotations < 0 || snap.Interval == 0 ||
			snap.Bytes <= 0 || snap.Bytes > st.cfg.MaxSecretBytes ||
			len(snap.Material) != snap.Bytes ||
			snap.Version != snap.Rotations+1 {
			return scheduleState{}, ErrCorruptSnapshot
		}
		if snap.Status != StatusActive && snap.Status != StatusRevoked {
			return scheduleState{}, ErrCorruptSnapshot
		}
		if _, exists := ids[snap.ID]; exists {
			return scheduleState{}, ErrCorruptSnapshot
		}
		if _, exists := seqs[snap.Seq]; exists {
			return scheduleState{}, ErrCorruptSnapshot
		}
		ids[snap.ID] = struct{}{}
		seqs[snap.Seq] = struct{}{}

		if snap.Status == StatusActive {
			if snap.DueOrder == 0 {
				return scheduleState{}, ErrCorruptSnapshot
			}
			if _, exists := activeOrders[snap.DueOrder]; exists {
				return scheduleState{}, ErrCorruptSnapshot
			}
			activeOrders[snap.DueOrder] = struct{}{}
			st.activeCount++
		} else {
			if snap.RevokedAt == 0 {
				return scheduleState{}, ErrCorruptSnapshot
			}
			if _, exists := revokedOrders[snap.RevokedAt]; exists {
				return scheduleState{}, ErrCorruptSnapshot
			}
			revokedOrders[snap.RevokedAt] = struct{}{}
			st.revokedCount++
		}

		rec := &secretRecord{
			id:        snap.ID,
			owner:     snap.Owner,
			status:    snap.Status,
			version:   snap.Version,
			due:       snap.Due,
			interval:  snap.Interval,
			rotations: snap.Rotations,
			bytes:     snap.Bytes,
			seq:       snap.Seq,
			dueOrder:  snap.DueOrder,
			revokedAt: snap.RevokedAt,
			material:  cloneBytes(snap.Material),
		}
		st.secrets[rec.id] = rec
		st.bytes += rec.bytes
		records = append(records, rec)
	}

	if len(st.secrets) > st.cfg.MaxSecrets || st.bytes > st.cfg.ByteBudget {
		return scheduleState{}, ErrCorruptSnapshot
	}
	if st.seq < maxSeq(records) || st.dueSeq < maxDueOrder(records) ||
		st.revokeSeq < maxRevokedAt(records) {
		return scheduleState{}, ErrCorruptSnapshot
	}

	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })
	for _, rec := range records {
		bucket := st.byOwner[rec.owner]
		if bucket == nil {
			bucket = &ownerBucket{owner: rec.owner}
			st.byOwner[rec.owner] = bucket
		}
		rec.owner = bucket.owner
		rec.ownerBucket = bucket
		rec.ownerPrev = bucket.tail
		rec.ownerNext = nil
		if bucket.tail == nil {
			bucket.head = rec
		} else {
			bucket.tail.ownerNext = rec
		}
		bucket.tail = rec
		bucket.secrets++
		bucket.bytes += rec.bytes
		if rec.status == StatusActive {
			bucket.active++
		} else {
			bucket.revoked++
		}
	}
	if len(st.byOwner) > st.cfg.MaxOwners {
		return scheduleState{}, ErrCorruptSnapshot
	}

	active := make([]*secretRecord, 0, st.activeCount)
	revoked := make([]*secretRecord, 0, st.revokedCount)
	for _, rec := range records {
		if rec.status == StatusActive {
			active = append(active, rec)
		} else {
			revoked = append(revoked, rec)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].dueOrder < active[j].dueOrder })
	for _, rec := range active {
		st.addDueMemberLocked(rec, false)
	}
	sort.Slice(revoked, func(i, j int) bool { return revoked[i].revokedAt < revoked[j].revokedAt })
	for _, rec := range revoked {
		rec.revokedPrev = st.revokedTail
		rec.revokedNext = nil
		if st.revokedTail == nil {
			st.revokedHead = rec
		} else {
			st.revokedTail.revokedNext = rec
		}
		st.revokedTail = rec
	}

	if payload.Stats.Secrets != len(st.secrets) ||
		payload.Stats.Owners != len(st.byOwner) ||
		payload.Stats.Bytes != st.bytes {
		return scheduleState{}, ErrCorruptSnapshot
	}
	return st, nil
}

func validStats(stats Stats) bool {
	return stats.Secrets >= 0 && stats.Registered >= 0 && stats.Rotated >= 0 &&
		stats.Revoked >= 0 && stats.Purged >= 0 && stats.Restored >= 0 &&
		stats.Batches >= 0 && stats.Owners >= 0 && stats.Bytes >= 0
}

func maxSeq(records []*secretRecord) uint64 {
	var max uint64
	for _, rec := range records {
		if rec.seq > max {
			max = rec.seq
		}
	}
	return max
}

func maxDueOrder(records []*secretRecord) uint64 {
	var max uint64
	for _, rec := range records {
		if rec.status == StatusActive && rec.dueOrder > max {
			max = rec.dueOrder
		}
	}
	return max
}

func maxRevokedAt(records []*secretRecord) uint64 {
	var max uint64
	for _, rec := range records {
		if rec.status == StatusRevoked && rec.revokedAt > max {
			max = rec.revokedAt
		}
	}
	return max
}

func validateConfig(cfg Config) error {
	if cfg.MaxSecrets <= 0 || cfg.MaxOwners <= 0 || cfg.MaxSecretBytes <= 0 ||
		cfg.BatchLimit <= 0 || cfg.RetainRevoked <= 0 || cfg.ByteBudget <= 0 {
		return ErrInvalidInput
	}
	return nil
}

func (s *SecretsRotationSchedule) validateSecretInputLocked(in SecretInput) error {
	if in.Owner == "" || len(in.Material) == 0 || in.Interval == 0 {
		return ErrInvalidInput
	}
	if len(in.Material) > s.state.cfg.MaxSecretBytes {
		return ErrInvalidInput
	}
	if s.state.generation > ^uint64(0)-in.Interval {
		return ErrInvalidInput
	}
	return nil
}

func (s *SecretsRotationSchedule) newRecordLocked(in SecretInput) *secretRecord {
	var id string
	for {
		s.state.seq++
		id = secretIDFor(s.state.seq)
		if _, exists := s.state.secrets[id]; !exists {
			break
		}
	}
	return &secretRecord{
		id:       id,
		owner:    in.Owner,
		status:   StatusActive,
		version:  1,
		due:      s.state.generation + in.Interval,
		interval: in.Interval,
		bytes:    len(in.Material),
		seq:      s.state.seq,
		material: cloneBytes(in.Material),
	}
}

func (s *SecretsRotationSchedule) addRecordLocked(rec *secretRecord) {
	s.state.secrets[rec.id] = rec

	bucket := s.state.byOwner[rec.owner]
	if bucket == nil {
		bucket = &ownerBucket{owner: rec.owner}
		s.state.byOwner[rec.owner] = bucket
	}
	rec.owner = bucket.owner
	rec.ownerBucket = bucket
	rec.ownerPrev = bucket.tail
	rec.ownerNext = nil
	if bucket.tail == nil {
		bucket.head = rec
	} else {
		bucket.tail.ownerNext = rec
	}
	bucket.tail = rec
	bucket.secrets++
	bucket.active++
	bucket.bytes += rec.bytes

	s.state.addDueMemberLocked(rec, true)
	s.state.bytes += rec.bytes
	s.state.activeCount++
}

func (st *scheduleState) addDueMemberLocked(rec *secretRecord, assignOrder bool) {
	if assignOrder {
		st.dueSeq++
		rec.dueOrder = st.dueSeq
	}

	bucket := st.dueBy[rec.due]
	if bucket == nil {
		bucket = &dueBucket{
			due:      rec.due,
			count:    1,
			priority: priorityFor(rec.due),
		}
		bucket.head = rec
		bucket.tail = rec
		rec.dueBucket = bucket
		rec.duePrev = nil
		rec.dueNext = nil
		st.dueBy[rec.due] = bucket
		st.dueRoot = insertDue(st.dueRoot, bucket)
		return
	}

	rec.dueBucket = bucket
	rec.duePrev = bucket.tail
	rec.dueNext = nil
	if bucket.tail == nil {
		bucket.head = rec
	} else {
		bucket.tail.dueNext = rec
	}
	bucket.tail = rec
	bucket.count++
	recalcDueUp(bucket)
}

func (s *SecretsRotationSchedule) removeDueMemberLocked(rec *secretRecord) {
	bucket := rec.dueBucket
	if bucket == nil {
		return
	}
	if rec.duePrev == nil {
		bucket.head = rec.dueNext
	} else {
		rec.duePrev.dueNext = rec.dueNext
	}
	if rec.dueNext == nil {
		bucket.tail = rec.duePrev
	} else {
		rec.dueNext.duePrev = rec.duePrev
	}
	rec.dueBucket = nil
	rec.duePrev = nil
	rec.dueNext = nil
	bucket.count--
	if bucket.count == 0 {
		delete(s.state.dueBy, bucket.due)
		s.state.dueRoot = removeDue(s.state.dueRoot, bucket)
		return
	}
	recalcDueUp(bucket)
}

func (s *SecretsRotationSchedule) dropRecordLocked(rec *secretRecord) bool {
	delete(s.state.secrets, rec.id)

	bucket := rec.ownerBucket
	if rec.ownerPrev == nil {
		bucket.head = rec.ownerNext
	} else {
		rec.ownerPrev.ownerNext = rec.ownerNext
	}
	if rec.ownerNext == nil {
		bucket.tail = rec.ownerPrev
	} else {
		rec.ownerNext.ownerPrev = rec.ownerPrev
	}
	bucket.secrets--
	bucket.bytes -= rec.bytes
	if rec.status == StatusActive {
		bucket.active--
		s.removeDueMemberLocked(rec)
		s.state.activeCount--
	} else {
		bucket.revoked--
		if rec.revokedPrev == nil {
			s.state.revokedHead = rec.revokedNext
		} else {
			rec.revokedPrev.revokedNext = rec.revokedNext
		}
		if rec.revokedNext == nil {
			s.state.revokedTail = rec.revokedPrev
		} else {
			rec.revokedNext.revokedPrev = rec.revokedPrev
		}
		s.state.revokedCount--
	}

	rec.ownerBucket = nil
	rec.ownerPrev = nil
	rec.ownerNext = nil
	rec.revokedPrev = nil
	rec.revokedNext = nil
	s.state.bytes -= rec.bytes

	ownerRemoved := false
	if bucket.secrets == 0 {
		delete(s.state.byOwner, bucket.owner)
		ownerRemoved = true
	}
	return ownerRemoved
}

func (s *SecretsRotationSchedule) registrationLocked(rec *secretRecord) Registration {
	return Registration{
		SecretID: rec.id,
		Owner:    rec.owner,
		Version:  rec.version,
		Due:      rec.due,
		Status:   rec.status,
		Secrets:  len(s.state.secrets),
		Owners:   len(s.state.byOwner),
		Bytes:    rec.bytes,
	}
}

func toSecret(rec *secretRecord) Secret {
	return Secret{
		ID:        rec.id,
		Owner:     rec.owner,
		Version:   rec.version,
		Status:    rec.status,
		Due:       rec.due,
		Rotations: rec.rotations,
		Bytes:     rec.bytes,
	}
}

func cloneBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}

func secretIDFor(seq uint64) string {
	return "S-" + strconv.FormatUint(seq, 10)
}

func priorityFor(value uint64) uint64 {
	x := value + 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func dueAggregate(node *dueBucket) int {
	if node == nil {
		return 0
	}
	return node.aggregate
}

func recalcDue(node *dueBucket) {
	if node == nil {
		return
	}
	node.aggregate = node.count + dueAggregate(node.left) + dueAggregate(node.right)
}

func recalcDueUp(node *dueBucket) {
	for node != nil {
		recalcDue(node)
		node = node.parent
	}
}

func dueHigher(a, b *dueBucket) bool {
	if a.priority == b.priority {
		return a.due < b.due
	}
	return a.priority > b.priority
}

func insertDue(root, node *dueBucket) *dueBucket {
	node.left = nil
	node.right = nil
	node.parent = nil
	recalcDue(node)
	if root == nil {
		return node
	}

	parent := root
	for {
		if node.due < parent.due {
			if parent.left == nil {
				parent.left = node
				node.parent = parent
				break
			}
			parent = parent.left
		} else {
			if parent.right == nil {
				parent.right = node
				node.parent = parent
				break
			}
			parent = parent.right
		}
	}
	recalcDueUp(node)

	for node.parent != nil && dueHigher(node, node.parent) {
		parent := node.parent
		if parent.left == node {
			root = rotateDueRight(root, parent)
		} else {
			root = rotateDueLeft(root, parent)
		}
	}
	recalcDueUp(root)
	return root
}

func removeDue(root, node *dueBucket) *dueBucket {
	for node.left != nil || node.right != nil {
		if node.left == nil || (node.right != nil && dueHigher(node.right, node.left)) {
			root = rotateDueLeft(root, node)
		} else {
			root = rotateDueRight(root, node)
		}
	}

	parent := node.parent
	if parent == nil {
		root = nil
	} else if parent.left == node {
		parent.left = nil
	} else {
		parent.right = nil
	}
	node.parent = nil
	node.left = nil
	node.right = nil
	node.aggregate = 0
	recalcDueUp(parent)
	return root
}

func rotateDueLeft(root, node *dueBucket) *dueBucket {
	child := node.right
	if child == nil {
		return root
	}
	node.right = child.left
	if child.left != nil {
		child.left.parent = node
	}
	child.parent = node.parent
	if node.parent == nil {
		root = child
	} else if node.parent.left == node {
		node.parent.left = child
	} else {
		node.parent.right = child
	}
	child.left = node
	node.parent = child
	recalcDue(node)
	recalcDue(child)
	return root
}

func rotateDueRight(root, node *dueBucket) *dueBucket {
	child := node.left
	if child == nil {
		return root
	}
	node.left = child.right
	if child.right != nil {
		child.right.parent = node
	}
	child.parent = node.parent
	if node.parent == nil {
		root = child
	} else if node.parent.left == node {
		node.parent.left = child
	} else {
		node.parent.right = child
	}
	child.right = node
	node.parent = child
	recalcDue(node)
	recalcDue(child)
	return root
}

func leftmostDue(node *dueBucket) *dueBucket {
	if node == nil {
		return nil
	}
	for node.left != nil {
		node = node.left
	}
	return node
}

func rightmostDue(node *dueBucket) *dueBucket {
	if node == nil {
		return nil
	}
	for node.right != nil {
		node = node.right
	}
	return node
}

func dueCountLE(node *dueBucket, at uint64) int {
	if node == nil {
		return 0
	}
	if node.due > at {
		return dueCountLE(node.left, at)
	}
	return dueAggregate(node.left) + node.count + dueCountLE(node.right, at)
}

func appendDueSecrets(node *dueBucket, at uint64, out *[]string) {
	if node == nil {
		return
	}
	if node.due > at {
		appendDueSecrets(node.left, at, out)
		return
	}
	appendDueSecrets(node.left, at, out)
	for rec := node.head; rec != nil; rec = rec.dueNext {
		*out = append(*out, rec.id)
	}
	appendDueSecrets(node.right, at, out)
}
