package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-11"
)

type stormCallResult struct {
	authTx  impl.AuthTransaction
	present impl.PresentResult
	err     error
}

func TestDS2ConcurrentSameChallengeAndAuthStorm(t *testing.T) {
	const workers = 256
	const rounds = 5

	for round := 0; round < rounds; round += 1 {
		flow := newFlow(5000, 3)
		transactionID := fmt.Sprintf("storm-%02d", round)
		submit(t, flow, transactionID, "device-storm", 9000)
		challenge := startChallenge(t, flow, transactionID)

		startChallengeBarrier := make(chan struct{})
		challengeResults := make([]stormCallResult, workers)
		var challengeWG sync.WaitGroup
		challengeWG.Add(workers)
		for worker := 0; worker < workers; worker += 1 {
			go func(index int) {
				defer challengeWG.Done()
				<-startChallengeBarrier
				authTx, err := flow.CompleteChallenge(transactionID, challenge.Value)
				challengeResults[index] = stormCallResult{authTx: authTx, err: err}
			}(worker)
		}
		close(startChallengeBarrier)
		challengeWG.Wait()

		challengeWinners := 0
		challengeClosed := 0
		var winningAuthValue string
		for index, result := range challengeResults {
			switch {
			case result.err == nil:
				challengeWinners += 1
				winningAuthValue = result.authTx.AuthValue
				if winningAuthValue == "" {
					t.Fatalf("round %d worker %d winner returned empty auth value", round, index)
				}
			case errors.Is(result.err, impl.ErrChallengeClosed):
				challengeClosed += 1
			default:
				t.Fatalf("round %d worker %d challenge error = %v", round, index, result.err)
			}
		}
		if challengeWinners != 1 || challengeClosed != workers-1 {
			t.Fatalf("challenge storm round %d: winners=%d closed=%d, want 1 and %d", round, challengeWinners, challengeClosed, workers-1)
		}

		authenticated, ok := flow.Transaction(transactionID)
		if !ok || authenticated.Status != impl.StatusAuthenticated || authenticated.AuthValue != winningAuthValue {
			t.Fatalf("challenge storm round %d transaction = %+v ok=%v", round, authenticated, ok)
		}
		if err := flow.AuditInvariants(); err != nil {
			t.Fatalf("challenge storm invariant audit: %v", err)
		}

		presentRequest := impl.PresentRequest{
			AuthValue:     winningAuthValue,
			TransactionID: transactionID,
			Amount:        9000,
			Currency:      "EUR",
			Acquirer:      "acquirer-1",
		}
		startPresentBarrier := make(chan struct{})
		presentResults := make([]stormCallResult, workers)
		var presentWG sync.WaitGroup
		presentWG.Add(workers)
		for worker := 0; worker < workers; worker += 1 {
			go func(index int) {
				defer presentWG.Done()
				<-startPresentBarrier
				presentResult, err := flow.Present(presentRequest)
				presentResults[index] = stormCallResult{present: presentResult, err: err}
			}(worker)
		}
		close(startPresentBarrier)
		presentWG.Wait()

		presentAccepted := 0
		presentConsumed := 0
		for index, result := range presentResults {
			switch {
			case result.err == nil && result.present.Accepted:
				presentAccepted += 1
				if result.present.TransactionID != transactionID {
					t.Fatalf("round %d worker %d accepted wrong transaction %q", round, index, result.present.TransactionID)
				}
			case errors.Is(result.err, impl.ErrValueConsumed):
				presentConsumed += 1
			default:
				t.Fatalf("present storm round %d worker %d error=%v result=%+v", round, index, result.err, result.present)
			}
		}
		if presentAccepted != 1 || presentConsumed != workers-1 {
			t.Fatalf("present storm round %d: accepted=%d consumed=%d, want 1 and %d", round, presentAccepted, presentConsumed, workers-1)
		}

		consumed, ok := flow.Transaction(transactionID)
		if !ok || consumed.Status != impl.StatusConsumed {
			t.Fatalf("present storm round %d final transaction = %+v ok=%v", round, consumed, ok)
		}
		stats := flow.Stats()
		if stats.Completed != 1 || stats.Consumed != 1 {
			t.Fatalf("storm stats round %d = %+v, want Completed=1 Consumed=1", round, stats)
		}
		if err := flow.AuditInvariants(); err != nil {
			t.Fatalf("present storm invariant audit: %v", err)
		}
	}
}

func TestDS2ConcurrentBindingMismatchStorm(t *testing.T) {
	const workers = 256
	flow := newFlow(5000, 3)
	transactionID := "binding-storm"
	submit(t, flow, transactionID, "device-binding-storm", 9000)
	challenge := startChallenge(t, flow, transactionID)
	completed, err := flow.CompleteChallenge(transactionID, challenge.Value)
	if err != nil {
		t.Fatalf("setup completion failed: %v", err)
	}

	barrier := make(chan struct{})
	results := make([]error, workers)
	var waitGroup sync.WaitGroup
	waitGroup.Add(workers)
	for worker := 0; worker < workers; worker += 1 {
		go func(index int) {
			defer waitGroup.Done()
			<-barrier
			request := impl.PresentRequest{
				AuthValue:     completed.AuthValue,
				TransactionID: transactionID,
				Amount:        9000,
				Currency:      "EUR",
				Acquirer:      "acquirer-1",
			}
			switch index % 4 {
			case 0:
				request.Amount = 9000 + int64(index+1)
			case 1:
				request.Currency = "USD"
			case 2:
				request.Acquirer = "attacker-acquirer"
			case 3:
				request.TransactionID = transactionID + "-tampered"
			}
			_, results[index] = flow.Present(request)
		}(worker)
	}
	close(barrier)
	waitGroup.Wait()

	for index, err := range results {
		if !errors.Is(err, impl.ErrBindingMismatch) {
			t.Fatalf("binding storm worker %d error = %v, want ErrBindingMismatch", index, err)
		}
	}
	transaction, ok := flow.Transaction(transactionID)
	if !ok || transaction.Status != impl.StatusAuthenticated || transaction.AuthValue != completed.AuthValue {
		t.Fatalf("binding storm transaction after attacks = %+v ok=%v", transaction, ok)
	}
	if stats := flow.Stats(); stats.Consumed != 0 {
		t.Fatalf("binding storm consumed counter = %d, want 0", stats.Consumed)
	}
	if err := flow.AuditInvariants(); err != nil {
		t.Fatalf("binding storm invariant audit: %v", err)
	}
}
