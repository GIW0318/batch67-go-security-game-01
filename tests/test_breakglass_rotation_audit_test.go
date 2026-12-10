package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-breakglass-rotation-audit"
)

func testBreakglassConfig() impl.BreakglassConfig {
	return impl.BreakglassConfig{
		MaxSessions:      8,
		RotationDeadline: 4,
		AuditSegments:    4,
		ExpireBudget:     2,
	}
}

func newTestBreakglass(t *testing.T, cfg impl.BreakglassConfig) *impl.BreakglassGate {
	t.Helper()
	return impl.NewBreakglass(cfg)
}

func openBreakglassSession(t *testing.T, gate *impl.BreakglassGate, sessionID, user, role, approver string) impl.Session {
	t.Helper()
	session, err := gate.Open(sessionID, user, role, approver)
	if err != nil {
		t.Fatalf("Open(%s, %s, %s, %s): %v", sessionID, user, role, approver, err)
	}
	return session
}

func closeBreakglassSession(t *testing.T, gate *impl.BreakglassGate, sessionID string, epoch uint64) impl.CloseReport {
	t.Helper()
	report, err := gate.Close(sessionID, epoch)
	if err != nil {
		t.Fatalf("Close(%s, %d): %v", sessionID, epoch, err)
	}
	return report
}

func sealBreakglassSegment(t *testing.T, gate *impl.BreakglassGate, sessionID string) impl.AuditSegment {
	t.Helper()
	segment, err := gate.Seal(sessionID)
	if err != nil {
		t.Fatalf("Seal(%s): %v", sessionID, err)
	}
	return segment
}

func TestNewBreakglassStartsEmpty(t *testing.T) {
	cfg := testBreakglassConfig()
	gate := newTestBreakglass(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want no sessions", got)
	}
	if got := gate.RotationCount(); got != 0 {
		t.Fatalf("RotationCount() = %d, want no rotations", got)
	}
	if got := gate.QueueCount(); got != 0 {
		t.Fatalf("QueueCount() = %d, want an empty queue", got)
	}
	if got := gate.SealedCount(); got != 0 {
		t.Fatalf("SealedCount() = %d, want no sealed segments", got)
	}
	if _, ok := gate.Session("sess-1"); ok {
		t.Fatal("Session reported a session that was never opened")
	}
	if got := gate.Sessions(); len(got) != 0 {
		t.Fatalf("Sessions() = %+v, want no sessions", got)
	}
	if got := gate.SessionsByState(impl.SessionActive); len(got) != 0 {
		t.Fatalf("SessionsByState(active) = %+v, want no sessions", got)
	}
	if _, ok := gate.Rotation("sess-1"); ok {
		t.Fatal("Rotation reported a rotation that was never recorded")
	}
	if got := gate.Rotations(); len(got) != 0 {
		t.Fatalf("Rotations() = %+v, want no rotations", got)
	}
	if _, ok := gate.Sealed("sess-1"); ok {
		t.Fatal("Sealed reported a segment that was never sealed")
	}
	if got := gate.SealedSegments(); len(got) != 0 {
		t.Fatalf("SealedSegments() = %+v, want no segments", got)
	}
	if got := gate.SealQueue(); len(got) != 0 {
		t.Fatalf("SealQueue() = %+v, want an empty queue", got)
	}
	if stats := gate.Stats(); stats.Sessions != 0 || stats.Opens != 0 || stats.Closes != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh gate", stats)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Sessions != 0 || audit.Rotations != 0 || audit.Segments != 0 || audit.Queued != 0 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want an empty gate", audit)
	}
	session := openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if session.State != impl.SessionActive || session.Epoch != 1 || session.OpenedRound != 0 || session.Revision != 1 {
		t.Fatalf("Open = %+v, want an active session at epoch 1 and revision 1", session)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want 1", got)
	}
	if got := gate.Sessions(); len(got) != 1 || got[0].SessionID != "sess-1" {
		t.Fatalf("Sessions() = %+v, want sess-1", got)
	}
	if got := gate.SessionsByState(impl.SessionActive); len(got) != 1 || got[0] != "sess-1" {
		t.Fatalf("SessionsByState(active) = %+v, want sess-1", got)
	}
	if stats := gate.Stats(); stats.Sessions != 1 || stats.Active != 1 || stats.Opens != 1 {
		t.Fatalf("Stats() = %+v, want one active session", stats)
	}
}

