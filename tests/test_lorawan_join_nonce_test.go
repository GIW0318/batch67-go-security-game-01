package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-10"
)

const (
	joinNow = int64(1_800_000_000)
	joinNet = "net-0001"
)

func newJoinService(t *testing.T, adjust func(*impl.JoinConfig)) *impl.LorawanJoinNonce {
	t.Helper()
	cfg := impl.JoinConfig{
		NetID:             joinNet,
		MaxDevices:        4,
		NonceWindow:       8,
		MaxPendingJoins:   4,
		MaxGenerations:    8,
		MaxFrameCount:     1000,
		JoinWindow:        60,
		MaxJoinsPerWindow: 10,
	}
	if adjust != nil {
		adjust(&cfg)
	}
	service := impl.NewLorawanJoinNonce(cfg)
	service.SetNow(joinNow)
	return service
}

func mustRegisterJoin(t *testing.T, service *impl.LorawanJoinNonce, devEUI, rootKey string) {
	t.Helper()
	if err := service.RegisterDevice(devEUI, rootKey); err != nil {
		t.Fatalf("RegisterDevice(%s) failed: %v", devEUI, err)
	}
}

func mustDeviceMIC(t *testing.T, service *impl.LorawanJoinNonce, devEUI string, devNonce uint32) string {
	t.Helper()
	mic, err := service.DeviceMIC(devEUI, devNonce)
	if err != nil {
		t.Fatalf("DeviceMIC(%s, %d) failed: %v", devEUI, devNonce, err)
	}
	return mic
}

func joinRequest(t *testing.T, service *impl.LorawanJoinNonce, devEUI string, devNonce uint32) impl.JoinRequest {
	t.Helper()
	return impl.JoinRequest{
		DevEUI:   devEUI,
		DevNonce: devNonce,
		NetID:    joinNet,
		MIC:      mustDeviceMIC(t, service, devEUI, devNonce),
	}
}

func mustJoinAccept(t *testing.T, service *impl.LorawanJoinNonce, devEUI string, devNonce uint32) impl.JoinAccept {
	t.Helper()
	accept, err := service.HandleJoin(joinRequest(t, service, devEUI, devNonce))
	if err != nil {
		t.Fatalf("HandleJoin(%s, %d) failed: %v", devEUI, devNonce, err)
	}
	return accept
}

func mustConfirmJoin(t *testing.T, service *impl.LorawanJoinNonce, devEUI string, accept impl.JoinAccept) impl.Session {
	t.Helper()
	session, err := service.Confirm(devEUI, accept)
	if err != nil {
		t.Fatalf("Confirm(%s, gen %d) failed: %v", devEUI, accept.Generation, err)
	}
	return session
}

func TestRegisterDeviceValidates(t *testing.T) {
	badConfigs := []impl.JoinConfig{
		{NetID: "", MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 0, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 0, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 0, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 0, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 0, JoinWindow: 60, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 0, MaxJoinsPerWindow: 10},
		{NetID: joinNet, MaxDevices: 4, NonceWindow: 8, MaxPendingJoins: 4, MaxGenerations: 8, MaxFrameCount: 1000, JoinWindow: 60, MaxJoinsPerWindow: 0},
	}
	for _, cfg := range badConfigs {
		service := impl.NewLorawanJoinNonce(cfg)
		service.SetNow(joinNow)
		if err := service.RegisterDevice("dev-001", "root-001"); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("RegisterDevice(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	service := newJoinService(t, nil)
	if got := service.Config(); got.NetID != joinNet || got.NonceWindow != 8 || got.MaxJoinsPerWindow != 10 {
		t.Fatalf("Config = %+v, want the configured limits", got)
	}
	if err := service.RegisterDevice("", "root-001"); !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank identity error = %v, want ErrInvalidDevice", err)
	}
	if err := service.RegisterDevice("dev-001", ""); !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank root key error = %v, want ErrInvalidDevice", err)
	}
	mustRegisterJoin(t, service, "dev-001", "root-001")
	if err := service.RegisterDevice("dev-001", "root-002"); !errors.Is(err, impl.ErrDeviceExists) {
		t.Fatalf("duplicate device error = %v, want ErrDeviceExists", err)
	}
	if _, err := service.Session("dev-001"); !errors.Is(err, impl.ErrNoSession) {
		t.Fatalf("session before join error = %v, want ErrNoSession", err)
	}
	if _, err := service.DeviceMIC("dev-404", 1); !errors.Is(err, impl.ErrDeviceUnknown) {
		t.Fatalf("unknown DeviceMIC error = %v, want ErrDeviceUnknown", err)
	}
}

