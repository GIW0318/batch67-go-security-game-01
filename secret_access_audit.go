package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the secret access audit.
var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrAccessQuota      = errors.New("access quota exhausted")
	ErrPrincipalQuota   = errors.New("principal quota exhausted")
	ErrByteBudget       = errors.New("context budget exhausted")
	ErrAccessMissing    = errors.New("access not tracked")
	ErrAlreadyReviewed  = errors.New("access already reviewed")
	ErrPrincipalMissing = errors.New("principal not tracked")
	ErrCorruptSnapshot  = errors.New("malformed snapshot")
)

// Lifecycle states of one audited secret access.
const (
	StatusRecorded = "recorded"
	StatusReviewed = "reviewed"
)

const (
	snapshotMagic   = "SECRET-ACCESS-AUDIT"
	snapshotVersion = 1
)

// Config bounds one secret access audit instance.
type Config struct {
	MaxAccesses     int
	MaxPrincipals   int
	MaxContextBytes int
	BatchLimit      int
	RetainReviewed  int
	ByteBudget      int
}

// Stats counts the activity of one secret access audit instance.
type Stats struct {
	Accesses   int
	Observed   int
	Created    int
	Duplicates int
	Reviewed   int
	Purged     int
	Dropped    int
	Restored   int
	Batches    int
	Principals int
	Bytes      int
	Generation uint64
}

// AccessInput is one secret access reported for audit.
type AccessInput struct {
	Secret    string
	Principal string
	Action    string
	RequestID string
	Decision  string
	Context   []byte
}

// AccessReceipt is the disposition of one reported access.
type AccessReceipt struct {
	AccessID   string
	Duplicate  bool
	Hits       int
	Status     string
	Principals int
	Bytes      int
}

// BatchResult summarises one batch audit call.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Accesses   int
	Receipts   []AccessReceipt
}

// ReviewResult is the outcome of one review request.
type ReviewResult struct {
	AccessID string
	Status   string
	Outcome  string
	Reviewed bool
	Hits     int
	Bytes    int
}

// AccessRecord is the externally visible shape of one audited access.
type AccessRecord struct {
	ID        string
	Secret    string
	Principal string
	Action    string
	RequestID string
	Decision  string
	Status    string
	Outcome   string
	Hits      int
	Bytes     int
}

// PrincipalBucket is the visible aggregate of one principal group in the
// principal index.
type PrincipalBucket struct {
	Principal string
	Accesses  int
	Recorded  int
	Reviewed  int
	Bytes     int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Accesses   int
	Principals int
	Bytes      int
}

// auditKey is the exact identity used for deduplication. Keeping the three
// fields separate avoids separator or escaping collisions.
type auditKey struct {
	secret    string
	principal string
	requestID string
}

// principalGroup keeps aggregate counters and an intrusive list of its accesses.
// The list allows a whole principal to be removed without a second member map.
type principalGroup struct {
	name     string
	head     *accessRecord
	tail     *accessRecord
	accesses int
	recorded int
	reviewed int
	bytes    int
}

// accessRecord is the private state of one audited access.
type accessRecord struct {
	id            string
	key           auditKey
	secret        string
	principal     string
	action        string
	requestID     string
	decision      string
	status        string
	outcome       string
	hits          int
	bytes         int
	seq           uint64
	reviewSeq     uint64
	group         *principalGroup
	principalPrev *accessRecord
	principalNext *accessRecord
	reviewPrev    *accessRecord
	reviewNext    *accessRecord
}

// SecretAccessAudit keeps audited secret accesses, the principal index that
// groups them and one shared context budget.
type SecretAccessAudit struct {
	mu            sync.Mutex
	cfg           Config
	generation    uint64
	seq           uint64
	reviewSeq     uint64
	usedBytes     int
	recordedCount int
	reviewedCount int
	accesses      map[string]*accessRecord
	keys          map[auditKey]*accessRecord
	byPrincipal   map[string]*principalGroup
	actions       map[string]int
	decisions     map[string]int
	reviewHead    *accessRecord
	reviewTail    *accessRecord
	stats         Stats
	mark          Watermark
	marked        bool
}

