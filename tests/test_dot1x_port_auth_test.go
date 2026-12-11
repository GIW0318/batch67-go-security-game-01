package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-dot1x-port-auth"
)

func testPortConfig() impl.PortConfig {
	return impl.PortConfig{
		MaxPorts:          8,
		MaxAttempts:       4,
		MaxActiveSessions: 8,
		MaxComparisons:    8,
	}
}

func addTestPort(t *testing.T, p *impl.PortAuthorizer, id string) impl.Port {
	t.Helper()
	port, err := p.AddPort(id)
	if err != nil {
		t.Fatalf("AddPort(%q) failed: %v", id, err)
	}
	return port
}

func beginTestSession(t *testing.T, p *impl.PortAuthorizer, portID, identity string) impl.Session {
	t.Helper()
	session, err := p.BeginAuthentication(portID, identity, "eap")
	if err != nil {
		t.Fatalf("BeginAuthentication(%q) failed: %v", portID, err)
	}
	return session
}

func authorizeTestSession(t *testing.T, p *impl.PortAuthorizer, portID, identity string) impl.Session {
	t.Helper()
	session := beginTestSession(t, p, portID, identity)
	done, err := p.CompleteAuthentication(session.ID, true)
	if err != nil {
		t.Fatalf("CompleteAuthentication(%q) failed: %v", session.ID, err)
	}
	return done
}

func TestAddPortStartsUnauthorized(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	port := addTestPort(t, p, "eth0")
	if port.ID != "eth0" || port.Admin != impl.AdminUp || port.Auth != impl.PortUnauthorized || port.SessionID != "" || port.Attempts != 0 {
		t.Fatalf("port = %+v, want an unauthorized port with no attempts", port)
	}
	view, ok := p.PortView("eth0")
	if !ok || view.Auth != impl.PortUnauthorized {
		t.Fatalf("PortView = %+v/%v, want the registered port", view, ok)
	}
	if stats := p.Stats(); stats.Ports != 1 || stats.Authorized != 0 || stats.Sessions != 0 {
		t.Fatalf("stats = %+v, want one unauthorized port", stats)
	}
}

func TestConfigureReplacesPortLimits(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	cfg := impl.PortConfig{
		MaxPorts:          6,
		MaxAttempts:       5,
		MaxActiveSessions: 6,
		MaxComparisons:    10,
	}
	if err := p.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := p.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		addTestPort(t, p, fmt.Sprintf("eth-%d", i))
	}
	if count := p.PortCount(); count != 6 {
		t.Fatalf("PortCount = %d, want 6", count)
	}
}

func TestRejectsInvalidPortConfig(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	if err := p.Configure(impl.PortConfig{MaxPorts: 0, MaxAttempts: 4, MaxActiveSessions: 4, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero port limit error = %v, want ErrInvalidArgument", err)
	}
	if err := p.Configure(impl.PortConfig{MaxPorts: 4, MaxAttempts: 4, MaxActiveSessions: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero session limit error = %v, want ErrInvalidArgument", err)
	}
	if got := p.Config(); got != testPortConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
	if stats := p.Stats(); stats.Ports != 0 {
		t.Fatalf("stats = %+v, want an untouched authorizer", stats)
	}
}

func TestBeginAuthenticationOpensPendingSession(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-begin")
	session := beginTestSession(t, p, "eth-begin", "alice")
	if session.ID == "" || session.PortID != "eth-begin" || session.Identity != "alice" || session.Method != "eap" || session.State != impl.SessionPending {
		t.Fatalf("session = %+v, want a pending session for alice", session)
	}
	port, ok := p.PortView("eth-begin")
	if !ok || port.Auth != impl.PortAuthenticating || port.SessionID != session.ID || port.Attempts != 1 {
		t.Fatalf("port = %+v/%v, want authenticating with one attempt", port, ok)
	}
	if current, ok, err := p.CurrentSession("eth-begin"); err != nil || !ok || current.ID != session.ID {
		t.Fatalf("CurrentSession = %+v/%v/%v, want the pending session", current, ok, err)
	}
	if stats := p.Stats(); stats.Pending != 1 || stats.Authenticated != 0 {
		t.Fatalf("stats = %+v, want one pending session", stats)
	}
}

func TestCompleteSuccessAuthorizesPort(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-ok")
	session := authorizeTestSession(t, p, "eth-ok", "alice")
	if session.State != impl.SessionAuthorized {
		t.Fatalf("session = %+v, want the authorized state", session)
	}
	port, ok := p.PortView("eth-ok")
	if !ok || port.Auth != impl.PortAuthorized {
		t.Fatalf("port = %+v/%v, want the authorized state", port, ok)
	}
	identity, err := p.AuthorizedIdentity("eth-ok")
	if err != nil || identity != "alice" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want alice", identity, err)
	}
	if stats := p.Stats(); stats.Authorized != 1 || stats.Authenticated != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one authorized port and one authentication", stats)
	}
}

