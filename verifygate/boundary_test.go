package verifygate_test

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-sys-01"
)

// TestAcceptanceBoundaryContract exercises the tricky-input and terminal-state
// branches the acceptance brief calls out: null/blank, duplicate, out-of-range
// and interleaved terminal transitions.
func TestAcceptanceBoundaryContract(t *testing.T) {
	g := impl.NewWindowsIntegrityGradeGate(acceptanceConfig())

	// Blank / empty arguments.
	if _, err := g.CreateToken("", "s"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateToken empty user: %v", err)
	}
	if _, err := g.CreateToken("u", "   "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateToken blank session: %v", err)
	}
	if err := g.RegisterObject("  ", impl.LevelHigh, false); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterObject blank id: %v", err)
	}
	if err := g.RegisterObject("lvl0", impl.IntegrityLevel(0), false); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("level 0: %v", err)
	}
	if err := g.RegisterObject("lvlNeg", impl.IntegrityLevel(-1), false); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("level -1: %v", err)
	}
	if err := g.RegisterObject("lvl5", impl.IntegrityLevel(5), false); !errors.Is(err, impl.ErrInvalidLevel) {
		t.Fatalf("level 5: %v", err)
	}
	for _, level := range []impl.IntegrityLevel{impl.LevelLow, impl.LevelMedium, impl.LevelHigh, impl.LevelSystem} {
		if err := g.RegisterObject("ok-"+string(rune('a'+int(level))), level, false); err != nil {
			t.Fatalf("valid level %d: %v", level, err)
		}
	}
	if err := g.RegisterObject("dup", impl.LevelMedium, false); err != nil {
		t.Fatal(err)
	}
	if err := g.RegisterObject("dup", impl.LevelSystem, true); !errors.Is(err, impl.ErrObjectExists) {
		t.Fatalf("duplicate object: %v want ErrObjectExists", err)
	}

	tok, err := g.CreateToken("boundary-user", "boundary-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.RegisterObject("boundary-obj", impl.LevelHigh, false); err != nil {
		t.Fatal(err)
	}

	// Lookup errors.
	if _, err := g.CheckAccess("missing-token", "boundary-obj", impl.AccessRead, true); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("missing token: %v", err)
	}
	if _, err := g.CheckAccess(tok.ID, "missing-object", impl.AccessRead, true); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("missing object: %v", err)
	}
	if _, err := g.RequestElevation(" ", "/bin/x", "r"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank token in request: %v", err)
	}
	if _, err := g.RequestElevation(tok.ID, " ", "r"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank binary: %v", err)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", " "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank reason: %v", err)
	}
	if _, err := g.RequestElevation("ghost-token", "/bin/x", "r"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("request missing token: %v", err)
	}
	if _, err := g.ApproveElevation("ghost-req", "ticket"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("approve missing request: %v", err)
	}
	if _, err := g.ApproveElevation("req-x", " "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank consent: %v", err)
	}
	if err := g.DenyElevation("ghost-req"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("deny missing request: %v", err)
	}
	if _, err := g.LaunchProcess("ghost-token", "/app", "s"); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("launch missing token: %v", err)
	}
	if _, err := g.LaunchProcess(tok.ID, " ", "boundary-session"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("launch blank image: %v", err)
	}
	if _, err := g.LaunchProcess(tok.ID, "/app", " "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("launch blank session: %v", err)
	}

	// Happy elevation then re-request with the elevated token is rejected.
	req, err := g.RequestElevation(tok.ID, "/bin/elev", "r")
	if err != nil {
		t.Fatal(err)
	}
	elevated, err := g.ApproveElevation(req.ID, "ticket-boundary")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.RequestElevation(elevated.ID, "/bin/again", "r"); !errors.Is(err, impl.ErrAlreadyElevated) {
		t.Fatalf("re-elevate elevated token: %v want ErrAlreadyElevated", err)
	}
	if err := g.DenyElevation(req.ID); !errors.Is(err, impl.ErrRequestNotPending) {
		t.Fatalf("deny after approve: %v want ErrRequestNotPending", err)
	}

	// A second request that is denied is terminal and cannot be approved.
	req2, err := g.RequestElevation(tok.ID, "/bin/second", "r2")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.DenyElevation(req2.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.DenyElevation(req2.ID); !errors.Is(err, impl.ErrRequestNotPending) {
		t.Fatalf("double deny: %v want ErrRequestNotPending", err)
	}
	if _, err := g.ApproveElevation(req2.ID, "late"); !errors.Is(err, impl.ErrRequestNotPending) {
		t.Fatalf("approve denied: %v want ErrRequestNotPending", err)
	}

	// Pending list is deterministic and only contains live pending requests.
	if pending := g.PendingElevations(); len(pending) != 0 {
		t.Fatalf("expected no pending after terminal transitions, got %+v", pending)
	}
}

// TestAcceptanceCooldownWindowMatchesSpec pins the epoch/budget state machine
// from the public budget+cooldown scenario with explicit assertions on the
// returned epoch.
func TestAcceptanceCooldownWindowMatchesSpec(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxRequestsPerUser = 1
	cfg.CooldownEpochs = 2
	g := impl.NewWindowsIntegrityGradeGate(cfg)
	tok, err := g.CreateToken("cooldown-user", "cs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", "second"); !errors.Is(err, impl.ErrElevationBudget) {
		t.Fatalf("second: %v want ErrElevationBudget", err)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", "third"); !errors.Is(err, impl.ErrElevationCooldown) {
		t.Fatalf("third: %v want ErrElevationCooldown", err)
	}
	if epoch := g.AdvanceEpoch(); epoch != 1 {
		t.Fatalf("epoch after advance = %d want 1", epoch)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", "fourth"); !errors.Is(err, impl.ErrElevationCooldown) {
		t.Fatalf("fourth after one advance: %v want ErrElevationCooldown", err)
	}
	if epoch := g.AdvanceEpoch(); epoch != 2 {
		t.Fatalf("epoch after second advance = %d want 2", epoch)
	}
	if _, err := g.RequestElevation(tok.ID, "/bin/x", "after"); err != nil {
		t.Fatalf("request after cooldown window: %v", err)
	}
	st := g.Stats()
	if st.BudgetRejects != 1 || st.CooldownRejects != 2 {
		t.Fatalf("reject counters = budget %d cooldown %d, want 1/2", st.BudgetRejects, st.CooldownRejects)
	}
}