// NewSecretAccessAudit builds an empty audit with the given bounds.
func NewSecretAccessAudit(cfg Config) *SecretAccessAudit {
	return &SecretAccessAudit{
		cfg:         cfg,
		generation:  1,
		accesses:    make(map[string]*accessRecord),
		keys:        make(map[auditKey]*accessRecord),
		byPrincipal: make(map[string]*principalGroup),
		actions:     make(map[string]int),
		decisions:   make(map[string]int),
		stats:       Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxAccesses > 0 &&
		cfg.MaxPrincipals > 0 &&
		cfg.MaxContextBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainReviewed > 0 &&
		cfg.ByteBudget > 0
}

func validAccessInput(in AccessInput) bool {
	return strings.TrimSpace(in.Secret) != "" &&
		strings.TrimSpace(in.Principal) != "" &&
		strings.TrimSpace(in.Action) != "" &&
		strings.TrimSpace(in.RequestID) != "" &&
		strings.TrimSpace(in.Decision) != ""
}

func corruptSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

func accessView(record *accessRecord) AccessRecord {
	return AccessRecord{
		ID:        record.id,
		Secret:    record.secret,
		Principal: record.principal,
		Action:    record.action,
		RequestID: record.requestID,
		Decision:  record.decision,
		Status:    record.status,
		Outcome:   record.outcome,
		Hits:      record.hits,
		Bytes:     record.bytes,
	}
}

func (a *SecretAccessAudit) receiptLocked(record *accessRecord, duplicate bool) AccessReceipt {
	return AccessReceipt{
		AccessID:   record.id,
		Duplicate:  duplicate,
		Hits:       record.hits,
		Status:     record.status,
		Principals: len(a.byPrincipal),
		Bytes:      record.bytes,
	}
}

func (a *SecretAccessAudit) syncStatsLocked() {
	a.stats.Accesses = len(a.accesses)
	a.stats.Principals = len(a.byPrincipal)
	a.stats.Bytes = a.usedBytes
	a.stats.Generation = a.generation
}

func decrementCountLocked(counts map[string]int, key string) {
	if count := counts[key]; count <= 1 {
		delete(counts, key)
	} else {
		counts[key] = count - 1
	}
}

func (a *SecretAccessAudit) appendPrincipalLocked(group *principalGroup, record *accessRecord) {
	record.principalPrev = group.tail
	record.principalNext = nil
	if group.tail != nil {
		group.tail.principalNext = record
	} else {
		group.head = record
	}
	group.tail = record
	record.group = group

	group.accesses++
	group.bytes += record.bytes
	if record.status == StatusReviewed {
		group.reviewed++
	} else {
		group.recorded++
	}
}

func (a *SecretAccessAudit) unlinkPrincipalLocked(record *accessRecord) {
	group := record.group
	if group == nil {
		return
	}

	if record.principalPrev != nil {
		record.principalPrev.principalNext = record.principalNext
	} else if group.head == record {
		group.head = record.principalNext
	}
	if record.principalNext != nil {
		record.principalNext.principalPrev = record.principalPrev
	} else if group.tail == record {
		group.tail = record.principalPrev
	}
	record.principalPrev = nil
	record.principalNext = nil
	record.group = nil

	group.accesses--
	group.bytes -= record.bytes
	if record.status == StatusReviewed {
		group.reviewed--
	} else {
		group.recorded--
	}
	if group.accesses == 0 {
		delete(a.byPrincipal, group.name)
	}
}

func (a *SecretAccessAudit) appendReviewLocked(record *accessRecord) {
	record.reviewPrev = a.reviewTail
	record.reviewNext = nil
	if a.reviewTail != nil {
		a.reviewTail.reviewNext = record
	} else {
		a.reviewHead = record
	}
	a.reviewTail = record
}

func (a *SecretAccessAudit) removeReviewLocked(record *accessRecord) {
	if record.reviewPrev != nil {
		record.reviewPrev.reviewNext = record.reviewNext
	} else if a.reviewHead == record {
		a.reviewHead = record.reviewNext
	}
	if record.reviewNext != nil {
		record.reviewNext.reviewPrev = record.reviewPrev
	} else if a.reviewTail == record {
		a.reviewTail = record.reviewPrev
	}
	record.reviewPrev = nil
	record.reviewNext = nil
}

func (a *SecretAccessAudit) removeRecordLocked(record *accessRecord) {
	delete(a.accesses, record.id)
	delete(a.keys, record.key)

	if record.status == StatusReviewed {
		a.removeReviewLocked(record)
		a.reviewedCount--
	} else {
		a.recordedCount--
	}

	a.unlinkPrincipalLocked(record)
	decrementCountLocked(a.actions, record.action)
	decrementCountLocked(a.decisions, record.decision)
	a.usedBytes -= record.bytes
	a.syncStatsLocked()
}

// Config returns the bounds the instance was built with.
func (a *SecretAccessAudit) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Configure replaces the bounds after validating them.
func (a *SecretAccessAudit) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = cfg
	return nil
}

