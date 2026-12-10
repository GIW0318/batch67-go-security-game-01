package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ids-alert-dedup"
)

func testDedupConfig() impl.Config {
	return impl.Config{
		MaxAlerts:       16,
		MaxPayloadBytes: 64,
		ByteBudget:      4096,
		BatchLimit:      8,
		WindowSize:      8,
	}
}

func submitAlert(t *testing.T, d *impl.AlertDedup, signature, source, destination, sensor, severity, payload string) impl.Receipt {
	t.Helper()
	receipt, err := d.Submit(impl.AlertInput{
		Signature:   signature,
		Source:      source,
		Destination: destination,
		Sensor:      sensor,
		Severity:    severity,
		Payload:     []byte(payload),
	})
	if err != nil {
		t.Fatalf("Submit(%s/%s) failed: %v", signature, sensor, err)
	}
	return receipt
}

func TestNewIndexStartsEmptyAndRejectsUnknownAck(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	cfg := d.Config()
	if cfg.MaxAlerts != 16 || cfg.MaxPayloadBytes != 64 || cfg.BatchLimit != 8 || cfg.WindowSize != 8 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget, window := d.Budget(), d.Window(); budget != 4096 || window != 8 {
		t.Fatalf("budget/window = %d/%d, want 4096/8", budget, window)
	}
	if generation := d.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := d.AlertIDs(); len(ids) != 0 {
		t.Fatalf("alerts = %v, want none", ids)
	}
	if sensors := d.Sensors(); len(sensors) != 0 {
		t.Fatalf("sensors = %v, want none", sensors)
	}
	if open, acked, closed := d.OpenCount(), d.AcknowledgedCount(), d.ClosedCount(); open != 0 || acked != 0 || closed != 0 {
		t.Fatalf("open/acknowledged/closed = %d/%d/%d, want 0/0/0", open, acked, closed)
	}
	if stats := d.Stats(); stats.Alerts != 0 || stats.Submitted != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	if _, ok := d.Alert("alt-absent"); ok {
		t.Fatal("absent alert is tracked")
	}
	if _, ok := d.Lookup("sig", "src", "dst", "sensor"); ok {
		t.Fatal("lookup of an unknown fingerprint succeeded")
	}
	if _, err := d.Acknowledge("alt-absent"); !errors.Is(err, impl.ErrAlertMissing) {
		t.Fatalf("acknowledgement of an absent alert error = %v, want ErrAlertMissing", err)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	zeroAlerts := testDedupConfig()
	zeroAlerts.MaxAlerts = 0
	if err := d.Configure(zeroAlerts); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero alerts error = %v, want ErrInvalidInput", err)
	}
	zeroPayload := testDedupConfig()
	zeroPayload.MaxPayloadBytes = 0
	if err := d.Configure(zeroPayload); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero payload limit error = %v, want ErrInvalidInput", err)
	}
	zeroBudget := testDedupConfig()
	zeroBudget.ByteBudget = 0
	if err := d.Configure(zeroBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	zeroBatch := testDedupConfig()
	zeroBatch.BatchLimit = 0
	if err := d.Configure(zeroBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	zeroWindow := testDedupConfig()
	zeroWindow.WindowSize = 0
	if err := d.Configure(zeroWindow); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero window error = %v, want ErrInvalidInput", err)
	}
	if cfg := d.Config(); cfg.MaxAlerts != 16 || cfg.WindowSize != 8 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testDedupConfig()
	good.MaxAlerts = 32
	good.WindowSize = 4
	good.ByteBudget = 8192
	if err := d.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := d.Config(); cfg.MaxAlerts != 32 || cfg.WindowSize != 4 {
		t.Fatalf("config after accepted update = %+v, want 32 alerts and a four-entry window", cfg)
	}
	if budget, window := d.Budget(), d.Window(); budget != 8192 || window != 4 {
		t.Fatalf("budget/window after accepted update = %d/%d, want 8192/4", budget, window)
	}
}

func TestSetBudgetAndWindowValidateBounds(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	if err := d.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := d.SetBudget(-5); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := d.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := d.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := d.SetWindow(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero window error = %v, want ErrInvalidInput", err)
	}
	if err := d.SetWindow(-2); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative window error = %v, want ErrInvalidInput", err)
	}
	if err := d.SetWindow(4); err != nil {
		t.Fatalf("SetWindow(4) failed: %v", err)
	}
	if window := d.Window(); window != 4 {
		t.Fatalf("window = %d, want 4", window)
	}
	if stats := d.Stats(); stats.Bytes != 0 || stats.Alerts != 0 {
		t.Fatalf("stats = %+v, want no alert activity", stats)
	}
}