func TestRegisterDeviceBudget(t *testing.T) {
	service := newJoinService(t, func(cfg *impl.JoinConfig) { cfg.MaxDevices = 1 })
	mustRegisterJoin(t, service, "dev-001", "root-001")
	if err := service.RegisterDevice("dev-002", "root-002"); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("device budget error = %v, want ErrOverBudget", err)
	}
	if got := service.Stats().Devices; got != 1 {
		t.Fatalf("Devices = %d, want 1", got)
	}
}

func TestHandleJoinBindsNetworkAndMIC(t *testing.T) {
	service := newJoinService(t, nil)
	if _, err := service.HandleJoin(impl.JoinRequest{DevEUI: "dev-404", DevNonce: 1, NetID: joinNet, MIC: "00"}); !errors.Is(err, impl.ErrDeviceUnknown) {
		t.Fatalf("unknown device error = %v, want ErrDeviceUnknown", err)
	}
	mustRegisterJoin(t, service, "dev-001", "root-001")
	validMIC := mustDeviceMIC(t, service, "dev-001", 1)
	foreign := impl.JoinRequest{DevEUI: "dev-001", DevNonce: 1, NetID: "net-9999", MIC: validMIC}
	if _, err := service.HandleJoin(foreign); !errors.Is(err, impl.ErrNetworkMismatch) {
		t.Fatalf("foreign network error = %v, want ErrNetworkMismatch", err)
	}
	badMIC := impl.JoinRequest{DevEUI: "dev-001", DevNonce: 1, NetID: joinNet, MIC: "00"}
	if _, err := service.HandleJoin(badMIC); !errors.Is(err, impl.ErrMICMismatch) {
		t.Fatalf("bad mic error = %v, want ErrMICMismatch", err)
	}
	accept := mustJoinAccept(t, service, "dev-001", 1)
	if accept.NetID != joinNet || accept.DevNonce != 1 || accept.JoinNonce != 1 || accept.Generation != 1 {
		t.Fatalf("accept = %+v, want net-0001 nonce 1 join nonce 1 generation 1", accept)
	}
	if accept.MIC == "" {
		t.Fatalf("accept has no integrity code")
	}
	stats := service.Stats()
	if stats.JoinsAccepted != 1 || stats.JoinsRejected != 3 {
		t.Fatalf("stats = %+v, want one accepted and three rejected requests", stats)
	}
}

func TestHandleJoinRejectsNonceReplay(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustJoinAccept(t, service, "dev-001", 1)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 1)); !errors.Is(err, impl.ErrNonceReplay) {
		t.Fatalf("replayed nonce error = %v, want ErrNonceReplay", err)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 0)); !errors.Is(err, impl.ErrNonceReplay) {
		t.Fatalf("rolled back nonce error = %v, want ErrNonceReplay", err)
	}
	stats := service.Stats()
	if stats.JoinsAccepted != 1 || stats.JoinsRejected != 2 {
		t.Fatalf("stats = %+v, want one accepted and two rejected", stats)
	}
	if got := service.Stats().Pending; got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
}

