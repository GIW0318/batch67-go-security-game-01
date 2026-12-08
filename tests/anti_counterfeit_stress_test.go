package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-other-02"
)

func stressConfig() impl.CounterfeitConfig {
	cfg := baseCounterfeitConfig()
	cfg.CloneWindowSeconds = 3600
	cfg.MaxRecordsPerCode = 64
	cfg.ChannelRateLimit = 200
	cfg.ChannelWindowSeconds = 1
	cfg.MaxAlerts = 2000
	cfg.AlertLevelFarKM = 80
	cfg.Sites = map[string]impl.SiteLocation{
		"site-a": {XKM: 0, YKM: 0},
		"site-b": {XKM: 100, YKM: 0},
		"site-c": {XKM: -120, YKM: 0},
	}
	return cfg
}

func TestStress2000ConcurrentAllAccepted(t *testing.T) {
	g := newCounterfeitGate(stressConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")

	const workers = 2000
	const channels = 10
	results := make([]impl.ScanResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(slot int) {
			defer wg.Done()
			site := "site-a"
			channel := fmt.Sprintf("channel-%d", slot%channels)
			results[slot], errs[slot] = g.Scan(scanAt("code-1", site, channel, 1000))
		}(i)
	}
	wg.Wait()

	first, genuine, repeats := 0, 0, 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if results[i].First {
			first++
		}
		if results[i].Genuine {
			genuine++
		}
		if !results[i].First {
			repeats++
		}
	}
	if first != 1 || genuine != 1 {
		t.Fatalf("first/genuine = %d/%d, want 1/1", first, genuine)
	}
	record, _ := g.CodeState("code-1")
	stats := g.Stats()
	if record.FirstSite != "site-a" || record.Scans != workers {
		t.Fatalf("record = %+v", record)
	}
	if repeats != workers-1 || stats.Scans != workers || stats.FirstScans != 1 || stats.Repeats != workers-1 {
		t.Fatalf("repeats/stats = %d/%+v", repeats, stats)
	}
	if alerts := g.Alerts(); len(alerts) != 0 {
		t.Fatalf("same-site scans produced alerts: %+v", alerts)
	}
}

func TestStressConcurrentCrossSitesAlwaysAlert(t *testing.T) {
	g := newCounterfeitGate(stressConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	const workers = 2000
	results := make([]impl.ScanResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(slot int) {
			defer wg.Done()
			sites := []string{"site-a", "site-b", "site-c"}
			results[slot], errs[slot] = g.Scan(scanAt("code-1", sites[slot%3], fmt.Sprintf("channel-%d", slot%10), 1000))
		}(i)
	}
	wg.Wait()
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
	}
	alert, ok := g.AlertFor("code-1")
	if !ok || len(alert.Sites) != 3 || alert.Level != 3 {
		t.Fatalf("alert = %+v, ok=%v", alert, ok)
	}
}

func TestStressChannelRateAndRecordBudget(t *testing.T) {
	cfg := stressConfig()
	cfg.MaxRecordsPerCode = 300
	g := newCounterfeitGate(cfg)
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")

	const workers = 2000
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = g.Scan(scanAt("code-1", "site-a", "hot", 1000))
		}(i)
	}
	wg.Wait()
	accepted, limited := 0, 0
	for i := range errs {
		switch {
		case errs[i] == nil:
			accepted++
		case errors.Is(errs[i], impl.ErrChannelRateLimited):
			limited++
		default:
			t.Fatalf("worker %d: %v", i, errs[i])
		}
	}
	if accepted != 200 || limited != 1800 {
		t.Fatalf("accepted/limited = %d/%d", accepted, limited)
	}
	stats := g.Stats()
	if stats.Scans != 200 || stats.RateLimited != 1800 {
		t.Fatalf("stats = %+v", stats)
	}

	// Advance across windows and push this code beyond the hard record cap.
	for step := int64(1); step <= 3; step++ {
		g.SetNow(1000 + step)
		for i := 0; i < 200; i++ {
			if _, err := g.Scan(scanAt("code-1", "site-a", "hot", 1000+step)); err != nil {
				t.Fatalf("scan window %d: %v", step, err)
			}
		}
	}
	record, _ := g.CodeState("code-1")
	if record.FirstSite != "site-a" || record.FirstAt != 1000 || record.Scans != 800 {
		t.Fatalf("record = %+v", record)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Records []struct {
			Events []json.RawMessage `json:"events"`
		} `json:"records"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(data), "anti-counterfeit-first-scan-gate/v1\n")), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Records) != 1 || len(doc.Records[0].Events) > 64 {
		t.Fatalf("events = %d, want <=64", len(doc.Records[0].Events))
	}
	stats = g.Stats()
	if stats.RecordsDropped < 700 {
		t.Fatalf("records dropped = %d, want >=700", stats.RecordsDropped)
	}
}

func TestStressSnapshotRestoreUnderLoad(t *testing.T) {
	g := newCounterfeitGate(stressConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	for i := 0; i < 100; i++ {
		mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1001))
	}
	before, _ := g.CodeState("code-1")
	beforeShards := g.Shards()
	beforeStats := g.Stats()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newCounterfeitGate(stressConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	after, _ := restored.CodeState("code-1")
	if after != before || fmt.Sprint(g.Shards()) != fmt.Sprint(beforeShards) || restored.Stats() != beforeStats {
		t.Fatalf("restore mismatch: %+v != %+v", after, before)
	}
	result := mustScan(t, restored, scanAt("code-1", "site-b", "channel-2", 1002))
	if result.Alert != "clone-alert" || result.Level != 3 {
		t.Fatalf("post-restore result = %+v", result)
	}
}

func TestStressSnapshotRestoreWithExistingAlert(t *testing.T) {
	g := newCounterfeitGate(stressConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-b", "channel-2", 1100))
	beforeAlert, ok := g.AlertFor("code-1")
	if !ok || beforeAlert.Level != 3 || len(beforeAlert.Sites) != 2 {
		t.Fatalf("before alert = %+v", beforeAlert)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newCounterfeitGate(stressConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	afterAlert, ok := restored.AlertFor("code-1")
	if !ok || fmt.Sprint(afterAlert) != fmt.Sprint(beforeAlert) {
		t.Fatalf("restored alert = %+v, want %+v", afterAlert, beforeAlert)
	}
	result := mustScan(t, restored, scanAt("code-1", "site-c", "channel-3", 1500))
	alert, ok := restored.AlertFor("code-1")
	if result.Alert != "clone-alert" || !ok || len(alert.Sites) != 3 || alert.SpanSeconds != 500 {
		t.Fatalf("result/alert = %+v/%+v", result, alert)
	}
}

func TestStressConcurrentSnapshot(t *testing.T) {
	g := newCounterfeitGate(stressConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	const workers = 2000
	var wg sync.WaitGroup
	wg.Add(workers + 8)
	for i := 0; i < workers; i++ {
		go func(slot int) {
			defer wg.Done()
			_, _ = g.Scan(scanAt("code-1", "site-a", fmt.Sprintf("channel-%d", slot%10), 1000))
		}(i)
	}
	for i := 0; i < 8; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if _, err := g.Snapshot(); err != nil {
					t.Errorf("snapshot: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
