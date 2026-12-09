package task

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-moderation-decision-cache-01"
)

func testModerationConfig() impl.Config {
	return impl.Config{
		ByteBudget:    2048,
		MaxEntries:    8,
		MaxEntryBytes: 512,
		AppealWindow:  10 * time.Minute,
	}
}

func newTestCache() *impl.ModerationDecisionCache {
	return impl.NewModerationDecisionCache(testModerationConfig())
}

func mustDecide(t *testing.T, c *impl.ModerationDecisionCache, contentID string, sizeBytes int) impl.Decision {
	t.Helper()
	decision, err := c.Decide(contentID, sizeBytes)
	if err != nil {
		t.Fatalf("Decide(%q, %d): %v", contentID, sizeBytes, err)
	}
	return decision
}

func TestConfigureValidatesBudgetAndEntryBounds(t *testing.T) {
	cfg := testModerationConfig()
	c := impl.NewModerationDecisionCache(cfg)
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	zeroBudget := cfg
	zeroBudget.ByteBudget = 0
	if err := c.Configure(zeroBudget); !errors.Is(err, impl.ErrModerationConfig) {
		t.Fatalf("Configure(zero budget) = %v, want ErrModerationConfig", err)
	}
	oversizedEntry := cfg
	oversizedEntry.MaxEntryBytes = cfg.ByteBudget + 1
	if err := c.Configure(oversizedEntry); !errors.Is(err, impl.ErrModerationConfig) {
		t.Fatalf("Configure(entry above budget) = %v, want ErrModerationConfig", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() after rejections = %+v, want the accepted %+v", got, cfg)
	}
}

func TestDecideCachesVerdictForCurrentPolicyGeneration(t *testing.T) {
	c := newTestCache()
	t0 := time.Unix(1000, 0)
	if err := c.SetClock(t0); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	decision, err := c.Decide("block-alpha", 120)
	if err != nil {
		t.Fatalf("Decide(block-alpha): %v", err)
	}
	if decision.Verdict != impl.VerdictBlock || decision.PolicyGeneration != 1 {
		t.Fatalf("decision = %+v, want a blocked verdict at generation 1", decision)
	}
	if decision.Bytes != 120 || !decision.DecidedAt.Equal(t0) || decision.ContentID != "block-alpha" {
		t.Fatalf("decision metadata = %+v, want 120 bytes stamped at %v", decision, t0)
	}
	stats := c.Stats()
	if stats.Decisions != 1 || stats.CacheMisses != 1 || stats.CacheHits != 0 {
		t.Fatalf("stats after first decision = %+v, want one decision and one miss", stats)
	}
	if stats.Entries != 1 || stats.ByteUsed != 120 || stats.ByteBudget != 2048 {
		t.Fatalf("gauges = %+v, want one entry using 120 of 2048 bytes", stats)
	}
	again, err := c.Decide("block-alpha", 120)
	if err != nil {
		t.Fatalf("Decide(cached): %v", err)
	}
	if !again.DecidedAt.Equal(decision.DecidedAt) || again.Verdict != impl.VerdictBlock {
		t.Fatalf("cached decision = %+v, want the original verdict and timestamp", again)
	}
	stats = c.Stats()
	if stats.Decisions != 1 || stats.CacheHits != 1 || stats.Entries != 1 {
		t.Fatalf("stats after hit = %+v, want one decision, one hit and one entry", stats)
	}
	if review := mustDecide(t, c, "review-beta", 80); review.Verdict != impl.VerdictReview {
		t.Fatalf("review verdict = %q, want %q", review.Verdict, impl.VerdictReview)
	}
	if allow := mustDecide(t, c, "plain-gamma", 60); allow.Verdict != impl.VerdictAllow {
		t.Fatalf("plain verdict = %q, want %q", allow.Verdict, impl.VerdictAllow)
	}
	stats = c.Stats()
	if stats.Entries != 3 || stats.ByteUsed != 260 || stats.Decisions != 3 {
		t.Fatalf("final gauges = %+v, want three entries using 260 bytes", stats)
	}
}

func TestDecideRejectsBlankAndOversizedContent(t *testing.T) {
	c := newTestCache()
	if _, err := c.Decide("", 10); !errors.Is(err, impl.ErrBlankContentID) {
		t.Fatalf("Decide(blank) = %v, want ErrBlankContentID", err)
	}
	if _, err := c.Decide("review-alpha", 0); !errors.Is(err, impl.ErrInvalidPayloadSize) {
		t.Fatalf("Decide(zero bytes) = %v, want ErrInvalidPayloadSize", err)
	}
	if _, err := c.Decide("review-alpha", testModerationConfig().MaxEntryBytes+1); !errors.Is(err, impl.ErrInvalidPayloadSize) {
		t.Fatalf("Decide(above entry bound) = %v, want ErrInvalidPayloadSize", err)
	}
	tight := testModerationConfig()
	tight.ByteBudget = 100
	tight.MaxEntryBytes = 100
	c = impl.NewModerationDecisionCache(tight)
	mustDecide(t, c, "block-alpha", 100)
	if _, err := c.Decide("block-beta", 1); !errors.Is(err, impl.ErrDecisionByteBudget) {
		t.Fatalf("Decide(over budget) = %v, want ErrDecisionByteBudget", err)
	}
	stats := c.Stats()
	if stats.Entries != 1 || stats.ByteUsed != 100 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one entry, 100 bytes and one rejection", stats)
	}
}