// Record audits one reported secret access, folding repeat reports of the
// same secret, principal and request into the already tracked access.
func (a *SecretAccessAudit) Record(in AccessInput) (AccessReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) || !validAccessInput(in) || len(in.Context) > a.cfg.MaxContextBytes {
		return AccessReceipt{}, ErrInvalidInput
	}
	return a.recordLocked(in)
}

func (a *SecretAccessAudit) recordLocked(in AccessInput) (AccessReceipt, error) {
	key := auditKey{
		secret:    in.Secret,
		principal: in.Principal,
		requestID: in.RequestID,
	}

	if existing := a.keys[key]; existing != nil {
		existing.hits++
		a.stats.Observed++
		a.stats.Duplicates++
		return a.receiptLocked(existing, true), nil
	}

	if len(a.accesses) >= a.cfg.MaxAccesses {
		return AccessReceipt{}, ErrAccessQuota
	}

	group := a.byPrincipal[in.Principal]
	if group == nil && len(a.byPrincipal) >= a.cfg.MaxPrincipals {
		return AccessReceipt{}, ErrPrincipalQuota
	}

	contextBytes := len(in.Context)
	if a.usedBytes+contextBytes > a.cfg.ByteBudget {
		return AccessReceipt{}, ErrByteBudget
	}

	a.seq++
	record := &accessRecord{
		id:        "A-" + strconv.FormatUint(a.seq, 10),
		key:       key,
		secret:    in.Secret,
		principal: in.Principal,
		action:    in.Action,
		requestID: in.RequestID,
		decision:  in.Decision,
		status:    StatusRecorded,
		hits:      1,
		bytes:     contextBytes,
		seq:       a.seq,
	}

	a.accesses[record.id] = record
	a.keys[key] = record
	if group == nil {
		group = &principalGroup{name: in.Principal}
		a.byPrincipal[in.Principal] = group
	}
	a.appendPrincipalLocked(group, record)
	a.actions[in.Action]++
	a.decisions[in.Decision]++

	a.recordedCount++
	a.usedBytes += contextBytes
	a.stats.Observed++
	a.stats.Created++
	a.syncStatsLocked()

	return a.receiptLocked(record, false), nil
}

// RecordBatch audits a run of secret accesses in one call. Validation and
// capacity preflight are completed before any fact is committed.
func (a *SecretAccessAudit) RecordBatch(items []AccessInput) (BatchResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) || len(items) > a.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}
	for _, item := range items {
		if !validAccessInput(item) || len(item.Context) > a.cfg.MaxContextBytes {
			return BatchResult{}, ErrInvalidInput
		}
	}
	if err := a.preflightBatchLocked(items); err != nil {
		return BatchResult{}, err
	}

	a.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]AccessReceipt, 0, len(items)),
	}
	for _, item := range items {
		receipt, err := a.recordLocked(item)
		if err != nil {
			return BatchResult{}, err
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Created++
		}
	}
	result.Accesses = len(a.accesses)
	return result, nil
}

