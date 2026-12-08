package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sync"
)

// Errors reported while inspecting request framing.
var (
	ErrInvalidRequest          = errors.New("invalid request")
	ErrAmbiguousFraming        = errors.New("content-length and transfer-encoding are both present")
	ErrContentLengthConflict   = errors.New("content-length headers disagree")
	ErrInvalidContentLength    = errors.New("invalid content-length")
	ErrInvalidTransferEncoding = errors.New("invalid transfer-encoding")
	ErrChunkExtension          = errors.New("chunk extension is not allowed")
	ErrHeaderControl           = errors.New("header contains a control character")
	ErrHeaderTooLarge          = errors.New("header section is too large")
	ErrTooManyHeaders          = errors.New("too many headers")
	ErrBodyTooLarge            = errors.New("request body is too large")
	ErrInvalidMethod           = errors.New("invalid method token")
	ErrInvalidTarget           = errors.New("invalid request target")
	ErrBadSnapshot             = errors.New("malformed snapshot")
)

// SmugglingConfig carries the framing limits applied before a request reaches
// the backend.
type SmugglingConfig struct {
	MaxHeaderBytes       int
	MaxHeaders           int
	MaxBodyBytes         int64
	AllowChunkExtensions bool
}

// SmugglingRequest is one request as seen by the front proxy.
type SmugglingRequest struct {
	Method  string
	Target  string
	Version string
	Headers [][2]string
	Body    []byte
}

// SmugglingAction is the normalized inspection outcome.
type SmugglingAction string

const (
	SmugglingAccept SmugglingAction = "accept"
	SmugglingReject SmugglingAction = "reject"
)

// SmugglingDecision reports the outcome and the normalized framing.
type SmugglingDecision struct {
	Action        SmugglingAction
	Reason        string
	ContentLength int64
	Chunked       bool
}

// SmugglingStats reports inspection counters.
type SmugglingStats struct {
	Inspected int
	Accepted  int
	Rejected  int
	Resets    int
}

// RequestSmugglingGate inspects request boundaries before forwarding.
type RequestSmugglingGate struct {
	cfg   SmugglingConfig
	stats SmugglingStats
	mu    sync.Mutex
}

// NewRequestSmugglingGate builds an empty gate with the supplied limits.
func NewRequestSmugglingGate(cfg SmugglingConfig) *RequestSmugglingGate {
	return &RequestSmugglingGate{cfg: cfg}
}

// Config returns the configured framing limits.
func (g *RequestSmugglingGate) Config() SmugglingConfig {
	return g.cfg
}

// Inspect validates one request and returns the normalized framing or a
// rejection reason. Accepted requests may be forwarded; rejected requests must
// close the connection.
//
// The inspection order is deliberate: header structure and limits are checked
// before any framing interpretation, and a simultaneous Content-Length /
// Transfer-Encoding pair is rejected before either value is trusted. This is
// what prevents a front proxy and a backend from disagreeing about a boundary
// split between two pipelined requests.
func (g *RequestSmugglingGate) Inspect(req SmugglingRequest) (SmugglingDecision, error) {
	decision, err := g.inspect(req)

	g.mu.Lock()
	g.stats.Inspected++
	if err == nil {
		g.stats.Accepted++
	} else {
		g.stats.Rejected++
	}
	g.mu.Unlock()

	if err != nil {
		return SmugglingDecision{
			Action: SmugglingReject,
			Reason: err.Error(),
		}, err
	}
	decision.Action = SmugglingAccept
	return decision, nil
}

