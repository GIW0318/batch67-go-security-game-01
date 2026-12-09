package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-cert-pin-cache"
)

const (
	pinHost = "api.example.com"
	pinOld  = "pin-material-old"
	pinNew  = "pin-material-new"
)

func testPinConfig() impl.PinCacheConfig {
	return impl.PinCacheConfig{
		MaxPins:        4096,
		MaxPinsPerHost: 32,
		MaxPinBytes:    128,
		MaxHosts:       128,
	}
}

func TestSwitchPolicyInstallsActiveSet(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if got := cache.Config().MaxPins; got != 4096 {
		t.Fatalf("MaxPins = %d, want 4096", got)
	}
	state, err := cache.SwitchPolicy(pinHost, []string{pinOld, "pin-alt-material"})
	if err != nil {
		t.Fatalf("SwitchPolicy failed: %v", err)
	}
	if state.Host != pinHost || state.Generation != 1 || state.Active != 2 || state.Retired != 0 {
		t.Fatalf("policy state = %+v, want two active pins at generation 1", state)
	}
	generation, ok := cache.PolicyGeneration(pinHost)
	if !ok || generation != 1 {
		t.Fatalf("policy generation = %d/%v, want 1", generation, ok)
	}
	pins, ok := cache.Pins(pinHost)
	if !ok || len(pins) != 2 {
		t.Fatalf("pins = %+v/%v, want two entries", pins, ok)
	}
	seen := make(map[string]bool, 2)
	for _, pin := range pins {
		if pin.State != impl.PinActive {
			t.Fatalf("pin = %+v, want an active entry", pin)
		}
		if pin.Fingerprint == "" || pin.Fingerprint == pinOld {
			t.Fatalf("fingerprint = %q, want a derived value", pin.Fingerprint)
		}
		seen[pin.Fingerprint] = true
	}
	if len(seen) != 2 {
		t.Fatalf("fingerprints = %v, want two distinct values", seen)
	}
	verdict, err := cache.VerifyPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("VerifyPin failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive || verdict.PolicyGeneration != 1 {
		t.Fatalf("verdict = %+v, want an active pin at generation 1", verdict)
	}
}

func TestConfigureAppliesPinLimits(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	cfg := testPinConfig()
	cfg.MaxPinsPerHost = 8
	cfg.MaxPinBytes = 64
	if err := cache.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	got := cache.Config()
	if got.MaxPinsPerHost != 8 || got.MaxPinBytes != 64 {
		t.Fatalf("config = %+v, want the replaced bounds", got)
	}
	bad := cfg
	bad.MaxPins = 0
	if err := cache.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidArgument", err)
	}
	bad = cfg
	bad.MaxPinBytes = -1
	if err := cache.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative pin bound error = %v, want ErrInvalidArgument", err)
	}
	if got := cache.Config(); got.MaxPinsPerHost != 8 || got.MaxPinBytes != 64 {
		t.Fatalf("config after rejected changes = %+v, want the original bounds", got)
	}
}

func TestAddPinClassifiesMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	info, err := cache.AddPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("AddPin failed: %v", err)
	}
	if info.State != impl.PinActive || info.Generation != 1 {
		t.Fatalf("pin info = %+v, want an active pin at generation 1", info)
	}
	if info.Fingerprint == "" || info.Fingerprint == pinOld {
		t.Fatalf("fingerprint = %q, want a derived value", info.Fingerprint)
	}
	stats := cache.Stats()
	if stats.Hosts != 1 || stats.Pins != 1 || stats.ActivePins != 1 || stats.Added != 1 {
		t.Fatalf("stats = %+v, want one host with one active pin", stats)
	}
	verdict, err := cache.VerifyPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("VerifyPin failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive || verdict.Fingerprint != info.Fingerprint {
		t.Fatalf("verdict = %+v, want the stored fingerprint accepted", verdict)
	}
}

func TestVerifyPinAcceptsActiveMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	first, err := cache.AddPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("AddPin failed: %v", err)
	}
	if _, err := cache.AddPin(pinHost, "pin-spare-material"); err != nil {
		t.Fatalf("second AddPin failed: %v", err)
	}
	before := cache.Stats().Comparisons
	verdict, err := cache.VerifyPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("VerifyPin failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive || verdict.PolicyGeneration != 1 {
		t.Fatalf("verdict = %+v, want an active pin at generation 1", verdict)
	}
	if verdict.Fingerprint != first.Fingerprint {
		t.Fatalf("verdict fingerprint = %q, want %q", verdict.Fingerprint, first.Fingerprint)
	}
	if verdict.Comparisons <= 0 || verdict.Comparisons > 32 {
		t.Fatalf("comparisons = %d, want between 1 and 32", verdict.Comparisons)
	}
	delta := cache.Stats().Comparisons - before
	if delta != uint64(verdict.Comparisons) {
		t.Fatalf("stats comparisons delta = %d, want %d", delta, verdict.Comparisons)
	}
	if delta > 32 {
		t.Fatalf("stats comparisons delta = %d, want at most 32", delta)
	}
	if stats := cache.Stats(); stats.Verifications != 1 {
		t.Fatalf("verifications = %d, want 1", stats.Verifications)
	}
}

func TestVerifyPinRejectsUnknownMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.AddPin(pinHost, pinOld); err != nil {
		t.Fatalf("AddPin failed: %v", err)
	}
	verdict, err := cache.VerifyPin(pinHost, "pin-never-added")
	if err != nil {
		t.Fatalf("VerifyPin failed: %v", err)
	}
	if verdict.Accepted || verdict.Reason != impl.PinUnknown {
		t.Fatalf("verdict = %+v, want an unknown-material rejection", verdict)
	}
	if verdict.PolicyGeneration != 1 {
		t.Fatalf("verdict generation = %d, want 1", verdict.PolicyGeneration)
	}
	if verdict.Comparisons <= 0 || verdict.Comparisons > 32 {
		t.Fatalf("comparisons = %d, want between 1 and 32", verdict.Comparisons)
	}
	other, err := cache.VerifyPin("other.example.com", pinOld)
	if err != nil {
		t.Fatalf("VerifyPin on an unknown host failed: %v", err)
	}
	if other.Accepted || other.Reason != impl.PinUnknown {
		t.Fatalf("verdict = %+v, want an unknown-host rejection", other)
	}
	if _, ok := cache.PolicyGeneration("other.example.com"); ok {
		t.Fatal("unknown host reported a policy generation")
	}
	if stats := cache.Stats(); stats.Rejections != 2 {
		t.Fatalf("rejections = %d, want 2", stats.Rejections)
	}
}

func TestSwitchPolicyReplacesActiveMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.SwitchPolicy(pinHost, []string{pinOld}); err != nil {
		t.Fatalf("first SwitchPolicy failed: %v", err)
	}
	state, err := cache.SwitchPolicy(pinHost, []string{pinNew})
	if err != nil {
		t.Fatalf("second SwitchPolicy failed: %v", err)
	}
	if state.Generation != 2 || state.Active != 1 || state.Retired != 1 {
		t.Fatalf("policy state = %+v, want one active and one retired pin at generation 2", state)
	}
	oldVerdict, err := cache.VerifyPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("VerifyPin(old) failed: %v", err)
	}
	if oldVerdict.Accepted || oldVerdict.Reason != impl.PinRetired || oldVerdict.PolicyGeneration != 2 {
		t.Fatalf("old verdict = %+v, want a retired rejection at generation 2", oldVerdict)
	}
	newVerdict, err := cache.VerifyPin(pinHost, pinNew)
	if err != nil {
		t.Fatalf("VerifyPin(new) failed: %v", err)
	}
	if !newVerdict.Accepted || newVerdict.Reason != impl.PinActive || newVerdict.PolicyGeneration != 2 {
		t.Fatalf("new verdict = %+v, want an active pin at generation 2", newVerdict)
	}
	pins, ok := cache.Pins(pinHost)
	if !ok || len(pins) != 2 {
		t.Fatalf("pins = %+v/%v, want two entries", pins, ok)
	}
	active, retired := 0, 0
	for _, pin := range pins {
		switch pin.State {
		case impl.PinActive:
			active++
		case impl.PinRetired:
			retired++
		default:
			t.Fatalf("pin = %+v, want a known state", pin)
		}
	}
	if active != 1 || retired != 1 {
		t.Fatalf("active/retired = %d/%d, want 1/1", active, retired)
	}
}

