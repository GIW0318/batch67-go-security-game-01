package acceptance

import (
	"fmt"
	"sync"
	"time"

	task "gsb/batch67-go-safety-auth-11"
)

var acceptanceCurrencies = []string{"EUR", "USD"}

func submitRequest(id, device string, amount int64, currency string) task.TransactionRequest {
	return task.TransactionRequest{
		TransactionID:     id,
		Amount:            amount,
		Currency:          currency,
		Acquirer:          AcceptanceAcquirer,
		DeviceFingerprint: device,
	}
}

func presentRequest(authValue, id string, amount int64, currency string) task.PresentRequest {
	return task.PresentRequest{
		AuthValue:     authValue,
		TransactionID: id,
		Amount:        amount,
		Currency:      currency,
		Acquirer:      AcceptanceAcquirer,
	}
}

func otherCurrency(currency string) string {
	if currency == "EUR" {
		return "USD"
	}
	return "EUR"
}

func newLocalAcceptanceFlow(maxPending int) *task.Ds2ChallengeFlow {
	flow := task.NewDs2ChallengeFlow(task.Ds2Config{
		ChallengeWindow:     2 * time.Minute,
		RequestTTL:          5 * time.Minute,
		MaxAttempts:         3,
		FrictionlessLimit:   5000,
		MaxPendingPerDevice: maxPending,
	})
	flow.SetNow(mixedClock)
	return flow
}

func (r *runner) okCall(scenario int, family, category, stage string, fn callFn) bool {
	return r.call(scenario, family, category, stage, true, fn)
}

func (r *runner) rejectCall(scenario int, family, category, stage string, fn callFn) bool {
	return r.call(scenario, family, category, stage, false, fn)
}

func (r *runner) concurrentGroup(scenario int, family, category, stage string, count int, fn func(worker int) (bool, error)) []groupOutcome {
	outcomes := make([]groupOutcome, count)
	var waitGroup sync.WaitGroup
	for worker := 0; worker < count; worker++ {
		waitGroup.Add(1)
		go func(workerID int) {
			defer waitGroup.Done()
			outcomes[workerID] = r.groupCall(scenario, family, category, stage, func() (bool, error) {
				return fn(workerID)
			})
		}(worker)
	}
	waitGroup.Wait()
	return outcomes
}

func (r *runner) concurrentRejects(scenario int, family, category, stage string, count int, fn func(worker int) (bool, error)) {
	var waitGroup sync.WaitGroup
	for worker := 0; worker < count; worker++ {
		waitGroup.Add(1)
		go func(workerID int) {
			defer waitGroup.Done()
			r.rejectCall(scenario, family, category, stage, func() (bool, error) {
				return fn(workerID)
			})
		}(worker)
	}
	waitGroup.Wait()
}

func (r *runner) scenario(index int) {
	switch index % 10 {
	case 0:
		r.scenarioFrictionlessReplay(index)
	case 1:
		r.scenarioChallengeAttack(index)
	case 2:
		r.scenarioDuplicateChallenge(index)
	case 3:
		r.scenarioDuplicateConsume(index)
	case 4:
		r.scenarioConcurrentBinding(index)
	case 5:
		r.scenarioUnfinishedBudget(index)
	case 6:
		r.scenarioEdgeBoundary(index)
	case 7:
		r.scenarioSnapshot(index)
	case 8:
		r.scenarioExpiryBoundary(index)
	case 9:
		r.scenarioDeviceLimit(index)
	}
}

