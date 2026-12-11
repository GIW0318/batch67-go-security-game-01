package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-cookie-scope-jar"
)

func testJarConfig() impl.JarConfig {
	return impl.JarConfig{
		MaxCookies:     8,
		MaxPerDomain:   4,
		MaxValueBytes:  32,
		MaxComparisons: 8,
	}
}

func setTestCookie(t *testing.T, j *impl.CookieScopeJar, c impl.Cookie) impl.Cookie {
	t.Helper()
	stored, err := j.SetCookie(c, 100)
	if err != nil {
		t.Fatalf("SetCookie(%q) failed: %v", c.Name, err)
	}
	return stored
}

func TestSetCookieStoresScopeAndValue(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	stored := setTestCookie(t, j, impl.Cookie{
		Name:     "sid",
		Value:    "v1",
		Domain:   "example.com",
		Path:     "/",
		Secure:   true,
		HTTPOnly: true,
		SameSite: "Lax",
	})
	if stored.Name != "sid" || stored.Value != "v1" || stored.Domain != "example.com" || stored.Path != "/" || !stored.Secure || !stored.HTTPOnly || stored.SameSite != "Lax" || stored.HostOnly {
		t.Fatalf("cookie = %+v, want the stored scope and flags", stored)
	}
	got, ok, err := j.GetCookie("example.com", "/", "sid")
	if err != nil || !ok || got.Value != "v1" {
		t.Fatalf("GetCookie = %+v/%v/%v, want the stored cookie", got, ok, err)
	}
	if stats := j.Stats(); stats.Cookies != 1 || stats.Domains != 1 || stats.Set != 1 || stats.Replaced != 0 {
		t.Fatalf("stats = %+v, want one stored cookie", stats)
	}
	if total := j.TotalBytes(); total != 2 {
		t.Fatalf("TotalBytes = %d, want 2", total)
	}
}

func TestConfigureReplacesJarLimits(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	cfg := impl.JarConfig{
		MaxCookies:     6,
		MaxPerDomain:   6,
		MaxValueBytes:  64,
		MaxComparisons: 10,
	}
	if err := j.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := j.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		setTestCookie(t, j, impl.Cookie{Name: fmt.Sprintf("c%d", i), Value: "v", Domain: "example.com", Path: "/"})
	}
	if count := j.CookieCount(); count != 5 {
		t.Fatalf("CookieCount = %d, want 5", count)
	}
}

