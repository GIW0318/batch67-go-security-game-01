package task

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-other-02"
)

func baseCounterfeitConfig() impl.CounterfeitConfig {
	return impl.CounterfeitConfig{
		ShardCount:           3,
		CloneWindowSeconds:   3600,
		CloneDistanceKM:      50,
		MaxRecordsPerCode:    16,
		ChannelRateLimit:     100,
		ChannelWindowSeconds: 60,
		MaxAlerts:            8,
		AlertLevelFarKM:      80,
		Sites: map[string]impl.SiteLocation{
			"site-a": {XKM: 0, YKM: 0},
			"site-b": {XKM: 100, YKM: 0},
			"site-c": {XKM: -120, YKM: 0},
		},
	}
}

func newCounterfeitGate(cfg impl.CounterfeitConfig) *impl.AntiCounterfeitFirstScanGate {
	return impl.NewAntiCounterfeitFirstScanGate(cfg)
}

func mustRegisterCode(t *testing.T, g *impl.AntiCounterfeitFirstScanGate, code, segment, signature string) {
	t.Helper()
	if err := g.RegisterCode(code, segment, signature); err != nil {
		t.Fatalf("RegisterCode(%q) failed: %v", code, err)
	}
}

func scanAt(code, site, channel string, at int64) impl.ScanRequest {
	return impl.ScanRequest{
		Code:         code,
		CheckSegment: "seg-1",
		Signature:    "sig-1",
		Site:         site,
		Channel:      channel,
		At:           at,
	}
}

func mustScan(t *testing.T, g *impl.AntiCounterfeitFirstScanGate, req impl.ScanRequest) impl.ScanResult {
	t.Helper()
	g.SetNow(req.At)
	result, err := g.Scan(req)
	if err != nil {
		t.Fatalf("Scan(%+v) failed: %v", req, err)
	}
	return result
}

func TestRegisterCodeValidation(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	if err := g.RegisterCode("", "seg", "sig"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank code error = %v, want ErrInvalidRequest", err)
	}
	if err := g.RegisterCode("code-1", "", "sig"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank segment error = %v, want ErrInvalidRequest", err)
	}
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	if err := g.RegisterCode("code-1", "seg-1", "sig-1"); !errors.Is(err, impl.ErrCodeExists) {
		t.Fatalf("duplicate code error = %v, want ErrCodeExists", err)
	}
	record, ok := g.CodeState("code-1")
	if !ok {
		t.Fatal("registered code not found")
	}
	if record.Shard < 0 || record.Shard >= 3 {
		t.Fatalf("shard = %d, want a stable shard between 0 and 2", record.Shard)
	}
	if stats := g.Stats(); stats.Codes != 1 {
		t.Fatalf("codes = %d, want 1", stats.Codes)
	}
}

func TestScanRequestValidation(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	req := scanAt("code-1", "", "channel-1", 1000)
	if _, err := g.Scan(req); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank site error = %v, want ErrInvalidRequest", err)
	}
	req = scanAt("code-1", "site-a", "channel-1", 2000)
	if _, err := g.Scan(req); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("future scan error = %v, want ErrInvalidRequest", err)
	}
	req = scanAt("code-1", "site-a", "channel-1", 1000)
	req.CheckSegment = "seg-x"
	if _, err := g.Scan(req); !errors.Is(err, impl.ErrInvalidCode) {
		t.Fatalf("wrong segment error = %v, want ErrInvalidCode", err)
	}
	if stats := g.Stats(); stats.Invalid != 1 {
		t.Fatalf("invalid = %d, want 1", stats.Invalid)
	}
}

func TestInvalidSignatureRejected(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	req := scanAt("code-1", "site-a", "channel-1", 1000)
	req.Signature = "sig-x"
	if _, err := g.Scan(req); !errors.Is(err, impl.ErrInvalidCode) {
		t.Fatalf("wrong signature error = %v, want ErrInvalidCode", err)
	}
	record, ok := g.CodeState("code-1")
	if !ok || record.FirstSite != "" || record.Scans != 0 {
		t.Fatalf("record after invalid signature = %+v, want no first scan", record)
	}
}

