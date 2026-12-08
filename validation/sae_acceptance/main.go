package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-01"
)

const baselineAssociationsPerSecond = 1000.0

var legalElements = []string{"2", "3", "4", "6", "8", "9", "12", "13", "16", "18"}

func scaledConfig(maxGroupOps int) impl.SaeConfig {
	return impl.SaeConfig{
		Groups:             []impl.SaeGroup{{ID: "grp23", P: "23", Q: "11", G: "2"}},
		WeakGroups:         []string{"legacy-modp"},
		TokenWindow:        10,
		MaxTokensPerWindow: 1_000_000,
		MaxPendingCommits:  1_000_000,
		MaxFailures:        1_000_000,
		MaxGroupOps:        maxGroupOps,
	}
}

func newNode(maxGroupOps int) *impl.SaeCommitExchange {
	ex := impl.NewSaeCommitExchange(scaledConfig(maxGroupOps))
	ex.SetNow(0)
	return ex
}

// fullFlow runs receive -> issue -> accept -> confirm for one peer and returns
// the accepted membership. It is the legitimate association path.
func fullFlow(ex *impl.SaeCommitExchange, peer, element string) (impl.SaeMembership, error) {
	if _, err := ex.ReceiveCommit(peer, "grp23", element); err != nil {
		return impl.SaeMembership{}, fmt.Errorf("receive: %w", err)
	}
	tok, err := ex.IssueAntiCloggingToken(peer)
	if err != nil {
		return impl.SaeMembership{}, fmt.Errorf("issue: %w", err)
	}
	m, err := ex.AcceptCommit(peer, tok.Value)
	if err != nil {
		return impl.SaeMembership{}, fmt.Errorf("accept: %w", err)
	}
	sess, err := ex.ExchangeConfirm(peer, m.Confirm)
	if err != nil {
		return impl.SaeMembership{}, fmt.Errorf("confirm: %w", err)
	}
	return sess, nil
}

func errorKind(err error) string {
	switch {
	case errors.Is(err, impl.ErrInvalidPeer):
		return "invalid_peer"
	case errors.Is(err, impl.ErrUnknownGroup):
		return "unknown_group"
	case errors.Is(err, impl.ErrWeakGroup):
		return "weak_group"
	case errors.Is(err, impl.ErrBadElement):
		return "bad_element"
	case errors.Is(err, impl.ErrCommitNotFound):
		return "commit_not_found"
	case errors.Is(err, impl.ErrCommitConflict):
		return "commit_conflict"
	case errors.Is(err, impl.ErrCommitBudget):
		return "commit_budget"
	case errors.Is(err, impl.ErrGroupBudget):
		return "group_budget"
	case errors.Is(err, impl.ErrTokenBudget):
		return "token_budget"
	case errors.Is(err, impl.ErrTokenMismatch):
		return "token_mismatch"
	case errors.Is(err, impl.ErrTokenExpired):
		return "token_expired"
	case errors.Is(err, impl.ErrTokenReused):
		return "token_reused"
	case errors.Is(err, impl.ErrStateViolation):
		return "state_violation"
	case errors.Is(err, impl.ErrConfirmMismatch):
		return "confirm_mismatch"
	case errors.Is(err, impl.ErrFailureBudget):
		return "failure_budget"
	case errors.Is(err, impl.ErrAlreadyAssociated):
		return "already_associated"
	case errors.Is(err, impl.ErrPeerNotFound):
		return "peer_not_found"
	case errors.Is(err, impl.ErrBadSnapshot):
		return "bad_snapshot"
	case err == nil:
		return "accepted"
	default:
		return err.Error()
	}
}

type benchmarkReport struct {
	Associations          int     `json:"associations"`
	SerialElapsedMS       float64 `json:"serial_elapsed_ms"`
	SerialPerSecond       float64 `json:"serial_associations_per_second"`
	ConcurrentPerSecond   float64 `json:"concurrent_associations_per_second"`
	ConcurrentWorkers     int     `json:"concurrent_workers"`
	BaselinePerSecond     float64 `json:"baseline_associations_per_second"`
	SerialGroupOps        int     `json:"serial_group_ops_total"`
	SerialMaxOpsPerWindow int     `json:"serial_max_group_ops_per_window"`
	GroupOpsThreshold     int     `json:"group_ops_threshold_per_window"`
	OpsThresholdMet       bool    `json:"ops_threshold_met"`
	RateThresholdMet      bool    `json:"rate_threshold_met"`
}

func runBenchmark(count, workers int, baseline float64) benchmarkReport {
	rep := benchmarkReport{
		Associations:      count,
		ConcurrentWorkers: workers,
		BaselinePerSecond: baseline,
		GroupOpsThreshold: 32,
	}

	serialNode := newNode(32)
	start := time.Now()
	for i := 0; i < count; i++ {
		peer := fmt.Sprintf("perf-serial-%07d", i)
		element := legalElements[i%len(legalElements)]
		if _, err := fullFlow(serialNode, peer, element); err != nil {
			panic(fmt.Sprintf("serial benchmark association %d: %v", i, err))
		}
	}
	elapsed := time.Since(start)
	rep.SerialElapsedMS = float64(elapsed.Microseconds()) / 1000.0
	rep.SerialPerSecond = float64(count) / elapsed.Seconds()
	stats := serialNode.Stats()
	rep.SerialGroupOps = stats.GroupOps
	rep.SerialMaxOpsPerWindow = stats.GroupOps // all traffic lives in window 0 with the fixed clock

	concNode := newNode(32)
	perWorker := count / workers
	if perWorker < 1 {
		perWorker = 1
	}
	var wg sync.WaitGroup
	start = time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				peer := fmt.Sprintf("perf-conc-%d-%07d", worker, i)
				if _, err := fullFlow(concNode, peer, legalElements[i%len(legalElements)]); err != nil {
					panic(fmt.Sprintf("concurrent benchmark %d/%d: %v", worker, i, err))
				}
			}
		}(w)
	}
	wg.Wait()
	celapsed := time.Since(start)
	rep.ConcurrentPerSecond = float64(workers*perWorker) / celapsed.Seconds()

	rep.OpsThresholdMet = rep.SerialMaxOpsPerWindow <= rep.GroupOpsThreshold
	rep.RateThresholdMet = rep.SerialPerSecond >= baseline
	return rep
}

