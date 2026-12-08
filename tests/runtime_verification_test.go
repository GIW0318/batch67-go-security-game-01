package task

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-vuln-04"
)

func runtimeConfig() impl.GateConfig {
	return impl.GateConfig{
		MaxSlots:            256,
		HeaderDeadlineMs:    1000,
		MinProgressBytes:    64,
		MaxHeaderBytes:      1 << 20,
		MaxPerSourcePending: 8,
		MaxWaiting:          8192,
		MaxTrustedHops:      2,
	}
}

func runtimeRemote(i int) string {
	return fmt.Sprintf("10.%d.%d.%d:80", i/65536%256, i/256%256, i%256)
}

func runtimeGate(t *testing.T, cfg impl.GateConfig) *impl.SlowHeaderRequestGate {
	t.Helper()
	gate, err := impl.NewSlowHeaderRequestGate(cfg)
	if err != nil {
		t.Fatalf("new gate: %v", err)
	}
	return gate
}

func TestRuntimeSlowAccuracyAndApplication(t *testing.T) {
	cfg := runtimeConfig()
	cfg.MaxSlots = 300
	gate := runtimeGate(t, cfg)

	const slowCount, progressCount, appCount = 64, 64, 64
	ids := make([]string, 0, slowCount+progressCount+appCount)
	for i := 0; i < slowCount; i++ {
		id := fmt.Sprintf("slow-%03d", i)
		ids = append(ids, id)
		if _, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(i)}, 0); err != nil {
			t.Fatalf("accept %s: %v", id, err)
		}
		if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: id, TickMs: 0, Bytes: 10}); err != nil {
			t.Fatalf("chunk %s: %v", id, err)
		}
	}
	for i := 0; i < progressCount; i++ {
		id := fmt.Sprintf("progress-%03d", i)
		ids = append(ids, id)
		if _, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(slowCount + i)}, 0); err != nil {
			t.Fatalf("accept %s: %v", id, err)
		}
		if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: id, TickMs: 0, Bytes: cfg.MinProgressBytes}); err != nil {
			t.Fatalf("chunk %s: %v", id, err)
		}
	}
	for i := 0; i < appCount; i++ {
		id := fmt.Sprintf("app-%03d", i)
		ids = append(ids, id)
		if _, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(slowCount + progressCount + i)}, 0); err != nil {
			t.Fatalf("accept %s: %v", id, err)
		}
		if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: id, TickMs: 0, Bytes: cfg.MinProgressBytes, HeaderDone: true}); err != nil {
			t.Fatalf("chunk %s: %v", id, err)
		}
	}

	findings, err := gate.Evaluate(cfg.HeaderDeadlineMs)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(findings) != slowCount {
		t.Fatalf("slow findings=%d, want %d", len(findings), slowCount)
	}
	for i, finding := range findings {
		want := fmt.Sprintf("slow-%03d", i)
		if finding.ConnID != want || finding.Reason != "slow_header" || finding.Bytes != 10 {
			t.Fatalf("finding[%d]=%+v, want id=%s", i, finding, want)
		}
	}
	stats := gate.Stats()
	if stats.ActiveSlots != progressCount+appCount || stats.Pending != progressCount || stats.SlowRejected != slowCount || stats.Rejected != slowCount {
		t.Fatalf("stats after evaluate=%+v", stats)
	}
	if status, _ := gate.Inspect("app-000"); status.State != impl.StateApplication {
		t.Fatalf("application connection was judged: %+v", status)
	}
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "app-000", TickMs: 1000, Bytes: 1}); err != impl.ErrNotAssembling {
		t.Fatalf("application chunk error=%v, want ErrNotAssembling", err)
	}

	for _, id := range ids {
		_ = gate.Close(id, cfg.HeaderDeadlineMs)
	}
	stats = gate.Stats()
	if stats.ActiveSlots != 0 || stats.Pending != 0 || stats.Closed != progressCount+appCount {
		t.Fatalf("stats after close=%+v", stats)
	}
}

