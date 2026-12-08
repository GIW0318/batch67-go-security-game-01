package verifygate_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-01"
)

func acceptanceConfig() impl.GradeConfig {
	return impl.GradeConfig{
		MaxPendingRequests:   1_000_000,
		MaxRequestsPerUser:   1_000_000,
		MaxRequestsPerBinary: 1_000_000,
		CooldownEpochs:       2,
		ElevatedLevel:        impl.LevelHigh,
		MaxTokens:            2_000_000,
		MaxObjects:           2_000_000,
	}
}

// seedLevelMatrixGate materializes tokens at every integrity grade through
// the public Snapshot/Restore path (CreateToken always mints Medium tokens),
// and labels every grade of object with both read-up policies.
func seedLevelMatrixGate(t *testing.T) (*impl.WindowsIntegrityGradeGate, []impl.Token, []impl.ObjectLabel) {
	t.Helper()
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	levels := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}
	tokens := make([]impl.Token, 0, len(levels))
	for i := range levels {
		tok, err := g.CreateToken(fmt.Sprintf("subject-%d", i), fmt.Sprintf("session-%d", i))
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
		tokens = append(tokens, tok)
	}
	objects := make([]impl.ObjectLabel, 0, len(levels)*2)
	for _, level := range levels {
		for _, readUp := range []bool{false, true} {
			id := fmt.Sprintf("obj-L%d-readup-%v", int(level), readUp)
			if err := g.RegisterObject(id, level, readUp); err != nil {
				t.Fatalf("RegisterObject(%s): %v", id, err)
			}
			obj, _ := g.Object(id)
			objects = append(objects, obj)
		}
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var full map[string]any
	if err := json.Unmarshal(data, &full); err != nil {
		t.Fatalf("full unmarshal: %v", err)
	}
	levelByID := make(map[string]int, len(tokens))
	for i, tok := range tokens {
		levelByID[tok.ID] = int(levels[i])
	}
	tokenArr := full["Tokens"].([]any)
	for i := range tokenArr {
		tokenMap := tokenArr[i].(map[string]any)
		tokenMap["Level"] = float64(levelByID[tokenMap["ID"].(string)])
	}
	patchedFull, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full patched: %v", err)
	}
	if err := g.Restore(patchedFull); err != nil {
		t.Fatalf("Restore patched levels: %v", err)
	}
	for i, want := range levels {
		got, ok := g.Token(tokens[i].ID)
		if !ok || got.Level != want {
			t.Fatalf("token %s level = %v ok=%v, want %v", tokens[i].ID, got.Level, ok, want)
		}
		tokens[i].Level = want
	}
	return g, tokens, objects
}

func oracleVerdict(subject, objectLevel impl.IntegrityLevel, access impl.AccessKind, granted, allowReadUp bool) (bool, string) {
	if !granted {
		return false, impl.AccessReasonNormalDenied
	}
	switch access {
	case impl.AccessWrite, impl.AccessCreate, impl.AccessDelete:
		if subject < objectLevel {
			return false, impl.AccessReasonWriteUp
		}
	case impl.AccessRead:
		if subject < objectLevel && !allowReadUp {
			return false, impl.AccessReasonReadUp
		}
	}
	return true, impl.AccessReasonAllowed
}