func TestDecideCountsBytes(t *testing.T) {
	cfg := testModerationConfig()
	cfg.ByteBudget = 200
	cfg.MaxEntryBytes = 150
	c := impl.NewModerationDecisionCache(cfg)
	decision := mustDecide(t, c, "block-a", 150)
	if decision.Bytes != 150 || decision.Verdict != impl.VerdictBlock {
		t.Fatalf("decision = %+v, want a blocked verdict charged 150 bytes", decision)
	}
	stats := c.Stats()
	if stats.Entries != 1 || stats.ByteUsed != 150 || stats.Decisions != 1 {
		t.Fatalf("stats = %+v, want one decision using 150 bytes", stats)
	}
}

func TestDecideEnforcesEntryLimit(t *testing.T) {
	cfg := testModerationConfig()
	cfg.MaxEntries = 2
	c := impl.NewModerationDecisionCache(cfg)
	mustDecide(t, c, "block-a", 100)
	mustDecide(t, c, "review-b", 100)
	if _, err := c.Decide("plain-c", 100); !errors.Is(err, impl.ErrDecisionEntryLimit) {
		t.Fatalf("Decide(over entry limit) = %v, want ErrDecisionEntryLimit", err)
	}
	stats := c.Stats()
	if stats.Entries != 2 || stats.ByteUsed != 200 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want two entries, 200 bytes and one rejection", stats)
	}
	if _, ok := c.Lookup("plain-c"); ok {
		t.Fatal("plain-c is visible even though the entry limit rejected it")
	}
}

func TestLookupReturnsOnlyCurrentGenerationDecisions(t *testing.T) {
	c := newTestCache()
	if _, ok := c.Lookup("block-a"); ok {
		t.Fatal("empty cache returned a decision")
	}
	if stats := c.Stats(); stats.Entries != 0 || stats.ByteUsed != 0 {
		t.Fatalf("empty cache stats = %+v, want zero gauges", stats)
	}
	decision := mustDecide(t, c, "block-a", 120)
	found, ok := c.Lookup("block-a")
	if !ok || found != decision {
		t.Fatalf("Lookup = %+v/%v, want the cached decision %+v", found, ok, decision)
	}
	state, err := c.RotatePolicy()
	if err != nil {
		t.Fatalf("RotatePolicy: %v", err)
	}
	if state.Generation != 2 || state.Entries != 0 || state.ByteUsed != 0 {
		t.Fatalf("rotation state = %+v, want generation 2 with cleared gauges", state)
	}
	if _, ok := c.Lookup("block-a"); ok {
		t.Fatal("pre-rotation decision is still visible")
	}
	stats := c.Stats()
	if stats.StaleGenerationHits != 0 {
		t.Fatalf("stale generation hits = %d, want 0", stats.StaleGenerationHits)
	}
}

func TestAppealDeletesDecision(t *testing.T) {
	c := newTestCache()
	t0 := time.Unix(2000, 0)
	if err := c.SetClock(t0); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	mustDecide(t, c, "block-a", 120)
	appeal, err := c.Appeal("block-a", "user report")
	if err != nil {
		t.Fatalf("Appeal: %v", err)
	}
	if appeal.ContentID != "block-a" || appeal.Reason != "user report" {
		t.Fatalf("appeal = %+v, want the supplied content and reason", appeal)
	}
	if _, ok := c.Lookup("block-a"); ok {
		t.Fatal("appealed decision is still visible")
	}
	query, ok := c.Query("block-a")
	if !ok || query.HasDecision || !query.HasAppeal || query.Appeal.Reason != "user report" {
		t.Fatalf("query after appeal = %+v/%v, want only the appeal record", query, ok)
	}
	if stats := c.Stats(); stats.Appeals != 1 {
		t.Fatalf("appeal counter = %d, want 1", stats.Appeals)
	}
}

