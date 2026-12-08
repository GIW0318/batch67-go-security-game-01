package task

import (
	"errors"
	"fmt"
	. "gsb/batch67-go-game-other-02"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func stressConfig(maxPending int) AttestationConfig {
	return AttestationConfig{
		MaxClockSkewSec: 5,
		ResultTTLSec:    30,
		MaxPending:      maxPending,
		MinScore:        0,
		MaxScore:        100,
	}
}

func stressResult(matchID string, issuedAt int64) MatchResult {
	return MatchResult{
		MatchID:    matchID,
		ServerID:   "server-1",
		KeyVersion: 1,
		IssuedAt:   issuedAt,
		Players:    []string{"p1", "p2"},
		Scores:     map[string]int{"p1": 10, "p2": 20},
		Nonce:      "nonce-" + matchID,
	}
}

func TestSameLengthSignatureTamperRejected(t *testing.T) {
	a := NewMatchResultAttestation(stressConfig(16))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	result := stressResult("match-1", 1000)
	result.Signature = SignResult(result, "secret-1")
	tampered := []byte(result.Signature)
	if tampered[len(tampered)-1] == '0' {
		tampered[len(tampered)-1] = '1'
	} else {
		tampered[len(tampered)-1] = '0'
	}
	result.Signature = string(tampered)
	if _, err := a.SubmitResult(result, 1000); !errors.Is(err, ErrSignatureMismatch) {
		t.Fatalf("same-length tamper error = %v, want ErrSignatureMismatch", err)
	}
}

func TestSignatureBindsPlayerSet(t *testing.T) {
	a := NewMatchResultAttestation(stressConfig(16))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	result := stressResult("match-1", 1000)
	result.Signature = SignResult(result, "secret-1")
	result.Players = []string{"p1", "attacker"}
	result.Scores = map[string]int{"p1": 10, "attacker": 99}
	if _, err := a.SubmitResult(result, 1000); !errors.Is(err, ErrSignatureMismatch) {
		t.Fatalf("replaced player set error = %v, want ErrSignatureMismatch", err)
	}
}

func TestConcurrentMatchesSettleExactlyOnce(t *testing.T) {
	const (
		matches = 256
		workers = 64
		repeats = 4
	)
	a := NewMatchResultAttestation(stressConfig(matches))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	results := make([]MatchResult, matches)
	for i := range results {
		results[i] = stressResult(fmt.Sprintf("match-%03d", i), 1000)
		results[i].Signature = SignResult(results[i], "secret-1")
	}

	start := make(chan struct{})
	errorsCh := make(chan error, matches*workers*repeats)
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for repeat := 0; repeat < repeats; repeat++ {
				for i := range results {
					_, err := a.SubmitResult(results[i], 1000)
					if err == nil {
						accepted.Add(1)
						continue
					}
					errorsCh <- err
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errorsCh)

	for err := range errorsCh {
		if !errors.Is(err, ErrDuplicateResult) {
			t.Fatalf("concurrent submission error = %v, want ErrDuplicateResult", err)
		}
	}
	if got := accepted.Load(); got != matches {
		t.Fatalf("accepted = %d, want %d", got, matches)
	}
	if pending := a.Pending(); pending != matches {
		t.Fatalf("pending = %d, want %d", pending, matches)
	}
	for i := 0; i < matches; i++ {
		if _, ok := a.Result(results[i].MatchID); !ok {
			t.Fatalf("missing settlement for %s", results[i].MatchID)
		}
	}
	stats := a.Stats()
	wantSubmitted := matches * workers * repeats
	if stats.Submitted != wantSubmitted || stats.Settled != matches || stats.Rejected != wantSubmitted-matches ||
		stats.Replays != wantSubmitted-matches {
		t.Fatalf("stats = %+v, want submitted=%d settled=%d rejected/replays=%d", stats, wantSubmitted, matches, wantSubmitted-matches)
	}
}

func TestConcurrentOldKeyRejectedAfterRotation(t *testing.T) {
	const workers = 64
	a := NewMatchResultAttestation(stressConfig(16))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	oldResult := stressResult("old-match", 1000)
	oldResult.Signature = SignResult(oldResult, "secret-1")
	if _, err := a.RotateKey("server-1", "secret-2"); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	errorsCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := a.SubmitResult(oldResult, 1000)
			errorsCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if !errors.Is(err, ErrKeyVersion) {
			t.Fatalf("old-key submission error = %v, want ErrKeyVersion", err)
		}
	}
	if pending := a.Pending(); pending != 0 {
		t.Fatalf("old-key submissions changed pending to %d", pending)
	}
}

func TestExpiryAndFutureSkewBoundaries(t *testing.T) {
	a := NewMatchResultAttestation(stressConfig(8))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		matchID string
		issued  int64
		now     int64
		wantErr error
	}{
		{"age-exact", 970, 1000, nil},
		{"age-over", 969, 1000, ErrResultExpired},
		{"future-exact", 1005, 1000, nil},
		{"future-over", 1006, 1000, ErrResultExpired},
	}
	for _, tc := range cases {
		tc := tc
		select {
		case <-time.After(0):
		default:
		}
		t.Run(tc.matchID, func(t *testing.T) {
			result := stressResult(tc.matchID, tc.issued)
			result.Signature = SignResult(result, "secret-1")
			_, err := a.SubmitResult(result, tc.now)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPendingHardLimitAndThirtySecondCleanup(t *testing.T) {
	const limit = 4096
	a := NewMatchResultAttestation(stressConfig(limit + 1))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	results := make([]MatchResult, limit+1)
	for i := range results {
		results[i] = stressResult(fmt.Sprintf("cap-%04d", i), 1000)
		results[i].Signature = SignResult(results[i], "secret-1")
	}
	for i := 0; i < limit; i++ {
		if _, err := a.SubmitResult(results[i], 1000); err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
	}
	if _, err := a.SubmitResult(results[limit], 1000); !errors.Is(err, ErrPendingFull) {
		t.Fatalf("over-cap error = %v, want ErrPendingFull", err)
	}
	if pending := a.Pending(); pending != limit {
		t.Fatalf("pending = %d, want hard limit %d", pending, limit)
	}
	if removed := a.PurgeExpired(1030); removed != limit {
		t.Fatalf("cleanup at exact TTL removed %d, want %d", removed, limit)
	}
	if pending := a.Pending(); pending != 0 {
		t.Fatalf("pending after cleanup = %d, want 0", pending)
	}
	if stats := a.Stats(); stats.Purged != limit {
		t.Fatalf("purged stat = %d, want %d", stats.Purged, limit)
	}
}

func TestDuplicateSurvivesSettlementPurge(t *testing.T) {
	a := NewMatchResultAttestation(stressConfig(4))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	result := stressResult("match-1", 1000)
	result.Signature = SignResult(result, "secret-1")
	if _, err := a.SubmitResult(result, 1000); err != nil {
		t.Fatal(err)
	}
	if removed := a.PurgeExpired(1030); removed != 1 {
		t.Fatalf("purge removed %d, want 1", removed)
	}
	if _, err := a.SubmitResult(result, 1030); !errors.Is(err, ErrDuplicateResult) {
		t.Fatalf("post-purge replay error = %v, want ErrDuplicateResult", err)
	}
}

func TestSettlementIsolationAndSnapshotRestore(t *testing.T) {
	a := NewMatchResultAttestation(stressConfig(4))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	result := stressResult("match-1", 1000)
	result.Signature = SignResult(result, "secret-1")
	settled, err := a.SubmitResult(result, 1000)
	if err != nil {
		t.Fatal(err)
	}
	result.Players[0] = "mutated-input"
	result.Scores["p1"] = 99
	settled.Scores["p2"] = 99
	stored, ok := a.Result("match-1")
	if !ok || stored.Players[0] != "p1" || stored.Scores["p1"] != 10 || stored.Scores["p2"] != 20 {
		t.Fatalf("stored settlement was aliased to caller data: %+v", stored)
	}
	duplicate := stressResult("match-1", 1000)
	duplicate.Signature = SignResult(duplicate, "secret-1")

	data, err := a.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := NewMatchResultAttestation(stressConfig(4))
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.SubmitResult(duplicate, 1010); !errors.Is(err, ErrDuplicateResult) {
		t.Fatalf("restored duplicate error = %v, want ErrDuplicateResult", err)
	}
	if _, err := restored.RotateKey("server-1", "secret-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.SubmitResult(duplicate, 1010); !errors.Is(err, ErrKeyVersion) {
		t.Fatalf("restored old-key error = %v, want ErrKeyVersion", err)
	}
	if err := restored.Restore(append(data, []byte(" trailing")...)); !errors.Is(err, ErrBadSnapshot) {
		t.Fatalf("trailing snapshot error = %v, want ErrBadSnapshot", err)
	}
	if storedAfterFailedRestore, ok := restored.Result("match-1"); !ok || storedAfterFailedRestore.MatchID != "match-1" {
		t.Fatal("failed restore dropped existing state")
	}
}

func TestSubmitLatencyP99UnderConcurrency(t *testing.T) {
	if raceDetectorEnabled {
		t.Skip("race detector instrumentation invalidates the production latency budget")
	}
	const submissions = 4096
	a := NewMatchResultAttestation(stressConfig(4096))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	results := make([]MatchResult, submissions)
	for i := range results {
		results[i] = stressResult(fmt.Sprintf("latency-%04d", i), 1000)
		results[i].Signature = SignResult(results[i], "secret-1")
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	durations := make([]time.Duration, submissions)
	start := make(chan struct{})
	for worker := 0; worker < 64; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for {
				index := int(next.Add(1) - 1)
				if index >= submissions {
					return
				}
				begin := time.Now()
				_, err := a.SubmitResult(results[index], 1000)
				durations[index] = time.Since(begin)
				if err != nil {
					t.Errorf("latency submission %d: %v", index, err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(len(durations)*99)/100-1]
	if p99 > 4*time.Millisecond {
		t.Fatalf("p99 verification latency = %s, want <= 4ms", p99)
	}
	t.Logf("p99 verification latency = %s", p99)
}

func TestZeroValueAndMalformedSnapshotsAreSafe(t *testing.T) {
	var a MatchResultAttestation
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatal(err)
	}
	badInputs := []MatchResult{
		{},
		{MatchID: "blank-server", KeyVersion: 1},
		{MatchID: "blank-players", ServerID: "server-1", KeyVersion: 1, IssuedAt: 1000},
		{MatchID: "nil-scores", ServerID: "server-1", KeyVersion: 1, IssuedAt: 1000, Players: []string{"p1"}},
		{MatchID: "bad-key", ServerID: "server-1", KeyVersion: 2, IssuedAt: 1000, Players: []string{"p1"}, Scores: map[string]int{"p1": 0}},
	}
	for _, result := range badInputs {
		if _, err := a.SubmitResult(result, 1000); err == nil {
			t.Fatalf("malformed result accepted: %+v", result)
		}
	}
	extreme := stressResult("extreme-time", 1000)
	extreme.Signature = SignResult(extreme, "secret-1")
	if _, err := a.SubmitResult(extreme, 1<<63-1); !errors.Is(err, ErrResultExpired) {
		t.Fatalf("extreme clock error = %v, want ErrResultExpired", err)
	}

	for i := 0; i < 100; i++ {
		payload := []byte(fmt.Sprintf("%d-not-a-snapshot-%d", i, i*i))
		if err := a.Restore(payload); !errors.Is(err, ErrBadSnapshot) {
			t.Fatalf("malformed snapshot %d error = %v, want ErrBadSnapshot", i, err)
		}
	}
	if _, ok := a.ServerInfo("server-1"); !ok {
		t.Fatal("malformed restores dropped the server registry")
	}
}

func BenchmarkSubmitResultVerification(b *testing.B) {
	a := NewMatchResultAttestation(stressConfig(4096))
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%4096 == 0 {
			a.PurgeExpired(1031)
		}
		result := stressResult(fmt.Sprintf("bench-%d", i), 1000)
		result.Signature = SignResult(result, "secret-1")
		if _, err := a.SubmitResult(result, 1000); err != nil {
			b.Fatal(err)
		}
	}
}
