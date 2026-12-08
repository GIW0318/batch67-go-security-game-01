package task

import (
	"bytes"
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-net-13"
)

func testFastopenConfig() impl.FastopenConfig {
	return impl.FastopenConfig{
		MaxIssuesPerAddress: 4,
		MaxEarlyDataBytes:   8,
		MaxUnackedBytes:     16,
		OverlapGenerations:  1,
		MaxConnections:      4,
	}
}

func issueTestCookie(t *testing.T, g *impl.TcpFastopenCookieGate, address string) impl.Cookie {
	t.Helper()
	cookie, err := g.IssueCookie(address)
	if err != nil {
		t.Fatalf("IssueCookie(%q) failed: %v", address, err)
	}
	return cookie
}

func acceptTestConn(t *testing.T, g *impl.TcpFastopenCookieGate, connID, address string, cookie impl.Cookie, data []byte) impl.AcceptVerdict {
	t.Helper()
	verdict, err := g.Accept(impl.FastopenRequest{
		ConnID:    connID,
		Address:   address,
		Cookie:    cookie,
		EarlyData: data,
	})
	if err != nil {
		t.Fatalf("Accept(%q) failed: %v", connID, err)
	}
	return verdict
}

func TestIssueCookieBindsAddressAndGeneration(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.10")
	if cookie.Value == "" || cookie.Address != "198.51.100.10" || cookie.Generation != 1 {
		t.Fatalf("cookie = %+v, want a valued cookie at generation 1", cookie)
	}
	stored, ok := g.Cookie("198.51.100.10")
	if !ok || stored.Value != cookie.Value {
		t.Fatalf("stored cookie = %+v/%v, want the issued value", stored, ok)
	}
	if _, ok := g.Cookie("198.51.100.11"); ok {
		t.Fatal("cookie lookup returned a credential for an address that never asked")
	}
	renewed := issueTestCookie(t, g, "198.51.100.10")
	if renewed.Value == cookie.Value {
		t.Fatal("reissued cookie reused the previous value")
	}
	if stored, ok := g.Cookie("198.51.100.10"); !ok || stored.Value != renewed.Value {
		t.Fatalf("stored cookie = %+v/%v, want the newest value", stored, ok)
	}
}

func TestIssueCookieEnforcesAddressBudget(t *testing.T) {
	cfg := testFastopenConfig()
	cfg.MaxIssuesPerAddress = 2
	g := impl.NewTcpFastopenCookieGate(cfg)
	issueTestCookie(t, g, "198.51.100.20")
	issueTestCookie(t, g, "198.51.100.20")
	if _, err := g.IssueCookie("198.51.100.20"); !errors.Is(err, impl.ErrIssueBudget) {
		t.Fatalf("issue budget error = %v, want ErrIssueBudget", err)
	}
	if generation := g.RotateKey(); generation != 2 {
		t.Fatalf("generation after rotation = %d, want 2", generation)
	}
	if g.Generation() != 2 {
		t.Fatalf("Generation() = %d, want 2", g.Generation())
	}
	renewed := issueTestCookie(t, g, "198.51.100.20")
	if renewed.Generation != 2 {
		t.Fatalf("renewed cookie generation = %d, want 2", renewed.Generation)
	}
	if err := g.Revoke("198.51.100.20"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := g.IssueCookie("198.51.100.20"); !errors.Is(err, impl.ErrAddressRevoked) {
		t.Fatalf("revoked issue error = %v, want ErrAddressRevoked", err)
	}
}

func TestAcceptBuffersEarlyData(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.30")
	verdict := acceptTestConn(t, g, "conn-1", "198.51.100.30", cookie, []byte("hello"))
	if !verdict.EarlyDataAccepted || verdict.Fallback || verdict.Reason != impl.ReasonAccepted {
		t.Fatalf("verdict = %+v, want accepted early data", verdict)
	}
	if verdict.BufferedBytes != 5 || verdict.Generation != 1 {
		t.Fatalf("verdict = %+v, want five buffered bytes at generation 1", verdict)
	}
	if pending := g.PendingEarlyData("conn-1"); pending != 5 {
		t.Fatalf("pending early data = %d, want 5", pending)
	}
	state, ok := g.ConnState("conn-1")
	if !ok || state.State != impl.ConnBuffered || state.Fallback {
		t.Fatalf("connection = %+v/%v, want buffered without fallback", state, ok)
	}
}

func TestAcceptFallsBackOnAddressMismatch(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.40")
	verdict := acceptTestConn(t, g, "conn-2", "198.51.100.41", cookie, []byte("early"))
	if verdict.EarlyDataAccepted || !verdict.Fallback || verdict.Reason != impl.ReasonAddressMismatch {
		t.Fatalf("verdict = %+v, want an address-mismatch fallback", verdict)
	}
	if pending := g.PendingEarlyData("conn-2"); pending != 0 {
		t.Fatalf("pending early data = %d, want 0", pending)
	}
	state, ok := g.ConnState("conn-2")
	if !ok || !state.Fallback || state.State != impl.ConnFallback {
		t.Fatalf("connection = %+v/%v, want a fallback connection", state, ok)
	}
}

func TestAcceptFallsBackOnRevokedCookie(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.50")
	if err := g.Revoke("198.51.100.50"); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	verdict := acceptTestConn(t, g, "conn-3", "198.51.100.50", cookie, []byte("early"))
	if verdict.EarlyDataAccepted || !verdict.Fallback || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("verdict = %+v, want a revoked fallback", verdict)
	}
}

