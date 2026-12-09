package task

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"

	impl "gsb/batch67-go-dns-answer-cache-01"
)

func testLimits() impl.CacheLimits {
	return impl.CacheLimits{ByteBudget: 4096, MaxAnswerBytes: 512, MaxInflight: 4}
}

func answerKey(zone, name string) impl.AnswerKey {
	return impl.AnswerKey{Zone: zone, Name: name, QType: 1}
}

func narrowWire(size int) []byte {
	wire := make([]byte, size)
	for i := range wire {
		wire[i] = byte('a' + i%26)
	}
	return wire
}

func mustStore(t *testing.T, c *impl.DNSAnswerCache, key impl.AnswerKey, wire []byte, ttl uint32, epoch uint64) impl.Answer {
	t.Helper()
	answer, err := c.StoreAnswer(key, wire, ttl, epoch)
	if err != nil {
		t.Fatalf("StoreAnswer(%+v) failed: %v", key, err)
	}
	return answer
}

func mustResolve(t *testing.T, c *impl.DNSAnswerCache, queryID string, key impl.AnswerKey) impl.ResolveOutcome {
	t.Helper()
	outcome, err := c.Resolve(queryID, key)
	if err != nil {
		t.Fatalf("Resolve(%q) failed: %v", queryID, err)
	}
	return outcome
}

func mustSnapshot(t *testing.T, c *impl.DNSAnswerCache) []byte {
	t.Helper()
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	return data
}

func answerBytes(answers []impl.Answer) int {
	total := 0
	for _, answer := range answers {
		total += len(answer.Wire)
	}
	return total
}

func openLeases(leases []impl.LeaseView) int {
	open := 0
	for _, lease := range leases {
		if lease.Open {
			open++
		}
	}
	return open
}

func TestStoreAnswerAccountsNarrowRecords(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	if got := c.Config(); got != testLimits() {
		t.Fatalf("Config() = %+v, want %+v", got, testLimits())
	}
	k1 := answerKey("example.", "one.example.")
	k2 := answerKey("example.", "two.example.")
	k3 := answerKey("example.", "three.example.")
	first := mustStore(t, c, k1, narrowWire(12), 60, 0)
	if first.Epoch != 1 || first.StoredAt != 0 || first.TTL != 60 || len(first.Wire) != 12 || first.Key != k1 {
		t.Fatalf("first answer = %+v, want twelve bytes at epoch one with ttl 60", first)
	}
	mustStore(t, c, k2, narrowWire(12), 60, 0)
	mustStore(t, c, k3, narrowWire(12), 60, 0)
	report := c.Stats()
	if report.Answers != 3 || report.Bytes != 36 || report.Stores != 3 || report.Replacements != 0 {
		t.Fatalf("report = %+v, want three answers holding 36 bytes", report)
	}
	stored, ok := c.Lookup(k2)
	if !ok || len(stored.Wire) != 12 || stored.Epoch != 1 || stored.Key != k2 {
		t.Fatalf("Lookup(k2) = %+v/%v, want a twelve byte answer at epoch one", stored, ok)
	}
	replaced := mustStore(t, c, k2, narrowWire(20), 30, 0)
	if len(replaced.Wire) != 20 || replaced.TTL != 30 || replaced.Epoch != 1 {
		t.Fatalf("replacement = %+v, want twenty bytes with ttl 30", replaced)
	}
	report = c.Stats()
	if report.Answers != 3 || report.Bytes != 44 || report.Stores != 4 || report.Replacements != 1 {
		t.Fatalf("report after growth = %+v, want 44 resident bytes and one replacement", report)
	}
	mustStore(t, c, k2, narrowWire(8), 30, 0)
	report = c.Stats()
	if report.Answers != 3 || report.Bytes != 32 || report.Stores != 5 || report.Replacements != 2 {
		t.Fatalf("report after shrink = %+v, want 32 resident bytes and two replacements", report)
	}
}

