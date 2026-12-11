package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-dns-answer-coalesce"
)

func testCoalescerConfig() impl.CoalescerConfig {
	return impl.CoalescerConfig{
		MaxInflight:     8,
		MaxWaiters:      4,
		MaxCacheEntries: 8,
		MaxSources:      4,
		MaxComparisons:  8,
	}
}

func beginTestQuery(t *testing.T, c *impl.AnswerCoalescer, name string) impl.Query {
	t.Helper()
	q, err := c.BeginQuery(name, "A", "IN")
	if err != nil {
		t.Fatalf("BeginQuery(%q) failed: %v", name, err)
	}
	return q
}

func attachTestWaiter(t *testing.T, c *impl.AnswerCoalescer, queryID string) impl.Waiter {
	t.Helper()
	w, err := c.AttachWaiter(queryID)
	if err != nil {
		t.Fatalf("AttachWaiter(%q) failed: %v", queryID, err)
	}
	return w
}

func TestBeginQueryRecordsInflightQuestion(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	q := beginTestQuery(t, c, "www.example.")
	if q.ID == "" || q.Key.Name != "www.example." || q.Key.Type != "A" || q.Key.Class != "IN" || q.State != impl.QueryInflight || q.Waiters != 0 || q.Coalesced {
		t.Fatalf("query = %+v, want a fresh inflight question", q)
	}
	view, ok := c.QueryView(q.ID)
	if !ok || view.State != impl.QueryInflight {
		t.Fatalf("QueryView = %+v/%v, want the inflight query", view, ok)
	}
	if stats := c.Stats(); stats.Inflight != 1 || stats.Waiters != 0 {
		t.Fatalf("stats = %+v, want one inflight query and no waiters", stats)
	}
}

func TestConfigureReplacesCoalescerLimits(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	cfg := impl.CoalescerConfig{
		MaxInflight:     6,
		MaxWaiters:      6,
		MaxCacheEntries: 12,
		MaxSources:      6,
		MaxComparisons:  10,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		beginTestQuery(t, c, fmt.Sprintf("q%d.example.", i))
	}
	if stats := c.Stats(); stats.Inflight != 6 {
		t.Fatalf("stats = %+v, want six inflight queries", stats)
	}
}

func TestRejectsInvalidCoalescerConfig(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.Configure(impl.CoalescerConfig{MaxInflight: 0, MaxWaiters: 4, MaxCacheEntries: 8, MaxSources: 4, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero inflight limit error = %v, want ErrInvalidArgument", err)
	}
	if err := c.Configure(impl.CoalescerConfig{MaxInflight: 4, MaxWaiters: 4, MaxCacheEntries: 8, MaxSources: 4, MaxComparisons: 0}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero comparison limit error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != testCoalescerConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
	if stats := c.Stats(); stats.Inflight != 0 {
		t.Fatalf("stats = %+v, want an untouched coalescer", stats)
	}
}

func TestEquivalentQuestionsAreCoalesced(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	first := beginTestQuery(t, c, "api.example.")
	second := beginTestQuery(t, c, "api.example.")
	if second.ID != first.ID {
		t.Fatalf("second query ID = %q, want the inflight ID %q", second.ID, first.ID)
	}
	if !second.Coalesced {
		t.Fatalf("second query = %+v, want it marked as coalesced", second)
	}
	if stats := c.Stats(); stats.Inflight != 1 || stats.Coalesced != 1 {
		t.Fatalf("stats = %+v, want one inflight query and one coalescing", stats)
	}
	if queries := c.ListInflight(); len(queries) != 1 {
		t.Fatalf("inflight queries = %+v, want one entry", queries)
	}
}

func TestDeliverAnswerFansOutToWaiters(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q := beginTestQuery(t, c, "mail.example.")
	w1 := attachTestWaiter(t, c, q.ID)
	w2 := attachTestWaiter(t, c, q.ID)
	answer, notified, err := c.DeliverResponse(q.ID, "mail.example.", "A", "NOERROR", "192.0.2.53")
	if err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}
	if notified != 2 || answer.Key.Name != "mail.example." || answer.RCode != "NOERROR" {
		t.Fatalf("answer = %+v, notified = %d, want one answer for two waiters", answer, notified)
	}
	first, err := c.ClaimWaiter(w1.ID)
	if err != nil {
		t.Fatalf("first ClaimWaiter failed: %v", err)
	}
	if first.Key.Name != "mail.example." {
		t.Fatalf("claimed answer = %+v, want the delivered answer", first)
	}
	if _, err := c.ClaimWaiter(w2.ID); err != nil {
		t.Fatalf("second ClaimWaiter failed: %v", err)
	}
	if stats := c.Stats(); stats.Delivered != 1 || stats.Waiting != 0 || stats.Waiters != 2 {
		t.Fatalf("stats = %+v, want one delivery, two waiters and none waiting", stats)
	}
}

func TestDistinctQuestionsStaySeparate(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q1 := beginTestQuery(t, c, "one.example.")
	q2 := beginTestQuery(t, c, "two.example.")
	if q1.ID == q2.ID {
		t.Fatalf("distinct questions share ID %q", q1.ID)
	}
	w1 := attachTestWaiter(t, c, q1.ID)
	w2 := attachTestWaiter(t, c, q2.ID)
	if _, _, err := c.DeliverResponse(q1.ID, "one.example.", "A", "NOERROR", "192.0.2.53"); err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}
	if _, err := c.ClaimWaiter(w1.ID); err != nil {
		t.Fatalf("claim of delivered query failed: %v", err)
	}
	if _, err := c.ClaimWaiter(w2.ID); !errors.Is(err, impl.ErrQueryInflight) {
		t.Fatalf("claim of inflight query error = %v, want ErrQueryInflight", err)
	}
	if view, ok := c.QueryView(q2.ID); !ok || view.State != impl.QueryInflight {
		t.Fatalf("query = %+v/%v, want the second question still inflight", view, ok)
	}
}

