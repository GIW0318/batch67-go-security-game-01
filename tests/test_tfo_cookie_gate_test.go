package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-07"
)

const (
	tfoNow      = int64(1_800_000_000)
	tfoLifetime = int64(60)
)

func tfoTuple() impl.Tuple {
	return impl.Tuple{SrcAddr: "198.51.100.7", DstAddr: "203.0.113.9", SrcPort: 40000, DstPort: 443}
}

func newCookieGate(t *testing.T, cfg impl.TfoConfig) *impl.TfoCookieGate {
	t.Helper()
	g := impl.NewTfoCookieGate(cfg)
	g.SetNow(tfoNow)
	return g
}

func defaultTfoConfig() impl.TfoConfig {
	return impl.TfoConfig{
		Secret:            "gate-secret",
		CookieLifetime:    tfoLifetime,
		ReplayWindow:      30,
		MaxEarlyData:      16,
		MaxBytesPerPrefix: 48,
		MaxReplayEntries:  4,
	}
}

func mustIssue(t *testing.T, g *impl.TfoCookieGate, tuple impl.Tuple) impl.Cookie {
	t.Helper()
	cookie, err := g.Issue(tuple)
	if err != nil {
		t.Fatalf("Issue(%+v) failed: %v", tuple, err)
	}
	return cookie
}