func TestSubmitCreatesOpenAlert(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	receipt := submitAlert(t, d, "sig-scan", "10.0.0.1", "10.0.0.2", "sensor-1", "high", "probe-data")
	if receipt.AlertID == "" {
		t.Fatal("receipt carried no alert identifier")
	}
	if receipt.Duplicate || receipt.Status != impl.StatusOpen || receipt.Hits != 1 || receipt.Alerts != 1 || receipt.Bytes != 10 {
		t.Fatalf("receipt = %+v, want one open ten-byte alert", receipt)
	}
	alert, ok := d.Alert(receipt.AlertID)
	if !ok {
		t.Fatal("submitted alert is not retrievable")
	}
	if alert.Signature != "sig-scan" || alert.Source != "10.0.0.1" || alert.Destination != "10.0.0.2" || alert.Sensor != "sensor-1" {
		t.Fatalf("alert source = %+v, want sig-scan/10.0.0.1/10.0.0.2/sensor-1", alert)
	}
	if alert.Severity != "high" || alert.Status != impl.StatusOpen || alert.Hits != 1 || alert.Bytes != 10 {
		t.Fatalf("alert = %+v, want high/open/one hit/ten bytes", alert)
	}
	if ids := d.AlertIDs(); len(ids) != 1 || ids[0] != receipt.AlertID {
		t.Fatalf("alert ids = %v, want exactly %q", ids, receipt.AlertID)
	}
	if open := d.OpenCount(); open != 1 {
		t.Fatalf("open count = %d, want 1", open)
	}
	if count := d.SeverityCount("high"); count != 1 {
		t.Fatalf("high severity count = %d, want 1", count)
	}
	if bytes := d.Bytes(); bytes != 10 {
		t.Fatalf("retained bytes = %d, want 10", bytes)
	}
	stats := d.Stats()
	if stats.Alerts != 1 || stats.Submitted != 1 || stats.Created != 1 || stats.Duplicates != 0 || stats.Bytes != 10 {
		t.Fatalf("stats = %+v, want one created alert with ten bytes", stats)
	}
}

func TestSubmitBatchCreatesDistinctAlerts(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	result, err := d.SubmitBatch([]impl.AlertInput{
		{Signature: "sig-a", Source: "10.1.1.1", Destination: "10.2.2.2", Sensor: "sensor-1", Severity: "high", Payload: []byte("aaaa")},
		{Signature: "sig-b", Source: "10.1.1.3", Destination: "10.2.2.4", Sensor: "sensor-1", Severity: "medium", Payload: []byte("bb")},
		{Signature: "sig-c", Source: "10.3.3.3", Destination: "10.4.4.4", Sensor: "sensor-2", Severity: "low", Payload: []byte("c")},
	})
	if err != nil {
		t.Fatalf("SubmitBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Duplicates != 0 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three created alerts", result)
	}
	if result.Alerts != 3 || len(result.Receipts) != 3 {
		t.Fatalf("batch result = %+v, want three receipts for three alerts", result)
	}
	if ids := d.AlertIDs(); len(ids) != 3 {
		t.Fatalf("alert ids = %v, want three entries", ids)
	}
	if sensors := d.Sensors(); len(sensors) != 2 || sensors[0] != "sensor-1" || sensors[1] != "sensor-2" {
		t.Fatalf("sensors = %v, want [sensor-1 sensor-2]", sensors)
	}
	bucket, ok := d.SensorBucket("sensor-1")
	if !ok {
		t.Fatal("sensor bucket sensor-1 is missing")
	}
	if bucket.Alerts != 2 || bucket.Open != 2 || bucket.Acknowledged != 0 || bucket.Closed != 0 || bucket.Bytes != 6 {
		t.Fatalf("sensor bucket = %+v, want two open alerts with six bytes", bucket)
	}
	if count := d.SeverityCount("medium"); count != 1 {
		t.Fatalf("medium severity count = %d, want 1", count)
	}
	if open := d.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	stats := d.Stats()
	if stats.Batches != 1 || stats.Created != 3 || stats.Submitted != 3 || stats.Sensors != 2 {
		t.Fatalf("stats = %+v, want one batch with three created alerts", stats)
	}
}

