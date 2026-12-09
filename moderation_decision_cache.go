// Package task implements a policy-generation-bound cache of moderation
// decisions with an appeal table and a byte budget.
//
// Every cached decision is stamped with the policy generation that produced
// it. Rotating the policy advances the generation and removes every cached
// decision, so a decision from an older generation can never be served again.
// A decision occupies its recorded byte size until it is evicted, appealed or
// removed by a rotation. Appeals are recorded separately and survive policy
// rotation, while the decision they challenge is removed and its bytes are
// returned. A successful Restore validates a snapshot completely and replaces
// the whole cache atomically; decisions carrying a generation other than the
// snapshot generation are rejected instead of being revived.
package task

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// Errors reported while validating configuration, deciding content, filing
// appeals, rotating policy, evicting entries, changing budgets and restoring
// snapshots.
var (
	ErrModerationConfig          = errors.New("moderation decision cache: invalid configuration")
	ErrBlankContentID            = errors.New("moderation decision cache: blank content identifier")
	ErrContentNotDecided         = errors.New("moderation decision cache: content has no cached decision")
	ErrContentAlreadyCached      = errors.New("moderation decision cache: content already has a cached decision")
	ErrInvalidPayloadSize        = errors.New("moderation decision cache: invalid content size")
	ErrDecisionByteBudget        = errors.New("moderation decision cache: byte budget exhausted")
	ErrDecisionEntryLimit        = errors.New("moderation decision cache: entry limit reached")
	ErrInvalidVerdict            = errors.New("moderation decision cache: invalid verdict")
	ErrInvalidByteBudget         = errors.New("moderation decision cache: invalid byte budget")
	ErrStalePolicyGeneration     = errors.New("moderation decision cache: stale policy generation")
	ErrAppealAlreadyFiled        = errors.New("moderation decision cache: appeal already filed")
	ErrAppealWindowClosed        = errors.New("moderation decision cache: appeal window closed")
	ErrClockWentBackwards        = errors.New("moderation decision cache: clock moved backwards")
	ErrMalformedDecisionSnapshot = errors.New("moderation decision cache: malformed snapshot")
)

// Verdicts produced by the built-in policy. A content identifier beginning
// with block- or block: is blocked, one beginning with review- or review: is
// sent to review, and every other identifier is allowed.
const (
	VerdictAllow  = "allow"
	VerdictReview = "review"
	VerdictBlock  = "block"
)

// DecisionSnapshotVersion is the only snapshot encoding a restore accepts.
const DecisionSnapshotVersion = 1

// Config bounds one decision cache. ByteBudget is the maximum sum of recorded
// entry sizes, MaxEntries bounds the decision table, MaxEntryBytes bounds one
// content size and AppealWindow is how long after a decision an appeal is
// accepted. Every field must be positive and MaxEntryBytes must not exceed
// ByteBudget.
type Config struct {
	ByteBudget    int
	MaxEntries    int
	MaxEntryBytes int
	AppealWindow  time.Duration
}

// Decision is one cached moderation result. PolicyGeneration is the policy
// generation that produced the verdict, Bytes is the size charged against the
// byte budget and DecidedAt is the moment the decision was cached.
type Decision struct {
	ContentID        string
	Verdict          string
	PolicyGeneration uint64
	Bytes            int
	DecidedAt        time.Time
}

// Appeal is one recorded challenge to a decision. The challenged decision is
// removed when the appeal is accepted, while the appeal record itself remains
// available to Query and through policy rotations.
type Appeal struct {
	ContentID        string
	Reason           string
	PolicyGeneration uint64
	FiledAt          time.Time
}

// QueryResult is the combined view of one content identifier. HasDecision and
// HasAppeal report which records exist, while CacheBytes and Entries are the
// current cache-wide gauges.
type QueryResult struct {
	Decision    Decision
	HasDecision bool
	Appeal      Appeal
	HasAppeal   bool
	CacheBytes  int
	Entries     int
}

