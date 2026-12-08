package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-11"
)

var flowNow = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)

func newFlow(frictionless int64, attempts int) *impl.Ds2ChallengeFlow {
	flow := impl.NewDs2ChallengeFlow(impl.Ds2Config{
		ChallengeWindow:     2 * time.Minute,
		RequestTTL:          5 * time.Minute,
		MaxAttempts:         attempts,
		FrictionlessLimit:   frictionless,
		MaxPendingPerDevice: 2,
	})
	flow.SetNow(flowNow)
	return flow
}

func submit(t *testing.T, flow *impl.Ds2ChallengeFlow, id, device string, amount int64) impl.AuthTransaction {
	t.Helper()
	tx, err := flow.SubmitTransaction(impl.TransactionRequest{
		TransactionID:     id,
		Amount:            amount,
		Currency:          "EUR",
		Acquirer:          "acquirer-1",
		DeviceFingerprint: device,
	})
	if err != nil {
		t.Fatalf("SubmitTransaction(%q) failed: %v", id, err)
	}
	return tx
}

func startChallenge(t *testing.T, flow *impl.Ds2ChallengeFlow, id string) impl.Challenge {
	t.Helper()
	if _, err := flow.RequestAuthentication(id); err != nil {
		t.Fatalf("RequestAuthentication(%q) failed: %v", id, err)
	}
	challenge, ok := flow.ChallengeOf(id)
	if !ok {
		t.Fatalf("ChallengeOf(%q) not found after authentication request", id)
	}
	return challenge
}

func TestSubmitTransactionRejectsInvalidInput(t *testing.T) {
	flow := newFlow(5000, 3)
	if _, err := flow.SubmitTransaction(impl.TransactionRequest{}); !errors.Is(err, impl.ErrInvalidTransaction) {
		t.Fatalf("empty request error = %v, want ErrInvalidTransaction", err)
	}
	if _, err := flow.SubmitTransaction(impl.TransactionRequest{
		TransactionID: "tx-bad",
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	}); !errors.Is(err, impl.ErrInvalidTransaction) {
		t.Fatalf("missing amount error = %v, want ErrInvalidTransaction", err)
	}
	tx := submit(t, flow, "tx-1", "device-a", 1000)
	if tx.Status != impl.StatusReceived {
		t.Fatalf("submitted status = %q, want %q", tx.Status, impl.StatusReceived)
	}
	if tx.DeviceDigest == "" {
		t.Fatal("device digest is empty after submission")
	}
	if tx.AuthValue != "" {
		t.Fatalf("auth value after submission = %q, want empty", tx.AuthValue)
	}
	if _, err := flow.SubmitTransaction(impl.TransactionRequest{
		TransactionID:     "tx-1",
		Amount:            1000,
		Currency:          "EUR",
		Acquirer:          "acquirer-1",
		DeviceFingerprint: "device-a",
	}); !errors.Is(err, impl.ErrDuplicateTransaction) {
		t.Fatalf("duplicate transaction error = %v, want ErrDuplicateTransaction", err)
	}
}

func TestRequestAuthenticationFrictionlessProducesValue(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	tx, err := flow.RequestAuthentication("tx-1")
	if err != nil {
		t.Fatalf("RequestAuthentication failed: %v", err)
	}
	if tx.Status != impl.StatusAuthenticated {
		t.Fatalf("frictionless status = %q, want %q", tx.Status, impl.StatusAuthenticated)
	}
	if tx.ChallengeIndicated {
		t.Fatal("frictionless transaction marked as challenged")
	}
	if tx.AuthValue == "" {
		t.Fatal("frictionless authentication value is empty")
	}
	if !tx.AuthenticatedAt.Equal(flowNow) {
		t.Fatalf("authenticated at = %v, want %v", tx.AuthenticatedAt, flowNow)
	}
	stats := flow.Stats()
	if stats.Transactions != 1 || stats.Frictionless != 1 || stats.Challenged != 0 {
		t.Fatalf("stats = %+v, want one transaction and one frictionless result", stats)
	}
}