func (a *SecretAccessAudit) preflightBatchLocked(items []AccessInput) error {
	seenKeys := make(map[auditKey]struct{}, len(items))
	newPrincipals := make(map[string]struct{})
	newAccesses := 0
	newBytes := 0

	for _, item := range items {
		key := auditKey{
			secret:    item.Secret,
			principal: item.Principal,
			requestID: item.RequestID,
		}
		if _, exists := a.keys[key]; exists {
			continue
		}
		if _, seen := seenKeys[key]; seen {
			continue
		}
		seenKeys[key] = struct{}{}
		newAccesses++
		newBytes += len(item.Context)
		if _, exists := a.byPrincipal[item.Principal]; !exists {
			newPrincipals[item.Principal] = struct{}{}
		}
	}

	if len(a.accesses)+newAccesses > a.cfg.MaxAccesses {
		return ErrAccessQuota
	}
	if len(a.byPrincipal)+len(newPrincipals) > a.cfg.MaxPrincipals {
		return ErrPrincipalQuota
	}
	if a.usedBytes+newBytes > a.cfg.ByteBudget {
		return ErrByteBudget
	}
	return nil
}

// Review marks one audited access as reviewed with the given outcome.
func (a *SecretAccessAudit) Review(accessID, outcome string) (ReviewResult, error) {
	if accessID == "" || strings.TrimSpace(outcome) == "" {
		return ReviewResult{}, ErrInvalidInput
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reviewLocked(accessID, outcome)
}

func (a *SecretAccessAudit) reviewLocked(accessID, outcome string) (ReviewResult, error) {
	record := a.accesses[accessID]
	if record == nil {
		return ReviewResult{}, ErrAccessMissing
	}
	if record.status == StatusReviewed {
		return ReviewResult{}, ErrAlreadyReviewed
	}

	record.status = StatusReviewed
	record.outcome = outcome
	a.reviewSeq++
	record.reviewSeq = a.reviewSeq
	a.appendReviewLocked(record)

	group := record.group
	if group != nil {
		group.recorded--
		group.reviewed++
	}
	a.recordedCount--
	a.reviewedCount++
	a.stats.Reviewed++
	a.syncStatsLocked()

	return ReviewResult{
		AccessID: record.id,
		Status:   record.status,
		Outcome:  record.outcome,
		Reviewed: true,
		Hits:     record.hits,
		Bytes:    record.bytes,
	}, nil
}

// PurgeReviewed drops the oldest reviewed accesses beyond the retention
// count.
func (a *SecretAccessAudit) PurgeReviewed(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	result := PurgeResult{}
	for a.reviewedCount > keep && a.reviewHead != nil {
		record := a.reviewHead
		result.Dropped++
		result.Bytes += record.bytes
		a.removeRecordLocked(record)
	}
	a.stats.Purged += result.Dropped
	a.syncStatsLocked()
	return result, nil
}

// DropPrincipal drops every access audited under one principal.
func (a *SecretAccessAudit) DropPrincipal(principal string) (PurgeResult, error) {
	if strings.TrimSpace(principal) == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	group := a.byPrincipal[principal]
	if group == nil {
		return PurgeResult{}, ErrPrincipalMissing
	}

	result := PurgeResult{}
	for record := group.head; record != nil; {
		next := record.principalNext
		result.Dropped++
		result.Bytes += record.bytes
		a.removeRecordLocked(record)
		record = next
	}
	a.stats.Dropped += result.Dropped
	a.syncStatsLocked()
	return result, nil
}

// Access reports one audited access by identifier.
func (a *SecretAccessAudit) Access(accessID string) (AccessRecord, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record := a.accesses[accessID]
	if record == nil {
		return AccessRecord{}, false
	}
	return accessView(record), true
}

// Lookup reports the access folded from one secret, principal and request.
func (a *SecretAccessAudit) Lookup(secret, principal, requestID string) (AccessRecord, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record := a.keys[auditKey{secret: secret, principal: principal, requestID: requestID}]
	if record == nil {
		return AccessRecord{}, false
	}
	return accessView(record), true
}

// AccessIDs reports the audited access identifiers in lexical order.
func (a *SecretAccessAudit) AccessIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	ids := make([]string, 0, len(a.accesses))
	for id := range a.accesses {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// PrincipalBucket reports the index aggregate of one principal.
func (a *SecretAccessAudit) PrincipalBucket(principal string) (PrincipalBucket, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	group := a.byPrincipal[principal]
	if group == nil {
		return PrincipalBucket{}, false
	}
	return PrincipalBucket{
		Principal: group.name,
		Accesses:  group.accesses,
		Recorded:  group.recorded,
		Reviewed:  group.reviewed,
		Bytes:     group.bytes,
	}, true
}

// Principals reports the principal names present in the index in lexical
// order.
func (a *SecretAccessAudit) Principals() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	principals := make([]string, 0, len(a.byPrincipal))
	for principal := range a.byPrincipal {
		principals = append(principals, principal)
	}
	sort.Strings(principals)
	return principals
}

// ActionCount reports how many audited accesses carry one action.
func (a *SecretAccessAudit) ActionCount(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.actions[action]
}

// DecisionCount reports how many audited accesses carry one decision.
func (a *SecretAccessAudit) DecisionCount(decision string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.decisions[decision]
}

// RecordedCount reports how many audited accesses are still recorded.
func (a *SecretAccessAudit) RecordedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.recordedCount
}

