package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-10"
)

func runtimeJoinConfig() impl.JoinConfig {
	return impl.JoinConfig{
		NetID:             "runtime-net",
		MaxDevices:        64,
		NonceWindow:       1 << 24,
		MaxPendingJoins:   8,
		MaxGenerations:    32,
		MaxFrameCount:     1 << 20,
		JoinWindow:        1 << 30,
		MaxJoinsPerWindow: 300_000,
	}
}

func runtimeRequest(t *testing.T, service *impl.LorawanJoinNonce, device string, nonce uint32, netID string) impl.JoinRequest {
	t.Helper()
	mic, err := service.DeviceMIC(device, nonce)
	if err != nil {
		t.Fatalf("DeviceMIC(%s, %d): %v", device, nonce, err)
	}
	return impl.JoinRequest{DevEUI: device, DevNonce: nonce, NetID: netID, MIC: mic}
}

func TestRuntime100KReplayRollbackNetworkMismatch(t *testing.T) {
	service := impl.NewLorawanJoinNonce(runtimeJoinConfig())
	service.SetNow(1)
	if err := service.RegisterDevice("dev-runtime", "root-runtime"); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}

	original := runtimeRequest(t, service, "dev-runtime", 1, "runtime-net")
	accept, err := service.HandleJoin(original)
	if err != nil {
		t.Fatalf("initial HandleJoin: %v", err)
	}
	if _, err := service.Confirm("dev-runtime", accept); err != nil {
		t.Fatalf("initial Confirm: %v", err)
	}

	badNet := runtimeRequest(t, service, "dev-runtime", 2, "foreign-net")
	rollback := runtimeRequest(t, service, "dev-runtime", 0, "runtime-net")
	falseAccepts := 0
	for i := 0; i < 100_000; i++ {
		var req impl.JoinRequest
		switch i % 3 {
		case 0:
			req = original
		case 1:
			req = rollback
		default:
			req = badNet
		}
		if _, err := service.HandleJoin(req); err == nil {
			falseAccepts++
		}
	}
	if falseAccepts != 0 {
		t.Fatalf("false accepts = %d, want 0", falseAccepts)
	}
	stats := service.Stats()
	if stats.JoinsAccepted != 1 {
		t.Fatalf("accepted joins = %d, want only the initial legitimate join", stats.JoinsAccepted)
	}
	if stats.Pending != 0 {
		t.Fatalf("pending joins = %d, want 0", stats.Pending)
	}
}

func TestRuntimePendingBoundUnderConcurrentJoins(t *testing.T) {
	cfg := runtimeJoinConfig()
	cfg.MaxDevices = 32
	cfg.MaxPendingJoins = 8
	cfg.JoinWindow = 1 << 40
	cfg.MaxJoinsPerWindow = cfg.MaxDevices * 4
	service := impl.NewLorawanJoinNonce(cfg)
	service.SetNow(1)

	devices := make([]string, cfg.MaxDevices)
	for i := range devices {
		devices[i] = fmt.Sprintf("device-%02d", i)
		if err := service.RegisterDevice(devices[i], "root-"+devices[i]); err != nil {
			t.Fatalf("RegisterDevice(%s): %v", devices[i], err)
		}
	}

	requests := make([]impl.JoinRequest, 0, len(devices)*4)
	for _, device := range devices {
		for j := 0; j < 4; j++ {
			requests = append(requests, runtimeRequest(t, service, device, 1, cfg.NetID))
		}
	}

	var wg sync.WaitGroup
	type acceptedJoin struct {
		device string
		accept impl.JoinAccept
	}
	results := make(chan acceptedJoin, len(requests))
	errorsCh := make(chan error, len(requests))
	for _, req := range requests {
		req := req
		wg.Add(1)
		go func() {
			defer wg.Done()
			accept, err := service.HandleJoin(req)
			if err == nil {
				results <- acceptedJoin{device: req.DevEUI, accept: accept}
				return
			}
			errorsCh <- err
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(results)
		close(errorsCh)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent joins did not finish (possible deadlock)")
	}

	accepts := make([]acceptedJoin, 0, cfg.MaxPendingJoins)
	for accepted := range results {
		accepts = append(accepts, accepted)
	}
	for err := range errorsCh {
		if !errors.Is(err, impl.ErrNonceReplay) && !errors.Is(err, impl.ErrOverBudget) && !errors.Is(err, impl.ErrRateLimited) {
			t.Fatalf("unexpected concurrent join error: %v", err)
		}
	}
	if len(accepts) > cfg.MaxPendingJoins {
		t.Fatalf("concurrently pending accepts = %d, cap = %d", len(accepts), cfg.MaxPendingJoins)
	}
	if stats := service.Stats(); stats.Pending != len(accepts) || stats.Pending > cfg.MaxPendingJoins {
		t.Fatalf("pending stats = %d, accepts = %d, cap = %d", stats.Pending, len(accepts), cfg.MaxPendingJoins)
	}

	for _, accepted := range accepts {
		if _, err := service.Confirm(accepted.device, accepted.accept); err == nil {
			continue
		} else if !errors.Is(err, impl.ErrDeviceUnknown) && !errors.Is(err, impl.ErrBindMismatch) {
			t.Fatalf("cleanup Confirm: %v", err)
		}
	}
	if stats := service.Stats(); stats.Pending > cfg.MaxPendingJoins {
		t.Fatalf("pending after cleanup = %d, cap = %d", stats.Pending, cfg.MaxPendingJoins)
	}
}

func TestRuntimeRestoreDoesNotReviveCompletedDownlink(t *testing.T) {
	cfg := runtimeJoinConfig()
	service := impl.NewLorawanJoinNonce(cfg)
	service.SetNow(1)
	if err := service.RegisterDevice("dev-001", "root-001"); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	accept, err := service.HandleJoin(runtimeRequest(t, service, "dev-001", 1, cfg.NetID))
	if err != nil {
		t.Fatalf("HandleJoin: %v", err)
	}
	old, err := service.Confirm("dev-001", accept)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	data, err := service.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if _, err := service.AdvanceDownlink("dev-001", old.Generation); err != nil {
		t.Fatalf("AdvanceDownlink: %v", err)
	}
	if err := service.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
		// Restoring an older shell must either be a no-op or reject, but it must
		// never make a completed frame pending again.
		if err != nil {
			t.Fatalf("Restore: %v", err)
		}
	}
	if got := service.PendingDownlink("dev-001", old.Generation); got != 0 {
		t.Fatalf("completed downlink became pending again: %d", got)
	}
}