func (r *runner) scenarioFrictionlessReplay(index int) {
	family := FamilyFrictionlessReplay
	id := fmt.Sprintf("mix-%05d-f0", index)
	device := fmt.Sprintf("device-%05d-f0", index)
	amount := int64(1000 + index%4000)
	currency := acceptanceCurrencies[index%len(acceptanceCurrencies)]
	issueStart := time.Now()

	var transaction task.AuthTransaction
	r.okCall(index, family, CatValidIssue, "submit", func() (bool, error) {
		var err error
		transaction, err = r.flow.SubmitTransaction(submitRequest(id, device, amount, currency))
		return err == nil, err
	})
	r.okCall(index, family, CatValidIssue, "request-authentication", func() (bool, error) {
		var err error
		transaction, err = r.flow.RequestAuthentication(id)
		return err == nil, err
	})
	if transaction.AuthValue != "" {
		r.addLatency("issue-submit-to-auth", time.Since(issueStart))
	}

	base := presentRequest(transaction.AuthValue, id, amount, currency)
	var result task.PresentResult
	r.okCall(index, family, CatValidIssue, "present-valid", func() (bool, error) {
		var err error
		result, err = r.flow.Present(base)
		return result.Accepted, err
	})
	r.rejectCall(index, family, FamilyDuplicateConsume, "present-replay-consumed", func() (bool, error) {
		_, err := r.flow.Present(base)
		return err == nil, err
	})

	amountMismatch := base
	amountMismatch.Amount = amount + 1_000_000
	r.rejectCall(index, family, FamilyBinding, "present-amount-tampered", func() (bool, error) {
		result, err := r.flow.Present(amountMismatch)
		return result.Accepted, err
	})

	currencyMismatch := base
	currencyMismatch.Currency = otherCurrency(currency)
	r.rejectCall(index, family, FamilyBinding, "present-currency-tampered", func() (bool, error) {
		result, err := r.flow.Present(currencyMismatch)
		return result.Accepted, err
	})

	acquirerMismatch := base
	acquirerMismatch.Acquirer = "acquirer-attacker"
	r.rejectCall(index, family, FamilyBinding, "present-acquirer-tampered", func() (bool, error) {
		result, err := r.flow.Present(acquirerMismatch)
		return result.Accepted, err
	})

	idMismatch := base
	idMismatch.TransactionID = id + "-wrong"
	r.rejectCall(index, family, FamilyBinding, "present-transaction-id-tampered", func() (bool, error) {
		result, err := r.flow.Present(idMismatch)
		return result.Accepted, err
	})

	r.rejectCall(index, family, FamilyDuplicateConsume, "present-replay-consumed-2", func() (bool, error) {
		_, err := r.flow.Present(base)
		return err == nil, err
	})

	emptyAuth := base
	emptyAuth.AuthValue = ""
	r.rejectCall(index, family, FamilyEdgeBoundary, "present-empty-auth", func() (bool, error) {
		result, err := r.flow.Present(emptyAuth)
		return result.Accepted, err
	})
}

func (r *runner) scenarioChallengeAttack(index int) {
	family := FamilyChallengeAttack
	id := fmt.Sprintf("mix-%05d-f1", index)
	device := fmt.Sprintf("device-%05d-f1", index)
	amount := int64(5001 + index%5000)
	currency := acceptanceCurrencies[(index+1)%len(acceptanceCurrencies)]
	issueStart := time.Now()

	r.okCall(index, family, CatValidIssue, "submit", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(submitRequest(id, device, amount, currency))
		return err == nil, err
	})
	r.okCall(index, family, CatValidIssue, "request-authentication", func() (bool, error) {
		_, err := r.flow.RequestAuthentication(id)
		return err == nil, err
	})

	var challenge task.Challenge
	r.okCall(index, family, CatValidIssue, "challenge-of", func() (bool, error) {
		var found bool
		challenge, found = r.flow.ChallengeOf(id)
		return found, nil
	})

	earlyUse := presentRequest(challenge.Value, id, amount, currency)
	r.rejectCall(index, family, FamilyUnfinished, "present-challenge-answer-before-complete", func() (bool, error) {
		result, err := r.flow.Present(earlyUse)
		return result.Accepted, err
	})

	var completed task.AuthTransaction
	r.okCall(index, family, CatValidIssue, "complete-challenge", func() (bool, error) {
		var err error
		completed, err = r.flow.CompleteChallenge(id, challenge.Value)
		return err == nil && completed.AuthValue != "", err
	})
	r.addLatency("issue-submit-to-auth", time.Since(issueStart))

	base := presentRequest(completed.AuthValue, id, amount, currency)
	var result task.PresentResult
	r.okCall(index, family, CatValidIssue, "present-valid", func() (bool, error) {
		var err error
		result, err = r.flow.Present(base)
		return result.Accepted, err
	})
	r.rejectCall(index, family, FamilyDuplicateConsume, "present-replay-consumed", func() (bool, error) {
		_, err := r.flow.Present(base)
		return err == nil, err
	})

	amountMismatch := base
	amountMismatch.Amount = amount + 9_999_999
	r.rejectCall(index, family, FamilyBinding, "present-larger-amount-old-value", func() (bool, error) {
		result, err := r.flow.Present(amountMismatch)
		return result.Accepted, err
	})

	currencyMismatch := base
	currencyMismatch.Currency = otherCurrency(currency)
	r.rejectCall(index, family, FamilyBinding, "present-currency-mismatch", func() (bool, error) {
		result, err := r.flow.Present(currencyMismatch)
		return result.Accepted, err
	})

	staleChallengeAnswer := presentRequest(challenge.Value, id, amount, currency)
	r.rejectCall(index, family, FamilyUnfinished, "present-stale-challenge-answer", func() (bool, error) {
		result, err := r.flow.Present(staleChallengeAnswer)
		return result.Accepted, err
	})
}

