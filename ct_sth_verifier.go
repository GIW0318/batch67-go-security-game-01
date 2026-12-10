package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the certificate transparency STH verifier.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrSTHQuota        = errors.New("sth quota exhausted")
	ErrLogQuota        = errors.New("log quota exhausted")
	ErrByteBudget      = errors.New("signature budget exhausted")
	ErrSTHMissing      = errors.New("sth not tracked")
	ErrLogMissing      = errors.New("log not tracked")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// StatusVerified marks one accepted signed tree head.
const StatusVerified = "verified"

const (
	sthSnapshotMagic      = "STHVERF!"
	sthSnapshotVersion    = uint16(1)
	sthSnapshotHeaderSize = 18
)

// Config bounds one STH verifier instance.
type Config struct {
	MaxSTHs           int
	MaxLogs           int
	MaxSignatureBytes int
	BatchLimit        int
	RetainSuperseded  int
	ByteBudget        int
}

// Stats counts the activity of one STH verifier instance.
type Stats struct {
	STHs          int
	Checked       int
	Accepted      int
	Duplicates    int
	Stale         int
	Equivocations int
	Purged        int
	Dropped       int
	Restored      int
	Batches       int
	Logs          int
	Bytes         int
	Generation    uint64
}

// STHInput is one signed tree head presented for verification.
type STHInput struct {
	Log       string
	TreeSize  uint64
	Timestamp int64
	RootHash  string
	Signature []byte
}

// Verdict is the outcome of one STH verification.
type Verdict struct {
	STHID     string
	Accepted  bool
	Duplicate bool
	Status    string
	Reason    string
	TreeSize  uint64
	HighWater uint64
	Hits      int
	Logs      int
	Bytes     int
}

// BatchResult summarises one batch verification.
type BatchResult struct {
	Submitted  int
	Accepted   int
	Duplicates int
	Rejected   int
	STHs       int
	Receipts   []Verdict
}

// SignedTreeHead is the externally visible shape of one verified STH.
type SignedTreeHead struct {
	ID        string
	Log       string
	TreeSize  uint64
	Timestamp int64
	RootHash  string
	Status    string
	Hits      int
	Bytes     int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
}

// LogBucket is the visible aggregate of one log in the log index.
type LogBucket struct {
	Log       string
	STHs      int
	Rejected  int
	HighWater uint64
	Bytes     int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	STHs       int
	Logs       int
	Bytes      int
}

// sthRecord is the private state of one verified STH.
type sthRecord struct {
	id        string
	log       string
	treeSize  uint64
	timestamp int64
	rootHash  string
	status    string
	hits      int
	bytes     int
	seq       uint64
}

// logState is the private high-water state of one log.
type logState struct {
	log       string
	highWater uint64
	rootHash  string
	ids       []string
	rejected  int
	bytes     int
}

// STHVerifier keeps verified tree heads, the log index that groups them and
// one shared signature budget.
type STHVerifier struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	sths       map[string]*sthRecord
	keys       map[string]string
	byLog      map[string]*logState
	stats      Stats
	mark       Watermark
	marked     bool
}