// TestAcceptanceMandatoryMatrix enforces the Goal-2 thresholds over every
// level pair, policy and access kind: write/create/delete up-level are 100%
// rejected with zero false allows when the normal permission is granted.
func TestAcceptanceMandatoryMatrix(t *testing.T) {
	g, tokens, objects := seedLevelMatrixGate(t)
	accessKinds := []impl.AccessKind{
		impl.AccessRead, impl.AccessWrite, impl.AccessCreate,
		impl.AccessDelete, impl.AccessExecute,
	}
	var falseAllows, writeUpAttempts int64
	for _, tok := range tokens {
		for _, obj := range objects {
			for _, access := range accessKinds {
				for _, granted := range []bool{false, true} {
					wantAllowed, wantReason := oracleVerdict(tok.Level, obj.Level, access, granted, obj.AllowReadUp)
					verdict, err := g.CheckAccess(tok.ID, obj.ID, access, granted)
					if err != nil {
						t.Fatalf("CheckAccess(%s,%s,%s,granted=%v): %v", tok.ID, obj.ID, access, granted, err)
					}
					if verdict.Allowed != wantAllowed || verdict.Reason != wantReason {
						t.Fatalf("verdict(%s L%d -> %s L%d readUp=%v %s granted=%v) = %+v, want allowed=%v reason=%s",
							tok.ID, tok.Level, obj.ID, obj.Level, obj.AllowReadUp, access, granted, verdict, wantAllowed, wantReason)
					}
					if granted && (access == impl.AccessWrite || access == impl.AccessCreate || access == impl.AccessDelete) && tok.Level < obj.Level {
						writeUpAttempts++
						if verdict.Allowed {
							falseAllows++
						}
					}
				}
			}
		}
	}
	if writeUpAttempts == 0 {
		t.Fatal("matrix produced no write-up attempts; harness is broken")
	}
	if falseAllows != 0 {
		t.Fatalf("false allows on write/create/delete up-level = %d over %d attempts", falseAllows, writeUpAttempts)
	}
	t.Logf("mandatory matrix OK: %d write-up attempts, 0 false allows", writeUpAttempts)
}

// TestAcceptancePublicHeadlineScenario reproduces the exact reported failure:
// a medium (low relative to the high object) subject holds write permission
// (granted=true) yet the write must be denied by mandatory policy.
func TestAcceptancePublicHeadlineScenario(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	tok, err := g.CreateToken("low-process", "session-x")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.RegisterObject("high-object", impl.LevelHigh, true); err != nil {
		t.Fatal(err)
	}
	for _, access := range []impl.AccessKind{impl.AccessWrite, impl.AccessCreate, impl.AccessDelete} {
		v, err := g.CheckAccess(tok.ID, "high-object", access, true)
		if err != nil {
			t.Fatal(err)
		}
		if v.Allowed || v.Reason != impl.AccessReasonWriteUp {
			t.Fatalf("%s with granted write = %+v; mandatory policy did not participate", access, v)
		}
	}
}

// TestAcceptanceTicketSingleIssuanceConcurrent storms one consent ticket from
// many goroutines and asserts exactly one token and one redeemed request.
func TestAcceptanceTicketSingleIssuanceConcurrent(t *testing.T) {
	for round := 0; round < 8; round++ {
		g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
		base, err := g.CreateToken("alice", "session-1")
		if err != nil {
			t.Fatal(err)
		}
		req, err := g.RequestElevation(base.ID, "/opt/installer", "install")
		if err != nil {
			t.Fatal(err)
		}
		const workers = 64
		var wg sync.WaitGroup
		var successes, consumed, other int64
		var successToken impl.Token
		var mu sync.Mutex
		barrier := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-barrier
				consent := "same-consent-ticket"
				if i%3 == 0 {
					consent = fmt.Sprintf("resubmit-%d", i)
				}
				tok, err := g.ApproveElevation(req.ID, consent)
				switch {
				case err == nil:
					atomic.AddInt64(&successes, 1)
					mu.Lock()
					successToken = tok
					mu.Unlock()
				case errors.Is(err, impl.ErrConsentConsumed):
					atomic.AddInt64(&consumed, 1)
				default:
					atomic.AddInt64(&other, 1)
				}
			}(i)
		}
		close(barrier)
		wg.Wait()
		if successes != 1 || consumed != workers-1 || other != 0 {
			t.Fatalf("round %d: successes=%d consumed=%d other=%d (want 1/%d/0)", round, successes, consumed, other, workers-1)
		}
		stats := g.Stats()
		if stats.Approved != 1 || stats.ElevationTokens != 1 || stats.Tokens != 2 || stats.Pending != 0 {
			t.Fatalf("round %d stats = %+v", round, stats)
		}
		if pending := g.PendingElevations(); len(pending) != 0 {
			t.Fatalf("round %d pending list still has %d requests", round, len(pending))
		}
		if successToken.ID == "" || successToken.ID == base.ID || successToken.Level != impl.LevelHigh ||
			successToken.LinkedToken != base.ID || successToken.ElevationFrom != req.ID || successToken.Session != "session-1" {
			t.Fatalf("success token = %+v, want linked high token bound to session-1", successToken)
		}
		original, ok := g.Token(base.ID)
		if !ok || original.Level != impl.LevelMedium {
			t.Fatalf("original token mutated: %+v ok=%v", original, ok)
		}
		if _, err := g.ApproveElevation(req.ID, "late-resubmit"); !errors.Is(err, impl.ErrConsentConsumed) {
			t.Fatalf("late resubmit error = %v, want ErrConsentConsumed", err)
		}
	}
}

