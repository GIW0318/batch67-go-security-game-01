package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-push-challenge-approval"
)

func testPushConfig() impl.PushConfig {
	return impl.PushConfig{
		MaxOutstandingPerUser: 4,
		MaxDevicesPerUser:     4,
		ChallengeRounds:       4,
		MaxComparisons:        3,
	}
}

func bindTestDevice(t *testing.T, g *impl.PushChallengeGate, user, deviceID string) impl.PushDevice {
	t.Helper()
	device, err := g.BindDevice(user, deviceID)
	if err != nil {
		t.Fatalf("BindDevice(%q) failed: %v", deviceID, err)
	}
	return device
}

func issueTestPush(t *testing.T, g *impl.PushChallengeGate, user, deviceID string, number int, round uint64) impl.PushChallenge {
	t.Helper()
	challenge, err := g.IssueChallenge(user, deviceID, number, round)
	if err != nil {
		t.Fatalf("IssueChallenge(%q) failed: %v", user, err)
	}
	return challenge
}

func TestBindDeviceRecordsBound(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	device := bindTestDevice(t, g, "alice", "dev-1")
	if device.ID != "dev-1" || device.User != "alice" || device.State != impl.PushDeviceBound {
		t.Fatalf("device = %+v, want a bound device for alice", device)
	}
	view, ok := g.DeviceView("dev-1")
	if !ok || view.User != "alice" || view.State != impl.PushDeviceBound {
		t.Fatalf("DeviceView = %+v/%v, want the bound device", view, ok)
	}
	devices, err := g.UserDevices("alice")
	if err != nil {
		t.Fatalf("UserDevices failed: %v", err)
	}
	if len(devices) != 1 || devices[0].ID != "dev-1" {
		t.Fatalf("devices = %+v, want dev-1", devices)
	}
	if stats := g.Stats(); stats.Devices != 1 || stats.ActiveDevices != 1 {
		t.Fatalf("stats = %+v, want one active device", stats)
	}
}

func TestConfigureReplacesPushLimits(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	cfg := impl.PushConfig{
		MaxOutstandingPerUser: 6,
		MaxDevicesPerUser:     6,
		ChallengeRounds:       6,
		MaxComparisons:        4,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		bindTestDevice(t, g, fmt.Sprintf("user-%02d", i), fmt.Sprintf("dev-%02d", i))
	}
	if stats := g.Stats(); stats.Devices != 6 || stats.ActiveDevices != 6 {
		t.Fatalf("stats = %+v, want six active devices under the new limits", stats)
	}
}

func TestIssueChallengeIsPending(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	if challenge.ID == "" || challenge.User != "alice" || challenge.Device != "dev-1" || challenge.Number != 42 || challenge.IssuedRound != 10 || challenge.State != impl.PushPending {
		t.Fatalf("challenge = %+v, want a pending number-42 challenge", challenge)
	}
	view, ok := g.ChallengeView(challenge.ID)
	if !ok || view.State != impl.PushPending || view.Number != 42 {
		t.Fatalf("ChallengeView = %+v/%v, want the pending challenge", view, ok)
	}
	count, err := g.PendingCount("alice")
	if err != nil {
		t.Fatalf("PendingCount failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("pending count = %d, want 1", count)
	}
	if stats := g.Stats(); stats.Challenges != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one pending challenge", stats)
	}
}

func TestApproveConsumesChallenge(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	decision, err := g.Approve(challenge.ID, 42, 10)
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if decision.ChallengeID != challenge.ID || decision.User != "alice" || decision.Decision != impl.PushApproved || decision.State != impl.PushApproved {
		t.Fatalf("decision = %+v, want an approved challenge for alice", decision)
	}
	view, ok := g.ChallengeView(challenge.ID)
	if !ok || view.State != impl.PushApproved {
		t.Fatalf("challenge = %+v/%v, want the approved state", view, ok)
	}
	if count, _ := g.PendingCount("alice"); count != 0 {
		t.Fatalf("pending count = %d, want 0", count)
	}
	stats := g.Stats()
	if stats.Approved != 1 || stats.Comparisons == 0 || stats.Comparisons > g.Config().MaxComparisons {
		t.Fatalf("stats = %+v, want one approval within the comparison budget", stats)
	}
}