func TestDeliverAnswerPopulatesCache(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q := beginTestQuery(t, c, "cache.example.")
	attachTestWaiter(t, c, q.ID)
	if _, _, err := c.DeliverResponse(q.ID, "cache.example.", "A", "NOERROR", "192.0.2.53"); err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}
	answer, ok, err := c.Lookup("cache.example.", "A", "IN")
	if err != nil || !ok {
		t.Fatalf("Lookup = %+v/%v/%v, want a cached answer", answer, ok, err)
	}
	if answer.RCode != "NOERROR" || c.CacheSize() != 1 {
		t.Fatalf("answer = %+v, cache size = %d, want one cached answer", answer, c.CacheSize())
	}
	if purged := c.PurgeCache(); purged != 1 {
		t.Fatalf("PurgeCache = %d, want 1", purged)
	}
	if _, ok, _ := c.Lookup("cache.example.", "A", "IN"); ok {
		t.Fatalf("Lookup after purge found an answer, want none")
	}
}

func TestRejectAnswerThatDoesNotMatchQuestion(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q := beginTestQuery(t, c, "strict.example.")
	attachTestWaiter(t, c, q.ID)
	if _, _, err := c.DeliverResponse(q.ID, "other.example.", "A", "NOERROR", "192.0.2.53"); !errors.Is(err, impl.ErrAnswerMismatch) {
		t.Fatalf("mismatched name error = %v, want ErrAnswerMismatch", err)
	}
	if _, _, err := c.DeliverResponse(q.ID, "strict.example.", "AAAA", "NOERROR", "192.0.2.53"); !errors.Is(err, impl.ErrAnswerMismatch) {
		t.Fatalf("mismatched type error = %v, want ErrAnswerMismatch", err)
	}
	if view, ok := c.QueryView(q.ID); !ok || view.State != impl.QueryInflight {
		t.Fatalf("query = %+v/%v, want the question still inflight", view, ok)
	}
	if stats := c.Stats(); stats.Rejected != 2 || stats.Delivered != 0 {
		t.Fatalf("stats = %+v, want two rejections and no delivery", stats)
	}
}