func (g *RequestSmugglingGate) inspect(req SmugglingRequest) (SmugglingDecision, error) {
	if !validMethod(req.Method) {
		return SmugglingDecision{}, ErrInvalidMethod
	}
	if req.Version != "HTTP/1.1" && req.Version != "HTTP/1.0" {
		return SmugglingDecision{}, ErrInvalidRequest
	}
	if _, err := g.NormalizeTarget(req.Target); err != nil {
		return SmugglingDecision{}, err
	}
	if err := g.ValidateHeaders(req.Headers); err != nil {
		return SmugglingDecision{}, err
	}

	var (
		contentLength int64
		haveCL        bool
		haveTE        bool
	)

	// First pass: detect the two framing headers and their values. No copies
	// of header names or values are made.
	for i := range req.Headers {
		name := req.Headers[i][0]
		switch {
		case asciiEqualFold(name, "content-length"):
			haveCL = true
		case asciiEqualFold(name, "transfer-encoding"):
			haveTE = true
		}
	}

	// A request carrying both framings is ambiguous regardless of the values.
	if haveCL && haveTE {
		return SmugglingDecision{}, ErrAmbiguousFraming
	}

	if haveCL {
		value, err := g.parseContentLengthHeaders(req.Headers)
		if err != nil {
			return SmugglingDecision{}, err
		}
		contentLength = value

		if exceedsBodyLimit(g.cfg.MaxBodyBytes, contentLength) || exceedsBodyLimit(g.cfg.MaxBodyBytes, int64(len(req.Body))) {
			return SmugglingDecision{}, ErrBodyTooLarge
		}

		// An empty or partial body is accepted because the gate may be called
		// before the body is fully available. Bytes beyond the declared
		// boundary are never acceptable: they would be a second request or a
		// smuggled suffix.
		if int64(len(req.Body)) > contentLength {
			return SmugglingDecision{}, ErrInvalidRequest
		}
		return SmugglingDecision{ContentLength: contentLength}, nil
	}

	if haveTE {
		chunked, err := g.parseTransferEncodingHeaders(req.Headers)
		if err != nil {
			return SmugglingDecision{}, err
		}
		if !chunked {
			return SmugglingDecision{}, ErrInvalidTransferEncoding
		}
		if req.Version == "HTTP/1.0" {
			return SmugglingDecision{}, ErrInvalidTransferEncoding
		}

		// As with Content-Length, an absent body means the framing declaration
		// is valid but the payload has not been supplied yet.
		if len(req.Body) == 0 {
			return SmugglingDecision{Chunked: true}, nil
		}

		total, err := g.parseChunkedBody(req.Body)
		if err != nil {
			// A body that is already over the configured limit is reported as
			// such even if its chunk syntax is malformed. This keeps the
			// limit check independent of parser progress.
			if exceedsBodyLimit(g.cfg.MaxBodyBytes, int64(len(req.Body))) {
				return SmugglingDecision{}, ErrBodyTooLarge
			}
			return SmugglingDecision{}, err
		}
		if exceedsBodyLimit(g.cfg.MaxBodyBytes, total) {
			return SmugglingDecision{}, ErrBodyTooLarge
		}
		return SmugglingDecision{Chunked: true}, nil
	}

	// No declared framing means there must be no body bytes. A non-empty
	// body here is a boundary ambiguity and must close the connection.
	if len(req.Body) > 0 {
		if exceedsBodyLimit(g.cfg.MaxBodyBytes, int64(len(req.Body))) {
			return SmugglingDecision{}, ErrBodyTooLarge
		}
		return SmugglingDecision{}, ErrInvalidRequest
	}
	return SmugglingDecision{}, nil
}

// ValidateHeaders checks header count, total size and control characters.
// The scan is byte-oriented and does not allocate proportional to a header
// value, so an oversized header is rejected after at most a bounded scan and
// never by growing a buffer.
func (g *RequestSmugglingGate) ValidateHeaders(headers [][2]string) error {
	if g.cfg.MaxHeaders > 0 && len(headers) > g.cfg.MaxHeaders {
		return ErrTooManyHeaders
	}

	used := 0
	for i := range headers {
		name, value := headers[i][0], headers[i][1]

		if len(name) == 0 {
			return ErrInvalidRequest
		}

		// Account for the name, the value, the colon/space separator and the
		// terminating CRLF. The size check runs before the byte scan so an
		// attacker-supplied multi-megabyte field is rejected without walking
		// (and certainly without copying) its contents.
		lineBytes := len(name) + len(value) + 4
		if g.cfg.MaxHeaderBytes > 0 {
			if used >= g.cfg.MaxHeaderBytes || lineBytes > g.cfg.MaxHeaderBytes-used {
				return ErrHeaderTooLarge
			}
		}
		used += lineBytes

		for j := 0; j < len(name); j++ {
			c := name[j]
			if c < 0x20 || c == 0x7f {
				return ErrHeaderControl
			}
			if !isTokenChar(c) {
				return ErrInvalidRequest
			}
		}
		for j := 0; j < len(value); j++ {
			c := value[j]
			if (c < 0x20 && c != '\t') || c == 0x7f {
				return ErrHeaderControl
			}
		}
	}
	return nil
}