func TestFirstScanMarksGenuine(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	result := mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	if !result.Genuine || !result.First || result.Scans != 1 {
		t.Fatalf("first scan result = %+v, want a genuine first scan", result)
	}
	record, ok := g.CodeState("code-1")
	if !ok || record.FirstSite != "site-a" || record.FirstAt != 1000 || record.Scans != 1 {
		t.Fatalf("record = %+v, want site-a at 1000 with one scan", record)
	}
	if stats := g.Stats(); stats.FirstScans != 1 {
		t.Fatalf("first scans = %d, want 1", stats.FirstScans)
	}
}

func TestSameSiteRepeatIsNotClone(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	repeat := mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1100))
	if repeat.Genuine || repeat.First {
		t.Fatalf("repeat result = %+v, want no genuine verdict on the second scan", repeat)
	}
	if repeat.Alert != "already-verified" || repeat.Level != 0 {
		t.Fatalf("repeat alert = %q/%d, want the already verified hint", repeat.Alert, repeat.Level)
	}
	if alerts := g.Alerts(); len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want none for a same site repeat", alerts)
	}
}

func TestFarSiteRepeatRaisesCloneAlert(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	result := mustScan(t, g, scanAt("code-1", "site-b", "channel-2", 1200))
	if result.Genuine || result.Alert != "clone-alert" {
		t.Fatalf("far repeat result = %+v, want a clone alert", result)
	}
	if result.Level != 3 {
		t.Fatalf("clone level = %d, want the highest level for a very distant repeat", result.Level)
	}
	alerts := g.Alerts()
	if len(alerts) != 1 || alerts[0].Code != "code-1" {
		t.Fatalf("alerts = %+v, want one alert for code-1", alerts)
	}
	if alerts[0].SpanSeconds != 200 || len(alerts[0].Sites) != 2 {
		t.Fatalf("alert span/sites = %d/%d, want 200 and two sites", alerts[0].SpanSeconds, len(alerts[0].Sites))
	}
}

func TestAlertAggregationAddsSites(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-b", "channel-1", 1200))
	mustScan(t, g, scanAt("code-1", "site-c", "channel-2", 1500))
	alert, ok := g.AlertFor("code-1")
	if !ok {
		t.Fatal("alert not aggregated")
	}
	if len(alert.Sites) != 3 || alert.SpanSeconds != 500 || alert.Level != 3 {
		t.Fatalf("alert = %+v, want three sites, a span of 500 and the highest level", alert)
	}
	if alerts := g.Alerts(); len(alerts) != 1 {
		t.Fatalf("alerts = %d, want the repeat triggers folded into one alert", len(alerts))
	}
}

func TestConcurrentFirstScanOnlyOneWins(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	const workers = 8
	results := make([]impl.ScanResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			results[slot], errs[slot] = g.Scan(scanAt("code-1", "site-a", "channel-1", 1000))
		}(i)
	}
	wg.Wait()
	first := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if results[i].First {
			first++
		}
	}
	if first != 1 {
		t.Fatalf("first scans = %d, want exactly one", first)
	}
	record, ok := g.CodeState("code-1")
	if !ok || record.Scans != workers || record.FirstSite != "site-a" {
		t.Fatalf("record = %+v, want %d scans and one first site", record, workers)
	}
}

func TestChannelRateLimit(t *testing.T) {
	cfg := baseCounterfeitConfig()
	cfg.ChannelRateLimit = 2
	g := newCounterfeitGate(cfg)
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1001))
	g.SetNow(1002)
	if _, err := g.Scan(scanAt("code-1", "site-a", "channel-1", 1002)); !errors.Is(err, impl.ErrChannelRateLimited) {
		t.Fatalf("third scan error = %v, want ErrChannelRateLimited", err)
	}
	if stats := g.Stats(); stats.RateLimited != 1 {
		t.Fatalf("rate limited = %d, want 1", stats.RateLimited)
	}
	mustScan(t, g, scanAt("code-1", "site-a", "channel-2", 1003))
}