func TestConfigureAcceptsWiderBounds(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	wider := impl.BreakglassConfig{MaxSessions: 16, RotationDeadline: 8, AuditSegments: 8, ExpireBudget: 4}
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	tighter := wider
	tighter.MaxSessions = 1
	if err := gate.Configure(tighter); err != nil {
		t.Fatalf("Configure at the current session count: %v", err)
	}
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after the second accepted configuration", got)
	}
	if _, err := gate.Open("sess-2", "carol", "role-admin", "dave"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Open beyond the tightened capacity = %v, want ErrSessionLimit", err)
	}
	if got := gate.Config(); got != tighter {
		t.Fatalf("Config() after the rejected open = %+v, want %+v", got, tighter)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBreakglassConfig()
	gate := newTestBreakglass(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BreakglassConfig
	}{
		{"zero sessions", impl.BreakglassConfig{MaxSessions: 0, RotationDeadline: 2, AuditSegments: 2, ExpireBudget: 2}},
		{"negative sessions", impl.BreakglassConfig{MaxSessions: -2, RotationDeadline: 2, AuditSegments: 2, ExpireBudget: 2}},
		{"zero deadline", impl.BreakglassConfig{MaxSessions: 4, RotationDeadline: 0, AuditSegments: 2, ExpireBudget: 2}},
		{"zero segments", impl.BreakglassConfig{MaxSessions: 4, RotationDeadline: 2, AuditSegments: 0, ExpireBudget: 2}},
		{"negative budget", impl.BreakglassConfig{MaxSessions: 4, RotationDeadline: 2, AuditSegments: 2, ExpireBudget: -1}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestOpenAndCloseRotatesCredential(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	session := openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if session.User != "alice" || session.Role != "role-admin" || session.Approver != "bob" || session.State != impl.SessionActive || session.Epoch != 1 {
		t.Fatalf("Open = %+v, want an active session at epoch 1", session)
	}
	report := closeBreakglassSession(t, gate, "sess-1", 1)
	if report.SessionID != "sess-1" || report.Serial != 1 || report.Epoch != 2 || report.Queued != 1 {
		t.Fatalf("Close = %+v, want rotation serial 1 at epoch 2 with one queued segment", report)
	}
	if report.Revision != 2 || report.Generation != 1 {
		t.Fatalf("Close revision/generation = %d/%d, want 2/1", report.Revision, report.Generation)
	}
	closed, ok := gate.Session("sess-1")
	if !ok || closed.State != impl.SessionClosed || closed.Epoch != 2 || closed.Revision != 2 {
		t.Fatalf("Session(sess-1) after the close = %+v/%v, want the closed session at epoch 2", closed, ok)
	}
	rotation, ok := gate.Rotation("sess-1")
	if !ok || rotation.Serial != 1 || rotation.Epoch != 2 || rotation.Round != 0 {
		t.Fatalf("Rotation(sess-1) = %+v/%v, want rotation serial 1 at epoch 2", rotation, ok)
	}
	if got := gate.RotationCount(); got != 1 {
		t.Fatalf("RotationCount() = %d, want 1", got)
	}
	if got := gate.QueueCount(); got != 1 {
		t.Fatalf("QueueCount() = %d, want 1", got)
	}
	if got := gate.SealQueue(); len(got) != 1 || got[0] != "sess-1" {
		t.Fatalf("SealQueue() = %+v, want sess-1", got)
	}
	if got := gate.SessionsByState(impl.SessionClosed); len(got) != 1 || got[0] != "sess-1" {
		t.Fatalf("SessionsByState(closed) = %+v, want sess-1", got)
	}
	if stats := gate.Stats(); stats.Closes != 1 || stats.Rotations != 1 || stats.Active != 0 || stats.Closed != 1 {
		t.Fatalf("Stats() = %+v, want one close and one rotation", stats)
	}
}

func TestSealMovesSegmentIntoTheAuditStore(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	closeBreakglassSession(t, gate, "sess-1", 1)
	segment := sealBreakglassSegment(t, gate, "sess-1")
	if segment.SessionID != "sess-1" || segment.User != "alice" || segment.Segment != 1 || !segment.Sealed {
		t.Fatalf("Seal = %+v, want the first segment of sess-1 sealed", segment)
	}
	if got := gate.QueueCount(); got != 0 {
		t.Fatalf("QueueCount() after the seal = %d, want 0", got)
	}
	if got := gate.SealedCount(); got != 1 {
		t.Fatalf("SealedCount() after the seal = %d, want 1", got)
	}
	if got := gate.SealQueue(); len(got) != 0 {
		t.Fatalf("SealQueue() after the seal = %+v, want an empty queue", got)
	}
	stored, ok := gate.Sealed("sess-1")
	if !ok || stored.Segment != 1 || !stored.Sealed {
		t.Fatalf("Sealed(sess-1) = %+v/%v, want the sealed segment", stored, ok)
	}
	if got := gate.SealedSegments(); len(got) != 1 || got[0].SessionID != "sess-1" {
		t.Fatalf("SealedSegments() = %+v, want the segment of sess-1", got)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after the open, the close and the seal", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after the seal", got)
	}
	if stats := gate.Stats(); stats.Seals != 1 || stats.Closed != 1 {
		t.Fatalf("Stats() = %+v, want one sealed segment", stats)
	}
}

func TestExpireMovesOverdueSessions(t *testing.T) {
	cfg := testBreakglassConfig()
	cfg.RotationDeadline = 4
	gate := newTestBreakglass(t, cfg)
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	for i := 0; i < 4; i++ {
		if _, err := gate.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound: %v", err)
		}
	}
	if got := gate.Round(); got != 4 {
		t.Fatalf("Round() = %d, want 4", got)
	}
	early, err := gate.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if early.Examined != 2 || early.Expired != 0 || early.BudgetLeft != 0 || early.Generation != 1 {
		t.Fatalf("Expire inside the deadline = %+v, want no session expired", early)
	}
	if _, err := gate.AdvanceRound(); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	late, err := gate.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if late.Examined != 2 || late.Expired != 2 || late.BudgetLeft != 0 || late.Generation != 2 {
		t.Fatalf("Expire past the deadline = %+v, want both sessions expired at generation 2", late)
	}
	if got := gate.SessionsByState(impl.SessionExpired); len(got) != 2 || got[0] != "sess-1" || got[1] != "sess-2" {
		t.Fatalf("SessionsByState(expired) = %+v, want both sessions", got)
	}
	if stats := gate.Stats(); stats.Expired != 2 || stats.Expiries != 2 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want two expired sessions", stats)
	}
}