// NewSTHVerifier builds an empty verifier with the given bounds.
func NewSTHVerifier(cfg Config) *STHVerifier {
	return &STHVerifier{
		cfg:        cfg,
		generation: 1,
		sths:       make(map[string]*sthRecord),
		keys:       make(map[string]string),
		byLog:      make(map[string]*logState),
		stats:      Stats{Generation: 1},
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxSTHs > 0 &&
		cfg.MaxLogs > 0 &&
		cfg.MaxSignatureBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainSuperseded > 0 &&
		cfg.ByteBudget > 0
}

func validateSTHInput(in STHInput, maxSignatureBytes int) error {
	if in.Log == "" ||
		in.TreeSize == 0 ||
		in.Timestamp <= 0 ||
		in.RootHash == "" ||
		len(in.Signature) == 0 ||
		len(in.Signature) > maxSignatureBytes {
		return ErrInvalidInput
	}
	return nil
}

// canonicalSTHKey encodes the exact identity tuple. Length prefixes keep
// separators and arbitrary log/root strings from creating collisions.
func canonicalSTHKey(logName string, treeSize uint64, rootHash string) string {
	key := make([]byte, 0, len(logName)+len(rootHash)+3*binary.MaxVarintLen64)
	key = binary.AppendUvarint(key, uint64(len(logName)))
	key = binary.AppendUvarint(key, treeSize)
	key = binary.AppendUvarint(key, uint64(len(rootHash)))
	key = append(key, logName...)
	key = append(key, rootHash...)
	return string(key)
}

func sthView(rec *sthRecord) SignedTreeHead {
	return SignedTreeHead{
		ID:        rec.id,
		Log:       rec.log,
		TreeSize:  rec.treeSize,
		Timestamp: rec.timestamp,
		RootHash:  rec.rootHash,
		Status:    rec.status,
		Hits:      rec.hits,
		Bytes:     rec.bytes,
	}
}

func rejectedVerdict(in STHInput, highWater uint64, reason string, logCount int) Verdict {
	return Verdict{
		Accepted:  false,
		Status:    "",
		Reason:    reason,
		TreeSize:  in.TreeSize,
		HighWater: highWater,
		Logs:      logCount,
	}
}

// Config returns the bounds the instance was built with.
func (v *STHVerifier) Config() Config {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

// Configure replaces the bounds after validating them.
func (v *STHVerifier) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = cfg
	return nil
}

// Verify checks one signed tree head against the log high-water mark and
// records it when it is accepted.
func (v *STHVerifier) Verify(in STHInput) (Verdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := validateSTHInput(in, v.cfg.MaxSignatureBytes); err != nil {
		return Verdict{}, err
	}
	return v.verifyLocked(in)
}

func (v *STHVerifier) verifyLocked(in STHInput) (Verdict, error) {
	identityKey := canonicalSTHKey(in.Log, in.TreeSize, in.RootHash)

	if existingID, exists := v.keys[identityKey]; exists {
		rec := v.sths[existingID]
		if rec != nil {
			rec.hits++
			v.stats.Checked++
			v.stats.Duplicates++

			highWater := uint64(0)
			if logState := v.byLog[rec.log]; logState != nil {
				highWater = logState.highWater
			}
			return Verdict{
				STHID:     rec.id,
				Accepted:  true,
				Duplicate: true,
				Status:    StatusVerified,
				TreeSize:  rec.treeSize,
				HighWater: highWater,
				Hits:      rec.hits,
				Logs:      len(v.byLog),
				Bytes:     rec.bytes,
			}, nil
		}
		delete(v.keys, identityKey)
	}

	bucket := v.byLog[in.Log]
	highWater := uint64(0)
	if bucket != nil {
		highWater = bucket.highWater
		if in.TreeSize < bucket.highWater {
			v.stats.Checked++
			v.stats.Stale++
			bucket.rejected++
			return rejectedVerdict(in, highWater, "stale", len(v.byLog)), nil
		}
		if in.TreeSize == bucket.highWater && in.RootHash != bucket.rootHash {
			v.stats.Checked++
			v.stats.Equivocations++
			bucket.rejected++
			return rejectedVerdict(in, highWater, "equivocation", len(v.byLog)), nil
		}
	}

	if len(v.sths) >= v.cfg.MaxSTHs {
		return Verdict{}, ErrSTHQuota
	}
	if bucket == nil && len(v.byLog) >= v.cfg.MaxLogs {
		return Verdict{}, ErrLogQuota
	}
	signatureBytes := len(in.Signature)
	if v.stats.Bytes+signatureBytes > v.cfg.ByteBudget {
		return Verdict{}, ErrByteBudget
	}

	v.seq++
	sthID := "STH-" + strconv.FormatUint(v.seq, 10)
	rec := &sthRecord{
		id:        sthID,
		log:       in.Log,
		treeSize:  in.TreeSize,
		timestamp: in.Timestamp,
		rootHash:  in.RootHash,
		status:    StatusVerified,
		hits:      1,
		bytes:     signatureBytes,
		seq:       v.seq,
	}

	v.sths[sthID] = rec
	v.keys[identityKey] = sthID
	if bucket == nil {
		bucket = &logState{log: in.Log, rootHash: in.RootHash}
		v.byLog[in.Log] = bucket
	}
	bucket.ids = append(bucket.ids, sthID)
	bucket.bytes += signatureBytes
	if in.TreeSize > bucket.highWater {
		bucket.highWater = in.TreeSize
		bucket.rootHash = in.RootHash
	}

	v.stats.Checked++
	v.stats.Accepted++
	v.stats.STHs = len(v.sths)
	v.stats.Logs = len(v.byLog)
	v.stats.Bytes += signatureBytes

	return Verdict{
		STHID:     rec.id,
		Accepted:  true,
		Duplicate: false,
		Status:    StatusVerified,
		TreeSize:  rec.treeSize,
		HighWater: bucket.highWater,
		Hits:      1,
		Logs:      len(v.byLog),
		Bytes:     rec.bytes,
	}, nil
}

// VerifyBatch checks a run of signed tree heads in one call.
func (v *STHVerifier) VerifyBatch(items []STHInput) (BatchResult, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if len(items) > v.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}
	for i := range items {
		if err := validateSTHInput(items[i], v.cfg.MaxSignatureBytes); err != nil {
			return BatchResult{}, err
		}
	}

	v.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]Verdict, 0, len(items)),
	}
	for i := range items {
		verdict, err := v.verifyLocked(items[i])
		if err != nil {
			result.STHs = len(v.sths)
			return result, err
		}
		result.Receipts = append(result.Receipts, verdict)
		switch {
		case verdict.Duplicate:
			result.Duplicates++
		case !verdict.Accepted:
			result.Rejected++
		default:
			result.Accepted++
		}
	}
	result.STHs = len(v.sths)
	return result, nil
}

