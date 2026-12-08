package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch67-go-safety-vuln-02"
)

func newSmugglingGate(t *testing.T) *impl.RequestSmugglingGate {
	t.Helper()
	return impl.NewRequestSmugglingGate(impl.SmugglingConfig{
		MaxHeaderBytes:       1024,
		MaxHeaders:           8,
		MaxBodyBytes:         1024,
		AllowChunkExtensions: false,
	})
}

func baseRequest() impl.SmugglingRequest {
	return impl.SmugglingRequest{Method: "POST", Target: "/items", Version: "HTTP/1.1"}
}

func TestConfigAndSimpleAccept(t *testing.T) {
	cfg := impl.SmugglingConfig{MaxHeaderBytes: 1024, MaxHeaders: 8, MaxBodyBytes: 1024}
	g := impl.NewRequestSmugglingGate(cfg)
	if got := g.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	decision, err := g.Inspect(baseRequest())
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if decision.Action != impl.SmugglingAccept || decision.ContentLength != 0 || decision.Chunked {
		t.Fatalf("decision = %+v, want accepted without a body", decision)
	}
	stats := g.Stats()
	if stats.Inspected != 1 || stats.Accepted != 1 || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want one accepted inspection", stats)
	}
}

func TestAmbiguousFramingRejected(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"Content-Length", "5"}, {"Transfer-Encoding", "chunked"}}
	decision, err := g.Inspect(req)
	if !errors.Is(err, impl.ErrAmbiguousFraming) {
		t.Fatalf("ambiguous framing error = %v, want ErrAmbiguousFraming", err)
	}
	if decision.Action != impl.SmugglingReject {
		t.Fatalf("decision action = %q, want reject", decision.Action)
	}
}

func TestDuplicateContentLengthEqualAccepted(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"Content-Length", "5"}, {"content-length", "5"}}
	decision, err := g.Inspect(req)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if decision.ContentLength != 5 || decision.Chunked {
		t.Fatalf("decision = %+v, want content length 5", decision)
	}
}

func TestDuplicateContentLengthMismatchRejected(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"Content-Length", "5"}, {"Content-Length", "6"}}
	if _, err := g.Inspect(req); !errors.Is(err, impl.ErrContentLengthConflict) {
		t.Fatalf("mismatched lengths error = %v, want ErrContentLengthConflict", err)
	}
}

func TestInvalidContentLengthRejected(t *testing.T) {
	g := newSmugglingGate(t)
	for _, value := range []string{"-1", "abc", ""} {
		if _, err := g.ParseContentLength([]string{value}); !errors.Is(err, impl.ErrInvalidContentLength) {
			t.Fatalf("ParseContentLength(%q) error = %v, want ErrInvalidContentLength", value, err)
		}
	}
}

func TestTransferEncodingMustBeChunked(t *testing.T) {
	g := newSmugglingGate(t)
	for _, value := range []string{"gzip", "chunked, gzip", "identity"} {
		if _, err := g.ParseTransferEncoding([]string{value}); !errors.Is(err, impl.ErrInvalidTransferEncoding) {
			t.Fatalf("ParseTransferEncoding(%q) error = %v, want ErrInvalidTransferEncoding", value, err)
		}
	}
}

func TestMultipleTransferEncodingRejected(t *testing.T) {
	g := newSmugglingGate(t)
	if _, err := g.ParseTransferEncoding([]string{"chunked", "chunked"}); !errors.Is(err, impl.ErrInvalidTransferEncoding) {
		t.Fatalf("duplicate chunked error = %v, want ErrInvalidTransferEncoding", err)
	}
}

func TestChunkExtensionDisallowed(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"Transfer-Encoding", "chunked"}}
	req.Body = []byte("5;ext=1\r\nhello\r\n0\r\n\r\n")
	if _, err := g.Inspect(req); !errors.Is(err, impl.ErrChunkExtension) {
		t.Fatalf("chunk extension error = %v, want ErrChunkExtension", err)
	}
	control := "5;ext=\x00\r\nhello\r\n0\r\n\r\n"
	req.Body = []byte(control)
	if _, err := g.Inspect(req); !errors.Is(err, impl.ErrChunkExtension) {
		t.Fatalf("chunk extension control error = %v, want ErrChunkExtension", err)
	}
}