func TestHandleJoinRejectsNonceWindowJump(t *testing.T) {
	service := newJoinService(t, func(cfg *impl.JoinConfig) { cfg.NonceWindow = 4 })
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustJoinAccept(t, service, "dev-001", 1)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 10)); !errors.Is(err, impl.ErrNonceWindow) {
		t.Fatalf("window jump error = %v, want ErrNonceWindow", err)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 5)); err != nil {
		t.Fatalf("nonce at the window edge failed: %v", err)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 6)); !errors.Is(err, impl.ErrNonceWindow) {
		t.Fatalf("second window jump error = %v, want ErrNonceWindow", err)
	}
}

func TestConcurrentJoinSingleWinner(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	request := joinRequest(t, service, "dev-001", 7)
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.HandleJoin(request)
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
		case errors.Is(err, impl.ErrNonceReplay):
			replays++
		default:
			t.Fatalf("unexpected join error: %v", err)
		}
	}
	if accepted != 1 || replays != workers-1 {
		t.Fatalf("accepted = %d replays = %d, want one winner", accepted, replays)
	}
	stats := service.Stats()
	if stats.JoinsAccepted != 1 || stats.JoinsRejected != workers-1 {
		t.Fatalf("stats = %+v, want a single acceptance", stats)
	}
}

func TestJoinRateLimit(t *testing.T) {
	service := newJoinService(t, func(cfg *impl.JoinConfig) {
		cfg.MaxJoinsPerWindow = 2
		cfg.JoinWindow = 60
	})
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustJoinAccept(t, service, "dev-001", 1)
	mustJoinAccept(t, service, "dev-001", 2)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 3)); !errors.Is(err, impl.ErrRateLimited) {
		t.Fatalf("rate limit error = %v, want ErrRateLimited", err)
	}
	if got := service.Stats().JoinsRejected; got != 1 {
		t.Fatalf("JoinsRejected = %d, want 1", got)
	}
	service.SetNow(joinNow + 61)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 3)); err != nil {
		t.Fatalf("join after the rate window failed: %v", err)
	}
	if got := service.Stats().JoinsAccepted; got != 3 {
		t.Fatalf("JoinsAccepted = %d, want 3", got)
	}
}

func TestPendingJoinBudget(t *testing.T) {
	service := newJoinService(t, func(cfg *impl.JoinConfig) { cfg.MaxPendingJoins = 1 })
	mustRegisterJoin(t, service, "dev-001", "root-001")
	first := mustJoinAccept(t, service, "dev-001", 1)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 2)); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("pending budget error = %v, want ErrOverBudget", err)
	}
	if got := service.PendingDownlink("dev-001", 0); got != 0 {
		t.Fatalf("PendingDownlink for an unknown generation = %d, want 0", got)
	}
	mustConfirmJoin(t, service, "dev-001", first)
	if got := service.Stats().Pending; got != 0 {
		t.Fatalf("Pending after confirm = %d, want 0", got)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 2)); err != nil {
		t.Fatalf("join after freeing the pending slot failed: %v", err)
	}
	if got := service.Stats().Pending; got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
}

func TestJoinNonceAndGenerationMonotonic(t *testing.T) {
	service := newJoinService(t, func(cfg *impl.JoinConfig) { cfg.MaxGenerations = 2 })
	mustRegisterJoin(t, service, "dev-001", "root-001")
	first := mustJoinAccept(t, service, "dev-001", 1)
	if first.JoinNonce != 1 || first.Generation != 1 {
		t.Fatalf("first accept = %+v, want join nonce 1 generation 1", first)
	}
	mustConfirmJoin(t, service, "dev-001", first)
	second := mustJoinAccept(t, service, "dev-001", 2)
	if second.JoinNonce != 2 || second.Generation != 2 {
		t.Fatalf("second accept = %+v, want join nonce 2 generation 2", second)
	}
	mustConfirmJoin(t, service, "dev-001", second)
	if session, err := service.Session("dev-001"); err != nil || session.Generation != 2 || !session.Active {
		t.Fatalf("session = (%+v, %v), want the second generation active", session, err)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 3)); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("generation budget error = %v, want ErrOverBudget", err)
	}
	if got := service.Stats().Generations; got != 2 {
		t.Fatalf("Generations = %d, want 2", got)
	}
}