func TestWideAnswerRejectedByPerAnswerCap(t *testing.T) {
	limits := testLimits()
	limits.ByteBudget = 4096
	limits.MaxAnswerBytes = 64
	c := impl.NewDNSAnswerCache(limits)
	key := answerKey("example.", "wide.example.")
	if _, err := c.StoreAnswer(key, narrowWire(64), 60, 0); err != nil {
		t.Fatalf("StoreAnswer of the largest allowed answer failed: %v", err)
	}
	if _, err := c.StoreAnswer(answerKey("example.", "wider.example."), narrowWire(65), 60, 0); !errors.Is(err, impl.ErrAnswerTooLarge) {
		t.Fatalf("oversized answer error = %v, want ErrAnswerTooLarge", err)
	}
	if _, err := c.StoreAnswer(answerKey("example.", "empty.example."), nil, 60, 0); !errors.Is(err, impl.ErrEmptyAnswer) {
		t.Fatalf("empty answer error = %v, want ErrEmptyAnswer", err)
	}
	if _, err := c.StoreAnswer(answerKey("example.", "zero-ttl.example."), narrowWire(12), 0, 0); !errors.Is(err, impl.ErrBadTTL) {
		t.Fatalf("zero ttl error = %v, want ErrBadTTL", err)
	}
	report := c.Stats()
	if report.Answers != 1 || report.Bytes != 64 || report.Stores != 1 || report.Rejections != 3 {
		t.Fatalf("report = %+v, want one 64 byte answer and three rejected stores", report)
	}
}

func TestStoreAnswerCountsResidentBytes(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	mustStore(t, c, answerKey("example.", "a.example."), narrowWire(10), 60, 0)
	if got := c.Stats().Bytes; got != 10 {
		t.Fatalf("resident bytes after first store = %d, want 10", got)
	}
	mustStore(t, c, answerKey("example.", "b.example."), narrowWire(12), 60, 0)
	if got := c.Stats().Bytes; got != 22 {
		t.Fatalf("resident bytes after second store = %d, want 22", got)
	}
}

func TestSetBudgetStoresValue(t *testing.T) {
	c := impl.NewDNSAnswerCache(impl.CacheLimits{ByteBudget: 64, MaxAnswerBytes: 64, MaxInflight: 4})
	if err := c.SetBudget(16); err != nil {
		t.Fatalf("SetBudget(16) failed: %v", err)
	}
	if got := c.Config().ByteBudget; got != 16 {
		t.Fatalf("budget after set = %d, want 16", got)
	}
}

func TestResolveMissReturnsOutcome(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	miss := mustResolve(t, c, "q-1", answerKey("example.", "lease.example."))
	if miss.Hit || len(miss.Wire) != 0 || miss.Epoch != 1 {
		t.Fatalf("miss = %+v, want a miss at epoch one", miss)
	}
}

func TestConcurrentResolversShareSingleLeaseSlot(t *testing.T) {
	limits := testLimits()
	limits.MaxInflight = 1
	c := impl.NewDNSAnswerCache(limits)
	key := answerKey("example.", "shared.example.")
	mustStore(t, c, key, narrowWire(12), 60, 0)
	var wg sync.WaitGroup
	problems := make(chan string, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			queryID := "q-" + strconv.Itoa(index)
			outcome, err := c.Resolve(queryID, key)
			if err != nil {
				problems <- queryID + ": " + err.Error()
				return
			}
			if !outcome.Hit || len(outcome.Wire) != 12 || outcome.Inflight != 0 {
				problems <- queryID + ": unexpected outcome"
			}
		}(i)
	}
	wg.Wait()
	close(problems)
	for problem := range problems {
		t.Fatalf("concurrent resolve failed: %s", problem)
	}
	report := c.Stats()
	if report.Queries != 32 || report.Hits != 32 || report.Misses != 0 || report.Inflight != 0 {
		t.Fatalf("report = %+v, want 32 hits and no open lease", report)
	}
}

