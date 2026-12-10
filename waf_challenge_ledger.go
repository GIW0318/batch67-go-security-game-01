package task

import (
	"encoding/binary"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the WAF challenge ledger.
var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrChallengeQuota   = errors.New("challenge quota exhausted")
	ErrClientQuota      = errors.New("client quota exhausted")
	ErrTokenBudget      = errors.New("token budget exhausted")
	ErrChallengeMissing = errors.New("challenge not tracked")
	ErrClientMissing    = errors.New("client not tracked")
	ErrNonceExists      = errors.New("nonce already issued")
	ErrAlreadyPassed    = errors.New("challenge already passed")
	ErrNotPending       = errors.New("challenge is not pending")
	ErrCorruptSnapshot  = errors.New("malformed snapshot")
)

// Lifecycle states of one challenge.
const (
	StatusPending = "pending"
	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusExpired = "expired"
)

// Config bounds one WAF challenge ledger instance.
type Config struct {
	MaxChallenges int
	MaxClients    int
	MaxTokenBytes int
	BatchLimit    int
	RetainFailed  int
	ByteBudget    int
}

// Stats counts the activity of one WAF challenge ledger instance.
type Stats struct {
	Challenges int
	Issued     int
	Passed     int
	Failed     int
	Expired    int
	Purged     int
	Restored   int
	Batches    int
	Clients    int
	Bytes      int
	Generation uint64
}

// ChallengeInput is one challenge issued to a protected client.
type ChallengeInput struct {
	ClientID string
	Nonce    string
	Token    []byte
}

// IssueReceipt is the disposition of one issued challenge.
type IssueReceipt struct {
	ChallengeID string
	Nonce       string
	Status      string
	Challenges  int
	Clients     int
	Bytes       int
}

// BatchResult summarises one batch issue.
type BatchResult struct {
	Submitted  int
	Created    int
	Rejected   int
	Challenges int
	Receipts   []IssueReceipt
}

// Verdict is the outcome of one pass, fail or expire request.
type Verdict struct {
	ChallengeID string
	ClientID    string
	Status      string
	Passed      bool
	Failed      bool
	Expired     bool
	Reason      string
	Bytes       int
}

// Challenge is the externally visible shape of one issued challenge.
type Challenge struct {
	ID       string
	ClientID string
	Nonce    string
	Status   string
	Reason   string
	Bytes    int
}

// ClientBucket is the visible aggregate of one client group in the client
// index.
type ClientBucket struct {
	ClientID   string
	Challenges int
	Pending    int
	Passed     int
	Failed     int
	Expired    int
	Bytes      int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Clients int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Challenges int
	Clients    int
	Bytes      int
}

// challengeRecord is the private state of one issued challenge. Client and
// terminal membership are intrusive lists so a record can be removed from
// every index in constant time while keeping the retained state compact.
type challengeRecord struct {
	id       string
	nonce    string
	status   string
	reason   string
	bytes    int
	seq      uint64
	termSeq  uint64
	bucket   *clientBucket
	prev     *challengeRecord
	next     *challengeRecord
	termPrev *challengeRecord
	termNext *challengeRecord
}

// clientBucket is the private representation of one client group.
type clientBucket struct {
	clientID   string
	head       *challengeRecord
	tail       *challengeRecord
	challenges int
	pending    int
	passed     int
	failed     int
	expired    int
	bytes      int
}

// WAFChallengeLedger keeps issued challenges, the client index that groups
// them and one shared token budget.
type WAFChallengeLedger struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	termSeq    uint64
	challenges map[string]*challengeRecord
	nonces     map[string]*challengeRecord
	byClient   map[string]*clientBucket
	pending    int
	passed     int
	failed     int
	expired    int
	bytes      int
	termHead   *challengeRecord
	termTail   *challengeRecord
	terminal   int
	stats      Stats
	mark       Watermark
	marked     bool
}