func TestLookupFoldsRepeatAlertWithinWindow(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	first := submitAlert(t, d, "sig-1", "10.1.1.1", "10.2.2.2", "sensor-a", "high", "aaaa")
	second := submitAlert(t, d, "sig-1", "10.1.1.1", "10.2.2.2", "sensor-a", "critical", "bbbbbb")
	if second.AlertID != first.AlertID {
		t.Fatalf("repeat fingerprint produced %q, want the tracked %q", second.AlertID, first.AlertID)
	}
	if !second.Duplicate || second.Hits != 2 || second.Bytes != 4 || second.Status != impl.StatusOpen {
		t.Fatalf("repeat receipt = %+v, want a duplicate with two hits and four bytes", second)
	}
	alert, ok := d.Lookup("sig-1", "10.1.1.1", "10.2.2.2", "sensor-a")
	if !ok {
		t.Fatal("lookup by fingerprint found nothing")
	}
	if alert.ID != first.AlertID || alert.Severity != "high" || alert.Hits != 2 || alert.Bytes != 4 {
		t.Fatalf("folded alert = %+v, want the first severity kept with two hits", alert)
	}
	if ids := d.AlertIDs(); len(ids) != 1 {
		t.Fatalf("alert ids = %v, want one entry after dedup", ids)
	}
	if bytes := d.Bytes(); bytes != 4 {
		t.Fatalf("retained bytes = %d, want 4", bytes)
	}
	stats := d.Stats()
	if stats.Submitted != 2 || stats.Created != 1 || stats.Duplicates != 1 || stats.Alerts != 1 {
		t.Fatalf("stats = %+v, want two submissions folded into one alert", stats)
	}
}

func TestAcknowledgeAndCloseLifecycle(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	receipt := submitAlert(t, d, "sig-lifecycle", "10.9.9.1", "10.9.9.2", "sensor-9", "high", "payload")
	ack, err := d.Acknowledge(receipt.AlertID)
	if err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if !ack.Acknowledged || ack.Status != impl.StatusAcknowledged || ack.Hits != 1 {
		t.Fatalf("acknowledgement = %+v, want an acknowledged alert with one hit", ack)
	}
	if open, acked := d.OpenCount(), d.AcknowledgedCount(); open != 0 || acked != 1 {
		t.Fatalf("open/acknowledged = %d/%d, want 0/1", open, acked)
	}
	if _, err := d.Acknowledge(receipt.AlertID); !errors.Is(err, impl.ErrAlreadyAcknowledged) {
		t.Fatalf("second acknowledgement error = %v, want ErrAlreadyAcknowledged", err)
	}
	closure, err := d.Close(receipt.AlertID)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !closure.Closed || closure.Status != impl.StatusClosed || closure.Hits != 1 {
		t.Fatalf("closure = %+v, want a closed alert with one hit", closure)
	}
	if closed := d.ClosedCount(); closed != 1 {
		t.Fatalf("closed count = %d, want 1", closed)
	}
	if _, err := d.Close(receipt.AlertID); !errors.Is(err, impl.ErrAlreadyClosed) {
		t.Fatalf("second close error = %v, want ErrAlreadyClosed", err)
	}
	stats := d.Stats()
	if stats.Acknowledged != 1 || stats.Closed != 1 {
		t.Fatalf("stats = %+v, want one acknowledgement and one close", stats)
	}
}

