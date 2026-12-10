package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-dns-cookie-rotation"
)

func testCookieConfig() impl.CookieConfig {
	return impl.CookieConfig{KeyEpochs: 3, ClientCap: 8, OverlapRounds: 2}
}

func newCookieGate(t *testing.T) *impl.CookieGate {
	t.Helper()
	return impl.NewCookieGate(testCookieConfig())
}

func mintCookie(t *testing.T, gate *impl.CookieGate, source string) impl.CookieReceipt {
	t.Helper()
	receipt, err := gate.Mint(source)
	if err != nil {
		t.Fatalf("Mint(%s): %v", source, err)
	}
	return receipt
}

func validateCookie(t *testing.T, gate *impl.CookieGate, source, cookie string, epoch uint64) impl.CookieVerdict {
	t.Helper()
	verdict, err := gate.Validate(source, cookie, epoch)
	if err != nil {
		t.Fatalf("Validate(%s, %s, %d): %v", source, cookie, epoch, err)
	}
	return verdict
}

func TestForgetBatchDropsListedSources(t *testing.T) {
	gate := newCookieGate(t)
	mintCookie(t, gate, "192.0.2.10")
	kept := mintCookie(t, gate, "192.0.2.11")
	mintCookie(t, gate, "192.0.2.12")
	dropped, err := gate.ForgetBatch([]string{"192.0.2.10", "192.0.2.12", "192.0.2.99"})
	if err != nil {
		t.Fatalf("ForgetBatch: %v", err)
	}
	if dropped != 2 {
		t.Fatalf("ForgetBatch dropped %d sources, want 2", dropped)
	}
	clients := gate.Clients()
	if len(clients) != 1 || clients[0] != "192.0.2.11" {
		t.Fatalf("Clients() = %+v, want the single untouched source", clients)
	}
	if verdict := validateCookie(t, gate, "192.0.2.11", kept.Cookie, kept.Epoch); !verdict.Accepted {
		t.Fatalf("Validate of the untouched source = %+v, want an acceptance", verdict)
	}
	if got := gate.ClientCount(); got != 1 {
		t.Fatalf("ClientCount() = %d, want 1", got)
	}
	if _, err := gate.ForgetBatch(nil); err != nil {
		t.Fatalf("empty ForgetBatch: %v", err)
	}
}