// NewWAFChallengeLedger builds an empty ledger with the given bounds.
func NewWAFChallengeLedger(cfg Config) *WAFChallengeLedger {
	hint := cfg.MaxChallenges
	if hint < 0 {
		hint = 0
	}
	if hint > 1<<16 {
		hint = 1 << 16
	}
	clientHint := cfg.MaxClients
	if clientHint < 0 {
		clientHint = 0
	}
	if clientHint > 1<<16 {
		clientHint = 1 << 16
	}
	return &WAFChallengeLedger{
		cfg:        cfg,
		generation: 1,
		challenges: make(map[string]*challengeRecord, hint),
		nonces:     make(map[string]*challengeRecord, hint),
		byClient:   make(map[string]*clientBucket, clientHint),
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxChallenges > 0 &&
		cfg.MaxClients > 0 &&
		cfg.MaxTokenBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainFailed > 0 &&
		cfg.ByteBudget > 0
}

// Config returns the bounds the instance was built with.
func (l *WAFChallengeLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds after validating them.
func (l *WAFChallengeLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// Issue records one newly issued challenge for a client.
func (l *WAFChallengeLedger) Issue(in ChallengeInput) (IssueReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.issueLocked(in)
}

func (l *WAFChallengeLedger) issueLocked(in ChallengeInput) (IssueReceipt, error) {
	if in.ClientID == "" || in.Nonce == "" || len(in.Token) == 0 {
		return IssueReceipt{}, ErrInvalidInput
	}
	if len(in.Token) > l.cfg.MaxTokenBytes {
		return IssueReceipt{}, ErrInvalidInput
	}
	if _, exists := l.nonces[in.Nonce]; exists {
		return IssueReceipt{}, ErrNonceExists
	}
	if len(l.challenges) >= l.cfg.MaxChallenges {
		return IssueReceipt{}, ErrChallengeQuota
	}
	bucket := l.byClient[in.ClientID]
	if bucket == nil && len(l.byClient) >= l.cfg.MaxClients {
		return IssueReceipt{}, ErrClientQuota
	}
	tokenBytes := len(in.Token)
	if l.bytes+tokenBytes > l.cfg.ByteBudget {
		return IssueReceipt{}, ErrTokenBudget
	}

	l.seq++
	id := "W-" + strconv.FormatUint(l.seq, 10)
	if bucket == nil {
		bucket = &clientBucket{clientID: in.ClientID}
		l.byClient[in.ClientID] = bucket
	}
	rec := &challengeRecord{
		id:     id,
		nonce:  in.Nonce,
		status: StatusPending,
		bytes:  tokenBytes,
		seq:    l.seq,
		bucket: bucket,
	}
	l.challenges[id] = rec
	l.nonces[in.Nonce] = rec
	l.linkClientLocked(bucket, rec)
	bucket.challenges++
	bucket.pending++
	bucket.bytes += tokenBytes
	l.pending++
	l.bytes += tokenBytes
	l.stats.Issued++

	return IssueReceipt{
		ChallengeID: id,
		Nonce:       in.Nonce,
		Status:      StatusPending,
		Challenges:  len(l.challenges),
		Clients:     len(l.byClient),
		Bytes:       tokenBytes,
	}, nil
}

func (l *WAFChallengeLedger) linkClientLocked(bucket *clientBucket, rec *challengeRecord) {
	rec.prev = bucket.tail
	if bucket.tail != nil {
		bucket.tail.next = rec
	} else {
		bucket.head = rec
	}
	bucket.tail = rec
}

// IssueBatch records a run of newly issued challenges in one call.
func (l *WAFChallengeLedger) IssueBatch(items []ChallengeInput) (BatchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(items) == 0 {
		return BatchResult{}, nil
	}
	if len(items) > l.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	l.stats.Batches++
	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]IssueReceipt, 0, len(items)),
	}
	for _, item := range items {
		receipt, err := l.issueLocked(item)
		if err != nil {
			result.Rejected++
			continue
		}
		result.Created++
		result.Receipts = append(result.Receipts, receipt)
	}
	result.Challenges = len(l.challenges)
	return result, nil
}