func TestRuntimeCapacityPromotionAndThroughput(t *testing.T) {
	cfg := runtimeConfig()
	gate := runtimeGate(t, cfg)

	for i := 0; i < cfg.MaxSlots; i++ {
		id := fmt.Sprintf("active-%04d", i)
		if _, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(i)}, 0); err != nil {
			t.Fatalf("accept active %d: %v", i, err)
		}
	}
	const queued = 600
	for i := 0; i < queued; i++ {
		id := fmt.Sprintf("wait-%04d", i)
		admission, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(cfg.MaxSlots + i)}, 0)
		if err != nil || admission.State != impl.StateWaiting {
			t.Fatalf("accept wait %d: admission=%+v err=%v", i, admission, err)
		}
	}
	stats := gate.Stats()
	if stats.ActiveSlots != cfg.MaxSlots || stats.Pending != cfg.MaxSlots || stats.Waiting != queued || stats.WaitingMax != queued {
		t.Fatalf("filled stats=%+v", stats)
	}
	for i := 0; i < cfg.MaxSlots; i++ {
		if err := gate.Close(fmt.Sprintf("active-%04d", i), 0); err != nil {
			t.Fatalf("close active %d: %v", i, err)
		}
	}
	promoted, err := gate.ProcessWaiting(0)
	if err != nil || len(promoted) != cfg.MaxSlots {
		t.Fatalf("first promotion len=%d err=%v", len(promoted), err)
	}
	stats = gate.Stats()
	if stats.ActiveSlots != cfg.MaxSlots || stats.Pending != cfg.MaxSlots || stats.Waiting != queued-cfg.MaxSlots {
		t.Fatalf("stats after first promotion=%+v", stats)
	}
	for _, admission := range promoted {
		if err := gate.Close(admission.ConnID, 0); err != nil {
			t.Fatalf("close promoted %s: %v", admission.ConnID, err)
		}
	}
	for gate.Stats().Waiting > 0 {
		promoted, err = gate.ProcessWaiting(0)
		if err != nil || len(promoted) == 0 {
			t.Fatalf("promotion len=%d err=%v", len(promoted), err)
		}
		for _, admission := range promoted {
			if err := gate.Close(admission.ConnID, 0); err != nil {
				t.Fatalf("close later promoted %s: %v", admission.ConnID, err)
			}
		}
	}
	if stats := gate.Stats(); stats.Waiting != 0 || stats.ActiveSlots != 0 {
		t.Fatalf("stats after queue drain=%+v", stats)
	}

	throughputGate := runtimeGate(t, cfg)
	const operations = 20000
	start := time.Now()
	for i := 0; i < operations; i++ {
		id := fmt.Sprintf("measure-%06d", i)
		if _, err := throughputGate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: runtimeRemote(i)}, 0); err != nil {
			t.Fatalf("throughput accept %d: %v", i, err)
		}
		if err := throughputGate.Close(id, 0); err != nil {
			t.Fatalf("throughput close %d: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	rate := float64(operations) / elapsed.Seconds()
	t.Logf("accept+close rate: %.0f/s (elapsed=%s)", rate, elapsed)
	if rate < 5000 {
		t.Fatalf("acceptance throughput %.0f/s < 5000/s", rate)
	}
}

func TestRuntimeConcurrentInterleavings(t *testing.T) {
	cfg := runtimeConfig()
	gate := runtimeGate(t, cfg)

	const workers, perWorker = 8, 1000
	var accepted int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			remote := runtimeRemote(worker)
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("concurrent-%d-%04d", worker, i)
				if _, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: remote}, 0); err != nil {
					t.Errorf("accept %s: %v", id, err)
					return
				}
				atomic.AddInt64(&accepted, 1)
			}
		}(worker)
	}
	wg.Wait()
	if accepted != workers*perWorker {
		t.Fatalf("accepted=%d", accepted)
	}

	var inspectWG sync.WaitGroup
	for i := 0; i < 8; i++ {
		inspectWG.Add(1)
		go func() {
			defer inspectWG.Done()
			for j := 0; j < 1000; j++ {
				_ = gate.Stats()
				_, _ = gate.Inspect(fmt.Sprintf("concurrent-%d-%04d", j%workers, j%perWorker))
				if j%100 == 0 {
					_ = gate.WaitingQueue()
				}
			}
		}()
	}
	inspectWG.Wait()

	for worker := 0; worker < workers; worker++ {
		for i := 0; i < perWorker; i++ {
			if err := gate.Close(fmt.Sprintf("concurrent-%d-%04d", worker, i), 0); err != nil {
				t.Fatalf("close: %v", err)
			}
		}
	}
	stats := gate.Stats()
	if stats.ActiveSlots != 0 || stats.Pending != 0 || stats.Waiting != 0 || stats.Closed != workers*perWorker {
		t.Fatalf("final stats=%+v", stats)
	}
}

