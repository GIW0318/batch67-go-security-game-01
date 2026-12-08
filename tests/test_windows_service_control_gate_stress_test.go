package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-08"
)

func TestEightConcurrentStartsUseOneTransaction(t *testing.T) {
	g := newServiceGate()
	aces := make([]impl.ServiceAce, 0, 9)
	for i := 0; i < 8; i++ {
		aces = append(aces, ace("caller-"+string(rune('a'+i)), impl.RightStart))
	}
	aces = append(aces, ace("admin", impl.RightAll))
	mustRegisterService(t, g, "svc-a", "svc-a$", aces...)

	const requestCount = 8
	begin := make(chan struct{})
	results := make([]impl.StartResult, requestCount)
	errs := make([]error, requestCount)
	var wait sync.WaitGroup
	wait.Add(requestCount)
	for i := 0; i < requestCount; i++ {
		go func(i int) {
			defer wait.Done()
			<-begin
			results[i], errs[i] = g.Start("svc-a", "caller-"+string(rune('a'+i)), "req-"+string(rune('a'+i)), 10)
		}(i)
	}
	close(begin)
	wait.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent start %d failed: %v", i, err)
		}
		if results[i].Attempts != 1 || results[i].Outcome != "pending" {
			t.Fatalf("concurrent start %d = %+v, want pending transaction attempt 1", i, results[i])
		}
	}
	stats := g.Stats()
	if stats.StartTransactions != 1 || stats.Coalesced != 7 || stats.Pending != 1 || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want exactly one transaction and seven coalesced requests", stats)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.StartAttempts != 1 {
		t.Fatalf("start attempts = %d, want 1", rec.StartAttempts)
	}
	if waiters := g.Waiters("svc-a"); len(waiters) != requestCount {
		t.Fatalf("waiters = %v, want %d unique request IDs", waiters, requestCount)
	}
}

func TestDeniedStartsNeverEnterCoalescedTransaction(t *testing.T) {
	g := newServiceGate()
	aces := make([]impl.ServiceAce, 0, 5)
	for i := 0; i < 4; i++ {
		aces = append(aces, ace("allowed-"+string(rune('a'+i)), impl.RightStart))
	}
	aces = append(aces, ace("admin", impl.RightAll))
	mustRegisterService(t, g, "svc-a", "svc-a$", aces...)

	const requestCount = 8
	begin := make(chan struct{})
	errs := make([]error, requestCount)
	var wait sync.WaitGroup
	wait.Add(requestCount)
	for i := 0; i < requestCount; i++ {
		go func(i int) {
			defer wait.Done()
			<-begin
			caller := "allowed-" + string(rune('a'+i))
			if i >= 4 {
				caller = "denied-" + string(rune('a'+i))
			}
			_, errs[i] = g.Start("svc-a", caller, "req-"+string(rune('a'+i)), 10)
		}(i)
	}
	close(begin)
	wait.Wait()

	for i, err := range errs {
		if i < 4 && err != nil {
			t.Fatalf("allowed start %d failed: %v", i, err)
		}
		if i >= 4 && !errors.Is(err, impl.ErrAccessDenied) {
			t.Fatalf("denied start %d error = %v, want ErrAccessDenied", i, err)
		}
	}
	stats := g.Stats()
	if stats.StartTransactions != 1 || stats.Coalesced != 3 || stats.Denied != 4 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one transaction, three joins and four denials", stats)
	}
	if waiters := g.Waiters("svc-a"); len(waiters) != 4 {
		t.Fatalf("waiters = %v, want only the four authorized request IDs", waiters)
	}
}