// Pass marks one pending challenge as passed.
func (l *WAFChallengeLedger) Pass(challengeID string) (Verdict, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if challengeID == "" {
		return Verdict{}, ErrInvalidInput
	}
	rec, ok := l.challenges[challengeID]
	if !ok {
		return Verdict{}, ErrChallengeMissing
	}
	switch rec.status {
	case StatusPending:
	case StatusPassed:
		return Verdict{}, ErrAlreadyPassed
	default:
		return Verdict{}, ErrNotPending
	}

	rec.status = StatusPassed
	rec.reason = ""
	bucket := rec.bucket
	bucket.pending--
	bucket.passed++
	l.pending--
	l.passed++
	l.stats.Passed++
	return Verdict{
		ChallengeID: rec.id,
		ClientID:    bucket.clientID,
		Status:      StatusPassed,
		Passed:      true,
		Bytes:       rec.bytes,
	}, nil
}

// Fail marks one pending challenge as failed with the given reason.
func (l *WAFChallengeLedger) Fail(challengeID, reason string) (Verdict, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if challengeID == "" || reason == "" {
		return Verdict{}, ErrInvalidInput
	}
	rec, ok := l.challenges[challengeID]
	if !ok {
		return Verdict{}, ErrChallengeMissing
	}
	if rec.status != StatusPending {
		return Verdict{}, ErrNotPending
	}

	rec.status = StatusFailed
	rec.reason = reason
	bucket := rec.bucket
	bucket.pending--
	bucket.failed++
	l.pending--
	l.failed++
	l.stats.Failed++
	l.appendTerminalLocked(rec)
	return Verdict{
		ChallengeID: rec.id,
		ClientID:    bucket.clientID,
		Status:      StatusFailed,
		Failed:      true,
		Reason:      reason,
		Bytes:       rec.bytes,
	}, nil
}

// Expire marks one pending challenge as expired.
func (l *WAFChallengeLedger) Expire(challengeID string) (Verdict, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if challengeID == "" {
		return Verdict{}, ErrInvalidInput
	}
	rec, ok := l.challenges[challengeID]
	if !ok {
		return Verdict{}, ErrChallengeMissing
	}
	if rec.status != StatusPending {
		return Verdict{}, ErrNotPending
	}

	rec.status = StatusExpired
	rec.reason = ""
	bucket := rec.bucket
	bucket.pending--
	bucket.expired++
	l.pending--
	l.expired++
	l.stats.Expired++
	l.appendTerminalLocked(rec)
	return Verdict{
		ChallengeID: rec.id,
		ClientID:    bucket.clientID,
		Status:      StatusExpired,
		Expired:     true,
		Bytes:       rec.bytes,
	}, nil
}

func (l *WAFChallengeLedger) appendTerminalLocked(rec *challengeRecord) {
	l.termSeq++
	rec.termSeq = l.termSeq
	rec.termPrev = l.termTail
	rec.termNext = nil
	if l.termTail != nil {
		l.termTail.termNext = rec
	} else {
		l.termHead = rec
	}
	l.termTail = rec
	l.terminal++
}

// PurgeFailed drops the oldest failed and expired challenges beyond the
// retention count.
func (l *WAFChallengeLedger) PurgeFailed(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	var result PurgeResult
	for l.terminal > keep && l.termHead != nil {
		rec := l.termHead
		lastForClient := rec.bucket.challenges == 1
		result.Bytes += rec.bytes
		l.dropRecordLocked(rec)
		result.Dropped++
		if lastForClient {
			result.Clients++
		}
	}
	return result, nil
}