func TestRuntimeBoundariesAndSnapshotRollback(t *testing.T) {
	gate := runtimeGate(t, runtimeConfig())

	if _, err := gate.Accept(impl.ConnRequest{ConnID: "", RemoteAddr: "10.0.0.1:80"}, 0); err != impl.ErrInvalidRequest {
		t.Fatalf("empty id error=%v", err)
	}
	if _, err := gate.Accept(impl.ConnRequest{ConnID: "bad-remote", RemoteAddr: ""}, 0); err != impl.ErrInvalidRequest {
		t.Fatalf("empty remote error=%v", err)
	}
	if _, err := gate.Accept(impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.1"}, 0); err != nil {
		t.Fatalf("accept bare remote: %v", err)
	}
	if _, err := gate.Accept(impl.ConnRequest{ConnID: "c1", RemoteAddr: "10.0.0.2:80"}, 0); err != impl.ErrDuplicateConn {
		t.Fatalf("duplicate error=%v", err)
	}
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "missing", TickMs: 0}); err != impl.ErrUnknownConn {
		t.Fatalf("unknown receive error=%v", err)
	}
	if _, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 0, Bytes: -1}); err != impl.ErrInvalidHeader {
		t.Fatalf("negative chunk error=%v", err)
	}
	status, err := gate.ReceiveHeaders(impl.HeaderChunk{ConnID: "c1", TickMs: 0, Bytes: runtimeConfig().MaxHeaderBytes})
	if err != nil {
		t.Fatalf("exact max header error=%v", err)
	}
	if status.State != impl.StateAssembling {
		t.Fatalf("exact max state=%+v", status)
	}
	if _, err := gate.Evaluate(-1); err != impl.ErrTickOrder {
		t.Fatalf("negative tick error=%v", err)
	}
	if _, err := gate.Evaluate(0); err != nil {
		t.Fatalf("first tick error=%v", err)
	}
	if _, err := gate.Evaluate(-1); err != impl.ErrTickOrder {
		t.Fatalf("backwards evaluate error=%v", err)
	}

	before := gate.Stats()
	for _, payload := range [][]byte{nil, []byte("not-json"), []byte("{}"), []byte(`{"version":1,"accepted":-1}`)} {
		if err := gate.Restore(payload); err != impl.ErrBadSnapshot {
			t.Fatalf("restore(%q) error=%v", payload, err)
		}
		if after := gate.Stats(); after != before {
			t.Fatalf("bad restore mutated stats: before=%+v after=%+v", before, after)
		}
	}

	if err := gate.Close("c1", 0); err != nil {
		t.Fatalf("close c1: %v", err)
	}
	if err := gate.Close("c1", 0); err != impl.ErrAlreadyClosed {
		t.Fatalf("duplicate close error=%v", err)
	}
	if stats := gate.Stats(); stats.ActiveSlots != 0 || stats.Pending != 0 || stats.Closed != 1 {
		t.Fatalf("duplicate close mutated stats: %+v", stats)
	}
}

func TestRuntimeSourceQuotaAndForgedChain(t *testing.T) {
	cfg := runtimeConfig()
	gate := runtimeGate(t, cfg)

	for i := 0; i < 300; i++ {
		id := fmt.Sprintf("same-source-%03d", i)
		admission, err := gate.Accept(impl.ConnRequest{ConnID: id, RemoteAddr: "10.0.0.9:443"}, 0)
		if err != nil {
			t.Fatalf("accept same source %d: %v", i, err)
		}
		wantState := impl.StateWaiting
		if i < cfg.MaxPerSourcePending {
			wantState = impl.StateAssembling
		}
		if admission.State != wantState {
			t.Fatalf("same source %d state=%s want=%s", i, admission.State, wantState)
		}
	}
	stats := gate.Stats()
	if stats.ActiveSlots != cfg.MaxPerSourcePending || stats.Waiting != 300-cfg.MaxPerSourcePending {
		t.Fatalf("source quota stats=%+v", stats)
	}
	for i := 0; i < cfg.MaxPerSourcePending; i++ {
		if err := gate.Close(fmt.Sprintf("same-source-%03d", i), 0); err != nil {
			t.Fatalf("close same source %d: %v", i, err)
		}
	}
	promoted, err := gate.ProcessWaiting(0)
	if err != nil || len(promoted) != cfg.MaxPerSourcePending {
		t.Fatalf("source quota promotion len=%d err=%v", len(promoted), err)
	}

	strictCfg := runtimeConfig()
	strictCfg.MaxTrustedHops = 1
	strictGate := runtimeGate(t, strictCfg)
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("forged-%03d", i)
		admission, err := strictGate.Accept(impl.ConnRequest{
			ConnID:       id,
			RemoteAddr:   "10.0.0.20:443",
			ForwardedFor: []string{fmt.Sprintf("203.0.113.%d", i), "10.0.0.21"},
		}, 0)
		if err != nil {
			t.Fatalf("accept forged %d: %v", i, err)
		}
		if !admission.StrictQuota {
			t.Fatalf("forged %d lost strict quota: %+v", i, admission)
		}
		wantState := impl.StateWaiting
		if i == 0 {
			wantState = impl.StateAssembling
		}
		if admission.State != wantState {
			t.Fatalf("forged %d state=%s want=%s", i, admission.State, wantState)
		}
	}
	strictStats := strictGate.Stats()
	if strictStats.ActiveSlots != 1 || strictStats.Waiting != 99 || strictStats.StrictSources != 1 {
		t.Fatalf("strict quota stats=%+v", strictStats)
	}
}