func TestAppealRejectsUnknownAndRepeatedContent(t *testing.T) {
	c := newTestCache()
	if _, err := c.Appeal("missing-content", "reason"); !errors.Is(err, impl.ErrContentNotDecided) {
		t.Fatalf("Appeal(unknown) = %v, want ErrContentNotDecided", err)
	}
	mustDecide(t, c, "review-a", 90)
	if _, err := c.Appeal("review-a", "first"); err != nil {
		t.Fatalf("Appeal(first): %v", err)
	}
	if _, err := c.Appeal("review-a", "second"); !errors.Is(err, impl.ErrAppealAlreadyFiled) {
		t.Fatalf("Appeal(second) = %v, want ErrAppealAlreadyFiled", err)
	}
	stats := c.Stats()
	if stats.Appeals != 1 || stats.Entries != 0 || stats.ByteUsed != 0 {
		t.Fatalf("stats = %+v, want one appeal and cleared decision state", stats)
	}
}

func TestAppealWindowClosesAfterDeadline(t *testing.T) {
	cfg := testModerationConfig()
	cfg.AppealWindow = 10 * time.Minute
	c := impl.NewModerationDecisionCache(cfg)
	t0 := time.Unix(3000, 0)
	if err := c.SetClock(t0); err != nil {
		t.Fatalf("SetClock(decision): %v", err)
	}
	mustDecide(t, c, "review-a", 90)
	if err := c.SetClock(t0.Add(cfg.AppealWindow + time.Nanosecond)); err != nil {
		t.Fatalf("SetClock(after window): %v", err)
	}
	if _, err := c.Appeal("review-a", "late"); !errors.Is(err, impl.ErrAppealWindowClosed) {
		t.Fatalf("Appeal(late) = %v, want ErrAppealWindowClosed", err)
	}
	if _, ok := c.Lookup("review-a"); !ok {
		t.Fatal("late appeal removed the decision")
	}
	if stats := c.Stats(); stats.ByteUsed != 90 || stats.Entries != 1 || stats.Appeals != 0 {
		t.Fatalf("stats after late appeal = %+v, want the decision retained and no appeal", stats)
	}
	if err := c.SetClock(t0); !errors.Is(err, impl.ErrClockWentBackwards) {
		t.Fatalf("SetClock(backwards) = %v, want ErrClockWentBackwards", err)
	}
}

func TestRotatePolicyAdvancesGeneration(t *testing.T) {
	c := newTestCache()
	mustDecide(t, c, "block-a", 120)
	state, err := c.RotatePolicy()
	if err != nil {
		t.Fatalf("RotatePolicy: %v", err)
	}
	if state.Generation != 2 {
		t.Fatalf("rotation generation = %d, want 2", state.Generation)
	}
	if c.PolicyGeneration() != 2 {
		t.Fatalf("PolicyGeneration() = %d, want 2", c.PolicyGeneration())
	}
	stats := c.Stats()
	if stats.Rotations != 1 || stats.PolicyGeneration != 2 {
		t.Fatalf("rotation counters = %+v, want one rotation at generation 2", stats)
	}
}

func TestEvictRemovesEntry(t *testing.T) {
	c := newTestCache()
	mustDecide(t, c, "block-a", 130)
	eviction, err := c.Evict("block-a")
	if err != nil {
		t.Fatalf("Evict(block-a): %v", err)
	}
	if eviction.ContentID != "block-a" {
		t.Fatalf("eviction = %+v, want block-a", eviction)
	}
	if _, ok := c.Lookup("block-a"); ok {
		t.Fatal("evicted decision is still visible")
	}
	if stats := c.Stats(); stats.Entries != 0 {
		t.Fatalf("entry gauge = %d, want 0 after eviction", stats.Entries)
	}
}

func TestSetBudgetRejectsBelowUsedBytes(t *testing.T) {
	c := newTestCache()
	mustDecide(t, c, "review-a", 100)
	if err := c.SetBudget(50); !errors.Is(err, impl.ErrInvalidByteBudget) {
		t.Fatalf("SetBudget(below used) = %v, want ErrInvalidByteBudget", err)
	}
	if err := c.SetBudget(0); !errors.Is(err, impl.ErrInvalidByteBudget) {
		t.Fatalf("SetBudget(zero) = %v, want ErrInvalidByteBudget", err)
	}
	if err := c.SetBudget(300); err != nil {
		t.Fatalf("SetBudget(growth): %v", err)
	}
	if stats := c.Stats(); stats.ByteBudget != 300 || stats.ByteUsed != 100 {
		t.Fatalf("stats after growth = %+v, want budget 300 and 100 used", stats)
	}
	if err := c.SetBudget(100); err != nil {
		t.Fatalf("SetBudget(exactly used): %v", err)
	}
	stats := c.Stats()
	if stats.ByteBudget != 100 || stats.ByteUsed != 100 || stats.Entries != 1 {
		t.Fatalf("stats at exact budget = %+v, want one entry using the whole budget", stats)
	}
}

