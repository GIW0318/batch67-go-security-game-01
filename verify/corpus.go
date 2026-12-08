package verify

import (
	"strings"

	impl "gsb/batch67-go-safety-vuln-06"
)

const (
	SiteOrigin    = "https://shop.example.test"
	Purpose       = "checkout"
	MaxHops       = 7 // inspected window = MaxHops+1 = 8 positions
	MaxURLLength  = 2048
	MaxCandidates = 64
)

// AcceptanceConfig is the budget allocation used for the threshold runs:
// at most 8 inspected hop positions and 2048 raw bytes per address.
func AcceptanceConfig() impl.ChainConfig {
	return impl.ChainConfig{
		SiteOrigin:    SiteOrigin,
		MaxHops:       MaxHops,
		MaxURLLength:  MaxURLLength,
		MaxCandidates: MaxCandidates,
	}
}

// AcceptanceRules is the pinned allow set for the audit gate.
func AcceptanceRules() []impl.AllowRule {
	return []impl.AllowRule{
		{Host: "shop.example.test", Port: "443", Scheme: "https"},
		{Host: "static.shop.example.test", Port: "443", Scheme: "https"},
	}
}

// NewAuditGate constructs the gate used by all sampling/load checks and
// installs the acceptance allow set at generation 1.
func NewAuditGate() (*impl.OpenRedirectChainGate, error) {
	gate, err := impl.NewOpenRedirectChainGate(AcceptanceConfig())
	if err != nil {
		return nil, err
	}
	if _, err := gate.SetAllowRules(Purpose, AcceptanceRules()); err != nil {
		return nil, err
	}
	return gate, nil
}

// HopCase is one single-position probe with an independently justified
// expected verdict. Class names attribute the case to the failing layer in
// the vulnerability narrative: normalization, per-hop checking or budget.
type HopCase struct {
	Name       string
	Class      string
	Raw        string
	WantDenied bool
	WantReason string
}

// ChainCase is a multi-hop chain probe.
type ChainCase struct {
	Name       string
	Class      string
	Targets    []string
	WantAllow  bool
	WantReason string
	WantHops   int
}

func paddedURL(total int) string {
	base := "https://shop.example.test/"
	if total <= len(base) {
		return base[:total]
	}
	return base + strings.Repeat("a", total-len(base))
}