// Eviction reports the bytes returned by one removed decision.
type Eviction struct {
	ContentID     string
	Verdict       string
	ReleasedBytes int
	ByteUsed      int
}

// PolicyState reports the cache gauges after one policy rotation.
type PolicyState struct {
	Generation uint64
	Entries    int
	ByteUsed   int
}

// CacheStats is the cumulative accounting of one cache. Entries and ByteUsed
// are gauges; the remaining fields are monotonic counters. StaleGenerationHits
// must stay zero because a rotation removes every older decision.
type CacheStats struct {
	PolicyGeneration    uint64
	Entries             int
	ByteUsed            int
	ByteBudget          int
	Decisions           uint64
	CacheHits           uint64
	CacheMisses         uint64
	Appeals             uint64
	Evictions           uint64
	Rotations           uint64
	Rejected            uint64
	StaleGenerationHits uint64
}

// DecisionSnapshot is the portable form of one cached decision.
type DecisionSnapshot struct {
	ContentID        string
	Verdict          string
	PolicyGeneration uint64
	Bytes            int
	DecidedAt        time.Time
}

// AppealSnapshot is the portable form of one recorded appeal.
type AppealSnapshot struct {
	ContentID        string
	Reason           string
	PolicyGeneration uint64
	FiledAt          time.Time
}

// CacheSnapshot is a complete, self-contained copy of one cache. Decisions and
// appeals are ordered by content identifier. Every decision must carry the
// snapshot policy generation and the byte total must equal the sum of the
// decision sizes.
type CacheSnapshot struct {
	Version          uint64
	Config           Config
	PolicyGeneration uint64
	ByteUsed         int
	Decisions        []DecisionSnapshot
	Appeals          []AppealSnapshot
	Stats            CacheStats
}

// ModerationDecisionCache owns the decision table, the appeal table, the byte
// budget and the current policy generation. Every mutation is linearised under
// one lock so a decision can never be stamped with a generation other than the
// one that was current when it was admitted.
type ModerationDecisionCache struct {
	mu               sync.Mutex
	cfg              Config
	policyGeneration uint64
	decisions        map[string]Decision
	appeals          map[string]Appeal
	byteUsed         int
	stats            CacheStats
	now              time.Time
}

// NewModerationDecisionCache builds an empty cache at policy generation one
// with empty tables.
func NewModerationDecisionCache(cfg Config) *ModerationDecisionCache {
	stats := CacheStats{
		PolicyGeneration: 1,
		ByteBudget:       cfg.ByteBudget,
	}
	return &ModerationDecisionCache{
		cfg:              cfg,
		policyGeneration: 1,
		decisions:        make(map[string]Decision),
		appeals:          make(map[string]Appeal),
		now:              time.Unix(0, 0),
		stats:            stats,
	}
}

