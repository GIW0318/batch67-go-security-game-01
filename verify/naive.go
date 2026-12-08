package verify

import (
	"net/url"
	"strings"

	impl "gsb/batch67-go-safety-vuln-06"
)

// NaiveHopVerdict is the observable result of the reference "buggy" checker
// model. It is a reproduction harness for the three narrative defect
// patterns, deliberately built from stock net/url semantics.
type NaiveHopVerdict struct {
	Allowed bool
	Host    string
	Reason  string
}

// NaiveHopAllowed models the pre-fix normalization mistakes:
//   - backslash-mixed / opaque forms yield an empty Host from url.Parse and
//     the checker falls back to the site origin instead of rejecting;
//   - percent-encoded hosts make url.Parse fail and the error is swallowed,
//     the hop being treated as same-origin;
//   - scheme/port defaults are applied loosely.
func NaiveHopAllowed(raw string, rules []impl.AllowRule, siteHost string) NaiveHopVerdict {
	parsed, err := url.Parse(raw)
	if err != nil {
		return NaiveHopVerdict{Allowed: true, Host: siteHost, Reason: "parse_error_swallowed"}
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if host == "" {
		host = siteHost
		if scheme == "" {
			scheme = "https"
		}
		return NaiveHopVerdict{Allowed: naiveRuleMatch(host, port, scheme, rules), Host: host, Reason: "empty_host_fallback_site"}
	}
	if scheme == "" {
		scheme = "https"
	}
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return NaiveHopVerdict{Allowed: naiveRuleMatch(host, port, scheme, rules), Host: host, Reason: "parsed"}
}

func naiveRuleMatch(host, port, scheme string, rules []impl.AllowRule) bool {
	for _, rule := range rules {
		if strings.EqualFold(rule.Host, host) && rule.Port == port && strings.EqualFold(rule.Scheme, scheme) {
			return true
		}
	}
	return false
}

// NaiveChainFirstHopOnly models the missing second-hop recheck: only the
// first position is validated; every later Location is trusted.
func NaiveChainFirstHopOnly(targets []string, rules []impl.AllowRule, siteHost string) bool {
	if len(targets) == 0 {
		return true
	}
	return NaiveHopAllowed(targets[0], rules, siteHost).Allowed
}

// NaiveMutableChain models generation drift: each hop reads the currently
// published rule set, so a replacement mid-chain lets different
// generations judge different positions. The caller swaps rules between
// hops to reproduce the intermittent external release.
type NaiveMutableChain struct {
	Rules    []impl.AllowRule
	SiteHost string
}

func (m *NaiveMutableChain) CheckHop(raw string) NaiveHopVerdict {
	return NaiveHopAllowed(raw, m.Rules, m.SiteHost)
}
