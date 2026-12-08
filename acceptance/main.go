package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-13"
)

const thresholdOpsPerSecond = 50000

type metricMap map[string]float64

type scenarioResult struct {
	Name      string    `json:"name"`
	Pass      bool      `json:"pass"`
	ElapsedMS int64     `json:"elapsed_ms"`
	Metrics   metricMap `json:"metrics,omitempty"`
	Notes     []string  `json:"notes,omitempty"`
}

type acceptanceReport struct {
	StartedAt          string           `json:"started_at"`
	GoVersion          string           `json:"go_version"`
	ThresholdOpsPerSec int              `json:"threshold_ops_per_sec"`
	Args               map[string]int   `json:"args"`
	Scenarios          []scenarioResult `json:"scenarios"`
	Violations         []string         `json:"violations"`
	Passed             bool             `json:"passed"`
}

type verifier struct {
	mu         sync.Mutex
	violations []string
	scenarios  []scenarioResult
}

func (v *verifier) violate(format string, args ...any) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.violations = append(v.violations, fmt.Sprintf(format, args...))
}

func (v *verifier) check(condition bool, format string, args ...any) {
	if !condition {
		v.violate(format, args...)
	}
}

func (v *verifier) failureCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.violations)
}

func (v *verifier) run(name string, fn func(*scenarioResult)) {
	result := scenarioResult{Name: name, Metrics: metricMap{}}
	before := v.failureCount()
	start := time.Now()
	fn(&result)
	result.ElapsedMS = time.Since(start).Milliseconds()
	result.Pass = v.failureCount() == before

	v.mu.Lock()
	v.scenarios = append(v.scenarios, result)
	v.mu.Unlock()

	status := "PASS"
	if !result.Pass {
		status = "FAIL"
	}
	fmt.Printf("[%s] %-42s %7dms metrics=%v\n", status, name, result.ElapsedMS, result.Metrics)
	for _, note := range result.Notes {
		fmt.Printf("        note: %s\n", note)
	}
}

func (v *verifier) writeReport(path string, args map[string]int) error {
	v.mu.Lock()
	report := acceptanceReport{
		StartedAt:          time.Now().Format(time.RFC3339),
		GoVersion:          runtime.Version(),
		ThresholdOpsPerSec: thresholdOpsPerSecond,
		Args:               args,
		Scenarios:          append([]scenarioResult(nil), v.scenarios...),
		Violations:         append([]string{}, v.violations...),
		Passed:             len(v.violations) == 0,
	}
	v.mu.Unlock()

	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

type applicationLedger struct {
	mu            sync.Mutex
	deliveryCalls int
	data          map[string][]byte
}

func newApplicationLedger() *applicationLedger {
	return &applicationLedger{data: make(map[string][]byte)}
}

func (a *applicationLedger) readBeforeHandshake(connID string) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.data[connID]
}

func (a *applicationLedger) record(connID string, result impl.DeliveryResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deliveryCalls++
	a.data[connID] = append([]byte(nil), result.Data...)
}

func (a *applicationLedger) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.deliveryCalls
}

func makeRequest(connID, address string, cookie impl.Cookie, data []byte) impl.FastopenRequest {
	return impl.FastopenRequest{ConnID: connID, Address: address, Cookie: cookie, EarlyData: data}
}

func isConnClosed(err error) bool {
	return errors.Is(err, impl.ErrConnClosed)
}