func TestRejectUntrustedAnswerSource(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q := beginTestQuery(t, c, "source.example.")
	attachTestWaiter(t, c, q.ID)
	if _, _, err := c.DeliverResponse(q.ID, "source.example.", "A", "NOERROR", "198.51.100.9"); !errors.Is(err, impl.ErrSourceUnknown) {
		t.Fatalf("untrusted source error = %v, want ErrSourceUnknown", err)
	}
	if trusted, err := c.SourceTrusted("198.51.100.9"); err != nil || trusted {
		t.Fatalf("SourceTrusted = %v/%v, want false", trusted, err)
	}
	if err := c.RevokeSource("192.0.2.53"); err != nil {
		t.Fatalf("RevokeSource failed: %v", err)
	}
	if _, _, err := c.DeliverResponse(q.ID, "source.example.", "A", "NOERROR", "192.0.2.53"); !errors.Is(err, impl.ErrSourceUnknown) {
		t.Fatalf("revoked source error = %v, want ErrSourceUnknown", err)
	}
	if _, _, err := c.DeliverResponse(q.ID, "source.example.", "A", "NOERROR", "192.0.2.53"); !errors.Is(err, impl.ErrSourceUnknown) {
		t.Fatalf("second revoked source error = %v, want ErrSourceUnknown", err)
	}
}

func TestRejectClaimBeforeDeliveryAndSecondClaim(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	q := beginTestQuery(t, c, "claim.example.")
	w := attachTestWaiter(t, c, q.ID)
	if _, err := c.ClaimWaiter(w.ID); !errors.Is(err, impl.ErrQueryInflight) {
		t.Fatalf("claim before delivery error = %v, want ErrQueryInflight", err)
	}
	if _, _, err := c.DeliverResponse(q.ID, "claim.example.", "A", "NOERROR", "192.0.2.53"); err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}
	if _, err := c.ClaimWaiter(w.ID); err != nil {
		t.Fatalf("first claim failed: %v", err)
	}
	if _, err := c.ClaimWaiter(w.ID); !errors.Is(err, impl.ErrWaiterClaimed) {
		t.Fatalf("second claim error = %v, want ErrWaiterClaimed", err)
	}
	if view, ok := c.WaiterView(w.ID); !ok || view.State != impl.WaiterClaimed {
		t.Fatalf("waiter = %+v/%v, want the claimed state", view, ok)
	}
}

func TestRejectUnknownQueryWaiterAndSource(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if _, ok := c.QueryView("ghost"); ok {
		t.Fatalf("QueryView(ghost) found a query, want none")
	}
	if _, err := c.ClaimWaiter("ghost"); !errors.Is(err, impl.ErrWaiterNotFound) {
		t.Fatalf("unknown waiter error = %v, want ErrWaiterNotFound", err)
	}
	if _, _, err := c.DeliverResponse("ghost", "a.example.", "A", "NOERROR", "192.0.2.53"); !errors.Is(err, impl.ErrQueryNotFound) {
		t.Fatalf("unknown query error = %v, want ErrQueryNotFound", err)
	}
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	if err := c.TrustSource("192.0.2.53"); !errors.Is(err, impl.ErrSourceExists) {
		t.Fatalf("duplicate source error = %v, want ErrSourceExists", err)
	}
	if err := c.RevokeSource("203.0.113.7"); !errors.Is(err, impl.ErrSourceNotFound) {
		t.Fatalf("unknown source error = %v, want ErrSourceNotFound", err)
	}
}