func TestServiceIdentityCannotChangeAnotherService(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))
	mustRegisterService(t, g, "svc-b", "svc-b$",
		ace("svc-a$", impl.RightAll),
		ace("admin", impl.RightAll))

	if err := g.Configure("svc-b", "svc-a$", serviceConfig("/opt/svc/beta"), 10); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("cross-service configure error = %v, want ErrAccessDenied", err)
	}
	if err := g.SetDescriptor("svc-b", "svc-a$", []impl.ServiceAce{ace("svc-a$", impl.RightAll)}, 11); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("cross-service descriptor error = %v, want ErrAccessDenied", err)
	}
	if ok, err := g.Allowed("svc-b", "svc-a$", impl.RightChangeConfig); err != nil || ok {
		t.Fatalf("cross-service Allowed = %v/%v, want false", ok, err)
	}
	if stats := g.Stats(); stats.Denied != 2 {
		t.Fatalf("denials = %d, want 2", stats.Denied)
	}
}

func TestRepeatedStartRequestDoesNotMultiplyTransaction(t *testing.T) {
	g := newServiceGate()
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("alice", impl.RightStart), ace("admin", impl.RightAll))
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	for i := 0; i < 20; i++ {
		result := mustStartService(t, g, "svc-a", "alice", "req-1", 10)
		if !result.Coalesced || result.Attempts != 1 {
			t.Fatalf("duplicate result = %+v, want coalesced attempt 1", result)
		}
	}
	if stats := g.Stats(); stats.StartTransactions != 1 || stats.Coalesced != 0 {
		t.Fatalf("stats = %+v, want one transaction and no extra joins", stats)
	}
	if waiters := g.Waiters("svc-a"); len(waiters) != 1 || waiters[0] != "req-1" {
		t.Fatalf("waiters = %v, want one request", waiters)
	}
}

func TestEachMissingRequiredRightIsDenied(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, g *impl.WindowsServiceControlGate)
		call  func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error
	}{
		{
			name: "start",
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				_, err := g.Start("svc-a", caller, "req", 10)
				return err
			},
		},
		{
			name: "stop",
			setup: func(t *testing.T, g *impl.WindowsServiceControlGate) {
				mustStartService(t, g, "svc-a", "admin", "setup", 10)
				mustCompleteStart(t, g, "svc-a", true, 10)
			},
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				return g.Stop("svc-a", caller, 11)
			},
		},
		{
			name: "pause",
			setup: func(t *testing.T, g *impl.WindowsServiceControlGate) {
				mustStartService(t, g, "svc-a", "admin", "setup", 10)
				mustCompleteStart(t, g, "svc-a", true, 10)
			},
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				return g.Pause("svc-a", caller, 11)
			},
		},
		{
			name: "query",
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				_, err := g.Query("svc-a", caller)
				return err
			},
		},
		{
			name: "descriptor",
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				return g.SetDescriptor("svc-a", caller, []impl.ServiceAce{ace("admin", impl.RightAll)}, 10)
			},
		},
		{
			name: "configure",
			call: func(t *testing.T, g *impl.WindowsServiceControlGate, caller string) error {
				return g.Configure("svc-a", caller, serviceConfig("/opt/svc/beta"), 10)
			},
		},
	}

	for _, test := range tests {
		for _, missing := range []impl.ServiceRight{
			impl.RightStart,
			impl.RightStop,
			impl.RightPause,
			impl.RightQueryStatus,
			impl.RightChangeConfig,
			impl.RightChangePermissions,
		} {
			method := test.call
			if test.name == "stop" && missing != impl.RightStop {
				continue
			}
			if test.name == "pause" && missing != impl.RightPause {
				continue
			}
			if test.name == "query" && missing != impl.RightQueryStatus {
				continue
			}
			if test.name == "descriptor" && missing != impl.RightChangePermissions {
				continue
			}
			if test.name == "configure" && missing != impl.RightChangeConfig && missing != impl.RightChangePermissions {
				continue
			}
			if test.name == "start" && missing != impl.RightStart {
				continue
			}

			t.Run(test.name+"/missing-"+rightName(missing), func(t *testing.T) {
				g := newServiceGate()
				caller := "caller"
				mustRegisterService(t, g, "svc-a", "svc-a$",
					ace(caller, impl.RightAll&^missing),
					ace("admin", impl.RightAll))
				if test.setup != nil {
					test.setup(t, g)
				}
				before := mustServiceRecord(t, g, "svc-a")
				if err := method(t, g, caller); !errors.Is(err, impl.ErrAccessDenied) {
					t.Fatalf("operation with missing %s error = %v, want ErrAccessDenied", rightName(missing), err)
				}
				after := mustServiceRecord(t, g, "svc-a")
				if after.State != before.State || after.ConfigVersion != before.ConfigVersion || after.DescriptorVersion != before.DescriptorVersion {
					t.Fatalf("state changed after denied %s:\nbefore=%+v\nafter=%+v", rightName(missing), before, after)
				}
				if ok, err := g.Allowed("svc-a", caller, missing); err != nil || ok {
					t.Fatalf("Allowed(%s) = %v/%v, want false", rightName(missing), ok, err)
				}
				if stats := g.Stats(); stats.Denied != 1 {
					t.Fatalf("denials = %d, want 1", stats.Denied)
				}
			})
		}
	}
}