func TestIssueValidatesConfigAndTuple(t *testing.T) {
	badConfigs := []impl.TfoConfig{
		{Secret: "", CookieLifetime: tfoLifetime, ReplayWindow: 30, MaxEarlyData: 8, MaxBytesPerPrefix: 32, MaxReplayEntries: 4},
		{Secret: "s", CookieLifetime: 0, ReplayWindow: 30, MaxEarlyData: 8, MaxBytesPerPrefix: 32, MaxReplayEntries: 4},
		{Secret: "s", CookieLifetime: tfoLifetime, ReplayWindow: 30, MaxEarlyData: -1, MaxBytesPerPrefix: 32, MaxReplayEntries: 4},
		{Secret: "s", CookieLifetime: tfoLifetime, ReplayWindow: 30, MaxEarlyData: 8, MaxBytesPerPrefix: 0, MaxReplayEntries: 4},
		{Secret: "s", CookieLifetime: tfoLifetime, ReplayWindow: 30, MaxEarlyData: 8, MaxBytesPerPrefix: 32, MaxReplayEntries: 0},
	}
	for _, cfg := range badConfigs {
		gate := newCookieGate(t, cfg)
		if _, err := gate.Issue(tfoTuple()); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("Issue(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	g := newCookieGate(t, defaultTfoConfig())
	if got := g.Config(); got.Secret != "gate-secret" || got.CookieLifetime != tfoLifetime || got.MaxReplayEntries != 4 {
		t.Fatalf("Config = %+v, want the configured limits", got)
	}
	badTuples := []impl.Tuple{
		{SrcAddr: "", DstAddr: "203.0.113.9", SrcPort: 40000, DstPort: 443},
		{SrcAddr: "198.51.100.7", DstAddr: "", SrcPort: 40000, DstPort: 443},
		{SrcAddr: "198.51.100.7", DstAddr: "203.0.113.9", SrcPort: 0, DstPort: 443},
		{SrcAddr: "198.51.100.7", DstAddr: "203.0.113.9", SrcPort: 40000, DstPort: 70000},
	}
	for _, tuple := range badTuples {
		if _, err := g.Issue(tuple); !errors.Is(err, impl.ErrInvalidTuple) {
			t.Fatalf("Issue(%+v) error = %v, want ErrInvalidTuple", tuple, err)
		}
	}
	if got := g.Now(); got != tfoNow {
		t.Fatalf("Now = %d, want %d", got, tfoNow)
	}
}

func TestIssueBindsTupleDeterministically(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	first := mustIssue(t, g, tuple)
	second := mustIssue(t, g, tuple)
	if first.Value == "" || first.Generation != 1 {
		t.Fatalf("cookie = %+v, want a value at generation 1", first)
	}
	if first.Value != second.Value {
		t.Fatalf("same tuple in one window produced %q and %q", first.Value, second.Value)
	}
	if first.ExpiresAt != tfoNow+tfoLifetime {
		t.Fatalf("ExpiresAt = %d, want %d", first.ExpiresAt, tfoNow+tfoLifetime)
	}
	g.SetNow(tfoNow + 10)
	third := mustIssue(t, g, tuple)
	if third.Value != first.Value {
		t.Fatalf("same tuple inside one window changed cookie value")
	}
	otherPort := tuple
	otherPort.DstPort = 8443
	if otherPortCookie := mustIssue(t, g, otherPort); otherPortCookie.Value == first.Value {
		t.Fatalf("different destination port produced the same cookie")
	}
	otherSource := tuple
	otherSource.SrcAddr = "198.51.100.8"
	if otherSourceCookie := mustIssue(t, g, otherSource); otherSourceCookie.Value == first.Value {
		t.Fatalf("different source address produced the same cookie")
	}
	if got := g.Stats().Issued; got != 5 {
		t.Fatalf("Issued = %d, want 5", got)
	}
}

func TestValidateChecksMalformedGenerationExpiry(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	cookie := mustIssue(t, g, tfoTuple())
	if err := g.Validate(cookie); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	blank := cookie
	blank.Value = ""
	if err := g.Validate(blank); !errors.Is(err, impl.ErrCookieMalformed) {
		t.Fatalf("blank value error = %v, want ErrCookieMalformed", err)
	}
	badTuple := cookie
	badTuple.Tuple.DstPort = 0
	if err := g.Validate(badTuple); !errors.Is(err, impl.ErrCookieMalformed) {
		t.Fatalf("bad tuple error = %v, want ErrCookieMalformed", err)
	}
	foreign := cookie
	foreign.Generation++
	if err := g.Validate(foreign); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("foreign generation error = %v, want ErrCookieGeneration", err)
	}
	g.SetNow(cookie.ExpiresAt)
	if err := g.Validate(cookie); !errors.Is(err, impl.ErrCookieExpired) {
		t.Fatalf("expired cookie error = %v, want ErrCookieExpired", err)
	}
}

func TestOpenAcceptsEarlyData(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	early := []byte("early-data")
	admission, err := g.Open(tuple, cookie, early)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if !admission.Accepted || admission.Fallback || admission.EarlyDataBytes != len(early) {
		t.Fatalf("admission = %+v, want accepted early data", admission)
	}
	if admission.Generation != g.Generation() {
		t.Fatalf("admission generation = %d, want %d", admission.Generation, g.Generation())
	}
	stats := g.Stats()
	if stats.Accepted != 1 || stats.Dropped != 0 || stats.Fallbacks != 0 || stats.BytesAccepted != len(early) {
		t.Fatalf("stats = %+v, want one accepted connection", stats)
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != len(early) {
		t.Fatalf("PrefixBytes = %d, want %d", got, len(early))
	}
	if got := g.ReplayEntries(); got != 1 {
		t.Fatalf("ReplayEntries = %d, want 1", got)
	}
}

func TestOpenRejectsTupleMismatch(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	issued := tfoTuple()
	cookie := mustIssue(t, g, issued)
	other := issued
	other.DstPort = 8443
	admission, err := g.Open(other, cookie, []byte("early"))
	if !errors.Is(err, impl.ErrCookieTupleMismatch) {
		t.Fatalf("mismatched tuple error = %v, want ErrCookieTupleMismatch", err)
	}
	if admission.Accepted || !admission.Fallback || admission.EarlyDataBytes != 0 {
		t.Fatalf("admission = %+v, want early data dropped with fallback", admission)
	}
	stats := g.Stats()
	if stats.Accepted != 0 || stats.Dropped != 1 || stats.Fallbacks != 1 {
		t.Fatalf("stats = %+v, want one dropped attempt", stats)
	}
	if got := g.PrefixBytes(issued.SrcAddr); got != 0 {
		t.Fatalf("PrefixBytes = %d, want 0", got)
	}
	if got := g.ReplayEntries(); got != 0 {
		t.Fatalf("ReplayEntries = %d, want 0", got)
	}
}

func TestOpenRejectsExpiredAndForeignGeneration(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	foreign := cookie
	foreign.Generation++
	if admission, err := g.Open(tuple, foreign, []byte("x")); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("foreign generation error = %v, want ErrCookieGeneration", err)
	} else if admission.Accepted || !admission.Fallback {
		t.Fatalf("foreign admission = %+v, want fallback", admission)
	}
	g.SetNow(cookie.ExpiresAt)
	if admission, err := g.Open(tuple, cookie, []byte("x")); !errors.Is(err, impl.ErrCookieExpired) {
		t.Fatalf("expired error = %v, want ErrCookieExpired", err)
	} else if admission.Accepted || !admission.Fallback || admission.EarlyDataBytes != 0 {
		t.Fatalf("expired admission = %+v, want dropped early data", admission)
	}
	if got := g.Stats().Dropped; got != 2 {
		t.Fatalf("Dropped = %d, want 2", got)
	}
}

func TestOpenRejectsReplay(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	if _, err := g.Open(tuple, cookie, []byte("first")); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	g.SetNow(tfoNow + 1)
	admission, err := g.Open(tuple, cookie, []byte("second"))
	if !errors.Is(err, impl.ErrCookieReplay) {
		t.Fatalf("replay error = %v, want ErrCookieReplay", err)
	}
	if admission.Accepted || !admission.Fallback || admission.EarlyDataBytes != 0 {
		t.Fatalf("replay admission = %+v, want dropped early data", admission)
	}
	stats := g.Stats()
	if stats.Accepted != 1 || stats.Dropped != 1 || stats.BytesAccepted != len("first") {
		t.Fatalf("stats = %+v, want one accepted and one dropped attempt", stats)
	}
	g.SetNow(tfoNow + 31)
	if admission, err := g.Open(tuple, cookie, []byte("later")); err != nil {
		t.Fatalf("Open after replay window failed: %v", err)
	} else if !admission.Accepted {
		t.Fatalf("admission after replay window = %+v, want acceptance", admission)
	}
	if got := g.Stats().Accepted; got != 2 {
		t.Fatalf("Accepted = %d, want 2", got)
	}
}

func TestConcurrentOpenSingleWinner(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			admission, err := g.Open(tuple, cookie, []byte("d"))
			if err == nil && !admission.Accepted {
				err = errors.New("accepted result without acceptance flag")
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, replays := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, impl.ErrCookieReplay):
			replays++
		default:
			t.Fatalf("unexpected admission error: %v", err)
		}
	}
	if accepted != 1 || replays != workers-1 {
		t.Fatalf("accepted = %d replays = %d, want one winner", accepted, replays)
	}
	if got := g.Stats().Accepted; got != 1 {
		t.Fatalf("Accepted = %d, want 1", got)
	}
	if got := g.ReplayEntries(); got != 1 {
		t.Fatalf("ReplayEntries = %d, want 1", got)
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != 1 {
		t.Fatalf("PrefixBytes = %d, want 1", got)
	}
}