func TestSessionListingsAndQueueOrder(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if got := gate.Sessions(); len(got) != 2 || got[0].SessionID != "sess-1" || got[1].SessionID != "sess-2" {
		t.Fatalf("Sessions() = %+v, want sess-1 and sess-2 in order", got)
	}
	closeBreakglassSession(t, gate, "sess-2", 1)
	closeBreakglassSession(t, gate, "sess-1", 1)
	if got := gate.SealQueue(); len(got) != 2 || got[0] != "sess-1" || got[1] != "sess-2" {
		t.Fatalf("SealQueue() = %+v, want both sessions in order", got)
	}
	if got := gate.SessionsByState(impl.SessionClosed); len(got) != 2 || got[0] != "sess-1" || got[1] != "sess-2" {
		t.Fatalf("SessionsByState(closed) = %+v, want both sessions in order", got)
	}
	rotations := gate.Rotations()
	if len(rotations) != 2 || rotations[0].SessionID != "sess-1" || rotations[0].Serial != 2 || rotations[1].Serial != 1 {
		t.Fatalf("Rotations() = %+v, want both rotations ordered by session", rotations)
	}
	audit, err := gate.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Sessions != 2 || audit.Active != 0 || audit.Closed != 2 || audit.Rotations != 2 || audit.Queued != 2 || audit.Orphaned != 0 {
		t.Fatalf("Audit() = %+v, want two closed sessions with two queued segments", audit)
	}
	if got := gate.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() = %d, want 2", got)
	}
}