// ParseContentLength parses all content-length values and requires them to
// agree on one non-negative integer. Values may be split across repeated
// headers or comma-separated within one field value.
func (g *RequestSmugglingGate) ParseContentLength(values []string) (int64, error) {
	if len(values) == 0 {
		return 0, ErrInvalidContentLength
	}

	var (
		first   int64
		haveOne bool
	)

	for i := range values {
		value := values[i]
		start := 0
		for {
			// OWS around a comma-separated element.
			for start < len(value) && isOWS(value[start]) {
				start++
			}
			end := start
			for end < len(value) && value[end] != ',' {
				end++
			}
			trimEnd := end
			for trimEnd > start && isOWS(value[trimEnd-1]) {
				trimEnd--
			}
			if start == trimEnd {
				return 0, ErrInvalidContentLength
			}
			n, err := parseDecimal(value[start:trimEnd])
			if err != nil {
				return 0, err
			}
			if !haveOne {
				first = n
				haveOne = true
			} else if n != first {
				return 0, ErrContentLengthConflict
			}
			if end == len(value) {
				break
			}
			start = end + 1
		}
	}
	return first, nil
}

// ParseTransferEncoding requires transfer-encoding to be exactly one chunked
// coding.
func (g *RequestSmugglingGate) ParseTransferEncoding(values []string) (bool, error) {
	if len(values) == 0 {
		return false, ErrInvalidTransferEncoding
	}

	seenChunked := false
	for i := range values {
		value := values[i]
		start := 0
		for {
			for start < len(value) && isOWS(value[start]) {
				start++
			}
			end := start
			for end < len(value) && value[end] != ',' {
				end++
			}
			trimEnd := end
			for trimEnd > start && isOWS(value[trimEnd-1]) {
				trimEnd--
			}
			if start == trimEnd {
				return false, ErrInvalidTransferEncoding
			}
			if !asciiEqualFold(value[start:trimEnd], "chunked") {
				return false, ErrInvalidTransferEncoding
			}
			if seenChunked {
				return false, ErrInvalidTransferEncoding
			}
			seenChunked = true
			if end == len(value) {
				break
			}
			start = end + 1
		}
	}
	if !seenChunked {
		return false, ErrInvalidTransferEncoding
	}
	return true, nil
}

// NormalizeTarget checks the request target and returns its normalized form.
// Legal origin-form targets are returned byte-for-byte; no percent-decoding,
// slash collapsing or dot-segment rewriting is performed, because such
// rewriting changes the meaning the backend will observe.
func (g *RequestSmugglingGate) NormalizeTarget(target string) (string, error) {
	if target == "" {
		return "", ErrInvalidTarget
	}
	for i := 0; i < len(target); i++ {
		c := target[i]
		if c <= 0x20 || c == 0x7f {
			return "", ErrInvalidTarget
		}
	}
	if target == "*" {
		return target, nil
	}

	if target[0] == '/' {
		if target[0] == '/' && len(target) > 1 && target[1] == '/' {
			// Origin-form paths may legitimately start with two slashes in
			// some applications. Preserve them; changing the value would
			// rewrite the request.
		}
		if err := validatePercentAndFragment(target); err != nil {
			return "", err
		}
		return target, nil
	}

	// absolute-form: scheme "://" authority [path] [?query]
	lowerScheme := 0
	for lowerScheme < len(target) && target[lowerScheme] != ':' {
		lowerScheme++
	}
	if lowerScheme > 0 && lowerScheme+2 < len(target) && target[lowerScheme+1] == '/' && target[lowerScheme+2] == '/' {
		authorityStart := lowerScheme + 3
		authorityEnd := authorityStart
		for authorityEnd < len(target) && target[authorityEnd] != '/' && target[authorityEnd] != '?' {
			authorityEnd++
		}
		if authorityEnd == authorityStart {
			return "", ErrInvalidTarget
		}
		if err := validatePercentAndFragment(target); err != nil {
			return "", err
		}
		return target, nil
	}

	// authority-form (CONNECT): host:port. It is kept byte-for-byte.
	colon := -1
	for i := 0; i < len(target); i++ {
		if target[i] == ':' {
			colon = i
			break
		}
		if target[i] == '/' || target[i] == '?' || target[i] == '#' {
			return "", ErrInvalidTarget
		}
	}
	if colon > 0 && colon+1 < len(target) {
		for i := colon + 1; i < len(target); i++ {
			c := target[i]
			if c < '0' || c > '9' {
				return "", ErrInvalidTarget
			}
		}
		return target, nil
	}

	return "", ErrInvalidTarget
}