// Config returns the effective cache configuration.
func (c *ModerationDecisionCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure validates and installs a new configuration. Every field must be
// positive, MaxEntryBytes must not exceed ByteBudget, the byte budget must not
// be smaller than the bytes already used and the entry limit must not be
// smaller than the number of cached decisions. A rejected configuration leaves
// the cache unchanged and reports ErrModerationConfig.
func (c *ModerationDecisionCache) Configure(cfg Config) error {
	if !validModerationConfig(cfg) {
		return ErrModerationConfig
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if cfg.ByteBudget < c.byteUsed || cfg.MaxEntries < len(c.decisions) {
		return ErrModerationConfig
	}

	c.cfg = cfg
	c.stats.ByteBudget = cfg.ByteBudget
	return nil
}

// Decide returns the moderation verdict for one content identifier under the
// current policy generation, caching the result on a miss. A blank identifier
// reports ErrBlankContentID. A non-positive size or a size above MaxEntryBytes
// reports ErrInvalidPayloadSize. A miss that would exceed ByteBudget reports
// ErrDecisionByteBudget and a miss that would exceed MaxEntries reports
// ErrDecisionEntryLimit; in both cases no entry is added and no bytes are
// charged. A hit returns the cached decision only while its policy generation
// equals the current generation, so a rotation can never serve an older
// verdict. A successful miss stamps the decision with the generation read
// under the same lock that admits it.
func (c *ModerationDecisionCache) Decide(contentID string, sizeBytes int) (Decision, error) {
	if strings.TrimSpace(contentID) == "" {
		return Decision{}, ErrBlankContentID
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if sizeBytes <= 0 || sizeBytes > c.cfg.MaxEntryBytes {
		return Decision{}, ErrInvalidPayloadSize
	}

	if decision, ok := c.decisions[contentID]; ok {
		if decision.PolicyGeneration == c.policyGeneration {
			c.stats.CacheHits++
			return decision, nil
		}
		// A stale entry can only appear through a malformed external state. It
		// must never be served, and removing it keeps the byte accounting ready
		// for the current-generation miss below.
		delete(c.decisions, contentID)
		c.byteUsed -= decision.Bytes
		if c.byteUsed < 0 {
			c.byteUsed = 0
		}
		c.stats.StaleGenerationHits++
	}

	c.stats.CacheMisses++
	if len(c.decisions) >= c.cfg.MaxEntries {
		c.stats.Rejected++
		return Decision{}, ErrDecisionEntryLimit
	}
	if sizeBytes > c.cfg.ByteBudget-c.byteUsed {
		c.stats.Rejected++
		return Decision{}, ErrDecisionByteBudget
	}

	decision := Decision{
		ContentID:        contentID,
		Verdict:          verdictFor(contentID),
		PolicyGeneration: c.policyGeneration,
		Bytes:            sizeBytes,
		DecidedAt:        c.now,
	}
	c.decisions[contentID] = decision
	c.byteUsed += sizeBytes
	c.stats.Decisions++
	return decision, nil
}

// Appeal records one challenge to a cached decision. A blank identifier
// reports ErrBlankContentID, content without a decision reports
// ErrContentNotDecided and content that already has an appeal reports
// ErrAppealAlreadyFiled. An appeal filed after the configured window has
// elapsed reports ErrAppealWindowClosed. A successful appeal removes the
// decision, returns its bytes to the budget and records the appeal with the
// current policy generation; the decision is no longer visible to Lookup or
// Query.
func (c *ModerationDecisionCache) Appeal(contentID string, reason string) (Appeal, error) {
	if strings.TrimSpace(contentID) == "" {
		return Appeal{}, ErrBlankContentID
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.appeals[contentID]; ok {
		return Appeal{}, ErrAppealAlreadyFiled
	}

	decision, ok := c.decisions[contentID]
	if !ok {
		return Appeal{}, ErrContentNotDecided
	}
	if decision.PolicyGeneration != c.policyGeneration {
		return Appeal{}, ErrStalePolicyGeneration
	}
	if c.now.Sub(decision.DecidedAt) > c.cfg.AppealWindow {
		return Appeal{}, ErrAppealWindowClosed
	}

	appeal := Appeal{
		ContentID:        contentID,
		Reason:           reason,
		PolicyGeneration: c.policyGeneration,
		FiledAt:          c.now,
	}
	delete(c.decisions, contentID)
	c.byteUsed -= decision.Bytes
	if c.byteUsed < 0 {
		c.byteUsed = 0
	}
	c.appeals[contentID] = appeal
	c.stats.Appeals++
	return appeal, nil
}

// RotatePolicy advances the policy generation and removes every cached
// decision, returning all bytes to the budget. Appeal records survive. The
// returned state reports the new generation and the cleared gauges. A rotation
// and a decision are serialised by the same lock, so a decision admitted
// before the rotation is gone and a decision admitted after it carries the new
// generation.
func (c *ModerationDecisionCache) RotatePolicy() (PolicyState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.policyGeneration++
	c.decisions = make(map[string]Decision)
	c.byteUsed = 0
	c.stats.Rotations++
	c.stats.PolicyGeneration = c.policyGeneration

	return PolicyState{
		Generation: c.policyGeneration,
		Entries:    0,
		ByteUsed:   0,
	}, nil
}

// Evict removes one cached decision and returns exactly its recorded bytes. A
// blank identifier reports ErrBlankContentID and content without a decision
// reports ErrContentNotDecided. A missing policy generation is not possible
// because rotations remove decisions eagerly; a decision with an older
// generation would report ErrStalePolicyGeneration rather than releasing
// bytes twice.
func (c *ModerationDecisionCache) Evict(contentID string) (Eviction, error) {
	if strings.TrimSpace(contentID) == "" {
		return Eviction{}, ErrBlankContentID
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	decision, ok := c.decisions[contentID]
	if !ok {
		return Eviction{}, ErrContentNotDecided
	}
	if decision.PolicyGeneration != c.policyGeneration {
		return Eviction{}, ErrStalePolicyGeneration
	}

	delete(c.decisions, contentID)
	c.byteUsed -= decision.Bytes
	if c.byteUsed < 0 {
		c.byteUsed = 0
	}
	c.stats.Evictions++

	return Eviction{
		ContentID:     contentID,
		Verdict:       decision.Verdict,
		ReleasedBytes: decision.Bytes,
		ByteUsed:      c.byteUsed,
	}, nil
}

// Lookup returns the cached decision for one content identifier. A blank or
// unknown identifier reports false. A decision whose policy generation is not
// the current generation is never returned and increments the stale
// generation counter instead of being served.
func (c *ModerationDecisionCache) Lookup(contentID string) (Decision, bool) {
	if strings.TrimSpace(contentID) == "" {
		return Decision{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	decision, ok := c.decisions[contentID]
	if !ok {
		return Decision{}, false
	}
	if decision.PolicyGeneration != c.policyGeneration {
		c.stats.StaleGenerationHits++
		return Decision{}, false
	}
	return decision, true
}

// Query returns the decision and appeal state of one content identifier
// together with the current cache gauges. Unknown content reports false only
// when neither a decision nor an appeal exists.
func (c *ModerationDecisionCache) Query(contentID string) (QueryResult, bool) {
	if strings.TrimSpace(contentID) == "" {
		return QueryResult{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	result := QueryResult{
		CacheBytes: c.byteUsed,
		Entries:    len(c.decisions),
	}
	if decision, ok := c.decisions[contentID]; ok {
		if decision.PolicyGeneration == c.policyGeneration {
			result.Decision = decision
			result.HasDecision = true
		} else {
			c.stats.StaleGenerationHits++
		}
	}
	if appeal, ok := c.appeals[contentID]; ok {
		result.Appeal = appeal
		result.HasAppeal = true
	}
	return result, result.HasDecision || result.HasAppeal
}

// SetClock installs the logical clock used to stamp decisions and appeals. A
// time earlier than the current clock reports ErrClockWentBackwards and leaves
// the clock unchanged.
func (c *ModerationDecisionCache) SetClock(now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if now.Before(c.now) {
		return ErrClockWentBackwards
	}
	c.now = now
	return nil
}

// SetBudget changes the byte budget. The new budget must be positive and must
// not be smaller than the bytes already used; otherwise ErrInvalidByteBudget
// is reported and the budget is unchanged. Growing the budget is immediate.
func (c *ModerationDecisionCache) SetBudget(bytes int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if bytes <= 0 || bytes < c.byteUsed {
		return ErrInvalidByteBudget
	}
	c.cfg.ByteBudget = bytes
	c.stats.ByteBudget = bytes
	return nil
}

// Stats returns the cumulative cache accounting.
func (c *ModerationDecisionCache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statsLocked()
}

// Snapshot captures the whole cache. Decisions and appeals are ordered by
// content identifier and the snapshot carries the configuration, policy
// generation, byte total, tables and counters.
func (c *ModerationDecisionCache) Snapshot() (CacheSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := CacheSnapshot{
		Version:          DecisionSnapshotVersion,
		Config:           c.cfg,
		PolicyGeneration: c.policyGeneration,
		ByteUsed:         c.byteUsed,
		Decisions:        make([]DecisionSnapshot, 0, len(c.decisions)),
		Appeals:          make([]AppealSnapshot, 0, len(c.appeals)),
		Stats:            c.statsLocked(),
	}
	for _, decision := range c.decisions {
		snapshot.Decisions = append(snapshot.Decisions, DecisionSnapshot{
			ContentID:        decision.ContentID,
			Verdict:          decision.Verdict,
			PolicyGeneration: decision.PolicyGeneration,
			Bytes:            decision.Bytes,
			DecidedAt:        decision.DecidedAt,
		})
	}
	for _, appeal := range c.appeals {
		snapshot.Appeals = append(snapshot.Appeals, AppealSnapshot{
			ContentID:        appeal.ContentID,
			Reason:           appeal.Reason,
			PolicyGeneration: appeal.PolicyGeneration,
			FiledAt:          appeal.FiledAt,
		})
	}
	sort.Slice(snapshot.Decisions, func(i, j int) bool {
		return snapshot.Decisions[i].ContentID < snapshot.Decisions[j].ContentID
	})
	sort.Slice(snapshot.Appeals, func(i, j int) bool {
		return snapshot.Appeals[i].ContentID < snapshot.Appeals[j].ContentID
	})
	return snapshot, nil
}

// Restore validates a snapshot completely and then replaces the whole cache in
// one atomic step. A zero or unsupported version, an invalid configuration, a
// zero policy generation, duplicate content identifiers, an unknown verdict, a
// decision whose policy generation differs from the snapshot generation, a
// non-positive or oversized entry, a byte total that differs from the sum of
// decision sizes, a byte total above the budget, more decisions than the entry
// limit, duplicate appeal identifiers and statistics that contradict the
// retained tables all report ErrMalformedDecisionSnapshot. On any failure the
// current cache is untouched. A successful restore installs the snapshot
// generation without reviving decisions from any earlier generation.
func (c *ModerationDecisionCache) Restore(s CacheSnapshot) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validRestoreSnapshot(s) {
		return ErrMalformedDecisionSnapshot
	}

	decisions := make(map[string]Decision, len(s.Decisions))
	appeals := make(map[string]Appeal, len(s.Appeals))
	byteUsed := 0
	for _, decision := range s.Decisions {
		decisions[decision.ContentID] = Decision{
			ContentID:        decision.ContentID,
			Verdict:          decision.Verdict,
			PolicyGeneration: decision.PolicyGeneration,
			Bytes:            decision.Bytes,
			DecidedAt:        decision.DecidedAt,
		}
		byteUsed += decision.Bytes
	}
	for _, appeal := range s.Appeals {
		appeals[appeal.ContentID] = Appeal{
			ContentID:        appeal.ContentID,
			Reason:           appeal.Reason,
			PolicyGeneration: appeal.PolicyGeneration,
			FiledAt:          appeal.FiledAt,
		}
	}

	c.cfg = s.Config
	c.policyGeneration = s.PolicyGeneration
	c.decisions = decisions
	c.appeals = appeals
	c.byteUsed = byteUsed
	c.stats = s.Stats
	c.stats.PolicyGeneration = c.policyGeneration
	c.stats.Entries = len(decisions)
	c.stats.ByteUsed = byteUsed
	c.stats.ByteBudget = c.cfg.ByteBudget

	// The snapshot carries no clock. Keep the installed clock monotonic and
	// move it forward to the newest restored record when necessary.
	for _, decision := range decisions {
		if decision.DecidedAt.After(c.now) {
			c.now = decision.DecidedAt
		}
	}
	for _, appeal := range appeals {
		if appeal.FiledAt.After(c.now) {
			c.now = appeal.FiledAt
		}
	}
	return nil
}

// PolicyGeneration returns the current policy generation.
func (c *ModerationDecisionCache) PolicyGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.policyGeneration
}

func (c *ModerationDecisionCache) statsLocked() CacheStats {
	stats := c.stats
	stats.PolicyGeneration = c.policyGeneration
	stats.Entries = len(c.decisions)
	stats.ByteUsed = c.byteUsed
	stats.ByteBudget = c.cfg.ByteBudget
	return stats
}

func validRestoreSnapshot(s CacheSnapshot) bool {
	if s.Version != DecisionSnapshotVersion || !validModerationConfig(s.Config) || s.PolicyGeneration == 0 {
		return false
	}
	if s.ByteUsed < 0 || s.ByteUsed > s.Config.ByteBudget || len(s.Decisions) > s.Config.MaxEntries {
		return false
	}
	if s.Stats.PolicyGeneration != s.PolicyGeneration ||
		s.Stats.ByteBudget != s.Config.ByteBudget ||
		s.Stats.Entries != len(s.Decisions) ||
		s.Stats.ByteUsed != s.ByteUsed ||
		s.Stats.Appeals != uint64(len(s.Appeals)) ||
		s.Stats.Decisions < uint64(len(s.Decisions)) ||
		s.Stats.StaleGenerationHits != 0 {
		return false
	}

	seenDecisions := make(map[string]struct{}, len(s.Decisions))
	totalBytes := 0
	for _, decision := range s.Decisions {
		if strings.TrimSpace(decision.ContentID) == "" || !validVerdict(decision.Verdict) {
			return false
		}
		if decision.PolicyGeneration != s.PolicyGeneration {
			return false
		}
		if decision.Bytes <= 0 || decision.Bytes > s.Config.MaxEntryBytes {
			return false
		}
		if _, exists := seenDecisions[decision.ContentID]; exists {
			return false
		}
		if decision.Bytes > s.Config.ByteBudget-totalBytes {
			return false
		}
		seenDecisions[decision.ContentID] = struct{}{}
		totalBytes += decision.Bytes
	}
	if totalBytes != s.ByteUsed {
		return false
	}

	seenAppeals := make(map[string]struct{}, len(s.Appeals))
	for _, appeal := range s.Appeals {
		if strings.TrimSpace(appeal.ContentID) == "" || appeal.PolicyGeneration == 0 || appeal.PolicyGeneration > s.PolicyGeneration {
			return false
		}
		if _, exists := seenAppeals[appeal.ContentID]; exists {
			return false
		}
		if _, exists := seenDecisions[appeal.ContentID]; exists {
			return false
		}
		seenAppeals[appeal.ContentID] = struct{}{}
	}
	return true
}

func validVerdict(verdict string) bool {
	switch verdict {
	case VerdictAllow, VerdictReview, VerdictBlock:
		return true
	default:
		return false
	}
}

// validModerationConfig reports whether one configuration is usable.
func validModerationConfig(cfg Config) bool {
	return cfg.ByteBudget > 0 &&
		cfg.MaxEntries > 0 &&
		cfg.MaxEntryBytes > 0 &&
		cfg.MaxEntryBytes <= cfg.ByteBudget &&
		cfg.AppealWindow > 0
}

// verdictFor renders the built-in policy verdict of one content identifier.
func verdictFor(contentID string) string {
	switch {
	case strings.HasPrefix(contentID, "block-"), strings.HasPrefix(contentID, "block:"):
		return VerdictBlock
	case strings.HasPrefix(contentID, "review-"), strings.HasPrefix(contentID, "review:"):
		return VerdictReview
	default:
		return VerdictAllow
	}
}