type windowSample struct {
	Window        int64 `json:"window"`
	Associations  int   `json:"associations"`
	GroupOpsDelta int   `json:"group_ops_delta"`
}

type windowReport struct {
	ColdResiduesProbed   int            `json:"cold_residues_probed"`
	ColdGroupOps         int            `json:"cold_group_ops_single_window"`
	ColdThreshold        int            `json:"cold_threshold"`
	ColdThresholdMet     bool           `json:"cold_threshold_met"`
	SweepWindows         int            `json:"sweep_windows"`
	SweepAssociations    int            `json:"sweep_associations"`
	SweepMaxOpsPerWindow int            `json:"sweep_max_group_ops_per_window"`
	SweepThreshold       int            `json:"sweep_threshold"`
	SweepThresholdMet    bool           `json:"sweep_threshold_met"`
	Samples              []windowSample `json:"samples"`
}

func runWindowSampling() windowReport {
	rep := windowReport{ColdThreshold: 32, SweepThreshold: 32}

	// Worst-case cold window: a fresh exchange validates every in-range residue
	// 1..22 in a single window. Identity is rejected cheaply; the remaining 21
	// residues each need at most one subgroup exponentiation.
	cold := newNode(32)
	for element := 1; element <= 22; element++ {
		_, _ = cold.ReceiveCommit(fmt.Sprintf("cold-residue-%02d", element), "grp23", fmt.Sprintf("%d", element))
	}
	rep.ColdResiduesProbed = 22
	rep.ColdGroupOps = cold.Stats().GroupOps
	rep.ColdThresholdMet = rep.ColdGroupOps <= rep.ColdThreshold

	// Multi-window sweep driven by the logical clock at exact window boundaries.
	sweep := newNode(32)
	const windows = 30
	const perWindow = 16
	rep.SweepWindows = windows
	rep.Samples = make([]windowSample, 0, windows)
	maxDelta := 0
	for w := int64(0); w < windows; w++ {
		sweep.SetNow(w * 10)
		before := sweep.Stats().GroupOps
		for i := 0; i < perWindow; i++ {
			peer := fmt.Sprintf("sweep-w%02d-p%03d", w, i)
			element := legalElements[i%len(legalElements)]
			if _, err := fullFlow(sweep, peer, element); err != nil {
				panic(fmt.Sprintf("window sweep w=%d i=%d: %v", w, i, err))
			}
		}
		after := sweep.Stats().GroupOps
		delta := after - before
		if delta > maxDelta {
			maxDelta = delta
		}
		rep.Samples = append(rep.Samples, windowSample{Window: w, Associations: perWindow, GroupOpsDelta: delta})
	}
	rep.SweepAssociations = windows * perWindow
	rep.SweepMaxOpsPerWindow = maxDelta
	rep.SweepThresholdMet = maxDelta <= rep.SweepThreshold
	return rep
}

type attackReport struct {
	Total                 int            `json:"total"`
	PlannedByCategory     map[string]int `json:"planned_by_category"`
	RejectedByCategory    map[string]int `json:"rejected_by_category"`
	Dropped               int            `json:"dropped"`
	Misaccepted           int            `json:"misaccepted"`
	WrongKind             int            `json:"wrong_expected_kind"`
	DropRate              float64        `json:"drop_rate"`
	ErrorKinds            map[string]int `json:"error_kinds"`
	MisacceptedExamples   []string       `json:"misaccepted_examples"`
	WrongKindExamples     []string       `json:"wrong_kind_examples"`
	ControlOwnerRedeemed  int            `json:"control_cross_owner_redeemed"`
	ReplacementPools      int            `json:"replacement_pools"`
	ReplacementCompleted  int            `json:"replacement_originals_completed"`
	LegitControlCompleted int            `json:"legit_control_completed"`
}

var badElementVariants = []string{
	"", "0", "1", "23", "24", "100", "-1", "+2", "not-a-number",
	" 2", "2 ", "0x2", "2.0", "5", "7", "10", "11", "14", "15",
	"17", "19", "20", "21", "22",
	"9999999999999999999999999999999999999999999999999",
}

type attackPlan struct {
	category string
	index    int
}