func runGoal1Delivery(v *verifier) {
	v.run("goal1_delivery_correctness", func(sr *scenarioResult) {
		cfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 16,
			MaxEarlyDataBytes:   128,
			MaxUnackedBytes:     1 << 20,
			OverlapGenerations:  1,
			MaxConnections:      5000,
		}
		gate := impl.NewTcpFastopenCookieGate(cfg)
		cookie, err := gate.IssueCookie("source-a")
		v.check(err == nil, "issue source-a: %v", err)
		if err != nil {
			return
		}

		app := newApplicationLedger()
		const okSessions = 500
		const failedSessions = 200
		var preCompleteBytes int64
		var deliveryOperations int64
		var failedLeftoverBytes int64

		for i := 0; i < okSessions; i++ {
			connID := fmt.Sprintf("goal1-ok-%04d", i)
			payload := []byte(fmt.Sprintf("ok-payload-%04d", i))
			verdict, acceptErr := gate.Accept(makeRequest(connID, "source-a", cookie, payload))
			v.check(acceptErr == nil, "valid accept %s: %v", connID, acceptErr)
			v.check(verdict.EarlyDataAccepted && verdict.Reason == impl.ReasonAccepted,
				"valid verdict %+v", verdict)

			atomic.AddInt64(&preCompleteBytes, int64(len(app.readBeforeHandshake(connID))))
			v.check(gate.PendingEarlyData(connID) == len(payload), "pending count for %s", connID)

			result, completeErr := gate.HandshakeComplete(connID)
			v.check(completeErr == nil, "complete %s: %v", connID, completeErr)
			if completeErr == nil {
				v.check(result.Delivered && bytes.Equal(result.Data, payload),
					"delivery mismatch for %s: delivered=%v data=%q", connID, result.Delivered, result.Data)
				if result.Delivered && bytes.Equal(result.Data, payload) {
					atomic.AddInt64(&deliveryOperations, 1)
					app.record(connID, result)
				}
			}

			second, secondErr := gate.HandshakeComplete(connID)
			v.check(isConnClosed(secondErr), "second complete %s error=%v", connID, secondErr)
			v.check(!second.Delivered && len(second.Data) == 0, "second delivery returned data for %s", connID)
		}

		for i := 0; i < failedSessions; i++ {
			failedID := fmt.Sprintf("goal1-failed-%04d", i)
			oldPayload := []byte(fmt.Sprintf("failed-cache-%04d", i))
			verdict, acceptErr := gate.Accept(makeRequest(failedID, "source-a", cookie, oldPayload))
			v.check(acceptErr == nil && verdict.EarlyDataAccepted, "failed-session accept %s: %v %+v", failedID, acceptErr, verdict)
			atomic.AddInt64(&preCompleteBytes, int64(len(app.readBeforeHandshake(failedID))))

			v.check(gate.HandshakeFailed(failedID) == nil, "HandshakeFailed %s", failedID)
			leftover := gate.PendingEarlyData(failedID)
			atomic.AddInt64(&failedLeftoverBytes, int64(leftover))
			v.check(leftover == 0, "failed connection %s retained %d bytes", failedID, leftover)

			state, ok := gate.ConnState(failedID)
			v.check(ok && state.State == impl.ConnFailed && state.BufferedBytes == 0,
				"failed state for %s = %+v/%v", failedID, state, ok)

			_, completeErr := gate.HandshakeComplete(failedID)
			v.check(isConnClosed(completeErr), "complete after failure %s: %v", failedID, completeErr)

			nextID := fmt.Sprintf("goal1-next-%04d", i)
			freshPayload := []byte(fmt.Sprintf("fresh-cache-%04d", i))
			nextVerdict, nextErr := gate.Accept(makeRequest(nextID, "source-a", cookie, freshPayload))
			v.check(nextErr == nil && nextVerdict.EarlyDataAccepted && nextVerdict.BufferedBytes == len(freshPayload),
				"next connection %s verdict=%+v err=%v", nextID, nextVerdict, nextErr)

			nextResult, nextCompleteErr := gate.HandshakeComplete(nextID)
			v.check(nextCompleteErr == nil && nextResult.Delivered && bytes.Equal(nextResult.Data, freshPayload),
				"next connection did not receive its own fresh payload: %+v err=%v", nextResult, nextCompleteErr)
			v.check(!bytes.Equal(nextResult.Data, oldPayload), "next connection received stale failed payload")
			if nextCompleteErr == nil && nextResult.Delivered && bytes.Equal(nextResult.Data, freshPayload) {
				atomic.AddInt64(&deliveryOperations, 1)
				app.record(nextID, nextResult)
			}
		}

		stats := gate.Stats()
		sr.Metrics["ok_sessions"] = float64(okSessions)
		sr.Metrics["failed_sessions"] = float64(failedSessions)
		sr.Metrics["app_readable_bytes_before_handshake"] = float64(atomic.LoadInt64(&preCompleteBytes))
		sr.Metrics["delivery_operations"] = float64(atomic.LoadInt64(&deliveryOperations))
		sr.Metrics["application_ledger_calls"] = float64(app.calls())
		sr.Metrics["failed_connection_leftover_bytes"] = float64(atomic.LoadInt64(&failedLeftoverBytes))
		sr.Metrics["final_unacked_bytes"] = float64(stats.UnackedBytes)

		v.check(atomic.LoadInt64(&preCompleteBytes) == 0, "application could read early data before handshake")
		v.check(int(atomic.LoadInt64(&deliveryOperations)) == okSessions+failedSessions,
			"delivery operations=%d, want %d", deliveryOperations, okSessions+failedSessions)
		v.check(app.calls() == okSessions+failedSessions, "ledger calls=%d", app.calls())
		v.check(atomic.LoadInt64(&failedLeftoverBytes) == 0, "failed connections left cached bytes")
		v.check(stats.UnackedBytes == 0, "unacked bytes after lifecycle=%d", stats.UnackedBytes)
	})
}

func runAttackReplayMatrix(v *verifier) {
	v.run("attack_cross_address_and_revocation", func(sr *scenarioResult) {
		cfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 8,
			MaxEarlyDataBytes:   128,
			MaxUnackedBytes:     1 << 16,
			OverlapGenerations:  1,
			MaxConnections:      256,
		}
		gate := impl.NewTcpFastopenCookieGate(cfg)
		sourceCookie, err := gate.IssueCookie("198.51.100.10")
		v.check(err == nil, "issue source cookie: %v", err)

		stolen := []byte("cross-address-early-data")
		verdict, err := gate.Accept(makeRequest("cross-replay", "203.0.113.20", sourceCookie, stolen))
		v.check(err == nil, "cross-address Accept returned error: %v", err)
		v.check(!verdict.EarlyDataAccepted && verdict.Fallback && verdict.Reason == impl.ReasonAddressMismatch,
			"cross-address verdict=%+v", verdict)
		v.check(verdict.BufferedBytes == 0 && gate.PendingEarlyData("cross-replay") == 0, "cross-address cached data")
		state, ok := gate.ConnState("cross-replay")
		v.check(ok && state.State == impl.ConnFallback && state.Fallback && state.Reason == impl.ReasonAddressMismatch,
			"cross-address state=%+v/%v", state, ok)

		normalResult, completeErr := gate.HandshakeComplete("cross-replay")
		v.check(completeErr == nil, "ordinary handshake completion on fallback: %v", completeErr)
		v.check(!normalResult.Delivered && normalResult.Reason == impl.ReasonNotDelivered && len(normalResult.Data) == 0,
			"fallback completion result=%+v", normalResult)
		_, secondErr := gate.HandshakeComplete("cross-replay")
		v.check(isConnClosed(secondErr), "fallback second completion: %v", secondErr)

		revokedGate := impl.NewTcpFastopenCookieGate(cfg)
		revokedCookie, err := revokedGate.IssueCookie("198.51.100.50")
		v.check(err == nil, "issue revoked cookie: %v", err)
		v.check(revokedGate.Revoke("198.51.100.50") == nil, "revoke address")

		revokedVerdict, err := revokedGate.Accept(makeRequest("revoked-replay", "198.51.100.50", revokedCookie, []byte("revoked-data")))
		v.check(err == nil, "revoked Accept error: %v", err)
		v.check(!revokedVerdict.EarlyDataAccepted && revokedVerdict.Fallback && revokedVerdict.Reason == impl.ReasonRevoked,
			"revoked verdict=%+v", revokedVerdict)
		revokedResult, err := revokedGate.HandshakeComplete("revoked-replay")
		v.check(err == nil && !revokedResult.Delivered, "revoked fallback ordinary path result=%+v err=%v", revokedResult, err)

		_, issueErr := revokedGate.IssueCookie("198.51.100.50")
		v.check(errors.Is(issueErr, impl.ErrAddressRevoked), "issue after revocation error=%v", issueErr)

		sr.Metrics["cross_address_replays"] = 1
		sr.Metrics["revoked_replays"] = 1
		sr.Metrics["fallback_ordinary_completions"] = 2
	})
}

