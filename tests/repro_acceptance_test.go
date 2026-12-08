package task

import (
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-vuln-01"
)

func TestAcceptanceNormalReconnect10K(t *testing.T) {
	g := newGate()
	for i := 0; i < 10000; i++ {
		profile := mustObserve(t, g, "192.0.2.200", "10.0.20.1", 443, true, int64(i))
		if profile.State == impl.StateIsolated {
			t.Fatalf("normal reconnect isolated at attempt %d: %+v", i+1, profile)
		}
	}
	profile, _ := g.Profile("192.0.2.200")
	if profile.State != impl.StateObserving || !near(profile.DistinctPorts, 1) || profile.DistinctDests != 1 {
		t.Fatalf("normal reconnect profile = %+v, want one port and one destination", profile)
	}
	if stats := g.Stats(); stats.Isolations != 0 || stats.Isolated != 0 {
		t.Fatalf("normal reconnect stats = %+v, want zero isolations", stats)
	}
	if alerts := g.Alerts(); len(alerts) != 0 {
		t.Fatalf("normal reconnect alerts = %v, want none", alerts)
	}
}

func TestAcceptanceScanLatencyAndExpiry(t *testing.T) {
	cfg := scanConfig()
	g := newGateWith(cfg)
	var profile impl.SourceProfile
	firstIsolation := -1
	for i := 0; i < 20; i++ {
		profile = mustObserve(t, g, "192.0.2.201", fmt.Sprintf("10.0.21.%d", i+1), 20000+i, false, int64(i))
		if profile.State == impl.StateIsolated && firstIsolation < 0 {
			firstIsolation = i
		}
	}
	if firstIsolation < 0 || profile.State != impl.StateIsolated {
		t.Fatalf("scanning source was not isolated: %+v", profile)
	}
	if want := int64(firstIsolation + cfg.QuarantineSpan); profile.IsolationUntil != want {
		t.Fatalf("isolation until = %d, want %d", profile.IsolationUntil, want)
	}
	if got := g.Advance(profile.IsolationUntil - 1); got != 0 {
		t.Fatalf("Advance before expiry released %d sources, want 0", got)
	}
	if got := g.Advance(profile.IsolationUntil); got != 1 {
		t.Fatalf("Advance at expiry released %d sources, want 1", got)
	}
	profile, _ = g.Profile("192.0.2.201")
	if profile.State != impl.StateObserving || profile.DistinctPorts != 0 || profile.DistinctDests != 0 {
		t.Fatalf("profile after expiry = %+v, want reset observing profile", profile)
	}
	profile = mustObserve(t, g, "192.0.2.201", "10.0.22.1", 443, true, profile.IsolationUntil+1)
	if profile.State != impl.StateObserving {
		t.Fatalf("benign connection after expiry was re-isolated: %+v", profile)
	}
}

func TestAcceptanceRealScanIsolationRate100(t *testing.T) {
	g := newGate()
	const scans = 100
	isolated := 0
	for srcID := 0; srcID < scans; srcID++ {
		src := fmt.Sprintf("198.51.100.%d", srcID+1)
		var profile impl.SourceProfile
		for eventID := 0; eventID < 20; eventID++ {
			profile = mustObserve(t, g, src, fmt.Sprintf("203.0.113.%d", eventID+1), 30000+eventID, false, int64(eventID))
		}
		if profile.State == impl.StateIsolated {
			isolated++
		}
	}
	if isolated != scans {
		t.Fatalf("scan isolation rate = %d/%d, want 100%%", isolated, scans)
	}
}

func TestAcceptanceConcurrentObserveAdvanceSnapshot(t *testing.T) {
	g := newGate()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			src := fmt.Sprintf("198.51.101.%d", worker+1)
			for i := 0; i < 1000; i++ {
				_, _ = g.Observe(impl.ConnEvent{
					Src: src, Dst: "203.0.114.1", DstPort: 443, Success: true, At: int64(i),
				})
			}
		}(worker)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			g.Advance(int64(i * 10))
			if _, err := g.Snapshot(); err != nil {
				t.Errorf("Snapshot failed: %v", err)
			}
			_ = g.Alerts()
			_ = g.Stats()
		}
	}()
	wg.Wait()
}

func TestAcceptanceOutOfOrderDuplicatesAndBounds(t *testing.T) {
	g := newGate()
	mustObserve(t, g, "192.0.2.202", "10.0.30.1", 80, true, 100)
	mustObserve(t, g, "192.0.2.202", "10.0.30.1", 80, true, 0)
	mustObserve(t, g, "192.0.2.202", "10.0.30.1", 80, true, -1)
	if err := g.AllowSource(""); err == nil {
		t.Fatal("blank AllowSource succeeded")
	}
	if err := g.Release("198.51.102.1"); err == nil {
		t.Fatal("unknown Release succeeded")
	}
	profile, _ := g.Profile("192.0.2.202")
	if profile.DistinctPorts > 1 || profile.DistinctDests > 1 {
		t.Fatalf("duplicate events inflated profile: %+v", profile)
	}

	zero := newGateWith(impl.ScanConfig{})
	if _, err := zero.Observe(impl.ConnEvent{Src: "192.0.2.203", Dst: "10.0.31.1", DstPort: 80, At: 0}); err != nil {
		t.Fatalf("zero-valued config Observe failed: %v", err)
	}
	if released := zero.Advance(1); released > 1 {
		t.Fatalf("zero-valued config released %d sources", released)
	}
}