func (v *STHVerifier) removeRecordLocked(rec *sthRecord) {
	delete(v.sths, rec.id)
	delete(v.keys, canonicalSTHKey(rec.log, rec.treeSize, rec.rootHash))
	if logState := v.byLog[rec.log]; logState != nil {
		logState.bytes -= rec.bytes
	}
	v.stats.Bytes -= rec.bytes
}

// PurgeSuperseded keeps the newest tree heads per log and drops the rest.
func (v *STHVerifier) PurgeSuperseded(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	result := PurgeResult{}
	for _, logState := range v.byLog {
		recordCount := len(logState.ids)
		if recordCount <= keep {
			continue
		}
		dropCount := recordCount - keep
		for _, sthID := range logState.ids[:dropCount] {
			rec := v.sths[sthID]
			if rec == nil {
				continue
			}
			result.Dropped++
			result.Bytes += rec.bytes
			v.removeRecordLocked(rec)
		}
		v.stats.Purged += dropCount

		keptIDs := make([]string, 0, keep)
		keptIDs = append(keptIDs, logState.ids[dropCount:]...)
		logState.ids = keptIDs
	}

	v.stats.STHs = len(v.sths)
	v.stats.Logs = len(v.byLog)
	return result, nil
}

// DropLog drops one log together with every tree head tracked under it.
func (v *STHVerifier) DropLog(logName string) (PurgeResult, error) {
	if logName == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	logState := v.byLog[logName]
	if logState == nil {
		return PurgeResult{}, ErrLogMissing
	}

	result := PurgeResult{}
	for _, sthID := range logState.ids {
		rec := v.sths[sthID]
		if rec == nil {
			continue
		}
		result.Dropped++
		result.Bytes += rec.bytes
		v.removeRecordLocked(rec)
		v.stats.Dropped++
	}
	delete(v.byLog, logName)

	v.stats.STHs = len(v.sths)
	v.stats.Logs = len(v.byLog)
	return result, nil
}

// STH reports one verified tree head by identifier.
func (v *STHVerifier) STH(sthID string) (SignedTreeHead, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	rec := v.sths[sthID]
	if rec == nil {
		return SignedTreeHead{}, false
	}
	return sthView(rec), true
}

// Lookup reports the tree head folded from one log, size and root hash.
func (v *STHVerifier) Lookup(logName string, treeSize uint64, rootHash string) (SignedTreeHead, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	sthID, exists := v.keys[canonicalSTHKey(logName, treeSize, rootHash)]
	if !exists {
		return SignedTreeHead{}, false
	}
	rec := v.sths[sthID]
	if rec == nil {
		return SignedTreeHead{}, false
	}
	return sthView(rec), true
}