func runGenerationMatrix(v *verifier) {
	v.run("generation_overlap_and_rotation", func(sr *scenarioResult) {
		cfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 8,
			MaxEarlyDataBytes:   64,
			MaxUnackedBytes:     1 << 16,
			OverlapGenerations:  1,
			MaxConnections:      128,
		}
		gate := impl.NewTcpFastopenCookieGate(cfg)
		oldCookie, err := gate.IssueCookie("generation.example")
		v.check(err == nil, "issue generation cookie: %v", err)

		v.check(gate.RotateKey() == 2, "first rotation")
		inside, err := gate.Accept(makeRequest("generation-inside", "generation.example", oldCookie, []byte("inside-window")))
		v.check(err == nil && inside.EarlyDataAccepted && inside.Generation == 2, "overlap verdict=%+v err=%v", inside, err)
		insideResult, err := gate.HandshakeComplete("generation-inside")
		v.check(err == nil && bytes.Equal(insideResult.Data, []byte("inside-window")), "overlap delivery=%+v err=%v", insideResult, err)

		v.check(gate.RotateKey() == 3, "second rotation")
		outside, err := gate.Accept(makeRequest("generation-outside", "generation.example", oldCookie, []byte("outside-window")))
		v.check(err == nil && !outside.EarlyDataAccepted && outside.Fallback && outside.Reason == impl.ReasonGenerationExpired,
			"outside verdict=%+v err=%v", outside, err)
		v.check(gate.PendingEarlyData("generation-outside") == 0, "expired credential cached bytes")
		outsideResult, err := gate.HandshakeComplete("generation-outside")
		v.check(err == nil && !outsideResult.Delivered, "expired ordinary completion=%+v err=%v", outsideResult, err)

		currentCookie, err := gate.IssueCookie("generation.example")
		v.check(err == nil && currentCookie.Generation == 3, "current-generation issue=%+v err=%v", currentCookie, err)
		current, err := gate.Accept(makeRequest("generation-current", "generation.example", currentCookie, []byte("current")))
		v.check(err == nil && current.EarlyDataAccepted, "current verdict=%+v err=%v", current, err)
		currentResult, err := gate.HandshakeComplete("generation-current")
		v.check(err == nil && bytes.Equal(currentResult.Data, []byte("current")), "current delivery=%+v err=%v", currentResult, err)

		zeroOverlapCfg := cfg
		zeroOverlapCfg.OverlapGenerations = 0
		zeroGate := impl.NewTcpFastopenCookieGate(zeroOverlapCfg)
		zeroCookie, _ := zeroGate.IssueCookie("zero-overlap.example")
		zeroGate.RotateKey()
		zeroVerdict, err := zeroGate.Accept(makeRequest("zero-overlap-old", "zero-overlap.example", zeroCookie, []byte("old")))
		v.check(err == nil && zeroVerdict.Fallback && zeroVerdict.Reason == impl.ReasonGenerationExpired,
			"zero-overlap verdict=%+v", zeroVerdict)

		sr.Metrics["overlap_accepted"] = 1
		sr.Metrics["outside_expired_fallback"] = 2
		sr.Metrics["current_generation_accepted"] = 1
	})
}

