package task

import (
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the WAF bot score ledger.
var (
	ErrInvalidInput    = errors.New("invalid input")
	ErrClientQuota     = errors.New("client quota exhausted")
	ErrSignalQuota     = errors.New("signal quota exhausted")
	ErrByteBudget      = errors.New("note budget exhausted")
	ErrClientMissing   = errors.New("client not tracked")
	ErrSignalMissing   = errors.New("signal not tracked")
	ErrAlreadyBlocked  = errors.New("client already blocked")
	ErrNotBlocked      = errors.New("client not blocked")
	ErrCorruptSnapshot = errors.New("malformed snapshot")
)

// Lifecycle states of one scored client.
const (
	StatusActive  = "active"
	StatusBlocked = "blocked"
)

// Config bounds one bot score ledger instance.
type Config struct {
	MaxClients    int
	MaxSignals    int
	MaxNoteBytes  int
	BatchLimit    int
	RetainBlocked int
	ByteBudget    int
}

// Stats counts the activity of one bot score ledger instance.
type Stats struct {
	Clients    int
	Scores     int
	Events     int
	Created    int
	Duplicates int
	Blocked    int
	Unblocked  int
	Purged     int
	Dropped    int
	Restored   int
	Batches    int
	Bytes      int
	Generation uint64
}

// ScoreInput is one client score reported by a WAF sensor.
type ScoreInput struct {
	Client  string
	Signal  string
	Verdict string
	Score   int
	Note    string
}

// ScoreReceipt is the disposition of one reported score.
type ScoreReceipt struct {
	ScoreID   string
	Duplicate bool
	Hits      int
	Score     int
	Verdict   string
	Bytes     int
}

// BatchResult summarises one batch score call.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Clients    int
	Scores     int
	Receipts   []ScoreReceipt
}

// ScoreRecord is the externally visible shape of one tracked score.
type ScoreRecord struct {
	ID      string
	Client  string
	Signal  string
	Verdict string
	Score   int
	Hits    int
	Bytes   int
}

// ClientView is the externally visible aggregate of one tracked client.
type ClientView struct {
	Client      string
	Status      string
	Reason      string
	Scores      int
	Events      int
	MaxScore    int
	LastVerdict string
	Bytes       int
}

// BlockVerdict is the outcome of one block or unblock request.
type BlockVerdict struct {
	Client    string
	Status    string
	Blocked   bool
	Unblocked bool
	Reason    string
	Scores    int
	Bytes     int
}

// PurgeResult reports how much one cleanup removed.
type PurgeResult struct {
	Dropped int
	Bytes   int
	Clients int
}

// SignalBucket is the visible aggregate of one signal group in the signal
// index.
type SignalBucket struct {
	Signal  string
	Clients int
	Scores  int
	Blocked int
	Bytes   int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Clients    int
	Scores     int
	Bytes      int
}

// scoreKey is the immutable identity of one folded score. A struct key keeps
// client and signal independent of separators or embedded NUL bytes.
type scoreKey struct {
	client string
	signal string
}

// scoreRecord is the private state of one tracked score. The four link fields
// form doubly linked client and signal membership lists without allocating
// one nested map per client or signal.
type scoreRecord struct {
	id         string
	client     string
	signal     string
	verdict    string
	score      int
	hits       int
	bytes      int
	seq        uint64
	clientPrev *scoreRecord
	clientNext *scoreRecord
	signalPrev *scoreRecord
	signalNext *scoreRecord
}

// clientState is the private aggregate of one tracked client.
type clientState struct {
	client      string
	status      string
	reason      string
	scores      int
	events      int
	maxScore    int
	lastVerdict string
	bytes       int
	blockSeq    uint64
	blockPrev   *clientState
	blockNext   *clientState
	scoreHead   *scoreRecord
	scoreTail   *scoreRecord
}

// signalGroup is the mutable index aggregate for one signal. Because one
// client/signal pair has exactly one record, count is both score count and
// distinct client count.
type signalGroup struct {
	signal string
	head   *scoreRecord
	tail   *scoreRecord
	count  int
	bytes  int
}

// BotScoreLedger keeps client scores, the signal index that groups them, the
// client aggregates and one shared note budget.
type BotScoreLedger struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	blockSeq   uint64
	blocked    int

	scores   map[scoreKey]*scoreRecord
	clients  map[string]*clientState
	signals  map[string]*signalGroup
	verdicts map[string]int

	blockHead *clientState
	blockTail *clientState

	stats  Stats
	mark   Watermark
	marked bool
}

