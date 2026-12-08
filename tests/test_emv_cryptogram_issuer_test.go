package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-10"
)

func newEmv(cfg impl.EmvConfig) *impl.EmvCryptogramIssuer {
	return impl.NewEmvCryptogramIssuer(cfg)
}

func emvProfile(cardID, masterKey, generation, currency string, offlineLimit int64) impl.CardProfile {
	return impl.CardProfile{
		CardID:        cardID,
		MasterKey:     masterKey,
		KeyGeneration: generation,
		Currency:      currency,
		OfflineLimit:  offlineLimit,
	}
}

func mustRegisterCard(t *testing.T, i *impl.EmvCryptogramIssuer, profile impl.CardProfile) {
	t.Helper()
	if err := i.RegisterCard(profile); err != nil {
		t.Fatalf("RegisterCard(%q) failed: %v", profile.CardID, err)
	}
}

func mustTickEmv(t *testing.T, i *impl.EmvCryptogramIssuer, tick int64) {
	t.Helper()
	if err := i.SetTick(tick); err != nil {
		t.Fatalf("SetTick(%d) failed: %v", tick, err)
	}
}

func buildRequest(t *testing.T, i *impl.EmvCryptogramIssuer, cardID, generation, masterKey, currency string, atc int64, unpredictableNumber string, amount int64) impl.CryptogramRequest {
	t.Helper()
	key := i.DeriveApplicationKey(masterKey, cardID, generation)
	if key == "" {
		t.Fatalf("DeriveApplicationKey returned an empty key")
	}
	req := impl.CryptogramRequest{
		CardID:               cardID,
		KeyGeneration:        generation,
		ATC:                  atc,
		UnpredictableNumber:  unpredictableNumber,
		Amount:               amount,
		Currency:             currency,
		TerminalCapabilities: "9F33",
		TerminalData:         "9F34",
	}
	req.Cryptogram = i.CryptogramDigest(key, atc, unpredictableNumber, amount, currency, req.TerminalCapabilities, req.TerminalData)
	if req.Cryptogram == "" {
		t.Fatalf("CryptogramDigest returned an empty cryptogram")
	}
	return req
}

func TestSetTickMovesForwardOnly(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 100})
	mustTickEmv(t, i, 10)
	if i.Tick() != 10 {
		t.Fatalf("Tick() = %d, want 10", i.Tick())
	}
	if err := i.SetTick(9); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("backward SetTick error = %v, want ErrInvalidRequest", err)
	}
	if i.Tick() != 10 {
		t.Fatalf("Tick() after backward move = %d, want 10", i.Tick())
	}
}