func TestDenyResolvesChallenge(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	decision, err := g.Deny(challenge.ID, 10)
	if err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if decision.Decision != impl.PushDenied || decision.State != impl.PushDenied {
		t.Fatalf("decision = %+v, want a denial", decision)
	}
	if _, err := g.Approve(challenge.ID, 42, 10); !errors.Is(err, impl.ErrChallengeResolved) {
		t.Fatalf("approval of a denied challenge error = %v, want ErrChallengeResolved", err)
	}
}

func TestSweepExpiredMarksExpired(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	expired, err := g.SweepExpired(14)
	if err != nil {
		t.Fatalf("SweepExpired failed: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired challenges = %d, want 1", expired)
	}
	view, ok := g.ChallengeView(challenge.ID)
	if !ok || view.State != impl.PushExpired {
		t.Fatalf("challenge = %+v/%v, want the expired state", view, ok)
	}
	if _, err := g.Approve(challenge.ID, 42, 14); !errors.Is(err, impl.ErrChallengeExpired) {
		t.Fatalf("approval of an expired challenge error = %v, want ErrChallengeExpired", err)
	}
}

func TestRevokeDeviceStopsApproval(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	if err := g.RevokeDevice("dev-1"); err != nil {
		t.Fatalf("RevokeDevice failed: %v", err)
	}
	view, ok := g.DeviceView("dev-1")
	if !ok || view.State != impl.PushDeviceRevoked {
		t.Fatalf("device = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := g.Approve(challenge.ID, 42, 10); !errors.Is(err, impl.ErrDeviceRevoked) {
		t.Fatalf("approval with a revoked device error = %v, want ErrDeviceRevoked", err)
	}
}

func TestWrongNumberRejected(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	if _, err := g.Approve(challenge.ID, 43, 10); !errors.Is(err, impl.ErrNumberMismatch) {
		t.Fatalf("wrong number error = %v, want ErrNumberMismatch", err)
	}
	if !g.IsPending(challenge.ID) {
		t.Fatalf("challenge is no longer pending after a wrong number")
	}
	if _, err := g.Approve(challenge.ID, 42, 10); err != nil {
		t.Fatalf("approval with the correct number failed: %v", err)
	}
}

func TestBindRejectsDuplicateAndBadArgument(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	if _, err := g.BindDevice("", "dev-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.BindDevice("alice", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty device error = %v, want ErrInvalidArgument", err)
	}
	bindTestDevice(t, g, "alice", "dev-1")
	if _, err := g.BindDevice("bob", "dev-1"); !errors.Is(err, impl.ErrDeviceExists) {
		t.Fatalf("duplicate device error = %v, want ErrDeviceExists", err)
	}
	if err := g.RevokeDevice("ghost"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("unknown device error = %v, want ErrDeviceNotFound", err)
	}
}

func TestIssueRejectsUnknownAndForeignDevice(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	if _, err := g.IssueChallenge("alice", "ghost", 42, 10); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("unknown device error = %v, want ErrDeviceNotFound", err)
	}
	bindTestDevice(t, g, "bob", "dev-bob")
	if _, err := g.IssueChallenge("alice", "dev-bob", 42, 10); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("foreign device error = %v, want ErrDeviceNotFound", err)
	}
}