// DropClient drops every challenge issued to one client.
func (l *WAFChallengeLedger) DropClient(clientID string) (PurgeResult, error) {
	if clientID == "" {
		return PurgeResult{}, ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	bucket, ok := l.byClient[clientID]
	if !ok {
		return PurgeResult{}, ErrClientMissing
	}
	result := PurgeResult{Clients: 1}
	for rec := bucket.head; rec != nil; {
		next := rec.next
		result.Bytes += rec.bytes
		l.dropRecordLocked(rec)
		result.Dropped++
		rec = next
	}
	return result, nil
}

func (l *WAFChallengeLedger) dropRecordLocked(rec *challengeRecord) {
	delete(l.challenges, rec.id)
	delete(l.nonces, rec.nonce)

	bucket := rec.bucket
	if rec.prev != nil {
		rec.prev.next = rec.next
	} else {
		bucket.head = rec.next
	}
	if rec.next != nil {
		rec.next.prev = rec.prev
	} else {
		bucket.tail = rec.prev
	}
	bucket.challenges--
	bucket.bytes -= rec.bytes
	l.bytes -= rec.bytes
	switch rec.status {
	case StatusPending:
		bucket.pending--
		l.pending--
	case StatusPassed:
		bucket.passed--
		l.passed--
	case StatusFailed:
		bucket.failed--
		l.failed--
		l.unlinkTerminalLocked(rec)
	case StatusExpired:
		bucket.expired--
		l.expired--
		l.unlinkTerminalLocked(rec)
	}
	if bucket.challenges == 0 {
		delete(l.byClient, bucket.clientID)
	}
	l.stats.Purged++

	rec.prev = nil
	rec.next = nil
	rec.termPrev = nil
	rec.termNext = nil
	rec.bucket = nil
}

func (l *WAFChallengeLedger) unlinkTerminalLocked(rec *challengeRecord) {
	if rec.termPrev != nil {
		rec.termPrev.termNext = rec.termNext
	} else {
		l.termHead = rec.termNext
	}
	if rec.termNext != nil {
		rec.termNext.termPrev = rec.termPrev
	} else {
		l.termTail = rec.termPrev
	}
	l.terminal--
}

// Challenge reports one tracked challenge by identifier.
func (l *WAFChallengeLedger) Challenge(challengeID string) (Challenge, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, ok := l.challenges[challengeID]
	if !ok {
		return Challenge{}, false
	}
	return l.visibleChallengeLocked(rec), true
}

// LookupNonce reports the challenge issued for one nonce.
func (l *WAFChallengeLedger) LookupNonce(nonce string) (Challenge, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, ok := l.nonces[nonce]
	if !ok {
		return Challenge{}, false
	}
	return l.visibleChallengeLocked(rec), true
}

func (l *WAFChallengeLedger) visibleChallengeLocked(rec *challengeRecord) Challenge {
	return Challenge{
		ID:       rec.id,
		ClientID: rec.bucket.clientID,
		Nonce:    rec.nonce,
		Status:   rec.status,
		Reason:   rec.reason,
		Bytes:    rec.bytes,
	}
}

// ChallengeIDs reports the tracked challenge identifiers in lexical order.
func (l *WAFChallengeLedger) ChallengeIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := make([]string, 0, len(l.challenges))
	for id := range l.challenges {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ClientBucket reports the index aggregate of one client.
func (l *WAFChallengeLedger) ClientBucket(clientID string) (ClientBucket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	bucket, ok := l.byClient[clientID]
	if !ok {
		return ClientBucket{}, false
	}
	return ClientBucket{
		ClientID:   bucket.clientID,
		Challenges: bucket.challenges,
		Pending:    bucket.pending,
		Passed:     bucket.passed,
		Failed:     bucket.failed,
		Expired:    bucket.expired,
		Bytes:      bucket.bytes,
	}, true
}

// Clients reports the client names present in the index in lexical order.
func (l *WAFChallengeLedger) Clients() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	clients := make([]string, 0, len(l.byClient))
	for clientID := range l.byClient {
		clients = append(clients, clientID)
	}
	sort.Strings(clients)
	return clients
}

// ClientChallengeIDs reports the challenge identifiers filed under one client,
// ordered by issue sequence.
func (l *WAFChallengeLedger) ClientChallengeIDs(clientID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	bucket, ok := l.byClient[clientID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, bucket.challenges)
	for rec := bucket.head; rec != nil; rec = rec.next {
		ids = append(ids, rec.id)
	}
	return ids
}

// PendingCount reports how many tracked challenges are pending.
func (l *WAFChallengeLedger) PendingCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pending
}