// STHIDs reports the tracked tree head identifiers in lexical order.
func (v *STHVerifier) STHIDs() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	ids := make([]string, 0, len(v.sths))
	for sthID := range v.sths {
		ids = append(ids, sthID)
	}
	sort.Strings(ids)
	return ids
}

// LogBucket reports the index aggregate of one log.
func (v *STHVerifier) LogBucket(logName string) (LogBucket, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	logState := v.byLog[logName]
	if logState == nil {
		return LogBucket{}, false
	}
	return LogBucket{
		Log:       logState.log,
		STHs:      len(logState.ids),
		Rejected:  logState.rejected,
		HighWater: logState.highWater,
		Bytes:     logState.bytes,
	}, true
}

// Logs reports the log names present in the index in lexical order.
func (v *STHVerifier) Logs() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	names := make([]string, 0, len(v.byLog))
	for logName := range v.byLog {
		names = append(names, logName)
	}
	sort.Strings(names)
	return names
}

// LogSTHIDs reports the tracked tree head identifiers of one log in
// verification order.
func (v *STHVerifier) LogSTHIDs(logName string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	logState := v.byLog[logName]
	if logState == nil {
		return nil
	}
	return append([]string(nil), logState.ids...)
}

// HighWater reports the highest verified tree size of one log.
func (v *STHVerifier) HighWater(logName string) (uint64, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	logState := v.byLog[logName]
	if logState == nil {
		return 0, false
	}
	return logState.highWater, true
}

// STHCount reports how many tree heads are tracked.
func (v *STHVerifier) STHCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.sths)
}

// LogCount reports how many logs are present in the index.
func (v *STHVerifier) LogCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.byLog)
}

// AcceptedCount reports how many verifications were accepted for the first
// time.
func (v *STHVerifier) AcceptedCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats.Accepted
}

// RejectedCount reports how many verifications were rejected as stale or
// equivocating.
func (v *STHVerifier) RejectedCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats.Stale + v.stats.Equivocations
}

// Bytes reports the retained signature bytes of the instance.
func (v *STHVerifier) Bytes() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats.Bytes
}

// Budget reports the current signature byte budget.
func (v *STHVerifier) Budget() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg.ByteBudget
}

// SetBudget replaces the signature byte budget after validating it.
func (v *STHVerifier) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the superseded STH retention count after validating
// it.
func (v *STHVerifier) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg.RetainSuperseded = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (v *STHVerifier) Checkpoint() (Watermark, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.generation++
	v.stats.Generation = v.generation
	v.mark = Watermark{
		Generation: v.generation,
		STHs:       len(v.sths),
		Logs:       len(v.byLog),
		Bytes:      v.stats.Bytes,
	}
	v.marked = true
	return v.mark, nil
}

// Watermark reports the current checkpoint marker.
func (v *STHVerifier) Watermark() (Watermark, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.mark, v.marked
}

// Generation reports the current checkpoint generation.
func (v *STHVerifier) Generation() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.generation
}

// Stats reports the counters of the instance.
func (v *STHVerifier) Stats() Stats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats
}

type sthSnapshotRecord struct {
	ID        string
	Log       string
	TreeSize  uint64
	Timestamp int64
	RootHash  string
	Status    string
	Hits      int
	Bytes     int
	Seq       uint64
}

type sthSnapshotLog struct {
	Log       string
	HighWater uint64
	RootHash  string
	IDs       []string
	Rejected  int
	Bytes     int
}

type sthSnapshotData struct {
	Config     Config
	Generation uint64
	Seq        uint64
	Stats      Stats
	Mark       Watermark
	Marked     bool
	Records    []sthSnapshotRecord
	Logs       []sthSnapshotLog
}

func corruptSTHSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrCorruptSnapshot, fmt.Sprintf(format, args...))
}