func TestConfirmBindsAcceptFields(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	accept := mustJoinAccept(t, service, "dev-001", 1)
	foreign := accept
	foreign.NetID = "net-9999"
	if _, err := service.Confirm("dev-001", foreign); !errors.Is(err, impl.ErrBindMismatch) {
		t.Fatalf("foreign net accept error = %v, want ErrBindMismatch", err)
	}
	badMIC := accept
	badMIC.MIC = "00"
	if _, err := service.Confirm("dev-001", badMIC); !errors.Is(err, impl.ErrMICMismatch) {
		t.Fatalf("bad accept mic error = %v, want ErrMICMismatch", err)
	}
	badNonce := accept
	badNonce.DevNonce = 2
	if _, err := service.Confirm("dev-001", badNonce); !errors.Is(err, impl.ErrBindMismatch) {
		t.Fatalf("bad accept nonce error = %v, want ErrBindMismatch", err)
	}
	unknown := accept
	unknown.Generation = 9
	if _, err := service.Confirm("dev-001", unknown); !errors.Is(err, impl.ErrAcceptUnknown) {
		t.Fatalf("unknown accept error = %v, want ErrAcceptUnknown", err)
	}
	session := mustConfirmJoin(t, service, "dev-001", accept)
	if session.DevEUI != "dev-001" || session.Generation != 1 || !session.Active || session.Key == "" {
		t.Fatalf("session = %+v, want the first generation active with a key", session)
	}
	if _, err := service.Confirm("dev-001", accept); !errors.Is(err, impl.ErrAcceptUnknown) {
		t.Fatalf("second confirm error = %v, want ErrAcceptUnknown", err)
	}
	if got := service.Stats().Pending; got != 0 {
		t.Fatalf("Pending = %d, want 0", got)
	}
}

func TestSessionKeyDerivation(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustRegisterJoin(t, service, "dev-002", "root-002")
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 1))
	mustConfirmJoin(t, service, "dev-002", mustJoinAccept(t, service, "dev-002", 1))
	first, err := service.SessionKey("dev-001", 1)
	if err != nil {
		t.Fatalf("SessionKey failed: %v", err)
	}
	again, err := service.SessionKey("dev-001", 1)
	if err != nil {
		t.Fatalf("SessionKey repeat failed: %v", err)
	}
	if first == "" || first != again {
		t.Fatalf("session key is not deterministic: %q vs %q", first, again)
	}
	otherDevice, err := service.SessionKey("dev-002", 1)
	if err != nil {
		t.Fatalf("second device SessionKey failed: %v", err)
	}
	if otherDevice == first {
		t.Fatalf("two devices share the same session key")
	}
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 2))
	second, err := service.SessionKey("dev-001", 2)
	if err != nil {
		t.Fatalf("second generation SessionKey failed: %v", err)
	}
	if second == first || second == "" {
		t.Fatalf("rejoin did not change the session key")
	}
	if _, err := service.SessionKey("dev-001", 9); !errors.Is(err, impl.ErrGenerationUnknown) {
		t.Fatalf("unknown generation key error = %v, want ErrGenerationUnknown", err)
	}
	if _, err := service.SessionKey("dev-404", 1); !errors.Is(err, impl.ErrDeviceUnknown) {
		t.Fatalf("unknown device key error = %v, want ErrDeviceUnknown", err)
	}
}

