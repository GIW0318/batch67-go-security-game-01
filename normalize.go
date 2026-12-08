package task

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

const (
	defaultHTTPPort  = "80"
	defaultHTTPSPort = "443"
)

// siteOrigin is the canonical trust anchor parsed from ChainConfig.SiteOrigin.
type siteOrigin struct {
	Scheme string
	Host   string
	Port   string
	IPv6   bool
}

// allowSnapshot is one immutable generation of one purpose's allow set.
// Chains pin a pointer to a snapshot and never observe later replacements.
type allowSnapshot struct {
	Purpose    string
	Generation int64
	Rules      []AllowRule
	Index      map[string]struct{}
}

func ruleKey(scheme, host, port string) string {
	return scheme + "\x00" + host + "\x00" + port
}

// canonicalHost lowercases the host, strips a bracketed IPv6 literal wrapper
// and a single trailing FQDN dot so equivalent spellings share one key.
func canonicalHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && len(host) >= 2 {
		host = host[1 : len(host)-1]
	}
	host = strings.ToLower(host)
	host = strings.TrimSuffix(host, ".")
	return host
}

// canonicalPort normalizes numeric ports (leading zeros removed, range
// checked) and fills the scheme default when the port is absent.
func canonicalPort(portRaw, scheme string) (string, error) {
	if portRaw == "" {
		return defaultPort(scheme), nil
	}
	for i := 0; i < len(portRaw); i++ {
		if portRaw[i] < '0' || portRaw[i] > '9' {
			return "", fmt.Errorf("%w: non-numeric port %q", ErrInvalidTarget, portRaw)
		}
	}
	port, err := strconv.Atoi(portRaw)
	if err != nil || port > 65535 {
		return "", fmt.Errorf("%w: port %q out of range", ErrInvalidTarget, portRaw)
	}
	return strconv.Itoa(port), nil
}

func defaultPort(scheme string) string {
	if scheme == "http" {
		return defaultHTTPPort
	}
	return defaultHTTPSPort
}

// canonicalRule validates and canonicalizes one allow rule.
func canonicalRule(rule AllowRule) (AllowRule, error) {
	host := canonicalHost(rule.Host)
	if host == "" {
		return AllowRule{}, fmt.Errorf("%w: empty host", ErrInvalidRule)
	}
	scheme := strings.ToLower(strings.TrimSpace(rule.Scheme))
	if scheme != "http" && scheme != "https" {
		return AllowRule{}, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidRule, rule.Scheme)
	}
	port, err := canonicalPort(strings.TrimSpace(rule.Port), scheme)
	if err != nil {
		return AllowRule{}, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	return AllowRule{Host: host, Port: port, Scheme: scheme}, nil
}

// preprocessInput mirrors the unconditional stripping of ASCII tab/CR/LF
// and the trimming of leading/trailing C0 control/space that special-scheme
// URL consumers apply before parsing.
func preprocessInput(raw string) string {
	var builder strings.Builder
	builder.Grow(len(raw))
	for _, r := range raw {
		switch r {
		case '\t', '\n', '\r':
			continue
		}
		builder.WriteRune(r)
	}
	return strings.TrimFunc(builder.String(), func(r rune) bool {
		return r <= 0x20 || r == 0x7f
	})
}

// splitScheme returns the URI scheme when the reference starts with a legal
// scheme followed by ':' before any separator.
func splitScheme(value string) (string, string, bool) {
	colon := -1
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == ':' {
			colon = i
			break
		}
		if c == '/' || c == '?' || c == '#' || c == '\\' {
			return "", "", false
		}
	}
	if colon <= 0 || !isASCIIAlpha(value[0]) {
		return "", "", false
	}
	for i := 0; i < colon; i++ {
		c := value[i]
		if !(isASCIIAlpha(c) || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.') {
			return "", "", false
		}
	}
	return value[:colon], value[colon+1:], true
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// splitAuthorityTail splits "authority<tail>" where tail begins at the first
// '/', '?' or '#' terminator (or is empty).
func splitAuthorityTail(rest string) (authority, tail string) {
	q := 0
	for q < len(rest) {
		c := rest[q]
		if c == '/' || c == '?' || c == '#' {
			break
		}
		q++
	}
	return rest[:q], rest[q:]
}

func consumeSlashes(value string) int {
	n := 0
	for n < len(value) && value[n] == '/' {
		n++
	}
	return n
}