func TestFlushZoneDropsAnswersAndAdvancesEpoch(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	k1 := answerKey("zone-one.", "a.zone-one.")
	k2 := answerKey("zone-one.", "b.zone-one.")
	k3 := answerKey("zone-two.", "a.zone-two.")
	mustStore(t, c, k1, narrowWire(10), 60, 0)
	mustStore(t, c, k2, narrowWire(10), 60, 0)
	mustStore(t, c, k3, narrowWire(10), 60, 0)
	removed, err := c.FlushZone("zone-one.")
	if err != nil {
		t.Fatalf("FlushZone failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed answers = %d, want 2", removed)
	}
	report := c.Stats()
	if report.Answers != 1 || report.Bytes != 10 || report.Flushes != 1 {
		t.Fatalf("report after flush = %+v, want one answer holding ten bytes", report)
	}
	if _, ok := c.Lookup(k1); ok {
		t.Fatal("flushed answer is still visible")
	}
	if stored, ok := c.Lookup(k3); !ok || stored.Epoch != 1 {
		t.Fatalf("Lookup(k3) = %+v/%v, want the untouched answer at epoch one", stored, ok)
	}
	fresh := mustStore(t, c, answerKey("zone-one.", "c.zone-one."), narrowWire(10), 60, 0)
	if fresh.Epoch != 2 {
		t.Fatalf("fresh answer epoch = %d, want 2", fresh.Epoch)
	}
	if report = c.Stats(); report.Answers != 2 || report.Bytes != 20 {
		t.Fatalf("report after fresh store = %+v, want two answers holding 20 bytes", report)
	}
	if removed, err = c.FlushZone("zone-one."); err != nil || removed != 1 {
		t.Fatalf("second flush = %d/%v, want one removed answer", removed, err)
	}
	if report = c.Stats(); report.Answers != 1 || report.Bytes != 10 || report.Flushes != 2 {
		t.Fatalf("report after second flush = %+v, want one answer and two flushes", report)
	}
	if _, err := c.FlushZone("zone-three."); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("unknown zone error = %v, want ErrZoneUnknown", err)
	}
	if _, err := c.FlushZone(""); !errors.Is(err, impl.ErrBlankZone) {
		t.Fatalf("blank zone error = %v, want ErrBlankZone", err)
	}
}

func TestFlushAdvancesZoneEpoch(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	key := answerKey("zone-one.", "seed.zone-one.")
	mustStore(t, c, key, narrowWire(12), 60, 0)
	if removed, err := c.FlushZone("zone-one."); err != nil || removed != 1 {
		t.Fatalf("flush = %d/%v, want one removed answer", removed, err)
	}
	fresh := mustStore(t, c, answerKey("zone-one.", "fresh.zone-one."), narrowWire(12), 60, 0)
	if fresh.Epoch != 2 {
		t.Fatalf("fresh answer epoch = %d, want 2", fresh.Epoch)
	}
}

func TestEvictReturnsBytesExactlyOnce(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	k1 := answerKey("example.", "evict-one.example.")
	k2 := answerKey("example.", "evict-two.example.")
	mustStore(t, c, k1, narrowWire(10), 60, 0)
	mustStore(t, c, k2, narrowWire(20), 60, 0)
	freed, err := c.Evict(k1)
	if err != nil || freed != 10 {
		t.Fatalf("Evict(k1) = %d/%v, want ten freed bytes", freed, err)
	}
	report := c.Stats()
	if report.Answers != 1 || report.Bytes != 20 || report.Evictions != 1 {
		t.Fatalf("report after evict = %+v, want one answer holding 20 bytes", report)
	}
	if _, err := c.Evict(k1); !errors.Is(err, impl.ErrAnswerMissing) {
		t.Fatalf("second evict error = %v, want ErrAnswerMissing", err)
	}
	if report = c.Stats(); report.Bytes != 20 || report.Answers != 1 || report.Evictions != 1 {
		t.Fatalf("report after repeated evict = %+v, want accounting unchanged", report)
	}
	if _, err := c.Evict(answerKey("example.", "absent.example.")); !errors.Is(err, impl.ErrAnswerMissing) {
		t.Fatalf("absent evict error = %v, want ErrAnswerMissing", err)
	}
	if _, err := c.Evict(impl.AnswerKey{Zone: "example.", Name: "bad.example."}); !errors.Is(err, impl.ErrBadKey) {
		t.Fatalf("invalid key error = %v, want ErrBadKey", err)
	}
	k3 := answerKey("example.", "evict-three.example.")
	mustStore(t, c, k3, narrowWire(5), 60, 0)
	if report = c.Stats(); report.Bytes != 25 {
		t.Fatalf("resident bytes = %d, want 25", report.Bytes)
	}
	if freed, err = c.Evict(k3); err != nil || freed != 5 {
		t.Fatalf("Evict(k3) = %d/%v, want five freed bytes", freed, err)
	}
	if stored, ok := c.Lookup(k2); !ok || len(stored.Wire) != 20 || stored.Epoch != 1 {
		t.Fatalf("Lookup(k2) = %+v/%v, want the surviving answer", stored, ok)
	}
}