func validatePercentAndFragment(target string) error {
	for i := 0; i < len(target); i++ {
		switch target[i] {
		case '#':
			return ErrInvalidTarget
		case '%':
			if i+2 >= len(target) || !isHex(target[i+1]) || !isHex(target[i+2]) {
				return ErrInvalidTarget
			}
			i += 2
		}
	}
	return nil
}

// Stats reports inspection counters.
func (g *RequestSmugglingGate) Stats() SmugglingStats {
	g.mu.Lock()
	stats := g.stats
	g.mu.Unlock()
	return stats
}

// Reset clears the inspection counters.
func (g *RequestSmugglingGate) Reset() {
	g.mu.Lock()
	resets := g.stats.Resets + 1
	g.stats = SmugglingStats{Resets: resets}
	g.mu.Unlock()
}

const (
	snapshotMagic  = "RSG1"
	snapshotHeader = len(snapshotMagic) + 4*8
	snapshotSize   = snapshotHeader + 4
)

// Snapshot exports the inspection counters.
func (g *RequestSmugglingGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	stats := g.stats
	g.mu.Unlock()

	data := make([]byte, snapshotSize)
	copy(data, snapshotMagic)
	binary.BigEndian.PutUint64(data[4:12], uint64(stats.Inspected))
	binary.BigEndian.PutUint64(data[12:20], uint64(stats.Accepted))
	binary.BigEndian.PutUint64(data[20:28], uint64(stats.Rejected))
	binary.BigEndian.PutUint64(data[28:36], uint64(stats.Resets))
	binary.BigEndian.PutUint32(data[36:40], crc32.ChecksumIEEE(data[:snapshotHeader]))
	return data, nil
}

// Restore replaces the inspection counters from a snapshot.
func (g *RequestSmugglingGate) Restore(data []byte) error {
	if len(data) != snapshotSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	if binary.BigEndian.Uint32(data[snapshotHeader:]) != crc32.ChecksumIEEE(data[:snapshotHeader]) {
		return ErrBadSnapshot
	}

	inspected := binary.BigEndian.Uint64(data[4:12])
	accepted := binary.BigEndian.Uint64(data[12:20])
	rejected := binary.BigEndian.Uint64(data[20:28])
	resets := binary.BigEndian.Uint64(data[28:36])

	// The counters produced by this gate always satisfy this relation. Refuse
	// snapshots that violate it instead of installing impossible state.
	if accepted+rejected != inspected {
		return ErrBadSnapshot
	}
	if int64(inspected) < 0 || int64(accepted) < 0 || int64(rejected) < 0 || int64(resets) < 0 {
		return ErrBadSnapshot
	}

	stats := SmugglingStats{
		Inspected: int(inspected),
		Accepted:  int(accepted),
		Rejected:  int(rejected),
		Resets:    int(resets),
	}
	g.mu.Lock()
	g.stats = stats
	g.mu.Unlock()
	return nil
}

func (g *RequestSmugglingGate) parseContentLengthHeaders(headers [][2]string) (int64, error) {
	var first int64
	have := false
	for i := range headers {
		if !asciiEqualFold(headers[i][0], "content-length") {
			continue
		}
		value := headers[i][1]
		start := 0
		for {
			for start < len(value) && isOWS(value[start]) {
				start++
			}
			end := start
			for end < len(value) && value[end] != ',' {
				end++
			}
			trimEnd := end
			for trimEnd > start && isOWS(value[trimEnd-1]) {
				trimEnd--
			}
			if start == trimEnd {
				return 0, ErrInvalidContentLength
			}
			n, err := parseDecimal(value[start:trimEnd])
			if err != nil {
				return 0, err
			}
			if !have {
				first = n
				have = true
			} else if n != first {
				return 0, ErrContentLengthConflict
			}
			if end == len(value) {
				break
			}
			start = end + 1
		}
	}
	if !have {
		return 0, ErrInvalidContentLength
	}
	return first, nil
}