// parseAuthority extracts and canonicalizes the host/port of an authority
// component. Every user-information carrying authority and every
// percent-encoded host is rejected: such spellings are exactly the
// normalization-confusion classes the gate must not guess through.
func parseAuthority(authority, scheme string) (host string, port string, ipv6 bool, err error) {
	if authority == "" {
		return "", "", false, fmt.Errorf("%w: empty host", ErrInvalidTarget)
	}
	if strings.ContainsRune(authority, '@') {
		return "", "", false, ErrUserInfoPresent
	}
	if strings.HasPrefix(authority, "[") {
		closeBracket := strings.IndexByte(authority, ']')
		if closeBracket < 0 {
			return "", "", false, fmt.Errorf("%w: missing closing bracket in IPv6 host", ErrInvalidTarget)
		}
		host = authority[1:closeBracket]
		if host == "" || strings.ContainsAny(host, "[]") {
			return "", "", false, fmt.Errorf("%w: malformed IPv6 host", ErrInvalidTarget)
		}
		if strings.Contains(host, "%") {
			return "", "", false, ErrHostAmbiguity
		}
		rest := authority[closeBracket+1:]
		if rest == "" {
			return strings.ToLower(host), defaultPort(scheme), true, nil
		}
		if rest[0] != ':' {
			return "", "", false, fmt.Errorf("%w: malformed host:port", ErrInvalidTarget)
		}
		port, err = canonicalPort(rest[1:], scheme)
		if err != nil {
			return "", "", false, err
		}
		return strings.ToLower(host), port, true, nil
	}
	if c := strings.LastIndexByte(authority, ':'); c >= 0 {
		host = authority[:c]
		if strings.Contains(host, "%") {
			return "", "", false, ErrHostAmbiguity
		}
		port, err = canonicalPort(authority[c+1:], scheme)
		if err != nil {
			return "", "", false, err
		}
		canonical := canonicalHost(host)
		if canonical == "" {
			return "", "", false, fmt.Errorf("%w: empty host after normalization", ErrInvalidTarget)
		}
		return canonical, port, false, nil
	}
	if strings.Contains(authority, "%") {
		return "", "", false, ErrHostAmbiguity
	}
	canonical := canonicalHost(authority)
	if canonical == "" {
		return "", "", false, fmt.Errorf("%w: empty host after normalization", ErrInvalidTarget)
	}
	return canonical, defaultPort(scheme), false, nil
}

func pathOfTail(tail string) string {
	if i := strings.IndexByte(tail, '#'); i >= 0 {
		tail = tail[:i]
	}
	if i := strings.IndexByte(tail, '?'); i >= 0 {
		tail = tail[:i]
	}
	return tail
}

func splitPathSuffix(value string) (pathPart, suffix string) {
	for i := 0; i < len(value); i++ {
		if value[i] == '?' || value[i] == '#' {
			return value[:i], value[i:]
		}
	}
	return value, ""
}

func canonicalNormalized(scheme, host, port string, ipv6 bool, tail string) string {
	var builder strings.Builder
	builder.WriteString(scheme)
	builder.WriteString("://")
	if ipv6 {
		builder.WriteByte('[')
		builder.WriteString(host)
		builder.WriteByte(']')
	} else {
		builder.WriteString(host)
	}
	builder.WriteByte(':')
	builder.WriteString(port)
	if tail == "" {
		builder.WriteByte('/')
	} else {
		builder.WriteString(tail)
	}
	return builder.String()
}