func TestRegisterCardValidatesAndRejectsDuplicates(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 100})
	if err := i.RegisterCard(impl.CardProfile{MasterKey: "mk", KeyGeneration: "g1", Currency: "EUR"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank card id error = %v, want ErrInvalidRequest", err)
	}
	if err := i.RegisterCard(impl.CardProfile{CardID: "c1", KeyGeneration: "g1", Currency: "EUR"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank master key error = %v, want ErrInvalidRequest", err)
	}
	if err := i.RegisterCard(impl.CardProfile{CardID: "c1", MasterKey: "mk", KeyGeneration: "g1"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank currency error = %v, want ErrInvalidRequest", err)
	}
	negative := emvProfile("c1", "mk", "g1", "EUR", -1)
	if err := i.RegisterCard(negative); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative offline limit error = %v, want ErrInvalidRequest", err)
	}
	profile := emvProfile("c1", "mk1", "g1", "EUR", 100)
	mustRegisterCard(t, i, profile)
	if err := i.RegisterCard(profile); !errors.Is(err, impl.ErrCardExists) {
		t.Fatalf("duplicate card error = %v, want ErrCardExists", err)
	}
	if _, err := i.Card("ghost"); !errors.Is(err, impl.ErrCardNotFound) {
		t.Fatalf("unknown card error = %v, want ErrCardNotFound", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.KeyGeneration != "g1" || record.AtcHighWater != 0 || record.DailyOnline != 0 || record.OfflineSpent != 0 || record.CloneSuspected {
		t.Fatalf("card record = %+v, want a fresh record on g1", record)
	}
}

func TestAuthorizeHappyPath(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	mustTickEmv(t, i, 10)
	req := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "12345678", 1000)
	resp, err := i.Authorize(req)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if !resp.Approved || resp.ATC != 1 || resp.ResponseCryptogram == "" {
		t.Fatalf("response = %+v, want an approved transaction at ATC 1", resp)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 1 || record.DailyOnline != 1 {
		t.Fatalf("card record = %+v, want high water 1 and one online attempt", record)
	}
	if stats := i.Stats(); stats.Approved != 1 || stats.Declined != 0 || stats.Cards != 1 {
		t.Fatalf("stats = %+v, want one approval", stats)
	}
}

func TestWrongCryptogramIsRejected(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	req := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "12345678", 1000)
	req.Cryptogram = "deadbeef"
	if _, err := i.Authorize(req); !errors.Is(err, impl.ErrCryptogramMismatch) {
		t.Fatalf("wrong cryptogram error = %v, want ErrCryptogramMismatch", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 0 || record.DailyOnline != 0 {
		t.Fatalf("card record = %+v, want the watermark unchanged", record)
	}
	if stats := i.Stats(); stats.Approved != 0 || stats.Declined != 1 {
		t.Fatalf("stats = %+v, want one decline", stats)
	}
}

func TestAtcReplayIsRejected(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	first := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(first); err != nil {
		t.Fatalf("first Authorize failed: %v", err)
	}
	replay := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "22222222", 2000)
	if _, err := i.Authorize(replay); !errors.Is(err, impl.ErrAtcReplay) {
		t.Fatalf("replayed ATC error = %v, want ErrAtcReplay", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 1 {
		t.Fatalf("high water = %d, want 1", record.AtcHighWater)
	}
	if stats := i.Stats(); stats.Approved != 1 || stats.Declined != 1 {
		t.Fatalf("stats = %+v, want one approval and one decline", stats)
	}
}

func TestAtcJumpMarksCloneSuspected(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	first := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(first); err != nil {
		t.Fatalf("first Authorize failed: %v", err)
	}
	jump := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 8, "22222222", 2000)
	if _, err := i.Authorize(jump); !errors.Is(err, impl.ErrAtcJump) {
		t.Fatalf("ATC jump error = %v, want ErrAtcJump", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if !record.CloneSuspected || record.AtcHighWater != 1 {
		t.Fatalf("card record = %+v, want a clone suspicion and high water 1", record)
	}
	if stats := i.Stats(); stats.CloneSuspected != 1 {
		t.Fatalf("clone suspected count = %d, want 1", stats.CloneSuspected)
	}
	next := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 2, "33333333", 3000)
	if _, err := i.Authorize(next); err != nil {
		t.Fatalf("Authorize within the window failed: %v", err)
	}
}

func TestCurrencyMismatchIsRejected(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	req := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "12345678", 1000)
	req.Currency = "USD"
	if _, err := i.Authorize(req); !errors.Is(err, impl.ErrCurrencyMismatch) {
		t.Fatalf("currency mismatch error = %v, want ErrCurrencyMismatch", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 0 {
		t.Fatalf("high water = %d, want 0", record.AtcHighWater)
	}
}

func TestRotateKeyRetiresOldGeneration(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	mustTickEmv(t, i, 10)
	if err := i.RotateKey("c1", "g2", "mk2"); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.KeyGeneration != "g2" {
		t.Fatalf("current generation = %q, want g2", record.KeyGeneration)
	}
	old := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(old); !errors.Is(err, impl.ErrKeyGenerationRetired) {
		t.Fatalf("old generation error = %v, want ErrKeyGenerationRetired", err)
	}
	fresh := buildRequest(t, i, "c1", "g2", "mk2", "EUR", 1, "22222222", 2000)
	if _, err := i.Authorize(fresh); err != nil {
		t.Fatalf("new generation Authorize failed: %v", err)
	}
	if err := i.RotateKey("c1", "g2", "mk3"); !errors.Is(err, impl.ErrKeyGenerationOrder) {
		t.Fatalf("repeated generation error = %v, want ErrKeyGenerationOrder", err)
	}
	if stats := i.Stats(); stats.Rotations != 1 {
		t.Fatalf("rotations = %d, want 1", stats.Rotations)
	}
}

func TestKeyGenerationExpiry(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 50})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	mustTickEmv(t, i, 60)
	expired := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(expired); !errors.Is(err, impl.ErrKeyGenerationExpired) {
		t.Fatalf("expired generation error = %v, want ErrKeyGenerationExpired", err)
	}
	if err := i.RotateKey("c1", "g2", "mk2"); err != nil {
		t.Fatalf("RotateKey after expiry failed: %v", err)
	}
	fresh := buildRequest(t, i, "c1", "g2", "mk2", "EUR", 1, "22222222", 2000)
	if _, err := i.Authorize(fresh); err != nil {
		t.Fatalf("new generation Authorize failed: %v", err)
	}
	unknown := buildRequest(t, i, "c1", "g9", "mk9", "EUR", 2, "33333333", 3000)
	if _, err := i.Authorize(unknown); !errors.Is(err, impl.ErrKeyGenerationUnknown) {
		t.Fatalf("unknown generation error = %v, want ErrKeyGenerationUnknown", err)
	}
}

func TestVerifyResponseBindsCardGenerationAndAtc(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	first := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "12345678", 1000)
	resp, err := i.Authorize(first)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if err := i.VerifyResponse(first, resp); err != nil {
		t.Fatalf("VerifyResponse failed: %v", err)
	}
	tampered := resp
	tampered.ResponseCryptogram = "tampered"
	if err := i.VerifyResponse(first, tampered); !errors.Is(err, impl.ErrResponseMismatch) {
		t.Fatalf("tampered response error = %v, want ErrResponseMismatch", err)
	}
	wrongAtc := resp
	wrongAtc.ATC = 2
	if err := i.VerifyResponse(first, wrongAtc); !errors.Is(err, impl.ErrResponseMismatch) {
		t.Fatalf("wrong ATC response error = %v, want ErrResponseMismatch", err)
	}
	second := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 2, "87654321", 2000)
	otherResp, err := i.Authorize(second)
	if err != nil {
		t.Fatalf("second Authorize failed: %v", err)
	}
	if err := i.VerifyResponse(first, otherResp); !errors.Is(err, impl.ErrResponseMismatch) {
		t.Fatalf("response from another transaction error = %v, want ErrResponseMismatch", err)
	}
}

func TestDailyOnlineBudgetAndReset(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 2, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	for atc := int64(1); atc <= 2; atc++ {
		req := buildRequest(t, i, "c1", "g1", "mk1", "EUR", atc, "un-"+string(rune('0'+atc)), 1000)
		if _, err := i.Authorize(req); err != nil {
			t.Fatalf("Authorize at ATC %d failed: %v", atc, err)
		}
	}
	third := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 3, "un-3", 1000)
	if _, err := i.Authorize(third); !errors.Is(err, impl.ErrOnlineBudgetExceeded) {
		t.Fatalf("daily budget error = %v, want ErrOnlineBudgetExceeded", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 2 {
		t.Fatalf("high water after budget error = %d, want 2", record.AtcHighWater)
	}
	if err := i.ResetDaily("c1"); err != nil {
		t.Fatalf("ResetDaily failed: %v", err)
	}
	if _, err := i.Authorize(third); err != nil {
		t.Fatalf("Authorize after ResetDaily failed: %v", err)
	}
}

func TestOfflineVerdictAndRecord(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	allowed, err := i.OfflineVerdict("c1", 60)
	if err != nil || !allowed {
		t.Fatalf("OfflineVerdict(60) = %v/%v, want true", allowed, err)
	}
	if err := i.RecordOffline("c1", 60); err != nil {
		t.Fatalf("RecordOffline(60) failed: %v", err)
	}
	allowed, err = i.OfflineVerdict("c1", 50)
	if err != nil || allowed {
		t.Fatalf("OfflineVerdict(50) = %v/%v, want false", allowed, err)
	}
	if err := i.RecordOffline("c1", 50); !errors.Is(err, impl.ErrOfflineLimitExceeded) {
		t.Fatalf("offline over limit error = %v, want ErrOfflineLimitExceeded", err)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.OfflineSpent != 60 {
		t.Fatalf("offline spent = %d, want 60", record.OfflineSpent)
	}
	if err := i.RecordOffline("c1", 40); err != nil {
		t.Fatalf("RecordOffline(40) failed: %v", err)
	}
	if record, err = i.Card("c1"); err != nil || record.OfflineSpent != 100 {
		t.Fatalf("card after filling the limit = %+v/%v, want 100 spent", record, err)
	}
	if _, err := i.OfflineVerdict("ghost", 1); !errors.Is(err, impl.ErrCardNotFound) {
		t.Fatalf("unknown card offline error = %v, want ErrCardNotFound", err)
	}
}

func TestConcurrentSameAtcHasSingleApproval(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 100, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	const workers = 20
	requests := make([]impl.CryptogramRequest, workers)
	for worker := 0; worker < workers; worker++ {
		requests[worker] = buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "un-"+string(rune('A'+worker)), 1000)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	approved := 0
	replayed := 0
	unexpected := 0
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(req impl.CryptogramRequest) {
			defer wg.Done()
			_, err := i.Authorize(req)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				approved++
			case errors.Is(err, impl.ErrAtcReplay):
				replayed++
			default:
				unexpected++
			}
		}(requests[worker])
	}
	wg.Wait()
	if unexpected != 0 {
		t.Fatalf("unexpected concurrent errors = %d", unexpected)
	}
	if approved != 1 || replayed != workers-1 {
		t.Fatalf("approved/replayed = %d/%d, want 1/%d", approved, replayed, workers-1)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.AtcHighWater != 1 {
		t.Fatalf("high water = %d, want 1", record.AtcHighWater)
	}
}

func TestStatsAndCardAccessors(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	mustRegisterCard(t, i, emvProfile("c2", "mk2", "g1", "USD", 50))
	first := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(first); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if err := i.RotateKey("c1", "g2", "mk1b"); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	second := buildRequest(t, i, "c2", "g1", "mk2", "USD", 1, "22222222", 2000)
	if _, err := i.Authorize(second); err != nil {
		t.Fatalf("second Authorize failed: %v", err)
	}
	stats := i.Stats()
	if stats.Cards != 2 || stats.Approved != 2 || stats.Declined != 0 || stats.Rotations != 1 || stats.CloneSuspected != 0 {
		t.Fatalf("stats = %+v, want two cards, two approvals and one rotation", stats)
	}
	record, err := i.Card("c1")
	if err != nil {
		t.Fatalf("Card(c1) failed: %v", err)
	}
	if record.KeyGeneration != "g2" || record.AtcHighWater != 1 || record.DailyOnline != 1 {
		t.Fatalf("card record = %+v, want the rotated card with high water 1", record)
	}
	if err := i.ResetDaily("c1"); err != nil {
		t.Fatalf("ResetDaily failed: %v", err)
	}
	if record, err = i.Card("c1"); err != nil || record.DailyOnline != 0 {
		t.Fatalf("card after daily reset = %+v/%v, want zero daily online", record, err)
	}
}

func TestSnapshotRestorePreservesIssuerState(t *testing.T) {
	i := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	mustRegisterCard(t, i, emvProfile("c1", "mk1", "g1", "EUR", 100))
	first := buildRequest(t, i, "c1", "g1", "mk1", "EUR", 1, "11111111", 1000)
	if _, err := i.Authorize(first); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	data, err := i.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newEmv(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 10, KeyGenerationTTL: 1000})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	record, err := restored.Card("c1")
	if err != nil {
		t.Fatalf("restored Card failed: %v", err)
	}
	if record.AtcHighWater != 1 || record.DailyOnline != 1 {
		t.Fatalf("restored record = %+v, want high water 1", record)
	}
	second := buildRequest(t, restored, "c1", "g1", "mk1", "EUR", 2, "22222222", 2000)
	if _, err := restored.Authorize(second); err != nil {
		t.Fatalf("Authorize after restore failed: %v", err)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	record, err = restored.Card("c1")
	if err != nil || record.AtcHighWater != 2 {
		t.Fatalf("card after malformed restore = %+v/%v, want high water 2", record, err)
	}
	if stats := restored.Stats(); stats.Approved != 2 {
		t.Fatalf("approved after restore = %d, want 2", stats.Approved)
	}
}