// Snapshot exports an opaque copy of the whole instance.
func (v *STHVerifier) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	records := make([]sthSnapshotRecord, 0, len(v.sths))
	for _, rec := range v.sths {
		records = append(records, sthSnapshotRecord{
			ID:        rec.id,
			Log:       rec.log,
			TreeSize:  rec.treeSize,
			Timestamp: rec.timestamp,
			RootHash:  rec.rootHash,
			Status:    rec.status,
			Hits:      rec.hits,
			Bytes:     rec.bytes,
			Seq:       rec.seq,
		})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Seq < records[j].Seq })

	logs := make([]sthSnapshotLog, 0, len(v.byLog))
	for _, logState := range v.byLog {
		logs = append(logs, sthSnapshotLog{
			Log:       logState.log,
			HighWater: logState.highWater,
			RootHash:  logState.rootHash,
			IDs:       append([]string(nil), logState.ids...),
			Rejected:  logState.rejected,
			Bytes:     logState.bytes,
		})
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].Log < logs[j].Log })

	dto := sthSnapshotData{
		Config:     v.cfg,
		Generation: v.generation,
		Seq:        v.seq,
		Stats:      v.stats,
		Mark:       v.mark,
		Marked:     v.marked,
		Records:    records,
		Logs:       logs,
	}

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(&dto); err != nil {
		return nil, err
	}
	bodyBytes := body.Bytes()
	if uint64(len(bodyBytes)) > uint64(1<<32-1) {
		return nil, fmt.Errorf("snapshot is too large")
	}

	out := make([]byte, sthSnapshotHeaderSize+len(bodyBytes))
	copy(out[:len(sthSnapshotMagic)], sthSnapshotMagic)
	binary.BigEndian.PutUint16(out[8:10], sthSnapshotVersion)
	binary.BigEndian.PutUint32(out[10:14], uint32(len(bodyBytes)))
	binary.BigEndian.PutUint32(out[14:18], crc32.ChecksumIEEE(bodyBytes))
	copy(out[sthSnapshotHeaderSize:], bodyBytes)
	return out, nil
}

func decodeSTHSnapshot(data []byte) (*sthSnapshotData, error) {
	if len(data) < sthSnapshotHeaderSize || string(data[:len(sthSnapshotMagic)]) != sthSnapshotMagic {
		return nil, corruptSTHSnapshot("bad magic or snapshot length")
	}
	version := binary.BigEndian.Uint16(data[8:10])
	bodyLength := int(binary.BigEndian.Uint32(data[10:14]))
	checksum := binary.BigEndian.Uint32(data[14:18])
	if version != sthSnapshotVersion || sthSnapshotHeaderSize+bodyLength != len(data) {
		return nil, corruptSTHSnapshot("unsupported snapshot framing")
	}
	body := data[sthSnapshotHeaderSize:]
	if crc32.ChecksumIEEE(body) != checksum {
		return nil, corruptSTHSnapshot("snapshot checksum mismatch")
	}

	var dto sthSnapshotData
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&dto); err != nil {
		return nil, corruptSTHSnapshot("snapshot decode failed: %v", err)
	}
	return &dto, nil
}

func validSnapshotConfig(cfg Config) bool {
	return cfg.MaxSTHs > 0 &&
		cfg.MaxLogs > 0 &&
		cfg.MaxSignatureBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainSuperseded > 0 &&
		cfg.ByteBudget > 0
}