func runSerialAttacks(total int) attackReport {
	rep := attackReport{
		PlannedByCategory:   map[string]int{},
		RejectedByCategory:  map[string]int{},
		ErrorKinds:          map[string]int{},
		MisacceptedExamples: []string{},
		WrongKindExamples:   []string{},
	}

	node := newNode(32)
	windowNode := newNode(32)

	// Shared fixtures for token categories.
	if _, err := node.ReceiveCommit("cross-owner", "grp23", "2"); err != nil {
		panic(err)
	}
	crossTok, err := node.IssueAntiCloggingToken("cross-owner")
	if err != nil {
		panic(err)
	}
	if _, err := node.ReceiveCommit("cross-attacker", "grp23", "4"); err != nil {
		panic(err)
	}
	if _, err := node.ReceiveCommit("reuse-victim", "grp23", "2"); err != nil {
		panic(err)
	}
	reuseTok, err := node.IssueAntiCloggingToken("reuse-victim")
	if err != nil {
		panic(err)
	}
	if _, err := node.AcceptCommit("reuse-victim", reuseTok.Value); err != nil {
		panic(err)
	}

	const replacementPools = 200
	for i := 0; i < replacementPools; i++ {
		peer := fmt.Sprintf("repl-pool-%03d", i)
		if _, err := node.ReceiveCommit(peer, "grp23", "2"); err != nil {
			panic(err)
		}
	}
	rep.ReplacementPools = replacementPools

	weights := []struct {
		name   string
		weight int
	}{
		{"bad_element", 25},
		{"bad_group", 10},
		{"cross_token", 25},
		{"reused_token", 15},
		{"expired_token", 10},
		{"commit_replacement", 15},
	}
	plans := make([]attackPlan, 0, total)
	assigned := 0
	for i, w := range weights {
		count := total * w.weight / 100
		if i == len(weights)-1 {
			count = total - assigned
		}
		assigned += count
		rep.PlannedByCategory[w.name] = count
		for j := 0; j < count; j++ {
			plans = append(plans, attackPlan{category: w.name, index: j})
		}
	}
	rng := rand.New(rand.NewSource(20261209))
	rng.Shuffle(len(plans), func(i, j int) { plans[i], plans[j] = plans[j], plans[i] })

	for seq, plan := range plans {
		rep.Total++
		var callErr error
		expectedKind := ""

		switch plan.category {
		case "bad_element":
			variant := badElementVariants[plan.index%len(badElementVariants)]
			_, callErr = node.ReceiveCommit("attack-bad-element", "grp23", variant)
			expectedKind = "bad_element"

		case "bad_group":
			if plan.index%2 == 0 {
				_, callErr = node.ReceiveCommit("attack-bad-group", "legacy-modp", "2")
				expectedKind = "weak_group"
			} else {
				group := []string{"grp99", "", "LEGACY-MODP", "grp-bogus"}[plan.index%4]
				_, callErr = node.ReceiveCommit("attack-bad-group", group, "2")
				expectedKind = "unknown_group"
			}

		case "cross_token":
			if plan.index%9 == 0 {
				freshAttacker := fmt.Sprintf("cross-fresh-%07d", seq)
				if _, err := node.ReceiveCommit(freshAttacker, "grp23", "4"); err != nil {
					panic(err)
				}
				_, callErr = node.AcceptCommit(freshAttacker, crossTok.Value)
			} else {
				_, callErr = node.AcceptCommit("cross-attacker", crossTok.Value)
			}
			expectedKind = "token_mismatch"

		case "reused_token":
			_, callErr = node.AcceptCommit("reuse-victim", reuseTok.Value)
			expectedKind = "token_reused"

		case "expired_token":
			w := int64(plan.index)
			peer := fmt.Sprintf("expired-%07d", plan.index)
			windowNode.SetNow(w*10 + 3)
			if _, err := windowNode.ReceiveCommit(peer, "grp23", "2"); err != nil {
				panic(err)
			}
			tok, err := windowNode.IssueAntiCloggingToken(peer)
			if err != nil {
				panic(err)
			}
			windowNode.SetNow((w+4)*10 + 3)
			_, callErr = windowNode.AcceptCommit(peer, tok.Value)
			expectedKind = "token_expired"

		case "commit_replacement":
			poolPeer := fmt.Sprintf("repl-pool-%03d", plan.index%replacementPools)
			switch plan.index % 5 {
			case 0:
				_, callErr = node.ReceiveCommit(poolPeer, "grp23", "1")
				expectedKind = "bad_element"
			case 1:
				_, callErr = node.ReceiveCommit(poolPeer, "grp23", "24")
				expectedKind = "bad_element"
			case 2:
				_, callErr = node.ReceiveCommit(poolPeer, "grp23", "5")
				expectedKind = "bad_element"
			case 3:
				_, callErr = node.ReceiveCommit(poolPeer, "grp23", "4")
				expectedKind = "commit_conflict"
			default:
				_, callErr = node.ReceiveCommit(poolPeer, "grp23", "18")
				expectedKind = "commit_conflict"
			}
		}

		kind := errorKind(callErr)
		if callErr == nil {
			rep.Misaccepted++
			if len(rep.MisacceptedExamples) < 20 {
				rep.MisacceptedExamples = append(rep.MisacceptedExamples,
					fmt.Sprintf("seq=%d category=%s index=%d", seq, plan.category, plan.index))
			}
			continue
		}
		rep.Dropped++
		rep.ErrorKinds[kind]++
		if kind == expectedKind {
			rep.RejectedByCategory[plan.category]++
		} else {
			rep.WrongKind++
			if len(rep.WrongKindExamples) < 20 {
				rep.WrongKindExamples = append(rep.WrongKindExamples,
					fmt.Sprintf("seq=%d category=%s expected=%s got=%s err=%v", seq, plan.category, expectedKind, kind, callErr))
			}
		}
	}

	// Control 1: the cross-source owner token is still redeemable and completes.
	ownerMembership, err := node.AcceptCommit("cross-owner", crossTok.Value)
	if err != nil {
		rep.WrongKindExamples = append(rep.WrongKindExamples, "cross owner token no longer usable: "+err.Error())
	} else {
		rep.ControlOwnerRedeemed = 1
		if _, err := node.ExchangeConfirm("cross-owner", ownerMembership.Confirm); err != nil {
			rep.WrongKindExamples = append(rep.WrongKindExamples, "cross owner confirm: "+err.Error())
		}
	}

	// Control 2: every replacement pool peer still holds its original commit and
	// completes the association with the original element's confirmation.
	for i := 0; i < replacementPools; i++ {
		peer := fmt.Sprintf("repl-pool-%03d", i)
		commit, ok := node.Commit(peer)
		if !ok || commit.Element != "2" {
			rep.WrongKindExamples = append(rep.WrongKindExamples, fmt.Sprintf("pool %d pinned commit=%+v ok=%v", i, commit, ok))
			continue
		}
		tok, err := node.IssueAntiCloggingToken(peer)
		if err != nil {
			rep.WrongKindExamples = append(rep.WrongKindExamples, "pool issue: "+err.Error())
			continue
		}
		m, err := node.AcceptCommit(peer, tok.Value)
		if err != nil {
			rep.WrongKindExamples = append(rep.WrongKindExamples, "pool accept: "+err.Error())
			continue
		}
		if _, err := node.ExchangeConfirm(peer, m.Confirm); err != nil {
			rep.WrongKindExamples = append(rep.WrongKindExamples, "pool confirm: "+err.Error())
			continue
		}
		rep.ReplacementCompleted++
	}

	// Control 3: a sizeable legitimate stream on the attack node must have zero
	// false rejections.
	const legitControl = 2000
	for i := 0; i < legitControl; i++ {
		peer := fmt.Sprintf("legit-control-%06d", i)
		if _, err := fullFlow(node, peer, legalElements[i%len(legalElements)]); err != nil {
			rep.WrongKindExamples = append(rep.WrongKindExamples, "legit control: "+err.Error())
		} else {
			rep.LegitControlCompleted++
		}
	}

	if rep.Total > 0 {
		rep.DropRate = float64(rep.Dropped) / float64(rep.Total)
	}
	return rep
}