func TestEvictRemovesEntry(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	key := answerKey("example.", "read.example.")
	mustStore(t, c, key, narrowWire(12), 60, 0)
	if _, err := c.Evict(key); err != nil {
		t.Fatalf("Evict failed: %v", err)
	}
	if _, ok := c.Lookup(key); ok {
		t.Fatal("evicted answer is still visible")
	}
	if report := c.Stats(); report.Evictions != 1 {
		t.Fatalf("evictions = %d, want 1", report.Evictions)
	}
}

func TestRestoreRejectsMalformedImages(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	own := answerKey("own.", "kept.own.")
	mustStore(t, c, own, narrowWire(6), 60, 0)
	before := c.Stats()
	cases := map[string][]byte{
		"nil payload":   nil,
		"empty payload": {},
		"bad json":      []byte("not-a-snapshot"),
	}
	for name, payload := range cases {
		if err := c.Restore(payload); !errors.Is(err, impl.ErrCorruptImage) {
			t.Fatalf("%s restore error = %v, want ErrCorruptImage", name, err)
		}
		if after := c.Stats(); after != before {
			t.Fatalf("%s restore changed stats to %+v, want %+v", name, after, before)
		}
		stored, ok := c.Lookup(own)
		if !ok || len(stored.Wire) != 6 {
			t.Fatalf("%s restore dropped the live answer: %+v/%v", name, stored, ok)
		}
	}
}

func TestRestoreReplacesStateAndPreservesAccounting(t *testing.T) {
	source := impl.NewDNSAnswerCache(testLimits())
	k1 := answerKey("zone-one.", "a.zone-one.")
	mustStore(t, source, k1, narrowWire(10), 60, 0)
	mustStore(t, source, answerKey("zone-one.", "b.zone-one."), narrowWire(20), 60, 0)
	mustStore(t, source, answerKey("zone-two.", "a.zone-two."), narrowWire(15), 60, 0)
	if freed, err := source.Evict(answerKey("zone-one.", "b.zone-one.")); err != nil || freed != 20 {
		t.Fatalf("source evict = %d/%v, want twenty freed bytes", freed, err)
	}
	mustResolve(t, source, "q-1", k1)
	if removed, err := source.FlushZone("zone-two."); err != nil || removed != 1 {
		t.Fatalf("source flush = %d/%v, want one removed answer", removed, err)
	}
	data := mustSnapshot(t, source)
	var image impl.CacheImage
	if err := json.Unmarshal(data, &image); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	if image.Version != impl.SnapshotVersion || image.ByteUsed != 10 || len(image.Answers) != 1 {
		t.Fatalf("image = %+v, want one answer holding ten bytes", image)
	}
	if image.Zones["zone-one."] != 1 || image.Zones["zone-two."] != 2 {
		t.Fatalf("image zones = %+v, want epochs one and two", image.Zones)
	}
	if image.Inflight != 0 || openLeases(image.Leases) != 0 {
		t.Fatalf("image leases = %+v, want no open lease", image.Leases)
	}

	target := impl.NewDNSAnswerCache(testLimits())
	mustStore(t, target, answerKey("kept.", "old.kept."), narrowWire(7), 60, 0)
	if err := target.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	report := target.Stats()
	if report.Answers != 1 || report.Bytes != 10 || report.Queries != 1 || report.Hits != 1 {
		t.Fatalf("restored report = %+v, want one answer, ten bytes and one hit", report)
	}
	if report.Stores != 3 || report.Evictions != 1 || report.Flushes != 1 || report.Restores != 1 {
		t.Fatalf("restored counters = %+v, want three stores, one evict, one flush and one restore", report)
	}
	if _, ok := target.Lookup(answerKey("kept.", "old.kept.")); ok {
		t.Fatal("restore kept an answer that is absent from the image")
	}
	stored, ok := target.Lookup(k1)
	if !ok || len(stored.Wire) != 10 || stored.Epoch != 1 {
		t.Fatalf("Lookup(k1) = %+v/%v, want the restored ten byte answer", stored, ok)
	}

	for i := range data {
		data[i] = 'x'
	}
	kept, ok := target.Lookup(k1)
	if !ok || kept.Wire[0] != 'a' {
		t.Fatalf("cache payload = %q/%v, want an independent copy after mutating the payload", kept.Wire, ok)
	}
	hit := mustResolve(t, target, "q-2", k1)
	if !hit.Hit || hit.Epoch != 1 || len(hit.Wire) != 10 {
		t.Fatalf("resolution = %+v, want a hit at epoch one", hit)
	}
	if report = target.Stats(); report.Queries != 2 || report.Hits != 2 {
		t.Fatalf("report after hit = %+v, want two queries and two hits", report)
	}
}