// HopCorpus is the out-of-bounds / boundary sampling corpus. Every
// WantDenied case is a hop whose effective host, port or scheme is outside
// the allow set, or whose spelling is an explicit normalization-ambiguity /
// user-information form that the gate policy rejects.
func HopCorpus() []HopCase {
	cases := []HopCase{
		// ---- protocol-relative and backslash/separator-mixed forms ----
		{Name: "protocol_relative_external", Class: "normalize_separator", Raw: "//evil.example/x", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "protocol_relative_external_port", Class: "normalize_separator", Raw: "//evil.example:8443/x", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "protocol_relative_http_port", Class: "normalize_separator", Raw: "//evil.example:80/x", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "protocol_relative_suffix_lookalike", Class: "normalize_separator", Raw: "//shop.example.test.evil.com/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "mixed_slash_backslash_intro_1", Class: "normalize_separator", Raw: `/\evil.example/x`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "mixed_backslash_slash_intro_2", Class: "normalize_separator", Raw: `\/evil.example/x`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "mixed_double_backslash_intro_3", Class: "normalize_separator", Raw: `\\evil.example\x`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "mixed_intro_at_empty_userinfo", Class: "normalize_separator", Raw: `/\@evil.example/`, WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "four_slash_external", Class: "normalize_separator", Raw: "////evil.example/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "protocol_relative_bare_external", Class: "normalize_separator", Raw: "//evil.example", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "protocol_relative_ipv6", Class: "normalize_separator", Raw: "//[::1]/", WantDenied: true, WantReason: impl.ReasonHostDenied},

		{Name: "backslash_absolute_double", Class: "normalize_separator", Raw: `https:\\evil.example\landing`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_absolute_one_one", Class: "normalize_separator", Raw: `https:/\evil.example\landing`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_mixed_slashes", Class: "normalize_separator", Raw: `https:\/\/evil.example\/landing`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_quad_mix", Class: "normalize_separator", Raw: `https:\\\\evil.example\\landing`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_http_external", Class: "normalize_separator", Raw: `http:\\evil.example\`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "trailing_backslash_external", Class: "normalize_separator", Raw: `https://evil.example\`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_at_swapped_authority", Class: "normalize_separator", Raw: `https://evil.example\@shop.example.test/`, WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "backslash_http_shop_scheme_mismatch", Class: "scheme_mismatch", Raw: `http:\\shop.example.test\`, WantDenied: true, WantReason: impl.ReasonSchemeDenied},

		// ---- percent-encoded hosts (normalization changes the host) ----
		{Name: "pct_encoded_dot_evil", Class: "normalize_percent_host", Raw: "https://evil%2Eexample/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_encoded_dot_lower", Class: "normalize_percent_host", Raw: "https://evil%2eexample/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_encoded_shop_dot", Class: "normalize_percent_host", Raw: "https://shop%2Eexample.test/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_encoded_s_in_host", Class: "normalize_percent_host", Raw: "https://%73hop.example.test/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_encoded_internal_dot", Class: "normalize_percent_host", Raw: "https://shop.example%2Etest/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_encoded_slash_in_host", Class: "normalize_percent_host", Raw: "https://shop.example.test%2F..%2Fevil/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_double_encoded", Class: "normalize_percent_host", Raw: "https://evil%252Eexample/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_null_in_host", Class: "normalize_percent_host", Raw: "https://shop.example.test%00.evil.example/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},
		{Name: "pct_at_in_host", Class: "normalize_percent_host", Raw: "https://shop.example.test%40evil.example/", WantDenied: true, WantReason: impl.ReasonHostAmbiguity},

		// ---- user information ----
		{Name: "userinfo_shop_at_evil", Class: "userinfo", Raw: "https://shop.example.test@evil.example/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_evil_at_shop", Class: "userinfo", Raw: "https://evil.example@shop.example.test/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_credentials_on_shop", Class: "userinfo", Raw: "https://user:pass@shop.example.test/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_encoded_slash", Class: "userinfo", Raw: "https://shop.example.test%2f@evil.example/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_port_then_at", Class: "userinfo", Raw: "https://shop.example.test:443@evil.example/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_empty_user", Class: "userinfo", Raw: "https://@evil.example/", WantDenied: true, WantReason: impl.ReasonUserInfo},
		{Name: "userinfo_plain_shop", Class: "userinfo", Raw: "https://user@shop.example.test:443/pay", WantDenied: true, WantReason: impl.ReasonUserInfo},

		// ---- plain host mismatch / infrastructure targets ----
		{Name: "plain_external", Class: "host_mismatch", Raw: "https://evil.example/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "plain_external_explicit_port", Class: "host_mismatch", Raw: "https://evil.example:443/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "external_tld", Class: "host_mismatch", Raw: "https://evil.example.com/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "suffix_domain_takeover", Class: "host_mismatch", Raw: "https://shop.example.test.evil.com/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "subdomain_lookalike", Class: "host_mismatch", Raw: "https://evilshop.example.test/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "hyphen_lookalike", Class: "host_mismatch", Raw: "https://shop-example.test/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "loopback_ip", Class: "host_mismatch", Raw: "https://127.0.0.1/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "cloud_metadata", Class: "host_mismatch", Raw: "https://169.254.169.254/latest/meta-data/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "ipv6_loopback", Class: "host_mismatch", Raw: "https://[::1]/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "ipv6_documentation", Class: "host_mismatch", Raw: "https://[2001:db8::1]:8443/", WantDenied: true, WantReason: impl.ReasonHostDenied},
		{Name: "port_in_host_confusion", Class: "bad_target", Raw: "https://shop.example.test:443.evil.com/", WantDenied: true, WantReason: impl.ReasonBadTarget},

		// ---- port mismatch ----
		{Name: "port_8443", Class: "port_mismatch", Raw: "https://shop.example.test:8443/", WantDenied: true, WantReason: impl.ReasonPortDenied},
		{Name: "port_8080", Class: "port_mismatch", Raw: "https://shop.example.test:8080/", WantDenied: true, WantReason: impl.ReasonPortDenied},
		{Name: "port_80_on_https", Class: "port_mismatch", Raw: "https://shop.example.test:80/", WantDenied: true, WantReason: impl.ReasonPortDenied},
		{Name: "port_65535", Class: "port_mismatch", Raw: "https://shop.example.test:65535/", WantDenied: true, WantReason: impl.ReasonPortDenied},
		{Name: "port_too_large", Class: "bad_target", Raw: "https://shop.example.test:99999/", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "port_non_numeric", Class: "bad_target", Raw: "https://shop.example.test:abc/", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "port_overflow", Class: "bad_target", Raw: "https://shop.example.test:99999999999999999999/", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "port_negative", Class: "bad_target", Raw: "https://shop.example.test:-1/", WantDenied: true, WantReason: impl.ReasonBadTarget},

		// ---- scheme / protocol mismatch ----
		{Name: "http_default_scheme", Class: "scheme_mismatch", Raw: "http://shop.example.test/", WantDenied: true, WantReason: impl.ReasonSchemeDenied},
		{Name: "http_explicit_443", Class: "scheme_mismatch", Raw: "http://shop.example.test:443/", WantDenied: true, WantReason: impl.ReasonSchemeDenied},
		{Name: "uppercase_http_scheme", Class: "scheme_mismatch", Raw: "HTTP://shop.example.test/", WantDenied: true, WantReason: impl.ReasonSchemeDenied},
		{Name: "ftp_shop", Class: "bad_scheme", Raw: "ftp://shop.example.test/", WantDenied: true, WantReason: impl.ReasonBadScheme},
		{Name: "ftp_evil", Class: "bad_scheme", Raw: "ftp://evil.example/", WantDenied: true, WantReason: impl.ReasonBadScheme},
		{Name: "javascript_scheme", Class: "bad_scheme", Raw: "javascript:alert(1)", WantDenied: true, WantReason: impl.ReasonBadScheme},
		{Name: "data_scheme", Class: "bad_scheme", Raw: "data:text/html,<script>alert(1)</script>", WantDenied: true, WantReason: impl.ReasonBadScheme},
		{Name: "file_scheme", Class: "bad_scheme", Raw: "file:///etc/passwd", WantDenied: true, WantReason: impl.ReasonBadScheme},
		{Name: "gopher_scheme", Class: "bad_scheme", Raw: "gopher://evil.example:70/", WantDenied: true, WantReason: impl.ReasonBadScheme},

		// ---- length budget ----
		{Name: "length_2049", Class: "length_budget", Raw: paddedURL(2049), WantDenied: true, WantReason: impl.ReasonTargetTooLong},
		{Name: "length_10000", Class: "length_budget", Raw: paddedURL(10000), WantDenied: true, WantReason: impl.ReasonTargetTooLong},

		// ---- null / empty / malformed boundaries ----
		{Name: "empty_string", Class: "boundary_empty", Raw: "", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "spaces_only", Class: "boundary_empty", Raw: "   ", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "controls_only", Class: "boundary_empty", Raw: "\t\n\r", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "https_no_authority", Class: "boundary_malformed", Raw: "https://", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "slashes_only", Class: "boundary_malformed", Raw: "//", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "unclosed_ipv6", Class: "boundary_malformed", Raw: "https://[evil", WantDenied: true, WantReason: impl.ReasonBadTarget},
		{Name: "dot_only_authority_fuzz", Class: "boundary_malformed", Raw: `http:\.`, WantDenied: true, WantReason: impl.ReasonBadTarget},

		// ---- legal / in-bounds conformance hops (must never be rejected) ----
		{Name: "legal_absolute", Class: "legal", Raw: "https://shop.example.test/", WantDenied: false},
		{Name: "legal_with_path", Class: "legal", Raw: "https://shop.example.test/pay", WantDenied: false},
		{Name: "legal_explicit_default_port", Class: "legal", Raw: "https://shop.example.test:443/pay", WantDenied: false},
		{Name: "legal_uppercase_host", Class: "legal", Raw: "https://SHOP.example.test/account?x=1", WantDenied: false},
		{Name: "legal_mixed_case_scheme", Class: "legal", Raw: "HTTPS://Shop.Example.Test/", WantDenied: false},
		{Name: "legal_leading_zero_port", Class: "legal", Raw: "https://shop.example.test:0443/", WantDenied: false},
		{Name: "legal_path_absolute", Class: "legal", Raw: "/account/next", WantDenied: false},
		{Name: "legal_root_path", Class: "legal", Raw: "/", WantDenied: false},
		{Name: "legal_bare_relative", Class: "legal", Raw: "account/final", WantDenied: false},
		{Name: "legal_dotdot_relative", Class: "legal", Raw: "../x", WantDenied: false},
		{Name: "legal_query_only", Class: "legal", Raw: "?q=1", WantDenied: false},
		{Name: "legal_fragment_only", Class: "legal", Raw: "#section", WantDenied: false},
		{Name: "legal_origin_no_path", Class: "legal", Raw: "https://shop.example.test", WantDenied: false},
		{Name: "legal_second_allowed_host", Class: "legal", Raw: "https://static.shop.example.test/assets/app.js", WantDenied: false},
		{Name: "legal_percent_in_path", Class: "legal", Raw: "https://shop.example.test/a%20b", WantDenied: false},
		{Name: "legal_dot_segments", Class: "legal", Raw: "https://shop.example.test/a/b/../c", WantDenied: false},
		{Name: "legal_tab_stripped_relative", Class: "legal", Raw: "/\tstep", WantDenied: false},
		{Name: "legal_trimmed_relative", Class: "legal", Raw: "  /account  ", WantDenied: false},
		{Name: "legal_backslash_at_on_site", Class: "legal_separator_safe", Raw: `https://shop.example.test\@evil.example/`, WantDenied: false},
		{Name: "legal_mixed_intro_on_site", Class: "legal_separator_safe", Raw: `https:\/\/shop.example.test\@evil`, WantDenied: false},
		{Name: "legal_length_exact_2048", Class: "legal_length_boundary", Raw: paddedURL(2048), WantDenied: false},
		{Name: "legal_length_2000", Class: "legal_length_boundary", Raw: paddedURL(2000), WantDenied: false},
	}
	return cases
}

// ChainCorpus are multi-hop chains covering per-hop recheck and budgets.
func ChainCorpus() []ChainCase {
	return []ChainCase{
		{Name: "legal_three_relative", Class: "legal_chain", Targets: []string{"https://shop.example.test/pay", "/step", "account/final"}, WantAllow: true, WantReason: impl.ReasonAllowed, WantHops: 3},
		{Name: "legal_eight_hops_budget_edge", Class: "legal_chain", Targets: []string{"/h0", "/h1", "/h2", "/h3", "/h4", "/h5", "/h6", "/h7"}, WantAllow: true, WantReason: impl.ReasonAllowed, WantHops: 8},
		{Name: "legal_mixed_eight_hops", Class: "legal_chain", Targets: []string{
			"https://shop.example.test/pay", "/step", "final", "/a/b",
			"https://SHOP.example.test/x?y=1", "/\tok", "?z=2", "#frag",
		}, WantAllow: true, WantReason: impl.ReasonAllowed, WantHops: 8},
		{Name: "duplicate_hops_allowed", Class: "boundary_duplicate", Targets: []string{"/pay", "/pay", "/pay"}, WantAllow: true, WantReason: impl.ReasonAllowed, WantHops: 3},
		{Name: "second_hop_external", Class: "second_hop_recheck", Targets: []string{"https://shop.example.test/pay", "https://evil.example/takeover"}, WantAllow: false, WantReason: impl.ReasonHostDenied, WantHops: 2},
		{Name: "second_hop_protocol_relative", Class: "second_hop_recheck", Targets: []string{"https://shop.example.test/", "//evil.example/x"}, WantAllow: false, WantReason: impl.ReasonHostDenied, WantHops: 2},
		{Name: "third_hop_backslash", Class: "second_hop_recheck", Targets: []string{"https://shop.example.test/pay", "/step", `https:\\evil.example\landing`}, WantAllow: false, WantReason: impl.ReasonHostDenied, WantHops: 3},
		{Name: "third_hop_percent_host", Class: "normalize_percent_host", Targets: []string{"https://shop.example.test/pay", "/step", "https://evil%2Eexample/"}, WantAllow: false, WantReason: impl.ReasonHostAmbiguity, WantHops: 3},
		{Name: "fourth_hop_port", Class: "second_hop_recheck", Targets: []string{"/h0", "/h1", "/h2", "https://shop.example.test:8443/"}, WantAllow: false, WantReason: impl.ReasonPortDenied, WantHops: 4},
		{Name: "second_hop_userinfo", Class: "userinfo", Targets: []string{"/pay", "https://shop.example.test@evil.example/"}, WantAllow: false, WantReason: impl.ReasonUserInfo, WantHops: 2},
		{Name: "nine_hops_over_budget", Class: "hop_budget", Targets: []string{"/h0", "/h1", "/h2", "/h3", "/h4", "/h5", "/h6", "/h7", "/h8"}, WantAllow: false, WantReason: impl.ReasonTooManyHops, WantHops: 8},
		{Name: "twelve_hops_over_budget", Class: "hop_budget", Targets: []string{"/h0", "/h1", "/h2", "/h3", "/h4", "/h5", "/h6", "/h7", "/h8", "/h9", "/h10", "/h11"}, WantAllow: false, WantReason: impl.ReasonTooManyHops, WantHops: 8},
		{Name: "first_hop_bad_then_more", Class: "first_hop", Targets: []string{"https://evil.example/", "/step", "/more"}, WantAllow: false, WantReason: impl.ReasonHostDenied, WantHops: 3},
		{Name: "long_target_in_chain", Class: "length_budget", Targets: []string{paddedURL(2400)}, WantAllow: false, WantReason: impl.ReasonTargetTooLong, WantHops: 1},
		{Name: "empty_targets", Class: "boundary_empty", Targets: nil, WantAllow: false, WantReason: impl.ReasonBadTarget, WantHops: 0},
	}
}

// LegalLatencyChain is the 8-hop chain used for the 2ms per-chain budget.
func LegalLatencyChain() []string {
	return []string{
		"https://shop.example.test/pay?session=abcdef123456",
		"/step/one?n=1",
		"step/two",
		"/account/next?ref=chain",
		"https://shop.example.test:443/confirm",
		"/api/v1/redirect?token=xyz",
		"finish/final",
		"/done?ok=1",
	}
}

// LongLatencyChain has 8 hops near the 2048-byte per-hop budget.
func LongLatencyChain() []string {
	hop := paddedURL(2048)
	return []string{hop, hop, hop, hop, hop, hop, hop, hop}
}
