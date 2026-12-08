package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-07"
)

const safetyNetStressNow = int64(1_800_000_000)

func safetyNetStressConfig() impl.TfoConfig {
	return impl.TfoConfig{
		Secret:            "stress-secret",
		CookieLifetime:    60,
		ReplayWindow:      30,
		MaxEarlyData:      64,
		MaxBytesPerPrefix: 4096,
		MaxReplayEntries:  50_000,
	}
}

func safetyNetStressTuple() impl.Tuple {
	return impl.Tuple{
		SrcAddr: "198.51.100.7",
		DstAddr: "203.0.113.9",
		SrcPort: 40000,
		DstPort: 443,
	}
}

func TestAcceptanceHundredThousandInvalidEarlyDataDeliveries(t *testing.T) {
	g := impl.NewTfoCookieGate(safetyNetStressConfig())
	g.SetNow(safetyNetStressNow)
	tuple := safetyNetStressTuple()
	cookie, err := g.Issue(tuple)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}

	payload := []byte("0123456789abcdef")
	prime, err := g.Open(tuple, cookie, payload)
	if err != nil || !prime.Accepted {
		t.Fatalf("priming Open = %+v, %v; want acceptance", prime, err)
	}
	baselinePrefixBytes := g.PrefixBytes(tuple.SrcAddr)

	const attempts = 100_000
	const perPattern = attempts / 3
	rejectedBytes := 0
	replayRejected, crossPortRejected, expiredRejected := 0, 0, 0

	record := func(admission impl.Admission, err error) {
		t.Helper()
		if admission.Accepted || admission.EarlyDataBytes != 0 || !admission.Fallback {
			t.Fatalf("invalid early data was delivered: admission=%+v err=%v", admission, err)
		}
		rejectedBytes += admission.EarlyDataBytes
	}

	for i := 0; i < perPattern; i++ {
		admission, err := g.Open(tuple, cookie, payload)
		if !errors.Is(err, impl.ErrCookieReplay) {
			t.Fatalf("replay attempt %d error = %v, want ErrCookieReplay", i, err)
		}
		record(admission, err)
		replayRejected++
	}

	crossPortTuple := tuple
	crossPortTuple.DstPort = 8443
	for i := 0; i < perPattern; i++ {
		admission, err := g.Open(crossPortTuple, cookie, payload)
		if !errors.Is(err, impl.ErrCookieTupleMismatch) {
			t.Fatalf("cross-port attempt %d error = %v, want ErrCookieTupleMismatch", i, err)
		}
		record(admission, err)
		crossPortRejected++
	}

	g.SetNow(cookie.ExpiresAt)
	for i := 0; i < attempts-2*perPattern; i++ {
		admission, err := g.Open(tuple, cookie, payload)
		if !errors.Is(err, impl.ErrCookieExpired) {
			t.Fatalf("expired attempt %d error = %v, want ErrCookieExpired", i, err)
		}
		record(admission, err)
		expiredRejected++
	}

	if got := replayRejected + crossPortRejected + expiredRejected; got != attempts {
		t.Fatalf("sampled attempts = %d, want %d", got, attempts)
	}
	if rejectedBytes != 0 {
		t.Fatalf("rejected early-data bytes delivered = %d, want 0", rejectedBytes)
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != baselinePrefixBytes {
		t.Fatalf("PrefixBytes grew under attacks: got %d, want %d", got, baselinePrefixBytes)
	}

	t.Logf("attempts=%d replay=%d cross_port=%d expired=%d delivered_attack_bytes=%d prefix_bytes=%d",
		attempts, replayRejected, crossPortRejected, expiredRejected, rejectedBytes,
		g.PrefixBytes(tuple.SrcAddr))
}