func TestRuntimeMalformedSnapshotsAreAtomic(t *testing.T) {
	cfg := runtimeJoinConfig()
	service := impl.NewLorawanJoinNonce(cfg)
	service.SetNow(1)
	if err := service.RegisterDevice("dev-001", "root-001"); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	accept, err := service.HandleJoin(runtimeRequest(t, service, "dev-001", 1, cfg.NetID))
	if err != nil {
		t.Fatalf("HandleJoin: %v", err)
	}
	if _, err := service.Confirm("dev-001", accept); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	before, err := service.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	bad := [][]byte{
		nil,
		{},
		[]byte("{ }"),
		[]byte(`{"version":0}`),
		[]byte(`{"version":1}`),
		[]byte(`{"version":1} trailing`),
		[]byte(`{"version":1,"unknown":true}`),
		append(before, []byte(`{}`)...),
	}
	for _, data := range bad {
		if err := service.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", data, err)
		}
		if session, err := service.Session("dev-001"); err != nil || session.Generation != accept.Generation {
			t.Fatalf("session changed after rejected restore: (%+v, %v)", session, err)
		}
	}
}

func TestRuntimeConcurrentSnapshotRestoreAndQueries(t *testing.T) {
	service := runtimeJoinConfig()
	svc := impl.NewLorawanJoinNonce(service)
	svc.SetNow(1)
	for i := 0; i < 8; i++ {
		device := fmt.Sprintf("mixed-%02d", i)
		if err := svc.RegisterDevice(device, "root-"+device); err != nil {
			t.Fatalf("RegisterDevice: %v", err)
		}
		accept, err := svc.HandleJoin(runtimeRequest(t, svc, device, 1, service.NetID))
		if err != nil {
			t.Fatalf("HandleJoin: %v", err)
		}
		if _, err := svc.Confirm(device, accept); err != nil {
			t.Fatalf("Confirm: %v", err)
		}
	}
	replay, err := svc.DeviceMIC("mixed-00", 1)
	if err != nil {
		t.Fatalf("DeviceMIC: %v", err)
	}
	snapshot, err := svc.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	var wg sync.WaitGroup
	for worker := 0; worker < 24; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				switch worker % 6 {
				case 0:
					_ = svc.Restore(snapshot)
				case 1:
					_, _ = svc.Snapshot()
				case 2:
					_ = svc.Stats()
				case 3:
					_, _ = svc.Session("mixed-00")
				case 4:
					_, _ = svc.FrameCounter("mixed-00", 1)
				case 5:
					_, _ = svc.HandleJoin(impl.JoinRequest{
						DevEUI: "mixed-00", DevNonce: 1, NetID: service.NetID, MIC: replay,
					})
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("mixed concurrent operations did not finish (possible deadlock)")
	}
	if session, err := svc.Session("mixed-00"); err != nil || !session.Active {
		t.Fatalf("session degraded after mixed concurrency: (%+v, %v)", session, err)
	}
}

func FuzzRuntimeJoinRestore(f *testing.F) {
	cfg := runtimeJoinConfig()
	service := impl.NewLorawanJoinNonce(cfg)
	service.SetNow(1)
	if err := service.RegisterDevice("dev-001", "root-001"); err != nil {
		f.Fatalf("RegisterDevice seed: %v", err)
	}
	seed, err := service.Snapshot()
	if err != nil {
		f.Fatalf("Snapshot seed: %v", err)
	}
	f.Add(seed)
	f.Add([]byte(nil))
	f.Add([]byte("{ }"))
	f.Fuzz(func(t *testing.T, data []byte) {
		target := impl.NewLorawanJoinNonce(impl.JoinConfig{})
		if err := target.Restore(data); err == nil {
			// A successful restore must be serializable again.
			if _, err := target.Snapshot(); err != nil {
				t.Fatalf("Snapshot after successful Restore: %v", err)
			}
		}
	})
}

func BenchmarkRuntimeJoinDeviceLookup(b *testing.B) {
	for _, size := range []int{1, 100, 1_000, 10_000} {
		size := size
		b.Run(fmt.Sprintf("devices_%d", size), func(b *testing.B) {
			cfg := runtimeJoinConfig()
			cfg.MaxDevices = size
			cfg.MaxJoinsPerWindow = 1 << 30
			service := impl.NewLorawanJoinNonce(cfg)
			service.SetNow(1)
			for i := 0; i < size; i++ {
				device := fmt.Sprintf("bench-%05d", i)
				if err := service.RegisterDevice(device, "root-"+device); err != nil {
					b.Fatalf("RegisterDevice: %v", err)
				}
			}
			req := impl.JoinRequest{DevEUI: "not-registered", DevNonce: 1, NetID: cfg.NetID, MIC: "00"}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := service.HandleJoin(req); !errors.Is(err, impl.ErrDeviceUnknown) {
					b.Fatalf("HandleJoin error = %v, want ErrDeviceUnknown", err)
				}
			}
		})
	}
}