func TestEarlyDataLimit(t *testing.T) {
	cfg := defaultTfoConfig()
	cfg.MaxEarlyData = 4
	g := newCookieGate(t, cfg)
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	admission, err := g.Open(tuple, cookie, []byte("12345"))
	if !errors.Is(err, impl.ErrEarlyDataTooLarge) {
		t.Fatalf("oversized early data error = %v, want ErrEarlyDataTooLarge", err)
	}
	if admission.Accepted || !admission.Fallback || admission.EarlyDataBytes != 0 {
		t.Fatalf("admission = %+v, want dropped early data", admission)
	}
	if got := g.ReplayEntries(); got != 0 {
		t.Fatalf("ReplayEntries = %d, want 0 after a dropped attempt", got)
	}
	if admission, err := g.Open(tuple, cookie, []byte("1234")); err != nil {
		t.Fatalf("Open at the limit failed: %v", err)
	} else if !admission.Accepted || admission.EarlyDataBytes != 4 {
		t.Fatalf("admission at the limit = %+v, want acceptance", admission)
	}
}

func TestPrefixByteBudget(t *testing.T) {
	cfg := defaultTfoConfig()
	cfg.MaxBytesPerPrefix = 10
	cfg.MaxEarlyData = 16
	cfg.MaxReplayEntries = 8
	g := newCookieGate(t, cfg)
	first := tfoTuple()
	second := first
	second.DstPort = 8443
	firstCookie := mustIssue(t, g, first)
	secondCookie := mustIssue(t, g, second)
	if _, err := g.Open(first, firstCookie, []byte("123456")); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	admission, err := g.Open(second, secondCookie, []byte("123456"))
	if !errors.Is(err, impl.ErrPrefixBudget) {
		t.Fatalf("prefix budget error = %v, want ErrPrefixBudget", err)
	}
	if admission.Accepted || !admission.Fallback {
		t.Fatalf("admission = %+v, want fallback", admission)
	}
	if got := g.PrefixBytes(first.SrcAddr); got != 6 {
		t.Fatalf("PrefixBytes = %d, want 6", got)
	}
	other := first
	other.SrcAddr = "198.51.100.8"
	otherCookie := mustIssue(t, g, other)
	if admission, err := g.Open(other, otherCookie, []byte("123456")); err != nil {
		t.Fatalf("other prefix Open failed: %v", err)
	} else if !admission.Accepted {
		t.Fatalf("other prefix admission = %+v, want acceptance", admission)
	}
	if got := g.PrefixBytes("198.51.100.8"); got != 6 {
		t.Fatalf("other PrefixBytes = %d, want 6", got)
	}
	if got := g.PrefixBytes("192.0.2.200"); got != 0 {
		t.Fatalf("unknown PrefixBytes = %d, want 0", got)
	}
}

