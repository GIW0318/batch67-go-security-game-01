package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch67-go-safety-vuln-06"
)

func chainConfig() impl.ChainConfig {
	return impl.ChainConfig{
		SiteOrigin:    "https://shop.example.test",
		MaxHops:       2,
		MaxURLLength:  200,
		MaxCandidates: 4,
	}
}

func checkoutRules() []impl.AllowRule {
	return []impl.AllowRule{{Host: "shop.example.test", Port: "443", Scheme: "https"}}
}

func newChainGate(t *testing.T, cfg impl.ChainConfig) *impl.OpenRedirectChainGate {
	t.Helper()
	gate, err := impl.NewOpenRedirectChainGate(cfg)
	if err != nil {
		t.Fatalf("NewOpenRedirectChainGate: %v", err)
	}
	if gate == nil {
		t.Fatal("NewOpenRedirectChainGate returned nil")
	}
	return gate
}

func installRules(t *testing.T, gate *impl.OpenRedirectChainGate, purpose string, rules []impl.AllowRule) int64 {
	t.Helper()
	generation, err := gate.SetAllowRules(purpose, rules)
	if err != nil {
		t.Fatalf("SetAllowRules: %v", err)
	}
	return generation
}

func TestChainConfigValidation(t *testing.T) {
	if _, err := impl.NewOpenRedirectChainGate(chainConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := chainConfig()
	bad.SiteOrigin = "shop.example.test"
	if _, err := impl.NewOpenRedirectChainGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("origin without scheme error = %v, want ErrInvalidConfig", err)
	}
}

func TestAllowRuleSetAdvancesGeneration(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	if generation := installRules(t, gate, "checkout", checkoutRules()); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	snapshot, err := gate.AllowSnapshot("checkout")
	if err != nil {
		t.Fatalf("AllowSnapshot: %v", err)
	}
	if snapshot.Generation != 1 || len(snapshot.Rules) != 1 || snapshot.Rules[0].Port != "443" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if _, err := gate.SetAllowRules("checkout", []impl.AllowRule{{Host: "shop.example.test", Scheme: "ftp"}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("bad scheme rule error = %v, want ErrInvalidRule", err)
	}
}

func TestNormalizeAbsoluteTarget(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	target, err := gate.NormalizeTarget("https://SHOP.example.test/account?x=1")
	if err != nil {
		t.Fatalf("NormalizeTarget: %v", err)
	}
	if target.Host != "shop.example.test" || target.Port != "443" || target.Scheme != "https" {
		t.Fatalf("target = %+v", target)
	}
	if target.Normalized != "https://shop.example.test:443/account?x=1" {
		t.Fatalf("normalized = %q", target.Normalized)
	}
}

func TestProtocolRelativeExternalHostRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	target, err := gate.NormalizeTarget("//evil.example/x")
	if err != nil {
		t.Fatalf("NormalizeTarget: %v", err)
	}
	if target.Host != "evil.example" || target.Scheme != "https" {
		t.Fatalf("protocol relative target = %+v", target)
	}
	result, err := gate.EvaluateChain("checkout", []string{"https://shop.example.test/", "//evil.example/x"})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if result.Allowed || result.Reason != impl.ReasonHostDenied {
		t.Fatalf("result = %+v, want host rejected", result)
	}
	if result.HopCount != 2 {
		t.Fatalf("hop count = %d, want 2", result.HopCount)
	}
}

func TestBackslashFormExternalHostRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	target, err := gate.NormalizeTarget(`https:\\evil.example\landing`)
	if err != nil {
		t.Fatalf("NormalizeTarget: %v", err)
	}
	if target.Host != "evil.example" {
		t.Fatalf("backslash target host = %q, want evil.example", target.Host)
	}
	result, err := gate.EvaluateChain("checkout", []string{`https:\\evil.example\landing`})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if result.Allowed || result.Reason != impl.ReasonHostDenied {
		t.Fatalf("result = %+v, want host rejected", result)
	}
}

func TestUserInformationTargetRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	_, err := gate.NormalizeTarget("https://shop.example.test@evil.example/")
	if !errors.Is(err, impl.ErrUserInfoPresent) {
		t.Fatalf("userinfo target error = %v, want ErrUserInfoPresent", err)
	}
}

func TestPercentEncodedHostRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	_, err := gate.NormalizeTarget("https://evil%2Eexample/")
	if !errors.Is(err, impl.ErrHostAmbiguity) {
		t.Fatalf("percent host error = %v, want ErrHostAmbiguity", err)
	}
}

func TestAllowedChainWithRelativeHops(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	result, err := gate.EvaluateChain("checkout", []string{"https://shop.example.test/pay", "/step", "account/final"})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if !result.Allowed || result.Reason != impl.ReasonAllowed {
		t.Fatalf("result = %+v, want allowed", result)
	}
	if result.HopCount != 3 || result.Generation != 1 {
		t.Fatalf("result = %+v, want 3 hops at generation 1", result)
	}
	for _, hop := range result.Hops {
		if hop.Target.Host != "shop.example.test" {
			t.Fatalf("hop host = %q, want shop.example.test", hop.Target.Host)
		}
	}
}

func TestSecondHopExternalHostRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	result, err := gate.EvaluateChain("checkout", []string{"https://shop.example.test/pay", "https://evil.example/takeover"})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if result.Allowed || result.Reason != impl.ReasonHostDenied {
		t.Fatalf("result = %+v, want second hop rejected", result)
	}
	if len(result.Hops) != 2 || result.Hops[0].Allowed != true || result.Hops[1].Allowed != false {
		t.Fatalf("hops = %+v", result.Hops)
	}
}

func TestRelativeTargetResolvesToSiteHost(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	target, err := gate.NormalizeTarget("/account/next")
	if err != nil {
		t.Fatalf("NormalizeTarget: %v", err)
	}
	if target.Host != "shop.example.test" || target.Path != "/account/next" {
		t.Fatalf("relative target = %+v", target)
	}
	result, err := gate.EvaluateChain("checkout", []string{"/account/next"})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if !result.Allowed || result.HopCount != 1 {
		t.Fatalf("result = %+v, want single allowed hop", result)
	}
}

func TestHopBudgetRejectsLongChain(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	result, err := gate.EvaluateChain("checkout", []string{"/one", "/two", "/three", "/four"})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if result.Allowed || result.Reason != impl.ReasonTooManyHops {
		t.Fatalf("result = %+v, want too many hops", result)
	}
	if result.HopCount != 3 {
		t.Fatalf("hop count = %d, want 3 before budget stop", result.HopCount)
	}
}

func TestTargetLengthBudgetRejected(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	long := "https://shop.example.test/" + strings.Repeat("a", 220)
	if _, err := gate.NormalizeTarget(long); !errors.Is(err, impl.ErrTargetTooLong) {
		t.Fatalf("long target error = %v, want ErrTargetTooLong", err)
	}
	result, err := gate.EvaluateChain("checkout", []string{long})
	if err != nil {
		t.Fatalf("EvaluateChain: %v", err)
	}
	if result.Allowed || result.Reason != impl.ReasonTargetTooLong || result.HopCount != 1 {
		t.Fatalf("result = %+v, want target too long", result)
	}
}

func TestBeginChainPinsAllowGeneration(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	chainID, err := gate.BeginChain("checkout", "https://shop.example.test/pay")
	if err != nil {
		t.Fatalf("BeginChain: %v", err)
	}
	generation := installRules(t, gate, "checkout", []impl.AllowRule{{Host: "other.example.test", Port: "443", Scheme: "https"}})
	if generation != 2 {
		t.Fatalf("second generation = %d, want 2", generation)
	}
	hop, err := gate.AppendHop(chainID, "/step")
	if err != nil {
		t.Fatalf("AppendHop: %v", err)
	}
	if !hop.Allowed {
		t.Fatalf("pinned generation hop = %+v, want allowed", hop)
	}
	result, err := gate.FinishChain(chainID)
	if err != nil {
		t.Fatalf("FinishChain: %v", err)
	}
	if !result.Allowed || result.Generation != 1 {
		t.Fatalf("result = %+v, want allowed at generation 1", result)
	}
	if gate.AllowGeneration() != 2 {
		t.Fatalf("current generation = %d, want 2", gate.AllowGeneration())
	}
}

func TestRestoreMakesOpenChainStale(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	chainID, err := gate.BeginChain("checkout", "https://shop.example.test/pay")
	if err != nil {
		t.Fatalf("BeginChain: %v", err)
	}
	if _, err := gate.AppendHop(chainID, "/step"); err != nil {
		t.Fatalf("AppendHop: %v", err)
	}
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	installRules(t, gate, "checkout", []impl.AllowRule{{Host: "other.example.test", Port: "443", Scheme: "https"}})
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if gate.AllowGeneration() != 1 {
		t.Fatalf("restored generation = %d, want 1", gate.AllowGeneration())
	}
	if _, err := gate.AppendHop(chainID, "/more"); !errors.Is(err, impl.ErrChainStale) {
		t.Fatalf("append after restore error = %v, want ErrChainStale", err)
	}
	if err := gate.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestStatsAndDropChain(t *testing.T) {
	gate := newChainGate(t, chainConfig())
	installRules(t, gate, "checkout", checkoutRules())
	if _, err := gate.EvaluateChain("checkout", []string{"https://shop.example.test/pay", "/step"}); err != nil {
		t.Fatalf("allowed evaluate: %v", err)
	}
	if _, err := gate.EvaluateChain("checkout", []string{"https://evil.example/takeover"}); err != nil {
		t.Fatalf("rejected evaluate: %v", err)
	}
	stats := gate.Stats()
	if stats.Chains != 2 || stats.Allowed != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if err := gate.DropChain("missing"); !errors.Is(err, impl.ErrUnknownChain) {
		t.Fatalf("drop unknown error = %v, want ErrUnknownChain", err)
	}
	chainID, err := gate.BeginChain("checkout", "https://shop.example.test/pay")
	if err != nil {
		t.Fatalf("BeginChain: %v", err)
	}
	if err := gate.DropChain(chainID); err != nil {
		t.Fatalf("DropChain: %v", err)
	}
	if stats := gate.Stats(); stats.Dropped != 1 {
		t.Fatalf("dropped = %d, want 1", stats.Dropped)
	}
}