func TestExpiredAnswerMissesUntilEvicted(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	if err := c.SetClock(100); err != nil {
		t.Fatalf("SetClock(100) failed: %v", err)
	}
	if err := c.SetClock(99); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards clock error = %v, want ErrBadClock", err)
	}
	if err := c.SetClock(100); err != nil {
		t.Fatalf("equal clock failed: %v", err)
	}
	k1 := answerKey("example.", "short.example.")
	k2 := answerKey("example.", "long.example.")
	mustStore(t, c, k1, narrowWire(10), 10, 0)
	mustStore(t, c, k2, narrowWire(20), 30, 0)
	if err := c.SetClock(109); err != nil {
		t.Fatalf("SetClock(109) failed: %v", err)
	}
	if stored, ok := c.Lookup(k1); !ok || stored.StoredAt != 100 {
		t.Fatalf("Lookup(k1) at 109 = %+v/%v, want the live answer stored at 100", stored, ok)
	}
	early := mustResolve(t, c, "q-1", k1)
	if !early.Hit {
		t.Fatalf("resolution at 109 = %+v, want a hit", early)
	}
	if err := c.SetClock(110); err != nil {
		t.Fatalf("SetClock(110) failed: %v", err)
	}
	if _, ok := c.Lookup(k1); ok {
		t.Fatal("expired answer is still visible")
	}
	expired := mustResolve(t, c, "q-2", k1)
	if expired.Hit || expired.Inflight != 0 {
		t.Fatalf("resolution at 110 = %+v, want a miss", expired)
	}
	if report := c.Stats(); report.Bytes != 30 {
		t.Fatalf("resident bytes after expiry = %d, want the expired bytes still held", report.Bytes)
	}
	if freed, err := c.Evict(k1); err != nil || freed != 10 {
		t.Fatalf("Evict(k1) = %d/%v, want ten freed bytes", freed, err)
	}
	if err := c.SetClock(130); err != nil {
		t.Fatalf("SetClock(130) failed: %v", err)
	}
	if _, ok := c.Lookup(k2); ok {
		t.Fatal("later expired answer is still visible")
	}
	if late := mustResolve(t, c, "q-3", k2); late.Hit {
		t.Fatalf("resolution at 130 = %+v, want a miss", late)
	}
	if freed, err := c.Evict(k2); err != nil || freed != 20 {
		t.Fatalf("Evict(k2) = %d/%v, want twenty freed bytes", freed, err)
	}
	report := c.Stats()
	if report.Queries != 3 || report.Hits != 1 || report.Misses != 2 || report.Evictions != 2 || report.Bytes != 0 || report.Answers != 0 {
		t.Fatalf("report = %+v, want three queries, two evictions and an empty cache", report)
	}
}

