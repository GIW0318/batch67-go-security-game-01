package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-tfo-cookie-issue"
)

func testCookieConfig() impl.CookieConfig {
	return impl.CookieConfig{
		MaxCookies:   4,
		MaxPerClient: 2,
		EpochTicks:   100,
		CookieTTL:    50,
	}
}

func newTestIssuer(t *testing.T, cfg impl.CookieConfig) *impl.CookieIssuer {
	t.Helper()
	return impl.NewCookieIssuer(cfg)
}

func mustIssue(t *testing.T, c *impl.CookieIssuer, client string, now int64) impl.Cookie {
	t.Helper()
	ck, err := c.Issue(client, now)
	if err != nil {
		t.Fatalf("Issue(%q) failed: %v", client, err)
	}
	return ck
}

func TestNewIssuerStartsEmpty(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := c.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() = %d, want 0", got)
	}
	if got := c.CurrentEpoch(); got != 1 {
		t.Fatalf("CurrentEpoch() = %d, want 1", got)
	}
	ck := mustIssue(t, c, "client-a", 5)
	if ck.Client != "client-a" || ck.Epoch != 1 || ck.IssuedAt != 5 || ck.State != impl.CookieValid || ck.Value == "" {
		t.Fatalf("cookie = %+v, want a valid first-epoch cookie", ck)
	}
	if got := c.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() = %d, want 1", got)
	}
	if got := c.Stats().Issued; got != 1 {
		t.Fatalf("Stats().Issued = %d, want 1", got)
	}
}