func runBoundaryMatrix(v *verifier) {
	v.run("boundary_null_duplicate_budget_snapshot", func(sr *scenarioResult) {
		cfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 8,
			MaxEarlyDataBytes:   8,
			MaxUnackedBytes:     8,
			OverlapGenerations:  0,
			MaxConnections:      32,
		}
		gate := impl.NewTcpFastopenCookieGate(cfg)

		_, err := gate.IssueCookie("")
		v.check(errors.Is(err, impl.ErrInvalidArgument), "empty issue error=%v", err)
		v.check(errors.Is(gate.Revoke(""), impl.ErrInvalidArgument), "empty revoke")
		_, err = gate.Accept(impl.FastopenRequest{})
		v.check(errors.Is(err, impl.ErrInvalidArgument), "empty request error=%v", err)
		_, err = gate.Accept(impl.FastopenRequest{ConnID: "empty-address", Address: ""})
		v.check(errors.Is(err, impl.ErrInvalidArgument), "empty address accept error=%v", err)
		_, err = gate.Accept(impl.FastopenRequest{ConnID: "", Address: "boundary.example"})
		v.check(errors.Is(err, impl.ErrInvalidArgument), "empty conn id accept error=%v", err)

		emptyCookieVerdict, err := gate.Accept(makeRequest("zero-cookie", "boundary.example", impl.Cookie{}, nil))
		v.check(err == nil && emptyCookieVerdict.Fallback && emptyCookieVerdict.Reason == impl.ReasonCookieMismatch,
			"zero cookie verdict=%+v err=%v", emptyCookieVerdict, err)

		cookie, err := gate.IssueCookie("boundary.example")
		v.check(err == nil, "issue boundary cookie: %v", err)

		zeroData, err := gate.Accept(makeRequest("zero-data", "boundary.example", cookie, nil))
		v.check(err == nil && zeroData.EarlyDataAccepted && zeroData.BufferedBytes == 0, "zero data verdict=%+v", zeroData)
		zeroResult, err := gate.HandshakeComplete("zero-data")
		v.check(err == nil && zeroResult.Delivered && len(zeroResult.Data) == 0, "zero data delivery=%+v err=%v", zeroResult, err)

		exact := bytes.Repeat([]byte("A"), 8)
		exactVerdict, err := gate.Accept(makeRequest("exact-8", "boundary.example", cookie, exact))
		v.check(err == nil && exactVerdict.EarlyDataAccepted && exactVerdict.BufferedBytes == 8, "exact boundary verdict=%+v", exactVerdict)
		exactResult, err := gate.HandshakeComplete("exact-8")
		v.check(err == nil && bytes.Equal(exactResult.Data, exact), "exact boundary delivery")

		over := make([]byte, 9)
		overVerdict, err := gate.Accept(makeRequest("over-9", "boundary.example", cookie, over))
		v.check(err == nil && overVerdict.Fallback && overVerdict.Reason == impl.ReasonEarlyDataBudget && overVerdict.BufferedBytes == 0,
			"over early budget verdict=%+v", overVerdict)

		fullVerdict, err := gate.Accept(makeRequest("unacked-full", "boundary.example", cookie, bytes.Repeat([]byte("B"), 8)))
		v.check(err == nil && fullVerdict.EarlyDataAccepted, "full unacked accept=%+v", fullVerdict)
		budgetVerdict, err := gate.Accept(makeRequest("unacked-one", "boundary.example", cookie, []byte("x")))
		v.check(err == nil && budgetVerdict.Fallback && budgetVerdict.Reason == impl.ReasonUnackedBudget,
			"unacked budget verdict=%+v", budgetVerdict)

		for _, malformed := range [][]byte{nil, {}, []byte("not-json"), []byte("null"), []byte(`{"Generation":0}`), []byte(`{"Config":{"MaxIssuesPerAddress":0}}`)} {
			restoreErr := gate.Restore(malformed)
			v.check(errors.Is(restoreErr, impl.ErrBadSnapshot), "malformed snapshot %q error=%v", malformed, restoreErr)
		}
		v.check(gate.PendingEarlyData("unacked-full") == 8, "rejected restore changed live cache")
		storedCookie, ok := gate.Cookie("boundary.example")
		v.check(ok && storedCookie.Value == cookie.Value, "rejected restore dropped cookie")

		_, err = gate.HandshakeComplete("unacked-full")
		v.check(err == nil, "free unacked bytes: %v", err)
		afterFree, err := gate.Accept(makeRequest("after-free", "boundary.example", cookie, []byte("x")))
		v.check(err == nil && afterFree.EarlyDataAccepted, "accept after budget release=%+v", afterFree)
		_, err = gate.HandshakeComplete("after-free")
		v.check(err == nil, "complete after free: %v", err)

		futureCookie := cookie
		futureCookie.Generation = math.MaxUint64
		futureVerdict, err := gate.Accept(makeRequest("future-generation", "boundary.example", futureCookie, []byte("x")))
		v.check(err == nil && futureVerdict.Fallback && !futureVerdict.EarlyDataAccepted, "future generation verdict=%+v", futureVerdict)
		zeroGenCookie := cookie
		zeroGenCookie.Generation = 0
		zeroGenVerdict, err := gate.Accept(makeRequest("zero-generation", "boundary.example", zeroGenCookie, []byte("x")))
		v.check(err == nil && zeroGenVerdict.Fallback, "zero generation verdict=%+v", zeroGenVerdict)

		largeData := make([]byte, 1<<20)
		largeVerdict, err := gate.Accept(makeRequest("large-data", "boundary.example", cookie, largeData))
		v.check(err == nil && largeVerdict.Fallback && largeVerdict.Reason == impl.ReasonEarlyDataBudget, "large data verdict=%+v", largeVerdict)

		_, err = gate.HandshakeComplete("missing-conn")
		v.check(errors.Is(err, impl.ErrConnNotFound), "missing complete error=%v", err)
		v.check(errors.Is(gate.HandshakeFailed("missing-conn"), impl.ErrConnNotFound), "missing fail")
		_, err = gate.Accept(makeRequest("zero-data", "boundary.example", cookie, nil))
		v.check(errors.Is(err, impl.ErrConnExists), "duplicate conn error=%v", err)

		capCfg := cfg
		capCfg.MaxConnections = 2
		capGate := impl.NewTcpFastopenCookieGate(capCfg)
		capCookie, _ := capGate.IssueCookie("cap.example")
		_, err = capGate.Accept(makeRequest("cap-1", "cap.example", capCookie, nil))
		v.check(err == nil, "cap-1: %v", err)
		_, err = capGate.Accept(makeRequest("cap-2", "cap.example", capCookie, nil))
		v.check(err == nil, "cap-2: %v", err)
		_, err = capGate.Accept(makeRequest("cap-3", "cap.example", capCookie, nil))
		v.check(errors.Is(err, impl.ErrConnBudget), "cap-3 error=%v", err)
		_, err = capGate.Accept(makeRequest("cap-1", "cap.example", capCookie, nil))
		v.check(errors.Is(err, impl.ErrConnExists), "cap duplicate after budget")

		snapshotPayload := []byte("snapdata")
		snapshotVerdict, err := gate.Accept(makeRequest("snapshot-buffered", "boundary.example", cookie, snapshotPayload))
		v.check(err == nil && snapshotVerdict.EarlyDataAccepted, "snapshot buffered accept")
		snapshotBytes, err := gate.Snapshot()
		v.check(err == nil && len(snapshotBytes) > 0, "snapshot: %v", err)
		restored := impl.NewTcpFastopenCookieGate(cfg)
		v.check(restored.Restore(snapshotBytes) == nil, "restore valid snapshot")
		v.check(restored.PendingEarlyData("snapshot-buffered") == len(snapshotPayload), "restored pending bytes")
		restoredResult, err := restored.HandshakeComplete("snapshot-buffered")
		v.check(err == nil && bytes.Equal(restoredResult.Data, snapshotPayload), "restored delivery=%+v err=%v", restoredResult, err)

		sr.Metrics["boundary_checks"] = 30
	})
}

