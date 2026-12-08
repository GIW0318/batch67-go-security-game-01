package task

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-other-03"
)

func extraBuild64(prefix string, chunkBytes int, corrupt int) ([]impl.SubItem, [][]byte) {
	items := make([]impl.SubItem, 64)
	payloads := make([][]byte, 64)
	for i := 0; i < 64; i++ {
		good := make([]byte, chunkBytes)
		for j := range good {
			good[j] = byte(i + j*7)
		}
		payload := append([]byte(nil), good...)
		if i == corrupt {
			payload[0] ^= 0xFF
		}
		payloads[i] = payload
		items[i] = impl.SubItem{
			ItemID:   fmt.Sprintf("%s-%02d", prefix, i),
			Version:  1,
			Bytes:    int64(chunkBytes),
			Checksum: checksumOf(good),
		}
	}
	return items, payloads
}

func TestWorkshopExtraGoal1PackingThreshold(t *testing.T) {
	cfg := impl.WorkshopConfig{DiskBudget: 100000, MaxBatchItems: 64, RetainFrames: 5}
	for seed := int64(1); seed <= 24; seed++ {
		rng := xwNewRand(seed * 7919)
		items := make([]impl.SubItem, 64)
		lo, hi := int64(2500), int64(8333)
		for i := range items {
			items[i] = impl.SubItem{ItemID: fmt.Sprintf("m%02d", i), Version: 1, Bytes: lo + int64(rng.Intn(int(hi-lo+1)))}
		}
		w := newWarden(cfg)
		mustSubscribe(t, w, subscription("pack", items...))
		res := mustAdmit(t, w, "pack", 0)
		left := w.BudgetLeft()
		if left < 0 {
			t.Fatalf("seed %d overrun: BudgetLeft=%d", seed, left)
		}
		var admittedBytes int64
		for _, id := range res.Admitted {
			for _, it := range items {
				if it.ItemID == id {
					admittedBytes += it.Bytes
				}
			}
		}
		ratio := float64(admittedBytes) / float64(cfg.DiskBudget)
		if ratio < 0.90 {
			t.Fatalf("seed %d utilization %.4f < 0.90 admitted=%d deferred=%d", seed, ratio, admittedBytes, len(res.Deferred))
		}
	}

	head := newWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	mustSubscribe(t, head, subscription("h", subItem("a", 60, 0), subItem("b", 70, 0), subItem("c", 40, 0)))
	res := mustAdmit(t, head, "h", 0)
	if got := fmt.Sprintf("%v/%v", res.Admitted, res.Deferred); got != "[a c]/[b]" {
		t.Fatalf("headline selection = %s", got)
	}
	if head.BudgetLeft() != 0 {
		t.Fatalf("headline BudgetLeft=%d want 0", head.BudgetLeft())
	}
}