func TestRejectsInvalidJarConfig(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	if err := j.Configure(impl.JarConfig{MaxCookies: 0, MaxPerDomain: 4, MaxValueBytes: 32, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero total limit error = %v, want ErrInvalidArgument", err)
	}
	if err := j.Configure(impl.JarConfig{MaxCookies: 8, MaxPerDomain: 0, MaxValueBytes: 32, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero domain limit error = %v, want ErrInvalidArgument", err)
	}
	if err := j.Configure(impl.JarConfig{MaxCookies: 8, MaxPerDomain: 4, MaxValueBytes: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero value limit error = %v, want ErrInvalidArgument", err)
	}
	if got := j.Config(); got != testJarConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestSecureCookieKeepsFlagsAndDomainReport(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	stored := setTestCookie(t, j, impl.Cookie{
		Name:     "__Secure-sid",
		Value:    "abc",
		Domain:   "Example.COM",
		Path:     "/app",
		Secure:   true,
		SameSite: "Strict",
	})
	if stored.Domain != "example.com" || stored.Path != "/app" || !stored.Secure || stored.SameSite != "Strict" || stored.HostOnly {
		t.Fatalf("cookie = %+v, want the normalized secure cookie", stored)
	}
	report, err := j.DomainReport("example.com")
	if err != nil {
		t.Fatalf("DomainReport failed: %v", err)
	}
	if report.Domain != "example.com" || report.Cookies != 1 || report.Bytes != 3 {
		t.Fatalf("report = %+v, want one cookie with three bytes", report)
	}
	if total := j.TotalBytes(); total != 3 {
		t.Fatalf("TotalBytes = %d, want 3", total)
	}
}

func TestMatchReturnsLongestPathFirst(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	setTestCookie(t, j, impl.Cookie{Name: "root", Value: "r", Domain: "example.com", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "mid", Value: "m", Domain: "example.com", Path: "/app"})
	setTestCookie(t, j, impl.Cookie{Name: "deep", Value: "d", Domain: "example.com", Path: "/app/x"})
	matched, err := j.Match("example.com", "/app/x/y")
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if len(matched) != 3 || matched[0].Name != "deep" || matched[1].Name != "mid" || matched[2].Name != "root" {
		t.Fatalf("matched = %+v, want deep, mid and root in that order", matched)
	}
	shallow, err := j.Match("example.com", "/other")
	if err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	if len(shallow) != 1 || shallow[0].Name != "root" {
		t.Fatalf("matched = %+v, want only the root cookie", shallow)
	}
}

func TestSetCookieReplacesSameScope(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	setTestCookie(t, j, impl.Cookie{Name: "sid", Value: "old", Domain: "example.com", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "sid", Value: "new", Domain: "example.com", Path: "/"})
	if count := j.CookieCount(); count != 1 {
		t.Fatalf("CookieCount = %d, want one cookie after replacement", count)
	}
	got, ok, err := j.GetCookie("example.com", "/", "sid")
	if err != nil || !ok || got.Value != "new" {
		t.Fatalf("GetCookie = %+v/%v/%v, want the replaced value", got, ok, err)
	}
	if stats := j.Stats(); stats.Set != 2 || stats.Replaced != 1 || stats.Cookies != 1 {
		t.Fatalf("stats = %+v, want two writes and one replacement", stats)
	}
}

func TestDeleteAndPurgeExpired(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	setTestCookie(t, j, impl.Cookie{Name: "one", Value: "1", Domain: "example.com", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "two", Value: "2", Domain: "example.com", Path: "/"})
	deleted, err := j.DeleteCookie("example.com", "/", "one")
	if err != nil {
		t.Fatalf("DeleteCookie failed: %v", err)
	}
	if deleted.Name != "one" {
		t.Fatalf("deleted cookie = %+v, want one", deleted)
	}
	if _, err := j.DeleteCookie("example.com", "/", "one"); !errors.Is(err, impl.ErrCookieNotFound) {
		t.Fatalf("second delete error = %v, want ErrCookieNotFound", err)
	}
	if _, err := j.SetCookie(impl.Cookie{Name: "old", Value: "x", Domain: "example.com", Path: "/", Expires: 150}, 100); err != nil {
		t.Fatalf("SetCookie with future expiry failed: %v", err)
	}
	if purged, err := j.PurgeExpired(200); err != nil || purged != 1 {
		t.Fatalf("PurgeExpired = %d/%v, want 1", purged, err)
	}
	if stats := j.Stats(); stats.Expired != 1 || stats.Cookies != 1 {
		t.Fatalf("stats = %+v, want one expired and one remaining cookie", stats)
	}
}

func TestRejectPrefixRuleViolations(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	cases := []impl.Cookie{
		{Name: "__Host-sid", Value: "v", Domain: "example.com", Path: "/", Secure: true},
		{Name: "__Host-sid", Value: "v", Domain: "", Path: "/", Secure: false},
		{Name: "__Host-sid", Value: "v", Domain: "", Path: "/app", Secure: true},
		{Name: "__Secure-sid", Value: "v", Domain: "example.com", Path: "/", Secure: false},
	}
	for i, c := range cases {
		if _, err := j.SetCookie(c, 100); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("prefix case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
	valid := setTestCookie(t, j, impl.Cookie{Name: "__Host-sid", Value: "v", Domain: "", Path: "/", Secure: true})
	if !valid.Secure || !valid.HostOnly || valid.Path != "/" {
		t.Fatalf("cookie = %+v, want a valid host-only cookie", valid)
	}
	if count := j.CookieCount(); count != 1 {
		t.Fatalf("CookieCount = %d, want only the valid cookie", count)
	}
}

func TestRejectInvalidCookieFields(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	cases := []impl.Cookie{
		{Name: "", Value: "v", Domain: "example.com", Path: "/"},
		{Name: "bad;name", Value: "v", Domain: "example.com", Path: "/"},
		{Name: "ok", Value: "v", Domain: "example.com", Path: "app"},
		{Name: "ok", Value: "v", Domain: "example.com", Path: "/", SameSite: "Sometimes"},
		{Name: "ok", Value: strings.Repeat("x", 33), Domain: "example.com", Path: "/"},
	}
	for i, c := range cases {
		if _, err := j.SetCookie(c, 100); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("invalid field case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := j.SetCookie(impl.Cookie{Name: "old", Value: "v", Domain: "example.com", Path: "/", Expires: 50}, 100); !errors.Is(err, impl.ErrCookieExpired) {
		t.Fatalf("expired cookie error = %v, want ErrCookieExpired", err)
	}
	if stats := j.Stats(); stats.Cookies != 0 || stats.Rejected != 6 {
		t.Fatalf("stats = %+v, want no stored cookie and six rejections", stats)
	}
}

func TestUnknownCookieAndDomainLookups(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	if _, ok, err := j.GetCookie("example.com", "/", "ghost"); err != nil || ok {
		t.Fatalf("GetCookie = %v/%v, want no cookie", ok, err)
	}
	if _, err := j.DeleteCookie("example.com", "/", "ghost"); !errors.Is(err, impl.ErrCookieNotFound) {
		t.Fatalf("unknown delete error = %v, want ErrCookieNotFound", err)
	}
	if removed, err := j.DeleteDomain("ghost.example"); err != nil || removed != 0 {
		t.Fatalf("DeleteDomain = %d/%v, want 0", removed, err)
	}
	if cookies, err := j.ListDomain("ghost.example"); err != nil || len(cookies) != 0 {
		t.Fatalf("ListDomain = %+v/%v, want none", cookies, err)
	}
	if err := j.SetDomainQuota("example.com", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero domain quota error = %v, want ErrInvalidArgument", err)
	}
	if quota, err := j.DomainQuota("example.com"); err != nil || quota != testJarConfig().MaxPerDomain {
		t.Fatalf("DomainQuota = %d/%v, want the configured default", quota, err)
	}
}

func TestGlobalCookieCapacityIsEnforced(t *testing.T) {
	cfg := testJarConfig()
	cfg.MaxCookies = 2
	j := impl.NewCookieScopeJar(cfg)
	setTestCookie(t, j, impl.Cookie{Name: "a", Value: "1", Domain: "one.example", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "b", Value: "2", Domain: "two.example", Path: "/"})
	if _, err := j.SetCookie(impl.Cookie{Name: "c", Value: "3", Domain: "three.example", Path: "/"}, 100); !errors.Is(err, impl.ErrJarCap) {
		t.Fatalf("global over capacity error = %v, want ErrJarCap", err)
	}
	if _, err := j.DeleteCookie("one.example", "/", "a"); err != nil {
		t.Fatalf("DeleteCookie failed: %v", err)
	}
	setTestCookie(t, j, impl.Cookie{Name: "c", Value: "3", Domain: "three.example", Path: "/"})
	if count := j.CookieCount(); count != 2 {
		t.Fatalf("CookieCount = %d, want the released slot reused", count)
	}
}

func TestDomainCapacityAndOverride(t *testing.T) {
	cfg := testJarConfig()
	cfg.MaxPerDomain = 2
	j := impl.NewCookieScopeJar(cfg)
	setTestCookie(t, j, impl.Cookie{Name: "a", Value: "1", Domain: "example.com", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "b", Value: "2", Domain: "example.com", Path: "/"})
	if _, err := j.SetCookie(impl.Cookie{Name: "c", Value: "3", Domain: "example.com", Path: "/"}, 100); !errors.Is(err, impl.ErrDomainCap) {
		t.Fatalf("domain over capacity error = %v, want ErrDomainCap", err)
	}
	if err := j.SetDomainQuota("example.com", 3); err != nil {
		t.Fatalf("SetDomainQuota failed: %v", err)
	}
	if quota, err := j.DomainQuota("example.com"); err != nil || quota != 3 {
		t.Fatalf("DomainQuota = %d/%v, want 3", quota, err)
	}
	setTestCookie(t, j, impl.Cookie{Name: "c", Value: "3", Domain: "example.com", Path: "/"})
	if _, err := j.SetCookie(impl.Cookie{Name: "d", Value: "4", Domain: "example.com", Path: "/"}, 100); !errors.Is(err, impl.ErrDomainQuota) {
		t.Fatalf("domain over override error = %v, want ErrDomainQuota", err)
	}
	if count := j.CookieCount(); count != 3 {
		t.Fatalf("CookieCount = %d, want 3", count)
	}
}

func TestSnapshotRestoresCookiesAndQuotas(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	setTestCookie(t, j, impl.Cookie{Name: "sid", Value: "v1", Domain: "example.com", Path: "/"})
	setTestCookie(t, j, impl.Cookie{Name: "deep", Value: "v2", Domain: "example.com", Path: "/app"})
	if err := j.SetDomainQuota("example.com", 3); err != nil {
		t.Fatalf("SetDomainQuota failed: %v", err)
	}
	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCookieScopeJar(testJarConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got, ok, err := restored.GetCookie("example.com", "/", "sid"); err != nil || !ok || got.Value != "v1" {
		t.Fatalf("GetCookie = %+v/%v/%v, want the restored cookie", got, ok, err)
	}
	if quota, err := restored.DomainQuota("example.com"); err != nil || quota != 3 {
		t.Fatalf("DomainQuota = %d/%v, want 3", quota, err)
	}
	if matched, err := restored.Match("example.com", "/app/x"); err != nil || len(matched) != 2 || matched[0].Name != "deep" {
		t.Fatalf("Match = %+v/%v, want both cookies with deep first", matched, err)
	}
	setTestCookie(t, restored, impl.Cookie{Name: "new", Value: "v3", Domain: "example.com", Path: "/"})
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok, _ := restored.GetCookie("example.com", "/", "new"); !ok {
		t.Fatalf("cookie disappeared after rejected restore")
	}
}

func TestHostOnlyCookieStaysInItsScope(t *testing.T) {
	j := impl.NewCookieScopeJar(testJarConfig())
	hostOnly := setTestCookie(t, j, impl.Cookie{Name: "h", Value: "1", Domain: "", Path: "/", Secure: true})
	if !hostOnly.HostOnly {
		t.Fatalf("cookie = %+v, want the host-only flag", hostOnly)
	}
	domainCookie := setTestCookie(t, j, impl.Cookie{Name: "d", Value: "2", Domain: "example.com", Path: "/"})
	if domainCookie.HostOnly {
		t.Fatalf("cookie = %+v, want a domain cookie", domainCookie)
	}
	if _, ok, err := j.GetCookie("", "/", "h"); err != nil || !ok {
		t.Fatalf("host-only GetCookie = %v/%v, want a hit", ok, err)
	}
	if matched, err := j.Match("example.com", "/"); err != nil || len(matched) != 1 || matched[0].Name != "d" {
		t.Fatalf("domain Match = %+v/%v, want only the domain cookie", matched, err)
	}
	if matched, err := j.Match("", "/"); err != nil || len(matched) != 1 || matched[0].Name != "h" {
		t.Fatalf("host-only Match = %+v/%v, want only the host cookie", matched, err)
	}
}

func TestConcurrentDistinctCookies(t *testing.T) {
	cfg := testJarConfig()
	cfg.MaxPerDomain = 8
	j := impl.NewCookieScopeJar(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = j.SetCookie(impl.Cookie{
				Name:   fmt.Sprintf("c%02d", i),
				Value:  fmt.Sprintf("v%d", i),
				Domain: "example.com",
				Path:   "/",
			}, 100)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("set %d failed: %v", i, err)
		}
	}
	if count := j.CookieCount(); count != workers {
		t.Fatalf("CookieCount = %d, want %d", count, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok, err := j.GetCookie("example.com", "/", fmt.Sprintf("c%02d", i)); err != nil || !ok {
			t.Fatalf("cookie %d = %v/%v, want a hit", i, ok, err)
		}
	}
}