func TestStatsCountsEveryResolutionOnce(t *testing.T) {
	c := impl.NewDNSAnswerCache(testLimits())
	key := answerKey("example.", "counted.example.")
	mustStore(t, c, key, narrowWire(12), 60, 0)
	if first := mustResolve(t, c, "q-1", key); !first.Hit {
		t.Fatalf("first resolution = %+v, want a hit", first)
	}
	if second := mustResolve(t, c, "q-2", answerKey("example.", "missing.example.")); second.Hit {
		t.Fatalf("second resolution = %+v, want a miss", second)
	}
	if third := mustResolve(t, c, "q-3", key); !third.Hit {
		t.Fatalf("third resolution = %+v, want a hit", third)
	}
	if freed, err := c.Evict(key); err != nil || freed != 12 {
		t.Fatalf("Evict = %d/%v, want twelve freed bytes", freed, err)
	}
	if fourth := mustResolve(t, c, "q-4", key); fourth.Hit {
		t.Fatalf("fourth resolution = %+v, want a miss", fourth)
	}
	report := c.Stats()
	if report.Queries != 4 || report.Hits != 2 || report.Misses != 2 || report.Inflight != 0 {
		t.Fatalf("report = %+v, want four queries split into two hits and two misses", report)
	}
	if report.Stores != 1 || report.Evictions != 1 || report.Bytes != 0 || report.Answers != 0 {
		t.Fatalf("report = %+v, want one store, one eviction and an empty cache", report)
	}
	served := map[string]bool{"q-1": true, "q-2": false, "q-3": true, "q-4": false}
	for queryID, wantServed := range served {
		state, err := c.QueryState(queryID)
		if err != nil {
			t.Fatalf("QueryState(%q) failed: %v", queryID, err)
		}
		if state.Open || state.Served != wantServed || state.Epoch != 1 {
			t.Fatalf("QueryState(%q) = %+v, want a finished query with served=%v", queryID, state, wantServed)
		}
	}
	if _, err := c.QueryState("q-never"); !errors.Is(err, impl.ErrQueryUnknown) {
		t.Fatalf("unknown query error = %v, want ErrQueryUnknown", err)
	}
}

func TestConcurrentFlushAndResolveClosesCleanly(t *testing.T) {
	limits := testLimits()
	limits.MaxInflight = 64
	c := impl.NewDNSAnswerCache(limits)
	key := answerKey("zone-one.", "hot.zone-one.")
	mustStore(t, c, key, narrowWire(12), 60, 0)
	payload := mustSnapshot(t, c)
	problems := make(chan string, 128)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			outcome, err := c.Resolve("q-"+strconv.Itoa(index), key)
			if err != nil {
				problems <- "resolve: " + err.Error()
				return
			}
			if outcome.Hit && len(outcome.Wire) != 12 {
				problems <- "resolve: hit with wrong payload length"
			}
			if !outcome.Hit && len(outcome.Wire) != 0 {
				problems <- "resolve: miss with payload"
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.FlushZone("zone-one."); err != nil {
				problems <- "flush: " + err.Error()
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Restore(payload); err != nil {
				problems <- "restore: " + err.Error()
			}
		}()
	}
	wg.Wait()
	close(problems)
	for problem := range problems {
		t.Fatalf("concurrent operation failed: %s", problem)
	}
	data := mustSnapshot(t, c)
	var image impl.CacheImage
	if err := json.Unmarshal(data, &image); err != nil {
		t.Fatalf("final snapshot is not valid JSON: %v", err)
	}
	if got, want := image.ByteUsed, answerBytes(image.Answers); got != want {
		t.Fatalf("resident bytes = %d, want the sum of answer lengths %d", got, want)
	}
	if image.Report.Answers != len(image.Answers) || image.Report.Bytes != image.ByteUsed {
		t.Fatalf("image report = %+v, want it to match the payload", image.Report)
	}
	if image.Inflight != 0 || openLeases(image.Leases) != 0 {
		t.Fatalf("image leases = %+v, want every resolution to have released its lease", image.Leases)
	}
	if removed, err := c.FlushZone("zone-one."); err != nil || removed > 1 {
		t.Fatalf("final flush = %d/%v, want at most one removed answer", removed, err)
	}
	report := c.Stats()
	if report.Bytes != 0 || report.Answers != 0 || report.Inflight != 0 {
		t.Fatalf("final report = %+v, want an empty cache with no open lease", report)
	}
	if _, ok := c.Lookup(key); ok {
		t.Fatal("answer survived the final flush")
	}
}