func TestInflightWaiterAndSourceCaps(t *testing.T) {
	cfg := testCoalescerConfig()
	cfg.MaxInflight = 2
	cfg.MaxWaiters = 2
	cfg.MaxSources = 2
	c := impl.NewAnswerCoalescer(cfg)
	q1 := beginTestQuery(t, c, "cap-one.example.")
	beginTestQuery(t, c, "cap-two.example.")
	if _, err := c.BeginQuery("cap-three.example.", "A", "IN"); !errors.Is(err, impl.ErrInflightCap) {
		t.Fatalf("inflight over cap error = %v, want ErrInflightCap", err)
	}
	attachTestWaiter(t, c, q1.ID)
	attachTestWaiter(t, c, q1.ID)
	if _, err := c.AttachWaiter(q1.ID); !errors.Is(err, impl.ErrWaiterCap) {
		t.Fatalf("waiter over cap error = %v, want ErrWaiterCap", err)
	}
	if err := c.TrustSource("192.0.2.1"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	if err := c.TrustSource("192.0.2.2"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	if err := c.TrustSource("192.0.2.3"); !errors.Is(err, impl.ErrSourceCap) {
		t.Fatalf("source over cap error = %v, want ErrSourceCap", err)
	}
	if _, err := c.AbandonQuery(q1.ID); err != nil {
		t.Fatalf("AbandonQuery failed: %v", err)
	}
	beginTestQuery(t, c, "cap-four.example.")
	if stats := c.Stats(); stats.Inflight != 2 || stats.Rejected != 3 {
		t.Fatalf("stats = %+v, want two inflight queries and three rejections", stats)
	}
}

func TestCacheEntryCapIsEnforced(t *testing.T) {
	cfg := testCoalescerConfig()
	cfg.MaxCacheEntries = 2
	c := impl.NewAnswerCoalescer(cfg)
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		q := beginTestQuery(t, c, fmt.Sprintf("cache-%d.example.", i))
		if _, _, err := c.DeliverResponse(q.ID, fmt.Sprintf("cache-%d.example.", i), "A", "NOERROR", "192.0.2.53"); err != nil {
			t.Fatalf("DeliverResponse(%d) failed: %v", i, err)
		}
	}
	if size := c.CacheSize(); size != 2 {
		t.Fatalf("cache size = %d, want 2", size)
	}
	if _, ok, _ := c.Lookup("cache-0.example.", "A", "IN"); ok {
		t.Fatalf("Lookup of the evicted answer found it, want none")
	}
	if answer, ok, err := c.Lookup("cache-2.example.", "A", "IN"); err != nil || !ok || answer.RCode != "NOERROR" {
		t.Fatalf("Lookup of the newest answer = %+v/%v/%v, want a hit", answer, ok, err)
	}
	if cacheBefore := c.CacheSize(); cacheBefore != 2 {
		t.Fatalf("cache size = %d, want 2 after eviction", cacheBefore)
	}
}

func TestSnapshotRestoresInflightAndCache(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	done := beginTestQuery(t, c, "done.example.")
	waiting := beginTestQuery(t, c, "waiting.example.")
	w := attachTestWaiter(t, c, done.ID)
	doneWaiter := attachTestWaiter(t, c, waiting.ID)
	if _, _, err := c.DeliverResponse(done.ID, "done.example.", "A", "NOERROR", "192.0.2.53"); err != nil {
		t.Fatalf("DeliverResponse failed: %v", err)
	}
	if _, err := c.ClaimWaiter(w.ID); err != nil {
		t.Fatalf("ClaimWaiter failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if view, ok := restored.QueryView(done.ID); !ok || view.State != impl.QueryDone {
		t.Fatalf("restored query = %+v/%v, want the done query", view, ok)
	}
	if view, ok := restored.QueryView(waiting.ID); !ok || view.State != impl.QueryInflight {
		t.Fatalf("restored query = %+v/%v, want the inflight query", view, ok)
	}
	if answer, ok, err := restored.Lookup("done.example.", "A", "IN"); err != nil || !ok || answer.RCode != "NOERROR" {
		t.Fatalf("restored cache = %+v/%v/%v, want the delivered answer", answer, ok, err)
	}
	if _, err := restored.ClaimWaiter(doneWaiter.ID); !errors.Is(err, impl.ErrQueryInflight) {
		t.Fatalf("claim of restored inflight waiter error = %v, want ErrQueryInflight", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.QueryView(done.ID); !ok {
		t.Fatalf("query disappeared after rejected restore")
	}
}

func TestConcurrentDistinctQuestions(t *testing.T) {
	c := impl.NewAnswerCoalescer(testCoalescerConfig())
	if err := c.TrustSource("192.0.2.53"); err != nil {
		t.Fatalf("TrustSource failed: %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("host-%02d.example.", i)
			q, err := c.BeginQuery(name, "A", "IN")
			if err != nil {
				errs[i] = err
				return
			}
			w, err := c.AttachWaiter(q.ID)
			if err != nil {
				errs[i] = err
				return
			}
			if _, _, err = c.DeliverResponse(q.ID, name, "A", "NOERROR", "192.0.2.53"); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = c.ClaimWaiter(w.ID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("query %d failed: %v", i, err)
		}
	}
	if stats := c.Stats(); stats.Inflight != 0 || stats.Delivered != workers || stats.CacheEntries != workers {
		t.Fatalf("stats = %+v, want %d delivered answers and no inflight query", stats, workers)
	}
}