func TestRepeatedTransactionsReleaseCallerBudget(t *testing.T) {
	policy := baseServicePolicy()
	policy.MaxStartsPerCaller = 1
	g := impl.NewWindowsServiceControlGate(policy)
	mustRegisterService(t, g, "svc-a", "svc-a$", ace("admin", impl.RightAll))

	const iterations = 500
	for i := 0; i < iterations; i++ {
		now := uint64(10 + i*10)
		mustStartService(t, g, "svc-a", "admin", "start", now)
		mustCompleteStart(t, g, "svc-a", true, now)
		if waiters := g.Waiters("svc-a"); len(waiters) != 0 {
			t.Fatalf("iteration %d left waiters: %v", i, waiters)
		}
		if err := g.Stop("svc-a", "admin", now+1); err != nil {
			t.Fatalf("iteration %d stop failed: %v", i, err)
		}
	}
	stats := g.Stats()
	if stats.StartTransactions != iterations || stats.Pending != 0 || stats.Running != 0 || stats.Denied != 0 {
		t.Fatalf("stats = %+v, want %d completed transactions with no stuck state", stats, iterations)
	}
	if rec := mustServiceRecord(t, g, "svc-a"); rec.StartAttempts != iterations {
		t.Fatalf("start attempts = %d, want %d", rec.StartAttempts, iterations)
	}
}

func TestSnapshotRestoreKeepsPendingCoalescing(t *testing.T) {
	g := newServiceGate()
	aces := []impl.ServiceAce{
		ace("alice", impl.RightStart), ace("bob", impl.RightStart), ace("admin", impl.RightAll),
	}
	mustRegisterService(t, g, "svc-a", "svc-a$", aces...)
	mustStartService(t, g, "svc-a", "alice", "req-1", 10)
	mustStartService(t, g, "svc-a", "bob", "req-2", 10)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewWindowsServiceControlGate(baseServicePolicy())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	joined := mustStartService(t, restored, "svc-a", "alice", "req-3", 10)
	if !joined.Coalesced || joined.Attempts != 1 {
		t.Fatalf("post-restore join = %+v, want the same transaction", joined)
	}
	if stats := restored.Stats(); stats.StartTransactions != 1 || stats.Coalesced != 2 || stats.Pending != 1 {
		t.Fatalf("post-restore stats = %+v, want preserved transaction and new join", stats)
	}
	mustCompleteStart(t, restored, "svc-a", true, 10)
	if waiters := restored.Waiters("svc-a"); len(waiters) != 0 {
		t.Fatalf("waiters after completion = %v, want none", waiters)
	}
}

func rightName(right impl.ServiceRight) string {
	switch right {
	case impl.RightStart:
		return "start"
	case impl.RightStop:
		return "stop"
	case impl.RightPause:
		return "pause"
	case impl.RightQueryStatus:
		return "query-status"
	case impl.RightChangeConfig:
		return "change-config"
	case impl.RightChangePermissions:
		return "change-permissions"
	default:
		return "unknown"
	}
}