func TestSubmitRejectsIncompleteAlert(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	inputs := []impl.AlertInput{
		{Signature: "", Source: "10.0.0.1", Destination: "10.0.0.2", Sensor: "sensor-1", Severity: "high", Payload: []byte("x")},
		{Signature: "sig", Source: "", Destination: "10.0.0.2", Sensor: "sensor-1", Severity: "high", Payload: []byte("x")},
		{Signature: "sig", Source: "10.0.0.1", Destination: "", Sensor: "sensor-1", Severity: "high", Payload: []byte("x")},
		{Signature: "sig", Source: "10.0.0.1", Destination: "10.0.0.2", Sensor: "", Severity: "high", Payload: []byte("x")},
		{Signature: "sig", Source: "10.0.0.1", Destination: "10.0.0.2", Sensor: "sensor-1", Severity: "", Payload: []byte("x")},
	}
	for _, input := range inputs {
		if _, err := d.Submit(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete alert %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := d.AlertIDs(); len(ids) != 0 {
		t.Fatalf("alert ids = %v, want none after rejected alerts", ids)
	}
	if stats := d.Stats(); stats.Submitted != 0 || stats.Alerts != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected alerts", stats)
	}
}

func TestSubmitRejectsOversizedPayloadAndBatch(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	oversized := make([]byte, 65)
	if _, err := d.Submit(impl.AlertInput{
		Signature: "sig", Source: "10.0.0.1", Destination: "10.0.0.2", Sensor: "sensor-1", Severity: "high", Payload: oversized,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized payload error = %v, want ErrInvalidInput", err)
	}
	if bytes := d.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized payload", bytes)
	}
	batch := make([]impl.AlertInput, 9)
	for i := range batch {
		batch[i] = impl.AlertInput{
			Signature:   "sig",
			Source:      fmt.Sprintf("10.0.%d.1", i),
			Destination: "10.1.0.2",
			Sensor:      "sensor-1",
			Severity:    "high",
			Payload:     []byte("x"),
		}
	}
	if _, err := d.SubmitBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := d.Stats(); stats.Batches != 0 || stats.Submitted != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	receipt, err := d.Submit(impl.AlertInput{
		Signature: "sig", Source: "10.0.0.1", Destination: "10.0.0.2", Sensor: "sensor-1", Severity: "high", Payload: exact,
	})
	if err != nil {
		t.Fatalf("Submit with exactly the payload limit failed: %v", err)
	}
	if receipt.Bytes != 64 || d.Bytes() != 64 {
		t.Fatalf("receipt/bytes = %d/%d, want 64/64", receipt.Bytes, d.Bytes())
	}
}

func TestUnknownAlertOperationsRejected(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	if _, err := d.Acknowledge(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty acknowledgement error = %v, want ErrInvalidInput", err)
	}
	if _, err := d.Acknowledge("alt-missing"); !errors.Is(err, impl.ErrAlertMissing) {
		t.Fatalf("missing acknowledgement error = %v, want ErrAlertMissing", err)
	}
	if _, err := d.Close(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty close error = %v, want ErrInvalidInput", err)
	}
	if _, err := d.Close("alt-missing"); !errors.Is(err, impl.ErrAlertMissing) {
		t.Fatalf("missing close error = %v, want ErrAlertMissing", err)
	}
	receipt := submitAlert(t, d, "sig-open", "10.0.0.1", "10.0.0.2", "sensor-1", "high", "x")
	if _, err := d.Close(receipt.AlertID); !errors.Is(err, impl.ErrNotAcknowledged) {
		t.Fatalf("close of an open alert error = %v, want ErrNotAcknowledged", err)
	}
	if _, err := d.Acknowledge(receipt.AlertID); err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if _, err := d.Close(receipt.AlertID); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := d.Acknowledge(receipt.AlertID); !errors.Is(err, impl.ErrAlertClosed) {
		t.Fatalf("acknowledgement of a closed alert error = %v, want ErrAlertClosed", err)
	}
	if _, ok := d.SensorBucket("sensor-missing"); ok {
		t.Fatal("unknown sensor bucket is visible")
	}
	if open, acked, closed := d.OpenCount(), d.AcknowledgedCount(), d.ClosedCount(); open != 0 || acked != 0 || closed != 1 {
		t.Fatalf("open/acknowledged/closed = %d/%d/%d, want 0/0/1", open, acked, closed)
	}
}

func TestAlertQuotaStopsExtraAlerts(t *testing.T) {
	cfg := testDedupConfig()
	cfg.MaxAlerts = 3
	d := impl.NewAlertDedup(cfg)
	for i := 0; i < 3; i++ {
		submitAlert(t, d, fmt.Sprintf("sig-%02d", i), fmt.Sprintf("10.0.%d.1", i), "10.9.9.9", "sensor-1", "high", "aa")
	}
	if open := d.OpenCount(); open != 3 {
		t.Fatalf("open count = %d, want 3", open)
	}
	if _, err := d.Submit(impl.AlertInput{
		Signature: "sig-overflow", Source: "10.0.9.1", Destination: "10.9.9.9", Sensor: "sensor-1", Severity: "high", Payload: []byte("aa"),
	}); !errors.Is(err, impl.ErrAlertQuota) {
		t.Fatalf("over-quota alert error = %v, want ErrAlertQuota", err)
	}
	if ids := d.AlertIDs(); len(ids) != 3 {
		t.Fatalf("alert ids = %v, want three entries", ids)
	}
	stats := d.Stats()
	if stats.Alerts != 3 || stats.Created != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three alerts with six bytes", stats)
	}
}

