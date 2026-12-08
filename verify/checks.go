package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"

	impl "gsb/batch67-go-game-dev-04"
)

func isErr(err error, target error) bool { return errors.Is(err, target) }

// RunSnapshotChecks verifies round-trip continuity, repeated restore, and
// rejection of malformed/tampered/inconsistent blobs with atomic preservation
// of the live state.
func RunSnapshotChecks() *Report {
	rep := newReport("snapshot-restore-continuity")
	cfg := cfgAcceptance()
	a := impl.NewLadderClimbArbiter(cfg)
	if err := a.AddLadder(impl.LadderSpec{ID: "L", CenterX: 100, BottomY: 0, TopY: 40, Quota: 1}); err != nil {
		rep.fail("setup", err.Error())
		return rep
	}
	if err := a.AddEntity("a", 100, 0); err != nil {
		rep.fail("add-a", err.Error())
		return rep
	}
	if _, err := a.Enter("a", "L"); err != nil {
		rep.fail("enter", err.Error())
		return rep
	}
	if _, err := a.Climb("a", 1, 4); err != nil {
		rep.fail("climb-4", err.Error())
		return rep
	}
	if _, err := a.Climb("a", 1, 3); err != nil {
		rep.fail("climb-3", err.Error())
		return rep
	}
	data, err := a.Snapshot()
	if err != nil || len(data) == 0 {
		rep.fail("snapshot", fmt.Sprintf("data=%d err=%v", len(data), err))
		return rep
	}

	restored := impl.NewLadderClimbArbiter(cfg)
	if err := restored.Restore(data); err != nil {
		rep.fail("restore-roundtrip", err.Error())
		return rep
	}
	st, err := restored.Entity("a")
	if err != nil {
		rep.fail("restored-entity", err.Error())
		return rep
	}
	if st.Phase != impl.PhaseClimbing || st.Progress != 7 || st.Y != 7 || st.X != 100 || st.Height != 40 {
		rep.fail("progress-continuity", fmt.Sprintf("restored=%+v want climbing progress=7 y=7 x=100 height=40", st))
	} else {
		rep.pass("progress-survives-restore", "progress=7, position and centre alignment restored (no re-zero)")
	}
	if used, _ := restored.QuotaUsed("L"); used != 1 {
		rep.fail("restored-quota", fmt.Sprintf("used=%d want 1", used))
	}
	st, err = restored.Climb("a", 1, 4)
	if err != nil {
		rep.fail("climb-after-restore", err.Error())
		return rep
	}
	if st.Progress != 11 {
		rep.fail("post-restore-continuation", fmt.Sprintf("progress after +4 = %d want 11", st.Progress))
	} else {
		rep.pass("climb-continues-from-snapshot", "post-restore +4 advances 7 -> 11 (timer not restarted)")
	}

	// Repeated snapshot/restore cycles must keep the trajectory consistent.
	cycles := 200
	current := restored
	for i := 0; i < cycles; i++ {
		blob, err := current.Snapshot()
		if err != nil {
			rep.fail(fmt.Sprintf("cycle-%d-snapshot", i), err.Error())
			return rep
		}
		next := impl.NewLadderClimbArbiter(cfg)
		if err := next.Restore(blob); err != nil {
			rep.fail(fmt.Sprintf("cycle-%d-restore", i), err.Error())
			return rep
		}
		p, _ := next.Entity("a")
		if p.Progress != 11 {
			rep.fail(fmt.Sprintf("cycle-%d-progress", i), fmt.Sprintf("progress=%d want 11", p.Progress))
			return rep
		}
		current = next
	}
	rep.metric("snapshot_restore_cycles", int64(cycles))
	rep.pass("repeated-snapshot-restore", fmt.Sprintf("%d cycles preserved all state", cycles))

	// Malformed blobs must be rejected with ErrBadSnapshot and leave live state.
	badBlobs := map[string][]byte{
		"nil":            nil,
		"empty":          {},
		"garbage":        []byte("not-a-ladder-snapshot"),
		"truncated-json": []byte(`{"magic":"ladder-climb-arbiter/v1",`),
		"wrong-magic":    []byte(`{"magic":"nope","version":1,"payload":{},"sum":0}`),
		"trailing-junk":  append(append([]byte(nil), data...), 'x'),
	}
	for name, blob := range badBlobs {
		if err := a.Restore(blob); !isErr(err, impl.ErrBadSnapshot) {
			rep.fail("reject-"+name, fmt.Sprintf("err=%v want ErrBadSnapshot", err))
		}
	}
	// A flipped checksum digit must be rejected by the integrity check.
	tamperedChecksum := flipChecksum(data)
	if err := a.Restore(tamperedChecksum); !isErr(err, impl.ErrBadSnapshot) {
		rep.fail("reject-checksum-tamper", fmt.Sprintf("err=%v want ErrBadSnapshot", err))
	}
	// A checksum-valid but semantically impossible payload is rejected by
	// cross-reference validation.
	negativeFrame := mutateSnapshot(data, func(payload map[string]any) {
		payload["frame"] = -1
	})
	if err := a.Restore(negativeFrame); !isErr(err, impl.ErrBadSnapshot) {
		rep.fail("reject-negative-frame", fmt.Sprintf("err=%v want ErrBadSnapshot", err))
	}
	badQuota := mutateSnapshot(data, func(payload map[string]any) {
		ladders, _ := payload["ladders"].([]any)
		if len(ladders) > 0 {
			l0, _ := ladders[0].(map[string]any)
			l0["quota"] = 9
		}
	})
	if err := a.Restore(badQuota); !isErr(err, impl.ErrBadSnapshot) {
		rep.fail("reject-inconsistent-quota", fmt.Sprintf("err=%v want ErrBadSnapshot", err))
	}
	orphanWaiter := mutateSnapshot(data, func(payload map[string]any) {
		climbers, _ := payload["climbers"].([]any)
		if len(climbers) > 0 {
			c0, _ := climbers[0].(map[string]any)
			c0["phase"] = 4 // PhaseWaiting without queue membership
		}
	})
	if err := a.Restore(orphanWaiter); !isErr(err, impl.ErrBadSnapshot) {
		rep.fail("reject-orphan-waiter", fmt.Sprintf("err=%v want ErrBadSnapshot", err))
	}
	rep.pass("malformed-snapshots-rejected", "nil/garbage/truncated/wrong-magic/tampered/inconsistent all -> ErrBadSnapshot")

	live, _ := a.Entity("a")
	if live.Phase != impl.PhaseClimbing || live.Progress != 7 || live.X != 100 {
		rep.fail("live-state-atomic", fmt.Sprintf("live after failed restores=%+v want climbing p7 x100", live))
	} else {
		rep.pass("failed-restore-is-atomic", "original arbiter state untouched after every rejected blob")
	}
	return rep
}

