package main

import (
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-01"
)

func TestAccountStateKeepsNewestCredentialAfterOutOfOrderUpdates(t *testing.T) {
	state := &accountState{
		credential: impl.Credential{Account: "acct", Generation: 2},
		passwords:  map[int]string{2: "password-2"},
	}

	state.rememberCredential(impl.Credential{Account: "acct", Generation: 4}, "password-4")
	state.rememberCredential(impl.Credential{Account: "acct", Generation: 3}, "password-3")

	credential, password := state.snapshot()
	if credential.Generation != 4 || password != "password-4" {
		t.Fatalf("snapshot = generation %d password %q, want generation 4/password-4", credential.Generation, password)
	}
	if got := state.passwords[3]; got != "password-3" {
		t.Fatalf("out-of-order password for generation 3 = %q", got)
	}
}

func TestAccountStateConcurrentUpdatesConvergeToNewestGeneration(t *testing.T) {
	state := &accountState{
		credential: impl.Credential{Account: "acct"},
		passwords:  make(map[int]string),
	}

	const workers = 32
	var wg sync.WaitGroup
	for generation := 1; generation <= workers; generation++ {
		wg.Add(1)
		go func(generation int) {
			defer wg.Done()
			state.rememberCredential(
				impl.Credential{Account: "acct", Generation: generation},
				fmt.Sprintf("password-%d", generation),
			)
		}(generation)
	}
	wg.Wait()

	credential, password := state.snapshot()
	if credential.Generation != workers || password != fmt.Sprintf("password-%d", workers) {
		t.Fatalf("converged snapshot = generation %d password %q, want %d", credential.Generation, password, workers)
	}
	for generation := 1; generation <= workers; generation++ {
		if state.passwords[generation] != fmt.Sprintf("password-%d", generation) {
			t.Fatalf("missing password for generation %d", generation)
		}
	}
}