// parseSiteOrigin validates and canonicalizes the configured trust anchor.
func parseSiteOrigin(raw string) (siteOrigin, error) {
	clean := preprocessInput(raw)
	if clean == "" {
		return siteOrigin{}, fmt.Errorf("%w: empty site origin", ErrInvalidConfig)
	}
	scheme, _, ok := splitScheme(clean)
	if !ok {
		return siteOrigin{}, fmt.Errorf("%w: site origin must carry an http or https scheme", ErrInvalidConfig)
	}
	scheme = strings.ToLower(scheme)
	if scheme != "http" && scheme != "https" {
		return siteOrigin{}, fmt.Errorf("%w: site origin scheme must be http or https", ErrInvalidConfig)
	}
	target, err := parseAbsoluteReference(raw, clean, scheme, siteOrigin{})
	if err != nil {
		return siteOrigin{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return siteOrigin{Scheme: target.Scheme, Host: target.Host, Port: target.Port, IPv6: strings.Contains(target.Host, ":")}, nil
}

// normalizeReference resolves one raw location against the pinned site origin
// using special-scheme separator semantics (backslash is a slash) and
// returns the canonical security triple.
func normalizeReference(raw string, base siteOrigin, maxURLLength int) (Target, error) {
	target := Target{Raw: raw}
	if len(raw) > maxURLLength {
		return target, ErrTargetTooLong
	}
	clean := preprocessInput(raw)
	if clean == "" {
		return target, fmt.Errorf("%w: empty target", ErrInvalidTarget)
	}
	if scheme, _, ok := splitScheme(clean); ok {
		scheme = strings.ToLower(scheme)
		if scheme != "http" && scheme != "https" {
			return target, fmt.Errorf("%w: unsupported scheme %q", ErrBadScheme, scheme)
		}
		return parseAbsoluteReference(raw, clean, scheme, base)
	}
	return parseRelativeReference(raw, clean, base)
}

func parseAbsoluteReference(raw, clean, scheme string, base siteOrigin) (Target, error) {
	// For http/https (special schemes) backslashes are separator equivalents
	// of '/'; normalizing before authority extraction closes the
	// protocol-relative/backslash parser-confusion class.
	normalized := strings.ReplaceAll(clean, "\\", "/")
	colon := strings.IndexByte(normalized, ':')
	rest := normalized[colon+1:]
	slashes := consumeSlashes(rest)
	if slashes >= 2 {
		authority, tail := splitAuthorityTail(rest[slashes:])
		host, port, ipv6, err := parseAuthority(authority, scheme)
		if err != nil {
			return Target{Raw: raw}, err
		}
		return Target{
			Raw:        raw,
			Normalized: canonicalNormalized(scheme, host, port, ipv6, tail),
			Scheme:     scheme,
			Host:       host,
			Port:       port,
			Path:       pathOfTail(tail),
		}, nil
	}
	// Fewer than two separator characters cannot introduce an authority in
	// a same-scheme special-scheme reference: "https:/host" and
	// "https:host" are resolved as paths on the pinned origin by WHATWG and
	// by net/url reference resolution. When the explicit scheme differs from
	// the trust anchor, keep authority extraction so the apparent host token
	// is still judged (and denied) instead of being silently inherited.
	if scheme == base.Scheme {
		host, port, ipv6 := base.Host, base.Port, base.IPv6
		var tail string
		if slashes == 1 {
			tail = rest
		} else {
			pathPart, suffix := splitPathSuffix(rest)
			tail = path.Clean("/"+pathPart) + suffix
		}
		return Target{
			Raw:        raw,
			Normalized: canonicalNormalized(scheme, host, port, ipv6, tail),
			Scheme:     scheme,
			Host:       host,
			Port:       port,
			Path:       pathOfTail(tail),
		}, nil
	}
	if slashes == 0 {
		return Target{Raw: raw}, fmt.Errorf("%w: %q has no authority separator", ErrInvalidTarget, raw)
	}
	authority, tail := splitAuthorityTail(rest[slashes:])
	host, port, ipv6, err := parseAuthority(authority, scheme)
	if err != nil {
		return Target{Raw: raw}, err
	}
	return Target{
		Raw:        raw,
		Normalized: canonicalNormalized(scheme, host, port, ipv6, tail),
		Scheme:     scheme,
		Host:       host,
		Port:       port,
		Path:       pathOfTail(tail),
	}, nil
}

func parseRelativeReference(raw, clean string, base siteOrigin) (Target, error) {
	normalized := strings.ReplaceAll(clean, "\\", "/")
	scheme := base.Scheme
	host := base.Host
	port := base.Port
	ipv6 := base.IPv6
	var tail string
	switch {
	case strings.HasPrefix(normalized, "//"):
		// Network-path reference: the authority comes from the location, so
		// mixed introducers such as "//", "/\\", "\\/" and "\\\\" all land
		// here after backslash normalization.
		remainder := normalized[2:]
		extraSlashes := consumeSlashes(remainder)
		authority, authorityTail := splitAuthorityTail(remainder[extraSlashes:])
		parsedHost, parsedPort, parsedIPv6, err := parseAuthority(authority, scheme)
		if err != nil {
			return Target{Raw: raw}, err
		}
		host, port, ipv6 = parsedHost, parsedPort, parsedIPv6
		tail = authorityTail
	case strings.HasPrefix(normalized, "/"):
		tail = normalized
	case strings.HasPrefix(normalized, "?") || strings.HasPrefix(normalized, "#"):
		tail = normalized
	default:
		pathPart, suffix := splitPathSuffix(normalized)
		resolvedPath := path.Clean("/" + pathPart)
		tail = resolvedPath + suffix
	}
	return Target{
		Raw:        raw,
		Normalized: canonicalNormalized(scheme, host, port, ipv6, tail),
		Scheme:     scheme,
		Host:       host,
		Port:       port,
		Path:       pathOfTail(tail),
	}, nil
}

// matchTarget judges the canonical triple against one immutable snapshot.
// It returns the precise rejection reason so verification can attribute a
// miss to host, port or scheme checking.
func matchTarget(target Target, snapshot *allowSnapshot) (bool, string) {
	if _, ok := snapshot.Index[ruleKey(target.Scheme, target.Host, target.Port)]; ok {
		return true, ReasonAllowed
	}
	hostSeen := false
	schemeMismatch := false
	portMismatch := false
	for _, rule := range snapshot.Rules {
		if rule.Host != target.Host {
			continue
		}
		hostSeen = true
		if rule.Scheme != target.Scheme {
			schemeMismatch = true
			continue
		}
		if rule.Port != target.Port {
			portMismatch = true
		}
	}
	if !hostSeen {
		return false, ReasonHostDenied
	}
	if schemeMismatch {
		return false, ReasonSchemeDenied
	}
	if portMismatch {
		return false, ReasonPortDenied
	}
	return false, ReasonHostDenied
}

func hopReasonForError(err error) string {
	switch {
	case errors.Is(err, ErrTargetTooLong):
		return ReasonTargetTooLong
	case errors.Is(err, ErrHostAmbiguity):
		return ReasonHostAmbiguity
	case errors.Is(err, ErrUserInfoPresent):
		return ReasonUserInfo
	case errors.Is(err, ErrBadScheme):
		return ReasonBadScheme
	default:
		return ReasonBadTarget
	}
}