func TestRejoinDrainsOldGeneration(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 1))
	if counter, err := service.AdvanceUplink("dev-001", 1); err != nil || counter != 1 {
		t.Fatalf("AdvanceUplink = (%d, %v), want (1, nil)", counter, err)
	}
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 2))
	if _, err := service.AdvanceUplink("dev-001", 1); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("old generation uplink error = %v, want ErrGenerationRetired", err)
	}
	if got := service.PendingDownlink("dev-001", 1); got != 1 {
		t.Fatalf("PendingDownlink = %d, want 1", got)
	}
	if counter, err := service.AdvanceDownlink("dev-001", 1); err != nil || counter != 1 {
		t.Fatalf("draining downlink = (%d, %v), want (1, nil)", counter, err)
	}
	if got := service.PendingDownlink("dev-001", 1); got != 0 {
		t.Fatalf("PendingDownlink after advance = %d, want 0", got)
	}
	if _, err := service.AdvanceDownlink("dev-001", 1); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("retired downlink error = %v, want ErrGenerationRetired", err)
	}
	if err := service.RetireGeneration("dev-001", 1); err != nil {
		t.Fatalf("RetireGeneration failed: %v", err)
	}
	if err := service.RetireGeneration("dev-001", 1); !errors.Is(err, impl.ErrGenerationUnknown) {
		t.Fatalf("double retire error = %v, want ErrGenerationUnknown", err)
	}
	if err := service.RetireGeneration("dev-001", 2); !errors.Is(err, impl.ErrGenerationActive) {
		t.Fatalf("active retire error = %v, want ErrGenerationActive", err)
	}
	if counter, err := service.AdvanceUplink("dev-001", 2); err != nil || counter != 1 {
		t.Fatalf("active uplink = (%d, %v), want (1, nil)", counter, err)
	}
}

func TestFrameCountersIndependent(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 1))
	if _, err := service.AdvanceUplink("dev-001", 1); err != nil {
		t.Fatalf("uplink failed: %v", err)
	}
	if _, err := service.AdvanceDownlink("dev-001", 1); err != nil {
		t.Fatalf("downlink failed: %v", err)
	}
	if counters, err := service.FrameCounter("dev-001", 1); err != nil || counters.Uplink != 1 || counters.Downlink != 1 {
		t.Fatalf("counters = (%+v, %v), want (1, 1)", counters, err)
	}
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 2))
	if counters, err := service.FrameCounter("dev-001", 2); err != nil || counters.Uplink != 0 || counters.Downlink != 0 {
		t.Fatalf("new generation counters = (%+v, %v), want zero", counters, err)
	}
	if _, err := service.AdvanceUplink("dev-001", 2); err != nil {
		t.Fatalf("new generation uplink failed: %v", err)
	}
	if counters, err := service.FrameCounter("dev-001", 1); err != nil || counters.Uplink != 1 || counters.Downlink != 1 {
		t.Fatalf("old generation counters = (%+v, %v), want unchanged", counters, err)
	}
	limited := newJoinService(t, func(cfg *impl.JoinConfig) { cfg.MaxFrameCount = 2 })
	mustRegisterJoin(t, limited, "dev-001", "root-001")
	mustConfirmJoin(t, limited, "dev-001", mustJoinAccept(t, limited, "dev-001", 1))
	if _, err := limited.AdvanceUplink("dev-001", 1); err != nil {
		t.Fatalf("first uplink failed: %v", err)
	}
	if _, err := limited.AdvanceUplink("dev-001", 1); err != nil {
		t.Fatalf("second uplink failed: %v", err)
	}
	if _, err := limited.AdvanceUplink("dev-001", 1); !errors.Is(err, impl.ErrFrameExhausted) {
		t.Fatalf("exhausted uplink error = %v, want ErrFrameExhausted", err)
	}
	if _, err := limited.AdvanceDownlink("dev-001", 1); err != nil {
		t.Fatalf("first downlink failed: %v", err)
	}
	if _, err := limited.AdvanceDownlink("dev-001", 1); err != nil {
		t.Fatalf("second downlink failed: %v", err)
	}
	if _, err := limited.AdvanceDownlink("dev-001", 1); !errors.Is(err, impl.ErrFrameExhausted) {
		t.Fatalf("exhausted downlink error = %v, want ErrFrameExhausted", err)
	}
}