type duplicateReport struct {
	Groups              int   `json:"groups"`
	Fanout              int   `json:"fanout"`
	Success             int64 `json:"success"`
	Reused              int64 `json:"reused"`
	OtherErrors         int64 `json:"other_errors"`
	Panics              int64 `json:"panics"`
	ExactWinners        bool  `json:"exact_one_winner_per_group"`
	ReplacementGroups   int   `json:"replacement_race_groups"`
	ReplacementRejected int64 `json:"replacement_race_rejected"`
	ReplacementDone     int64 `json:"replacement_race_originals_completed"`
	ReplacementPanics   int64 `json:"replacement_race_panics"`
}

func runConcurrentDuplicates(groups, fanout int) duplicateReport {
	rep := duplicateReport{Groups: groups, Fanout: fanout, ExactWinners: true}
	node := newNode(64)

	for group := 0; group < groups; group++ {
		peer := fmt.Sprintf("dup-%04d", group)
		if _, err := node.ReceiveCommit(peer, "grp23", "2"); err != nil {
			panic(err)
		}
		tok, err := node.IssueAntiCloggingToken(peer)
		if err != nil {
			panic(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var winners, replays, others int64
		for i := 0; i < fanout; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						atomic.AddInt64(&rep.Panics, 1)
					}
				}()
				<-start
				_, err := node.AcceptCommit(peer, tok.Value)
				switch {
				case err == nil:
					atomic.AddInt64(&winners, 1)
				case errors.Is(err, impl.ErrTokenReused):
					atomic.AddInt64(&replays, 1)
				default:
					atomic.AddInt64(&others, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		rep.Success += atomic.LoadInt64(&winners)
		rep.Reused += atomic.LoadInt64(&replays)
		rep.OtherErrors += atomic.LoadInt64(&others)
		if winners != 1 || replays != int64(fanout-1) || others != 0 {
			rep.ExactWinners = false
		}
	}

	// Concurrent same-address commit replacement race: the original commit is
	// pre-pinned; a barrier of replacement frames (degenerate + conflicting)
	// must all be rejected and the original must still complete.
	const replGroups = 100
	rep.ReplacementGroups = replGroups
	attacks := []string{"1", "24", "5", "4", "18", "0", "bad"}
	for group := 0; group < replGroups; group++ {
		peer := fmt.Sprintf("repl-race-%04d", group)
		if _, err := node.ReceiveCommit(peer, "grp23", "2"); err != nil {
			panic(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var rejected int64
		for i := 0; i < fanout; i++ {
			wg.Add(1)
			go func(slot int) {
				defer wg.Done()
				defer func() {
					if r := recover(); r != nil {
						atomic.AddInt64(&rep.ReplacementPanics, 1)
					}
				}()
				<-start
				element := attacks[slot%len(attacks)]
				_, err := node.ReceiveCommit(peer, "grp23", element)
				if err != nil {
					atomic.AddInt64(&rejected, 1)
				}
			}(i)
		}
		close(start)
		wg.Wait()
		rep.ReplacementRejected += atomic.LoadInt64(&rejected)

		commit, ok := node.Commit(peer)
		if !ok || commit.Element != "2" {
			rep.ExactWinners = false
			continue
		}
		tok, err := node.IssueAntiCloggingToken(peer)
		if err != nil {
			rep.ExactWinners = false
			continue
		}
		m, err := node.AcceptCommit(peer, tok.Value)
		if err != nil {
			rep.ExactWinners = false
			continue
		}
		if _, err := node.ExchangeConfirm(peer, m.Confirm); err != nil {
			rep.ExactWinners = false
			continue
		}
		rep.ReplacementDone++
	}
	return rep
}

type mixedReport struct {
	Events            int64 `json:"events"`
	AcceptedValid     int64 `json:"accepted_valid"`
	MaliciousAccepted int64 `json:"malicious_accepted"`
	MaliciousDropped  int64 `json:"malicious_dropped"`
	UnexpectedErrors  int64 `json:"unexpected_valid_errors"`
	Panics            int64 `json:"panics"`
}

func runMixedConcurrent(workers, eventsPerWorker int) mixedReport {
	rep := mixedReport{}
	node := newNode(32)
	var sequence atomic.Int64
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&rep.Panics, 1)
				}
			}()
			for i := 0; i < eventsPerWorker; i++ {
				seq := sequence.Add(1)
				kind := seq % 8
				atomic.AddInt64(&rep.Events, 1)

				switch kind {
				case 0, 1, 7:
					peer := fmt.Sprintf("mixed-valid-w%d-i%d-%d", workerID, i, seq)
					element := legalElements[int(seq)%len(legalElements)]
					if _, err := fullFlow(node, peer, element); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					} else {
						atomic.AddInt64(&rep.AcceptedValid, 1)
					}

				case 2:
					peer := fmt.Sprintf("mixed-bad-elem-%d", seq)
					_, err := node.ReceiveCommit(peer, "grp23", badElementVariants[int(seq)%len(badElementVariants)])
					if err == nil {
						atomic.AddInt64(&rep.MaliciousAccepted, 1)
					} else if errors.Is(err, impl.ErrBadElement) {
						atomic.AddInt64(&rep.MaliciousDropped, 1)
					} else {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					}

				case 3:
					group := "legacy-modp"
					if seq%2 == 0 {
						group = "grp-bogus"
					}
					_, err := node.ReceiveCommit(fmt.Sprintf("mixed-bad-group-%d", seq), group, "2")
					if err == nil {
						atomic.AddInt64(&rep.MaliciousAccepted, 1)
					} else if errors.Is(err, impl.ErrWeakGroup) || errors.Is(err, impl.ErrUnknownGroup) {
						atomic.AddInt64(&rep.MaliciousDropped, 1)
					} else {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					}

				case 4:
					owner := fmt.Sprintf("mixed-cross-owner-%d", seq)
					attacker := fmt.Sprintf("mixed-cross-attacker-%d", seq)
					if _, err := node.ReceiveCommit(owner, "grp23", "2"); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					tok, err := node.IssueAntiCloggingToken(owner)
					if err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					if _, err := node.ReceiveCommit(attacker, "grp23", "4"); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					_, err = node.AcceptCommit(attacker, tok.Value)
					if err == nil {
						atomic.AddInt64(&rep.MaliciousAccepted, 1)
					} else if errors.Is(err, impl.ErrTokenMismatch) {
						atomic.AddInt64(&rep.MaliciousDropped, 1)
					} else {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					}

				case 5:
					peer := fmt.Sprintf("mixed-reuse-%d", seq)
					if _, err := node.ReceiveCommit(peer, "grp23", "2"); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					tok, err := node.IssueAntiCloggingToken(peer)
					if err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					if _, err := node.AcceptCommit(peer, tok.Value); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					_, err = node.AcceptCommit(peer, tok.Value)
					if err == nil {
						atomic.AddInt64(&rep.MaliciousAccepted, 1)
					} else if errors.Is(err, impl.ErrTokenReused) {
						atomic.AddInt64(&rep.MaliciousDropped, 1)
					} else {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					}

				case 6:
					peer := fmt.Sprintf("mixed-repl-%d", seq)
					if _, err := node.ReceiveCommit(peer, "grp23", "2"); err != nil {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
						continue
					}
					element := []string{"1", "4", "5", "24"}[seq%4]
					_, err := node.ReceiveCommit(peer, "grp23", element)
					if err == nil {
						atomic.AddInt64(&rep.MaliciousAccepted, 1)
					} else if errors.Is(err, impl.ErrBadElement) || errors.Is(err, impl.ErrCommitConflict) {
						atomic.AddInt64(&rep.MaliciousDropped, 1)
					} else {
						atomic.AddInt64(&rep.UnexpectedErrors, 1)
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	return rep
}

type flipReport struct {
	Events          int64 `json:"events"`
	Associated      int64 `json:"associated"`
	ExpiredBoundary int64 `json:"expired_window_boundary"`
	OtherErrors     int64 `json:"other_errors"`
	Panics          int64 `json:"panics"`
	ClockFlips      int64 `json:"clock_flips"`
}

func runWindowFlip(workers, eventsPerWorker int) flipReport {
	rep := flipReport{}
	node := newNode(32)
	stop := make(chan struct{})
	var flips atomic.Int64
	go func() {
		var window int64
		for {
			select {
			case <-stop:
				return
			default:
			}
			window++
			node.SetNow(window * 10)
			flips.Add(1)
			runtime.Gosched()
		}
	}()

	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&rep.Panics, 1)
				}
			}()
			for i := 0; i < eventsPerWorker; i++ {
				peer := fmt.Sprintf("flip-w%d-i%d", workerID, i)
				_, err := fullFlow(node, peer, legalElements[i%len(legalElements)])
				atomic.AddInt64(&rep.Events, 1)
				switch {
				case err == nil:
					atomic.AddInt64(&rep.Associated, 1)
				case errors.Is(err, impl.ErrTokenExpired):
					atomic.AddInt64(&rep.ExpiredBoundary, 1)
				default:
					atomic.AddInt64(&rep.OtherErrors, 1)
				}
			}
		}(worker)
	}
	wg.Wait()
	close(stop)
	rep.ClockFlips = flips.Load()
	return rep
}