func throughputConfig(n int) impl.FastopenConfig {
	return impl.FastopenConfig{
		MaxIssuesPerAddress: 8,
		MaxEarlyDataBytes:   64,
		MaxUnackedBytes:     n*32 + 1<<20,
		OverlapGenerations:  1,
		MaxConnections:      n + 1024,
	}
}

func runClassLoop(gate *impl.TcpFastopenCookieGate, prefix, address string, cookie impl.Cookie, wantReason string, n int, payload []byte) (float64, int64, string) {
	var correct int64
	var firstBad string
	start := time.Now()
	for i := 0; i < n; i++ {
		connID := fmt.Sprintf("%s-%08d", prefix, i)
		verdict, err := gate.Accept(makeRequest(connID, address, cookie, payload))
		ok := false
		if err == nil {
			switch wantReason {
			case impl.ReasonAccepted:
				ok = verdict.EarlyDataAccepted && !verdict.Fallback && verdict.Reason == impl.ReasonAccepted && verdict.BufferedBytes == len(payload)
			case impl.ReasonAddressMismatch:
				ok = !verdict.EarlyDataAccepted && verdict.Fallback && verdict.Reason == impl.ReasonAddressMismatch
			case impl.ReasonGenerationExpired:
				ok = !verdict.EarlyDataAccepted && verdict.Fallback && verdict.Reason == impl.ReasonGenerationExpired
			}
		}
		if ok {
			correct++
		} else if firstBad == "" {
			firstBad = fmt.Sprintf("i=%d err=%v verdict=%+v", i, err, verdict)
		}
	}
	elapsed := time.Since(start)
	return float64(n) / elapsed.Seconds(), correct, firstBad
}

func runSequentialThroughput(v *verifier, n int) {
	v.run("goal2_sequential_credential_first_packets", func(sr *scenarioResult) {
		payload := []byte("0123456789abcdef")

		validGate := impl.NewTcpFastopenCookieGate(throughputConfig(n))
		validCookie, err := validGate.IssueCookie("throughput-source")
		v.check(err == nil, "throughput valid issue: %v", err)
		validRate, validCorrect, validBad := runClassLoop(validGate, "seq-valid", "throughput-source", validCookie, impl.ReasonAccepted, n, payload)
		v.check(validCorrect == int64(n), "valid class correct=%d/%d first=%s", validCorrect, n, validBad)
		v.check(validRate >= thresholdOpsPerSecond, "valid rate %.0f < %d", validRate, thresholdOpsPerSecond)
		sr.Metrics["valid_ops"] = float64(n)
		sr.Metrics["valid_correct"] = float64(validCorrect)
		sr.Metrics["valid_ops_per_sec"] = validRate

		mismatchGate := impl.NewTcpFastopenCookieGate(throughputConfig(n))
		mismatchCookie, err := mismatchGate.IssueCookie("cookie-owner.example")
		v.check(err == nil, "mismatch issue: %v", err)
		mismatchRate, mismatchCorrect, mismatchBad := runClassLoop(mismatchGate, "seq-mismatch", "wire-peer.example", mismatchCookie, impl.ReasonAddressMismatch, n, payload)
		v.check(mismatchCorrect == int64(n), "address mismatch fallback=%d/%d first=%s", mismatchCorrect, n, mismatchBad)
		v.check(mismatchRate >= thresholdOpsPerSecond, "mismatch rate %.0f", mismatchRate)
		sr.Metrics["address_mismatch_ops"] = float64(n)
		sr.Metrics["address_mismatch_fallback"] = float64(mismatchCorrect)
		sr.Metrics["address_mismatch_fallback_rate"] = float64(mismatchCorrect) / float64(n)
		sr.Metrics["address_mismatch_ops_per_sec"] = mismatchRate

		expiredGate := impl.NewTcpFastopenCookieGate(throughputConfig(n))
		expiredCookie, err := expiredGate.IssueCookie("old-generation.example")
		v.check(err == nil, "expired issue: %v", err)
		expiredGate.RotateKey()
		expiredGate.RotateKey()
		expiredRate, expiredCorrect, expiredBad := runClassLoop(expiredGate, "seq-expired", "old-generation.example", expiredCookie, impl.ReasonGenerationExpired, n, payload)
		v.check(expiredCorrect == int64(n), "expired fallback=%d/%d first=%s", expiredCorrect, n, expiredBad)
		v.check(expiredRate >= thresholdOpsPerSecond, "expired rate %.0f", expiredRate)
		sr.Metrics["generation_expired_ops"] = float64(n)
		sr.Metrics["generation_expired_fallback"] = float64(expiredCorrect)
		sr.Metrics["generation_expired_fallback_rate"] = float64(expiredCorrect) / float64(n)
		sr.Metrics["generation_expired_ops_per_sec"] = expiredRate

		minimum := math.Min(validRate, math.Min(mismatchRate, expiredRate))
		sr.Metrics["minimum_class_ops_per_sec"] = minimum
		sr.Notes = append(sr.Notes, fmt.Sprintf("sequential rates valid=%.0f mismatch=%.0f expired=%.0f", validRate, mismatchRate, expiredRate))
		runtime.GC()
	})
}