func (g *RequestSmugglingGate) parseTransferEncodingHeaders(headers [][2]string) (bool, error) {
	seen := false
	for i := range headers {
		if !asciiEqualFold(headers[i][0], "transfer-encoding") {
			continue
		}
		value := headers[i][1]
		start := 0
		for {
			for start < len(value) && isOWS(value[start]) {
				start++
			}
			end := start
			for end < len(value) && value[end] != ',' {
				end++
			}
			trimEnd := end
			for trimEnd > start && isOWS(value[trimEnd-1]) {
				trimEnd--
			}
			if start == trimEnd || !asciiEqualFold(value[start:trimEnd], "chunked") || seen {
				return false, ErrInvalidTransferEncoding
			}
			seen = true
			if end == len(value) {
				break
			}
			start = end + 1
		}
	}
	if !seen {
		return false, ErrInvalidTransferEncoding
	}
	return true, nil
}

// parseChunkedBody validates the complete chunk stream. It returns the total
// decoded body size. The parser never grows a buffer: it walks indexes into
// the supplied slice and rejects as soon as a boundary or control byte is
// invalid.
func (g *RequestSmugglingGate) parseChunkedBody(body []byte) (int64, error) {
	var total int64
	i := 0
	for {
		lineStart := i
		for i < len(body) && body[i] != '\r' && body[i] != '\n' {
			i++
		}
		if i >= len(body) {
			return 0, ErrInvalidRequest
		}
		if body[i] != '\r' || i+1 >= len(body) || body[i+1] != '\n' {
			return 0, ErrInvalidRequest
		}
		line := body[lineStart:i]
		i += 2

		size, hasExtension, err := parseChunkSizeLine(line, g.cfg.AllowChunkExtensions)
		if err != nil {
			return 0, err
		}
		if hasExtension && !g.cfg.AllowChunkExtensions {
			return 0, ErrChunkExtension
		}

		if size == 0 {
			// The last chunk is followed by an optional trailer section and a
			// final empty line. Any bytes after that would belong to another
			// request and must not be accepted as part of this body.
			if err := g.validateTrailers(body, &i, total); err != nil {
				return 0, err
			}
			if i != len(body) {
				return 0, ErrInvalidRequest
			}
			return total, nil
		}

		if exceedsBodyLimit(g.cfg.MaxBodyBytes, total) || size > g.cfg.MaxBodyBytes-total && g.cfg.MaxBodyBytes > 0 {
			return 0, ErrBodyTooLarge
		}
		if total > maxInt64-size {
			return 0, ErrInvalidRequest
		}

		// The chunk data and its terminating CRLF must be present in full.
		remaining := int64(len(body) - i)
		if size > remaining-2 {
			return 0, ErrInvalidRequest
		}
		dataEnd := i + int(size)
		if body[dataEnd] != '\r' || body[dataEnd+1] != '\n' {
			return 0, ErrInvalidRequest
		}
		i = dataEnd + 2
		total += size
	}
}

func (g *RequestSmugglingGate) validateTrailers(body []byte, i *int, total int64) error {
	trailerCount := 0
	used := 0
	for {
		if *i >= len(body) {
			return ErrInvalidRequest
		}
		lineStart := *i
		for *i < len(body) && body[*i] != '\r' && body[*i] != '\n' {
			*i++
		}
		if *i >= len(body) || body[*i] != '\r' || *i+1 >= len(body) || body[*i+1] != '\n' {
			return ErrInvalidRequest
		}
		line := body[lineStart:*i]
		*i += 2

		if len(line) == 0 {
			return nil
		}
		trailerCount++
		if g.cfg.MaxHeaders > 0 && trailerCount > g.cfg.MaxHeaders {
			return ErrTooManyHeaders
		}

		colon := -1
		for j := 0; j < len(line); j++ {
			if line[j] == ':' {
				colon = j
				break
			}
		}
		if colon <= 0 {
			return ErrInvalidRequest
		}
		name := line[:colon]
		for j := 0; j < len(name); j++ {
			c := name[j]
			if c < 0x20 || c == 0x7f {
				return ErrHeaderControl
			}
			if !isTokenChar(c) {
				return ErrInvalidRequest
			}
		}
		if asciiEqualFoldBytes(name, "content-length") || asciiEqualFoldBytes(name, "transfer-encoding") {
			return ErrInvalidRequest
		}
		value := line[colon+1:]
		for len(value) > 0 && isOWS(value[0]) {
			value = value[1:]
		}
		for j := 0; j < len(value); j++ {
			c := value[j]
			if (c < 0x20 && c != '\t') || c == 0x7f {
				return ErrHeaderControl
			}
		}
		lineBytes := len(line) + 2
		if g.cfg.MaxHeaderBytes > 0 {
			if lineBytes > g.cfg.MaxHeaderBytes-used {
				return ErrHeaderTooLarge
			}
		}
		used += lineBytes
	}
}