// PassedCount reports how many tracked challenges passed.
func (l *WAFChallengeLedger) PassedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.passed
}

// FailedCount reports how many tracked challenges failed or expired.
func (l *WAFChallengeLedger) FailedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failed + l.expired
}

// Bytes reports the retained token bytes of the instance.
func (l *WAFChallengeLedger) Bytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bytes
}

// Budget reports the current token byte budget.
func (l *WAFChallengeLedger) Budget() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.ByteBudget
}

// SetBudget replaces the token byte budget after validating it.
func (l *WAFChallengeLedger) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the failed challenge retention count after validating
// it.
func (l *WAFChallengeLedger) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.RetainFailed = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (l *WAFChallengeLedger) Checkpoint() (Watermark, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.generation++
	l.mark = Watermark{
		Generation: l.generation,
		Challenges: len(l.challenges),
		Clients:    len(l.byClient),
		Bytes:      l.bytes,
	}
	l.marked = true
	return l.mark, nil
}

// Watermark reports the current checkpoint marker.
func (l *WAFChallengeLedger) Watermark() (Watermark, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mark, l.marked
}

// Generation reports the current checkpoint generation.
func (l *WAFChallengeLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats reports the counters of the instance.
func (l *WAFChallengeLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()

	stats := l.stats
	stats.Challenges = len(l.challenges)
	stats.Clients = len(l.byClient)
	stats.Bytes = l.bytes
	stats.Generation = l.generation
	return stats
}

const (
	snapshotMagic   = "WCLS"
	snapshotVersion = uint64(1)
)

// Snapshot exports an opaque copy of the whole instance. Only records are
// serialized; every derived index is rebuilt from them during Restore.
func (l *WAFChallengeLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]*challengeRecord, 0, len(l.challenges))
	for _, rec := range l.challenges {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })

	buf := make([]byte, 0, 128+len(records)*80)
	buf = append(buf, snapshotMagic...)
	buf = appendUvarint(buf, snapshotVersion)
	buf = appendUvarint(buf, uint64(l.cfg.MaxChallenges))
	buf = appendUvarint(buf, uint64(l.cfg.MaxClients))
	buf = appendUvarint(buf, uint64(l.cfg.MaxTokenBytes))
	buf = appendUvarint(buf, uint64(l.cfg.BatchLimit))
	buf = appendUvarint(buf, uint64(l.cfg.RetainFailed))
	buf = appendUvarint(buf, uint64(l.cfg.ByteBudget))
	buf = appendUvarint(buf, l.generation)
	buf = appendUvarint(buf, l.seq)
	buf = appendUvarint(buf, l.termSeq)
	buf = appendUvarint(buf, uint64(l.stats.Issued))
	buf = appendUvarint(buf, uint64(l.stats.Passed))
	buf = appendUvarint(buf, uint64(l.stats.Failed))
	buf = appendUvarint(buf, uint64(l.stats.Expired))
	buf = appendUvarint(buf, uint64(l.stats.Purged))
	buf = appendUvarint(buf, uint64(l.stats.Restored))
	buf = appendUvarint(buf, uint64(l.stats.Batches))
	buf = appendUvarint(buf, l.mark.Generation)
	buf = appendUvarint(buf, uint64(l.mark.Challenges))
	buf = appendUvarint(buf, uint64(l.mark.Clients))
	buf = appendUvarint(buf, uint64(l.mark.Bytes))
	if l.marked {
		buf = append(buf, 1)
	} else {
		buf = append(buf, 0)
	}
	buf = appendUvarint(buf, uint64(len(records)))
	for _, rec := range records {
		buf = append(buf, statusCode(rec.status))
		buf = appendString(buf, rec.id)
		buf = appendString(buf, rec.bucket.clientID)
		buf = appendString(buf, rec.nonce)
		buf = appendString(buf, rec.reason)
		buf = appendUvarint(buf, uint64(rec.bytes))
		buf = appendUvarint(buf, rec.seq)
		buf = appendUvarint(buf, rec.termSeq)
	}

	checksum := fnv64(buf)
	checksumOffset := len(buf)
	buf = append(buf, 0, 0, 0, 0, 0, 0, 0, 0)
	binary.LittleEndian.PutUint64(buf[checksumOffset:], checksum)
	return buf, nil
}