// mutateSnapshot decodes the envelope, applies mutate to the decoded payload
// object, re-encodes the payload with a fresh checksum (or not, depending on
// the mutation) and returns a new envelope blob.
func mutateSnapshot(data []byte, mutate func(map[string]any)) []byte {
	var envelope map[string]any
	if err := json.Unmarshal(data, &envelope); err != nil {
		return data
	}
	rawPayload, err := json.Marshal(envelope["payload"])
	if err != nil {
		return data
	}
	var payload map[string]any
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return data
	}
	mutate(payload)
	newPayload, err := json.Marshal(payload)
	if err != nil {
		return data
	}
	hasher := fnv.New64a()
	_, _ = hasher.Write(newPayload)
	envelope["payload"] = json.RawMessage(newPayload)
	envelope["sum"] = hasher.Sum64()
	out, err := json.Marshal(envelope)
	if err != nil {
		return data
	}
	return out
}

// RunBoundaryChecks exercises validation, sentinel errors, duplicate and
// out-of-range inputs and weird configurations without panicking.
func RunBoundaryChecks() *Report {
	rep := newReport("boundary-error-matrix")
	a := impl.NewLadderClimbArbiter(cfgAcceptance())

	checkErr := func(name string, err error, target error) {
		if !isErr(err, target) {
			rep.fail(name, fmt.Sprintf("err=%v want %v", err, target))
		}
	}

	checkErr("ladder-empty-id", a.AddLadder(impl.LadderSpec{ID: "", CenterX: 0, BottomY: 0, TopY: 10, Quota: 1}), impl.ErrInvalidSpec)
	checkErr("ladder-negative-quota", a.AddLadder(impl.LadderSpec{ID: "nq", BottomY: 0, TopY: 10, Quota: -1}), impl.ErrInvalidSpec)
	checkErr("ladder-zero-quota", a.AddLadder(impl.LadderSpec{ID: "zq", BottomY: 0, TopY: 10, Quota: 0}), impl.ErrInvalidSpec)
	checkErr("ladder-flat", a.AddLadder(impl.LadderSpec{ID: "flat", BottomY: 5, TopY: 5, Quota: 1}), impl.ErrInvalidSpec)
	checkErr("ladder-inverted", a.AddLadder(impl.LadderSpec{ID: "inv", BottomY: 20, TopY: 10, Quota: 1}), impl.ErrInvalidSpec)
	if err := a.AddLadder(impl.LadderSpec{ID: "L", CenterX: 100, BottomY: 0, TopY: 40, Quota: 1}); err != nil {
		rep.fail("add-L", err.Error())
		return rep
	}
	checkErr("ladder-duplicate", a.AddLadder(impl.LadderSpec{ID: "L", CenterX: 100, BottomY: 0, TopY: 40, Quota: 1}), impl.ErrLadderExists)
	checkErr("entity-empty-id", a.AddEntity("", 0, 0), impl.ErrInvalidRequest)
	if err := a.AddEntity("e", 100, 0); err != nil {
		rep.fail("add-e", err.Error())
		return rep
	}
	checkErr("entity-duplicate", a.AddEntity("e", 100, 0), impl.ErrEntityExists)

	_, err := a.Enter("ghost", "L")
	checkErr("enter-unknown-entity", err, impl.ErrEntityNotFound)
	_, err = a.Enter("e", "nope")
	checkErr("enter-unknown-ladder", err, impl.ErrLadderNotFound)
	_, err = a.Entity("ghost")
	checkErr("entity-unknown", err, impl.ErrEntityNotFound)
	_, err = a.Ladder("nope")
	checkErr("ladder-unknown", err, impl.ErrLadderNotFound)
	_, err = a.QuotaUsed("nope")
	checkErr("quota-unknown", err, impl.ErrLadderNotFound)
	_, err = a.Waiters("nope")
	checkErr("waiters-unknown", err, impl.ErrLadderNotFound)
	_, err = a.SetExitClearance("nope", true)
	checkErr("clear-unknown", err, impl.ErrLadderNotFound)
	checkErr("advance-regression", a.AdvanceTo(5), nil) // establish frame 5
	checkErr("advance-backward", a.AdvanceTo(4), impl.ErrFrameRegression)
	if f := a.Frame(); f != 5 {
		rep.fail("frame-unchanged", fmt.Sprintf("frame=%d want 5", f))
	}
	if err := a.AdvanceTo(5); err != nil {
		rep.fail("advance-same-frame", err.Error())
	}

	// Alignment tolerance zero: exact centre accepted, one unit off rejected.
	zeroTol := impl.NewLadderClimbArbiter(impl.LadderConfig{MaxClimbPerFrame: 4, TopWaitFrames: 3, AlignTolerance: 0})
	if err := zeroTol.AddLadder(impl.LadderSpec{ID: "Z", CenterX: 0, BottomY: 0, TopY: 10, Quota: 1}); err != nil {
		rep.fail("zero-tol-ladder", err.Error())
		return rep
	}
	if err := zeroTol.AddEntity("z1", 0, 0); err != nil {
		rep.fail("add-z1", err.Error())
		return rep
	}
	if _, err := zeroTol.Enter("z1", "Z"); err != nil {
		rep.fail("zero-tol-exact", fmt.Sprintf("exact centre rejected: %v", err))
	}
	if _, err := zeroTol.Leave("z1", 0); err != nil {
		rep.fail("zero-tol-release", err.Error())
	}
	if err := zeroTol.AddEntity("z2", 1, 0); err != nil {
		rep.fail("add-z2", err.Error())
		return rep
	}
	if _, err := zeroTol.Enter("z2", "Z"); !isErr(err, impl.ErrAlignTooFar) {
		rep.fail("zero-tol-offbyone", fmt.Sprintf("err=%v want ErrAlignTooFar", err))
	}

	// Full-queue duplicate and withdraw semantics.
	q := impl.NewLadderClimbArbiter(cfgAcceptance())
	_ = q.AddLadder(impl.LadderSpec{ID: "Q", CenterX: 0, BottomY: 0, TopY: 10, Quota: 1})
	_ = q.AddEntity("lead", 0, 0)
	_ = q.AddEntity("w", 50, 0)
	if _, err := q.Enter("lead", "Q"); err != nil {
		rep.fail("q-lead", err.Error())
		return rep
	}
	if _, err := q.Enter("w", "Q"); err != nil {
		rep.fail("q-w", err.Error())
		return rep
	}
	if _, err := q.Enter("w", "Q"); !isErr(err, impl.ErrAlreadyQueued) {
		rep.fail("duplicate-queue", fmt.Sprintf("err=%v want ErrAlreadyQueued", err))
	}
	if _, err := q.Enter("lead", "Q"); !isErr(err, impl.ErrAlreadyClimbing) {
		rep.fail("reenter-climbing", fmt.Sprintf("err=%v want ErrAlreadyClimbing", err))
	}
	if _, err := q.Leave("w", 0); err != nil {
		rep.fail("waiter-withdraw", err.Error())
	}
	if ws, _ := q.Waiters("Q"); len(ws) != 0 {
		rep.fail("withdraw-queue", fmt.Sprintf("waiters=%v want empty", ws))
	}
	if st, _ := q.Entity("w"); st.Phase != impl.PhaseFree || st.X != 50 {
		rep.fail("withdraw-state", fmt.Sprintf("w=%+v want free at spawn x=50", st))
	}
	if _, err := q.Leave("w", 0); !isErr(err, impl.ErrNotClimbing) {
		rep.fail("leave-free", fmt.Sprintf("err=%v want ErrNotClimbing", err))
	}
	if _, err := q.Leave("ghost", 0); !isErr(err, impl.ErrEntityNotFound) {
		rep.fail("leave-unknown", fmt.Sprintf("err=%v want ErrEntityNotFound", err))
	}

	// Invalid climb arguments and phase guards.
	if _, err := q.Climb("lead", 0, 1); !isErr(err, impl.ErrInvalidRequest) {
		rep.fail("climb-dir-zero", fmt.Sprintf("err=%v", err))
	}
	if _, err := q.Climb("lead", 2, 1); !isErr(err, impl.ErrInvalidRequest) {
		rep.fail("climb-dir-two", fmt.Sprintf("err=%v", err))
	}
	if _, err := q.Climb("lead", 1, 0); !isErr(err, impl.ErrInvalidRequest) {
		rep.fail("climb-dist-zero", fmt.Sprintf("err=%v", err))
	}
	if _, err := q.Climb("w", 1, 1); !isErr(err, impl.ErrNotClimbing) {
		rep.fail("climb-free", fmt.Sprintf("err=%v want ErrNotClimbing", err))
	}

	// Extreme coordinates must not panic and must validate as a real segment.
	extreme := impl.NewLadderClimbArbiter(cfgAcceptance())
	if err := extreme.AddLadder(impl.LadderSpec{ID: "X", CenterX: 1 << 30, BottomY: -1 << 30, TopY: 1 << 30, Quota: 2}); err != nil {
		rep.fail("extreme-ladder", err.Error())
	}
	if ls, err := extreme.Ladder("X"); err != nil || ls.Quota != 2 {
		rep.fail("extreme-read", fmt.Sprintf("ls=%+v err=%v", ls, err))
	}
	// Overflowing span is rejected as an invalid spec rather than producing a
	// negative segment height.
	overflow := impl.NewLadderClimbArbiter(cfgAcceptance())
	err = overflow.AddLadder(impl.LadderSpec{ID: "O", BottomY: -1 << 62, TopY: 1 << 62, Quota: 1})
	if !isErr(err, impl.ErrInvalidSpec) {
		rep.fail("overflow-span", fmt.Sprintf("err=%v want ErrInvalidSpec", err))
	}

	rep.pass("error-matrix", "all sentinel errors, duplicates, boundaries and extreme values handled")
	return rep
}

// flipChecksum flips one digit of the envelope checksum so the blob is still
// parseable JSON but fails the integrity comparison.
func flipChecksum(data []byte) []byte {
	out := append([]byte(nil), data...)
	marker := []byte(`"sum":`)
	idx := bytes.Index(out, marker)
	if idx < 0 {
		return out
	}
	pos := idx + len(marker)
	for pos < len(out) && (out[pos] < '0' || out[pos] > '9') {
		pos++
	}
	if pos < len(out) {
		if out[pos] == '0' {
			out[pos] = '1'
		} else {
			out[pos]--
		}
	}
	return out
}