func TestConfigureReplacesIssuerLimits(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	cfg := impl.CookieConfig{MaxCookies: 8, MaxPerClient: 3, EpochTicks: 200, CookieTTL: 500}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 4; i++ {
		mustIssue(t, c, fmt.Sprintf("client-%d", i), 1)
	}
	if got := c.Outstanding(); got != 4 {
		t.Fatalf("Outstanding() = %d, want 4", got)
	}
	if got := c.TTL(); got != 500 {
		t.Fatalf("TTL() = %d, want 500", got)
	}
	if got := c.EpochTicks(); got != 200 {
		t.Fatalf("EpochTicks() = %d, want 200", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	cases := []impl.CookieConfig{
		{MaxCookies: 0, MaxPerClient: 2, EpochTicks: 100, CookieTTL: 50},
		{MaxCookies: 4, MaxPerClient: 0, EpochTicks: 100, CookieTTL: 50},
		{MaxCookies: 4, MaxPerClient: 2, EpochTicks: 0, CookieTTL: 50},
		{MaxCookies: 4, MaxPerClient: 2, EpochTicks: 100, CookieTTL: 0},
	}
	for i, cfg := range cases {
		if err := c.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := c.Config(); got != testCookieConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestIssueBindsClientAndValues(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	first := mustIssue(t, c, "client-a", 1)
	second := mustIssue(t, c, "client-a", 2)
	if first.Value == second.Value {
		t.Fatalf("cookie values are equal, want distinct values")
	}
	stored, ok := c.CookieOf(second.Value)
	if !ok || stored.Client != "client-a" || stored.State != impl.CookieValid {
		t.Fatalf("CookieOf() = %+v/%v, want the issued cookie", stored, ok)
	}
	if got := c.ClientCount("client-a"); got != 2 {
		t.Fatalf("ClientCount() = %d, want 2", got)
	}
	values := c.ValuesOf("client-a")
	if len(values) != 2 {
		t.Fatalf("ValuesOf() = %v, want two values", values)
	}
	order := c.Order()
	if len(order) != 2 {
		t.Fatalf("Order() = %v, want two values", order)
	}
}

func TestValidateConsumesCookieOnce(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	ck := mustIssue(t, c, "client-a", 1)
	consumed, err := c.Validate("client-a", ck.Value, 2)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if consumed.State != impl.CookieConsumed {
		t.Fatalf("cookie = %+v, want the consumed state", consumed)
	}
	if got := c.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() = %d, want 0", got)
	}
	if got := c.Stats().Validated; got != 1 {
		t.Fatalf("Stats().Validated = %d, want 1", got)
	}
	if _, err := c.Validate("client-a", ck.Value, 3); !errors.Is(err, impl.ErrCookieReplayed) {
		t.Fatalf("replay error = %v, want ErrCookieReplayed", err)
	}
	if got := c.Stats().Replayed; got != 1 {
		t.Fatalf("Stats().Replayed = %d, want 1", got)
	}
}

func TestRotateEpochStalesOldCookies(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	old := mustIssue(t, c, "client-a", 1)
	if err := c.RotateEpoch(10); err != nil {
		t.Fatalf("RotateEpoch failed: %v", err)
	}
	if got := c.CurrentEpoch(); got != 2 {
		t.Fatalf("CurrentEpoch() = %d, want 2", got)
	}
	if _, err := c.Validate("client-a", old.Value, 11); !errors.Is(err, impl.ErrCookieStale) {
		t.Fatalf("stale cookie error = %v, want ErrCookieStale", err)
	}
	fresh := mustIssue(t, c, "client-a", 12)
	if fresh.Epoch != 2 || fresh.State != impl.CookieValid {
		t.Fatalf("cookie = %+v, want a valid second-epoch cookie", fresh)
	}
	if _, err := c.Validate("client-a", fresh.Value, 13); err != nil {
		t.Fatalf("Validate fresh cookie failed: %v", err)
	}
	if got := c.Stats().Rotated; got != 1 {
		t.Fatalf("Stats().Rotated = %d, want 1", got)
	}
}

func TestPurgeRemovesTerminalCookies(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	expiring := mustIssue(t, c, "client-a", 0)
	consumed := mustIssue(t, c, "client-b", 0)
	if _, err := c.Validate("client-b", consumed.Value, 1); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if got := c.Purge(100); got != 2 {
		t.Fatalf("Purge() = %d, want 2", got)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if _, ok := c.CookieOf(expiring.Value); ok {
		t.Fatalf("expiring cookie still retained after purge")
	}
	if got := c.Stats().Purged; got != 2 {
		t.Fatalf("Stats().Purged = %d, want 2", got)
	}
}

func TestIssueRejectsBadClient(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	if _, err := c.Issue("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty client error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Issue("client-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("negative tick error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestValidateRejectsUnknownCookie(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	if _, err := c.Validate("client-a", "missing", 1); !errors.Is(err, impl.ErrCookieNotFound) {
		t.Fatalf("unknown cookie error = %v, want ErrCookieNotFound", err)
	}
	ck := mustIssue(t, c, "client-a", 1)
	if _, err := c.Validate("client-b", ck.Value, 2); !errors.Is(err, impl.ErrCookieNotFound) {
		t.Fatalf("client mismatch error = %v, want ErrCookieNotFound", err)
	}
	if got := c.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() = %d, want the cookie still valid", got)
	}
}

func TestStateOfRejectsUnknownCookie(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	if _, err := c.StateOf("missing"); !errors.Is(err, impl.ErrCookieNotFound) {
		t.Fatalf("StateOf error = %v, want ErrCookieNotFound", err)
	}
	if _, ok := c.CookieOf("missing"); ok {
		t.Fatalf("CookieOf(missing) = true, want false")
	}
	if got := c.Purge(10); got != 0 {
		t.Fatalf("Purge on an empty issuer = %d, want 0", got)
	}
	if err := c.SetTTL(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetTTL(0) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.TTL(); got != 50 {
		t.Fatalf("TTL() = %d, want the original 50", got)
	}
}

func TestValidateRejectsExpiredCookie(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	if err := c.SetTTL(10); err != nil {
		t.Fatalf("SetTTL failed: %v", err)
	}
	ck := mustIssue(t, c, "client-a", 0)
	if _, err := c.Validate("client-a", ck.Value, 11); !errors.Is(err, impl.ErrCookieExpired) {
		t.Fatalf("expired cookie error = %v, want ErrCookieExpired", err)
	}
	if state, err := c.StateOf(ck.Value); err != nil || state != impl.CookieExpired {
		t.Fatalf("StateOf() = %q/%v, want expired", state, err)
	}
	if got := c.Outstanding(); got != 0 {
		t.Fatalf("Outstanding() = %d, want 0", got)
	}
	if got := c.Stats().Expired; got != 1 {
		t.Fatalf("Stats().Expired = %d, want 1", got)
	}
}

func TestCookieCapEnforced(t *testing.T) {
	cfg := testCookieConfig()
	cfg.MaxCookies = 2
	cfg.MaxPerClient = 2
	c := newTestIssuer(t, cfg)
	first := mustIssue(t, c, "client-a", 1)
	mustIssue(t, c, "client-b", 1)
	if _, err := c.Issue("client-c", 1); !errors.Is(err, impl.ErrCookieCap) {
		t.Fatalf("cookie cap error = %v, want ErrCookieCap", err)
	}
	if _, err := c.Validate("client-a", first.Value, 2); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	mustIssue(t, c, "client-c", 3)
	if got := c.Outstanding(); got != 2 {
		t.Fatalf("Outstanding() = %d, want capacity to be reused", got)
	}
}

func TestPerClientCapEnforced(t *testing.T) {
	cfg := testCookieConfig()
	cfg.MaxPerClient = 1
	c := newTestIssuer(t, cfg)
	mustIssue(t, c, "client-a", 1)
	if _, err := c.Issue("client-a", 2); !errors.Is(err, impl.ErrClientCookieCap) {
		t.Fatalf("client cap error = %v, want ErrClientCookieCap", err)
	}
	if _, err := c.Issue("client-b", 3); err != nil {
		t.Fatalf("Issue for another client failed: %v", err)
	}
	if got := c.ClientCount("client-a"); got != 1 {
		t.Fatalf("ClientCount(a) = %d, want 1", got)
	}
	if got := c.ClientCount("client-b"); got != 1 {
		t.Fatalf("ClientCount(b) = %d, want 1", got)
	}
}

func TestSnapshotRestoresCookiesAndEpoch(t *testing.T) {
	c := newTestIssuer(t, testCookieConfig())
	valid := mustIssue(t, c, "client-a", 1)
	consumed := mustIssue(t, c, "client-b", 2)
	if _, err := c.Validate("client-b", consumed.Value, 3); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCookieIssuer(testCookieConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.CookieOf(valid.Value)
	if !ok || stored.State != impl.CookieValid || stored.Client != "client-a" {
		t.Fatalf("restored cookie = %+v/%v, want the valid cookie", stored, ok)
	}
	used, ok := restored.CookieOf(consumed.Value)
	if !ok || used.State != impl.CookieConsumed {
		t.Fatalf("restored cookie = %+v/%v, want the consumed cookie", used, ok)
	}
	if got := restored.CurrentEpoch(); got != 1 {
		t.Fatalf("CurrentEpoch() = %d, want 1", got)
	}
	if got := restored.Outstanding(); got != 1 {
		t.Fatalf("Outstanding() = %d, want 1", got)
	}
	if got := restored.Stats().Issued; got != 2 {
		t.Fatalf("Stats().Issued = %d, want 2", got)
	}
	if got := restored.Stats().Validated; got != 1 {
		t.Fatalf("Stats().Validated = %d, want 1", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != valid.Value || order[1] != consumed.Value {
		t.Fatalf("Order() = %v, want issuance order", order)
	}
}

func TestConcurrentIssueDifferentClients(t *testing.T) {
	cfg := testCookieConfig()
	cfg.MaxCookies = 16
	c := newTestIssuer(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = c.Issue(fmt.Sprintf("client-%02d", i), 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Issue %d failed: %v", i, err)
		}
	}
	if got := c.Outstanding(); got != workers {
		t.Fatalf("Outstanding() = %d, want %d", got, workers)
	}
	seen := make(map[string]bool)
	for i := 0; i < workers; i++ {
		values := c.ValuesOf(fmt.Sprintf("client-%02d", i))
		if len(values) != 1 {
			t.Fatalf("client %d values = %v, want one", i, values)
		}
		if seen[values[0]] {
			t.Fatalf("duplicate cookie value %q", values[0])
		}
		seen[values[0]] = true
	}
}