func TestAcceptFallsBackOutsideOverlapWindow(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.60")
	g.RotateKey()
	g.RotateKey()
	verdict := acceptTestConn(t, g, "conn-4", "198.51.100.60", cookie, []byte("early"))
	if verdict.EarlyDataAccepted || !verdict.Fallback || verdict.Reason != impl.ReasonGenerationExpired {
		t.Fatalf("verdict = %+v, want a generation-expired fallback", verdict)
	}
}

func TestAcceptVerifiesOverlapGeneration(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.70")
	if generation := g.RotateKey(); generation != 2 {
		t.Fatalf("generation after one rotation = %d, want 2", generation)
	}
	verdict := acceptTestConn(t, g, "conn-5", "198.51.100.70", cookie, []byte("early"))
	if !verdict.EarlyDataAccepted || verdict.Fallback {
		t.Fatalf("verdict = %+v, want the old generation verified inside the overlap window", verdict)
	}
	if verdict.Generation != 2 {
		t.Fatalf("verdict generation = %d, want the current generation 2", verdict.Generation)
	}
}

func TestAcceptFallsBackOverEarlyDataBudget(t *testing.T) {
	cfg := testFastopenConfig()
	cfg.MaxEarlyDataBytes = 4
	g := impl.NewTcpFastopenCookieGate(cfg)
	cookie := issueTestCookie(t, g, "198.51.100.80")
	verdict := acceptTestConn(t, g, "conn-6", "198.51.100.80", cookie, []byte("12345"))
	if verdict.EarlyDataAccepted || !verdict.Fallback || verdict.Reason != impl.ReasonEarlyDataBudget {
		t.Fatalf("verdict = %+v, want an early-data budget fallback", verdict)
	}
	if pending := g.PendingEarlyData("conn-6"); pending != 0 {
		t.Fatalf("pending early data = %d, want 0", pending)
	}
}

func TestGlobalUnackedBudgetFallsBack(t *testing.T) {
	cfg := testFastopenConfig()
	cfg.MaxUnackedBytes = 4
	g := impl.NewTcpFastopenCookieGate(cfg)
	cookie := issueTestCookie(t, g, "198.51.100.90")
	first := acceptTestConn(t, g, "conn-7", "198.51.100.90", cookie, []byte("abcd"))
	if !first.EarlyDataAccepted {
		t.Fatalf("first verdict = %+v, want accepted early data", first)
	}
	second := acceptTestConn(t, g, "conn-8", "198.51.100.90", cookie, []byte("e"))
	if second.EarlyDataAccepted || !second.Fallback || second.Reason != impl.ReasonUnackedBudget {
		t.Fatalf("second verdict = %+v, want an unacked budget fallback", second)
	}
	if stats := g.Stats(); stats.UnackedBytes != 4 {
		t.Fatalf("unacked bytes = %d, want 4", stats.UnackedBytes)
	}
}

func TestHandshakeCompleteDeliversOnce(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.100")
	acceptTestConn(t, g, "conn-9", "198.51.100.100", cookie, []byte("payload"))
	result, err := g.HandshakeComplete("conn-9")
	if err != nil {
		t.Fatalf("HandshakeComplete failed: %v", err)
	}
	if !result.Delivered || !bytes.Equal(result.Data, []byte("payload")) {
		t.Fatalf("result = %+v, want the buffered payload delivered", result)
	}
	if pending := g.PendingEarlyData("conn-9"); pending != 0 {
		t.Fatalf("pending early data after delivery = %d, want 0", pending)
	}
	if stats := g.Stats(); stats.UnackedBytes != 0 || stats.EarlyDelivered != 1 {
		t.Fatalf("stats = %+v, want zero unacked bytes and one delivery", stats)
	}
	if _, err := g.HandshakeComplete("conn-9"); !errors.Is(err, impl.ErrConnClosed) {
		t.Fatalf("second HandshakeComplete error = %v, want ErrConnClosed", err)
	}
}