func TestRequestAuthenticationAboveLimitCreatesChallenge(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	tx, err := flow.RequestAuthentication("tx-1")
	if err != nil {
		t.Fatalf("RequestAuthentication failed: %v", err)
	}
	if tx.Status != impl.StatusChallengeRequired {
		t.Fatalf("challenged status = %q, want %q", tx.Status, impl.StatusChallengeRequired)
	}
	if !tx.ChallengeIndicated {
		t.Fatal("challenged transaction is not marked as challenged")
	}
	if tx.AuthValue != "" {
		t.Fatalf("auth value before challenge completion = %q, want empty", tx.AuthValue)
	}
	challenge, ok := flow.ChallengeOf("tx-1")
	if !ok {
		t.Fatal("ChallengeOf reported no challenge")
	}
	if challenge.Value == "" {
		t.Fatal("challenge value is empty")
	}
	if challenge.Attempts != 0 {
		t.Fatalf("attempts before any answer = %d, want 0", challenge.Attempts)
	}
	if challenge.MaxAttempts != 3 {
		t.Fatalf("max attempts = %d, want 3", challenge.MaxAttempts)
	}
	if !challenge.ExpiresAt.Equal(flowNow.Add(2 * time.Minute)) {
		t.Fatalf("challenge expires at = %v, want %v", challenge.ExpiresAt, flowNow.Add(2*time.Minute))
	}
	if stats := flow.Stats(); stats.Challenged != 1 {
		t.Fatalf("challenged counter = %d, want 1", stats.Challenged)
	}
}

func TestBeginChallengeReturnsPendingChallenge(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	created := startChallenge(t, flow, "tx-1")
	begun, err := flow.BeginChallenge("tx-1")
	if err != nil {
		t.Fatalf("BeginChallenge failed: %v", err)
	}
	if begun.Value != created.Value {
		t.Fatalf("begun challenge value = %q, want %q", begun.Value, created.Value)
	}
	if !begun.IssuedAt.Equal(flowNow) {
		t.Fatalf("challenge issued at = %v, want %v", begun.IssuedAt, flowNow)
	}
	if begun.Completed || begun.Failed {
		t.Fatalf("fresh challenge state = %+v, want open", begun)
	}
	again, err := flow.BeginChallenge("tx-1")
	if err != nil {
		t.Fatalf("second BeginChallenge failed: %v", err)
	}
	if again.Value != begun.Value {
		t.Fatalf("second begun value = %q, want the same pending value", again.Value)
	}
}

func TestCompleteChallengeProducesAuthValue(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	tx, err := flow.CompleteChallenge("tx-1", challenge.Value)
	if err != nil {
		t.Fatalf("CompleteChallenge failed: %v", err)
	}
	if tx.Status != impl.StatusAuthenticated {
		t.Fatalf("completed status = %q, want %q", tx.Status, impl.StatusAuthenticated)
	}
	if tx.AuthValue == "" {
		t.Fatal("authentication value is empty after challenge completion")
	}
	if !tx.AuthenticatedAt.Equal(flowNow) {
		t.Fatalf("authenticated at = %v, want %v", tx.AuthenticatedAt, flowNow)
	}
	if stats := flow.Stats(); stats.Completed != 1 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want one completion and no failure", stats)
	}
}

func TestWrongChallengeAnswerCountsAttempt(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	if _, err := flow.CompleteChallenge("tx-1", challenge.Value+"-wrong"); !errors.Is(err, impl.ErrWrongChallengeValue) {
		t.Fatalf("wrong answer error = %v, want ErrWrongChallengeValue", err)
	}
	after, ok := flow.ChallengeOf("tx-1")
	if !ok {
		t.Fatal("ChallengeOf reported no challenge after wrong answer")
	}
	if after.Attempts != 1 {
		t.Fatalf("attempts after one wrong answer = %d, want 1", after.Attempts)
	}
	if after.Completed || after.Failed {
		t.Fatalf("challenge state after wrong answer = %+v, want still open", after)
	}
	tx, ok := flow.Transaction("tx-1")
	if !ok {
		t.Fatal("Transaction reported no record")
	}
	if tx.Status != impl.StatusChallengeRequired {
		t.Fatalf("status after wrong answer = %q, want %q", tx.Status, impl.StatusChallengeRequired)
	}
	if tx.AuthValue != "" {
		t.Fatalf("auth value after wrong answer = %q, want empty", tx.AuthValue)
	}
}