func TestCompleteFailureLeavesPortUnauthorized(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-fail")
	session := beginTestSession(t, p, "eth-fail", "mallory")
	failed, err := p.CompleteAuthentication(session.ID, false)
	if err != nil {
		t.Fatalf("CompleteAuthentication failed: %v", err)
	}
	if failed.State != impl.SessionFailed {
		t.Fatalf("session = %+v, want the failed state", failed)
	}
	port, _ := p.PortView("eth-fail")
	if port.Auth != impl.PortUnauthorized || port.Attempts != 1 {
		t.Fatalf("port = %+v, want unauthorized with one attempt", port)
	}
	if identity, err := p.AuthorizedIdentity("eth-fail"); err != nil || identity != "" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want no identity", identity, err)
	}
	if stats := p.Stats(); stats.Failed != 1 || stats.Authenticated != 0 {
		t.Fatalf("stats = %+v, want one failed attempt", stats)
	}
}

func TestReauthenticateAndDisconnect(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-reauth")
	first := authorizeTestSession(t, p, "eth-reauth", "alice")
	reauth, err := p.Reauthenticate("eth-reauth")
	if err != nil {
		t.Fatalf("Reauthenticate failed: %v", err)
	}
	if reauth.ID == first.ID || reauth.State != impl.SessionPending {
		t.Fatalf("reauth session = %+v, want a new pending session", reauth)
	}
	if old, ok := p.SessionView(first.ID); !ok || old.State != impl.SessionSuperseded {
		t.Fatalf("old session = %+v/%v, want the superseded state", old, ok)
	}
	if port, _ := p.PortView("eth-reauth"); port.Auth != impl.PortAuthenticating {
		t.Fatalf("port = %+v, want the authenticating state during reauth", port)
	}
	if _, err := p.CompleteAuthentication(reauth.ID, true); err != nil {
		t.Fatalf("CompleteAuthentication after reauth failed: %v", err)
	}
	if identity, err := p.AuthorizedIdentity("eth-reauth"); err != nil || identity != "alice" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want alice", identity, err)
	}
	disconnected, err := p.Disconnect("eth-reauth")
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if disconnected.Auth != impl.PortUnauthorized {
		t.Fatalf("port = %+v, want the unauthorized state after disconnect", disconnected)
	}
	if identity, err := p.AuthorizedIdentity("eth-reauth"); err != nil || identity != "" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want no identity after disconnect", identity, err)
	}
	if sessions, err := p.PortSessions("eth-reauth"); err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v/%v, want two sessions", sessions, err)
	}
}

func TestRejectDuplicateAndUnknownPorts(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-one")
	if _, err := p.AddPort("eth-one"); !errors.Is(err, impl.ErrPortExists) {
		t.Fatalf("duplicate port error = %v, want ErrPortExists", err)
	}
	if _, err := p.BeginAuthentication("eth-ghost", "alice", "eap"); !errors.Is(err, impl.ErrPortNotFound) {
		t.Fatalf("unknown port error = %v, want ErrPortNotFound", err)
	}
	if _, err := p.Disconnect("eth-ghost"); !errors.Is(err, impl.ErrPortNotFound) {
		t.Fatalf("unknown disconnect error = %v, want ErrPortNotFound", err)
	}
	if stats := p.Stats(); stats.Ports != 1 || stats.Rejected != 3 {
		t.Fatalf("stats = %+v, want one port and two rejections", stats)
	}
}