func TestReplayTableBudget(t *testing.T) {
	cfg := defaultTfoConfig()
	cfg.CookieLifetime = 120
	cfg.ReplayWindow = 10
	cfg.MaxReplayEntries = 2
	cfg.MaxBytesPerPrefix = 128
	g := newCookieGate(t, cfg)
	first := tfoTuple()
	second := first
	second.DstPort = 8443
	third := first
	third.DstPort = 9443
	firstCookie := mustIssue(t, g, first)
	secondCookie := mustIssue(t, g, second)
	thirdCookie := mustIssue(t, g, third)
	if _, err := g.Open(first, firstCookie, []byte("a")); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	if _, err := g.Open(second, secondCookie, []byte("b")); err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	admission, err := g.Open(third, thirdCookie, []byte("c"))
	if !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("replay budget error = %v, want ErrOverBudget", err)
	}
	if admission.Accepted || !admission.Fallback {
		t.Fatalf("admission = %+v, want fallback", admission)
	}
	if got := g.ReplayEntries(); got != 2 {
		t.Fatalf("ReplayEntries = %d, want 2", got)
	}
	g.SetNow(tfoNow + 11)
	if admission, err := g.Open(third, thirdCookie, []byte("c")); err != nil {
		t.Fatalf("Open after replay window failed: %v", err)
	} else if !admission.Accepted {
		t.Fatalf("admission after window = %+v, want acceptance", admission)
	}
	if got := g.ReplayEntries(); got != 1 {
		t.Fatalf("ReplayEntries after purge = %d, want 1", got)
	}
}

func TestRotateInvalidatesCookies(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	generation, err := g.Rotate()
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if generation != cookie.Generation+1 {
		t.Fatalf("Rotate generation = %d, want %d", generation, cookie.Generation+1)
	}
	if got := g.Generation(); got != generation {
		t.Fatalf("Generation = %d, want %d", got, generation)
	}
	if err := g.Validate(cookie); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("stale cookie error = %v, want ErrCookieGeneration", err)
	}
	if admission, err := g.Open(tuple, cookie, []byte("x")); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("stale open error = %v, want ErrCookieGeneration", err)
	} else if admission.Accepted || !admission.Fallback {
		t.Fatalf("stale admission = %+v, want fallback", admission)
	}
	fresh := mustIssue(t, g, tuple)
	if fresh.Generation != generation {
		t.Fatalf("fresh cookie generation = %d, want %d", fresh.Generation, generation)
	}
	if admission, err := g.Open(tuple, fresh, nil); err != nil {
		t.Fatalf("fresh Open failed: %v", err)
	} else if !admission.Accepted || admission.EarlyDataBytes != 0 {
		t.Fatalf("fresh admission = %+v, want acceptance without early data", admission)
	}
}