func TestAttemptsExhaustionTerminatesTransaction(t *testing.T) {
	flow := newFlow(5000, 2)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	if _, err := flow.CompleteChallenge("tx-1", challenge.Value+"-1"); !errors.Is(err, impl.ErrWrongChallengeValue) {
		t.Fatalf("first wrong answer error = %v, want ErrWrongChallengeValue", err)
	}
	if _, err := flow.CompleteChallenge("tx-1", challenge.Value+"-2"); !errors.Is(err, impl.ErrAttemptsExhausted) {
		t.Fatalf("second wrong answer error = %v, want ErrAttemptsExhausted", err)
	}
	tx, ok := flow.Transaction("tx-1")
	if !ok {
		t.Fatal("Transaction reported no record after exhaustion")
	}
	if tx.Status != impl.StatusTerminated {
		t.Fatalf("status after exhaustion = %q, want %q", tx.Status, impl.StatusTerminated)
	}
	if tx.AuthValue != "" {
		t.Fatalf("auth value after exhaustion = %q, want empty", tx.AuthValue)
	}
	closed, _ := flow.ChallengeOf("tx-1")
	if !closed.Failed {
		t.Fatalf("challenge after exhaustion = %+v, want failed", closed)
	}
	if stats := flow.Stats(); stats.Failed != 1 {
		t.Fatalf("failed counter = %d, want 1", stats.Failed)
	}
}

func TestExpiredChallengeTerminatesTransaction(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	flow.SetNow(flowNow.Add(3 * time.Minute))
	if _, err := flow.CompleteChallenge("tx-1", challenge.Value); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("expired challenge error = %v, want ErrChallengeExpired", err)
	}
	tx, _ := flow.Transaction("tx-1")
	if tx.Status != impl.StatusTerminated {
		t.Fatalf("status after challenge expiry = %q, want %q", tx.Status, impl.StatusTerminated)
	}
	if tx.AuthValue != "" {
		t.Fatalf("auth value after challenge expiry = %q, want empty", tx.AuthValue)
	}
}

func TestPresentConsumesAuthValue(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	tx, err := flow.RequestAuthentication("tx-1")
	if err != nil {
		t.Fatalf("RequestAuthentication failed: %v", err)
	}
	result, err := flow.Present(impl.PresentRequest{
		AuthValue:     tx.AuthValue,
		TransactionID: "tx-1",
		Amount:        4000,
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	})
	if err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	if !result.Accepted || result.TransactionID != "tx-1" {
		t.Fatalf("present result = %+v, want accepted for tx-1", result)
	}
	if !result.ConsumedAt.Equal(flowNow) {
		t.Fatalf("consumed at = %v, want %v", result.ConsumedAt, flowNow)
	}
	after, _ := flow.Transaction("tx-1")
	if after.Status != impl.StatusConsumed {
		t.Fatalf("status after present = %q, want %q", after.Status, impl.StatusConsumed)
	}
	if stats := flow.Stats(); stats.Consumed != 1 {
		t.Fatalf("consumed counter = %d, want 1", stats.Consumed)
	}
}

func TestPresentRejectsUnknownAuthValue(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	if _, err := flow.Present(impl.PresentRequest{
		AuthValue:     "value-never-issued",
		TransactionID: "tx-1",
		Amount:        4000,
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	}); !errors.Is(err, impl.ErrNoAuthValue) {
		t.Fatalf("unknown auth value error = %v, want ErrNoAuthValue", err)
	}
	tx, _ := flow.Transaction("tx-1")
	if tx.Status != impl.StatusReceived {
		t.Fatalf("status after unknown auth value = %q, want %q", tx.Status, impl.StatusReceived)
	}
}

