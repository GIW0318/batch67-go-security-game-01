package task

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"gsb/batch67-go-safety-auth-01/internal/srpwire"
)

const (
	srpSaltBytes         = 16
	srpHandshakeTTL      = 2 * time.Minute
	srpAbortTombstoneTTL = 10 * time.Minute
	srpAbortQueueCompact = 4096
	srpMaxSweepAged      = 16384
	srpServerPublicTry   = 16
)

func (e *SrpVerifierExchange) addAbortTombstoneLocked(id string, closedAt time.Time) {
	e.aborted[id] = closedAt
	e.abortedOrder = append(e.abortedOrder, id)
}

func cloneBytes(value []byte) []byte {
	if value == nil {
		return nil
	}
	cloned := make([]byte, len(value))
	copy(cloned, value)
	return cloned
}

func newHandshakeID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate handshake id: %w", err)
	}
	return "hs-" + hex.EncodeToString(raw), nil
}

func isActiveState(state SrpState) bool {
	return state == SrpClientPublicAccepted || state == SrpClientVerified
}

func isTerminalState(state SrpState) bool {
	return state == SrpReady || state == SrpFailed || state == SrpAborted
}

func (e *SrpVerifierExchange) releasePendingLocked(account string) {
	if e.pending[account] > 0 {
		e.pending[account]--
	}
}

func (e *SrpVerifierExchange) addFailureLocked(account string) {
	e.stats.Failures++
	if record := e.accounts[account]; record != nil {
		record.failedAttempts++
	}
}

// Register derives a new verifier generation for the account. Registering an
// account again retires the previous generation for new handshakes while
// preserving immutable material for handshakes already in flight.
func (e *SrpVerifierExchange) Register(account, password string) (Credential, error) {
	if strings.TrimSpace(account) == "" || password == "" {
		return Credential{}, ErrInvalidRequest
	}
	if e.groupErr != nil {
		return Credential{}, ErrGroupParams
	}

	saltRaw := make([]byte, srpSaltBytes)
	if _, err := rand.Read(saltRaw); err != nil {
		return Credential{}, fmt.Errorf("generate salt: %w", err)
	}
	salt := hex.EncodeToString(saltRaw)
	x := srpwire.PasswordX(salt, password)
	verifier := new(big.Int).Exp(e.group.Generator, x, e.group.Prime).String()

	e.mu.Lock()
	defer e.mu.Unlock()

	generation := 1
	if previous := e.accounts[account]; previous != nil {
		generation = previous.credential.Generation + 1
	}
	credential := Credential{
		Account:          account,
		Salt:             salt,
		Verifier:         verifier,
		GroupFingerprint: e.group.Fingerprint,
		Generation:       generation,
	}
	e.accounts[account] = &accountRecord{credential: credential}
	if e.generations[account] == nil {
		e.generations[account] = make(map[int]Credential)
	}
	e.generations[account][generation] = credential
	if e.bindings[account] == nil {
		e.bindings[account] = make(map[int][]byte)
	}
	e.bindings[account][generation] = srpwire.PasswordBinding(salt, password)
	e.stats.Accounts = len(e.accounts)
	return credential, nil
}