func TestPolicyGenerationAdvancesOnSwitch(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	state, err := cache.SwitchPolicy(pinHost, []string{pinOld})
	if err != nil {
		t.Fatalf("SwitchPolicy failed: %v", err)
	}
	if state.Generation != 1 {
		t.Fatalf("generation = %d, want 1", state.Generation)
	}
	state, err = cache.RotatePin(pinHost, pinNew)
	if err != nil {
		t.Fatalf("first RotatePin failed: %v", err)
	}
	if state.Generation != 2 || state.Active != 1 || state.Retired != 1 {
		t.Fatalf("policy state = %+v, want one active and one retired pin at generation 2", state)
	}
	state, err = cache.RotatePin(pinHost, "pin-third-material")
	if err != nil {
		t.Fatalf("second RotatePin failed: %v", err)
	}
	if state.Generation != 3 {
		t.Fatalf("generation = %d, want 3", state.Generation)
	}
	generation, ok := cache.PolicyGeneration(pinHost)
	if !ok || generation != 3 {
		t.Fatalf("policy generation = %d/%v, want 3", generation, ok)
	}
	if _, ok := cache.PolicyGeneration("idle.example.com"); ok {
		t.Fatal("untouched host reported a policy generation")
	}
	if stats := cache.Stats(); stats.Rotations != 2 {
		t.Fatalf("rotations = %d, want 2", stats.Rotations)
	}
}