func TestDevicePendingLimitCapsRequests(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	submit(t, flow, "tx-2", "device-a", 4100)
	if _, err := flow.SubmitTransaction(impl.TransactionRequest{
		TransactionID:     "tx-3",
		Amount:            4200,
		Currency:          "EUR",
		Acquirer:          "acquirer-1",
		DeviceFingerprint: "device-a",
	}); !errors.Is(err, impl.ErrDeviceLimit) {
		t.Fatalf("third pending request error = %v, want ErrDeviceLimit", err)
	}
	submit(t, flow, "tx-4", "device-b", 4300)
	tx, err := flow.RequestAuthentication("tx-1")
	if err != nil {
		t.Fatalf("RequestAuthentication failed: %v", err)
	}
	if _, err := flow.Present(impl.PresentRequest{
		AuthValue:     tx.AuthValue,
		TransactionID: "tx-1",
		Amount:        4000,
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	}); err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	submit(t, flow, "tx-5", "device-a", 4400)
	if stats := flow.Stats(); stats.Transactions != 5 {
		t.Fatalf("transaction counter = %d, want 5", stats.Transactions)
	}
}

func TestExpiredTransactionRejectsPresent(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	tx, err := flow.RequestAuthentication("tx-1")
	if err != nil {
		t.Fatalf("RequestAuthentication failed: %v", err)
	}
	flow.SetNow(flowNow.Add(6 * time.Minute))
	if _, err := flow.Present(impl.PresentRequest{
		AuthValue:     tx.AuthValue,
		TransactionID: "tx-1",
		Amount:        4000,
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	}); !errors.Is(err, impl.ErrTransactionExpired) {
		t.Fatalf("expired transaction error = %v, want ErrTransactionExpired", err)
	}
	after, _ := flow.Transaction("tx-1")
	if after.Status != impl.StatusTerminated {
		t.Fatalf("status after transaction expiry = %q, want %q", after.Status, impl.StatusTerminated)
	}
}

func TestSnapshotRestorePreservesTransactionAndChallenge(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	data, err := flow.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newFlow(5000, 3)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	recovered, ok := restored.ChallengeOf("tx-1")
	if !ok || recovered.Value != challenge.Value {
		t.Fatalf("restored challenge = %+v/%v, want %q", recovered, ok, challenge.Value)
	}
	tx, err := restored.CompleteChallenge("tx-1", recovered.Value)
	if err != nil {
		t.Fatalf("CompleteChallenge after restore failed: %v", err)
	}
	if tx.Status != impl.StatusAuthenticated {
		t.Fatalf("status after restore completion = %q, want %q", tx.Status, impl.StatusAuthenticated)
	}
	if _, err := restored.Present(impl.PresentRequest{
		AuthValue:     tx.AuthValue,
		TransactionID: "tx-1",
		Amount:        9000,
		Currency:      "EUR",
		Acquirer:      "acquirer-1",
	}); err != nil {
		t.Fatalf("Present after restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Consumed != 1 || stats.Completed != 1 {
		t.Fatalf("restored stats = %+v, want one completion and one consumption", stats)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 4000)
	if err := flow.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := flow.Transaction("tx-1"); !ok {
		t.Fatal("transaction lost after malformed restore")
	}
	if stats := flow.Stats(); stats.Transactions != 1 {
		t.Fatalf("transaction counter after malformed restore = %d, want 1", stats.Transactions)
	}
}

func TestConcurrentCompleteChallengeSingleWinner(t *testing.T) {
	flow := newFlow(5000, 3)
	submit(t, flow, "tx-1", "device-a", 9000)
	challenge := startChallenge(t, flow, "tx-1")
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := flow.CompleteChallenge("tx-1", challenge.Value)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	winners, closed := 0, 0
	for err := range results {
		switch {
		case err == nil:
			winners += 1
		case errors.Is(err, impl.ErrChallengeClosed):
			closed += 1
		default:
			t.Fatalf("concurrent completion error = %v, want nil or ErrChallengeClosed", err)
		}
	}
	if winners != 1 || closed != workers-1 {
		t.Fatalf("concurrent completions = %d winners and %d closed, want 1 and %d", winners, closed, workers-1)
	}
	if stats := flow.Stats(); stats.Completed != 1 {
		t.Fatalf("completed counter = %d, want 1", stats.Completed)
	}
}
