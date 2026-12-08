package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-vuln-01"
)

func scanConfig() impl.ScanConfig {
	return impl.ScanConfig{
		WindowBuckets:    8,
		BucketSpan:       10,
		HalfLife:         40,
		PortThreshold:    10,
		FailureThreshold: 0.5,
		DestThreshold:    10,
		QuarantineSpan:   100,
		MaxQuarantine:    500,
		MaxDestinations:  64,
		RelaxFactor:      2,
	}
}

func newGate() *impl.PortScanDiversityGate {
	return impl.NewPortScanDiversityGate(scanConfig())
}

func newGateWith(cfg impl.ScanConfig) *impl.PortScanDiversityGate {
	return impl.NewPortScanDiversityGate(cfg)
}

func mustObserve(t *testing.T, g *impl.PortScanDiversityGate, src, dst string, port int, success bool, at int64) impl.SourceProfile {
	t.Helper()
	profile, err := g.Observe(impl.ConnEvent{Src: src, Dst: dst, DstPort: port, Success: success, At: at})
	if err != nil {
		t.Fatalf("Observe(%s:%d) failed: %v", dst, port, err)
	}
	return profile
}

func near(a, b float64) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff < 1e-6
}

func TestConfigAndObserveValidation(t *testing.T) {
	g := newGate()
	if got := g.Config(); got != scanConfig() {
		t.Fatalf("Config = %+v, want %+v", got, scanConfig())
	}
	if _, err := g.Observe(impl.ConnEvent{Dst: "10.0.0.1", DstPort: 80, Success: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank source error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Observe(impl.ConnEvent{Src: "192.0.2.1", DstPort: 80, Success: true}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank destination error = %v, want ErrInvalidRequest", err)
	}
	for _, port := range []int{0, 65536, -1} {
		if _, err := g.Observe(impl.ConnEvent{Src: "192.0.2.1", Dst: "10.0.0.1", DstPort: port, Success: true}); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("port %d error = %v, want ErrInvalidRequest", port, err)
		}
	}
	if _, err := g.Observe(impl.ConnEvent{Src: "192.0.2.1", Dst: "10.0.0.1", DstPort: 80, Success: true, At: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative tick error = %v, want ErrInvalidRequest", err)
	}
	if stats := g.Stats(); stats.Events != 0 {
		t.Fatalf("events after rejected observations = %d, want 0", stats.Events)
	}
}

func TestNormalClientReconnectNotJudged(t *testing.T) {
	g := newGate()
	for i := 0; i < 6; i++ {
		profile := mustObserve(t, g, "192.0.2.10", "10.0.0.5", 443, true, int64(i))
		if profile.State != impl.StateObserving {
			t.Fatalf("attempt %d state = %q, want observing", i+1, profile.State)
		}
	}
	profile, ok := g.Profile("192.0.2.10")
	if !ok || profile.State != impl.StateObserving || profile.DistinctDests != 1 {
		t.Fatalf("profile = %+v/%v, want one destination in the observing state", profile, ok)
	}
	if alerts := g.Alerts(); len(alerts) != 0 {
		t.Fatalf("alerts = %v, want none for a reconnecting client", alerts)
	}
}

func TestPortCountAloneMarksSuspicious(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 3
	cfg.DestThreshold = 100
	cfg.FailureThreshold = 0.9
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 6; i++ {
		profile = mustObserve(t, g, "192.0.2.20", "10.0.0.6", 8000+i, true, int64(i))
	}
	if profile.State != impl.StateSuspicious {
		t.Fatalf("state = %q, want suspicious when only the port count crosses", profile.State)
	}
	if profile.IsolationUntil != 0 {
		t.Fatalf("suspicious source was isolated until %d, want no isolation", profile.IsolationUntil)
	}
}

func TestThreeMetricsTogetherIsolate(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 3
	cfg.DestThreshold = 3
	cfg.FailureThreshold = 0.5
	cfg.QuarantineSpan = 50
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 4; i++ {
		profile = mustObserve(t, g, "192.0.2.30", "10.0.1."+string(rune('1'+i)), 9000+i, false, int64(10+i))
	}
	if profile.State != impl.StateIsolated {
		t.Fatalf("state = %q, want isolated after all three metrics crossed", profile.State)
	}
	if profile.IsolationUntil != 63 {
		t.Fatalf("isolation until = %d, want 63", profile.IsolationUntil)
	}
	if stats := g.Stats(); stats.Isolations != 1 || stats.Isolated != 1 {
		t.Fatalf("stats = %+v, want one isolated source", stats)
	}
}

func TestIsolationMinimalResponse(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 2
	cfg.DestThreshold = 2
	cfg.FailureThreshold = 0.5
	cfg.QuarantineSpan = 50
	g := newGateWith(cfg)
	for i := 0; i < 3; i++ {
		mustObserve(t, g, "192.0.2.40", "10.0.2."+string(rune('1'+i)), 9100+i, false, int64(i))
	}
	if profile, _ := g.Profile("192.0.2.40"); profile.State != impl.StateIsolated {
		t.Fatalf("state before minimal response = %q, want isolated", profile.State)
	}
	profile := mustObserve(t, g, "192.0.2.40", "10.0.9.9", 6553, true, 20)
	if profile.State != impl.StateIsolated || profile.IsolationUntil != 52 {
		t.Fatalf("profile during isolation = %+v, want isolation until 52 with no extension", profile)
	}
	if stats := g.Stats(); stats.MinimalResponses != 1 {
		t.Fatalf("minimal responses = %d, want 1", stats.MinimalResponses)
	}
}

func TestAdvanceReleasesIsolationAndResetsCounters(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 2
	cfg.DestThreshold = 2
	cfg.FailureThreshold = 0.5
	cfg.QuarantineSpan = 30
	g := newGateWith(cfg)
	for i := 0; i < 3; i++ {
		mustObserve(t, g, "192.0.2.50", "10.0.3."+string(rune('1'+i)), 9200+i, false, int64(i))
	}
	if profile, _ := g.Profile("192.0.2.50"); profile.State != impl.StateIsolated || profile.IsolationUntil != 32 {
		t.Fatalf("profile = %+v, want isolation until 32", profile)
	}
	if released := g.Advance(32); released != 1 {
		t.Fatalf("Advance released %d sources, want 1", released)
	}
	profile, _ := g.Profile("192.0.2.50")
	if profile.State != impl.StateObserving || profile.DistinctPorts != 0 || profile.IsolationUntil != 0 {
		t.Fatalf("profile after expiry = %+v, want a cleared observing profile", profile)
	}
	if released := g.Advance(40); released != 0 {
		t.Fatalf("second Advance released %d sources, want 0", released)
	}
}

func TestAllowedSourceRelaxesButStillJudges(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 10
	cfg.DestThreshold = 10
	cfg.FailureThreshold = 0.5
	cfg.RelaxFactor = 1.5
	cfg.QuarantineSpan = 50
	base := newGateWith(cfg)
	for i := 0; i < 15; i++ {
		mustObserve(t, base, "192.0.2.60", "10.0.4."+string(rune('a'+i%12)), 10000+i, false, int64(i))
	}
	if profile, _ := base.Profile("192.0.2.60"); profile.State != impl.StateIsolated {
		t.Fatalf("baseline state = %q, want isolated", profile.State)
	}
	relaxed := newGateWith(cfg)
	if err := relaxed.AllowSource("192.0.2.61"); err != nil {
		t.Fatalf("AllowSource failed: %v", err)
	}
	for i := 0; i < 15; i++ {
		mustObserve(t, relaxed, "192.0.2.61", "10.0.4."+string(rune('a'+i%12)), 10000+i, false, int64(i))
	}
	if profile, _ := relaxed.Profile("192.0.2.61"); profile.State == impl.StateIsolated {
		t.Fatalf("relaxed source state = %q, want it to stay below the relaxed thresholds", profile.State)
	}
	for i := 15; i < 35; i++ {
		mustObserve(t, relaxed, "192.0.2.61", "10.0.5."+string(rune('a'+i%20)), 10000+i, false, int64(i))
	}
	if profile, _ := relaxed.Profile("192.0.2.61"); profile.State != impl.StateIsolated {
		t.Fatalf("relaxed source state at extreme volume = %q, want isolation", profile.State)
	}
	if err := relaxed.RevokeAllowed("192.0.2.61"); err != nil {
		t.Fatalf("RevokeAllowed failed: %v", err)
	}
	if err := relaxed.RevokeAllowed("192.0.2.61"); !errors.Is(err, impl.ErrSrcUnknown) {
		t.Fatalf("second RevokeAllowed error = %v, want ErrSrcUnknown", err)
	}
}

func TestHalfLifeDecayLowersPortCount(t *testing.T) {
	cfg := scanConfig()
	cfg.WindowBuckets = 100
	cfg.HalfLife = 20
	cfg.PortThreshold = 100
	cfg.DestThreshold = 100
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 8; i++ {
		profile = mustObserve(t, g, "192.0.2.70", "10.0.6.1", 11000+i, true, 0)
	}
	if !near(profile.DistinctPorts, 8) {
		t.Fatalf("distinct ports = %v, want 8 in the first bucket", profile.DistinctPorts)
	}
	profile = mustObserve(t, g, "192.0.2.70", "10.0.6.1", 11000, true, 100)
	if profile.DistinctPorts > 2 {
		t.Fatalf("distinct ports after five half lives = %v, want the old bucket decayed away", profile.DistinctPorts)
	}
}

func TestBucketWindowKeepsRecentBuckets(t *testing.T) {
	cfg := scanConfig()
	cfg.WindowBuckets = 3
	cfg.BucketSpan = 10
	cfg.HalfLife = 1000
	cfg.PortThreshold = 100
	cfg.DestThreshold = 100
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 6; i++ {
		profile = mustObserve(t, g, "192.0.2.80", "10.0.7.1", 12000+i, true, int64(i*10))
	}
	if stats := g.Stats(); stats.Evictions < 3 {
		t.Fatalf("evictions = %d, want at least three old buckets dropped", stats.Evictions)
	}
	if profile.DistinctPorts > 3 {
		t.Fatalf("distinct ports = %v, want at most the three surviving buckets", profile.DistinctPorts)
	}
}

func TestDestinationSetCapCountsDrops(t *testing.T) {
	cfg := scanConfig()
	cfg.MaxDestinations = 2
	cfg.PortThreshold = 100
	cfg.DestThreshold = 100
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 5; i++ {
		profile = mustObserve(t, g, "192.0.2.90", "10.0.8."+string(rune('1'+i)), 80, true, int64(i))
	}
	if profile.DistinctDests != 2 {
		t.Fatalf("distinct destinations = %d, want the configured cap 2", profile.DistinctDests)
	}
	if stats := g.Stats(); stats.DestDrops < 3 {
		t.Fatalf("destination drops = %d, want at least three", stats.DestDrops)
	}
}

func TestFailureRatioAloneMarksSuspicious(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 100
	cfg.DestThreshold = 100
	cfg.FailureThreshold = 0.5
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	for i := 0; i < 4; i++ {
		profile = mustObserve(t, g, "192.0.2.100", "10.0.9.1", 81, false, int64(i))
	}
	if profile.State != impl.StateSuspicious {
		t.Fatalf("state = %q, want suspicious when only the failure ratio crosses", profile.State)
	}
	if !near(profile.FailureRatio, 1) {
		t.Fatalf("failure ratio = %v, want 1", profile.FailureRatio)
	}
}

func TestManualIsolateReleaseAndBudget(t *testing.T) {
	cfg := scanConfig()
	cfg.QuarantineSpan = 50
	cfg.MaxQuarantine = 100
	g := newGateWith(cfg)
	mustObserve(t, g, "192.0.2.110", "10.0.10.1", 80, true, 0)
	if err := g.Isolate("192.0.2.110", 10); err != nil {
		t.Fatalf("Isolate failed: %v", err)
	}
	if profile, _ := g.Profile("192.0.2.110"); profile.State != impl.StateIsolated || profile.IsolationUntil != 60 {
		t.Fatalf("profile after manual isolation = %+v, want isolation until 60", profile)
	}
	if err := g.Release("192.0.2.110"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if profile, _ := g.Profile("192.0.2.110"); profile.State != impl.StateObserving {
		t.Fatalf("profile after release = %+v, want observing", profile)
	}
	if err := g.Release("192.0.2.110"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("second Release error = %v, want ErrInvalidRequest", err)
	}
	if err := g.Isolate("192.0.2.199", 10); !errors.Is(err, impl.ErrSrcUnknown) {
		t.Fatalf("unknown source isolation error = %v, want ErrSrcUnknown", err)
	}
	if err := g.Release("192.0.2.199"); !errors.Is(err, impl.ErrSrcUnknown) {
		t.Fatalf("unknown source release error = %v, want ErrSrcUnknown", err)
	}
	over := newGateWith(impl.ScanConfig{
		WindowBuckets: 8, BucketSpan: 10, HalfLife: 40,
		PortThreshold: 10, FailureThreshold: 0.5, DestThreshold: 10,
		QuarantineSpan: 200, MaxQuarantine: 100, MaxDestinations: 64, RelaxFactor: 2,
	})
	mustObserve(t, over, "192.0.2.120", "10.0.11.1", 80, true, 0)
	if err := over.Isolate("192.0.2.120", 10); !errors.Is(err, impl.ErrIsolationBudget) {
		t.Fatalf("over long isolation error = %v, want ErrIsolationBudget", err)
	}
	if stats := over.Stats(); stats.BudgetRejections != 1 {
		t.Fatalf("budget rejections = %d, want 1", stats.BudgetRejections)
	}
}

func TestAlertsAndStats(t *testing.T) {
	cfg := scanConfig()
	cfg.PortThreshold = 2
	cfg.DestThreshold = 2
	cfg.FailureThreshold = 0.5
	cfg.QuarantineSpan = 50
	g := newGateWith(cfg)
	for i := 0; i < 3; i++ {
		mustObserve(t, g, "192.0.2.130", "10.0.12."+string(rune('1'+i)), 13000+i, false, int64(i))
	}
	mustObserve(t, g, "192.0.2.131", "10.0.12.9", 80, true, 0)
	alerts := g.Alerts()
	if len(alerts) != 1 || alerts[0] != "192.0.2.130" {
		t.Fatalf("alerts = %v, want only the scanning source", alerts)
	}
	stats := g.Stats()
	if stats.Sources != 2 || stats.Isolated != 1 || stats.Events != 4 || stats.Isolations != 1 {
		t.Fatalf("stats = %+v, want two sources, one isolated and four events", stats)
	}
}

func TestSnapshotRestoreKeepsProfiles(t *testing.T) {
	g := newGate()
	mustObserve(t, g, "192.0.2.140", "10.0.13.1", 443, true, 0)
	mustObserve(t, g, "192.0.2.140", "10.0.13.2", 8443, true, 5)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	before, _ := g.Profile("192.0.2.140")
	target := newGate()
	if err := target.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if target.Stats() != g.Stats() {
		t.Fatalf("restored stats = %+v, want %+v", target.Stats(), g.Stats())
	}
	restored, ok := target.Profile("192.0.2.140")
	if !ok || restored.State != before.State || !near(restored.DistinctPorts, before.DistinctPorts) || !near(restored.FailureRatio, before.FailureRatio) {
		t.Fatalf("restored profile = %+v/%v, want %+v", restored, ok, before)
	}
	next := mustObserve(t, g, "192.0.2.140", "10.0.13.3", 9443, false, 20)
	replayed := mustObserve(t, target, "192.0.2.140", "10.0.13.3", 9443, false, 20)
	if next.State != replayed.State || !near(next.DistinctPorts, replayed.DistinctPorts) || !near(next.FailureRatio, replayed.FailureRatio) {
		t.Fatalf("profile after restore = %+v, want the same as %+v", replayed, next)
	}
}

func TestRestoreRejectsMalformed(t *testing.T) {
	g := newGate()
	mustObserve(t, g, "192.0.2.150", "10.0.14.1", 443, true, 0)
	before := g.Stats()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not a scan profile snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	if after := g.Stats(); after != before {
		t.Fatalf("stats after failed restores = %+v, want %+v", after, before)
	}
	if _, ok := g.Profile("192.0.2.150"); !ok {
		t.Fatal("profile disappeared after failed restores")
	}
}
