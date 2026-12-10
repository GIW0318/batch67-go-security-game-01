package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-coredump-dumpable-gate"
)

func testDumpConfig() impl.DumpConfig {
	return impl.DumpConfig{MaxProcs: 8, SuidDumpable: 1}
}

func newDumpGate(t *testing.T) *impl.DumpGate {
	t.Helper()
	return impl.NewDumpGate(testDumpConfig())
}

func registerProc(t *testing.T, gate *impl.DumpGate, pid, uid string) impl.ProcRecord {
	t.Helper()
	record, err := gate.Register(pid, uid)
	if err != nil {
		t.Fatalf("Register(%s, %s): %v", pid, uid, err)
	}
	return record
}

func dumpable(t *testing.T, gate *impl.DumpGate, pid string, epoch uint64) impl.DumpVerdict {
	t.Helper()
	verdict, err := gate.Dumpable(pid, epoch)
	if err != nil {
		t.Fatalf("Dumpable(%s, %d): %v", pid, epoch, err)
	}
	return verdict
}

func TestNewDumpGateStartsEmpty(t *testing.T) {
	cfg := testDumpConfig()
	gate := impl.NewDumpGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.ProcCount(); got != 0 {
		t.Fatalf("ProcCount() = %d, want no registered processes", got)
	}
	if _, ok := gate.Proc("pid-41"); ok {
		t.Fatal("Proc reported a process that was never registered")
	}
	if got := gate.Procs(); len(got) != 0 {
		t.Fatalf("Procs() = %+v, want none", got)
	}
	if got := gate.ExitedProcs(); len(got) != 0 {
		t.Fatalf("ExitedProcs() = %+v, want none", got)
	}
	if _, ok := gate.ProcEpoch("pid-41"); ok {
		t.Fatal("ProcEpoch reported an epoch for an unregistered process")
	}
	if got := gate.Trace("pid-41"); len(got) != 0 {
		t.Fatalf("Trace() = %+v, want no credential changes", got)
	}
	stats := gate.Stats()
	if stats.Procs != 0 || stats.Open != 0 || stats.Registered != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	record := registerProc(t, gate, "pid-41", "uid-1000")
	if record.PID != "pid-41" || record.UID != "uid-1000" || record.Tier != impl.DumpTierOpen || record.Source != impl.DumpSourceRegistered || record.Epoch != 1 || record.Exited {
		t.Fatalf("Register = %+v, want an open live process at credential epoch 1", record)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	gate := newDumpGate(t)
	wider := testDumpConfig()
	wider.MaxProcs = 32
	wider.SuidDumpable = 2
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	record := registerProc(t, gate, "pid-41", "uid-1000")
	if record.Epoch != 1 || record.Tier != impl.DumpTierOpen {
		t.Fatalf("Register after configuration = %+v, want an open process at epoch 1", record)
	}
	stats := gate.Stats()
	if stats.Generation != 2 || stats.Procs != 1 || stats.Registered != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 and one registration", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testDumpConfig()
	gate := impl.NewDumpGate(cfg)
	cases := []struct {
		name string
		cfg  impl.DumpConfig
	}{
		{"zero capacity", impl.DumpConfig{MaxProcs: 0, SuidDumpable: 1}},
		{"negative capacity", impl.DumpConfig{MaxProcs: -3, SuidDumpable: 1}},
		{"negative suid tier", impl.DumpConfig{MaxProcs: 4, SuidDumpable: -1}},
		{"unknown suid tier", impl.DumpConfig{MaxProcs: 4, SuidDumpable: 3}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestRegisterAndDumpableOpen(t *testing.T) {
	gate := newDumpGate(t)
	record := registerProc(t, gate, "pid-41", "uid-1000")
	verdict := dumpable(t, gate, "pid-41", record.Epoch)
	if !verdict.Allowed || verdict.Tier != impl.DumpTierOpen || verdict.Source != impl.DumpSourceRegistered {
		t.Fatalf("Dumpable = %+v, want an open tier from the registration rule", verdict)
	}
	if verdict.PID != "pid-41" || verdict.Epoch != 1 || verdict.Reason != impl.DumpAllowed {
		t.Fatalf("Dumpable = %+v, want the process at epoch 1 with an allowed verdict", verdict)
	}
	request, err := gate.RequestDump("pid-41", "uid-1000", 1)
	if err != nil {
		t.Fatalf("RequestDump: %v", err)
	}
	if !request.Allowed {
		t.Fatalf("RequestDump = %+v, want the owner to be allowed", request)
	}
	stats := gate.Stats()
	if stats.Procs != 1 || stats.Open != 1 || stats.Registered != 1 || stats.Checks != 2 || stats.Requests != 1 {
		t.Fatalf("Stats() = %+v, want one open process, two checks and one request", stats)
	}
}

func TestSetDumpableTogglesTier(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	denied, err := gate.SetDumpable("pid-41", false, 1)
	if err != nil {
		t.Fatalf("SetDumpable(false): %v", err)
	}
	if denied.Tier != impl.DumpTierDenied || denied.Source != impl.DumpSourceFlag || denied.Epoch != 2 {
		t.Fatalf("SetDumpable(false) = %+v, want the denied tier at epoch 2", denied)
	}
	verdict := dumpable(t, gate, "pid-41", denied.Epoch)
	if verdict.Allowed || verdict.Tier != impl.DumpTierDenied || verdict.Reason != impl.DumpDenied {
		t.Fatalf("Dumpable = %+v, want a denied verdict", verdict)
	}
	if _, err := gate.RequestDump("pid-41", "uid-1000", denied.Epoch); !errors.Is(err, impl.ErrDumpDenied) {
		t.Fatalf("RequestDump on the denied tier = %v, want ErrDumpDenied", err)
	}
	open, err := gate.SetDumpable("pid-41", true, denied.Epoch)
	if err != nil {
		t.Fatalf("SetDumpable(true): %v", err)
	}
	if open.Tier != impl.DumpTierOpen || open.Source != impl.DumpSourceFlag || open.Epoch != 3 {
		t.Fatalf("SetDumpable(true) = %+v, want the open tier at epoch 3", open)
	}
	again := dumpable(t, gate, "pid-41", open.Epoch)
	if !again.Allowed || again.Tier != impl.DumpTierOpen {
		t.Fatalf("Dumpable after re-enabling = %+v, want an allowed open tier", again)
	}
}

func TestExecSetuidChangesCredentials(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	change, err := gate.ExecSetuid("pid-41", "root", 1)
	if err != nil {
		t.Fatalf("ExecSetuid: %v", err)
	}
	if change.PID != "pid-41" || change.OldUID != "uid-1000" || change.NewUID != "root" {
		t.Fatalf("ExecSetuid = %+v, want uid-1000 replaced by root", change)
	}
	if change.OldEpoch != 1 || change.NewEpoch != 2 {
		t.Fatalf("ExecSetuid = %+v, want credential epoch 1 to move to 2", change)
	}
	stored, ok := gate.Proc("pid-41")
	if !ok || stored.UID != "root" || stored.Epoch != 2 {
		t.Fatalf("Proc = %+v/%v, want the process under root at epoch 2", stored, ok)
	}
	epoch, ok := gate.ProcEpoch("pid-41")
	if !ok || epoch != 2 {
		t.Fatalf("ProcEpoch = %d/%v, want 2", epoch, ok)
	}
	trace := gate.Trace("pid-41")
	if len(trace) != 1 || trace[0].NewUID != "root" || trace[0].NewEpoch != 2 {
		t.Fatalf("Trace = %+v, want the single exec change", trace)
	}
	if got := gate.Stats().Execs; got != 1 {
		t.Fatalf("Stats().Execs = %d, want 1", got)
	}
	if _, err := gate.ExecSetuid("pid-41", "root", 2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("ExecSetuid to the same owner = %v, want ErrInvalidArgument", err)
	}
}

func TestRequestDumpChecksOwnershipAndTier(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	if _, err := gate.RequestDump("pid-41", "uid-2000", 1); !errors.Is(err, impl.ErrDumpDenied) {
		t.Fatalf("RequestDump by a foreign owner = %v, want ErrDumpDenied", err)
	}
	if _, err := gate.RequestDump("pid-41", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestDump with an empty requester = %v, want ErrInvalidArgument", err)
	}
	root, err := gate.RequestDump("pid-41", "root", 1)
	if err != nil {
		t.Fatalf("RequestDump by root: %v", err)
	}
	if !root.Allowed {
		t.Fatalf("RequestDump by root = %+v, want an allowed verdict", root)
	}
	denied, err := gate.SetDumpable("pid-41", false, 1)
	if err != nil {
		t.Fatalf("SetDumpable(false): %v", err)
	}
	if _, err := gate.RequestDump("pid-41", "uid-1000", denied.Epoch); !errors.Is(err, impl.ErrDumpDenied) {
		t.Fatalf("RequestDump on the denied tier = %v, want ErrDumpDenied", err)
	}
	stats := gate.Stats()
	if stats.DeniedTotal != 2 || stats.Requests != 3 {
		t.Fatalf("Stats() = %+v, want two denials and three judged requests", stats)
	}
}

func TestRegisterRejectsInvalidInput(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	if _, err := gate.Register("", "uid-1000"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty process = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Register("pid-42", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Register with an empty owner = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Register("pid-41", "uid-1001"); !errors.Is(err, impl.ErrProcExists) {
		t.Fatalf("duplicate Register = %v, want ErrProcExists", err)
	}
	if got := gate.ProcCount(); got != 1 {
		t.Fatalf("ProcCount() = %d, want the single accepted process", got)
	}
	stored, ok := gate.Proc("pid-41")
	if !ok || stored.UID != "uid-1000" || stored.Epoch != 1 {
		t.Fatalf("Proc = %+v/%v, want the untouched process", stored, ok)
	}
}

func TestSetDumpableRejectsUnknownProcess(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	if _, err := gate.SetDumpable("pid-999", true, 1); !errors.Is(err, impl.ErrProcUnknown) {
		t.Fatalf("SetDumpable on an unknown process = %v, want ErrProcUnknown", err)
	}
	if _, err := gate.SetDumpable("", true, 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetDumpable with an empty process = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Dumpable("pid-999", 1); !errors.Is(err, impl.ErrProcUnknown) {
		t.Fatalf("Dumpable on an unknown process = %v, want ErrProcUnknown", err)
	}
	stored, ok := gate.Proc("pid-41")
	if !ok || stored.Tier != impl.DumpTierOpen || stored.Epoch != 1 {
		t.Fatalf("Proc = %+v/%v, want the untouched open process", stored, ok)
	}
}

func TestRequestDumpRejectsUnknownProcess(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	if _, err := gate.RequestDump("pid-999", "uid-1000", 1); !errors.Is(err, impl.ErrProcUnknown) {
		t.Fatalf("RequestDump on an unknown process = %v, want ErrProcUnknown", err)
	}
	if _, err := gate.RequestDump("", "uid-1000", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RequestDump with an empty process = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Stats().Requests; got != 0 {
		t.Fatalf("Stats().Requests = %d, want no accepted request", got)
	}
}

func TestProcCapacityRejectsOverflow(t *testing.T) {
	cfg := testDumpConfig()
	cfg.MaxProcs = 3
	gate := impl.NewDumpGate(cfg)
	for i := 0; i < 3; i++ {
		registerProc(t, gate, fmt.Sprintf("pid-%d", 41+i), "uid-1000")
	}
	if got := gate.ProcCount(); got != 3 {
		t.Fatalf("ProcCount() = %d, want 3", got)
	}
	if _, err := gate.Register("pid-44", "uid-1000"); !errors.Is(err, impl.ErrProcLimit) {
		t.Fatalf("Register beyond the capacity = %v, want ErrProcLimit", err)
	}
	if got := gate.ProcCount(); got != 3 {
		t.Fatalf("ProcCount() after the rejected registration = %d, want 3", got)
	}
	if verdict := dumpable(t, gate, "pid-41", 1); !verdict.Allowed {
		t.Fatalf("Dumpable after the rejected registration = %+v, want an allowed verdict", verdict)
	}
	stats := gate.Stats()
	if stats.Procs != 3 || stats.Open != 3 || stats.Registered != 3 {
		t.Fatalf("Stats() = %+v, want three open processes", stats)
	}
}

func TestReapStaysWithinBudget(t *testing.T) {
	cfg := testDumpConfig()
	cfg.MaxProcs = 4
	gate := impl.NewDumpGate(cfg)
	for i := 0; i < 3; i++ {
		registerProc(t, gate, fmt.Sprintf("pid-%d", 41+i), "uid-1000")
	}
	report, err := gate.Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.MaxProcs {
		t.Fatalf("Reap examined %d processes, want between 1 and %d", report.Examined, cfg.MaxProcs)
	}
	if report.Reclaimed != 0 {
		t.Fatalf("Reap reclaimed %d processes, want none while every process is live", report.Reclaimed)
	}
	if report.BudgetLeft != cfg.MaxProcs-report.Examined {
		t.Fatalf("Reap budget left = %d, want %d", report.BudgetLeft, cfg.MaxProcs-report.Examined)
	}
	if report.Generation != 1 {
		t.Fatalf("Reap generation = %d, want an unchanged generation", report.Generation)
	}
	again, err := gate.Reap()
	if err != nil {
		t.Fatalf("repeated Reap: %v", err)
	}
	if again.Examined != report.Examined || again.Reclaimed != 0 || again.BudgetLeft != report.BudgetLeft {
		t.Fatalf("repeated Reap = %+v, want the same bounded pass", again)
	}
	if got := gate.ProcCount(); got != 3 {
		t.Fatalf("ProcCount() = %d, want the live processes untouched", got)
	}
}

func TestSnapshotRoundTripKeepsRegistry(t *testing.T) {
	cfg := testDumpConfig()
	gate := impl.NewDumpGate(cfg)
	registerProc(t, gate, "pid-41", "uid-1000")
	registerProc(t, gate, "pid-42", "uid-1001")
	if _, err := gate.SetDumpable("pid-41", false, 1); err != nil {
		t.Fatalf("SetDumpable: %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewDumpGate(impl.DumpConfig{MaxProcs: 1, SuidDumpable: 0})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.ProcCount(); got != 2 {
		t.Fatalf("ProcCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Proc("pid-41")
	if !ok || stored.UID != "uid-1000" || stored.Tier != impl.DumpTierDenied {
		t.Fatalf("Proc(pid-41) after restore = %+v/%v, want the denied process", stored, ok)
	}
	verdict := dumpable(t, fresh, "pid-41", stored.Epoch)
	if verdict.Allowed || verdict.Tier != impl.DumpTierDenied {
		t.Fatalf("Dumpable after restore = %+v, want the denied verdict", verdict)
	}
	if _, err := fresh.RequestDump("pid-41", "uid-1000", stored.Epoch); !errors.Is(err, impl.ErrDumpDenied) {
		t.Fatalf("RequestDump after restore = %v, want ErrDumpDenied", err)
	}
	second := dumpable(t, fresh, "pid-42", 1)
	if !second.Allowed || second.Tier != impl.DumpTierOpen {
		t.Fatalf("Dumpable of the second process = %+v, want the open tier", second)
	}
	stats := fresh.Stats()
	if stats.Procs != 2 || stats.Open != 1 || stats.Denied != 1 || stats.Registered != 2 {
		t.Fatalf("Stats() after restore = %+v, want two processes with one denial", stats)
	}
}

func TestParallelRegistersForSeparateProcesses(t *testing.T) {
	cfg := testDumpConfig()
	cfg.MaxProcs = 16
	gate := impl.NewDumpGate(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			pid := fmt.Sprintf("pid-%d", 41+index)
			if _, err := gate.Register(pid, "uid-1000"); err != nil {
				failures <- fmt.Errorf("Register(%s): %w", pid, err)
				return
			}
			verdict, err := gate.Dumpable(pid, 1)
			if err != nil {
				failures <- fmt.Errorf("Dumpable(%s): %w", pid, err)
				return
			}
			if !verdict.Allowed {
				failures <- fmt.Errorf("Dumpable(%s) = %+v, want an allowed verdict", pid, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel process: %v", err)
	}
	if got := gate.ProcCount(); got != 6 {
		t.Fatalf("ProcCount() = %d, want six independent processes", got)
	}
	stats := gate.Stats()
	if stats.Procs != 6 || stats.Open != 6 || stats.Registered != 6 || stats.Checks != 6 {
		t.Fatalf("Stats() = %+v, want six open processes and six checks", stats)
	}
}

func TestStatsAndAuditAgree(t *testing.T) {
	gate := newDumpGate(t)
	registerProc(t, gate, "pid-41", "uid-1000")
	registerProc(t, gate, "pid-42", "uid-1001")
	registerProc(t, gate, "pid-43", "uid-1002")
	if _, err := gate.SetDumpable("pid-42", false, 1); err != nil {
		t.Fatalf("SetDumpable: %v", err)
	}
	stats := gate.Stats()
	if stats.Procs != 3 || stats.Open != 2 || stats.Denied != 1 || stats.Registered != 3 {
		t.Fatalf("Stats() = %+v, want two open processes and one denied process", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Procs != 3 || audit.Open != 2 || audit.Denied != 1 || audit.Inconsistent != 0 {
		t.Fatalf("Audit = %+v, want three consistent processes", audit)
	}
	if audit.Generation != gate.Generation() {
		t.Fatalf("Audit generation = %d, want %d", audit.Generation, gate.Generation())
	}
	verdicts := gate.DumpableAll()
	if len(verdicts) != 3 {
		t.Fatalf("DumpableAll returned %d verdicts, want 3", len(verdicts))
	}
	if verdicts[0].PID != "pid-41" || verdicts[1].PID != "pid-42" || verdicts[2].PID != "pid-43" {
		t.Fatalf("DumpableAll = %+v, want ascending identifiers", verdicts)
	}
}