func TestOpenRejectsInvalidArguments(t *testing.T) {
	cfg := testBreakglassConfig()
	cfg.MaxSessions = 2
	gate := newTestBreakglass(t, cfg)
	if _, err := gate.Open("", "alice", "role-admin", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with an empty session = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Open("sess-1", "", "role-admin", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with an empty user = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Open("sess-1", "alice", "", "bob"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with an empty role = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Open("sess-1", "alice", "role-admin", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with an empty approver = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Open("sess-1", "alice", "role-admin", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Open with the user as approver = %v, want ErrInvalidArgument", err)
	}
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if _, err := gate.Open("sess-1", "carol", "role-admin", "dave"); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate Open = %v, want ErrSessionExists", err)
	}
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	if _, err := gate.Open("sess-3", "erin", "role-admin", "frank"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Open beyond the session capacity = %v, want ErrSessionLimit", err)
	}
	if got := gate.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() after the rejected opens = %d, want 2", got)
	}
	if stats := gate.Stats(); stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestCloseRejectsWrongState(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	if _, err := gate.Close("sess-unknown", 1); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("Close on an unknown session = %v, want ErrSessionMissing", err)
	}
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if _, err := gate.Close("sess-1", 2); !errors.Is(err, impl.ErrEpochStale) {
		t.Fatalf("Close with a future epoch = %v, want ErrEpochStale", err)
	}
	if session, ok := gate.Session("sess-1"); !ok || session.State != impl.SessionActive {
		t.Fatalf("Session(sess-1) after the stale close = %+v/%v, want the active session", session, ok)
	}
	closeBreakglassSession(t, gate, "sess-1", 1)
	if _, err := gate.Close("sess-1", 2); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("repeated Close = %v, want ErrSessionState", err)
	}
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	for i := 0; i < 5; i++ {
		if _, err := gate.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound: %v", err)
		}
	}
	if _, err := gate.Expire(); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if _, err := gate.Close("sess-2", 1); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("Close on an expired session = %v, want ErrSessionState", err)
	}
	if stats := gate.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestSealRejectsWrongState(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	if _, err := gate.Seal("sess-unknown"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("Seal on an unknown session = %v, want ErrSessionMissing", err)
	}
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	if _, err := gate.Seal("sess-1"); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("Seal on an active session = %v, want ErrSessionState", err)
	}
	closeBreakglassSession(t, gate, "sess-1", 1)
	sealBreakglassSegment(t, gate, "sess-1")
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	for i := 0; i < 5; i++ {
		if _, err := gate.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound: %v", err)
		}
	}
	if _, err := gate.Expire(); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if _, err := gate.Seal("sess-2"); !errors.Is(err, impl.ErrSessionState) {
		t.Fatalf("Seal on an expired session = %v, want ErrSessionState", err)
	}
	if got := gate.SealedCount(); got != 1 {
		t.Fatalf("SealedCount() = %d, want 1", got)
	}
	if stats := gate.Stats(); stats.Rejected != 3 || stats.Seals != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one seal", stats)
	}
}