// NewBotScoreLedger builds an empty ledger with the given bounds.
func NewBotScoreLedger(cfg Config) *BotScoreLedger {
	return &BotScoreLedger{
		cfg:        cfg,
		generation: 1,
		stats:      Stats{Generation: 1},
		scores:     make(map[scoreKey]*scoreRecord),
		clients:    make(map[string]*clientState),
		signals:    make(map[string]*signalGroup),
		verdicts:   make(map[string]int),
	}
}

// Config returns the bounds the instance was built with.
func (l *BotScoreLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds after validating them.
func (l *BotScoreLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// Score records one reported client score, folding repeat reports of the same
// client and signal into the already tracked score.
func (l *BotScoreLedger) Score(in ScoreInput) (ScoreReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.scoreLocked(in)
}

// ScoreBatch records a run of client scores in one call.
func (l *BotScoreLedger) ScoreBatch(items []ScoreInput) (BatchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(items) > l.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}
	for _, in := range items {
		if !validScoreInput(in, l.cfg.MaxNoteBytes) {
			return BatchResult{}, ErrInvalidInput
		}
	}
	if err := l.checkBatchQuotaLocked(items); err != nil {
		return BatchResult{}, err
	}

	result := BatchResult{
		Submitted: len(items),
		Receipts:  make([]ScoreReceipt, 0, len(items)),
	}
	for _, in := range items {
		receipt, err := l.scoreLocked(in)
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
	result.Clients = len(l.clients)
	result.Scores = len(l.scores)
	l.stats.Batches++
	return result, nil
}

// Block marks one tracked client as blocked with the given reason.
func (l *BotScoreLedger) Block(client, reason string) (BlockVerdict, error) {
	if client == "" || reason == "" {
		return BlockVerdict{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	current, ok := l.clients[client]
	if !ok {
		return BlockVerdict{}, ErrClientMissing
	}
	if current.status == StatusBlocked {
		return BlockVerdict{}, ErrAlreadyBlocked
	}

	l.blockSeq++
	current.status = StatusBlocked
	current.reason = reason
	current.blockSeq = l.blockSeq
	l.appendBlockedTailLocked(current)
	l.blocked++
	l.stats.Blocked++

	return BlockVerdict{
		Client:  client,
		Status:  StatusBlocked,
		Blocked: true,
		Reason:  reason,
		Scores:  current.scores,
		Bytes:   current.bytes,
	}, nil
}

// Unblock marks one blocked client as active again.
func (l *BotScoreLedger) Unblock(client string) (BlockVerdict, error) {
	if client == "" {
		return BlockVerdict{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	current, ok := l.clients[client]
	if !ok {
		return BlockVerdict{}, ErrClientMissing
	}
	if current.status != StatusBlocked {
		return BlockVerdict{}, ErrNotBlocked
	}

	l.removeBlockedLinkLocked(current)
	current.status = StatusActive
	current.reason = ""
	current.blockSeq = 0
	l.blocked--
	l.stats.Unblocked++

	return BlockVerdict{
		Client:    client,
		Status:    StatusActive,
		Unblocked: true,
		Reason:    "",
		Scores:    current.scores,
		Bytes:     current.bytes,
	}, nil
}

// PurgeBlocked drops the oldest blocked clients beyond the retention count.
func (l *BotScoreLedger) PurgeBlocked(keep int) (PurgeResult, error) {
	if keep < 0 {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if keep >= l.blocked {
		return PurgeResult{}, nil
	}

	result := PurgeResult{}
	nextClient := l.blockHead
	for removed := 0; removed < l.blocked-keep; removed++ {
		if nextClient == nil {
			break
		}
		current := nextClient
		nextClient = current.blockNext

		scores, noteBytes := l.deleteClientLocked(current)
		result.Dropped += scores
		result.Bytes += noteBytes
		result.Clients++
	}

	l.blockHead = nextClient
	if nextClient != nil {
		nextClient.blockPrev = nil
	} else {
		l.blockTail = nil
	}

	l.blocked -= result.Clients
	l.stats.Purged += result.Dropped
	return result, nil
}

// DropSignal drops every score tracked under one signal.
func (l *BotScoreLedger) DropSignal(signal string) (PurgeResult, error) {
	if signal == "" {
		return PurgeResult{}, ErrInvalidInput
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	group, ok := l.signals[signal]
	if !ok {
		return PurgeResult{}, ErrSignalMissing
	}

	result := PurgeResult{}
	affectedClients := make(map[string]struct{})
	for record := group.head; record != nil; {
		nextRecord := record.signalNext
		affectedClients[record.client] = struct{}{}
		l.removeScoreLocked(record)
		result.Dropped++
		result.Bytes += record.bytes
		l.stats.Dropped++
		record = nextRecord
	}

	for clientName := range affectedClients {
		current := l.clients[clientName]
		if current == nil {
			continue
		}
		if current.scoreHead == nil {
			if current.status == StatusBlocked {
				l.removeBlockedLinkLocked(current)
				l.blocked--
			}
			delete(l.clients, clientName)
			l.stats.Clients--
			result.Clients++
			continue
		}

		current.scores = 0
		current.bytes = 0
		maxScore := -1
		var newest *scoreRecord
		for record := current.scoreHead; record != nil; record = record.clientNext {
			current.scores++
			current.bytes += record.bytes
			if record.score > maxScore {
				maxScore = record.score
			}
			if newest == nil || record.seq > newest.seq {
				newest = record
			}
		}
		current.maxScore = maxScore
		if newest != nil {
			current.lastVerdict = newest.verdict
		}
	}

	return result, nil
}

// Client reports one tracked client aggregate.
func (l *BotScoreLedger) Client(client string) (ClientView, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	current, ok := l.clients[client]
	if !ok {
		return ClientView{}, false
	}
	return ClientView{
		Client:      current.client,
		Status:      current.status,
		Reason:      current.reason,
		Scores:      current.scores,
		Events:      current.events,
		MaxScore:    current.maxScore,
		LastVerdict: current.lastVerdict,
		Bytes:       current.bytes,
	}, true
}

// Lookup reports the score folded from one client and signal.
func (l *BotScoreLedger) Lookup(client, signal string) (ScoreRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, ok := l.scores[scoreKey{client: client, signal: signal}]
	if !ok {
		return ScoreRecord{}, false
	}
	return ScoreRecord{
		ID:      record.id,
		Client:  record.client,
		Signal:  record.signal,
		Verdict: record.verdict,
		Score:   record.score,
		Hits:    record.hits,
		Bytes:   record.bytes,
	}, true
}

// ClientIDs reports the tracked client identifiers in lexical order.
func (l *BotScoreLedger) ClientIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := make([]string, 0, len(l.clients))
	for client := range l.clients {
		ids = append(ids, client)
	}
	sort.Strings(ids)
	return ids
}

// SignalBucket reports the index aggregate of one signal.
func (l *BotScoreLedger) SignalBucket(signal string) (SignalBucket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	group, ok := l.signals[signal]
	if !ok {
		return SignalBucket{}, false
	}

	bucket := SignalBucket{
		Signal:  signal,
		Clients: group.count,
		Scores:  group.count,
		Bytes:   group.bytes,
	}
	for record := group.head; record != nil; record = record.signalNext {
		if client := l.clients[record.client]; client != nil && client.status == StatusBlocked {
			bucket.Blocked++
		}
	}
	return bucket, true
}

// Signals reports the signal names present in the index in lexical order.
func (l *BotScoreLedger) Signals() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	names := make([]string, 0, len(l.signals))
	for signal := range l.signals {
		names = append(names, signal)
	}
	sort.Strings(names)
	return names
}

// VerdictCount reports how many tracked scores carry one verdict.
func (l *BotScoreLedger) VerdictCount(verdict string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.verdicts[verdict]
}

// BlockedCount reports how many tracked clients are blocked.
func (l *BotScoreLedger) BlockedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.blocked
}

// ClientCount reports how many clients are tracked.
func (l *BotScoreLedger) ClientCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.clients)
}

// ScoreCount reports how many distinct scores are tracked.
func (l *BotScoreLedger) ScoreCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.scores)
}

// Bytes reports the retained note bytes of the instance.
func (l *BotScoreLedger) Bytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Bytes
}