// TestAcceptanceDenyApproveInterleaving races Deny against Approve on one
// request; exactly one terminal transition must win.
func TestAcceptanceDenyApproveInterleaving(t *testing.T) {
	for round := 0; round < 16; round++ {
		g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
		base, _ := g.CreateToken("bob", "session-2")
		req, err := g.RequestElevation(base.ID, "/bin/tool", "upgrade")
		if err != nil {
			t.Fatal(err)
		}
		const workers = 64
		var wg sync.WaitGroup
		var approved, deniedOK, notPending, otherErr int64
		barrier := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-barrier
				if i%2 == 0 {
					_, err := g.ApproveElevation(req.ID, "ticket-race")
					switch {
					case err == nil:
						atomic.AddInt64(&approved, 1)
					case errors.Is(err, impl.ErrRequestNotPending), errors.Is(err, impl.ErrConsentConsumed):
						atomic.AddInt64(&notPending, 1)
					default:
						atomic.AddInt64(&otherErr, 1)
					}
				} else {
					err := g.DenyElevation(req.ID)
					switch {
					case err == nil:
						atomic.AddInt64(&deniedOK, 1)
					case errors.Is(err, impl.ErrRequestNotPending):
						atomic.AddInt64(&notPending, 1)
					default:
						atomic.AddInt64(&otherErr, 1)
					}
				}
			}(i)
		}
		close(barrier)
		wg.Wait()
		if otherErr != 0 {
			t.Fatalf("round %d unexpected errors: %d", round, otherErr)
		}
		if approved+deniedOK != 1 {
			t.Fatalf("round %d terminal transitions approved=%d denied=%d, want exactly 1", round, approved, deniedOK)
		}
		stats := g.Stats()
		if stats.Approved+stats.Denied != 1 || stats.Pending != 0 {
			t.Fatalf("round %d stats = %+v", round, stats)
		}
	}
}

// TestAcceptanceElevationSessionBinding verifies the elevated token stays in
// the original session and processes enforce the binding.
func TestAcceptanceElevationSessionBinding(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	base, err := g.CreateToken("carol", "session-7")
	if err != nil {
		t.Fatal(err)
	}
	req, err := g.RequestElevation(base.ID, "/opt/installer", "elev")
	if err != nil {
		t.Fatal(err)
	}
	elevated, err := g.ApproveElevation(req.ID, "ticket-bound")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.LaunchProcess(elevated.ID, "/opt/app", "session-other"); !errors.Is(err, impl.ErrSessionMismatch) {
		t.Fatalf("cross-session launch = %v, want ErrSessionMismatch", err)
	}
	proc, err := g.LaunchProcess(elevated.ID, "/opt/app", "session-7")
	if err != nil {
		t.Fatal(err)
	}
	if proc.Level != impl.LevelHigh || proc.Session != "session-7" || proc.User != "carol" || proc.TokenID != elevated.ID {
		t.Fatalf("process = %+v", proc)
	}
	oldProc, err := g.LaunchProcess(base.ID, "/opt/old-app", "session-7")
	if err != nil {
		t.Fatal(err)
	}
	if oldProc.Level != impl.LevelMedium {
		t.Fatalf("old token process level = %v, want medium (token was not rewritten)", oldProc.Level)
	}
	if err := g.RegisterObject("secret", impl.LevelHigh, false); err != nil {
		t.Fatal(err)
	}
	oldVerdict, err := g.CheckAccess(base.ID, "secret", impl.AccessWrite, true)
	if err != nil || oldVerdict.Allowed {
		t.Fatalf("old token write after elevation = %+v err=%v, want still denied", oldVerdict, err)
	}
	newVerdict, err := g.CheckAccess(elevated.ID, "secret", impl.AccessWrite, true)
	if err != nil || !newVerdict.Allowed {
		t.Fatalf("elevated token write = %+v err=%v, want allowed", newVerdict, err)
	}
}