type parallelClass struct {
	gate    *impl.TcpFastopenCookieGate
	address string
	cookie  impl.Cookie
	want    string
}

func runParallelMixedThroughput(v *verifier, n, lanes int) {
	v.run("goal2_parallel_mixed_throughput", func(sr *scenarioResult) {
		perLane := (n + lanes - 1) / lanes
		total := perLane * lanes
		cfg := throughputConfig(total + lanes*8)
		cfg.MaxConnections = total + lanes*8 + 1024

		validGate := impl.NewTcpFastopenCookieGate(cfg)
		validCookie, _ := validGate.IssueCookie("mixed-source")
		mismatchGate := impl.NewTcpFastopenCookieGate(cfg)
		mismatchCookie, _ := mismatchGate.IssueCookie("mixed-owner")
		expiredGate := impl.NewTcpFastopenCookieGate(cfg)
		expiredCookie, _ := expiredGate.IssueCookie("mixed-old")
		expiredGate.RotateKey()
		expiredGate.RotateKey()

		classes := []parallelClass{
			{gate: validGate, address: "mixed-source", cookie: validCookie, want: impl.ReasonAccepted},
			{gate: mismatchGate, address: "mixed-wire", cookie: mismatchCookie, want: impl.ReasonAddressMismatch},
			{gate: expiredGate, address: "mixed-old", cookie: expiredCookie, want: impl.ReasonGenerationExpired},
		}
		payload := []byte("0123456789abcdef")

		var ready sync.WaitGroup
		ready.Add(lanes)
		start := make(chan struct{})
		var workers sync.WaitGroup
		workers.Add(lanes)
		var correct int64
		var bad int64

		for lane := 0; lane < lanes; lane++ {
			go func(lane int) {
				defer workers.Done()
				ready.Done()
				<-start

				var localCorrect int64
				var localBad int64
				for j := 0; j < perLane; j++ {
					class := classes[j%len(classes)]
					connID := fmt.Sprintf("mixed-%d-%06d-%d", lane, j, j%len(classes))
					verdict, err := class.gate.Accept(makeRequest(connID, class.address, class.cookie, payload))
					ok := err == nil
					if ok {
						switch class.want {
						case impl.ReasonAccepted:
							ok = verdict.EarlyDataAccepted && verdict.Reason == impl.ReasonAccepted
						case impl.ReasonAddressMismatch:
							ok = verdict.Fallback && verdict.Reason == impl.ReasonAddressMismatch
						case impl.ReasonGenerationExpired:
							ok = verdict.Fallback && verdict.Reason == impl.ReasonGenerationExpired
						}
					}
					if ok {
						localCorrect++
					} else {
						localBad++
					}
				}
				atomic.AddInt64(&correct, localCorrect)
				atomic.AddInt64(&bad, localBad)
			}(lane)
		}

		ready.Wait()
		begin := time.Now()
		close(start)
		workers.Wait()
		elapsed := time.Since(begin)
		rate := float64(total) / elapsed.Seconds()

		v.check(bad == 0, "parallel mixed bad outcomes=%d correct=%d total=%d", bad, correct, total)
		v.check(correct == int64(total), "parallel mixed correct=%d total=%d", correct, total)
		v.check(rate >= thresholdOpsPerSecond, "parallel mixed rate %.0f < %d", rate, thresholdOpsPerSecond)

		sr.Metrics["lanes"] = float64(lanes)
		sr.Metrics["per_lane"] = float64(perLane)
		sr.Metrics["total_first_packets"] = float64(total)
		sr.Metrics["correct"] = float64(correct)
		sr.Metrics["bad"] = float64(bad)
		sr.Metrics["elapsed_ns"] = float64(elapsed.Nanoseconds())
		sr.Metrics["ops_per_sec"] = rate
		sr.Notes = append(sr.Notes, fmt.Sprintf("parallel mixed rate=%.0f ops/s over %s", rate, elapsed))
	})
}