// ReviewedCount reports how many audited accesses are reviewed.
func (a *SecretAccessAudit) ReviewedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reviewedCount
}

// PrincipalCount reports how many principals are present in the index.
func (a *SecretAccessAudit) PrincipalCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.byPrincipal)
}

// Bytes reports the retained context bytes of the instance.
func (a *SecretAccessAudit) Bytes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usedBytes
}

// Budget reports the current context byte budget.
func (a *SecretAccessAudit) Budget() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.ByteBudget
}

// SetBudget replaces the context byte budget after validating it.
func (a *SecretAccessAudit) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the reviewed access retention count after validating
// it.
func (a *SecretAccessAudit) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.RetainReviewed = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (a *SecretAccessAudit) Checkpoint() (Watermark, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.generation++
	a.syncStatsLocked()
	a.mark = Watermark{
		Generation: a.generation,
		Accesses:   len(a.accesses),
		Principals: len(a.byPrincipal),
		Bytes:      a.usedBytes,
	}
	a.marked = true
	return a.mark, nil
}

// Watermark reports the current checkpoint marker.
func (a *SecretAccessAudit) Watermark() (Watermark, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mark, a.marked
}

// Generation reports the current checkpoint generation.
func (a *SecretAccessAudit) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// Stats reports the counters of the instance.
func (a *SecretAccessAudit) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.syncStatsLocked()
	return a.stats
}

type snapshotRecord struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	Principal string `json:"principal"`
	Action    string `json:"action"`
	RequestID string `json:"request_id"`
	Decision  string `json:"decision"`
	Status    string `json:"status"`
	Outcome   string `json:"outcome"`
	Hits      int    `json:"hits"`
	Bytes     int    `json:"bytes"`
	Seq       uint64 `json:"seq"`
	ReviewSeq uint64 `json:"review_seq"`
}

type snapshotDTO struct {
	Magic      string           `json:"magic"`
	Version    int              `json:"version"`
	Config     Config           `json:"config"`
	Generation uint64           `json:"generation"`
	Seq        uint64           `json:"seq"`
	ReviewSeq  uint64           `json:"review_seq"`
	TotalBytes int              `json:"total_bytes"`
	Recorded   int              `json:"recorded"`
	Reviewed   int              `json:"reviewed"`
	Stats      Stats            `json:"stats"`
	Mark       Watermark        `json:"mark"`
	Marked     bool             `json:"marked"`
	Records    []snapshotRecord `json:"records"`
}

