package task

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-10"
)

func acceptanceRequest(i *impl.EmvCryptogramIssuer, cardID, generation, masterKey string, atc int64, un string) impl.CryptogramRequest {
	key := i.DeriveApplicationKey(masterKey, cardID, generation)
	req := impl.CryptogramRequest{
		CardID: cardID, KeyGeneration: generation, ATC: atc, UnpredictableNumber: un,
		Amount: 100, Currency: "EUR", TerminalCapabilities: "9F33", TerminalData: "9F34",
	}
	req.Cryptogram = i.CryptogramDigest(key, atc, un, req.Amount, req.Currency, req.TerminalCapabilities, req.TerminalData)
	return req
}

func TestAcceptance50KReplayJumpResponse(t *testing.T) {
	if os.Getenv("EMV_ACCEPTANCE") != "1" {
		t.Skip("set EMV_ACCEPTANCE=1 to run the 50K acceptance workload")
	}
	const replayCases = 17000
	const jumpCases = 17000
	const responseCases = 16000
	issuer := impl.NewEmvCryptogramIssuer(impl.EmvConfig{MaxAtcWindow: 5, MaxDailyOnline: 100, KeyGenerationTTL: 100000})

	var totalAuth time.Duration
	approvedInvalid := 0
	replayRejected := 0
	jumpRejected := 0
	responseAccepted := 0
	expectedClones := 0

	for n := 0; n < replayCases; n++ {
		cardID := fmt.Sprintf("replay-%05d", n)
		key := fmt.Sprintf("mk-%05d", n)
		if err := issuer.RegisterCard(impl.CardProfile{CardID: cardID, MasterKey: key, KeyGeneration: "g1", Currency: "EUR", OfflineLimit: 100}); err != nil {
			t.Fatal(err)
		}
		valid := acceptanceRequest(issuer, cardID, "g1", key, 1, "anchor")
		start := time.Now()
		if _, err := issuer.Authorize(valid); err != nil {
			t.Fatalf("anchor auth: %v", err)
		}
		totalAuth += time.Since(start)
		replay := acceptanceRequest(issuer, cardID, "g1", key, 1, "replay")
		start = time.Now()
		resp, err := issuer.Authorize(replay)
		totalAuth += time.Since(start)
		if resp.Approved {
			approvedInvalid++
		}
		if errors.Is(err, impl.ErrAtcReplay) {
			replayRejected++
		}
	}

	for n := 0; n < jumpCases; n++ {
		cardID := fmt.Sprintf("jump-%05d", n)
		key := fmt.Sprintf("mk-%05d", n)
		if err := issuer.RegisterCard(impl.CardProfile{CardID: cardID, MasterKey: key, KeyGeneration: "g1", Currency: "EUR", OfflineLimit: 100}); err != nil {
			t.Fatal(err)
		}
		valid := acceptanceRequest(issuer, cardID, "g1", key, 1, "anchor")
		start := time.Now()
		if _, err := issuer.Authorize(valid); err != nil {
			t.Fatalf("anchor auth: %v", err)
		}
		totalAuth += time.Since(start)
		jump := acceptanceRequest(issuer, cardID, "g1", key, 7, "jump")
		start = time.Now()
		resp, err := issuer.Authorize(jump)
		totalAuth += time.Since(start)
		if resp.Approved {
			approvedInvalid++
		}
		if errors.Is(err, impl.ErrAtcJump) {
			jumpRejected++
			expectedClones++
			record, cardErr := issuer.Card(cardID)
			if cardErr != nil || !record.CloneSuspected || record.AtcHighWater != 1 {
				t.Fatalf("jump clone marker mismatch: record=%+v err=%v", record, cardErr)
			}
		}
	}

	for n := 0; n < responseCases; n++ {
		cardID := fmt.Sprintf("response-%05d", n)
		key := fmt.Sprintf("mk-%05d", n)
		if err := issuer.RegisterCard(impl.CardProfile{CardID: cardID, MasterKey: key, KeyGeneration: "g1", Currency: "EUR", OfflineLimit: 100}); err != nil {
			t.Fatal(err)
		}
		req := acceptanceRequest(issuer, cardID, "g1", key, 1, "anchor")
		start := time.Now()
		resp, err := issuer.Authorize(req)
		totalAuth += time.Since(start)
		if err != nil {
			t.Fatalf("anchor auth: %v", err)
		}
		wrong := resp
		wrong.ATC++
		if err := issuer.VerifyResponse(req, wrong); err == nil {
			responseAccepted++
		} else if !errors.Is(err, impl.ErrResponseMismatch) {
			t.Fatalf("unexpected verify error: %v", err)
		}
	}

	stats := issuer.Stats()
	authCount := replayCases + jumpCases + responseCases
	if approvedInvalid != 0 || replayRejected != replayCases || jumpRejected != jumpCases || responseAccepted != 0 {
		t.Fatalf("invalid approvals/replay/jump/response accepted = %d/%d/%d/%d", approvedInvalid, replayRejected, jumpRejected, responseAccepted)
	}
	if stats.CloneSuspected != expectedClones {
		t.Fatalf("clone markers = %d, want %d", stats.CloneSuspected, expectedClones)
	}
	if stats.Cards != authCount {
		t.Fatalf("cards = %d, want %d", stats.Cards, authCount)
	}
	avg := totalAuth / time.Duration(2*authCount)
	t.Logf("50K invalid cases rejected; clone markers=%d; avg Authorize=%v (anchors+invalid)", stats.CloneSuspected, avg)
	if avg > 3*time.Millisecond {
		t.Fatalf("average authorize latency %v exceeds 3ms", avg)
	}
}

