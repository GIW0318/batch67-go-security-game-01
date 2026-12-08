package task

import (
	"encoding/json"
	"math/big"
	"time"

	"gsb/batch67-go-safety-auth-01/internal/srpwire"
)

const srpSnapshotMagic = "gsb/batch67-go-safety-auth-01/srp-snapshot/v1"
const srpSnapshotVersion = 1

type srpSnapshotData struct {
	Magic              string                        `json:"magic"`
	Version            int                           `json:"version"`
	Epoch              int                           `json:"epoch"`
	Stats              SrpStats                      `json:"stats"`
	Accounts           map[string]Credential         `json:"accounts"`
	Generations        map[string]map[int]Credential `json:"generations"`
	CredentialBindings map[string]map[int][]byte     `json:"credentialBindings"`
	Attempts           map[string]map[int]int        `json:"attempts"`
	AccountFailures    map[string]int                `json:"accountFailures"`
}

// Snapshot exports verifiers, generations, attempt counters, failure counts
// and the epoch in one versioned JSON document.
func (e *SrpVerifierExchange) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	snapshot := srpSnapshotData{
		Magic:              srpSnapshotMagic,
		Version:            srpSnapshotVersion,
		Epoch:              e.epoch,
		Stats:              e.stats,
		Accounts:           make(map[string]Credential, len(e.accounts)),
		Generations:        make(map[string]map[int]Credential, len(e.generations)),
		CredentialBindings: make(map[string]map[int][]byte, len(e.bindings)),
		Attempts:           make(map[string]map[int]int, len(e.attempts)),
		AccountFailures:    make(map[string]int, len(e.accounts)),
	}
	for account, record := range e.accounts {
		snapshot.Accounts[account] = record.credential
		snapshot.AccountFailures[account] = record.failedAttempts
	}
	for account, generations := range e.generations {
		copied := make(map[int]Credential, len(generations))
		for generation, credential := range generations {
			copied[generation] = credential
		}
		snapshot.Generations[account] = copied
	}
	for account, bindings := range e.bindings {
		copied := make(map[int][]byte, len(bindings))
		for generation, binding := range bindings {
			copied[generation] = cloneBytes(binding)
		}
		snapshot.CredentialBindings[account] = copied
	}
	for account, epochs := range e.attempts {
		copied := make(map[int]int, len(epochs))
		for epoch, used := range epochs {
			copied[epoch] = used
		}
		snapshot.Attempts[account] = copied
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole registry state from a validated snapshot. All
// validation happens before the live maps are replaced, so a malformed snapshot
// leaves the current registry intact.
func (e *SrpVerifierExchange) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot srpSnapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != srpSnapshotMagic || snapshot.Version != srpSnapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.Accounts == nil || snapshot.Generations == nil || snapshot.Attempts == nil {
		return ErrBadSnapshot
	}
	if snapshot.CredentialBindings == nil {
		snapshot.CredentialBindings = make(map[string]map[int][]byte)
	}

	for account, credential := range snapshot.Accounts {
		if !validSnapshotCredential(account, credential, e.group) {
			return ErrBadSnapshot
		}
	}
	for account, generations := range snapshot.Generations {
		current, ok := snapshot.Accounts[account]
		if !ok {
			return ErrBadSnapshot
		}
		for generation, credential := range generations {
			if generation <= 0 || credential.Generation != generation {
				return ErrBadSnapshot
			}
			if !validSnapshotCredential(account, credential, e.group) {
				return ErrBadSnapshot
			}
		}
		if _, ok := generations[current.Generation]; !ok {
			return ErrBadSnapshot
		}
	}
	for account, epochs := range snapshot.Attempts {
		if _, ok := snapshot.Accounts[account]; !ok {
			return ErrBadSnapshot
		}
		for _, used := range epochs {
			if used < 0 {
				return ErrBadSnapshot
			}
		}
	}
	for account, failures := range snapshot.AccountFailures {
		if _, ok := snapshot.Accounts[account]; !ok || failures < 0 {
			return ErrBadSnapshot
		}
	}

	accounts := make(map[string]*accountRecord, len(snapshot.Accounts))
	for account, credential := range snapshot.Accounts {
		accounts[account] = &accountRecord{
			credential:     credential,
			failedAttempts: snapshot.AccountFailures[account],
		}
	}
	generations := make(map[string]map[int]Credential, len(snapshot.Generations))
	for account, stored := range snapshot.Generations {
		copied := make(map[int]Credential, len(stored))
		for generation, credential := range stored {
			copied[generation] = credential
		}
		generations[account] = copied
	}
	bindings := make(map[string]map[int][]byte, len(snapshot.CredentialBindings))
	for account, stored := range snapshot.CredentialBindings {
		copied := make(map[int][]byte, len(stored))
		for generation, binding := range stored {
			copied[generation] = cloneBytes(binding)
		}
		bindings[account] = copied
	}
	attempts := make(map[string]map[int]int, len(snapshot.Attempts))
	for account, epochs := range snapshot.Attempts {
		copied := make(map[int]int, len(epochs))
		for epoch, used := range epochs {
			copied[epoch] = used
		}
		attempts[account] = copied
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.epoch = snapshot.Epoch
	e.stats = snapshot.Stats
	e.stats.Accounts = len(accounts)
	e.accounts = accounts
	e.generations = generations
	e.bindings = bindings
	e.attempts = attempts
	e.pending = make(map[string]int)
	e.handshakes = make(map[string]*handshakeRecord)
	e.aborted = make(map[string]time.Time)
	e.abortedOrder = nil
	e.abortedHead = 0
	return nil
}

func validSnapshotCredential(account string, credential Credential, group *srpwire.Group) bool {
	if account == "" || credential.Account != account || credential.Generation <= 0 {
		return false
	}
	if credential.Salt == "" || credential.Verifier == "" || credential.GroupFingerprint == "" {
		return false
	}
	if _, ok := new(big.Int).SetString(credential.Verifier, 10); !ok {
		return false
	}
	if group != nil && credential.GroupFingerprint != group.Fingerprint {
		return false
	}
	return true
}