func runConcurrentStability(v *verifier, lanes, iterations, racePairs int) {
	v.run("concurrent_lifecycle_terminal_race_chaos", func(sr *scenarioResult) {
		beforeGoroutines := runtime.NumGoroutine()
		cfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 16,
			MaxEarlyDataBytes:   128,
			MaxUnackedBytes:     1 << 28,
			OverlapGenerations:  1,
			MaxConnections:      lanes*iterations + racePairs + 1024,
		}
		gate := impl.NewTcpFastopenCookieGate(cfg)
		cookie, err := gate.IssueCookie("stable.example")
		v.check(err == nil, "stable issue: %v", err)

		var waveWG sync.WaitGroup
		var acceptOK, unexpected int64
		start := make(chan struct{})
		var ready sync.WaitGroup
		ready.Add(lanes)
		waveWG.Add(lanes)

		for lane := 0; lane < lanes; lane++ {
			go func(lane int) {
				defer waveWG.Done()
				ready.Done()
				<-start
				for j := 0; j < iterations; j++ {
					connID := fmt.Sprintf("stable-%d-%05d", lane, j)
					payload := bytes.Repeat([]byte{byte('a' + j%26)}, 1+j%32)
					verdict, acceptErr := gate.Accept(makeRequest(connID, "stable.example", cookie, payload))
					if acceptErr != nil || !verdict.EarlyDataAccepted {
						atomic.AddInt64(&unexpected, 1)
						v.violate("stable accept %s err=%v verdict=%+v", connID, acceptErr, verdict)
						continue
					}
					atomic.AddInt64(&acceptOK, 1)

					switch (lane + j) % 3 {
					case 0:
						result, completeErr := gate.HandshakeComplete(connID)
						if completeErr != nil || !result.Delivered || !bytes.Equal(result.Data, payload) {
							atomic.AddInt64(&unexpected, 1)
							v.violate("stable complete %s err=%v result=%+v", connID, completeErr, result)
						}
						if failErr := gate.HandshakeFailed(connID); !isConnClosed(failErr) {
							atomic.AddInt64(&unexpected, 1)
							v.violate("reverse transition after complete %s: %v", connID, failErr)
						}
					case 1:
						if failErr := gate.HandshakeFailed(connID); failErr != nil {
							atomic.AddInt64(&unexpected, 1)
							v.violate("stable fail %s: %v", connID, failErr)
						}
						if gate.PendingEarlyData(connID) != 0 {
							atomic.AddInt64(&unexpected, 1)
							v.violate("stable failed cache remains for %s", connID)
						}
						if _, completeErr := gate.HandshakeComplete(connID); !isConnClosed(completeErr) {
							atomic.AddInt64(&unexpected, 1)
							v.violate("complete after fail %s: %v", connID, completeErr)
						}
					case 2:
						result, completeErr := gate.HandshakeComplete(connID)
						if completeErr != nil || !bytes.Equal(result.Data, payload) {
							atomic.AddInt64(&unexpected, 1)
							v.violate("stable delivery %s: %v", connID, completeErr)
						}
						if _, completeAgain := gate.HandshakeComplete(connID); !isConnClosed(completeAgain) {
							atomic.AddInt64(&unexpected, 1)
							v.violate("duplicate complete %s: %v", connID, completeAgain)
						}
					}
					_ = gate.Stats()
					_, _ = gate.ConnState(connID)
				}
			}(lane)
		}
		ready.Wait()
		close(start)
		waveWG.Wait()

		var raceWG sync.WaitGroup
		var raceWinners int64
		for i := 0; i < racePairs; i++ {
			connID := fmt.Sprintf("terminal-race-%05d", i)
			payload := []byte(fmt.Sprintf("race-payload-%05d", i))
			verdict, acceptErr := gate.Accept(makeRequest(connID, "stable.example", cookie, payload))
			v.check(acceptErr == nil && verdict.EarlyDataAccepted, "race setup %s: %v", connID, acceptErr)

			raceWG.Add(2)
			var completeResult impl.DeliveryResult
			var completeErr, failErr error
			go func() {
				defer raceWG.Done()
				completeResult, completeErr = gate.HandshakeComplete(connID)
			}()
			go func() {
				defer raceWG.Done()
				failErr = gate.HandshakeFailed(connID)
			}()
			raceWG.Wait()

			completeWon := completeErr == nil
			failWon := failErr == nil
			if completeWon == failWon {
				v.violate("terminal race %s outcome complete=%v fail=%v", connID, completeErr, failErr)
				continue
			}
			atomic.AddInt64(&raceWinners, 1)
			if completeWon {
				if !completeResult.Delivered || !bytes.Equal(completeResult.Data, payload) {
					v.violate("race complete winner bad data for %s", connID)
				}
				if !isConnClosed(failErr) {
					v.violate("race losing fail %s error=%v", connID, failErr)
				}
			} else {
				if !isConnClosed(completeErr) {
					v.violate("race losing complete %s error=%v", connID, completeErr)
				}
				if failErr != nil || gate.PendingEarlyData(connID) != 0 {
					v.violate("race fail winner left state for %s failErr=%v pending=%d", connID, failErr, gate.PendingEarlyData(connID))
				}
			}
		}

		chaosCfg := impl.FastopenConfig{
			MaxIssuesPerAddress: 10000,
			MaxEarlyDataBytes:   32,
			MaxUnackedBytes:     1 << 28,
			OverlapGenerations:  0,
			MaxConnections:      lanes*2000 + 1024,
		}
		chaos := impl.NewTcpFastopenCookieGate(chaosCfg)
		stableCookie, _ := chaos.IssueCookie("chaos-stable")
		revokedCookie, _ := chaos.IssueCookie("chaos-revoked")
		v.check(chaos.Revoke("chaos-revoked") == nil, "chaos revoke")

		var chaosWG sync.WaitGroup
		chaosWG.Add(1)
		go func() {
			defer chaosWG.Done()
			for i := 0; i < 200; i++ {
				chaos.RotateKey()
				runtime.Gosched()
			}
		}()
		for worker := 0; worker < 2; worker++ {
			chaosWG.Add(1)
			go func(worker int) {
				defer chaosWG.Done()
				for i := 0; i < 500; i++ {
					_, _ = chaos.IssueCookie(fmt.Sprintf("chaos-issue-%d", worker))
					runtime.Gosched()
				}
			}(worker)
		}
		for lane := 0; lane < lanes; lane++ {
			chaosWG.Add(1)
			go func(lane int) {
				defer chaosWG.Done()
				for j := 0; j < 500; j++ {
					connID := fmt.Sprintf("chaos-%d-%05d", lane, j)
					var cookieToUse impl.Cookie
					address := "chaos-stable"
					if j%2 == 1 {
						cookieToUse = revokedCookie
						address = "chaos-revoked"
					} else {
						cookieToUse = stableCookie
					}
					verdict, err := chaos.Accept(makeRequest(connID, address, cookieToUse, []byte("chaos-data")))
					if err != nil {
						atomic.AddInt64(&unexpected, 1)
						v.violate("chaos accept %s: %v", connID, err)
						continue
					}
					if verdict.EarlyDataAccepted {
						_, _ = chaos.HandshakeComplete(connID)
					} else if !verdict.Fallback {
						atomic.AddInt64(&unexpected, 1)
						v.violate("chaos non-fallback rejection %+v", verdict)
					} else if address == "chaos-revoked" && verdict.Reason != impl.ReasonRevoked {
						v.violate("chaos revoked reason=%s verdict=%+v", verdict.Reason, verdict)
					}
				}
			}(lane)
		}
		chaosWG.Wait()

		runtime.GC()
		afterGoroutines := runtime.NumGoroutine()
		stableStats := gate.Stats()
		chaosStats := chaos.Stats()

		sr.Metrics["lanes"] = float64(lanes)
		sr.Metrics["iterations_per_lane"] = float64(iterations)
		sr.Metrics["wave_accepts"] = float64(atomic.LoadInt64(&acceptOK))
		sr.Metrics["terminal_races"] = float64(racePairs)
		sr.Metrics["terminal_race_resolved"] = float64(atomic.LoadInt64(&raceWinners))
		sr.Metrics["unexpected_outcomes"] = float64(atomic.LoadInt64(&unexpected))
		sr.Metrics["stable_unacked_bytes"] = float64(stableStats.UnackedBytes)
		sr.Metrics["chaos_unacked_bytes"] = float64(chaosStats.UnackedBytes)
		sr.Metrics["goroutines_before"] = float64(beforeGoroutines)
		sr.Metrics["goroutines_after_gc"] = float64(afterGoroutines)

		v.check(atomic.LoadInt64(&unexpected) == 0, "concurrent unexpected outcomes=%d", unexpected)
		v.check(atomic.LoadInt64(&raceWinners) == int64(racePairs), "terminal races resolved=%d/%d", raceWinners, racePairs)
		v.check(stableStats.UnackedBytes == 0, "stable unacked=%d", stableStats.UnackedBytes)
		v.check(chaosStats.UnackedBytes == 0, "chaos unacked=%d", chaosStats.UnackedBytes)
		v.check(afterGoroutines <= beforeGoroutines+8, "goroutine growth %d -> %d", beforeGoroutines, afterGoroutines)
	})
}