func TestByteBudgetStopsExtraPayloads(t *testing.T) {
	cfg := testDedupConfig()
	cfg.ByteBudget = 100
	d := impl.NewAlertDedup(cfg)
	first := submitAlert(t, d, "sig-a", "10.0.0.1", "10.0.0.2", "sensor-1", "high", strings.Repeat("a", 40))
	if bytes := d.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	submitAlert(t, d, "sig-b", "10.0.0.3", "10.0.0.4", "sensor-1", "medium", strings.Repeat("b", 40))
	if bytes := d.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	if _, err := d.Submit(impl.AlertInput{
		Signature: "sig-c", Source: "10.0.0.5", Destination: "10.0.0.6", Sensor: "sensor-1", Severity: "low", Payload: []byte(strings.Repeat("c", 40)),
	}); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("over-budget alert error = %v, want ErrBudget", err)
	}
	if bytes := d.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if open := d.OpenCount(); open != 2 {
		t.Fatalf("open count = %d, want 2", open)
	}
	repeat := submitAlert(t, d, "sig-a", "10.0.0.1", "10.0.0.2", "sensor-1", "critical", strings.Repeat("z", 40))
	if !repeat.Duplicate || repeat.Hits != 2 || repeat.AlertID != first.AlertID {
		t.Fatalf("repeat receipt = %+v, want a duplicate of the first alert", repeat)
	}
	if bytes := d.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after repeat = %d, want 80", bytes)
	}
	stats := d.Stats()
	if stats.Duplicates != 1 || stats.Alerts != 2 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two alerts, one duplicate and eighty bytes", stats)
	}
}

func TestWindowEvictionStartsNewAlert(t *testing.T) {
	cfg := testDedupConfig()
	cfg.WindowSize = 3
	d := impl.NewAlertDedup(cfg)
	submitAlert(t, d, "sig-a", "10.0.0.1", "10.0.0.2", "sensor-1", "high", "a")
	submitAlert(t, d, "sig-b", "10.0.0.3", "10.0.0.4", "sensor-1", "high", "b")
	submitAlert(t, d, "sig-c", "10.0.0.5", "10.0.0.6", "sensor-1", "high", "c")
	submitAlert(t, d, "sig-d", "10.0.0.7", "10.0.0.8", "sensor-1", "high", "d")
	if _, ok := d.Lookup("sig-a", "10.0.0.1", "10.0.0.2", "sensor-1"); ok {
		t.Fatal("evicted fingerprint is still in the dedup index")
	}
	if _, ok := d.Lookup("sig-b", "10.0.0.3", "10.0.0.4", "sensor-1"); !ok {
		t.Fatal("fingerprint inside the window is missing")
	}
	if evicted := d.Stats().Evicted; evicted != 1 {
		t.Fatalf("evicted = %d, want 1", evicted)
	}
	repeatB := submitAlert(t, d, "sig-b", "10.0.0.3", "10.0.0.4", "sensor-1", "high", "bb")
	if !repeatB.Duplicate || repeatB.Hits != 2 {
		t.Fatalf("repeat inside the window = %+v, want a duplicate with two hits", repeatB)
	}
	again := submitAlert(t, d, "sig-a", "10.0.0.1", "10.0.0.2", "sensor-1", "high", "aa")
	if again.Duplicate {
		t.Fatalf("repeat outside the window folded: %+v", again)
	}
	if _, ok := d.Lookup("sig-c", "10.0.0.5", "10.0.0.6", "sensor-1"); ok {
		t.Fatal("fingerprint displaced by the new alert is still indexed")
	}
	if _, ok := d.Lookup("sig-d", "10.0.0.7", "10.0.0.8", "sensor-1"); !ok {
		t.Fatal("most recent fingerprint is missing")
	}
	stats := d.Stats()
	if stats.Alerts != 5 || stats.Created != 5 || stats.Duplicates != 1 || stats.Evicted != 2 {
		t.Fatalf("stats = %+v, want five alerts, one duplicate and two evictions", stats)
	}
}

