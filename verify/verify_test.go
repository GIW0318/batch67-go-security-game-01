package main

import "testing"

// TestAcceptanceTargets runs the sampled threshold scenarios against the real
// arbiter: quota entry latency and climb efficiency.
func TestAcceptanceTargets(t *testing.T) {
	rep := RunTargets("")
	for _, check := range rep.Checks {
		if !check.OK {
			t.Errorf("target check %s failed: %s", check.Name, check.Detail)
		}
	}
	if !rep.OK {
		t.Fatal("acceptance target report has violations")
	}

	thresholds := map[string]int64{
		"efficiency_max_step_units":             4,
		"efficiency_progress_range_violations":  0,
		"waiter_snap_while_waiting":             0,
		"waiter_position_changes_while_waiting": 0,
		"max_promotion_delay_frames":            0,
		"mantle_duration_frames_clear_exit":     6,
		"blocked_reactive_mantle_frames":        6,
		"blocked_top_to_free_frames":            6,
	}
	for metric, limit := range thresholds {
		value, ok := rep.Metrics[metric]
		if !ok {
			t.Errorf("metric %s not sampled", metric)
			continue
		}
		if metric == "efficiency_progress_range_violations" ||
			metric == "waiter_snap_while_waiting" ||
			metric == "waiter_position_changes_while_waiting" ||
			metric == "max_promotion_delay_frames" {
			if value != limit {
				t.Errorf("metric %s=%d want exactly %d", metric, value, limit)
			}
		} else if value > limit {
			t.Errorf("metric %s=%d exceeds threshold %d", metric, value, limit)
		}
	}
}

func TestSnapshotBoundaryAndBugDetector(t *testing.T) {
	for name, fn := range map[string]func() *Report{
		"snapshot": RunSnapshotChecks,
		"boundary": RunBoundaryChecks,
		"bugdemo":  RunBugDemo,
	} {
		rep := fn()
		for _, check := range rep.Checks {
			if !check.OK {
				t.Errorf("%s: check %s failed: %s", name, check.Name, check.Detail)
			}
		}
		if !rep.OK {
			t.Fatalf("%s report has violations", name)
		}
	}
}

func TestQuotaContention(t *testing.T) {
	rep := RunQuotaContention()
	for _, check := range rep.Checks {
		if !check.OK {
			t.Errorf("contention check %s failed: %s", check.Name, check.Detail)
		}
	}
	if !rep.OK {
		t.Fatal("quota contention report has violations")
	}
}

// TestConcurrentStressBounded is the fast CI stress; run the harness binary
// with -race and -seconds for the long-form pressure run.
func TestConcurrentStressBounded(t *testing.T) {
	rep := RunStress(12, 300, 0)
	for _, check := range rep.Checks {
		if !check.OK {
			t.Errorf("stress check %s failed: %s", check.Name, check.Detail)
		}
	}
	if !rep.OK {
		t.Fatal("concurrent stress report has violations")
	}
	if rep.Metrics["stress_panics"] != 0 {
		t.Fatalf("stress observed %d panics", rep.Metrics["stress_panics"])
	}
}