func TestSessionCapacityFreesAfterClose(t *testing.T) {
	cfg := testBreakglassConfig()
	cfg.MaxSessions = 2
	gate := newTestBreakglass(t, cfg)
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	if _, err := gate.Open("sess-3", "erin", "role-admin", "frank"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Open beyond the session capacity = %v, want ErrSessionLimit", err)
	}
	closeBreakglassSession(t, gate, "sess-1", 1)
	openBreakglassSession(t, gate, "sess-3", "erin", "role-admin", "frank")
	if got := gate.SessionCount(); got != 3 {
		t.Fatalf("SessionCount() = %d, want 3", got)
	}
	if got := gate.SessionsByState(impl.SessionActive); len(got) != 2 || got[0] != "sess-2" || got[1] != "sess-3" {
		t.Fatalf("SessionsByState(active) = %+v, want sess-2 and sess-3", got)
	}
	if stats := gate.Stats(); stats.Active != 2 || stats.Closed != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two active and one closed session", stats)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testBreakglassConfig()
	cfg.MaxSessions = 8
	cfg.RotationDeadline = 4
	cfg.ExpireBudget = 2
	gate := newTestBreakglass(t, cfg)
	for i := 0; i < 5; i++ {
		openBreakglassSession(t, gate, fmt.Sprintf("sess-%d", i+1), fmt.Sprintf("user-%d", i+1), "role-admin", "approver")
	}
	for i := 0; i < 5; i++ {
		if _, err := gate.AdvanceRound(); err != nil {
			t.Fatalf("AdvanceRound: %v", err)
		}
	}
	first, err := gate.Expire()
	if err != nil {
		t.Fatalf("first Expire: %v", err)
	}
	if first.Examined != 2 || first.Expired != 2 || first.BudgetLeft != 0 || first.Generation != 2 {
		t.Fatalf("first Expire = %+v, want two sessions expired at generation 2", first)
	}
	second, err := gate.Expire()
	if err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if second.Examined != 2 || second.Expired != 2 || second.BudgetLeft != 0 || second.Generation != 3 {
		t.Fatalf("second Expire = %+v, want two sessions expired at generation 3", second)
	}
	third, err := gate.Expire()
	if err != nil {
		t.Fatalf("third Expire: %v", err)
	}
	if third.Examined != 1 || third.Expired != 1 || third.BudgetLeft != 1 || third.Generation != 4 {
		t.Fatalf("third Expire = %+v, want the last session expired at generation 4", third)
	}
	empty, err := gate.Expire()
	if err != nil {
		t.Fatalf("empty Expire: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != cfg.ExpireBudget || empty.Generation != 4 {
		t.Fatalf("empty Expire = %+v, want no change at generation 4", empty)
	}
	if got := gate.SessionsByState(impl.SessionExpired); len(got) != 5 {
		t.Fatalf("SessionsByState(expired) = %+v, want five sessions", got)
	}
	if stats := gate.Stats(); stats.Expiries != 5 || stats.Active != 0 {
		t.Fatalf("Stats() = %+v, want five expiries", stats)
	}
}

func TestSnapshotRoundTripKeepsSessions(t *testing.T) {
	cfg := testBreakglassConfig()
	gate := newTestBreakglass(t, cfg)
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	closeBreakglassSession(t, gate, "sess-1", 1)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewBreakglass(impl.BreakglassConfig{MaxSessions: 1, RotationDeadline: 1, AuditSegments: 1, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 3 {
		t.Fatalf("Revision() after restore = %d, want 3", got)
	}
	if got := fresh.Round(); got != 0 {
		t.Fatalf("Round() after restore = %d, want 0", got)
	}
	if got := fresh.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() after restore = %d, want 2", got)
	}
	closed, ok := fresh.Session("sess-1")
	if !ok || closed.State != impl.SessionClosed || closed.Epoch != 2 || closed.Revision != 2 {
		t.Fatalf("Session(sess-1) after restore = %+v/%v, want the closed session at epoch 2", closed, ok)
	}
	active, ok := fresh.Session("sess-2")
	if !ok || active.State != impl.SessionActive || active.Epoch != 1 {
		t.Fatalf("Session(sess-2) after restore = %+v/%v, want the active session", active, ok)
	}
	rotation, ok := fresh.Rotation("sess-1")
	if !ok || rotation.Serial != 1 || rotation.Epoch != 2 {
		t.Fatalf("Rotation(sess-1) after restore = %+v/%v, want rotation serial 1", rotation, ok)
	}
	if got := fresh.QueueCount(); got != 0 {
		t.Fatalf("QueueCount() after restore = %d, want the live audit store to start empty", got)
	}
	if got := fresh.SealedCount(); got != 0 {
		t.Fatalf("SealedCount() after restore = %d, want no sealed segments", got)
	}
	openBreakglassSession(t, fresh, "sess-3", "erin", "role-admin", "frank")
	report := closeBreakglassSession(t, fresh, "sess-3", 1)
	if report.Serial != 2 || report.Queued != 1 {
		t.Fatalf("Close after restore = %+v, want rotation serial 2 with one queued segment", report)
	}
	segment := sealBreakglassSegment(t, fresh, "sess-3")
	if segment.SessionID != "sess-3" || !segment.Sealed {
		t.Fatalf("Seal after restore = %+v, want the segment of sess-3 sealed", segment)
	}
	if got := fresh.SealedCount(); got != 1 {
		t.Fatalf("SealedCount() after the seal = %d, want 1", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newTestBreakglass(t, testBreakglassConfig())
	openBreakglassSession(t, gate, "sess-1", "alice", "role-admin", "bob")
	openBreakglassSession(t, gate, "sess-2", "carol", "role-admin", "dave")
	closeBreakglassSession(t, gate, "sess-1", 1)
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-breakglass-ledger"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		stored, ok := gate.Session("sess-1")
		if !ok || stored.State != impl.SessionClosed {
			t.Fatalf("Session after rejected payload %d = %+v/%v, want the live closed session", i, stored, ok)
		}
		if got := gate.QueueCount(); got != 1 {
			t.Fatalf("QueueCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := gate.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
		if got := gate.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	closeBreakglassSession(t, gate, "sess-2", 1)
	if got := gate.QueueCount(); got != 2 {
		t.Fatalf("QueueCount() after the rejected payloads = %d, want 2", got)
	}
	if got := gate.SessionCount(); got != 2 {
		t.Fatalf("SessionCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelOpenDistinctSessions(t *testing.T) {
	cfg := testBreakglassConfig()
	cfg.MaxSessions = 16
	gate := newTestBreakglass(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			sessionID := fmt.Sprintf("sess-%d", index)
			if _, err := gate.Open(sessionID, fmt.Sprintf("user-%d", index), "role-admin", "approver"); err != nil {
				failures <- fmt.Errorf("Open(%s): %w", sessionID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel open: %v", err)
	}
	if got := gate.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	for i := 0; i < 6; i++ {
		sessionID := fmt.Sprintf("sess-%d", i)
		session, ok := gate.Session(sessionID)
		if !ok || session.State != impl.SessionActive || session.Epoch != 1 {
			t.Fatalf("Session(%s) = %+v/%v, want an active session", sessionID, session, ok)
		}
		if seen[session.Revision] {
			t.Fatalf("revision %d was handed out twice", session.Revision)
		}
		seen[session.Revision] = true
	}
	if got := gate.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after six opens", got)
	}
	if stats := gate.Stats(); stats.Sessions != 6 || stats.Active != 6 || stats.Opens != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent sessions", stats)
	}
}