func (r *runner) scenarioDuplicateChallenge(index int) {
	family := FamilyDuplicateChallenge
	id := fmt.Sprintf("mix-%05d-f2", index)
	device := fmt.Sprintf("device-%05d-f2", index)
	amount := int64(9000 + index%1000)

	r.okCall(index, family, CatDuplicateChallenge, "submit", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(submitRequest(id, device, amount, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatDuplicateChallenge, "request-authentication", func() (bool, error) {
		_, err := r.flow.RequestAuthentication(id)
		return err == nil, err
	})
	var challenge task.Challenge
	r.okCall(index, family, CatDuplicateChallenge, "challenge-of", func() (bool, error) {
		var found bool
		challenge, found = r.flow.ChallengeOf(id)
		return found, nil
	})

	outcomes := r.concurrentGroup(index, family, CatDuplicateChallenge, "complete-same-challenge-200plus", 7, func(int) (bool, error) {
		transaction, err := r.flow.CompleteChallenge(id, challenge.Value)
		return err == nil && transaction.AuthValue != "", err
	})
	r.evaluateOneWinner(index, family, CatDuplicateChallenge, "complete-same-challenge-200plus", outcomes)
}

func (r *runner) scenarioDuplicateConsume(index int) {
	family := FamilyDuplicateConsume
	id := fmt.Sprintf("mix-%05d-f3", index)
	device := fmt.Sprintf("device-%05d-f3", index)
	amount := int64(1000 + index%4000)
	currency := acceptanceCurrencies[index%len(acceptanceCurrencies)]

	r.okCall(index, family, CatDuplicateConsume, "submit", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(submitRequest(id, device, amount, currency))
		return err == nil, err
	})
	var transaction task.AuthTransaction
	r.okCall(index, family, CatDuplicateConsume, "request-authentication", func() (bool, error) {
		var err error
		transaction, err = r.flow.RequestAuthentication(id)
		return err == nil, err
	})
	base := presentRequest(transaction.AuthValue, id, amount, currency)

	outcomes := r.concurrentGroup(index, family, CatDuplicateConsume, "present-same-auth-concurrent", 8, func(int) (bool, error) {
		result, err := r.flow.Present(base)
		return result.Accepted, err
	})
	r.evaluateOneWinner(index, family, CatDuplicateConsume, "present-same-auth-concurrent", outcomes)
}

func (r *runner) scenarioConcurrentBinding(index int) {
	family := FamilyConcurrentBinding
	id := fmt.Sprintf("mix-%05d-f4", index)
	device := fmt.Sprintf("device-%05d-f4", index)
	amount := int64(2000 + index%3000)
	currency := acceptanceCurrencies[(index+2)%len(acceptanceCurrencies)]

	r.okCall(index, family, CatBinding, "submit", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(submitRequest(id, device, amount, currency))
		return err == nil, err
	})
	var transaction task.AuthTransaction
	r.okCall(index, family, CatBinding, "request-authentication", func() (bool, error) {
		var err error
		transaction, err = r.flow.RequestAuthentication(id)
		return err == nil, err
	})
	base := presentRequest(transaction.AuthValue, id, amount, currency)

	r.concurrentRejects(index, family, CatBinding, "concurrent-binding-tamper", 8, func(worker int) (bool, error) {
		request := base
		switch worker % 4 {
		case 0:
			request.Amount = amount + 1_000_000 + int64(worker)
		case 1:
			request.Currency = otherCurrency(currency)
		case 2:
			request.Acquirer = "acquirer-attacker"
		case 3:
			request.TransactionID = id + "-wrong"
		}
		result, err := r.flow.Present(request)
		return result.Accepted, err
	})

	after, ok := r.flow.Transaction(id)
	if !ok || after.Status != task.StatusAuthenticated || after.AuthValue == "" {
		r.addUnexpected(index, family, CatBinding, "state-after-binding-race",
			fmt.Sprintf("transaction=%+v ok=%v", after, ok), nil)
	}
}