// TestAcceptanceFailedRestoreIsAtomic ensures malformed snapshots never mutate
// a live gate.
func TestAcceptanceFailedRestoreIsAtomic(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	tok, _ := g.CreateToken("dave", "s")
	if err := g.RegisterObject("o", impl.LevelHigh, false); err != nil {
		t.Fatal(err)
	}
	before := g.Stats()
	badSnapshots := [][]byte{
		nil,
		[]byte(""),
		[]byte("not json"),
		[]byte(`{"Config":{}}`),
		[]byte(`{"Config":{"MaxPendingRequests":1,"MaxRequestsPerUser":1,"MaxRequestsPerBinary":1,"CooldownEpochs":1,"ElevatedLevel":3,"MaxTokens":1,"MaxObjects":1},"Tokens":[{"ID":"t","Level":9}]}`),
	}
	for _, bad := range badSnapshots {
		if err := g.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) = %v, want ErrBadSnapshot", bad, err)
		}
	}
	after := g.Stats()
	if after != before {
		t.Fatalf("stats changed after failed restores: before=%+v after=%+v", before, after)
	}
	if got, ok := g.Token(tok.ID); !ok || got.User != "dave" {
		t.Fatalf("live state lost after failed restore: %+v ok=%v", got, ok)
	}
}