func buildSTHRestored(dto *sthSnapshotData) (*STHVerifier, error) {
	if !validSnapshotConfig(dto.Config) {
		return nil, corruptSTHSnapshot("invalid configuration")
	}
	if dto.Generation == 0 || dto.Stats.Generation != dto.Generation {
		return nil, corruptSTHSnapshot("generation accounting mismatch")
	}
	if dto.Stats.STHs != len(dto.Records) || dto.Stats.Logs != len(dto.Logs) {
		return nil, corruptSTHSnapshot("index count mismatch")
	}
	if dto.Stats.Bytes < 0 || dto.Stats.Checked != dto.Stats.Accepted+dto.Stats.Duplicates+dto.Stats.Stale+dto.Stats.Equivocations {
		return nil, corruptSTHSnapshot("activity counter mismatch")
	}
	if dto.Marked && dto.Mark.Generation != dto.Generation {
		return nil, corruptSTHSnapshot("checkpoint generation mismatch")
	}

	restored := NewSTHVerifier(dto.Config)
	restored.generation = dto.Generation
	restored.seq = dto.Seq
	restored.stats = dto.Stats
	restored.stats.Generation = dto.Generation
	restored.stats.Restored++
	restored.mark = dto.Mark
	restored.marked = dto.Marked

	seenIDs := make(map[string]struct{}, len(dto.Records))
	seenKeys := make(map[string]struct{}, len(dto.Records))
	totalBytes := 0
	for _, item := range dto.Records {
		if item.ID == "" || item.Log == "" || item.RootHash == "" ||
			item.TreeSize == 0 || item.Timestamp <= 0 || item.Status != StatusVerified ||
			item.Hits < 1 || item.Bytes <= 0 || item.Seq == 0 || item.Seq > dto.Seq {
			return nil, corruptSTHSnapshot("invalid STH record %q", item.ID)
		}
		identityKey := canonicalSTHKey(item.Log, item.TreeSize, item.RootHash)
		if _, exists := seenIDs[item.ID]; exists {
			return nil, corruptSTHSnapshot("duplicate STH identifier %q", item.ID)
		}
		if _, exists := seenKeys[identityKey]; exists {
			return nil, corruptSTHSnapshot("duplicate STH identity for %s/%d/%s", item.Log, item.TreeSize, item.RootHash)
		}
		seenIDs[item.ID] = struct{}{}
		seenKeys[identityKey] = struct{}{}

		rec := &sthRecord{
			id:        item.ID,
			log:       item.Log,
			treeSize:  item.TreeSize,
			timestamp: item.Timestamp,
			rootHash:  item.RootHash,
			status:    item.Status,
			hits:      item.Hits,
			bytes:     item.Bytes,
			seq:       item.Seq,
		}
		restored.sths[rec.id] = rec
		restored.keys[identityKey] = rec.id
		totalBytes += rec.bytes
	}
	if totalBytes != dto.Stats.Bytes {
		return nil, corruptSTHSnapshot("signature byte accounting mismatch")
	}

	referencedIDs := make(map[string]struct{}, len(dto.Records))
	logBytesTotal := 0
	for _, item := range dto.Logs {
		if item.Log == "" || item.HighWater == 0 || item.RootHash == "" || item.Rejected < 0 || item.Bytes < 0 {
			return nil, corruptSTHSnapshot("invalid log index %q", item.Log)
		}
		if _, exists := restored.byLog[item.Log]; exists {
			return nil, corruptSTHSnapshot("duplicate log index %q", item.Log)
		}
		logState := &logState{
			log:       item.Log,
			highWater: item.HighWater,
			rootHash:  item.RootHash,
			ids:       append([]string(nil), item.IDs...),
			rejected:  item.Rejected,
			bytes:     item.Bytes,
		}
		logBytes := 0
		for _, sthID := range logState.ids {
			rec := restored.sths[sthID]
			if rec == nil || rec.log != item.Log {
				return nil, corruptSTHSnapshot("log %q references missing STH %q", item.Log, sthID)
			}
			if _, exists := referencedIDs[sthID]; exists {
				return nil, corruptSTHSnapshot("STH %q referenced by multiple logs", sthID)
			}
			referencedIDs[sthID] = struct{}{}
			logBytes += rec.bytes
			if rec.treeSize == logState.highWater && rec.rootHash != logState.rootHash {
				return nil, corruptSTHSnapshot("high-water root mismatch for log %q", item.Log)
			}
		}
		if logBytes != logState.bytes {
			return nil, corruptSTHSnapshot("log byte accounting mismatch for %q", item.Log)
		}
		logBytesTotal += logState.bytes
		restored.byLog[item.Log] = logState
	}
	if logBytesTotal != dto.Stats.Bytes || len(referencedIDs) != len(dto.Records) {
		return nil, corruptSTHSnapshot("log index reference or byte accounting mismatch")
	}
	if len(restored.byLog) != dto.Stats.Logs {
		return nil, corruptSTHSnapshot("log count mismatch")
	}
	return restored, nil
}

// Restore replaces the instance state with a snapshot.
func (v *STHVerifier) Restore(data []byte) error {
	dto, err := decodeSTHSnapshot(data)
	if err != nil {
		return err
	}
	restored, err := buildSTHRestored(dto)
	if err != nil {
		return err
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = restored.cfg
	v.generation = restored.generation
	v.seq = restored.seq
	v.sths = restored.sths
	v.keys = restored.keys
	v.byLog = restored.byLog
	v.stats = restored.stats
	v.mark = restored.mark
	v.marked = restored.marked
	return nil
}