func TestSnapshotRestoreInvalidatesOldCookies(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	cookie := mustIssue(t, g, tuple)
	if _, err := g.Open(tuple, cookie, []byte("abc")); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTfoCookieGate(impl.TfoConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() {
		t.Fatalf("restored Config = %+v, want %+v", restored.Config(), g.Config())
	}
	if got, want := restored.Generation(), g.Generation()+1; got != want {
		t.Fatalf("restored generation = %d, want %d", got, want)
	}
	if got := restored.ReplayEntries(); got != 0 {
		t.Fatalf("restored ReplayEntries = %d, want 0", got)
	}
	if err := restored.Validate(cookie); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("pre-restart cookie error = %v, want ErrCookieGeneration", err)
	}
	if admission, err := restored.Open(tuple, cookie, []byte("x")); !errors.Is(err, impl.ErrCookieGeneration) {
		t.Fatalf("pre-restart open error = %v, want ErrCookieGeneration", err)
	} else if admission.Accepted {
		t.Fatalf("pre-restart admission = %+v, want rejection", admission)
	}
	if got := restored.Stats().Accepted; got != 1 {
		t.Fatalf("restored Accepted = %d, want 1", got)
	}
	if got := restored.Now(); got != tfoNow {
		t.Fatalf("restored Now = %d, want %d", got, tfoNow)
	}
	fresh := mustIssue(t, restored, tuple)
	if admission, err := restored.Open(tuple, fresh, []byte("abc")); err != nil {
		t.Fatalf("Open after restore failed: %v", err)
	} else if !admission.Accepted {
		t.Fatalf("admission after restore = %+v, want acceptance", admission)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	if _, err := g.Open(tuple, mustIssue(t, g, tuple), []byte("abc")); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty object restore error = %v, want ErrBadSnapshot", err)
	}
	if got := g.Generation(); got != 1 {
		t.Fatalf("generation after rejected restores = %d, want 1", got)
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != 3 {
		t.Fatalf("PrefixBytes after rejected restores = %d, want 3", got)
	}
	if got := g.ReplayEntries(); got != 1 {
		t.Fatalf("ReplayEntries after rejected restores = %d, want 1", got)
	}
}

func TestStatsAndPrefixBytes(t *testing.T) {
	g := newCookieGate(t, defaultTfoConfig())
	tuple := tfoTuple()
	first := mustIssue(t, g, tuple)
	second := mustIssue(t, g, tuple)
	if second.Value != first.Value {
		t.Fatalf("duplicate issue inside one window changed the value")
	}
	if _, err := g.Open(tuple, first, []byte("12345")); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	other := tuple
	other.DstPort = 8443
	if _, err := g.Open(other, second, []byte("x")); !errors.Is(err, impl.ErrCookieTupleMismatch) {
		t.Fatalf("mismatch error = %v, want ErrCookieTupleMismatch", err)
	}
	stats := g.Stats()
	if stats.Issued != 2 || stats.Accepted != 1 || stats.Dropped != 1 || stats.Fallbacks != 1 || stats.BytesAccepted != 5 {
		t.Fatalf("stats = %+v, want two issued and one accepted", stats)
	}
	if stats.ReplayEntries != 1 {
		t.Fatalf("stats replay entries = %d, want 1", stats.ReplayEntries)
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != 5 {
		t.Fatalf("PrefixBytes = %d, want 5", got)
	}
	if got := g.PrefixBytes("203.0.113.200"); got != 0 {
		t.Fatalf("unknown PrefixBytes = %d, want 0", got)
	}
	if got := g.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1", got)
	}
}