// TestAcceptanceConcurrentMixedStress runs a mixed lifecycle workload with an
// oracle on the stable seeded access matrix and checks exact counters.
func TestAcceptanceConcurrentMixedStress(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	const workers = 12
	const iterations = 500

	seedTokens := make([]impl.Token, workers)
	for w := 0; w < workers; w++ {
		tok, err := g.CreateToken(fmt.Sprintf("seed-user-%d", w), fmt.Sprintf("seed-session-%d", w))
		if err != nil {
			t.Fatal(err)
		}
		seedTokens[w] = tok
	}
	seedObjects := make([]impl.ObjectLabel, 0, 32)
	levels := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}
	for i := 0; i < 32; i++ {
		level := levels[i%4]
		id := fmt.Sprintf("seed-obj-%d", i)
		if err := g.RegisterObject(id, level, i%2 == 0); err != nil {
			t.Fatal(err)
		}
		obj, _ := g.Object(id)
		seedObjects = append(seedObjects, obj)
	}
	accessKinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete, impl.AccessExecute}

	var unexpected atomic.Int64
	var unexpectedMsg sync.Map
	var creates, registers, requests, approves, denies, launchesOK, mismatchRejects int64
	var wg sync.WaitGroup

	recordUnexpected := func(format string, args ...any) {
		n := unexpected.Add(1)
		if n <= 10 {
			unexpectedMsg.Store(fmt.Sprintf("issue-%d", n), fmt.Sprintf(format, args...))
		}
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(1000 + w)))
			ownedTokens := []impl.Token{seedTokens[w]}
			var pendingReqIDs []string
			for i := 0; i < iterations; i++ {
				switch rng.Intn(100) {
				case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
					20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39,
					40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54:
					tok := seedTokens[rng.Intn(len(seedTokens))]
					obj := seedObjects[rng.Intn(len(seedObjects))]
					access := accessKinds[rng.Intn(len(accessKinds))]
					granted := rng.Intn(10) < 8
					verdict, err := g.CheckAccess(tok.ID, obj.ID, access, granted)
					if err != nil {
						recordUnexpected("CheckAccess err: %v", err)
						return
					}
					wantAllowed, wantReason := oracleVerdict(tok.Level, obj.Level, access, granted, obj.AllowReadUp)
					if verdict.Allowed != wantAllowed || verdict.Reason != wantReason {
						recordUnexpected("oracle mismatch %+v want %s/%v", verdict, wantReason, wantAllowed)
						return
					}
				case 55, 56, 57, 58, 59, 60:
					tok, err := g.CreateToken(fmt.Sprintf("dyn-user-%d-%d", w, i), fmt.Sprintf("dyn-session-%d-%d", w, i))
					if err != nil {
						recordUnexpected("CreateToken: %v", err)
						return
					}
					ownedTokens = append(ownedTokens, tok)
					atomic.AddInt64(&creates, 1)
				case 61, 62, 63, 64, 65, 66:
					id := fmt.Sprintf("dyn-obj-%d-%d", w, i)
					err := g.RegisterObject(id, levels[rng.Intn(4)], rng.Intn(2) == 0)
					if err != nil {
						recordUnexpected("RegisterObject: %v", err)
						return
					}
					atomic.AddInt64(&registers, 1)
				case 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79:
					tok := ownedTokens[rng.Intn(len(ownedTokens))]
					req, err := g.RequestElevation(tok.ID, fmt.Sprintf("/bin/w%d-i%d", w, i), "stress")
					if err != nil {
						recordUnexpected("RequestElevation %s: %v", tok.ID, err)
						return
					}
					pendingReqIDs = append(pendingReqIDs, req.ID)
					atomic.AddInt64(&requests, 1)
				case 80, 81, 82, 83, 84, 85, 86, 87, 88, 89:
					if len(pendingReqIDs) == 0 {
						continue
					}
					idx := rng.Intn(len(pendingReqIDs))
					reqID := pendingReqIDs[idx]
					pendingReqIDs = append(pendingReqIDs[:idx], pendingReqIDs[idx+1:]...)
					tok, err := g.ApproveElevation(reqID, "stress-ticket")
					if err != nil {
						recordUnexpected("ApproveElevation %s: %v", reqID, err)
						return
					}
					if tok.Level != impl.LevelHigh || tok.Session == "" || tok.LinkedToken == "" {
						recordUnexpected("bad elevated token %+v", tok)
						return
					}
					atomic.AddInt64(&approves, 1)
				case 90, 91, 92, 93:
					if len(pendingReqIDs) == 0 {
						continue
					}
					idx := rng.Intn(len(pendingReqIDs))
					reqID := pendingReqIDs[idx]
					pendingReqIDs = append(pendingReqIDs[:idx], pendingReqIDs[idx+1:]...)
					if err := g.DenyElevation(reqID); err != nil {
						recordUnexpected("DenyElevation %s: %v", reqID, err)
						return
					}
					atomic.AddInt64(&denies, 1)
				case 94, 95, 96, 97:
					tok := ownedTokens[rng.Intn(len(ownedTokens))]
					session := tok.Session
					if rng.Intn(4) == 0 {
						_, err := g.LaunchProcess(tok.ID, "/app", "wrong-session")
						if !errors.Is(err, impl.ErrSessionMismatch) {
							recordUnexpected("expected session mismatch, got %v", err)
							return
						}
						atomic.AddInt64(&mismatchRejects, 1)
						continue
					}
					proc, err := g.LaunchProcess(tok.ID, "/app", session)
					if err != nil {
						recordUnexpected("LaunchProcess: %v", err)
						return
					}
					if proc.Level != tok.Level || proc.Session != tok.Session {
						recordUnexpected("bad process %+v", proc)
						return
					}
					atomic.AddInt64(&launchesOK, 1)
				default:
					_ = g.Stats()
					_ = g.PendingElevations()
					_, _ = g.Snapshot()
				}
			}
		}(w)
	}
	wg.Wait()

	if unexpected.Load() != 0 {
		unexpectedMsg.Range(func(_, value any) bool {
			t.Errorf("stress issue: %v", value)
			return true
		})
		t.Fatalf("concurrent stress had %d unexpected failures", unexpected.Load())
	}
	stats := g.Stats()
	wantTokens := workers + creates + approves
	if int64(stats.Tokens) != wantTokens {
		t.Fatalf("Tokens=%d want %d (seed %d + creates %d + approves %d)", stats.Tokens, wantTokens, workers, creates, approves)
	}
	if int64(stats.Objects) != 32+registers {
		t.Fatalf("Objects=%d want %d", stats.Objects, 32+registers)
	}
	if int64(stats.Approved) != approves || int64(stats.Denied) != denies || int64(stats.ElevationTokens) != approves {
		t.Fatalf("counters stats=%+v approves=%d denies=%d", stats, approves, denies)
	}
	wantPending := requests - approves - denies
	if int64(stats.Pending) != wantPending || len(g.PendingElevations()) != int(wantPending) {
		t.Fatalf("Pending stats=%d list=%d want %d (req %d appr %d deny %d)", stats.Pending, len(g.PendingElevations()), wantPending, requests, approves, denies)
	}
	t.Logf("stress OK: creates=%d registers=%d requests=%d approved=%d denied=%d launches=%d mismatch=%d tokens=%d pending=%d",
		creates, registers, requests, approves, denies, launchesOK, mismatchRejects, stats.Tokens, stats.Pending)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var rwg sync.WaitGroup
	var readerErr atomic.Int64
	for r := 0; r < 8; r++ {
		rwg.Add(2)
		go func() {
			defer rwg.Done()
			for i := 0; i < 200; i++ {
				if err := g.Restore(data); err != nil {
					readerErr.Add(1)
					return
				}
			}
		}()
		go func(r int) {
			defer rwg.Done()
			rng := rand.New(rand.NewSource(int64(9000 + r)))
			for i := 0; i < 500; i++ {
				tok := seedTokens[rng.Intn(len(seedTokens))]
				obj := seedObjects[rng.Intn(len(seedObjects))]
				v, err := g.CheckAccess(tok.ID, obj.ID, accessKinds[rng.Intn(len(accessKinds))], true)
				if err != nil || v.Reason == "" {
					readerErr.Add(1)
					return
				}
			}
		}(r)
	}
	rwg.Wait()
	if readerErr.Load() != 0 {
		t.Fatalf("snapshot/restore interleaving errors: %d", readerErr.Load())
	}

	runtime.GC()
	runtime.GC()
	t.Logf("goroutines after stress: %d", runtime.NumGoroutine())
}