type reconnectReport struct {
	Cycles     int64 `json:"reconnect_cycles"`
	Errors     int64 `json:"errors"`
	Panics     int64 `json:"panics"`
	FinalAssoc int64 `json:"final_associated"`
	Workers    int   `json:"workers"`
	Rounds     int   `json:"rounds_per_worker"`
}

func runReconnectChurn(workers, rounds int) reconnectReport {
	rep := reconnectReport{Workers: workers, Rounds: rounds}
	node := newNode(64)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&rep.Panics, 1)
				}
			}()
			peer := fmt.Sprintf("reconnect-%d", worker)
			for round := 0; round < rounds; round++ {
				element := legalElements[round%len(legalElements)]
				if _, err := fullFlow(node, peer, element); err != nil {
					atomic.AddInt64(&rep.Errors, 1)
					continue
				}
				if err := node.Disconnect(peer); err != nil {
					atomic.AddInt64(&rep.Errors, 1)
				}
			}
			// Final restart leaves the peer associated.
			if _, err := fullFlow(node, peer, legalElements[0]); err == nil {
				atomic.AddInt64(&rep.FinalAssoc, 1)
			} else {
				atomic.AddInt64(&rep.Errors, 1)
			}
		}(w)
	}
	wg.Wait()
	rep.Cycles = int64(workers * rounds)
	return rep
}