// Snapshot exports an opaque copy of the whole instance.
func (a *SecretAccessAudit) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	records := make([]*accessRecord, 0, len(a.accesses))
	for _, record := range a.accesses {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].seq < records[j].seq
	})

	snapshotRecords := make([]snapshotRecord, 0, len(records))
	for _, record := range records {
		snapshotRecords = append(snapshotRecords, snapshotRecord{
			ID:        record.id,
			Secret:    record.secret,
			Principal: record.principal,
			Action:    record.action,
			RequestID: record.requestID,
			Decision:  record.decision,
			Status:    record.status,
			Outcome:   record.outcome,
			Hits:      record.hits,
			Bytes:     record.bytes,
			Seq:       record.seq,
			ReviewSeq: record.reviewSeq,
		})
	}

	a.syncStatsLocked()
	dto := snapshotDTO{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     a.cfg,
		Generation: a.generation,
		Seq:        a.seq,
		ReviewSeq:  a.reviewSeq,
		TotalBytes: a.usedBytes,
		Recorded:   a.recordedCount,
		Reviewed:   a.reviewedCount,
		Stats:      a.stats,
		Mark:       a.mark,
		Marked:     a.marked,
		Records:    snapshotRecords,
	}
	data, err := json.Marshal(dto)
	if err != nil {
		return nil, fmt.Errorf("encode audit snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the instance state with a snapshot. A malformed or
// inconsistent snapshot is rejected before the live instance is touched.
func (a *SecretAccessAudit) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildRestoredAudit(dto)
	if err != nil {
		return err
	}

	a.cfg = restored.cfg
	a.generation = restored.generation
	a.seq = restored.seq
	a.reviewSeq = restored.reviewSeq
	a.usedBytes = restored.usedBytes
	a.recordedCount = restored.recordedCount
	a.reviewedCount = restored.reviewedCount
	a.accesses = restored.accesses
	a.keys = restored.keys
	a.byPrincipal = restored.byPrincipal
	a.actions = restored.actions
	a.decisions = restored.decisions
	a.reviewHead = restored.reviewHead
	a.reviewTail = restored.reviewTail
	a.stats = restored.stats
	a.mark = restored.mark
	a.marked = restored.marked
	return nil
}

func decodeSnapshot(data []byte) (*snapshotDTO, error) {
	var dto snapshotDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return nil, corruptSnapshot("decode snapshot: %v", err)
	}
	if dto.Magic != snapshotMagic || dto.Version != snapshotVersion {
		return nil, ErrCorruptSnapshot
	}
	return &dto, nil
}

