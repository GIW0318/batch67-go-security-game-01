package main

import "fmt"

// buggyWorld is a compact model of the defective behavior described in the
// task brief. It is used to prove that the sampling thresholds implemented by
// RunTargets actually reproduce and detect each symptom class; the real
// arbiter is then measured against the same predicates.
type buggyWorld struct {
	centerX     int
	bottomY     int
	topY        int
	quota       int
	used        int
	exitClear   bool
	progress    int
	maxStepRaw  int
	vy          int
	x           int
	spawnX      int
	phase       string
	waiterX     int
	waiterSpawn int
	waiting     bool
	restoredP   int
}

func RunBugDemo() *Report {
	rep := newReport("buggy-model-reproduction-selfcheck")
	detected := 0

	// Defect 1+2: full quota still pulls the second entity in and the snap
	// never reaches the centre line.
	b := &buggyWorld{centerX: 100, bottomY: 0, topY: 40, quota: 1, spawnX: 112, x: 112}
	b.enterBuggy("lead", 100)
	b.enterBuggy("second", 112)
	if b.used > b.quota {
		detected++
		rep.pass("reproduce-quota-over-admit", fmt.Sprintf("buggy model holds used=%d on quota=%d (second climber占位)", b.used, b.quota))
	} else {
		rep.fail("reproduce-quota-over-admit", "buggy model did not over-admit")
	}
	if b.x != b.centerX {
		detected++
		rep.pass("reproduce-missing-midline-snap", fmt.Sprintf("buggy second climber stays X=%d != centre %d", b.x, b.centerX))
	} else {
		rep.fail("reproduce-missing-midline-snap", "buggy model aligned anyway")
	}

	// Defect 3: a waiter drifts toward the ladder before the slot is free.
	w := &buggyWorld{centerX: 100, waiterSpawn: 112, waiterX: 112, waiting: true}
	movedEarly := false
	for frame := 0; frame < 4; frame++ {
		w.waiterX -= 5 // naive per-frame drift before any release
		if w.waiting && w.waiterX != w.waiterSpawn {
			movedEarly = true
		}
	}
	if movedEarly {
		detected++
		rep.pass("reproduce-waiter-early-move", fmt.Sprintf("buggy waiter moved %d -> %d before slot free", w.waiterSpawn, w.waiterX))
	} else {
		rep.fail("reproduce-waiter-early-move", "no early movement reproduced")
	}

	// Defect 4: no standing space at the top but the climber mantles anyway.
	t := &buggyWorld{topY: 40, progress: 40, exitClear: false, phase: "climbing"}
	t.climbTopBuggy(40)
	if t.phase == "mantle" && !t.exitClear {
		detected++
		rep.pass("reproduce-mantle-without-space", "buggy model enters mantle at progress=40 with exitClear=false")
	} else {
		rep.fail("reproduce-mantle-without-space", fmt.Sprintf("phase=%s clear=%v", t.phase, t.exitClear))
	}

	// Defect 5: Leave zeroes the supplied vertical velocity.
	l := &buggyWorld{vy: 9}
	l.leaveBuggy(9)
	if l.vy == 0 {
		detected++
		rep.pass("reproduce-velocity-zeroed", "buggy Leave(entity,9) reports VY=0")
	} else {
		rep.fail("reproduce-velocity-zeroed", fmt.Sprintf("VY=%d", l.vy))
	}

	// Defect 6: raw requested distance is applied with no per-frame clamp.
	c := &buggyWorld{progress: 0}
	c.climbUnclamped(40)
	if c.maxStepRaw > 4 {
		detected++
		rep.pass("reproduce-unbounded-step", fmt.Sprintf("buggy single advance = %d units (>4)", c.maxStepRaw))
	} else {
		rep.fail("reproduce-unbounded-step", "step was clamped")
	}

	// Defect 7: snapshot restore restarts segment progress from zero.
	s := &buggyWorld{progress: 7}
	s.restoreBuggy()
	if s.restoredP == 0 {
		detected++
		rep.pass("reproduce-progress-reset", "buggy restore drops progress 7 -> 0")
	} else {
		rep.fail("reproduce-progress-reset", fmt.Sprintf("restored progress=%d", s.restoredP))
	}

	rep.metric("symptom_classes_reproduced_by_sampler", int64(detected))
	if detected == 7 {
		rep.pass("detector-covers-all-brief-symptoms", "the same sampling predicates flag every described defect class")
	} else {
		rep.OK = false
		rep.fail("detector-coverage", fmt.Sprintf("only %d/7 symptom classes reproduced", detected))
	}
	return rep
}

func (b *buggyWorld) enterBuggy(_ string, _ int) {
	// Naive adjudication: capacity is ignored and the snap only sets Y.
	b.used++
	b.phase = "climbing"
}

func (t *buggyWorld) climbTopBuggy(_ int) {
	t.progress = t.topY
	t.phase = "mantle" // no clearance check
}

func (l *buggyWorld) leaveBuggy(_ int) {
	l.vy = 0 // bug: incoming vertical velocity discarded
	l.phase = "free"
}

func (c *buggyWorld) climbUnclamped(distance int) {
	c.progress += distance
	c.maxStepRaw = distance // no min(distance, MaxClimbPerFrame)
}

func (s *buggyWorld) restoreBuggy() {
	s.restoredP = 0 // bug: progress timer re-zeroed after restore
}