// Restore replaces the instance state with a snapshot.
func (l *WAFChallengeLedger) Restore(data []byte) error {
	state, err := parseSnapshot(data)
	if err != nil {
		return ErrCorruptSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = state.cfg
	l.generation = state.generation
	l.seq = state.seq
	l.termSeq = state.termSeq
	l.challenges = state.challenges
	l.nonces = state.nonces
	l.byClient = state.byClient
	l.pending = state.pending
	l.passed = state.passed
	l.failed = state.failed
	l.expired = state.expired
	l.bytes = state.bytes
	l.termHead = state.termHead
	l.termTail = state.termTail
	l.terminal = state.terminal
	l.stats = state.stats
	l.stats.Restored++
	l.mark = state.mark
	l.marked = state.marked
	return nil
}

type restoredState struct {
	cfg        Config
	generation uint64
	seq        uint64
	termSeq    uint64
	challenges map[string]*challengeRecord
	nonces     map[string]*challengeRecord
	byClient   map[string]*clientBucket
	pending    int
	passed     int
	failed     int
	expired    int
	bytes      int
	termHead   *challengeRecord
	termTail   *challengeRecord
	terminal   int
	stats      Stats
	mark       Watermark
	marked     bool
}

type decodedRecord struct {
	id       string
	clientID string
	nonce    string
	status   string
	reason   string
	bytes    int
	seq      uint64
	termSeq  uint64
}

type snapshotReader struct {
	data []byte
	off  int
}

func parseSnapshot(data []byte) (*restoredState, error) {
	if len(data) < len(snapshotMagic)+8 {
		return nil, ErrCorruptSnapshot
	}
	payload := data[:len(data)-8]
	want := binary.LittleEndian.Uint64(data[len(data)-8:])
	if fnv64(payload) != want {
		return nil, ErrCorruptSnapshot
	}
	r := &snapshotReader{data: payload}
	if len(payload) < len(snapshotMagic) || string(payload[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrCorruptSnapshot
	}
	r.off = len(snapshotMagic)
	version, err := r.uvarint()
	if err != nil || version != snapshotVersion {
		return nil, ErrCorruptSnapshot
	}

	cfg, err := readConfig(r)
	if err != nil || !validConfig(cfg) {
		return nil, ErrCorruptSnapshot
	}
	generation, err := r.uvarint()
	if err != nil || generation == 0 {
		return nil, ErrCorruptSnapshot
	}
	seq, err := r.uvarint()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}
	termSeq, err := r.uvarint()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}

	var stats Stats
	if stats.Issued, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Passed, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Failed, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Expired, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Purged, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Restored, err = r.intField(); err != nil {
		return nil, err
	}
	if stats.Batches, err = r.intField(); err != nil {
		return nil, err
	}

	var mark Watermark
	if mark.Generation, err = r.uvarint(); err != nil {
		return nil, err
	}
	if mark.Challenges, err = r.intField(); err != nil {
		return nil, err
	}
	if mark.Clients, err = r.intField(); err != nil {
		return nil, err
	}
	if mark.Bytes, err = r.intField(); err != nil {
		return nil, err
	}
	markedByte, err := r.byteField()
	if err != nil || (markedByte != 0 && markedByte != 1) {
		return nil, ErrCorruptSnapshot
	}
	marked := markedByte == 1
	if marked && (mark.Generation == 0 || mark.Generation > generation) {
		return nil, ErrCorruptSnapshot
	}

	count, err := r.uvarint()
	if err != nil || count > uint64(len(r.data)-r.off)/8 {
		return nil, ErrCorruptSnapshot
	}
	capacity := int(count)
	if capacity > 1<<20 {
		capacity = 1 << 20
	}
	decoded := make([]decodedRecord, 0, capacity)
	for i := uint64(0); i < count; i++ {
		statusByte, err := r.byteField()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		status, ok := statusFromCode(statusByte)
		if !ok {
			return nil, ErrCorruptSnapshot
		}
		id, err := r.stringField()
		if err != nil || id == "" {
			return nil, ErrCorruptSnapshot
		}
		clientID, err := r.stringField()
		if err != nil || clientID == "" {
			return nil, ErrCorruptSnapshot
		}
		nonce, err := r.stringField()
		if err != nil || nonce == "" {
			return nil, ErrCorruptSnapshot
		}
		reason, err := r.stringField()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		recordBytes, err := r.intField()
		if err != nil || recordBytes <= 0 {
			return nil, ErrCorruptSnapshot
		}
		recordSeq, err := r.uvarint()
		if err != nil || recordSeq == 0 {
			return nil, ErrCorruptSnapshot
		}
		recordTermSeq, err := r.uvarint()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		switch status {
		case StatusFailed, StatusExpired:
			if recordTermSeq == 0 {
				return nil, ErrCorruptSnapshot
			}
		default:
			if recordTermSeq != 0 {
				return nil, ErrCorruptSnapshot
			}
		}
		if status == StatusFailed && reason == "" {
			return nil, ErrCorruptSnapshot
		}
		decoded = append(decoded, decodedRecord{
			id:       id,
			clientID: clientID,
			nonce:    nonce,
			status:   status,
			reason:   reason,
			bytes:    recordBytes,
			seq:      recordSeq,
			termSeq:  recordTermSeq,
		})
	}
	if r.off != len(r.data) {
		return nil, ErrCorruptSnapshot
	}

	sort.Slice(decoded, func(i, j int) bool { return decoded[i].seq < decoded[j].seq })

	records := make([]challengeRecord, len(decoded))
	challenges := make(map[string]*challengeRecord, len(decoded))
	nonces := make(map[string]*challengeRecord, len(decoded))
	byClient := make(map[string]*clientBucket, len(decoded))
	state := &restoredState{
		cfg:        cfg,
		generation: generation,
		seq:        seq,
		termSeq:    termSeq,
		challenges: challenges,
		nonces:     nonces,
		byClient:   byClient,
		stats:      stats,
		mark:       mark,
		marked:     marked,
	}
	terminals := make([]*challengeRecord, 0, len(decoded))
	var maxSeq, maxTermSeq uint64
	for i := range decoded {
		d := &decoded[i]
		rec := &records[i]
		rec.id = d.id
		rec.nonce = d.nonce
		rec.status = d.status
		rec.reason = d.reason
		rec.bytes = d.bytes
		rec.seq = d.seq
		rec.termSeq = d.termSeq
		if _, exists := challenges[rec.id]; exists {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := nonces[rec.nonce]; exists {
			return nil, ErrCorruptSnapshot
		}
		bucket := byClient[d.clientID]
		if bucket == nil {
			bucket = &clientBucket{clientID: d.clientID}
			byClient[d.clientID] = bucket
		}
		rec.bucket = bucket
		rec.prev = bucket.tail
		if bucket.tail != nil {
			bucket.tail.next = rec
		} else {
			bucket.head = rec
		}
		bucket.tail = rec
		challenges[rec.id] = rec
		nonces[rec.nonce] = rec
		bucket.challenges++
		bucket.bytes += rec.bytes
		state.bytes += rec.bytes
		switch rec.status {
		case StatusPending:
			bucket.pending++
			state.pending++
		case StatusPassed:
			bucket.passed++
			state.passed++
		case StatusFailed:
			bucket.failed++
			state.failed++
			terminals = append(terminals, rec)
		case StatusExpired:
			bucket.expired++
			state.expired++
			terminals = append(terminals, rec)
		}
		if rec.seq > maxSeq {
			maxSeq = rec.seq
		}
		if rec.termSeq > maxTermSeq {
			maxTermSeq = rec.termSeq
		}
	}
	if seq < maxSeq || termSeq < maxTermSeq {
		return nil, ErrCorruptSnapshot
	}

	sort.Slice(terminals, func(i, j int) bool { return terminals[i].termSeq < terminals[j].termSeq })
	for i, rec := range terminals {
		if i > 0 {
			if terminals[i-1].termSeq == rec.termSeq {
				return nil, ErrCorruptSnapshot
			}
			terminals[i-1].termNext = rec
			rec.termPrev = terminals[i-1]
		}
	}
	if len(terminals) > 0 {
		state.termHead = terminals[0]
		state.termTail = terminals[len(terminals)-1]
	}
	state.terminal = len(terminals)
	return state, nil
}

func readConfig(r *snapshotReader) (Config, error) {
	maxChallenges, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	maxClients, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	maxTokenBytes, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	batchLimit, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	retainFailed, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	byteBudget, err := r.intField()
	if err != nil {
		return Config{}, err
	}
	return Config{
		MaxChallenges: maxChallenges,
		MaxClients:    maxClients,
		MaxTokenBytes: maxTokenBytes,
		BatchLimit:    batchLimit,
		RetainFailed:  retainFailed,
		ByteBudget:    byteBudget,
	}, nil
}

func (r *snapshotReader) uvarint() (uint64, error) {
	if r.off < 0 || r.off >= len(r.data) {
		return 0, ErrCorruptSnapshot
	}
	value, size := binary.Uvarint(r.data[r.off:])
	if size <= 0 {
		return 0, ErrCorruptSnapshot
	}
	r.off += size
	return value, nil
}

func (r *snapshotReader) intField() (int, error) {
	value, err := r.uvarint()
	if err != nil {
		return 0, err
	}
	if value > uint64(maxInt()) {
		return 0, ErrCorruptSnapshot
	}
	return int(value), nil
}

func (r *snapshotReader) byteField() (byte, error) {
	if r.off < 0 || r.off >= len(r.data) {
		return 0, ErrCorruptSnapshot
	}
	value := r.data[r.off]
	r.off++
	return value, nil
}

func (r *snapshotReader) stringField() (string, error) {
	length, err := r.uvarint()
	if err != nil {
		return "", err
	}
	remaining := len(r.data) - r.off
	if length > uint64(remaining) {
		return "", ErrCorruptSnapshot
	}
	value := string(r.data[r.off : r.off+int(length)])
	r.off += int(length)
	return value, nil
}

func appendUvarint(dst []byte, value uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], value)
	return append(dst, buf[:n]...)
}

func appendString(dst []byte, value string) []byte {
	dst = appendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func statusCode(status string) byte {
	switch status {
	case StatusPending:
		return 0
	case StatusPassed:
		return 1
	case StatusFailed:
		return 2
	case StatusExpired:
		return 3
	default:
		return 0xff
	}
}

func statusFromCode(code byte) (string, bool) {
	switch code {
	case 0:
		return StatusPending, true
	case 1:
		return StatusPassed, true
	case 2:
		return StatusFailed, true
	case 3:
		return StatusExpired, true
	default:
		return "", false
	}
}

func fnv64(data []byte) uint64 {
	hash := uint64(14695981039346656037)
	for _, b := range data {
		hash ^= uint64(b)
		hash *= 1099511628211
	}
	return hash
}

func maxInt() int {
	return int(^uint(0) >> 1)
}