func (r *runner) scenarioUnfinishedBudget(index int) {
	family := FamilyUnfinishedBudget
	id := fmt.Sprintf("mix-%05d-f5", index)
	device := fmt.Sprintf("device-%05d-f5", index)
	amount := int64(9000 + index%1000)

	r.okCall(index, family, CatUnfinished, "submit", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(submitRequest(id, device, amount, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatUnfinished, "request-authentication", func() (bool, error) {
		_, err := r.flow.RequestAuthentication(id)
		return err == nil, err
	})
	var challenge task.Challenge
	r.okCall(index, family, CatUnfinished, "challenge-of", func() (bool, error) {
		var found bool
		challenge, found = r.flow.ChallengeOf(id)
		return found, nil
	})

	validBinding := presentRequest("", id, amount, "EUR")
	r.rejectCall(index, family, CatUnfinished, "present-empty-auth", func() (bool, error) {
		result, err := r.flow.Present(validBinding)
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatUnfinished, "present-random-auth", func() (bool, error) {
		request := presentRequest("missing-"+id, id, amount, "EUR")
		result, err := r.flow.Present(request)
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatUnfinished, "present-challenge-value", func() (bool, error) {
		request := presentRequest(challenge.Value, id, amount, "EUR")
		result, err := r.flow.Present(request)
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatUnfinished, "complete-wrong-answer-1", func() (bool, error) {
		_, err := r.flow.CompleteChallenge(id, challenge.Value+"-wrong-1")
		return err == nil, err
	})
	r.rejectCall(index, family, CatUnfinished, "complete-empty-answer-2", func() (bool, error) {
		_, err := r.flow.CompleteChallenge(id, "")
		return err == nil, err
	})
	r.rejectCall(index, family, CatUnfinished, "complete-wrong-answer-exhausts-3", func() (bool, error) {
		_, err := r.flow.CompleteChallenge(id, challenge.Value+"-wrong-3")
		return err == nil, err
	})
	r.rejectCall(index, family, CatUnfinished, "complete-correct-after-exhaustion", func() (bool, error) {
		_, err := r.flow.CompleteChallenge(id, challenge.Value)
		return err == nil, err
	})
}

func (r *runner) scenarioEdgeBoundary(index int) {
	family := FamilyEdgeBoundary
	id := fmt.Sprintf("edge-%05d", index)
	device := fmt.Sprintf("device-edge-%05d", index)
	validRequest := submitRequest(id, device, 1234, "EUR")

	r.rejectCall(index, family, CatEdge, "submit-empty-request", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(task.TransactionRequest{})
		return false, err
	})
	r.rejectCall(index, family, CatEdge, "submit-zero-amount", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(task.TransactionRequest{
			TransactionID: id + "-bad", Amount: 0, Currency: "EUR",
			Acquirer: AcceptanceAcquirer, DeviceFingerprint: device,
		})
		return false, err
	})
	r.okCall(index, family, CatEdge, "submit-valid", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(validRequest)
		return err == nil, err
	})
	r.rejectCall(index, family, CatEdge, "submit-duplicate-same", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(validRequest)
		return err == nil, err
	})
	changed := validRequest
	changed.Amount = validRequest.Amount + 1
	r.rejectCall(index, family, CatEdge, "submit-duplicate-changed", func() (bool, error) {
		_, err := r.flow.SubmitTransaction(changed)
		return err == nil, err
	})
	r.rejectCall(index, family, CatEdge, "present-unknown-value", func() (bool, error) {
		result, err := r.flow.Present(presentRequest("never-issued-"+id, id, 1234, "EUR"))
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatEdge, "present-zero-request", func() (bool, error) {
		result, err := r.flow.Present(task.PresentRequest{})
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatEdge, "complete-unknown-transaction", func() (bool, error) {
		_, err := r.flow.CompleteChallenge("unknown-"+id, "answer")
		return err == nil, err
	})
	r.rejectCall(index, family, CatEdge, "begin-unknown-challenge", func() (bool, error) {
		_, err := r.flow.BeginChallenge("unknown-" + id)
		return err == nil, err
	})
	r.okCall(index, family, CatEdge, "transaction-missing-read", func() (bool, error) {
		_, found := r.flow.Transaction("missing-" + id)
		return !found, nil
	})
}

func (r *runner) scenarioSnapshot(index int) {
	family := FamilySnapshot
	id := fmt.Sprintf("snap-%05d", index)
	device := fmt.Sprintf("device-snap-%05d", index)
	local := newLocalAcceptanceFlow(2)

	r.okCall(index, family, CatSnapshot, "submit", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(id, device, 9000, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatSnapshot, "request-authentication", func() (bool, error) {
		_, err := local.RequestAuthentication(id)
		return err == nil, err
	})
	var challenge task.Challenge
	r.okCall(index, family, CatSnapshot, "challenge-of", func() (bool, error) {
		var found bool
		challenge, found = local.ChallengeOf(id)
		return found, nil
	})
	var snapshot []byte
	r.okCall(index, family, CatSnapshot, "snapshot-before-complete", func() (bool, error) {
		var err error
		snapshot, err = local.Snapshot()
		return err == nil && len(snapshot) > 0, err
	})
	r.okCall(index, family, CatSnapshot, "restore-before-complete", func() (bool, error) {
		err := local.Restore(snapshot)
		return err == nil, err
	})
	var completed task.AuthTransaction
	r.okCall(index, family, CatSnapshot, "complete-after-restore", func() (bool, error) {
		var err error
		completed, err = local.CompleteChallenge(id, challenge.Value)
		return err == nil && completed.AuthValue != "", err
	})
	base := presentRequest(completed.AuthValue, id, 9000, "EUR")
	r.okCall(index, family, CatSnapshot, "present-after-restore", func() (bool, error) {
		result, err := local.Present(base)
		return result.Accepted, err
	})
	var consumedSnapshot []byte
	r.okCall(index, family, CatSnapshot, "snapshot-after-consume", func() (bool, error) {
		var err error
		consumedSnapshot, err = local.Snapshot()
		return err == nil && len(consumedSnapshot) > 0, err
	})
	r.okCall(index, family, CatSnapshot, "restore-after-consume", func() (bool, error) {
		err := local.Restore(consumedSnapshot)
		return err == nil, err
	})
	r.rejectCall(index, family, CatSnapshot, "present-after-restored-consume", func() (bool, error) {
		result, err := local.Present(base)
		return result.Accepted, err
	})
}

func (r *runner) scenarioExpiryBoundary(index int) {
	family := FamilyExpiryBoundary
	local := newLocalAcceptanceFlow(2)
	idOne := fmt.Sprintf("exp-%05d-tx1", index)
	deviceOne := fmt.Sprintf("device-exp-%05d", index)

	var first task.AuthTransaction
	r.okCall(index, family, CatExpiry, "submit-frictionless", func() (bool, error) {
		var err error
		first, err = local.SubmitTransaction(submitRequest(idOne, deviceOne, 4000, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatExpiry, "request-frictionless", func() (bool, error) {
		var err error
		first, err = local.RequestAuthentication(idOne)
		return err == nil, err
	})
	local.SetNow(mixedClock.Add(5 * time.Minute))
	expiredPresent := presentRequest(first.AuthValue, idOne, 4000, "EUR")
	r.rejectCall(index, family, CatExpiry, "present-at-request-ttl-boundary", func() (bool, error) {
		result, err := local.Present(expiredPresent)
		return result.Accepted, err
	})
	r.rejectCall(index, family, CatExpiry, "present-after-expiry-invalidated", func() (bool, error) {
		result, err := local.Present(expiredPresent)
		return result.Accepted, err
	})

	local.SetNow(mixedClock)
	idTwo := fmt.Sprintf("exp-%05d-tx2", index)
	r.okCall(index, family, CatExpiry, "submit-challenge", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idTwo, deviceOne, 9000, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatExpiry, "request-challenge", func() (bool, error) {
		_, err := local.RequestAuthentication(idTwo)
		return err == nil, err
	})
	var challenge task.Challenge
	r.okCall(index, family, CatExpiry, "challenge-of", func() (bool, error) {
		var found bool
		challenge, found = local.ChallengeOf(idTwo)
		return found, nil
	})
	local.SetNow(mixedClock.Add(2 * time.Minute))
	r.rejectCall(index, family, CatExpiry, "complete-at-challenge-window-boundary", func() (bool, error) {
		_, err := local.CompleteChallenge(idTwo, challenge.Value)
		return err == nil, err
	})
	r.rejectCall(index, family, CatExpiry, "complete-after-challenge-terminated", func() (bool, error) {
		_, err := local.CompleteChallenge(idTwo, challenge.Value)
		return err == nil, err
	})
	r.okCall(index, family, CatExpiry, "terminal-status-read", func() (bool, error) {
		transaction, found := local.Transaction(idTwo)
		return found && transaction.Status == task.StatusTerminated, nil
	})
}

func (r *runner) scenarioDeviceLimit(index int) {
	family := FamilyDeviceLimit
	local := newLocalAcceptanceFlow(2)
	device := fmt.Sprintf("device-limit-%05d", index)
	otherDevice := fmt.Sprintf("device-limit-other-%05d", index)
	idOne := fmt.Sprintf("dev-%05d-tx1", index)
	idTwo := fmt.Sprintf("dev-%05d-tx2", index)
	idThree := fmt.Sprintf("dev-%05d-tx3", index)
	idFour := fmt.Sprintf("dev-%05d-tx4", index)
	idFive := fmt.Sprintf("dev-%05d-tx5", index)
	idSix := fmt.Sprintf("dev-%05d-tx6", index)

	r.okCall(index, family, CatDevice, "submit-device-slot-1", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idOne, device, 4000, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatDevice, "submit-device-slot-2", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idTwo, device, 4100, "EUR"))
		return err == nil, err
	})
	r.rejectCall(index, family, CatDevice, "submit-device-slot-full", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idThree, device, 4200, "EUR"))
		return err == nil, err
	})
	r.okCall(index, family, CatDevice, "submit-other-device", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idFour, otherDevice, 4300, "EUR"))
		return err == nil, err
	})

	var first task.AuthTransaction
	r.okCall(index, family, CatDevice, "request-tx1", func() (bool, error) {
		var err error
		first, err = local.RequestAuthentication(idOne)
		return err == nil, err
	})
	r.okCall(index, family, CatDevice, "consume-tx1-releases-slot", func() (bool, error) {
		result, err := local.Present(presentRequest(first.AuthValue, idOne, 4000, "EUR"))
		return result.Accepted, err
	})
	r.okCall(index, family, CatDevice, "submit-after-slot-release", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idFive, device, 4400, "EUR"))
		return err == nil, err
	})
	r.rejectCall(index, family, CatDevice, "submit-full-again", func() (bool, error) {
		_, err := local.SubmitTransaction(submitRequest(idSix, device, 4500, "EUR"))
		return err == nil, err
	})

	var second task.AuthTransaction
	r.okCall(index, family, CatDevice, "request-tx2", func() (bool, error) {
		var err error
		second, err = local.RequestAuthentication(idTwo)
		return err == nil, err
	})
	r.okCall(index, family, CatDevice, "consume-tx2", func() (bool, error) {
		result, err := local.Present(presentRequest(second.AuthValue, idTwo, 4100, "EUR"))
		return result.Accepted, err
	})
}
