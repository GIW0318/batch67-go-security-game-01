package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-22"
)

const stressAudience = "https://as.example.test"

var stressBase = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

type checkResult struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

type stressReport struct {
	OK         bool           `json:"ok"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt time.Time      `json:"finished_at"`
	Parameters map[string]any `json:"parameters"`
	Metrics    map[string]any `json:"metrics"`
	Checks     []checkResult  `json:"checks"`
}

func (r *stressReport) check(name string, pass bool, format string, args ...any) {
	detail := fmt.Sprintf(format, args...)
	r.Checks = append(r.Checks, checkResult{Name: name, Pass: pass, Detail: detail})
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stressObject(clientID, resource, state string) []byte {
	raw, err := json.Marshal(impl.ParRequestObject{
		ClientID:    clientID,
		Audience:    stressAudience,
		Resource:    resource,
		RedirectURI: "https://client.example.test/callback",
		Scopes:      []string{"read"},
		State:       state,
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func stressPushRequest(clientID, resource, state string) impl.ParPushRequest {
	return impl.ParPushRequest{
		ClientID:      clientID,
		Audience:      stressAudience,
		Resource:      resource,
		RequestObject: stressObject(clientID, resource, state),
	}
}

func stressConsumeRequest(pushed impl.ParPushed, clientID string) impl.ParConsumeRequest {
	return impl.ParConsumeRequest{
		ClientID:     clientID,
		RequestURI:   pushed.RequestURI,
		ObjectDigest: pushed.ObjectDigest,
		Audience:     pushed.Audience,
		Resource:     pushed.Resource,
	}
}

func stressConfig(maxEntries int) impl.ParConfig {
	return impl.ParConfig{
		Audience:              stressAudience,
		MaxEntries:            maxEntries,
		MaxRequestObjectBytes: 4096,
		MaxScopes:             4,
	}
}

func runBatch(workers int, fn func(worker int)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			fn(worker)
		}(index)
	}
	close(start)
	wg.Wait()
}

func countError(err error, target error) int64 {
	if errors.Is(err, target) {
		return 1
	}
	return 0
}

func checkWinnerScenario(report *stressReport, rounds, workers int) {
	gate := impl.NewParRequestURIGate(stressConfig(impl.ParMaxEntries), stressBase)
	var totalSuccess, totalReplay, totalOther int64

	for round := 0; round < rounds; round++ {
		pushed, err := gate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("winner-%d", round)))
		if err != nil {
			report.check("128-way single winner", false, "setup push round %d: %v", round, err)
			return
		}
		request := stressConsumeRequest(pushed, "client-a")
		var success, replay, other atomic.Int64
		var otherDetail atomic.Value
		runBatch(workers, func(int) {
			_, consumeErr := gate.Consume(request)
			switch {
			case consumeErr == nil:
				success.Add(1)
			case errors.Is(consumeErr, impl.ErrAlreadyConsumed):
				replay.Add(1)
			default:
				other.Add(1)
				otherDetail.Store(consumeErr.Error())
			}
		})
		totalSuccess += success.Load()
		totalReplay += replay.Load()
		totalOther += other.Load()
		report.check(
			fmt.Sprintf("winner round %03d", round),
			success.Load() == 1 && replay.Load() == int64(workers-1) && other.Load() == 0,
			"success=%d replay=%d other=%d %v",
			success.Load(), replay.Load(), other.Load(), otherDetail.Load(),
		)
	}
	stats := gate.Stats()
	report.Metrics["winner_total_success"] = totalSuccess
	report.Metrics["winner_total_replay"] = totalReplay
	report.Metrics["winner_total_other"] = totalOther
	report.check("winner aggregate counters", stats.Consumed == rounds && stats.ReplayRejected == rounds*(workers-1),
		"consumed=%d replay=%d want %d/%d", stats.Consumed, stats.ReplayRejected, rounds, rounds*(workers-1))
}

func checkBindingScenario(report *stressReport, rounds, workers int) {
	gate := impl.NewParRequestURIGate(stressConfig(impl.ParMaxEntries), stressBase)
	var maliciousAccepted, ownerSuccessTotal atomic.Int64
	var wrongClientRejected, digestRejected, audienceRejected, resourceRejected atomic.Int64

	for round := 0; round < rounds; round++ {
		pushed, err := gate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("binding-%d", round)))
		if err != nil {
			report.check("mixed binding wave", false, "setup push round %d: %v", round, err)
			return
		}
		tamperedDigest := sha256Hex(stressObject("client-a", "resource-a", fmt.Sprintf("binding-tampered-%d", round)))
		var ownerOK, ownerErr atomic.Int64

		var wg sync.WaitGroup
		start := make(chan struct{})
		add := func(group int, fn func()) {
			wg.Add(group)
			for index := 0; index < group; index++ {
				go func() { defer wg.Done(); <-start; fn() }()
			}
		}
		add(1, func() {
			_, consumeErr := gate.Consume(stressConsumeRequest(pushed, "client-a"))
			if consumeErr == nil {
				ownerOK.Add(1)
			} else {
				ownerErr.Add(1)
			}
		})
		add(workers, func() {
			_, consumeErr := gate.Consume(stressConsumeRequest(pushed, "client-b"))
			if consumeErr == nil {
				maliciousAccepted.Add(1)
			} else if errors.Is(consumeErr, impl.ErrClientMismatch) {
				wrongClientRejected.Add(1)
			}
		})
		add(workers, func() {
			request := stressConsumeRequest(pushed, "client-a")
			request.ObjectDigest = tamperedDigest
			_, consumeErr := gate.Consume(request)
			if consumeErr == nil {
				maliciousAccepted.Add(1)
			} else if errors.Is(consumeErr, impl.ErrDigestMismatch) {
				digestRejected.Add(1)
			}
		})
		add(workers, func() {
			request := stressConsumeRequest(pushed, "client-a")
			request.Audience = "https://evil.example.test"
			_, consumeErr := gate.Consume(request)
			if consumeErr == nil {
				maliciousAccepted.Add(1)
			} else if errors.Is(consumeErr, impl.ErrAudienceMismatch) {
				audienceRejected.Add(1)
			}
		})
		add(workers, func() {
			request := stressConsumeRequest(pushed, "client-a")
			request.Resource = "resource-c"
			_, consumeErr := gate.Consume(request)
			if consumeErr == nil {
				maliciousAccepted.Add(1)
			} else if errors.Is(consumeErr, impl.ErrResourceMismatch) {
				resourceRejected.Add(1)
			}
		})
		close(start)
		wg.Wait()

		entry, found := gate.Entry(pushed.RequestURI)
		report.check(
			fmt.Sprintf("binding wave %03d", round),
			ownerOK.Load() == 1 && ownerErr.Load() == 0 && entry.Consumed,
			"owner_success=%d owner_errors=%d stored_consumed=%v found=%v",
			ownerOK.Load(), ownerErr.Load(), entry.Consumed, found,
		)
		ownerSuccessTotal.Add(ownerOK.Load())
	}

	report.Metrics["binding_malicious_accepted"] = maliciousAccepted.Load()
	report.Metrics["binding_owner_success"] = ownerSuccessTotal.Load()
	report.Metrics["binding_wrong_client_rejected"] = wrongClientRejected.Load()
	report.Metrics["binding_digest_rejected"] = digestRejected.Load()
	report.Metrics["binding_audience_rejected"] = audienceRejected.Load()
	report.Metrics["binding_resource_rejected"] = resourceRejected.Load()
	report.check("all tampered/non-owner attempts rejected", maliciousAccepted.Load() == 0,
		"malicious_accepted=%d", maliciousAccepted.Load())
	report.check("binding rejection classification totals",
		wrongClientRejected.Load() == int64(rounds*workers) &&
			digestRejected.Load() == int64(rounds*workers) &&
			audienceRejected.Load() == int64(rounds*workers) &&
			resourceRejected.Load() == int64(rounds*workers),
		"client=%d digest=%d audience=%d resource=%d want each %d",
		wrongClientRejected.Load(), digestRejected.Load(), audienceRejected.Load(), resourceRejected.Load(), rounds*workers)
}

func checkExpiryScenario(report *stressReport, rounds, workers int) {
	var boundaryAccepts, rollbackAccepts atomic.Int64
	for round := 0; round < rounds; round++ {
		exactGate := impl.NewParRequestURIGate(stressConfig(16), stressBase)
		exactPushed, err := exactGate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("exp-exact-%d", round)))
		if err != nil {
			report.check("expiry boundary", false, "setup: %v", err)
			return
		}
		if err := exactGate.AdvanceClock(impl.ParRequestURILifetime); err != nil {
			report.check("expiry boundary", false, "advance exact: %v", err)
			return
		}
		var accepted, expired, other atomic.Int64
		request := stressConsumeRequest(exactPushed, "client-a")
		runBatch(workers, func(int) {
			_, consumeErr := exactGate.Consume(request)
			switch {
			case consumeErr == nil:
				accepted.Add(1)
				boundaryAccepts.Add(1)
			case errors.Is(consumeErr, impl.ErrExpired):
				expired.Add(1)
			default:
				other.Add(1)
			}
		})
		report.check(fmt.Sprintf("exact expiry concurrent round %03d", round),
			accepted.Load() == 0 && expired.Load() == int64(workers) && other.Load() == 0,
			"accepted=%d expired=%d other=%d", accepted.Load(), expired.Load(), other.Load())

		earlyGate := impl.NewParRequestURIGate(stressConfig(16), stressBase)
		earlyPushed, err := earlyGate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("exp-early-%d", round)))
		if err != nil {
			report.check("before expiry boundary", false, "setup: %v", err)
			return
		}
		if err := earlyGate.AdvanceClock(59*time.Second + 999*time.Millisecond); err != nil {
			report.check("before expiry boundary", false, "advance early: %v", err)
			return
		}
		var earlySuccess, earlyReplay, earlyOther atomic.Int64
		earlyRequest := stressConsumeRequest(earlyPushed, "client-a")
		runBatch(workers, func(int) {
			_, consumeErr := earlyGate.Consume(earlyRequest)
			switch {
			case consumeErr == nil:
				earlySuccess.Add(1)
			case errors.Is(consumeErr, impl.ErrAlreadyConsumed):
				earlyReplay.Add(1)
			default:
				earlyOther.Add(1)
			}
		})
		report.check(fmt.Sprintf("just-before expiry round %03d", round),
			earlySuccess.Load() == 1 && earlyReplay.Load() == int64(workers-1) && earlyOther.Load() == 0,
			"success=%d replay=%d other=%d", earlySuccess.Load(), earlyReplay.Load(), earlyOther.Load())

		rollbackGate := impl.NewParRequestURIGate(stressConfig(16), stressBase)
		rollbackPushed, err := rollbackGate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("rollback-%d", round)))
		if err != nil {
			report.check("clock rollback", false, "setup: %v", err)
			return
		}
		if err := rollbackGate.AdvanceClock(impl.ParRequestURILifetime); err != nil {
			report.check("clock rollback", false, "advance expiry: %v", err)
			return
		}
		if _, err := rollbackGate.Consume(stressConsumeRequest(rollbackPushed, "client-a")); !errors.Is(err, impl.ErrExpired) {
			report.check("clock rollback", false, "initial expired consume error=%v", err)
			return
		}
		beforeRollback := rollbackGate.Clock()
		rollbackErr := rollbackGate.AdvanceClock(-30 * time.Second)
		if !errors.Is(rollbackErr, impl.ErrClockRollback) {
			report.check("clock rollback rejected", false, "error=%v", rollbackErr)
			return
		}
		var rollbackAccepted, rollbackExpired atomic.Int64
		rollbackRequest := stressConsumeRequest(rollbackPushed, "client-a")
		runBatch(workers, func(int) {
			_, consumeErr := rollbackGate.Consume(rollbackRequest)
			switch {
			case consumeErr == nil:
				rollbackAccepted.Add(1)
				rollbackAccepts.Add(1)
			case errors.Is(consumeErr, impl.ErrExpired):
				rollbackExpired.Add(1)
			}
		})
		report.check(fmt.Sprintf("rollback resurrection round %03d", round),
			rollbackAccepted.Load() == 0 && rollbackExpired.Load() == int64(workers) && rollbackGate.Clock().Equal(beforeRollback),
			"accepted=%d expired=%d clock_unchanged=%v", rollbackAccepted.Load(), rollbackExpired.Load(), rollbackGate.Clock().Equal(beforeRollback))
	}
	report.Metrics["expiry_boundary_accepts"] = boundaryAccepts.Load()
	report.Metrics["rollback_resurrection_accepts"] = rollbackAccepts.Load()
	report.check("60-second boundary false accepts", boundaryAccepts.Load() == 0, "accepted=%d", boundaryAccepts.Load())
	report.check("clock rollback resurrection accepts", rollbackAccepts.Load() == 0, "accepted=%d", rollbackAccepts.Load())
}

func checkTableScenario(report *stressReport) {
	gate := impl.NewParRequestURIGate(stressConfig(impl.ParMaxEntries), stressBase)
	requests := make([]impl.ParPushRequest, impl.ParMaxEntries)
	uris := make([]string, impl.ParMaxEntries)
	for index := 0; index < impl.ParMaxEntries; index++ {
		requests[index] = stressPushRequest("client-a", "resource-a", fmt.Sprintf("table-%04d", index))
		pushed, err := gate.Push(requests[index])
		if err != nil {
			report.check("4096 table hard limit", false, "fill %d: %v", index, err)
			return
		}
		uris[index] = pushed.RequestURI
	}
	report.check("table reaches exactly 4096", gate.Len() == impl.ParMaxEntries, "len=%d", gate.Len())

	_, err := gate.Push(stressPushRequest("client-a", "resource-a", "table-overflow-sequential"))
	report.check("sequential push over limit rejected", errors.Is(err, impl.ErrTableFull), "err=%v", err)

	overflowRequests := make([]impl.ParPushRequest, 128)
	for index := range overflowRequests {
		overflowRequests[index] = stressPushRequest("client-a", "resource-a", fmt.Sprintf("table-overflow-concurrent-%03d", index))
	}
	var overflowAccepted, overflowRejected atomic.Int64
	runBatch(128, func(worker int) {
		_, pushErr := gate.Push(overflowRequests[worker])
		switch {
		case pushErr == nil:
			overflowAccepted.Add(1)
		case errors.Is(pushErr, impl.ErrTableFull):
			overflowRejected.Add(1)
		}
	})
	report.check("128 concurrent over-limit pushes all rejected",
		overflowAccepted.Load() == 0 && overflowRejected.Load() == 128 && gate.Len() == impl.ParMaxEntries,
		"accepted=%d rejected=%d len=%d", overflowAccepted.Load(), overflowRejected.Load(), gate.Len())

	var repeatErrors, repeatCreated atomic.Int64
	var repeatURI string
	var repeatMu sync.Mutex
	runBatch(64, func(int) {
		pushed, pushErr := gate.Push(requests[0])
		if pushErr != nil {
			repeatErrors.Add(1)
			return
		}
		if pushed.Created {
			repeatCreated.Add(1)
		}
		repeatMu.Lock()
		if repeatURI == "" {
			repeatURI = pushed.RequestURI
		}
		repeatMu.Unlock()
	})
	report.check("full table idempotent repeat reuses URI",
		repeatErrors.Load() == 0 && repeatCreated.Load() == 0 && repeatURI == uris[0] && gate.Len() == impl.ParMaxEntries,
		"errors=%d created=%d uri_match=%v len=%d", repeatErrors.Load(), repeatCreated.Load(), repeatURI == uris[0], gate.Len())

	if err := gate.AdvanceClock(impl.ParRequestURILifetime); err != nil {
		report.check("table cleanup", false, "advance: %v", err)
		return
	}
	removed, err := gate.PurgeExpired()
	report.check("explicit purge removes 4096 expired entries", err == nil && removed == impl.ParMaxEntries && gate.Len() == 0,
		"removed=%d err=%v len=%d", removed, err, gate.Len())
	refilled, err := gate.Push(requests[0])
	report.check("purge clears idempotency and allows refill", err == nil && refilled.Created && refilled.RequestURI != uris[0] && gate.Len() == 1,
		"created=%v same_uri=%v err=%v", refilled.Created, refilled.RequestURI == uris[0], err)
	report.Metrics["table_full_counter"] = gate.Stats().TableFull
}

func checkPostExpiryIdempotencyScenario(report *stressReport) {
	gate := impl.NewParRequestURIGate(stressConfig(4), stressBase)
	request := stressPushRequest("client-a", "resource-a", "post-expiry-idempotent")
	first, err := gate.Push(request)
	if err != nil {
		report.check("post-expiry idempotency", false, "first push: %v", err)
		return
	}
	if err := gate.AdvanceClock(impl.ParRequestURILifetime); err != nil {
		report.check("post-expiry idempotency", false, "advance: %v", err)
		return
	}

	second, err := gate.Push(request)
	if err != nil {
		report.check("post-expiry idempotency", false, "repeat after expiry: %v", err)
		return
	}
	report.check("expired same object creates a fresh address before purge",
		second.Created && second.RequestURI != first.RequestURI && gate.Len() == 2,
		"created=%v same_uri=%v len=%d", second.Created, second.RequestURI == first.RequestURI, gate.Len())

	duplicateSnapshot, err := gate.Snapshot()
	if err != nil {
		report.check("post-expiry idempotency", false, "snapshot with old and new binding: %v", err)
		return
	}
	restoredDuplicates := impl.NewParRequestURIGate(stressConfig(4), stressBase)
	if err := restoredDuplicates.Restore(duplicateSnapshot); err != nil {
		report.check("post-expiry idempotency snapshot", false, "restore duplicate-key snapshot: %v", err)
		return
	}
	restoredRepeat, err := restoredDuplicates.Push(request)
	report.check("snapshot preserves current idempotent pointer",
		err == nil && !restoredRepeat.Created && restoredRepeat.RequestURI == second.RequestURI,
		"restored_reuse=%q second=%q err=%v", restoredRepeat.RequestURI, second.RequestURI, err)

	if _, err := gate.Consume(stressConsumeRequest(first, "client-a")); !errors.Is(err, impl.ErrExpired) {
		report.check("post-expiry idempotency", false, "old address consume error=%v want ErrExpired", err)
		return
	}
	if _, err := gate.Consume(stressConsumeRequest(second, "client-a")); err != nil {
		report.check("post-expiry idempotency", false, "new address consume: %v", err)
		return
	}
	removed, err := gate.PurgeExpired()
	report.check("purge removes only expired predecessor and preserves new index",
		err == nil && removed == 1 && gate.Len() == 1, "removed=%d len=%d err=%v", removed, gate.Len(), err)

	repeatedLive, err := gate.Push(request)
	report.check("live reused binding still hits idempotency after purge of predecessor",
		err == nil && !repeatedLive.Created && repeatedLive.RequestURI == second.RequestURI,
		"created=%v uri_match=%v err=%v", repeatedLive.Created, repeatedLive.RequestURI == second.RequestURI, err)

	if err := gate.AdvanceClock(impl.ParRequestURILifetime); err != nil {
		report.check("post-expiry idempotency", false, "second advance: %v", err)
		return
	}
	fourth, err := gate.Push(request)
	if err != nil {
		report.check("post-expiry idempotency", false, "recreate after second expiry: %v", err)
		return
	}
	removed, err = gate.PurgeExpired()
	report.check("second expiry cycle keeps newest entry",
		fourth.Created && fourth.RequestURI != second.RequestURI && err == nil && removed == 1 && gate.Len() == 1,
		"created=%v removed=%d len=%d err=%v", fourth.Created, removed, gate.Len(), err)
}

func checkLatencyScenario(report *stressReport, samples int) {
	var worstExternal, worstGate time.Duration
	for run := 0; run < 3; run++ {
		gate := impl.NewParRequestURIGate(stressConfig(impl.ParMaxEntries), stressBase)
		warmup := 128
		requests := make([]impl.ParConsumeRequest, warmup+samples)
		for index := 0; index < warmup+samples; index++ {
			pushed, err := gate.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("latency-%d-%d", run, index)))
			if err != nil {
				report.check("consume p99", false, "setup %d: %v", index, err)
				return
			}
			requests[index] = stressConsumeRequest(pushed, "client-a")
		}
		for index := 0; index < warmup; index++ {
			if _, err := gate.Consume(requests[index]); err != nil {
				report.check("consume p99", false, "warmup %d: %v", index, err)
				return
			}
		}
		durations := make([]time.Duration, 0, samples)
		for index := warmup; index < len(requests); index++ {
			start := time.Now()
			result, err := gate.Consume(requests[index])
			elapsed := time.Since(start)
			if err != nil || !result.Entry.Consumed {
				report.check("consume p99", false, "measured consume %d: result=%+v err=%v", index, result, err)
				return
			}
			durations = append(durations, elapsed)
		}
		sorted := append([]time.Duration(nil), durations...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		p99Index := (len(sorted)*99+99)/100 - 1
		externalP99 := sorted[p99Index]
		latency := gate.Latency()
		if externalP99 > worstExternal {
			worstExternal = externalP99
		}
		if latency.P99 > worstGate {
			worstGate = latency.P99
		}
		report.Metrics[fmt.Sprintf("latency_run_%d_external_p50_ns", run)] = sorted[len(sorted)/2].Nanoseconds()
		report.Metrics[fmt.Sprintf("latency_run_%d_external_p99_ns", run)] = externalP99.Nanoseconds()
		report.Metrics[fmt.Sprintf("latency_run_%d_gate_p99_ns", run)] = latency.P99.Nanoseconds()
	}
	report.Metrics["latency_worst_external_p99_ns"] = worstExternal.Nanoseconds()
	report.Metrics["latency_worst_gate_p99_ns"] = worstGate.Nanoseconds()
	report.check("external consume p99 <= 5ms", worstExternal <= 5*time.Millisecond, "worst=%v", worstExternal)
	report.check("gate latency p99 <= 5ms", worstGate <= 5*time.Millisecond, "worst=%v", worstGate)
}

func tamperedChecksumSnapshot(data []byte) []byte {
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		panic(err)
	}
	document["checksum"] = strings.Repeat("0", 64)
	out, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return out
}

func checkSnapshotScenario(report *stressReport) {
	target := impl.NewParRequestURIGate(stressConfig(8), stressBase)
	livePushed, err := target.Push(stressPushRequest("client-a", "resource-a", "snapshot-live"))
	if err != nil {
		report.check("snapshot failure atomicity", false, "setup live: %v", err)
		return
	}
	consumedPushed, err := target.Push(stressPushRequest("client-a", "resource-a", "snapshot-consumed"))
	if err != nil {
		report.check("snapshot failure atomicity", false, "setup consumed: %v", err)
		return
	}
	if _, err := target.Consume(stressConsumeRequest(consumedPushed, "client-a")); err != nil {
		report.check("snapshot failure atomicity", false, "consume setup: %v", err)
		return
	}
	beforeStats := target.Stats()
	beforeClock := target.Clock()
	beforeLen := target.Len()
	beforeSnapshot, err := target.Snapshot()
	if err != nil {
		report.check("snapshot failure atomicity", false, "snapshot: %v", err)
		return
	}
	validSnapshot := append([]byte(nil), beforeSnapshot...)
	failureCases := map[string][]byte{
		"nil":            nil,
		"empty":          {},
		"truncated_json": []byte("{"),
		"missing_body":   []byte(`{"version":1}`),
		"truncated":      validSnapshot[:len(validSnapshot)/2],
		"bad_checksum":   tamperedChecksumSnapshot(validSnapshot),
	}
	stateDifferences := 0
	for name, data := range failureCases {
		restoreErr := target.Restore(data)
		if !errors.Is(restoreErr, impl.ErrBadSnapshot) {
			report.check("snapshot failure atomicity", false, "%s error=%v want ErrBadSnapshot", name, restoreErr)
			stateDifferences++
		}
		if got := target.Stats(); got != beforeStats {
			stateDifferences++
		}
		if !target.Clock().Equal(beforeClock) || target.Len() != beforeLen {
			stateDifferences++
		}
		afterSnapshot, snapshotErr := target.Snapshot()
		if snapshotErr != nil || !bytes.Equal(afterSnapshot, beforeSnapshot) {
			stateDifferences++
		}
	}
	report.check("malformed snapshot restore has zero state diff", stateDifferences == 0, "differences=%d", stateDifferences)
	if _, err := target.Consume(stressConsumeRequest(livePushed, "client-a")); err != nil {
		report.check("failed restore leaves original address usable", false, "owner consume: %v", err)
	}

	source := impl.NewParRequestURIGate(stressConfig(4), stressBase)
	for index := 0; index < 3; index++ {
		if _, err := source.Push(stressPushRequest("client-a", "resource-a", fmt.Sprintf("snapshot-over-%d", index))); err != nil {
			report.check("over-limit snapshot rollback", false, "source push: %v", err)
			return
		}
	}
	overLimitSnapshot, err := source.Snapshot()
	if err != nil {
		report.check("over-limit snapshot rollback", false, "source snapshot: %v", err)
		return
	}
	smallTarget := impl.NewParRequestURIGate(stressConfig(2), stressBase)
	smallPushed, err := smallTarget.Push(stressPushRequest("client-a", "resource-a", "target-existing"))
	if err != nil {
		report.check("over-limit snapshot rollback", false, "target push: %v", err)
		return
	}
	smallBeforeStats := smallTarget.Stats()
	if err := smallTarget.Restore(overLimitSnapshot); !errors.Is(err, impl.ErrBadSnapshot) {
		report.check("over-limit snapshot rollback", false, "restore error=%v", err)
	}
	report.check("over-limit snapshot leaves target untouched",
		smallTarget.Len() == 1 && smallTarget.Stats() == smallBeforeStats,
		"len=%d stats=%+v", smallTarget.Len(), smallTarget.Stats())
	if _, err := smallTarget.Consume(stressConsumeRequest(smallPushed, "client-a")); err != nil {
		report.check("over-limit rejected target remains usable", false, "consume: %v", err)
	}

	otherAudience := "https://as-other.example.test"
	otherObject, marshalErr := json.Marshal(impl.ParRequestObject{
		ClientID:    "client-a",
		Audience:    otherAudience,
		Resource:    "resource-a",
		RedirectURI: "https://client.example.test/callback",
		Scopes:      []string{"read"},
		State:       "other-audience",
	})
	if marshalErr != nil {
		report.check("audience snapshot rollback", false, "marshal other object: %v", marshalErr)
		return
	}
	otherSource := impl.NewParRequestURIGate(impl.ParConfig{Audience: otherAudience, MaxEntries: 8, MaxRequestObjectBytes: 4096, MaxScopes: 4}, stressBase)
	otherRequest := impl.ParPushRequest{ClientID: "client-a", Audience: otherAudience, Resource: "resource-a", RequestObject: otherObject}
	if _, err := otherSource.Push(otherRequest); err != nil {
		report.check("audience snapshot rollback", false, "other source push: %v", err)
		return
	}
	otherSnapshot, err := otherSource.Snapshot()
	if err != nil {
		report.check("audience snapshot rollback", false, "other snapshot: %v", err)
		return
	}
	if err := target.Restore(otherSnapshot); !errors.Is(err, impl.ErrBadSnapshot) {
		report.check("audience snapshot rollback", false, "restore error=%v", err)
	}

	roundTrip := impl.NewParRequestURIGate(stressConfig(64), stressBase)
	roundRequests := make([]impl.ParPushRequest, 32)
	roundPushed := make([]impl.ParPushed, 32)
	for index := 0; index < 32; index++ {
		roundRequests[index] = stressPushRequest("client-a", "resource-a", fmt.Sprintf("roundtrip-%02d", index))
		pushed, pushErr := roundTrip.Push(roundRequests[index])
		if pushErr != nil {
			report.check("snapshot round trip", false, "push %d: %v", index, pushErr)
			return
		}
		roundPushed[index] = pushed
		if index%2 == 0 {
			if _, consumeErr := roundTrip.Consume(stressConsumeRequest(pushed, "client-a")); consumeErr != nil {
				report.check("snapshot round trip", false, "consume %d: %v", index, consumeErr)
				return
			}
		}
	}
	if err := roundTrip.AdvanceClock(10 * time.Second); err != nil {
		report.check("snapshot round trip", false, "advance: %v", err)
		return
	}
	roundSnapshot, err := roundTrip.Snapshot()
	if err != nil {
		report.check("snapshot round trip", false, "snapshot: %v", err)
		return
	}
	restored := impl.NewParRequestURIGate(stressConfig(64), stressBase)
	if err := restored.Restore(roundSnapshot); err != nil {
		report.check("snapshot round trip", false, "restore: %v", err)
		return
	}
	roundDiff := 0
	if !restored.Clock().Equal(roundTrip.Clock()) || restored.Len() != 32 {
		roundDiff++
	}
	for index, pushed := range roundPushed {
		entry, found := restored.Entry(pushed.RequestURI)
		if !found || entry.Consumed != (index%2 == 0) {
			roundDiff++
		}
	}
	originalStats := roundTrip.Stats()
	restoredStats := restored.Stats()
	if restoredStats.Pushes != originalStats.Pushes || restoredStats.Consumed != originalStats.Consumed || restoredStats.EntriesCreated != originalStats.EntriesCreated {
		roundDiff++
	}
	if restoredStats.SnapshotRestored != 1 {
		roundDiff++
	}
	reused, err := restored.Push(roundRequests[0])
	if err != nil || reused.RequestURI != roundPushed[0].RequestURI || reused.Created {
		roundDiff++
	}
	report.check("valid snapshot restores entries, clock, counters and idempotency", roundDiff == 0, "differences=%d", roundDiff)
}

type chaosRecord struct {
	request impl.ParPushRequest
	pushed  impl.ParPushed
}

type chaosStore struct {
	mu      sync.Mutex
	records []chaosRecord
}

func (s *chaosStore) add(record chaosRecord) {
	s.mu.Lock()
	s.records = append(s.records, record)
	if len(s.records) > 4096 {
		s.records = s.records[len(s.records)-4096:]
	}
	s.mu.Unlock()
}

func (s *chaosStore) random() (chaosRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.records) == 0 {
		return chaosRecord{}, false
	}
	return s.records[rand.Intn(len(s.records))], true
}

type chaosMetrics struct {
	pushes           atomic.Int64
	pushRejected     atomic.Int64
	consumes         atomic.Int64
	consumeSuccess   atomic.Int64
	replay           atomic.Int64
	expired          atomic.Int64
	unknown          atomic.Int64
	rollbackRejected atomic.Int64
	purged           atomic.Int64
	snapshots        atomic.Int64
	restores         atomic.Int64
	unexpected       atomic.Int64
}

func checkChaosScenario(report *stressReport, duration time.Duration) {
	gate := impl.NewParRequestURIGate(stressConfig(512), stressBase)
	recovery := impl.NewParRequestURIGate(stressConfig(512), stressBase)
	store := &chaosStore{}
	goroutinesBefore := runtime.NumGoroutine()
	for index := 0; index < 64; index++ {
		request := stressPushRequest("client-a", "resource-a", fmt.Sprintf("chaos-seed-%03d", index))
		pushed, err := gate.Push(request)
		if err != nil {
			report.check("concurrent chaos", false, "seed %d: %v", index, err)
			return
		}
		store.add(chaosRecord{request: request, pushed: pushed})
	}

	var sequence atomic.Uint64
	metrics := &chaosMetrics{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	worker := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}

	for index := 0; index < 8; index++ {
		worker(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				state := fmt.Sprintf("chaos-push-%d", sequence.Add(1))
				request := stressPushRequest("client-a", "resource-a", state)
				pushed, err := gate.Push(request)
				if err == nil {
					metrics.pushes.Add(1)
					store.add(chaosRecord{request: request, pushed: pushed})
				} else if errors.Is(err, impl.ErrTableFull) {
					metrics.pushRejected.Add(1)
				} else {
					metrics.unexpected.Add(1)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}

	idempotentRequest := stressPushRequest("client-a", "resource-a", "chaos-idempotent-fixed")
	for index := 0; index < 4; index++ {
		worker(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := gate.Push(idempotentRequest); err != nil && !errors.Is(err, impl.ErrTableFull) {
					metrics.unexpected.Add(1)
				}
				time.Sleep(2 * time.Millisecond)
			}
		})
	}

	for index := 0; index < 16; index++ {
		worker(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				record, ok := store.random()
				if !ok {
					runtime.Gosched()
					continue
				}
				_, err := gate.Consume(stressConsumeRequest(record.pushed, "client-a"))
				metrics.consumes.Add(1)
				switch {
				case err == nil:
					metrics.consumeSuccess.Add(1)
				case errors.Is(err, impl.ErrAlreadyConsumed):
					metrics.replay.Add(1)
				case errors.Is(err, impl.ErrExpired):
					metrics.expired.Add(1)
				case errors.Is(err, impl.ErrUnknownRequestURI):
					metrics.unknown.Add(1)
				default:
					metrics.unexpected.Add(1)
				}
			}
		})
	}

	worker(func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				ticks++
				if err := gate.AdvanceClock(500 * time.Millisecond); err != nil {
					metrics.unexpected.Add(1)
				}
				if ticks%5 == 0 {
					current := gate.Clock()
					if err := gate.SetClock(current.Add(-time.Second)); errors.Is(err, impl.ErrClockRollback) {
						metrics.rollbackRejected.Add(1)
					} else {
						metrics.unexpected.Add(1)
					}
				}
			}
		}
	})

	worker(func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				removed, err := gate.PurgeExpired()
				if err != nil {
					metrics.unexpected.Add(1)
				} else {
					metrics.purged.Add(int64(removed))
				}
			}
		}
	})

	worker(func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				data, err := gate.Snapshot()
				if err != nil {
					metrics.unexpected.Add(1)
					continue
				}
				metrics.snapshots.Add(1)
				if err := recovery.Restore(data); err != nil {
					metrics.unexpected.Add(1)
				} else {
					metrics.restores.Add(1)
				}
			}
		}
	})

	time.Sleep(duration)
	close(stop)
	wg.Wait()
	time.Sleep(100 * time.Millisecond)
	goroutinesAfter := runtime.NumGoroutine()

	finalLen := gate.Len()
	report.Metrics["chaos_duration_ms"] = duration.Milliseconds()
	report.Metrics["chaos_pushes"] = metrics.pushes.Load()
	report.Metrics["chaos_push_rejected"] = metrics.pushRejected.Load()
	report.Metrics["chaos_consumes"] = metrics.consumes.Load()
	report.Metrics["chaos_consume_success"] = metrics.consumeSuccess.Load()
	report.Metrics["chaos_replay"] = metrics.replay.Load()
	report.Metrics["chaos_expired"] = metrics.expired.Load()
	report.Metrics["chaos_unknown"] = metrics.unknown.Load()
	report.Metrics["chaos_rollback_rejected"] = metrics.rollbackRejected.Load()
	report.Metrics["chaos_purged"] = metrics.purged.Load()
	report.Metrics["chaos_snapshots"] = metrics.snapshots.Load()
	report.Metrics["chaos_restores"] = metrics.restores.Load()
	report.Metrics["chaos_unexpected"] = metrics.unexpected.Load()
	report.Metrics["chaos_goroutines_before"] = goroutinesBefore
	report.Metrics["chaos_goroutines_after"] = goroutinesAfter
	report.Metrics["chaos_final_len"] = finalLen
	report.check("chaos workload has no unexpected errors", metrics.unexpected.Load() == 0, "unexpected=%d", metrics.unexpected.Load())
	report.check("chaos table never exceeds 512", finalLen <= 512, "len=%d", finalLen)
	report.check("chaos workers do not leak goroutines", goroutinesAfter <= goroutinesBefore+8, "before=%d after=%d", goroutinesBefore, goroutinesAfter)
}

func main() {
	rounds := flag.Int("winner-rounds", 32, "128-way winner rounds")
	bindingRounds := flag.Int("binding-rounds", 8, "mixed binding attack rounds")
	expiryRounds := flag.Int("expiry-rounds", 4, "expiry and rollback rounds")
	workers := flag.Int("workers", 128, "concurrent consumers per wave")
	latencySamples := flag.Int("latency-samples", 1024, "measured consume samples")
	chaosDuration := flag.Duration("chaos-duration", 1500*time.Millisecond, "interleaved chaos duration")
	out := flag.String("out", "", "optional JSON report output path")
	flag.Parse()

	report := &stressReport{
		OK:        true,
		StartedAt: time.Now(),
		Parameters: map[string]any{
			"winner_rounds":   *rounds,
			"binding_rounds":  *bindingRounds,
			"expiry_rounds":   *expiryRounds,
			"workers":         *workers,
			"latency_samples": *latencySamples,
			"chaos_duration":  chaosDuration.String(),
		},
		Metrics: map[string]any{},
	}

	checkWinnerScenario(report, *rounds, *workers)
	checkBindingScenario(report, *bindingRounds, *workers)
	checkExpiryScenario(report, *expiryRounds, *workers)
	checkPostExpiryIdempotencyScenario(report)
	checkTableScenario(report)
	checkLatencyScenario(report, *latencySamples)
	checkSnapshotScenario(report)
	checkChaosScenario(report, *chaosDuration)

	report.OK = true
	for _, check := range report.Checks {
		if !check.Pass {
			report.OK = false
			break
		}
	}
	report.FinishedAt = time.Now()

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode report: %v\n", err)
		os.Exit(2)
	}
	if *out != "" {
		if err := os.WriteFile(*out, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			os.Exit(2)
		}
	}
	fmt.Println(string(data))
	if !report.OK {
		os.Exit(1)
	}
}