// Budget reports the current note byte budget.
func (l *BotScoreLedger) Budget() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.ByteBudget
}

// SetBudget replaces the note byte budget after validating it.
func (l *BotScoreLedger) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.ByteBudget = bytes
	return nil
}

// SetRetention replaces the blocked client retention count after validating
// it.
func (l *BotScoreLedger) SetRetention(keep int) error {
	if keep <= 0 {
		return ErrInvalidInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg.RetainBlocked = keep
	return nil
}

// Checkpoint advances the instance generation and returns the new marker.
func (l *BotScoreLedger) Checkpoint() (Watermark, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.generation++
	l.stats.Generation = l.generation
	l.mark = Watermark{
		Generation: l.generation,
		Clients:    len(l.clients),
		Scores:     len(l.scores),
		Bytes:      l.stats.Bytes,
	}
	l.marked = true
	return l.mark, nil
}

// Watermark reports the current checkpoint marker.
func (l *BotScoreLedger) Watermark() (Watermark, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mark, l.marked
}

// Generation reports the current checkpoint generation.
func (l *BotScoreLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats reports the counters of the instance.
func (l *BotScoreLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

func validConfig(cfg Config) bool {
	return cfg.MaxClients > 0 &&
		cfg.MaxSignals > 0 &&
		cfg.MaxNoteBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.RetainBlocked > 0 &&
		cfg.ByteBudget > 0
}

func validScoreInput(in ScoreInput, maxNoteBytes int) bool {
	return in.Client != "" &&
		in.Signal != "" &&
		in.Verdict != "" &&
		in.Score >= 0 &&
		in.Score <= 100 &&
		len(in.Note) <= maxNoteBytes
}

func scoreReceiptFromRecord(record *scoreRecord, duplicate bool) ScoreReceipt {
	return ScoreReceipt{
		ScoreID:   record.id,
		Duplicate: duplicate,
		Hits:      record.hits,
		Score:     record.score,
		Verdict:   record.verdict,
		Bytes:     record.bytes,
	}
}

func (l *BotScoreLedger) scoreLocked(in ScoreInput) (ScoreReceipt, error) {
	if !validScoreInput(in, l.cfg.MaxNoteBytes) {
		return ScoreReceipt{}, ErrInvalidInput
	}

	key := scoreKey{client: in.Client, signal: in.Signal}
	if record, ok := l.scores[key]; ok {
		record.hits++
		if client := l.clients[in.Client]; client != nil {
			client.events++
		}
		l.stats.Events++
		l.stats.Duplicates++
		return scoreReceiptFromRecord(record, true), nil
	}

	noteBytes := len(in.Note)
	client, clientExists := l.clients[in.Client]
	if !clientExists && len(l.clients) >= l.cfg.MaxClients {
		return ScoreReceipt{}, ErrClientQuota
	}
	group, signalExists := l.signals[in.Signal]
	if !signalExists && len(l.signals) >= l.cfg.MaxSignals {
		return ScoreReceipt{}, ErrSignalQuota
	}
	if l.stats.Bytes+noteBytes > l.cfg.ByteBudget {
		return ScoreReceipt{}, ErrByteBudget
	}

	l.seq++
	record := &scoreRecord{
		id:      "score-" + strconv.FormatUint(l.seq, 10),
		client:  in.Client,
		signal:  in.Signal,
		verdict: in.Verdict,
		score:   in.Score,
		hits:    1,
		bytes:   noteBytes,
		seq:     l.seq,
	}
	l.scores[key] = record
	l.verdicts[in.Verdict]++
	l.stats.Scores++
	l.stats.Events++
	l.stats.Created++
	l.stats.Bytes += noteBytes

	if !clientExists {
		client = &clientState{
			client:      in.Client,
			status:      StatusActive,
			scores:      1,
			events:      1,
			maxScore:    in.Score,
			lastVerdict: in.Verdict,
			bytes:       noteBytes,
		}
		l.clients[in.Client] = client
		l.stats.Clients++
	} else {
		client.scores++
		client.events++
		if in.Score > client.maxScore {
			client.maxScore = in.Score
		}
		client.lastVerdict = in.Verdict
		client.bytes += noteBytes
	}
	appendClientScoreTailLocked(client, record)

	if !signalExists {
		group = &signalGroup{signal: in.Signal}
		l.signals[in.Signal] = group
	}
	appendSignalScoreTailLocked(group, record)

	return scoreReceiptFromRecord(record, false), nil
}

func (l *BotScoreLedger) checkBatchQuotaLocked(items []ScoreInput) error {
	pendingClients := make(map[string]struct{})
	pendingSignals := make(map[string]struct{})
	pendingKeys := make(map[scoreKey]struct{})
	pendingBytes := 0

	for _, in := range items {
		key := scoreKey{client: in.Client, signal: in.Signal}
		if _, exists := l.scores[key]; exists {
			continue
		}
		if _, pending := pendingKeys[key]; pending {
			continue
		}
		pendingKeys[key] = struct{}{}

		if _, clientExists := l.clients[in.Client]; !clientExists {
			if _, pending := pendingClients[in.Client]; !pending {
				if len(l.clients)+len(pendingClients) >= l.cfg.MaxClients {
					return ErrClientQuota
				}
				pendingClients[in.Client] = struct{}{}
			}
		}

		if _, signalExists := l.signals[in.Signal]; !signalExists {
			if _, pending := pendingSignals[in.Signal]; !pending {
				if len(l.signals)+len(pendingSignals) >= l.cfg.MaxSignals {
					return ErrSignalQuota
				}
				pendingSignals[in.Signal] = struct{}{}
			}
		}

		noteBytes := len(in.Note)
		if l.stats.Bytes+pendingBytes+noteBytes > l.cfg.ByteBudget {
			return ErrByteBudget
		}
		pendingBytes += noteBytes
	}
	return nil
}

func (l *BotScoreLedger) appendBlockedTailLocked(current *clientState) {
	current.blockPrev = l.blockTail
	current.blockNext = nil
	if l.blockTail != nil {
		l.blockTail.blockNext = current
	} else {
		l.blockHead = current
	}
	l.blockTail = current
}

func (l *BotScoreLedger) removeBlockedLinkLocked(current *clientState) {
	if current.blockPrev != nil {
		current.blockPrev.blockNext = current.blockNext
	} else {
		l.blockHead = current.blockNext
	}
	if current.blockNext != nil {
		current.blockNext.blockPrev = current.blockPrev
	} else {
		l.blockTail = current.blockPrev
	}
	current.blockPrev = nil
	current.blockNext = nil
}

func appendClientScoreTailLocked(client *clientState, record *scoreRecord) {
	record.clientPrev = client.scoreTail
	record.clientNext = nil
	if client.scoreTail != nil {
		client.scoreTail.clientNext = record
	} else {
		client.scoreHead = record
	}
	client.scoreTail = record
}

func appendSignalScoreTailLocked(group *signalGroup, record *scoreRecord) {
	record.signalPrev = group.tail
	record.signalNext = nil
	if group.tail != nil {
		group.tail.signalNext = record
	} else {
		group.head = record
	}
	group.tail = record
	group.count++
	group.bytes += record.bytes
}

func (l *BotScoreLedger) removeScoreLocked(record *scoreRecord) {
	key := scoreKey{client: record.client, signal: record.signal}
	delete(l.scores, key)

	if client := l.clients[record.client]; client != nil {
		if record.clientPrev != nil {
			record.clientPrev.clientNext = record.clientNext
		} else {
			client.scoreHead = record.clientNext
		}
		if record.clientNext != nil {
			record.clientNext.clientPrev = record.clientPrev
		} else {
			client.scoreTail = record.clientPrev
		}
	}

	if group := l.signals[record.signal]; group != nil {
		if record.signalPrev != nil {
			record.signalPrev.signalNext = record.signalNext
		} else {
			group.head = record.signalNext
		}
		if record.signalNext != nil {
			record.signalNext.signalPrev = record.signalPrev
		} else {
			group.tail = record.signalPrev
		}
		group.count--
		group.bytes -= record.bytes
		if group.count == 0 {
			delete(l.signals, record.signal)
		}
	}

	if verdictCount := l.verdicts[record.verdict] - 1; verdictCount > 0 {
		l.verdicts[record.verdict] = verdictCount
	} else {
		delete(l.verdicts, record.verdict)
	}

	l.stats.Scores--
	l.stats.Bytes -= record.bytes

	record.clientPrev = nil
	record.clientNext = nil
	record.signalPrev = nil
	record.signalNext = nil
}

func (l *BotScoreLedger) deleteClientLocked(current *clientState) (int, int) {
	removedScores := 0
	removedBytes := 0
	for record := current.scoreHead; record != nil; {
		nextRecord := record.clientNext
		l.removeScoreLocked(record)
		removedScores++
		removedBytes += record.bytes
		record = nextRecord
	}

	delete(l.clients, current.client)
	l.stats.Clients--
	return removedScores, removedBytes
}