func TestWorkshopExtraGoal2Switch64LatencyAndAtomicity(t *testing.T) {
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 40, MaxBatchItems: 64, RetainFrames: 5}

	w := newWarden(cfg)
	items, payloads := extraBuild64("ok", 256, -1)
	mustSubscribe(t, w, subscription("good", items...))
	mustAdmit(t, w, "good", 0)
	for i := range items {
		mustStage(t, w, "good", items[i].ItemID, 0, payloads[i])
	}
	start := time.Now()
	res, err := w.Commit("good", 1)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("good 64 commit: %v", err)
	}
	if len(res.Enabled) != 64 {
		t.Fatalf("enabled=%d want 64", len(res.Enabled))
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("64-item switch took %v, want < 200ms", elapsed)
	}
	t.Logf("64-item Commit elapsed=%v", elapsed)

	faults := []struct {
		name    string
		corrupt int
		missing bool
	}{
		{name: "checksum", corrupt: 7},
		{name: "missing-chunk", missing: true},
	}
	for _, fc := range faults {
		fw := newWarden(cfg)
		fitems, fpayloads := extraBuild64("f-"+fc.name, 128, fc.corrupt)
		mustSubscribe(t, fw, subscription("f", fitems...))
		mustAdmit(t, fw, "f", 0)
		for i := range fitems {
			if fc.missing && i == 63 {
				continue
			}
			mustStage(t, fw, "f", fitems[i].ItemID, 0, fpayloads[i])
		}
		if _, err := fw.Commit("f", 1); !errors.Is(err, impl.ErrBatchVerification) {
			t.Fatalf("%s: commit err=%v want ErrBatchVerification", fc.name, err)
		}
		if got := fw.Enabled(); len(got) != 0 {
			t.Fatalf("%s: partial enable %v", fc.name, got)
		}
		if fw.BudgetLeft() != cfg.DiskBudget {
			t.Fatalf("%s: BudgetLeft=%d want full release %d", fc.name, fw.BudgetLeft(), cfg.DiskBudget)
		}
		if len(fw.Staged("f")) != 0 {
			t.Fatalf("%s: staging not cleared", fc.name)
		}
		if st := fw.Stats(); st.Rollbacks != 1 || st.Commits != 0 {
			t.Fatalf("%s: stats=%+v want rollback=1 commits=0", fc.name, st)
		}
	}

	// A failed switch must leave the previously enabled batch untouched.
	pw := newWarden(cfg)
	base := []impl.SubItem{
		subItem("b0", 10, checksumOf([]byte("b0"))),
		subItem("b1", 20, checksumOf([]byte("b1"))),
	}
	mustSubscribe(t, pw, subscription("base", base...))
	mustAdmit(t, pw, "base", 0)
	mustStage(t, pw, "base", "b0", 0, []byte("b0"))
	mustStage(t, pw, "base", "b1", 0, []byte("b1"))
	if _, err := pw.Commit("base", 1); err != nil {
		t.Fatal(err)
	}
	bitems, bpayloads := extraBuild64("bad", 64, 0)
	mustSubscribe(t, pw, subscription("bad", bitems...))
	mustAdmit(t, pw, "bad", 2)
	for i := range bitems {
		mustStage(t, pw, "bad", bitems[i].ItemID, 0, bpayloads[i])
	}
	if _, err := pw.Commit("bad", 3); !errors.Is(err, impl.ErrBatchVerification) {
		t.Fatalf("replacement failure err=%v", err)
	}
	if got := pw.Enabled(); !reflectDeepEqualStrings(got, []string{"b0", "b1"}) {
		t.Fatalf("previous enabled set changed: %v", got)
	}
	if pw.BudgetLeft() != cfg.DiskBudget-30 {
		t.Fatalf("budget left=%d want %d", pw.BudgetLeft(), cfg.DiskBudget-30)
	}
}

func TestWorkshopExtraTickRetentionBoundary(t *testing.T) {
	w := newWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	mustSubscribe(t, w, subscription("t", subItem("a", 10, 0)))
	mustAdmit(t, w, "t", 10)
	if got, err := w.Tick(15); err != nil || len(got) != 0 {
		t.Fatalf("Tick(15)=%v,%v want no abandon at age==retention", got, err)
	}
	if got, err := w.Tick(16); err != nil || !reflectDeepEqualStrings(got, []string{"t"}) {
		t.Fatalf("Tick(16)=%v,%v want [t]", got, err)
	}
	if w.BudgetLeft() != 100 || w.Stats().Abandoned != 1 {
		t.Fatalf("cleanup wrong: left=%d stats=%+v", w.BudgetLeft(), w.Stats())
	}
}

func TestWorkshopExtraCancelAfterReplacementKeepsCurrentEnabled(t *testing.T) {
	w := newWarden(workshopConfig())
	first := subscription("s1",
		subItem("a", 100, checksumOf([]byte("aa"))),
		subItem("b", 50, checksumOf([]byte("bb"))))
	mustSubscribe(t, w, first)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("aa"))
	mustStage(t, w, "s1", "b", 0, []byte("bb"))
	if _, err := w.Commit("s1", 1); err != nil {
		t.Fatal(err)
	}
	second := subscription("s2", subItem("c", 30, checksumOf([]byte("cc"))))
	mustSubscribe(t, w, second)
	mustAdmit(t, w, "s2", 2)
	mustStage(t, w, "s2", "c", 0, []byte("cc"))
	if _, err := w.Commit("s2", 3); err != nil {
		t.Fatal(err)
	}
	cr, err := w.Cancel("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cr.Released) != 0 || len(cr.Retained) != 0 {
		t.Fatalf("cancel old owner after replacement = %+v want empty", cr)
	}
	if got := w.Enabled(); !reflectDeepEqualStrings(got, []string{"c"}) {
		t.Fatalf("enabled=%v want [c]", got)
	}
	if w.BudgetLeft() != 970 {
		t.Fatalf("BudgetLeft=%d want 970", w.BudgetLeft())
	}
}