func TestSnapshotRestoreKeepsNonceAndRetiredGeneration(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 1))
	if _, err := service.AdvanceUplink("dev-001", 1); err != nil {
		t.Fatalf("uplink failed: %v", err)
	}
	data, err := service.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	mustConfirmJoin(t, service, "dev-001", mustJoinAccept(t, service, "dev-001", 2))
	if err := service.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	session, err := service.Session("dev-001")
	if err != nil {
		t.Fatalf("Session after restore failed: %v", err)
	}
	if session.Generation != 2 || !session.Active {
		t.Fatalf("session after restore = %+v, want generation 2 still active", session)
	}
	if _, err := service.AdvanceUplink("dev-001", 1); !errors.Is(err, impl.ErrGenerationRetired) {
		t.Fatalf("revived old generation uplink error = %v, want ErrGenerationRetired", err)
	}
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 1)); !errors.Is(err, impl.ErrNonceReplay) {
		t.Fatalf("nonce after restore error = %v, want ErrNonceReplay", err)
	}
	if counters, err := service.FrameCounter("dev-001", 2); err != nil || counters.Uplink != 0 {
		t.Fatalf("restored generation counters = (%+v, %v), want zero", counters, err)
	}
	if err := service.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := service.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if session, err := service.Session("dev-001"); err != nil || session.Generation != 2 {
		t.Fatalf("session after rejected restores = (%+v, %v), want generation 2", session, err)
	}
}

func TestStatsCounters(t *testing.T) {
	service := newJoinService(t, nil)
	mustRegisterJoin(t, service, "dev-001", "root-001")
	mustRegisterJoin(t, service, "dev-002", "root-002")
	first := mustJoinAccept(t, service, "dev-001", 1)
	if _, err := service.HandleJoin(joinRequest(t, service, "dev-001", 1)); !errors.Is(err, impl.ErrNonceReplay) {
		t.Fatalf("replayed join error = %v, want ErrNonceReplay", err)
	}
	mustConfirmJoin(t, service, "dev-001", first)
	bad := impl.JoinRequest{DevEUI: "dev-002", DevNonce: 1, NetID: joinNet, MIC: "00"}
	if _, err := service.HandleJoin(bad); !errors.Is(err, impl.ErrMICMismatch) {
		t.Fatalf("bad mic error = %v, want ErrMICMismatch", err)
	}
	stats := service.Stats()
	if stats.Devices != 2 || stats.JoinsAccepted != 1 || stats.JoinsRejected != 2 {
		t.Fatalf("stats = %+v, want two devices, one accepted and two rejected", stats)
	}
	if stats.Pending != 0 || stats.Generations != 1 || stats.Rejoins != 0 {
		t.Fatalf("stats = %+v, want no pending joins and one generation", stats)
	}
	second := mustJoinAccept(t, service, "dev-002", 1)
	if got := service.Stats().Pending; got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	data, err := service.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewLorawanJoinNonce(impl.JoinConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore into a fresh service failed: %v", err)
	}
	restoredStats := restored.Stats()
	if restoredStats.Devices != 2 || restoredStats.JoinsAccepted != 2 || restoredStats.JoinsRejected != 2 || restoredStats.Pending != 1 {
		t.Fatalf("restored stats = %+v, want the snapshot totals", restoredStats)
	}
	if _, err := restored.Session("dev-001"); !errors.Is(err, impl.ErrNoSession) {
		t.Fatalf("dev-001 session after restore error = %v, want ErrNoSession", err)
	}
	session := mustConfirmJoin(t, restored, "dev-002", second)
	if session.Generation != 1 || !session.Active {
		t.Fatalf("restored confirm session = %+v, want generation 1 active", session)
	}
	if got := restored.Stats().Pending; got != 0 {
		t.Fatalf("restored Pending = %d, want 0 after confirm", got)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if session, err := restored.Session("dev-002"); err != nil || session.Generation != 1 {
		t.Fatalf("session after rejected restore = (%+v, %v), want generation 1", session, err)
	}
}