func TestRejectInvalidAdminState(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-admin")
	if _, err := p.SetAdminState("eth-admin", "sideways"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid admin state error = %v, want ErrInvalidArgument", err)
	}
	if _, err := p.SetAdminState("eth-ghost", impl.AdminDown); !errors.Is(err, impl.ErrPortNotFound) {
		t.Fatalf("unknown port admin state error = %v, want ErrPortNotFound", err)
	}
	if port, ok := p.PortView("eth-admin"); !ok || port.Admin != impl.AdminUp {
		t.Fatalf("port = %+v/%v, want the admin state unchanged", port, ok)
	}
}

func TestRejectUnknownSessionAndSecondPending(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-pending")
	session := beginTestSession(t, p, "eth-pending", "alice")
	if _, err := p.BeginAuthentication("eth-pending", "bob", "eap"); !errors.Is(err, impl.ErrSessionPending) {
		t.Fatalf("second pending session error = %v, want ErrSessionPending", err)
	}
	if _, err := p.CompleteAuthentication("ghost-session", true); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("unknown session error = %v, want ErrSessionNotFound", err)
	}
	if _, err := p.CompleteAuthentication(session.ID, true); err != nil {
		t.Fatalf("CompleteAuthentication failed: %v", err)
	}
	if _, err := p.CompleteAuthentication(session.ID, true); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("repeated completion error = %v, want ErrSessionClosed", err)
	}
	if port, _ := p.PortView("eth-pending"); port.Attempts != 1 {
		t.Fatalf("port = %+v, want exactly one attempt", port)
	}
}

func TestRejectCompletionAfterAdminDown(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-down")
	session := beginTestSession(t, p, "eth-down", "alice")
	down, err := p.SetAdminState("eth-down", impl.AdminDown)
	if err != nil {
		t.Fatalf("SetAdminState failed: %v", err)
	}
	if down.Admin != impl.AdminDown || down.Auth != impl.PortUnauthorized {
		t.Fatalf("port = %+v, want the administratively down state", down)
	}
	if _, err := p.CompleteAuthentication(session.ID, true); !errors.Is(err, impl.ErrSessionSuperseded) {
		t.Fatalf("completion after admin down error = %v, want ErrSessionSuperseded", err)
	}
	if _, err := p.BeginAuthentication("eth-down", "alice", "eap"); !errors.Is(err, impl.ErrPortDisabled) {
		t.Fatalf("authentication on a disabled port error = %v, want ErrPortDisabled", err)
	}
	if _, err := p.SetAdminState("eth-down", impl.AdminUp); err != nil {
		t.Fatalf("SetAdminState up failed: %v", err)
	}
	authorizeTestSession(t, p, "eth-down", "alice")
	if identity, err := p.AuthorizedIdentity("eth-down"); err != nil || identity != "alice" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want alice after recovery", identity, err)
	}
}

func TestPortCapacityIsEnforced(t *testing.T) {
	cfg := testPortConfig()
	cfg.MaxPorts = 2
	p := impl.NewPortAuthorizer(cfg)
	addTestPort(t, p, "eth-cap-1")
	addTestPort(t, p, "eth-cap-2")
	if _, err := p.AddPort("eth-cap-3"); !errors.Is(err, impl.ErrPortCap) {
		t.Fatalf("port over capacity error = %v, want ErrPortCap", err)
	}
	if _, err := p.PurgePort("eth-cap-1"); err != nil {
		t.Fatalf("PurgePort failed: %v", err)
	}
	addTestPort(t, p, "eth-cap-3")
	if count := p.PortCount(); count != 2 {
		t.Fatalf("PortCount = %d, want the released slot reused", count)
	}
}