func TestWorkshopExtraConcurrentMixedLifecycle(t *testing.T) {
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 30, MaxBatchItems: 64, RetainFrames: 2}
	w := newWarden(cfg)
	hot := []string{"h0", "h1", "h2", "h3"}
	var panics, unexpected int64
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			rng := xwNewRand(int64(700 + g))
			defer func() {
				if rec := recover(); rec != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("panic in worker %d: %v", g, rec)
				}
			}()
			for op := 0; op < 200; op++ {
				id := hot[rng.Intn(len(hot))]
				items := []impl.SubItem{
					{ItemID: "it0", Version: 1, Bytes: 64, Checksum: checksumOf(xwCRCBytes(byte(op), 32))},
					{ItemID: "it1", Version: 1, Bytes: 96, Checksum: checksumOf(xwCRCBytes(byte(op+1), 32))},
				}
				sub := impl.Subscription{ID: id, Items: items}
				switch rng.Intn(8) {
				case 0:
					if _, err := w.Subscribe(sub); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
						t.Errorf("subscribe: %v", err)
					}
				case 1:
					if _, err := w.Admit(id, op%20); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
						t.Errorf("admit: %v", err)
					}
				case 2:
					if err := w.StageChunk(id, fmt.Sprintf("it%d", rng.Intn(2)), rng.Intn(3), xwCRCBytes(byte(op), 16)); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
					}
				case 3:
					if err := w.VerifyItem(id, "it0"); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
					}
				case 4:
					if _, err := w.Commit(id, op%20); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
					}
				case 5:
					if _, err := w.Cancel(id); err != nil && !extraKnownErr(err) {
						atomic.AddInt64(&unexpected, 1)
					}
				case 6:
					if _, err := w.Tick(op % 25); err != nil {
						t.Errorf("tick: %v", err)
					}
				default:
					_ = w.Enabled()
					_ = w.BudgetLeft()
					_ = w.Stats()
				}
			}
		}(g)
	}
	wg.Wait()
	if panics != 0 || unexpected != 0 {
		t.Fatalf("panics=%d unexpected=%d", panics, unexpected)
	}
	if w.BudgetLeft() < 0 {
		t.Fatalf("budget went negative: %d", w.BudgetLeft())
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore after chaos: %v", err)
	}
	if restored.BudgetLeft() != w.BudgetLeft() {
		t.Fatalf("restored left %d != live %d", restored.BudgetLeft(), w.BudgetLeft())
	}
}

func BenchmarkWorkshopCommit64(b *testing.B) {
	cfg := impl.WorkshopConfig{DiskBudget: 1 << 40, MaxBatchItems: 64, RetainFrames: 5}
	w := impl.NewWorkshopSubscriptionWarden(cfg)
	items, payloads := extraBuild64("bench", 256, -1)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("bench-%d", i)
		b.StopTimer()
		if _, err := w.Subscribe(impl.Subscription{ID: id, Items: items}); err != nil {
			b.Fatal(err)
		}
		if _, err := w.Admit(id, i); err != nil {
			b.Fatal(err)
		}
		for j := range items {
			if err := w.StageChunk(id, items[j].ItemID, 0, payloads[j]); err != nil {
				b.Fatal(err)
			}
		}
		b.StartTimer()
		if _, err := w.Commit(id, i); err != nil {
			b.Fatal(err)
		}
	}
}

func extraKnownErr(err error) bool {
	if err == nil {
		return true
	}
	for _, sentinel := range []error{
		impl.ErrInvalidConfig, impl.ErrBadSubscription, impl.ErrDependencyCycle,
		impl.ErrSubscriptionGone, impl.ErrNotAdmitted, impl.ErrBadChunk,
		impl.ErrVerifyFailed, impl.ErrNoBatch, impl.ErrBatchVerification,
		impl.ErrSubscriptionCanceled, impl.ErrBadSnapshot,
	} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

func reflectDeepEqualStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