func TestChunkExtensionAllowed(t *testing.T) {
	g := impl.NewRequestSmugglingGate(impl.SmugglingConfig{MaxHeaderBytes: 1024, MaxHeaders: 8, MaxBodyBytes: 1024, AllowChunkExtensions: true})
	req := baseRequest()
	req.Headers = [][2]string{{"Transfer-Encoding", "chunked"}}
	req.Body = []byte("5;ext=1\r\nhello\r\n0\r\n\r\n")
	decision, err := g.Inspect(req)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if !decision.Chunked || decision.ContentLength != 0 {
		t.Fatalf("decision = %+v, want chunked with no declared length", decision)
	}
}

func TestHeaderControlCharacterRejected(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"X-Test", "a\r\nb"}}
	if err := g.ValidateHeaders(req.Headers); !errors.Is(err, impl.ErrHeaderControl) {
		t.Fatalf("header value control error = %v, want ErrHeaderControl", err)
	}
	req.Headers = [][2]string{{"Bad\nName", "ok"}}
	if err := g.ValidateHeaders(req.Headers); !errors.Is(err, impl.ErrHeaderControl) {
		t.Fatalf("header name control error = %v, want ErrHeaderControl", err)
	}
}

func TestHeaderLimits(t *testing.T) {
	g := newSmugglingGate(t)
	many := make([][2]string, 9)
	for i := range many {
		many[i] = [2]string{"X-Test", "v"}
	}
	if err := g.ValidateHeaders(many); !errors.Is(err, impl.ErrTooManyHeaders) {
		t.Fatalf("too many headers error = %v, want ErrTooManyHeaders", err)
	}
	large := [][2]string{{"X-Test", strings.Repeat("v", 1100)}}
	if err := g.ValidateHeaders(large); !errors.Is(err, impl.ErrHeaderTooLarge) {
		t.Fatalf("large header error = %v, want ErrHeaderTooLarge", err)
	}
}

func TestBodyTooLarge(t *testing.T) {
	g := newSmugglingGate(t)
	req := baseRequest()
	req.Headers = [][2]string{{"Transfer-Encoding", "chunked"}}
	req.Body = []byte(strings.Repeat("a", 1100))
	if _, err := g.Inspect(req); !errors.Is(err, impl.ErrBodyTooLarge) {
		t.Fatalf("large body error = %v, want ErrBodyTooLarge", err)
	}
}

func TestMethodAndTargetValidation(t *testing.T) {
	g := newSmugglingGate(t)
	badMethod := baseRequest()
	badMethod.Method = "GE T"
	if _, err := g.Inspect(badMethod); !errors.Is(err, impl.ErrInvalidMethod) {
		t.Fatalf("bad method error = %v, want ErrInvalidMethod", err)
	}
	badTarget := baseRequest()
	badTarget.Target = "items"
	if _, err := g.Inspect(badTarget); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("bad target error = %v, want ErrInvalidTarget", err)
	}
	normalized, err := g.NormalizeTarget("/items")
	if err != nil {
		t.Fatalf("NormalizeTarget failed: %v", err)
	}
	if normalized != "/items" {
		t.Fatalf("normalized target = %q, want /items", normalized)
	}
}

func TestStatsAndReset(t *testing.T) {
	g := newSmugglingGate(t)
	if _, err := g.Inspect(baseRequest()); err != nil {
		t.Fatalf("accepted inspection failed: %v", err)
	}
	ambiguous := baseRequest()
	ambiguous.Headers = [][2]string{{"Content-Length", "5"}, {"Transfer-Encoding", "chunked"}}
	if _, err := g.Inspect(ambiguous); !errors.Is(err, impl.ErrAmbiguousFraming) {
		t.Fatalf("expected ambiguous framing, got %v", err)
	}
	stats := g.Stats()
	if stats.Inspected != 2 || stats.Accepted != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want 2 inspected, 1 accepted, 1 rejected", stats)
	}
	g.Reset()
	stats = g.Stats()
	if stats.Inspected != 0 || stats.Accepted != 0 || stats.Rejected != 0 || stats.Resets != 1 {
		t.Fatalf("stats after reset = %+v, want zeroed counters and one reset", stats)
	}
}

func TestSnapshotRestore(t *testing.T) {
	g := newSmugglingGate(t)
	if _, err := g.Inspect(baseRequest()); err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no data")
	}
	restored := impl.NewRequestSmugglingGate(impl.SmugglingConfig{MaxHeaderBytes: 1024, MaxHeaders: 8, MaxBodyBytes: 1024})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if stats := restored.Stats(); stats.Inspected != 1 || stats.Accepted != 1 {
		t.Fatalf("restored stats = %+v, want one accepted inspection", stats)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if stats := restored.Stats(); stats.Inspected != 1 {
		t.Fatalf("stats after failed restore = %+v, want preserved state", stats)
	}
}