func TestNewCookieGateStartsEmpty(t *testing.T) {
	cfg := testCookieConfig()
	gate := impl.NewCookieGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want a fresh gate at epoch 1", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want no tracked sources", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty client table", got)
	}
	if got := gate.Clients(); len(got) != 0 {
		t.Fatalf("Clients() = %+v, want no sources", got)
	}
	if _, ok := gate.Client("192.0.2.10"); ok {
		t.Fatal("Client reported a source that was never seen")
	}
	stats := gate.Stats()
	if stats.Clients != 0 || stats.Mints != 0 || stats.Accepted != 0 || stats.Epoch != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at epoch 1 and generation 1", stats)
	}
	receipt := mintCookie(t, gate, "192.0.2.10")
	if receipt.Source != "192.0.2.10" || receipt.Epoch != 1 || receipt.Serial != 1 || len(receipt.Cookie) == 0 {
		t.Fatalf("Mint = %+v, want the first cookie of the source at epoch 1", receipt)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	gate := newCookieGate(t)
	wider := testCookieConfig()
	wider.KeyEpochs = 4
	wider.ClientCap = 12
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	receipt := mintCookie(t, gate, "192.0.2.10")
	if receipt.Epoch != 1 {
		t.Fatalf("Mint after configuration = %+v, want epoch 1", receipt)
	}
	stats := gate.Stats()
	if stats.Generation != 2 || stats.Epoch != 1 || stats.Clients != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 and one source", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testCookieConfig()
	gate := impl.NewCookieGate(cfg)
	cases := []struct {
		name string
		cfg  impl.CookieConfig
	}{
		{"zero key epochs", impl.CookieConfig{KeyEpochs: 0, ClientCap: 4, OverlapRounds: 0}},
		{"negative key epochs", impl.CookieConfig{KeyEpochs: -1, ClientCap: 4, OverlapRounds: 0}},
		{"zero client cap", impl.CookieConfig{KeyEpochs: 3, ClientCap: 0, OverlapRounds: 1}},
		{"negative overlap", impl.CookieConfig{KeyEpochs: 3, ClientCap: 4, OverlapRounds: -2}},
		{"overlap exceeds retention", impl.CookieConfig{KeyEpochs: 2, ClientCap: 4, OverlapRounds: 4}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestMintAndValidateFreshCookie(t *testing.T) {
	gate := newCookieGate(t)
	first := mintCookie(t, gate, "192.0.2.10")
	if first.Epoch != 1 || first.Serial != 1 || len(first.Cookie) == 0 {
		t.Fatalf("Mint = %+v, want the first cookie at epoch 1", first)
	}
	verdict := validateCookie(t, gate, "192.0.2.10", first.Cookie, first.Epoch)
	if !verdict.Accepted || verdict.Reason != impl.CookieAccepted {
		t.Fatalf("Validate = %+v, want an accepted verdict", verdict)
	}
	if verdict.Source != "192.0.2.10" || verdict.Epoch != 1 || verdict.Current != 1 {
		t.Fatalf("Validate = %+v, want the source at epoch 1 of 1", verdict)
	}
	client, ok := gate.Client("192.0.2.10")
	if !ok || !client.Present || client.Epoch != 1 || client.Serial != 1 || client.Issued != 1 || client.Accepted != 1 {
		t.Fatalf("Client = %+v/%v, want the source with one issued and one accepted cookie", client, ok)
	}
	stats := gate.Stats()
	if stats.Clients != 1 || stats.Mints != 1 || stats.Accepted != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one source, one mint and one acceptance", stats)
	}
}

func TestRotateSecretKeepsOverlapCookie(t *testing.T) {
	gate := newCookieGate(t)
	old := mintCookie(t, gate, "192.0.2.10")
	rotation, err := gate.RotateSecret()
	if err != nil {
		t.Fatalf("RotateSecret: %v", err)
	}
	if rotation.Previous != 1 || rotation.Current != 2 || rotation.Generation != 2 {
		t.Fatalf("RotateSecret = %+v, want epoch 1 to 2 at generation 2", rotation)
	}
	if rotation.Retained < 2 || rotation.Retained > testCookieConfig().KeyEpochs {
		t.Fatalf("RotateSecret retained %d epochs, want between 2 and %d", rotation.Retained, testCookieConfig().KeyEpochs)
	}
	current := mintCookie(t, gate, "192.0.2.10")
	if current.Epoch != 2 || current.Serial != 2 {
		t.Fatalf("Mint after rotation = %+v, want the second cookie at epoch 2", current)
	}
	fresh := validateCookie(t, gate, "192.0.2.10", current.Cookie, current.Epoch)
	if !fresh.Accepted || fresh.Current != 2 {
		t.Fatalf("Validate of the current cookie = %+v, want an acceptance at epoch 2", fresh)
	}
	kept := validateCookie(t, gate, "192.0.2.10", old.Cookie, old.Epoch)
	if !kept.Accepted || kept.Reason != impl.CookieAccepted {
		t.Fatalf("Validate of the previous cookie = %+v, want the overlap to keep it", kept)
	}
	stats := gate.Stats()
	if stats.Rotations != 1 || stats.Clients != 1 || stats.Mints != 2 || stats.Accepted != 2 {
		t.Fatalf("Stats() = %+v, want one rotation and two acceptances", stats)
	}
}

func TestRefreshIssuesCurrentCookie(t *testing.T) {
	gate := newCookieGate(t)
	first := mintCookie(t, gate, "192.0.2.10")
	second, err := gate.Refresh("192.0.2.10", first.Epoch)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if second.Epoch != 1 || second.Serial != 2 || second.Cookie == first.Cookie {
		t.Fatalf("Refresh = %+v, want a fresh value at the same epoch", second)
	}
	verdict := validateCookie(t, gate, "192.0.2.10", second.Cookie, second.Epoch)
	if !verdict.Accepted || verdict.Current != 1 {
		t.Fatalf("Validate after refresh = %+v, want the refreshed cookie accepted", verdict)
	}
	if _, err := gate.Refresh("192.0.2.11", 1); !errors.Is(err, impl.ErrClientUnknown) {
		t.Fatalf("Refresh of an untracked source = %v, want ErrClientUnknown", err)
	}
	if _, err := gate.Refresh("192.0.2.10", 9); !errors.Is(err, impl.ErrEpochMismatch) {
		t.Fatalf("Refresh at a foreign epoch = %v, want ErrEpochMismatch", err)
	}
}

func TestForgetRemovesTrackedSource(t *testing.T) {
	gate := newCookieGate(t)
	mintCookie(t, gate, "192.0.2.10")
	kept := mintCookie(t, gate, "192.0.2.11")
	removed, err := gate.Forget("192.0.2.10")
	if err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if !removed {
		t.Fatal("Forget reported that a tracked source was absent")
	}
	if got := gate.ClientCount(); got != 1 {
		t.Fatalf("ClientCount() = %d, want one remaining source", got)
	}
	if _, ok := gate.Client("192.0.2.10"); ok {
		t.Fatal("Client still reports the forgotten source")
	}
	again, err := gate.Forget("192.0.2.10")
	if err != nil {
		t.Fatalf("repeated Forget: %v", err)
	}
	if again {
		t.Fatal("repeated Forget reported a removal")
	}
	if verdict := validateCookie(t, gate, "192.0.2.11", kept.Cookie, kept.Epoch); !verdict.Accepted {
		t.Fatalf("Validate of the untouched source = %+v, want an acceptance", verdict)
	}
	if got := gate.Clients(); len(got) != 1 || got[0] != "192.0.2.11" {
		t.Fatalf("Clients() = %+v, want the remaining source", got)
	}
}

func TestMintRejectsEmptySource(t *testing.T) {
	gate := newCookieGate(t)
	if _, err := gate.Mint(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Mint(\"\") = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.MintBatch([]string{"192.0.2.10", ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("MintBatch with an empty source = %v, want ErrInvalidArgument", err)
	}
	if got := gate.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want no partial registrations", got)
	}
	stats := gate.Stats()
	if stats.Rejected != 2 || stats.Mints != 0 || stats.Clients != 0 {
		t.Fatalf("Stats() = %+v, want two rejections and no registrations", stats)
	}
}

func TestValidateRejectsUnknownCookieAndForeignEpoch(t *testing.T) {
	gate := newCookieGate(t)
	receipt := mintCookie(t, gate, "192.0.2.10")
	if _, err := gate.Validate("192.0.2.11", receipt.Cookie, 1); !errors.Is(err, impl.ErrCookieUnknown) {
		t.Fatalf("Validate for a foreign source = %v, want ErrCookieUnknown", err)
	}
	if _, err := gate.Validate("192.0.2.10", "cookie-unknown", 1); !errors.Is(err, impl.ErrCookieUnknown) {
		t.Fatalf("Validate of an unknown value = %v, want ErrCookieUnknown", err)
	}
	if _, err := gate.Validate("192.0.2.10", receipt.Cookie, 7); !errors.Is(err, impl.ErrEpochMismatch) {
		t.Fatalf("Validate at a foreign epoch = %v, want ErrEpochMismatch", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Unknown != 2 || stats.Accepted != 0 {
		t.Fatalf("Stats() = %+v, want three rejections and two unknown values", stats)
	}
	if verdict := validateCookie(t, gate, "192.0.2.10", receipt.Cookie, 1); !verdict.Accepted {
		t.Fatalf("Validate of the untouched cookie = %+v, want an acceptance", verdict)
	}
}

func TestEpochOrderAndBatchValidation(t *testing.T) {
	gate := newCookieGate(t)
	if _, err := gate.AdvanceEpoch(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceEpoch(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AdvanceEpoch(-2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceEpoch(-2) = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Epoch(); got != 1 {
		t.Fatalf("Epoch() = %d, want the rejected steps to leave epoch 1", got)
	}
	rotation, err := gate.AdvanceEpoch(2)
	if err != nil {
		t.Fatalf("AdvanceEpoch(2): %v", err)
	}
	if rotation.Previous != 1 || rotation.Current != 3 || rotation.Generation != 2 {
		t.Fatalf("AdvanceEpoch(2) = %+v, want epoch 1 to 3 at generation 2", rotation)
	}
	if _, err := gate.Purge(2); !errors.Is(err, impl.ErrEpochOrder) {
		t.Fatalf("Purge behind the current epoch = %v, want ErrEpochOrder", err)
	}
	receipts, err := gate.MintBatch([]string{"192.0.2.1", "192.0.2.2", "192.0.2.3"})
	if err != nil {
		t.Fatalf("MintBatch: %v", err)
	}
	if len(receipts) != 3 {
		t.Fatalf("MintBatch returned %d receipts, want 3", len(receipts))
	}
	queries := make([]impl.CookieQuery, 0, len(receipts))
	for _, receipt := range receipts {
		if receipt.Epoch != 3 {
			t.Fatalf("MintBatch receipt = %+v, want epoch 3", receipt)
		}
		queries = append(queries, impl.CookieQuery{Source: receipt.Source, Cookie: receipt.Cookie, Epoch: receipt.Epoch})
	}
	verdicts, err := gate.ValidateBatch(queries)
	if err != nil {
		t.Fatalf("ValidateBatch: %v", err)
	}
	if len(verdicts) != 3 {
		t.Fatalf("ValidateBatch returned %d verdicts, want 3", len(verdicts))
	}
	for i, verdict := range verdicts {
		if !verdict.Accepted || verdict.Epoch != 3 {
			t.Fatalf("ValidateBatch verdict %d = %+v, want an acceptance at epoch 3", i, verdict)
		}
	}
	stats := gate.Stats()
	if stats.Mints != 3 || stats.Accepted != 3 || stats.Rotations != 1 {
		t.Fatalf("Stats() = %+v, want three mints, three acceptances and one rotation", stats)
	}
}

func TestClientCapacityRejectsOverflow(t *testing.T) {
	cfg := testCookieConfig()
	cfg.ClientCap = 3
	gate := impl.NewCookieGate(cfg)
	first := mintCookie(t, gate, "192.0.2.10")
	mintCookie(t, gate, "192.0.2.11")
	mintCookie(t, gate, "192.0.2.12")
	if got := gate.ClientCount(); got != 3 {
		t.Fatalf("ClientCount() = %d, want 3", got)
	}
	if _, err := gate.Mint("192.0.2.13"); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("Mint beyond the client capacity = %v, want ErrClientLimit", err)
	}
	if got := gate.ClientCount(); got != 3 {
		t.Fatalf("ClientCount() after the rejected mint = %d, want 3", got)
	}
	if verdict := validateCookie(t, gate, "192.0.2.10", first.Cookie, first.Epoch); !verdict.Accepted {
		t.Fatalf("Validate of the first source = %+v, want the rejection to leave it untouched", verdict)
	}
	stats := gate.Stats()
	if stats.Rejected != 1 || stats.Clients != 3 || stats.Mints != 3 {
		t.Fatalf("Stats() = %+v, want three mints, three sources and one rejection", stats)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testCookieConfig()
	cfg.ClientCap = 4
	cfg.KeyEpochs = 4
	cfg.OverlapRounds = 1
	gate := impl.NewCookieGate(cfg)
	for i := 0; i < 4; i++ {
		mintCookie(t, gate, fmt.Sprintf("192.0.2.%d", 20+i))
	}
	for i := 0; i < 6; i++ {
		if _, err := gate.RotateSecret(); err != nil {
			t.Fatalf("RotateSecret round %d: %v", i, err)
		}
	}
	report, err := gate.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.ClientCap {
		t.Fatalf("Evict examined %d sources, want between 1 and %d", report.Examined, cfg.ClientCap)
	}
	if report.Evicted != report.Examined {
		t.Fatalf("Evict = %+v, want every examined source to be stale", report)
	}
	if report.BudgetLeft != cfg.ClientCap-report.Examined {
		t.Fatalf("Evict budget left = %d, want %d", report.BudgetLeft, cfg.ClientCap-report.Examined)
	}
	if report.Generation < 2 {
		t.Fatalf("Evict generation = %d, want an advanced generation after a changing pass", report.Generation)
	}
	if got := gate.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want every stale source evicted", got)
	}
	stats := gate.Stats()
	if stats.Evictions != int64(report.Evicted) || stats.Clients != 0 {
		t.Fatalf("Stats() = %+v, want %d evictions and no sources", stats, report.Evicted)
	}
}

func TestSnapshotRoundTripKeepsEpochAndClients(t *testing.T) {
	cfg := testCookieConfig()
	cfg.KeyEpochs = 2
	cfg.OverlapRounds = 1
	gate := impl.NewCookieGate(cfg)
	first := mintCookie(t, gate, "192.0.2.10")
	second := mintCookie(t, gate, "192.0.2.11")
	validateCookie(t, gate, "192.0.2.10", first.Cookie, first.Epoch)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewCookieGate(impl.CookieConfig{KeyEpochs: 1, ClientCap: 1, OverlapRounds: 0})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Epoch(); got != 1 {
		t.Fatalf("Epoch() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() after restore = %d, want 2", got)
	}
	if verdict := validateCookie(t, fresh, "192.0.2.10", first.Cookie, 1); !verdict.Accepted {
		t.Fatalf("Validate of the first cookie after restore = %+v, want an acceptance", verdict)
	}
	if verdict := validateCookie(t, fresh, "192.0.2.11", second.Cookie, 1); !verdict.Accepted {
		t.Fatalf("Validate of the second cookie after restore = %+v, want an acceptance", verdict)
	}
	refreshed, err := fresh.Refresh("192.0.2.10", 1)
	if err != nil {
		t.Fatalf("Refresh after restore: %v", err)
	}
	if refreshed.Serial != 2 {
		t.Fatalf("Refresh after restore = %+v, want the second serial of the source", refreshed)
	}
	stats := fresh.Stats()
	if stats.Clients != 2 || stats.Mints != 2 || stats.Accepted != 3 {
		t.Fatalf("Stats() after restore = %+v, want two sources, two mints and three acceptances", stats)
	}
}

func TestParallelMintsForSeparateSources(t *testing.T) {
	cfg := testCookieConfig()
	cfg.ClientCap = 16
	gate := impl.NewCookieGate(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			source := fmt.Sprintf("198.51.100.%d", 10+index)
			receipt, err := gate.Mint(source)
			if err != nil {
				failures <- fmt.Errorf("Mint(%s): %w", source, err)
				return
			}
			verdict, err := gate.Validate(source, receipt.Cookie, receipt.Epoch)
			if err != nil {
				failures <- fmt.Errorf("Validate(%s): %w", source, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("Validate(%s) = %+v, want an acceptance", source, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel source: %v", err)
	}
	if got := gate.ClientCount(); got != 6 {
		t.Fatalf("ClientCount() = %d, want six independent sources", got)
	}
	stats := gate.Stats()
	if stats.Clients != 6 || stats.Mints != 6 || stats.Accepted != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six sources with one acceptance each", stats)
	}
}