func TestApproveRejectsResolvedChallenge(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	if _, err := g.Approve(challenge.ID, 42, 10); err != nil {
		t.Fatalf("first approval failed: %v", err)
	}
	if _, err := g.Approve(challenge.ID, 42, 10); !errors.Is(err, impl.ErrChallengeResolved) {
		t.Fatalf("second approval error = %v, want ErrChallengeResolved", err)
	}
	if stats := g.Stats(); stats.Approved != 1 {
		t.Fatalf("stats = %+v, want one approval", stats)
	}
}

func TestOutstandingCapacityIsEnforced(t *testing.T) {
	cfg := testPushConfig()
	cfg.MaxOutstandingPerUser = 2
	g := impl.NewPushChallengeGate(cfg)
	bindTestDevice(t, g, "alice", "dev-1")
	first := issueTestPush(t, g, "alice", "dev-1", 41, 10)
	issueTestPush(t, g, "alice", "dev-1", 42, 10)
	if _, err := g.IssueChallenge("alice", "dev-1", 43, 10); !errors.Is(err, impl.ErrOutstandingCap) {
		t.Fatalf("challenge over capacity error = %v, want ErrOutstandingCap", err)
	}
	if err := g.CancelChallenge(first.ID); err != nil {
		t.Fatalf("CancelChallenge failed: %v", err)
	}
	issueTestPush(t, g, "alice", "dev-1", 43, 10)
	if count, _ := g.PendingCount("alice"); count != 2 {
		t.Fatalf("pending count = %d, want 2", count)
	}
}

func TestDeviceCapacityAndComparisonBudget(t *testing.T) {
	cfg := testPushConfig()
	cfg.MaxDevicesPerUser = 2
	g := impl.NewPushChallengeGate(cfg)
	bindTestDevice(t, g, "alice", "dev-1")
	bindTestDevice(t, g, "alice", "dev-2")
	if _, err := g.BindDevice("alice", "dev-3"); !errors.Is(err, impl.ErrDeviceCap) {
		t.Fatalf("device over capacity error = %v, want ErrDeviceCap", err)
	}
	if err := g.RevokeDevice("dev-1"); err != nil {
		t.Fatalf("RevokeDevice failed: %v", err)
	}
	bindTestDevice(t, g, "alice", "dev-3")
	challenge := issueTestPush(t, g, "alice", "dev-3", 42, 10)
	if _, err := g.Approve(challenge.ID, 42, 10); err != nil {
		t.Fatalf("approval failed: %v", err)
	}
	if stats := g.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestSnapshotRestoresPendingChallenges(t *testing.T) {
	g := impl.NewPushChallengeGate(testPushConfig())
	bindTestDevice(t, g, "alice", "dev-1")
	challenge := issueTestPush(t, g, "alice", "dev-1", 42, 10)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPushChallengeGate(testPushConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.ChallengeView(challenge.ID)
	if !ok || view.State != impl.PushPending || view.Number != 42 {
		t.Fatalf("restored challenge = %+v/%v, want the pending challenge", view, ok)
	}
	if _, err := restored.Approve(challenge.ID, 42, 10); err != nil {
		t.Fatalf("approval after restore failed: %v", err)
	}
	if _, err := restored.Approve(challenge.ID, 42, 10); !errors.Is(err, impl.ErrChallengeResolved) {
		t.Fatalf("replayed challenge after restore error = %v, want ErrChallengeResolved", err)
	}
}

func TestConcurrentApprovalsOnDistinctChallenges(t *testing.T) {
	cfg := testPushConfig()
	cfg.MaxOutstandingPerUser = 4
	g := impl.NewPushChallengeGate(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("user-%02d", i)
			deviceID := fmt.Sprintf("dev-%02d", i)
			if _, err := g.BindDevice(user, deviceID); err != nil {
				errs[i] = err
				return
			}
			challenge, err := g.IssueChallenge(user, deviceID, 40+i, uint64(10+i))
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = g.Approve(challenge.ID, 40+i, uint64(10+i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("approval %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Approved != workers || stats.Devices != workers {
		t.Fatalf("stats = %+v, want %d approvals", stats, workers)
	}
}