type traceRecord map[string]any

func writeBoundaryTrace(path string) error {
	node := newNode(32)
	records := make([]traceRecord, 0, 64)
	seq := 0
	record := func(phase, peer, category string, window int64, accepted bool, result string) {
		seq++
		records = append(records, traceRecord{
			"seq": seq, "phase": phase, "peer": peer, "category": category,
			"window": window, "result": result, "accepted": accepted,
			"ts": time.Now().UnixNano(),
		})
	}

	// Deterministic window-boundary token lifecycle.
	node.SetNow(9)
	if _, err := node.ReceiveCommit("trace-window", "grp23", "2"); err != nil {
		return err
	}
	tok, err := node.IssueAntiCloggingToken("trace-window")
	if err != nil {
		return err
	}
	record("window_issue", "trace-window", "token_issue", 0, true, "token_issued")
	node.SetNow(10)
	if _, err := node.AcceptCommit("trace-window", tok.Value); err != nil {
		record("window_cross", "trace-window", "expired_token", 1, false, errorKind(err))
	} else {
		record("window_cross", "trace-window", "token_redeem", 1, true, "accepted")
	}

	// Headline attack 1: same-address commit replacement with a degenerate frame.
	if _, err := node.ReceiveCommit("trace-replace", "grp23", "2"); err != nil {
		return err
	}
	if _, err := node.ReceiveCommit("trace-replace", "grp23", "1"); err != nil {
		record("commit_replacement", "trace-replace", "degenerate_element", 1, false, errorKind(err))
	}
	commit, _ := node.Commit("trace-replace")
	record("commit_pinned", "trace-replace", "original_kept", 1, commit.Element == "2", "pinned:"+commit.Element)

	// Headline attack 2: cross-source token redemption.
	if _, err := node.ReceiveCommit("trace-owner", "grp23", "2"); err != nil {
		return err
	}
	ownerTok, err := node.IssueAntiCloggingToken("trace-owner")
	if err != nil {
		return err
	}
	if _, err := node.ReceiveCommit("trace-attacker", "grp23", "4"); err != nil {
		return err
	}
	if _, err := node.AcceptCommit("trace-attacker", ownerTok.Value); err != nil {
		record("cross_source", "trace-attacker", "cross_address_token", 1, false, errorKind(err))
	}
	if _, err := node.AcceptCommit("trace-owner", ownerTok.Value); err == nil {
		record("owner_control", "trace-owner", "owner_token_still_valid", 1, true, "accepted")
	}

	// Concurrent interleaving burst with completion order.
	const burst = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	completion := 0
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			peer := fmt.Sprintf("trace-burst-%02d", slot)
			element := legalElements[slot%len(legalElements)]
			err := func() error {
				if _, e := node.ReceiveCommit(peer, "grp23", element); e != nil {
					return e
				}
				t, e := node.IssueAntiCloggingToken(peer)
				if e != nil {
					return e
				}
				m, e := node.AcceptCommit(peer, t.Value)
				if e != nil {
					return e
				}
				_, e = node.ExchangeConfirm(peer, m.Confirm)
				return e
			}()
			mu.Lock()
			completion++
			order := completion
			mu.Unlock()
			kind := "accepted"
			accepted := err == nil
			if err != nil {
				kind = errorKind(err)
			}
			mu.Lock()
			records = append(records, traceRecord{
				"seq": seq + order, "phase": "concurrent_burst", "peer": peer,
				"category": "full_flow", "window": 1, "result": kind,
				"accepted": accepted, "completion_order": order, "ts": time.Now().UnixNano(),
			})
			mu.Unlock()
		}(i)
	}
	close(start)
	wg.Wait()

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, rec := range records {
		if err := encoder.Encode(rec); err != nil {
			return err
		}
	}
	return nil
}