func parseChunkSizeLine(line []byte, allowExtensions bool) (int64, bool, error) {
	if len(line) == 0 {
		return 0, false, ErrInvalidRequest
	}
	i := 0
	var size int64
	digits := 0
	for i < len(line) && isHex(line[i]) {
		v := hexValue(line[i])
		if size > (maxInt64-v)/16 {
			return 0, false, ErrInvalidRequest
		}
		size = size*16 + v
		digits++
		i++
	}
	if digits == 0 {
		return 0, false, ErrInvalidRequest
	}
	if i == len(line) {
		return size, false, nil
	}
	if line[i] != ';' {
		return 0, false, ErrInvalidRequest
	}
	if !allowExtensions {
		return 0, true, nil
	}
	if err := validateChunkExtensions(line[i:]); err != nil {
		return 0, true, err
	}
	return size, true, nil
}

func validateChunkExtensions(ext []byte) error {
	if len(ext) == 0 || ext[0] != ';' {
		return ErrInvalidRequest
	}
	i := 0
	for i < len(ext) {
		if ext[i] != ';' {
			return ErrChunkExtension
		}
		i++
		for i < len(ext) && isOWS(ext[i]) {
			i++
		}
		nameStart := i
		for i < len(ext) && isTokenChar(ext[i]) {
			i++
		}
		if i == nameStart {
			return ErrChunkExtension
		}
		for i < len(ext) && isOWS(ext[i]) {
			i++
		}
		if i < len(ext) && ext[i] == '=' {
			i++
			for i < len(ext) && isOWS(ext[i]) {
				i++
			}
			if i >= len(ext) {
				return ErrChunkExtension
			}
			if ext[i] == '"' {
				i++
				closed := false
				for i < len(ext) {
					c := ext[i]
					if c == '"' {
						i++
						closed = true
						break
					}
					if c == '\\' {
						i++
						if i >= len(ext) {
							return ErrChunkExtension
						}
						c = ext[i]
					}
					if isControlByte(c) {
						return ErrChunkExtension
					}
					i++
				}
				if !closed {
					return ErrChunkExtension
				}
			} else {
				valueStart := i
				for i < len(ext) && isTokenChar(ext[i]) {
					i++
				}
				if i == valueStart {
					return ErrChunkExtension
				}
			}
		}
		for i < len(ext) && isOWS(ext[i]) {
			i++
		}
		if i < len(ext) && ext[i] != ';' {
			return ErrChunkExtension
		}
	}
	return nil
}

func validMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		c := method[i]
		if c < 0x21 || c == 0x7f {
			return false
		}
		if c >= 'a' && c <= 'z' {
			// Methods are case-sensitive and the canonical form used by
			// frontends and backends is uppercase. Accepting mixed case is
			// what lets the same request line be routed twice.
			return false
		}
		if !isTokenChar(c) {
			return false
		}
	}
	return true
}

func parseDecimal(value string) (int64, error) {
	if len(value) == 0 {
		return 0, ErrInvalidContentLength
	}
	var n int64
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < '0' || c > '9' {
			return 0, ErrInvalidContentLength
		}
		d := int64(c - '0')
		if n > (maxInt64-d)/10 {
			return 0, ErrInvalidContentLength
		}
		n = n*10 + d
	}
	return n, nil
}

func exceedsBodyLimit(limit int64, value int64) bool {
	return limit > 0 && value > limit
}

const maxInt64 = int64(^uint64(0) >> 1)

func isOWS(c byte) bool {
	return c == ' ' || c == '\t'
}

func isControlByte(c byte) bool {
	return c < 0x20 || c == 0x7f
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexValue(c byte) int64 {
	switch {
	case c >= '0' && c <= '9':
		return int64(c - '0')
	case c >= 'a' && c <= 'f':
		return int64(c-'a') + 10
	default:
		return int64(c-'A') + 10
	}
}

func isTokenChar(c byte) bool {
	switch {
	case c >= 'A' && c <= 'Z':
		return true
	case c >= 'a' && c <= 'z':
		return true
	case c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

func asciiEqualFoldBytes(a []byte, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}