func TestAttemptAndActiveSessionCaps(t *testing.T) {
	cfg := testPortConfig()
	cfg.MaxAttempts = 2
	cfg.MaxActiveSessions = 1
	p := impl.NewPortAuthorizer(cfg)
	addTestPort(t, p, "eth-a")
	addTestPort(t, p, "eth-b")
	addTestPort(t, p, "eth-c")
	authorizeTestSession(t, p, "eth-a", "alice")
	pending := beginTestSession(t, p, "eth-b", "bob")
	if _, err := p.CompleteAuthentication(pending.ID, true); !errors.Is(err, impl.ErrSessionCap) {
		t.Fatalf("active session over cap error = %v, want ErrSessionCap", err)
	}
	if view, ok := p.SessionView(pending.ID); !ok || view.State != impl.SessionPending {
		t.Fatalf("session = %+v/%v, want the pending state after rejection", view, ok)
	}
	if _, err := p.Disconnect("eth-a"); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if _, err := p.CompleteAuthentication(pending.ID, true); err != nil {
		t.Fatalf("completion after capacity release failed: %v", err)
	}
	first := beginTestSession(t, p, "eth-c", "carol")
	if _, err := p.CompleteAuthentication(first.ID, false); err != nil {
		t.Fatalf("failed completion failed: %v", err)
	}
	second := beginTestSession(t, p, "eth-c", "carol")
	if _, err := p.CompleteAuthentication(second.ID, false); err != nil {
		t.Fatalf("second failed completion failed: %v", err)
	}
	if _, err := p.BeginAuthentication("eth-c", "carol", "eap"); !errors.Is(err, impl.ErrAttemptCap) {
		t.Fatalf("attempt over cap error = %v, want ErrAttemptCap", err)
	}
	if _, err := p.ResetAttempts("eth-c"); err != nil {
		t.Fatalf("ResetAttempts failed: %v", err)
	}
	if port, _ := p.PortView("eth-c"); port.Attempts != 0 {
		t.Fatalf("port = %+v, want attempts reset", port)
	}
	beginTestSession(t, p, "eth-c", "carol")
}

func TestSnapshotRestoresPortsAndSessions(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	addTestPort(t, p, "eth-p1")
	addTestPort(t, p, "eth-p2")
	authorizeTestSession(t, p, "eth-p1", "alice")
	pending := beginTestSession(t, p, "eth-p2", "bob")
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPortAuthorizer(testPortConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if identity, err := restored.AuthorizedIdentity("eth-p1"); err != nil || identity != "alice" {
		t.Fatalf("AuthorizedIdentity = %q/%v, want alice", identity, err)
	}
	if view, ok := restored.SessionView(pending.ID); !ok || view.State != impl.SessionPending {
		t.Fatalf("session = %+v/%v, want the pending session", view, ok)
	}
	if port, ok := restored.PortView("eth-p2"); !ok || port.Auth != impl.PortAuthenticating || port.Attempts != 1 {
		t.Fatalf("port = %+v/%v, want authenticating with one attempt", port, ok)
	}
	if _, err := restored.CompleteAuthentication(pending.ID, true); err != nil {
		t.Fatalf("completion after restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Authorized != 2 || stats.Ports != 2 {
		t.Fatalf("stats = %+v, want two authorized ports", stats)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if identity, err := restored.AuthorizedIdentity("eth-p1"); err != nil || identity != "alice" {
		t.Fatalf("AuthorizedIdentity after rejected restore = %q/%v, want alice", identity, err)
	}
}

func TestConcurrentDistinctPorts(t *testing.T) {
	p := impl.NewPortAuthorizer(testPortConfig())
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestPort(t, p, fmt.Sprintf("eth-c%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			portID := fmt.Sprintf("eth-c%02d", i)
			session, err := p.BeginAuthentication(portID, fmt.Sprintf("user-%02d", i), "eap")
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = p.CompleteAuthentication(session.ID, true)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("authorization %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		identity, err := p.AuthorizedIdentity(fmt.Sprintf("eth-c%02d", i))
		if err != nil || identity != fmt.Sprintf("user-%02d", i) {
			t.Fatalf("identity of port %d = %q/%v, want user-%02d", i, identity, err, i)
		}
	}
	if stats := p.Stats(); stats.Authorized != workers || stats.Authenticated != workers {
		t.Fatalf("stats = %+v, want %d authorized ports", stats, workers)
	}
}