func runProfilingSetup(cpuPath, mutexPath, tracePath string) (func(), error) {
	var cpuFile *os.File
	var traceFile *os.File
	cleanups := []func(){}

	if cpuPath != "" {
		file, err := os.Create(cpuPath)
		if err != nil {
			return nil, err
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			file.Close()
			return nil, err
		}
		cpuFile = file
		cleanups = append(cleanups, func() {
			pprof.StopCPUProfile()
			_ = cpuFile.Close()
		})
	}
	if tracePath != "" {
		file, err := os.Create(tracePath)
		if err != nil {
			return nil, err
		}
		if err := trace.Start(file); err != nil {
			file.Close()
			return nil, err
		}
		traceFile = file
		cleanups = append(cleanups, func() {
			trace.Stop()
			_ = traceFile.Close()
		})
	}
	runtime.SetMutexProfileFraction(1)
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	return cleanup, nil
}

func writeProfiles(memPath, mutexPath string) {
	if memPath != "" {
		if file, err := os.Create(memPath); err == nil {
			runtime.GC()
			_ = pprof.WriteHeapProfile(file)
			_ = file.Close()
		}
	}
	if mutexPath != "" {
		if file, err := os.Create(mutexPath); err == nil {
			_ = pprof.Lookup("mutex").WriteTo(file, 1)
			_ = file.Close()
		}
	}
}

func main() {
	n := flag.Int("n", 100000, "first packets per throughput class")
	lanes := flag.Int("lanes", runtime.GOMAXPROCS(0), "parallel lanes")
	iterations := flag.Int("iterations", 500, "lifecycle iterations per concurrent lane")
	racePairs := flag.Int("race-pairs", 500, "concurrent complete/fail pairs")
	reportPath := flag.String("report", "artifacts/validation/acceptance-report.json", "JSON report path")
	cpuProfile := flag.String("cpuprofile", "", "CPU pprof output")
	memProfile := flag.String("memprofile", "", "heap pprof output")
	mutexProfile := flag.String("mutexprofile", "", "mutex pprof output")
	tracePath := flag.String("trace", "", "Go execution trace output")
	flag.Parse()

	fmt.Printf("fastopen acceptance: n=%d lanes=%d iterations=%d race_pairs=%d go=%s\n",
		*n, *lanes, *iterations, *racePairs, runtime.Version())

	cleanupProfiles, err := runProfilingSetup(*cpuProfile, *mutexProfile, *tracePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "profiling setup:", err)
		os.Exit(2)
	}
	defer cleanupProfiles()

	v := &verifier{}
	runGoal1Delivery(v)
	runAttackReplayMatrix(v)
	runGenerationMatrix(v)
	runBoundaryMatrix(v)
	runSequentialThroughput(v, *n)
	runParallelMixedThroughput(v, *n, *lanes)
	runConcurrentStability(v, *lanes, *iterations, *racePairs)

	writeProfiles(*memProfile, *mutexProfile)
	cleanupProfiles()

	args := map[string]int{
		"n":          *n,
		"lanes":      *lanes,
		"iterations": *iterations,
		"race_pairs": *racePairs,
	}
	if err := v.writeReport(*reportPath, args); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}

	if len(v.violations) != 0 {
		fmt.Printf("ACCEPTANCE RESULT: FAIL (%d violation(s))\n", len(v.violations))
		for _, violation := range v.violations {
			fmt.Println("  -", violation)
		}
		os.Exit(1)
	}
	fmt.Println("ACCEPTANCE RESULT: PASS (delivery correctness and >=50000 ops/s thresholds met)")
}