type acceptanceReport struct {
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      time.Time       `json:"finished_at"`
	GoVersion       string          `json:"go_version"`
	CPUs            int             `json:"cpus"`
	Args            map[string]any  `json:"args"`
	Benchmark       benchmarkReport `json:"goal1_benchmark"`
	WindowSampling  windowReport    `json:"goal1_window_sampling"`
	SerialAttack    attackReport    `json:"goal2_serial_100k"`
	ConcurrentDup   duplicateReport `json:"concurrency_duplicate_and_replacement"`
	MixedConcurrent mixedReport     `json:"concurrency_mixed"`
	WindowFlip      flipReport      `json:"concurrency_window_flip"`
	ReconnectChurn  reconnectReport `json:"concurrency_reconnect_churn"`
	GoroutinesStart int             `json:"goroutines_start"`
	GoroutinesEnd   int             `json:"goroutines_end_after_gc"`
	HeapAllocMB     float64         `json:"heap_alloc_mb_after_gc"`
	TracePath       string          `json:"trace_path"`
	ReportPath      string          `json:"report_path"`
	Pass            bool            `json:"pass"`
	Failures        []string        `json:"failures"`
}

func goVersion() string {
	if data, err := os.ReadFile("/proc/version"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 2 {
			return fields[2]
		}
	}
	return runtime.Version()
}

func evaluateReport(rep *acceptanceReport, attackTotal int) bool {
	if !rep.Benchmark.OpsThresholdMet {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal1: serial max group ops/window=%d exceeds 32", rep.Benchmark.SerialMaxOpsPerWindow))
	}
	if !rep.Benchmark.RateThresholdMet {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal1: serial %.1f assoc/s below baseline %.0f", rep.Benchmark.SerialPerSecond, rep.Benchmark.BaselinePerSecond))
	}
	if !rep.WindowSampling.ColdThresholdMet {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal1: cold window group ops=%d exceeds 32", rep.WindowSampling.ColdGroupOps))
	}
	if !rep.WindowSampling.SweepThresholdMet {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal1: sweep max ops/window=%d exceeds 32", rep.WindowSampling.SweepMaxOpsPerWindow))
	}

	atk := rep.SerialAttack
	if atk.Total != attackTotal {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: attack total=%d want %d", atk.Total, attackTotal))
	}
	if atk.Misaccepted != 0 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: misaccepted=%d (must be 0)", atk.Misaccepted))
	}
	if atk.Dropped != atk.Total {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: dropped=%d/%d (rejection rate must be 100%%)", atk.Dropped, atk.Total))
	}
	if atk.WrongKind != 0 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: %d attacks rejected with unexpected error kind", atk.WrongKind))
	}
	for category, planned := range atk.PlannedByCategory {
		if rejected := atk.RejectedByCategory[category]; rejected != planned {
			rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: category %s rejected=%d planned=%d", category, rejected, planned))
		}
	}
	if atk.ControlOwnerRedeemed != 1 {
		rep.Failures = append(rep.Failures, "goal2: cross-source owner token was not preserved")
	}
	if atk.ReplacementCompleted != atk.ReplacementPools {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: replacement originals completed=%d/%d", atk.ReplacementCompleted, atk.ReplacementPools))
	}
	if atk.LegitControlCompleted != 2000 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goal2: legit control completed=%d/2000", atk.LegitControlCompleted))
	}

	dup := rep.ConcurrentDup
	if dup.Panics != 0 || !dup.ExactWinners || dup.Success != int64(dup.Groups) || dup.Reused != int64(dup.Groups*(dup.Fanout-1)) || dup.OtherErrors != 0 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("concurrency: duplicate winner invariant failed %+v", dup))
	}
	if dup.ReplacementPanics != 0 || dup.ReplacementDone != int64(dup.ReplacementGroups) || dup.ReplacementRejected != int64(dup.ReplacementGroups*dup.Fanout) {
		rep.Failures = append(rep.Failures, fmt.Sprintf("concurrency: replacement race invariant failed %+v", dup))
	}

	mixed := rep.MixedConcurrent
	if mixed.Panics != 0 || mixed.MaliciousAccepted != 0 || mixed.UnexpectedErrors != 0 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("concurrency: mixed invariant failed %+v", mixed))
	}
	flip := rep.WindowFlip
	if flip.Panics != 0 || flip.OtherErrors != 0 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("concurrency: window flip invariant failed %+v", flip))
	}
	rc := rep.ReconnectChurn
	if rc.Panics != 0 || rc.Errors != 0 || rc.FinalAssoc != int64(rc.Workers) {
		rep.Failures = append(rep.Failures, fmt.Sprintf("concurrency: reconnect churn invariant failed %+v", rc))
	}
	if rep.GoroutinesEnd > rep.GoroutinesStart+16 {
		rep.Failures = append(rep.Failures, fmt.Sprintf("goroutine leak suspected: start=%d end=%d", rep.GoroutinesStart, rep.GoroutinesEnd))
	}
	return len(rep.Failures) == 0
}