func TestSnapshotRoundTripPreservesDecisionsAndAppeals(t *testing.T) {
	c := newTestCache()
	mustDecide(t, c, "block-a", 120)
	mustDecide(t, c, "review-b", 80)
	mustDecide(t, c, "plain-c", 40)
	if _, err := c.Appeal("block-a", "user report"); err != nil {
		t.Fatalf("Appeal(block-a): %v", err)
	}
	snap, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	fresh := impl.NewModerationDecisionCache(testModerationConfig())
	if err := fresh.Restore(snap); err != nil {
		t.Fatalf("Restore(snapshot): %v", err)
	}
	if !reflect.DeepEqual(fresh.Stats(), snap.Stats) {
		t.Fatalf("restored stats = %+v, want %+v", fresh.Stats(), snap.Stats)
	}
	if fresh.PolicyGeneration() != snap.PolicyGeneration {
		t.Fatalf("restored generation = %d, want %d", fresh.PolicyGeneration(), snap.PolicyGeneration)
	}
	if _, ok := fresh.Lookup("block-a"); ok {
		t.Fatal("appealed decision was revived by the restore")
	}
	query, ok := fresh.Query("block-a")
	if !ok || query.HasDecision || !query.HasAppeal || query.Appeal.Reason != "user report" {
		t.Fatalf("restored appeal = %+v/%v, want the appeal without a decision", query, ok)
	}
	review, ok := fresh.Lookup("review-b")
	if !ok || review.Verdict != impl.VerdictReview || review.PolicyGeneration != 1 {
		t.Fatalf("restored review = %+v/%v, want the generation-one review decision", review, ok)
	}
	if stats := fresh.Stats(); stats.Entries != 2 || stats.ByteUsed != 120 || stats.Appeals != 1 {
		t.Fatalf("restored gauges = %+v, want two entries, 120 bytes and one appeal", stats)
	}
}

func TestRestoreRejectsTruncatedSnapshot(t *testing.T) {
	c := newTestCache()
	if err := c.Restore(impl.CacheSnapshot{}); !errors.Is(err, impl.ErrMalformedDecisionSnapshot) {
		t.Fatalf("Restore(zero snapshot) = %v, want ErrMalformedDecisionSnapshot", err)
	}
	truncated := impl.CacheSnapshot{
		Version: impl.DecisionSnapshotVersion,
		Config:  impl.Config{},
	}
	if err := c.Restore(truncated); !errors.Is(err, impl.ErrMalformedDecisionSnapshot) {
		t.Fatalf("Restore(truncated configuration) = %v, want ErrMalformedDecisionSnapshot", err)
	}
	unsupported := impl.CacheSnapshot{
		Version:          impl.DecisionSnapshotVersion + 1,
		Config:           testModerationConfig(),
		PolicyGeneration: 1,
		Stats:            impl.CacheStats{PolicyGeneration: 1, ByteBudget: 2048},
	}
	if err := c.Restore(unsupported); !errors.Is(err, impl.ErrMalformedDecisionSnapshot) {
		t.Fatalf("Restore(unsupported version) = %v, want ErrMalformedDecisionSnapshot", err)
	}
	stats := c.Stats()
	if stats.Entries != 0 || stats.ByteUsed != 0 {
		t.Fatalf("cache changed after rejected restores: %+v", stats)
	}
}

func TestConcurrentDecideAndRotateDoNotPanic(t *testing.T) {
	c := newTestCache()
	const workers = 8
	const perWorker = 5
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker+8)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				contentID := fmt.Sprintf("block-conc-%d-%d", worker, i)
				if _, err := c.Decide(contentID, 32); err != nil {
					if !errors.Is(err, impl.ErrDecisionEntryLimit) && !errors.Is(err, impl.ErrDecisionByteBudget) {
						errs <- err
					}
				}
			}
		}(w)
	}
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.RotatePolicy(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent operation: %v", err)
	}
	if stats := c.Stats(); stats.ByteBudget != testModerationConfig().ByteBudget {
		t.Fatalf("byte budget gauge = %d, want %d", stats.ByteBudget, testModerationConfig().ByteBudget)
	}
}