func TestVerifyPinRejectsEmptyInputs(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.VerifyPin("", pinOld); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty host error = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.VerifyPin(pinHost, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty pin error = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.AddPin("", pinOld); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty add host error = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.AddPin(pinHost, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty add pin error = %v, want ErrInvalidArgument", err)
	}
}

func TestSwitchPolicyRejectsEmptyOrOversizeMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	atLimit := strings.Repeat("a", 128)
	if _, err := cache.SwitchPolicy(pinHost, []string{atLimit}); err != nil {
		t.Fatalf("policy at the pin-size limit failed: %v", err)
	}
	if _, err := cache.SwitchPolicy("other.example.com", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("nil policy error = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.SwitchPolicy("other.example.com", []string{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty policy error = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.SwitchPolicy("other.example.com", []string{""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty material error = %v, want ErrInvalidArgument", err)
	}
	overLimit := strings.Repeat("b", 129)
	if _, err := cache.SwitchPolicy("other.example.com", []string{overLimit}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversize material error = %v, want ErrInvalidArgument", err)
	}
	generation, ok := cache.PolicyGeneration(pinHost)
	if !ok || generation != 1 {
		t.Fatalf("policy generation = %d/%v, want the unchanged generation 1", generation, ok)
	}
	verdict, err := cache.VerifyPin(pinHost, atLimit)
	if err != nil {
		t.Fatalf("VerifyPin at the size limit failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive {
		t.Fatalf("verdict = %+v, want the at-limit material accepted", verdict)
	}
}

func TestAddPinRejectsDuplicateMaterial(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	first, err := cache.AddPin(pinHost, pinOld)
	if err != nil {
		t.Fatalf("AddPin failed: %v", err)
	}
	if _, err := cache.AddPin(pinHost, pinOld); !errors.Is(err, impl.ErrPinExists) {
		t.Fatalf("duplicate add error = %v, want ErrPinExists", err)
	}
	stats := cache.Stats()
	if stats.Pins != 1 || stats.ActivePins != 1 || stats.Added != 1 || stats.Rejections != 1 {
		t.Fatalf("stats = %+v, want one stored pin and one rejection", stats)
	}
	pins, ok := cache.Pins(pinHost)
	if !ok || len(pins) != 1 {
		t.Fatalf("pins = %+v/%v, want one entry", pins, ok)
	}
	if pins[0].Fingerprint != first.Fingerprint {
		t.Fatalf("stored fingerprint = %q, want %q", pins[0].Fingerprint, first.Fingerprint)
	}
}

func TestPinCapacityStopsAtConfiguredBound(t *testing.T) {
	cfg := testPinConfig()
	cfg.MaxPins = 4
	cfg.MaxPinsPerHost = 4
	cache := impl.NewCertPinCache(cfg)
	for i := 0; i < 4; i++ {
		if _, err := cache.AddPin(pinHost, fmt.Sprintf("pin-%02d", i)); err != nil {
			t.Fatalf("AddPin %d failed: %v", i, err)
		}
	}
	if _, err := cache.AddPin(pinHost, "pin-04"); !errors.Is(err, impl.ErrPinBudget) {
		t.Fatalf("capacity error = %v, want ErrPinBudget", err)
	}
	stats := cache.Stats()
	if stats.Pins != 4 || stats.ActivePins != 4 || stats.Rejections != 1 {
		t.Fatalf("stats = %+v, want four stored pins and one rejection", stats)
	}
	if pins, ok := cache.Pins(pinHost); !ok || len(pins) != 4 {
		t.Fatalf("pins = %+v/%v, want four entries", pins, ok)
	}
}

func TestVerifyPinFitsComparisonBudget(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	for i := 0; i < 32; i++ {
		if _, err := cache.AddPin(pinHost, fmt.Sprintf("pin-%02d", i)); err != nil {
			t.Fatalf("AddPin %d failed: %v", i, err)
		}
	}
	before := cache.Stats().Comparisons
	verdict, err := cache.VerifyPin(pinHost, "pin-31")
	if err != nil {
		t.Fatalf("VerifyPin failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive {
		t.Fatalf("verdict = %+v, want an active pin", verdict)
	}
	if verdict.Comparisons <= 0 || verdict.Comparisons > 32 {
		t.Fatalf("comparisons = %d, want between 1 and 32", verdict.Comparisons)
	}
	delta := cache.Stats().Comparisons - before
	if delta != uint64(verdict.Comparisons) {
		t.Fatalf("stats comparisons delta = %d, want %d", delta, verdict.Comparisons)
	}
	if delta > 32 {
		t.Fatalf("stats comparisons delta = %d, want at most 32", delta)
	}
}

func TestCheckpointReopensPinPolicy(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.SwitchPolicy(pinHost, []string{pinOld}); err != nil {
		t.Fatalf("first SwitchPolicy failed: %v", err)
	}
	if _, err := cache.SwitchPolicy(pinHost, []string{pinNew}); err != nil {
		t.Fatalf("second SwitchPolicy failed: %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	resumed := impl.NewCertPinCache(testPinConfig())
	if err := resumed.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	generation, ok := resumed.PolicyGeneration(pinHost)
	if !ok || generation != 2 {
		t.Fatalf("resumed generation = %d/%v, want 2", generation, ok)
	}
	verdict, err := resumed.VerifyPin(pinHost, pinNew)
	if err != nil {
		t.Fatalf("resumed VerifyPin failed: %v", err)
	}
	if !verdict.Accepted || verdict.Reason != impl.PinActive || verdict.PolicyGeneration != 2 {
		t.Fatalf("resumed verdict = %+v, want the current material accepted at generation 2", verdict)
	}
	if stats := resumed.Stats(); stats.Restores != 1 {
		t.Fatalf("restores = %d, want 1", stats.Restores)
	}
}

func TestDamagedPinCheckpointIsRefused(t *testing.T) {
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.SwitchPolicy(pinHost, []string{pinOld}); err != nil {
		t.Fatalf("first SwitchPolicy failed: %v", err)
	}
	if _, err := cache.SwitchPolicy(pinHost, []string{pinNew}); err != nil {
		t.Fatalf("second SwitchPolicy failed: %v", err)
	}
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	truncated := append([]byte(nil), data...)
	truncated = truncated[:len(truncated)/2]
	if err := cache.Restore([]byte("not-a-checkpoint")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if err := cache.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := cache.Restore(truncated); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated restore error = %v, want ErrBadSnapshot", err)
	}
	generation, ok := cache.PolicyGeneration(pinHost)
	if !ok || generation != 2 {
		t.Fatalf("generation after rejected restores = %d/%v, want 2", generation, ok)
	}
	newVerdict, err := cache.VerifyPin(pinHost, pinNew)
	if err != nil {
		t.Fatalf("VerifyPin(new) failed: %v", err)
	}
	if !newVerdict.Accepted || newVerdict.Reason != impl.PinActive {
		t.Fatalf("new verdict = %+v, want an active acceptance", newVerdict)
	}
}

func TestConcurrentPolicyRotationsAreCounted(t *testing.T) {
	const workers = 16
	cache := impl.NewCertPinCache(testPinConfig())
	if _, err := cache.AddPin(pinHost, pinOld); err != nil {
		t.Fatalf("AddPin failed: %v", err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-start
			_, errs[n] = cache.RotatePin(pinHost, pinNew)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("rotation %d failed: %v", i, err)
		}
	}
	generation, ok := cache.PolicyGeneration(pinHost)
	if !ok || generation != workers+1 {
		t.Fatalf("policy generation = %d/%v, want %d", generation, ok, workers+1)
	}
	newVerdict, err := cache.VerifyPin(pinHost, pinNew)
	if err != nil {
		t.Fatalf("VerifyPin(new) failed: %v", err)
	}
	if !newVerdict.Accepted || newVerdict.Reason != impl.PinActive {
		t.Fatalf("new verdict = %+v, want an active acceptance", newVerdict)
	}
	stats := cache.Stats()
	if stats.Rotations != workers {
		t.Fatalf("rotations = %d, want %d", stats.Rotations, workers)
	}
}