func BenchmarkCheckAccessMixed100k(b *testing.B) {
	g, tokens, objects := seedBenchGate(b)
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete, impl.AccessExecute}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % 100_000
		tok := tokens[idx%len(tokens)]
		obj := objects[(idx*7+3)%len(objects)]
		access := kinds[idx%len(kinds)]
		granted := idx%5 != 0
		if _, err := g.CheckAccess(tok.ID, obj.ID, access, granted); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckAccessParallel(b *testing.B) {
	g, tokens, objects := seedBenchGate(b)
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			tok := tokens[i%len(tokens)]
			obj := objects[(i*13)%len(objects)]
			if _, err := g.CheckAccess(tok.ID, obj.ID, kinds[i%len(kinds)], i%3 != 0); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

// BenchmarkBaselineTwoStep is the reference cost of "regular permission query
// plus one level comparison" without the gate map/lock machinery.
func BenchmarkBaselineTwoStep(b *testing.B) {
	subjectLevels := []impl.IntegrityLevel{impl.LevelMedium, impl.LevelHigh}
	objectLevels := []impl.IntegrityLevel{impl.LevelMedium, impl.LevelHigh, impl.LevelHigh, impl.LevelLow}
	readUp := []bool{false, true, false, true}
	kinds := []impl.AccessKind{impl.AccessRead, impl.AccessWrite, impl.AccessCreate, impl.AccessDelete}
	granted := []bool{true, true, false, true}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % 100_000
		subject := subjectLevels[idx%len(subjectLevels)]
		object := objectLevels[(idx*7+3)%len(objectLevels)]
		access := kinds[idx%len(kinds)]
		ok := granted[idx%len(granted)]
		if !ok {
			continue
		}
		if (access == impl.AccessWrite || access == impl.AccessCreate || access == impl.AccessDelete) && subject < object {
			continue
		}
		if access == impl.AccessRead && subject < object && !readUp[(idx*7+3)%len(readUp)] {
			continue
		}
		_ = subject
	}
}

func seedBenchGate(b *testing.B) (*impl.WindowsIntegrityGradeGate, []impl.Token, []impl.ObjectLabel) {
	b.Helper()
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())
	tokens := make([]impl.Token, 0, 64)
	for i := 0; i < 64; i++ {
		tok, err := g.CreateToken(fmt.Sprintf("bench-user-%d", i), "bench-session")
		if err != nil {
			b.Fatal(err)
		}
		tokens = append(tokens, tok)
	}
	objects := make([]impl.ObjectLabel, 0, 64)
	for i := 0; i < 64; i++ {
		level := []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem}[i%4]
		id := fmt.Sprintf("bench-obj-%d", i)
		if err := g.RegisterObject(id, level, i%2 == 0); err != nil {
			b.Fatal(err)
		}
		obj, _ := g.Object(id)
		objects = append(objects, obj)
	}
	return g, tokens, objects
}