func TestSnapshotRoundTripKeepsAlerts(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	first := submitAlert(t, d, "sig-a", "10.0.0.1", "10.0.0.2", "sensor-a", "high", "aaaa")
	second := submitAlert(t, d, "sig-b", "10.0.0.3", "10.0.0.4", "sensor-a", "medium", "bb")
	if _, err := d.Acknowledge(second.AlertID); err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	mark, err := d.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	if mark.Generation != 2 || mark.Alerts != 2 || mark.Sensors != 1 || mark.Bytes != 6 {
		t.Fatalf("checkpoint = %+v, want generation 2 with two alerts and six bytes", mark)
	}
	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewAlertDedup(testDedupConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.AlertIDs(); len(ids) != 0 {
		t.Fatalf("alert ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewAlertDedup(testDedupConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxAlerts != 16 || cfg.WindowSize != 8 || cfg.ByteBudget != 4096 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if open, acked := next.OpenCount(), next.AcknowledgedCount(); open != 1 || acked != 1 {
		t.Fatalf("open/acknowledged after restore = %d/%d, want 1/1", open, acked)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after restore = %d, want 6", bytes)
	}
	restored, ok := next.Lookup("sig-a", "10.0.0.1", "10.0.0.2", "sensor-a")
	if !ok || restored.ID != first.AlertID || restored.Hits != 1 {
		t.Fatalf("restored lookup = %+v/%v, want the open alert", restored, ok)
	}
	if _, err := next.Acknowledge(first.AlertID); err != nil {
		t.Fatalf("Acknowledge after restore failed: %v", err)
	}
	repeat := submitAlert(t, next, "sig-b", "10.0.0.3", "10.0.0.4", "sensor-a", "low", "zz")
	if !repeat.Duplicate || repeat.AlertID != second.AlertID || repeat.Hits != 2 {
		t.Fatalf("repeat after restore = %+v, want the restored alert with two hits", repeat)
	}
	if bytes := next.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes after resume = %d, want 6", bytes)
	}
	watermark, ok := next.Watermark()
	if !ok || watermark.Generation != 2 || watermark.Alerts != 2 || watermark.Bytes != 6 {
		t.Fatalf("watermark after restore = %+v/%v, want the checkpoint marker", watermark, ok)
	}
}

func TestConcurrentSubmitDistinctSignatures(t *testing.T) {
	d := impl.NewAlertDedup(testDedupConfig())
	const workers = 8
	receipts := make([]impl.Receipt, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			receipts[idx], errs[idx] = d.Submit(impl.AlertInput{
				Signature:   fmt.Sprintf("sig-concurrent-%02d", idx),
				Source:      fmt.Sprintf("10.20.0.%d", idx),
				Destination: "10.30.0.1",
				Sensor:      "sensor-concurrent",
				Severity:    "high",
				Payload:     []byte("probe"),
			})
		}(i)
	}
	wg.Wait()
	seen := make(map[string]struct{}, workers)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent submission %d failed: %v", i, err)
		}
		if receipts[i].Duplicate {
			t.Fatalf("receipt %d folded a distinct signature: %+v", i, receipts[i])
		}
		if receipts[i].Status != impl.StatusOpen || receipts[i].Hits != 1 || receipts[i].Bytes != 5 {
			t.Fatalf("receipt %d = %+v, want an open five-byte alert", i, receipts[i])
		}
		seen[receipts[i].AlertID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("distinct alerts = %d, want %d", len(seen), workers)
	}
	if open := d.OpenCount(); open != workers {
		t.Fatalf("open count = %d, want %d", open, workers)
	}
	bucket, ok := d.SensorBucket("sensor-concurrent")
	if !ok || bucket.Alerts != workers || bucket.Open != workers || bucket.Bytes != 5*workers {
		t.Fatalf("sensor bucket = %+v/%v, want %d open alerts with %d bytes", bucket, ok, workers, 5*workers)
	}
	stats := d.Stats()
	if stats.Submitted != workers || stats.Created != workers || stats.Duplicates != 0 || stats.Alerts != workers {
		t.Fatalf("stats = %+v, want %d independently created alerts", stats, workers)
	}
}