func TestHandshakeFailedDiscardsBufferedData(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.110")
	acceptTestConn(t, g, "conn-10", "198.51.100.110", cookie, []byte("secret"))
	if err := g.HandshakeFailed("conn-10"); err != nil {
		t.Fatalf("HandshakeFailed failed: %v", err)
	}
	if pending := g.PendingEarlyData("conn-10"); pending != 0 {
		t.Fatalf("pending early data after failure = %d, want 0", pending)
	}
	if _, err := g.HandshakeComplete("conn-10"); !errors.Is(err, impl.ErrConnClosed) {
		t.Fatalf("complete after failure error = %v, want ErrConnClosed", err)
	}
	if stats := g.Stats(); stats.EarlyDiscarded != 1 || stats.HandshakeFailures != 1 {
		t.Fatalf("stats = %+v, want one discard and one handshake failure", stats)
	}
	next := acceptTestConn(t, g, "conn-11", "198.51.100.110", cookie, []byte("new"))
	if next.BufferedBytes != 3 {
		t.Fatalf("new connection verdict = %+v, want three fresh buffered bytes", next)
	}
}

func TestAcceptRejectsDuplicateAndOverBudget(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.120")
	acceptTestConn(t, g, "conn-12", "198.51.100.120", cookie, []byte("a"))
	if _, err := g.Accept(impl.FastopenRequest{ConnID: "conn-12", Address: "198.51.100.120", Cookie: cookie, EarlyData: []byte("b")}); !errors.Is(err, impl.ErrConnExists) {
		t.Fatalf("duplicate connection error = %v, want ErrConnExists", err)
	}
	cfg := testFastopenConfig()
	cfg.MaxConnections = 1
	small := impl.NewTcpFastopenCookieGate(cfg)
	smallCookie := issueTestCookie(t, small, "198.51.100.121")
	acceptTestConn(t, small, "conn-13", "198.51.100.121", smallCookie, nil)
	if _, err := small.Accept(impl.FastopenRequest{ConnID: "conn-14", Address: "198.51.100.121", Cookie: smallCookie}); !errors.Is(err, impl.ErrConnBudget) {
		t.Fatalf("connection budget error = %v, want ErrConnBudget", err)
	}
}

func TestStatsCountsFastopenActivity(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.130")
	acceptTestConn(t, g, "conn-15", "198.51.100.130", cookie, []byte("abc"))
	if _, err := g.HandshakeComplete("conn-15"); err != nil {
		t.Fatalf("HandshakeComplete failed: %v", err)
	}
	acceptTestConn(t, g, "conn-16", "198.51.100.131", cookie, []byte("x"))
	if err := g.HandshakeFailed("conn-16"); err != nil {
		t.Fatalf("HandshakeFailed failed: %v", err)
	}
	stats := g.Stats()
	if stats.CookiesIssued != 1 || stats.Accepts != 2 || stats.EarlyAccepted != 1 || stats.Fallbacks != 1 {
		t.Fatalf("stats = %+v, want one cookie, two accepts, one accepted and one fallback", stats)
	}
	if stats.EarlyDelivered != 1 || stats.EarlyDiscarded != 0 || stats.HandshakeFailures != 1 {
		t.Fatalf("stats = %+v, want one delivery and one failed fallback connection", stats)
	}
	if stats.Connections != 2 || stats.UnackedBytes != 0 {
		t.Fatalf("stats = %+v, want two finished connections and no unacked bytes", stats)
	}
}

func TestSnapshotRestorePreservesGate(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.140")
	acceptTestConn(t, g, "conn-17", "198.51.100.140", cookie, []byte("restored"))
	g.RotateKey()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Generation() != 2 {
		t.Fatalf("restored generation = %d, want 2", restored.Generation())
	}
	state, ok := restored.ConnState("conn-17")
	if !ok || state.State != impl.ConnBuffered || state.BufferedBytes != 8 {
		t.Fatalf("restored connection = %+v/%v, want the buffered early data", state, ok)
	}
	result, err := restored.HandshakeComplete("conn-17")
	if err != nil {
		t.Fatalf("restored HandshakeComplete failed: %v", err)
	}
	if !result.Delivered || !bytes.Equal(result.Data, []byte("restored")) {
		t.Fatalf("restored result = %+v, want the original payload", result)
	}
	verdict := acceptTestConn(t, restored, "conn-18", "198.51.100.140", cookie, []byte("again"))
	if !verdict.EarlyDataAccepted {
		t.Fatalf("restored accept verdict = %+v, want the old generation still inside the overlap window", verdict)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := impl.NewTcpFastopenCookieGate(testFastopenConfig())
	cookie := issueTestCookie(t, g, "198.51.100.150")
	acceptTestConn(t, g, "conn-19", "198.51.100.150", cookie, []byte("keep"))
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	state, ok := g.ConnState("conn-19")
	if !ok || state.BufferedBytes != 4 {
		t.Fatalf("connection after rejected restore = %+v/%v, want the untouched cache", state, ok)
	}
	if _, ok := g.Cookie("198.51.100.150"); !ok {
		t.Fatal("rejected restore dropped the issued cookie")
	}
}