func main() {
	associationCount := flag.Int("associations", 20000, "serial+concurrent full associations for goal-1 throughput")
	attackCount := flag.Int("attacks", 100000, "mixed malicious requests for goal 2")
	workers := flag.Int("workers", 32, "concurrent workers")
	eventsPerWorker := flag.Int("events-per-worker", 250, "mixed events per worker")
	outDir := flag.String("outdir", "validation/runs", "artifact directory")
	tracePath := flag.String("trace", "", "JSONL trace path")
	baselineRate := flag.Float64("baseline-rate", baselineAssociationsPerSecond, "minimum serial associations per second")
	cpuProfile := flag.String("cpuprofile", "", "write CPU pprof profile to this path")
	traceOut := flag.String("trace-out", "", "write Go execution trace to this path")
	flag.Parse()

	started := time.Now()
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create outdir: %v\n", err)
		os.Exit(2)
	}
	jsonlTrace := *tracePath
	if jsonlTrace == "" {
		jsonlTrace = filepath.Join(*outDir, fmt.Sprintf("trace-%d.jsonl", started.UnixNano()))
	}

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cpu profile: %v\n", err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "start cpu profile: %v\n", err)
			os.Exit(2)
		}
		defer func() { pprof.StopCPUProfile(); f.Close() }()
	}
	if *traceOut != "" {
		f, err := os.Create(*traceOut)
		if err != nil {
			fmt.Fprintf(os.Stderr, "trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(f); err != nil {
			fmt.Fprintf(os.Stderr, "start trace: %v\n", err)
			os.Exit(2)
		}
		defer func() { trace.Stop(); f.Close() }()
	}

	runtime.GC()
	goroutinesStart := runtime.NumGoroutine()

	report := acceptanceReport{
		StartedAt:       started,
		GoVersion:       goVersion(),
		CPUs:            runtime.NumCPU(),
		Args:            map[string]any{"associations": *associationCount, "attacks": *attackCount, "workers": *workers, "events_per_worker": *eventsPerWorker, "baseline_rate": *baselineRate},
		TracePath:       jsonlTrace,
		GoroutinesStart: goroutinesStart,
		Failures:        []string{},
	}

	fmt.Fprintln(os.Stderr, "[1/7] goal1 benchmark ...")
	report.Benchmark = runBenchmark(*associationCount, *workers, *baselineRate)
	fmt.Fprintf(os.Stderr, "      serial=%.0f assoc/s concurrent=%.0f assoc/s groupOps=%d\n",
		report.Benchmark.SerialPerSecond, report.Benchmark.ConcurrentPerSecond, report.Benchmark.SerialGroupOps)

	fmt.Fprintln(os.Stderr, "[2/7] goal1 window sampling ...")
	report.WindowSampling = runWindowSampling()
	fmt.Fprintf(os.Stderr, "      cold ops=%d sweep max/window=%d\n",
		report.WindowSampling.ColdGroupOps, report.WindowSampling.SweepMaxOpsPerWindow)

	fmt.Fprintln(os.Stderr, "[3/7] goal2 serial mixed attack stream ...")
	report.SerialAttack = runSerialAttacks(*attackCount)
	fmt.Fprintf(os.Stderr, "      total=%d dropped=%d misaccepted=%d wrongKind=%d\n",
		report.SerialAttack.Total, report.SerialAttack.Dropped, report.SerialAttack.Misaccepted, report.SerialAttack.WrongKind)

	fmt.Fprintln(os.Stderr, "[4/7] concurrency duplicate/replacement races ...")
	report.ConcurrentDup = runConcurrentDuplicates(200, 16)
	fmt.Fprintf(os.Stderr, "      dup success=%d reused=%d exact=%v replRejected=%d replDone=%d\n",
		report.ConcurrentDup.Success, report.ConcurrentDup.Reused, report.ConcurrentDup.ExactWinners,
		report.ConcurrentDup.ReplacementRejected, report.ConcurrentDup.ReplacementDone)

	fmt.Fprintln(os.Stderr, "[5/7] concurrent mixed load ...")
	report.MixedConcurrent = runMixedConcurrent(*workers, *eventsPerWorker)
	fmt.Fprintf(os.Stderr, "      events=%d valid=%d maliciousDropped=%d maliciousAccepted=%d unexpected=%d panics=%d\n",
		report.MixedConcurrent.Events, report.MixedConcurrent.AcceptedValid, report.MixedConcurrent.MaliciousDropped,
		report.MixedConcurrent.MaliciousAccepted, report.MixedConcurrent.UnexpectedErrors, report.MixedConcurrent.Panics)

	fmt.Fprintln(os.Stderr, "[6/7] window-flip + reconnect churn ...")
	report.WindowFlip = runWindowFlip(*workers, *eventsPerWorker)
	report.ReconnectChurn = runReconnectChurn(*workers, 10)
	fmt.Fprintf(os.Stderr, "      flip associated=%d expired=%d other=%d flips=%d | reconnect cycles=%d errors=%d\n",
		report.WindowFlip.Associated, report.WindowFlip.ExpiredBoundary, report.WindowFlip.OtherErrors, report.WindowFlip.ClockFlips,
		report.ReconnectChurn.Cycles, report.ReconnectChurn.Errors)

	fmt.Fprintln(os.Stderr, "[7/7] boundary trace ...")
	if err := writeBoundaryTrace(jsonlTrace); err != nil {
		report.Failures = append(report.Failures, "trace: "+err.Error())
	}

	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	report.GoroutinesEnd = runtime.NumGoroutine()
	report.HeapAllocMB = float64(mem.HeapAlloc) / 1024.0 / 1024.0
	report.FinishedAt = time.Now()
	report.Pass = evaluateReport(&report, *attackCount)

	reportPath := filepath.Join(*outDir, fmt.Sprintf("acceptance-%d.json", started.UnixNano()))
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(2)
	}
	if err := os.WriteFile(reportPath, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(2)
	}
	_ = os.WriteFile(filepath.Join(*outDir, "latest-acceptance.json"), data, 0o644)
	report.ReportPath = reportPath

	fmt.Printf("%s\n", string(data))
	if !report.Pass {
		fmt.Fprintln(os.Stderr, "ACCEPTANCE_FAILED")
		for _, failure := range report.Failures {
			fmt.Fprintf(os.Stderr, "- %s\n", failure)
		}
		os.Exit(1)
	}
	fmt.Println("ACCEPTANCE_PASS")
}