func TestAcceptanceCapsHoldUnderConcurrentAdmission(t *testing.T) {
	cfg := safetyNetStressConfig()
	cfg.MaxBytesPerPrefix = 64
	cfg.MaxReplayEntries = 16
	cfg.MaxEarlyData = 4
	g := impl.NewTfoCookieGate(cfg)
	g.SetNow(safetyNetStressNow)

	const workers = 64
	cookies := make([]impl.Cookie, workers)
	tuples := make([]impl.Tuple, workers)
	for i := 0; i < workers; i++ {
		tuple := safetyNetStressTuple()
		tuple.DstPort = 1000 + i
		tuples[i] = tuple
		cookie, err := g.Issue(tuple)
		if err != nil {
			t.Fatalf("Issue(%+v) failed: %v", tuple, err)
		}
		cookies[i] = cookie
	}

	var wg sync.WaitGroup
	results := make(chan impl.Admission, workers)
	errorsSeen := make(chan error, workers*workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < workers; j++ {
				admission, err := g.Open(tuples[i], cookies[i], []byte("data"))
				if admission.Accepted && admission.EarlyDataBytes != 4 {
					err = errors.New("accepted without the expected four early-data bytes")
				}
				if admission.Accepted {
					results <- admission
				}
				if err != nil {
					errorsSeen <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(results)
	close(errorsSeen)

	acceptedBytes := 0
	acceptedCount := 0
	for admission := range results {
		acceptedBytes += admission.EarlyDataBytes
		acceptedCount++
	}
	for err := range errorsSeen {
		if !errors.Is(err, impl.ErrCookieReplay) && !errors.Is(err, impl.ErrOverBudget) &&
			!errors.Is(err, impl.ErrPrefixBudget) {
			t.Fatalf("unexpected concurrent admission error: %v", err)
		}
	}

	if acceptedBytes > cfg.MaxBytesPerPrefix {
		t.Fatalf("accepted bytes = %d, cap = %d", acceptedBytes, cfg.MaxBytesPerPrefix)
	}
	if got := g.PrefixBytes(safetyNetStressTuple().SrcAddr); got != acceptedBytes {
		t.Fatalf("PrefixBytes = %d, admitted bytes = %d", got, acceptedBytes)
	}
	if got := g.ReplayEntries(); got > cfg.MaxReplayEntries {
		t.Fatalf("ReplayEntries = %d, cap = %d", got, cfg.MaxReplayEntries)
	}
	stats := g.Stats()
	if stats.Accepted != acceptedCount || stats.BytesAccepted != acceptedBytes {
		t.Fatalf("stats = %+v, admitted count/bytes = %d/%d", stats, acceptedCount, acceptedBytes)
	}

	t.Logf("concurrent admissions=%d accepted=%d bytes=%d replay_entries=%d",
		workers*workers, acceptedCount, acceptedBytes, g.ReplayEntries())
}

func TestAcceptanceRestartRejectsEveryPreRestartCookie(t *testing.T) {
	g := impl.NewTfoCookieGate(safetyNetStressConfig())
	g.SetNow(safetyNetStressNow)
	tuple := safetyNetStressTuple()

	cookie, err := g.Issue(tuple)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	for restart := 0; restart < 500; restart++ {
		data, err := g.Snapshot()
		if err != nil {
			t.Fatalf("Snapshot %d failed: %v", restart, err)
		}
		restored := impl.NewTfoCookieGate(impl.TfoConfig{})
		if err := restored.Restore(data); err != nil {
			t.Fatalf("Restore %d failed: %v", restart, err)
		}

		admission, err := restored.Open(tuple, cookie, []byte("pre-restart-data"))
		if !errors.Is(err, impl.ErrCookieGeneration) || admission.Accepted || admission.EarlyDataBytes != 0 {
			t.Fatalf("restart %d admitted old cookie: admission=%+v err=%v", restart, admission, err)
		}
		cookie, err = restored.Issue(tuple)
		if err != nil {
			t.Fatalf("Issue after restart %d failed: %v", restart, err)
		}
		g = restored
	}
	if got := g.PrefixBytes(tuple.SrcAddr); got != 0 {
		t.Fatalf("prefix bytes after restart attacks = %d, want 0", got)
	}
}

func TestAcceptanceReplayCapHotPath(t *testing.T) {
	cfg := safetyNetStressConfig()
	cfg.CookieLifetime = 120
	cfg.ReplayWindow = 60
	cfg.MaxEarlyData = 1
	cfg.MaxBytesPerPrefix = 1
	cfg.MaxReplayEntries = 20_000
	g := impl.NewTfoCookieGate(cfg)
	g.SetNow(safetyNetStressNow)

	for i := 0; i < cfg.MaxReplayEntries; i++ {
		tuple := safetyNetStressTuple()
		tuple.SrcAddr = fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		tuple.SrcPort = 10000 + i
		tuple.DstPort = 20000 + i
		cookie, err := g.Issue(tuple)
		if err != nil {
			t.Fatalf("fill Issue %d failed: %v", i, err)
		}
		admission, err := g.Open(tuple, cookie, []byte{'x'})
		if err != nil || !admission.Accepted || admission.EarlyDataBytes != 1 {
			t.Fatalf("fill Open %d = %+v, %v", i, admission, err)
		}
	}
	if got := g.ReplayEntries(); got != cfg.MaxReplayEntries {
		t.Fatalf("filled ReplayEntries = %d, want %d", got, cfg.MaxReplayEntries)
	}

	const attempts = 100_000
	for i := 0; i < attempts; i++ {
		tuple := safetyNetStressTuple()
		tuple.SrcAddr = fmt.Sprintf("203.0.%d.%d", (i/256)%250, i%256)
		tuple.SrcPort = 10000 + i%50000
		tuple.DstPort = 30000 + i%30000
		cookie, err := g.Issue(tuple)
		if err != nil {
			t.Fatalf("attack Issue %d failed: %v", i, err)
		}
		admission, err := g.Open(tuple, cookie, []byte{'x'})
		if !errors.Is(err, impl.ErrOverBudget) || admission.Accepted || admission.EarlyDataBytes != 0 {
			t.Fatalf("attack Open %d = %+v, %v; want over-budget rejection", i, admission, err)
		}
		if got := g.ReplayEntries(); got > cfg.MaxReplayEntries {
			t.Fatalf("ReplayEntries = %d, cap = %d", got, cfg.MaxReplayEntries)
		}
	}

	if got := g.ReplayEntries(); got != cfg.MaxReplayEntries {
		t.Fatalf("final ReplayEntries = %d, want %d", got, cfg.MaxReplayEntries)
	}
	if got := g.Stats().BytesAccepted; got != cfg.MaxReplayEntries {
		t.Fatalf("BytesAccepted = %d, want %d", got, cfg.MaxReplayEntries)
	}
	t.Logf("fills=%d attacks=%d replay_entries=%d accepted_bytes=%d",
		cfg.MaxReplayEntries, attempts, g.ReplayEntries(), g.Stats().BytesAccepted)
}