func TestAcceptanceOnlineOfflineAndConcurrency(t *testing.T) {
	if os.Getenv("EMV_ACCEPTANCE") != "1" {
		t.Skip("set EMV_ACCEPTANCE=1 to run the 50K acceptance workload")
	}
	issuer := impl.NewEmvCryptogramIssuer(impl.EmvConfig{MaxAtcWindow: 10, MaxDailyOnline: 100, KeyGenerationTTL: 1000})
	const cap = int64(1000)
	if err := issuer.RegisterCard(impl.CardProfile{CardID: "online", MasterKey: "mk", KeyGeneration: "g1", Currency: "EUR", OfflineLimit: cap}); err != nil {
		t.Fatal(err)
	}
	for atc := int64(1); atc <= 100; atc++ {
		req := acceptanceRequest(issuer, "online", "g1", "mk", atc, fmt.Sprintf("un-%d", atc))
		if _, err := issuer.Authorize(req); err != nil {
			t.Fatalf("online %d: %v", atc, err)
		}
	}
	over := acceptanceRequest(issuer, "online", "g1", "mk", 101, "over")
	if _, err := issuer.Authorize(over); !errors.Is(err, impl.ErrOnlineBudgetExceeded) {
		t.Fatalf("online cap error = %v", err)
	}
	if err := issuer.RecordOffline("online", cap); err != nil {
		t.Fatalf("offline exact limit: %v", err)
	}
	if err := issuer.RecordOffline("online", 1); !errors.Is(err, impl.ErrOfflineLimitExceeded) {
		t.Fatalf("offline over limit error = %v", err)
	}

	const cards, perCard, workers = 64, 40, 32
	for c := 0; c < cards; c++ {
		id := fmt.Sprintf("conc-%02d", c)
		if err := issuer.RegisterCard(impl.CardProfile{CardID: id, MasterKey: id, KeyGeneration: "g1", Currency: "EUR", OfflineLimit: cap}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, cards*perCard)
	for c := 0; c < cards; c++ {
		wg.Add(1)
		go func(card int) {
			defer wg.Done()
			id := fmt.Sprintf("conc-%02d", card)
			for n := 1; n <= perCard; n++ {
				req := acceptanceRequest(issuer, id, "g1", id, int64(n), fmt.Sprintf("%d-%d", card, n))
				if _, err := issuer.Authorize(req); err != nil {
					errs <- err
				}
			}
		}(c)
	}
	go func() { wg.Wait(); close(errs) }()
	for err := range errs {
		t.Fatalf("concurrent authorize: %v", err)
	}
	_ = workers
}