func TestRecordBudgetKeepsFirstScan(t *testing.T) {
	cfg := baseCounterfeitConfig()
	cfg.MaxRecordsPerCode = 2
	g := newCounterfeitGate(cfg)
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1100))
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1200))
	record, ok := g.CodeState("code-1")
	if !ok || record.FirstSite != "site-a" || record.FirstAt != 1000 || record.Scans != 3 {
		t.Fatalf("record = %+v, want the first scan marker preserved", record)
	}
	if stats := g.Stats(); stats.RecordsDropped != 1 {
		t.Fatalf("records dropped = %d, want 1", stats.RecordsDropped)
	}
}

func TestAlertBudgetRejectsNewAlert(t *testing.T) {
	cfg := baseCounterfeitConfig()
	cfg.MaxAlerts = 1
	g := newCounterfeitGate(cfg)
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustRegisterCode(t, g, "code-2", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-b", "channel-1", 1100))
	mustScan(t, g, scanAt("code-2", "site-a", "channel-2", 1200))
	g.SetNow(1300)
	if _, err := g.Scan(scanAt("code-2", "site-b", "channel-2", 1300)); !errors.Is(err, impl.ErrAlertBudget) {
		t.Fatalf("alert over budget error = %v, want ErrAlertBudget", err)
	}
	if alerts := g.Alerts(); len(alerts) != 1 {
		t.Fatalf("alerts = %d, want the budget to stop the second alert", len(alerts))
	}
	if stats := g.Stats(); stats.Rejected != 1 {
		t.Fatalf("rejected = %d, want 1", stats.Rejected)
	}
}

func TestShardCountsMatchRecords(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	for i := 0; i < 6; i++ {
		code := "code-" + string(rune('a'+i))
		mustRegisterCode(t, g, code, "seg-1", "sig-1")
		mustScan(t, g, scanAt(code, "site-a", "channel-1", int64(1000+i)))
	}
	shards := g.Shards()
	if len(shards) != 3 {
		t.Fatalf("shards = %d, want 3", len(shards))
	}
	codes, scans := 0, 0
	for i, shard := range shards {
		if shard.Index != i {
			t.Fatalf("shard index = %d at position %d, want ordered indexes", shard.Index, i)
		}
		codes += shard.Codes
		scans += shard.Scans
	}
	if codes != 6 || scans != 6 {
		t.Fatalf("shard totals = %d/%d, want 6/6", codes, scans)
	}
}

func TestSnapshotRestoreKeepsFirstScan(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1100))
	before, _ := g.CodeState("code-1")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCounterfeitGate(baseCounterfeitConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, ok := restored.CodeState("code-1")
	if !ok || after.FirstSite != before.FirstSite || after.FirstAt != before.FirstAt || after.Scans != before.Scans {
		t.Fatalf("restored record = %+v, want %+v", after, before)
	}
	if !reflect.DeepEqual(g.Shards(), restored.Shards()) {
		t.Fatalf("shards after restore = %+v, want %+v", restored.Shards(), g.Shards())
	}
	alert := mustScan(t, restored, scanAt("code-1", "site-b", "channel-1", 1200))
	if alert.Alert != "clone-alert" {
		t.Fatalf("scan after restore = %+v, want the restored first site to drive the clone alert", alert)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	before, _ := g.CodeState("code-1")
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage restore error = %v, want ErrBadSnapshot", err)
	}
	after, ok := g.CodeState("code-1")
	if !ok || after != before {
		t.Fatalf("record after rejected restore = %+v, want %+v", after, before)
	}
}

func TestStatsCounters(t *testing.T) {
	g := newCounterfeitGate(baseCounterfeitConfig())
	g.SetNow(1000)
	mustRegisterCode(t, g, "code-1", "seg-1", "sig-1")
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1000))
	mustScan(t, g, scanAt("code-1", "site-a", "channel-1", 1100))
	req := scanAt("code-1", "site-a", "channel-1", 1200)
	req.CheckSegment = "bad"
	g.SetNow(1200)
	if _, err := g.Scan(req); !errors.Is(err, impl.ErrInvalidCode) {
		t.Fatalf("invalid segment error = %v, want ErrInvalidCode", err)
	}
	stats := g.Stats()
	if stats.Codes != 1 || stats.Scans != 2 || stats.FirstScans != 1 || stats.Repeats != 1 || stats.Invalid != 1 {
		t.Fatalf("stats = %+v, want one code, two scans, one first scan, one repeat and one invalid attempt", stats)
	}
}