func buildRestoredAudit(dto *snapshotDTO) (*SecretAccessAudit, error) {
	if !validConfig(dto.Config) {
		return nil, corruptSnapshot("invalid configuration")
	}
	if dto.Generation == 0 || dto.Stats.Generation != dto.Generation {
		return nil, corruptSnapshot("generation accounting mismatch")
	}
	if dto.Stats.Accesses != len(dto.Records) || dto.Stats.Bytes != dto.TotalBytes {
		return nil, corruptSnapshot("access or byte accounting mismatch")
	}
	if dto.Stats.Observed != dto.Stats.Created+dto.Stats.Duplicates {
		return nil, corruptSnapshot("observation counter mismatch")
	}
	if dto.Stats.Created < dto.Stats.Purged+dto.Stats.Dropped ||
		dto.Stats.Created-dto.Stats.Purged-dto.Stats.Dropped != len(dto.Records) {
		return nil, corruptSnapshot("creation and cleanup counter mismatch")
	}
	if dto.Recorded+dto.Reviewed != len(dto.Records) {
		return nil, corruptSnapshot("lifecycle count mismatch")
	}
	if dto.Marked && dto.Mark.Generation != dto.Generation {
		return nil, corruptSnapshot("checkpoint generation mismatch")
	}

	restored := &SecretAccessAudit{
		cfg:         dto.Config,
		generation:  dto.Generation,
		seq:         dto.Seq,
		reviewSeq:   dto.ReviewSeq,
		accesses:    make(map[string]*accessRecord, len(dto.Records)),
		keys:        make(map[auditKey]*accessRecord, len(dto.Records)),
		byPrincipal: make(map[string]*principalGroup),
		actions:     make(map[string]int),
		decisions:   make(map[string]int),
		stats:       dto.Stats,
		mark:        dto.Mark,
		marked:      dto.Marked,
	}

	seenReviewSequences := make(map[uint64]struct{})
	reviewedRecords := make([]*accessRecord, 0, dto.Reviewed)
	totalBytes := 0
	recordedCount := 0
	reviewedCount := 0

	for _, item := range dto.Records {
		input := AccessInput{
			Secret:    item.Secret,
			Principal: item.Principal,
			Action:    item.Action,
			RequestID: item.RequestID,
			Decision:  item.Decision,
		}
		if !validAccessInput(input) {
			return nil, corruptSnapshot("empty source field for access %q", item.ID)
		}
		if item.ID == "" || item.Hits < 1 || item.Bytes < 0 || item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSnapshot("invalid record fields for %q", item.ID)
		}
		if _, exists := restored.accesses[item.ID]; exists {
			return nil, corruptSnapshot("duplicate access identifier %q", item.ID)
		}

		key := auditKey{secret: item.Secret, principal: item.Principal, requestID: item.RequestID}
		if _, exists := restored.keys[key]; exists {
			return nil, corruptSnapshot("duplicate identity key for %q", item.ID)
		}

		switch item.Status {
		case StatusRecorded:
			if item.Outcome != "" || item.ReviewSeq != 0 {
				return nil, corruptSnapshot("recorded access %q carries review state", item.ID)
			}
			recordedCount++
		case StatusReviewed:
			if strings.TrimSpace(item.Outcome) == "" || item.ReviewSeq == 0 || item.ReviewSeq > dto.ReviewSeq {
				return nil, corruptSnapshot("invalid review state for %q", item.ID)
			}
			if _, exists := seenReviewSequences[item.ReviewSeq]; exists {
				return nil, corruptSnapshot("duplicate review sequence %d", item.ReviewSeq)
			}
			seenReviewSequences[item.ReviewSeq] = struct{}{}
			reviewedCount++
		default:
			return nil, corruptSnapshot("unknown status %q for %q", item.Status, item.ID)
		}

		record := &accessRecord{
			id:        item.ID,
			key:       key,
			secret:    item.Secret,
			principal: item.Principal,
			action:    item.Action,
			requestID: item.RequestID,
			decision:  item.Decision,
			status:    item.Status,
			outcome:   item.Outcome,
			hits:      item.Hits,
			bytes:     item.Bytes,
			seq:       item.Seq,
			reviewSeq: item.ReviewSeq,
		}

		restored.accesses[record.id] = record
		restored.keys[key] = record

		group := restored.byPrincipal[item.Principal]
		if group == nil {
			group = &principalGroup{name: item.Principal}
			restored.byPrincipal[item.Principal] = group
		}
		restored.appendPrincipalLocked(group, record)
		restored.actions[item.Action]++
		restored.decisions[item.Decision]++
		totalBytes += item.Bytes

		if record.status == StatusReviewed {
			reviewedRecords = append(reviewedRecords, record)
		}
	}

	if totalBytes != dto.TotalBytes {
		return nil, corruptSnapshot("byte accounting mismatch")
	}
	if recordedCount != dto.Recorded || reviewedCount != dto.Reviewed {
		return nil, corruptSnapshot("status count mismatch")
	}
	if len(restored.byPrincipal) != dto.Stats.Principals {
		return nil, corruptSnapshot("principal index accounting mismatch")
	}

	var bucketAccesses, bucketRecorded, bucketReviewed, bucketBytes int
	for _, group := range restored.byPrincipal {
		bucketAccesses += group.accesses
		bucketRecorded += group.recorded
		bucketReviewed += group.reviewed
		bucketBytes += group.bytes
	}
	if bucketAccesses != len(dto.Records) || bucketRecorded != recordedCount ||
		bucketReviewed != reviewedCount || bucketBytes != totalBytes {
		return nil, corruptSnapshot("principal bucket accounting mismatch")
	}

	sort.Slice(reviewedRecords, func(i, j int) bool {
		return reviewedRecords[i].reviewSeq < reviewedRecords[j].reviewSeq
	})
	for _, record := range reviewedRecords {
		restored.appendReviewLocked(record)
	}

	restored.usedBytes = totalBytes
	restored.recordedCount = recordedCount
	restored.reviewedCount = reviewedCount
	restored.syncStatsLocked()
	restored.stats.Restored++
	return restored, nil
}