// BeginHandshake validates the terminal public value against the group and the
// registered generation, then issues the server public value and scrambling
// value. An admitted handshake consumes one current-epoch attempt.
func (e *SrpVerifierExchange) BeginHandshake(account string, generation int, clientPublic string, fingerprint string) (Handshake, error) {
	if strings.TrimSpace(account) == "" {
		return Handshake{}, ErrInvalidRequest
	}
	if e.groupErr != nil {
		return Handshake{}, ErrGroupParams
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now()
	e.sweepHandshakesLocked(now)

	accountRecord, ok := e.accounts[account]
	if !ok {
		return Handshake{}, ErrAccountNotFound
	}

	current := accountRecord.credential
	if generation != current.Generation {
		e.addFailureLocked(account)
		return Handshake{}, ErrGenerationStale
	}
	if fingerprint != current.GroupFingerprint {
		e.addFailureLocked(account)
		return Handshake{}, ErrVerificationFailed
	}
	clientValue, valid := srpwire.ParsePublic(clientPublic, e.group.Prime)
	if !valid {
		e.addFailureLocked(account)
		return Handshake{}, ErrVerificationFailed
	}

	epoch := e.epoch
	epochBudgets := e.attempts[account]
	if epochBudgets == nil {
		epochBudgets = make(map[int]int)
		e.attempts[account] = epochBudgets
	}
	usedAttempts := epochBudgets[epoch]
	if e.cfg.MaxHandshakes > 0 && usedAttempts >= e.cfg.MaxHandshakes {
		return Handshake{}, ErrBudgetExhausted
	}
	if e.cfg.MaxPending > 0 && e.pending[account] >= e.cfg.MaxPending {
		return Handshake{}, ErrPendingBudget
	}

	serverSecret, serverValue, err := e.generateServerPublicLocked(account, current.Verifier)
	if err != nil {
		return Handshake{}, err
	}
	clientText := clientValue.String()
	serverText := serverValue.String()
	scramblingRaw := srpwire.ScramblingU(clientText, serverText)
	scrambling := hex.EncodeToString(scramblingRaw)

	handshakeID, err := newHandshakeID()
	if err != nil {
		return Handshake{}, err
	}

	handshake := Handshake{
		ID:           handshakeID,
		Account:      account,
		Generation:   generation,
		ClientPublic: clientText,
		ServerPublic: serverText,
		Scrambling:   scrambling,
		State:        SrpClientPublicAccepted,
		Epoch:        epoch,
	}
	e.handshakes[handshakeID] = &handshakeRecord{
		handshake:    handshake,
		serverSecret: serverSecret,
		createdAt:    now,
	}
	epochBudgets[epoch] = usedAttempts + 1
	e.pending[account]++
	e.stats.Handshakes++
	return handshake, nil
}

func (e *SrpVerifierExchange) generateServerPublicLocked(account, verifierText string) (*big.Int, *big.Int, error) {
	prime := e.group.Prime
	generator := e.group.Generator
	verifier, ok := new(big.Int).SetString(verifierText, 10)
	if !ok || verifier.Sign() <= 0 || verifier.Cmp(prime) >= 0 {
		return nil, nil, ErrGroupParams
	}
	k := srpwire.GroupK(e.group)
	kVerifier := new(big.Int).Mul(k, verifier)
	kVerifier.Mod(kVerifier, prime)

	for attempt := 0; attempt < srpServerPublicTry; attempt++ {
		var serverSecret *big.Int
		var err error
		if attempt < srpServerPublicTry/2 {
			serverSecret, err = srpwire.RandomScalar()
			if err != nil {
				return nil, nil, fmt.Errorf("generate server secret: %w", err)
			}
		} else {
			serverSecret = big.NewInt(int64(attempt - srpServerPublicTry/2 + 1))
		}
		generatorPublic := new(big.Int).Exp(generator, serverSecret, prime)
		serverValue := new(big.Int).Add(generatorPublic, kVerifier)
		serverValue.Mod(serverValue, prime)
		serverText := serverValue.String()
		if _, valid := srpwire.ParsePublic(serverText, prime); valid && !e.serverPublicInUseLocked(account, serverText) {
			return serverSecret, serverValue, nil
		}
	}
	return nil, nil, ErrGroupParams
}

func (e *SrpVerifierExchange) serverPublicInUseLocked(account, serverPublic string) bool {
	for _, record := range e.handshakes {
		if record.handshake.Account == account &&
			record.handshake.ServerPublic == serverPublic &&
			isActiveState(record.handshake.State) {
			return true
		}
	}
	return false
}

// ClientProof builds the terminal proof from the password, the client secret
// and the handshake transcript. It is deterministic and does not mutate the
// server handshake record.
func (e *SrpVerifierExchange) ClientProof(handshakeID, password, clientSecret string) ([]byte, error) {
	if handshakeID == "" || password == "" {
		return nil, ErrInvalidRequest
	}
	if e.groupErr != nil {
		return nil, ErrGroupParams
	}

	e.mu.Lock()
	record, ok := e.handshakes[handshakeID]
	if !ok {
		e.mu.Unlock()
		return nil, ErrHandshakeNotFound
	}
	handshake := record.handshake
	credential, ok := e.generations[handshake.Account][handshake.Generation]
	e.mu.Unlock()
	if !ok {
		return nil, ErrHandshakeNotFound
	}

	_, clientProof, _, err := srpwire.ClientMaterial(
		e.group,
		credential.Account,
		credential.Salt,
		credential.GroupFingerprint,
		handshake.ClientPublic,
		handshake.ServerPublic,
		handshake.Scrambling,
		password,
		clientSecret,
	)
	if err != nil {
		if errors.Is(err, srpwire.ErrMalformedScalar) {
			return nil, ErrInvalidRequest
		}
		return nil, ErrStateViolation
	}
	return clientProof, nil
}

// VerifyClient checks the terminal proof in constant time and returns the
// server proof when it matches.
func (e *SrpVerifierExchange) VerifyClient(handshakeID string, proof []byte) ([]byte, error) {
	if handshakeID == "" {
		return nil, ErrHandshakeNotFound
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	record, ok := e.handshakes[handshakeID]
	if !ok {
		return nil, ErrHandshakeNotFound
	}
	handshake := record.handshake

	if len(proof) == 0 {
		e.failClientProofLocked(record)
		return nil, ErrVerificationFailed
	}

	switch handshake.State {
	case SrpClientVerified:
		if subtle.ConstantTimeCompare(proof, record.handshake.ClientProof) == 1 {
			return cloneBytes(record.handshake.ServerProof), nil
		}
		e.addFailureLocked(handshake.Account)
		return nil, ErrVerificationFailed
	case SrpReady:
		if subtle.ConstantTimeCompare(proof, record.handshake.ClientProof) == 1 {
			return cloneBytes(record.handshake.ServerProof), nil
		}
		e.addFailureLocked(handshake.Account)
		return nil, ErrVerificationFailed
	case SrpFailed:
		e.addFailureLocked(handshake.Account)
		return nil, ErrVerificationFailed
	case SrpAborted:
		return nil, ErrStateViolation
	case SrpClientPublicAccepted:
		// Continue with cryptographic verification.
	default:
		return nil, ErrStateViolation
	}

	credential, ok := e.generations[handshake.Account][handshake.Generation]
	if !ok {
		return nil, ErrHandshakeNotFound
	}
	credentialBinding := e.bindings[handshake.Account][handshake.Generation]
	sessionKey, expectedClientProof, serverProof, err := srpwire.ServerMaterial(
		e.group,
		credentialBinding,
		credential.Account,
		credential.Salt,
		credential.GroupFingerprint,
		credential.Verifier,
		handshake.ClientPublic,
		handshake.ServerPublic,
		handshake.Scrambling,
		record.serverSecret,
	)
	if err != nil {
		return nil, ErrVerificationFailed
	}

	if subtle.ConstantTimeCompare(proof, expectedClientProof) != 1 {
		e.failClientProofLocked(record)
		return nil, ErrVerificationFailed
	}

	record.handshake.State = SrpClientVerified
	record.handshake.ClientProof = cloneBytes(proof)
	record.handshake.ServerProof = cloneBytes(serverProof)
	record.sessionKey = cloneBytes(sessionKey)
	return cloneBytes(serverProof), nil
}

func (e *SrpVerifierExchange) failClientProofLocked(record *handshakeRecord) {
	record.handshake.ClientProof = cloneBytes(record.handshake.ClientProof)
	if record.handshake.State == SrpClientPublicAccepted {
		record.handshake.State = SrpFailed
		record.finishedAt = time.Now()
		e.releasePendingLocked(record.handshake.Account)
	}
	e.addFailureLocked(record.handshake.Account)
}

// VerifyServer checks the server proof of one handshake and makes the session
// key readable after the mutual proof step completes.
func (e *SrpVerifierExchange) VerifyServer(handshakeID string, proof []byte) error {
	if handshakeID == "" {
		return ErrHandshakeNotFound
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	record, ok := e.handshakes[handshakeID]
	if !ok {
		return ErrHandshakeNotFound
	}
	handshake := record.handshake

	switch handshake.State {
	case SrpClientVerified:
		if len(proof) == 0 || subtle.ConstantTimeCompare(proof, record.handshake.ServerProof) != 1 {
			record.handshake.State = SrpFailed
			record.finishedAt = time.Now()
			e.releasePendingLocked(handshake.Account)
			e.addFailureLocked(handshake.Account)
			return ErrVerificationFailed
		}
		record.handshake.State = SrpReady
		record.handshake.ServerProof = cloneBytes(proof)
		record.finishedAt = time.Now()
		e.releasePendingLocked(handshake.Account)
		e.stats.Sessions++
		return nil
	case SrpReady:
		if subtle.ConstantTimeCompare(proof, record.handshake.ServerProof) == 1 {
			return nil
		}
		e.addFailureLocked(handshake.Account)
		return ErrVerificationFailed
	case SrpFailed:
		return ErrVerificationFailed
	case SrpClientPublicAccepted, SrpAborted:
		return ErrStateViolation
	default:
		return ErrStateViolation
	}
}

// SessionKey returns a copy of the derived session key of a ready handshake.
func (e *SrpVerifierExchange) SessionKey(handshakeID string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	record, ok := e.handshakes[handshakeID]
	if !ok {
		return nil, ErrHandshakeNotFound
	}
	if record.handshake.State != SrpReady || len(record.sessionKey) == 0 {
		return nil, ErrNotReady
	}
	return cloneBytes(record.sessionKey), nil
}

// Handshake returns a copy of one handshake record.
func (e *SrpVerifierExchange) Handshake(handshakeID string) (Handshake, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	record, ok := e.handshakes[handshakeID]
	if !ok {
		return Handshake{}, false
	}
	result := record.handshake
	result.ClientProof = cloneBytes(record.handshake.ClientProof)
	result.ServerProof = cloneBytes(record.handshake.ServerProof)
	return result, true
}

// Abort closes one handshake and releases its pending slot. Repeated aborts
// for the same ID are accepted even after the record has been reclaimed.
func (e *SrpVerifierExchange) Abort(handshakeID string) error {
	if handshakeID == "" {
		return ErrHandshakeNotFound
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now()
	record, exists := e.handshakes[handshakeID]
	if !exists {
		if _, closed := e.aborted[handshakeID]; closed {
			return nil
		}
		return ErrHandshakeNotFound
	}

	account := record.handshake.Account
	if isActiveState(record.handshake.State) {
		e.releasePendingLocked(account)
	}
	record.handshake.State = SrpAborted
	record.finishedAt = now
	record.serverSecret = nil
	record.sessionKey = nil
	record.handshake.ClientProof = nil
	record.handshake.ServerProof = nil

	delete(e.handshakes, handshakeID)
	e.addAbortTombstoneLocked(handshakeID, now)
	e.pruneRetiredGenerationsLocked()
	return nil
}

// UnlockAccount clears the current-epoch attempt budget of one account.
func (e *SrpVerifierExchange) UnlockAccount(account string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.accounts[account]; !ok {
		return ErrAccountNotFound
	}
	if budgets := e.attempts[account]; budgets != nil {
		delete(budgets, e.epoch)
	}
	if record := e.accounts[account]; record != nil {
		record.failedAttempts = 0
	}
	e.stats.Unlocks++
	return nil
}

// sweepHandshakesLocked reclaims old transcripts. Active records older than
// the TTL also release their pending slot before deletion so counters cannot
// leak when a client disappears without calling Abort.
func (e *SrpVerifierExchange) sweepHandshakesLocked(now time.Time) {
	for id, record := range e.handshakes {
		age := now.Sub(record.createdAt)
		if age < srpHandshakeTTL {
			continue
		}
		if isActiveState(record.handshake.State) {
			e.releasePendingLocked(record.handshake.Account)
		}
		delete(e.handshakes, id)
		e.addAbortTombstoneLocked(id, now)
	}

	if len(e.handshakes) > srpMaxSweepAged {
		type agedHandshake struct {
			id        string
			createdAt time.Time
		}
		aged := make([]agedHandshake, 0, len(e.handshakes))
		for id, record := range e.handshakes {
			aged = append(aged, agedHandshake{id: id, createdAt: record.createdAt})
		}
		sort.Slice(aged, func(i, j int) bool {
			return aged[i].createdAt.Before(aged[j].createdAt)
		})
		excess := len(e.handshakes) - srpMaxSweepAged
		for i := 0; i < excess && i < len(aged); i++ {
			id := aged[i].id
			record := e.handshakes[id]
			if isActiveState(record.handshake.State) {
				e.releasePendingLocked(record.handshake.Account)
			}
			delete(e.handshakes, id)
			e.addAbortTombstoneLocked(id, now)
		}
	}

	e.pruneAbortedLocked(now)
	e.pruneRetiredGenerationsLocked()
}

func (e *SrpVerifierExchange) pruneAbortedLocked(now time.Time) {
	for e.abortedHead < len(e.abortedOrder) {
		id := e.abortedOrder[e.abortedHead]
		closedAt, exists := e.aborted[id]
		if !exists {
			e.abortedHead++
			continue
		}
		if now.Sub(closedAt) < srpAbortTombstoneTTL {
			break
		}
		delete(e.aborted, id)
		e.abortedHead++
	}
	if e.abortedHead >= srpAbortQueueCompact && e.abortedHead*2 >= len(e.abortedOrder) {
		e.abortedOrder = append([]string(nil), e.abortedOrder[e.abortedHead:]...)
		e.abortedHead = 0
	}
}

func (e *SrpVerifierExchange) pruneRetiredGenerationsLocked() {
	referencedGenerations := make(map[string]map[int]struct{})
	for _, record := range e.handshakes {
		account := record.handshake.Account
		generations, ok := referencedGenerations[account]
		if !ok {
			generations = make(map[int]struct{})
			referencedGenerations[account] = generations
		}
		generations[record.handshake.Generation] = struct{}{}
	}

	for account, generations := range e.generations {
		currentGeneration := 0
		if current := e.accounts[account]; current != nil {
			currentGeneration = current.credential.Generation
		}
		for generation := range generations {
			if generation == currentGeneration {
				continue
			}
			if referenced, ok := referencedGenerations[account]; ok {
				if _, inFlight := referenced[generation]; inFlight {
					continue
				}
			}
			delete(generations, generation)
			if bindings := e.bindings[account]; bindings != nil {
				delete(bindings, generation)
			}
		}
	}
}
