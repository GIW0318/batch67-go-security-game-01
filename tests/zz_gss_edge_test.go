package task

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-16"
	gssload "gsb/batch67-go-safety-auth-16/internal/gssload"
)

// zzFixedNow is the deterministic clock used by the additive edge tests.
var zzFixedNow = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)

func zzEdgeConfig() impl.GssConfig {
	return impl.GssConfig{
		Mechanism:           "krb5",
		MinQuality:          1,
		MaxMessageBytes:     64,
		WindowSpan:          8,
		MaxPendingRotations: 2,
		MaxLifetime:         10 * time.Minute,
	}
}

func zzEdgeRegistry(t *testing.T) *impl.GssapiMessageContext {
	t.Helper()
	g := impl.NewGssapiMessageContext(zzEdgeConfig())
	g.SetNow(zzFixedNow)
	return g
}

func zzEdgeEstablish(t *testing.T, g *impl.GssapiMessageContext) string {
	t.Helper()
	token, err := g.Initiate("krb5", 2, true)
	if err != nil {
		t.Fatalf("Initiate: %v", err)
	}
	id, reply, err := g.Accept(token)
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if err := g.Activate(id, reply); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	return id
}

func zzEdgeSeal(t *testing.T, g *impl.GssapiMessageContext, id, payload string) impl.GssMessage {
	t.Helper()
	msg, err := g.Seal(id, "initiator", []byte(payload))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return msg
}

// TestZZGssEdgeBoundaries covers null/empty/unknown/degenerate inputs so every
// path fails closed without a panic.
func TestZZGssEdgeBoundaries(t *testing.T) {
	g := zzEdgeRegistry(t)
	id := zzEdgeEstablish(t, g)

	for _, payload := range [][]byte{nil, {}} {
		msg, err := g.Seal(id, "initiator", payload)
		if err != nil {
			t.Fatalf("seal empty payload: %v", err)
		}
		out, err := g.Open(id, msg)
		if err != nil {
			t.Fatalf("open empty payload: %v", err)
		}
		if len(out) != 0 {
			t.Fatalf("empty payload round trip len=%d", len(out))
		}
	}

	good := zzEdgeSeal(t, g, id, "edge")
	for _, sealed := range [][]byte{nil, {}, make([]byte, 31), make([]byte, 32)} {
		bad := good
		bad.Sealed = sealed
		if _, err := g.Open(id, bad); !errors.Is(err, impl.ErrIntegrity) {
			t.Fatalf("sealed len=%d err=%v want ErrIntegrity", len(sealed), err)
		}
	}

	if _, err := g.Seal("does-not-exist", "initiator", []byte("x")); !errors.Is(err, impl.ErrContextNotFound) {
		t.Fatalf("seal unknown ctx err=%v", err)
	}
	if _, err := g.Open("does-not-exist", good); !errors.Is(err, impl.ErrContextNotFound) {
		t.Fatalf("open unknown ctx err=%v", err)
	}
	if _, err := g.Seal(id, "sideways", []byte("x")); !errors.Is(err, impl.ErrDirectionMismatch) {
		t.Fatalf("seal bad dir err=%v", err)
	}
	badDir := good
	badDir.Direction = "sideways"
	if _, err := g.Open(id, badDir); !errors.Is(err, impl.ErrDirectionMismatch) {
		t.Fatalf("open bad dir err=%v", err)
	}

	for _, q := range []int{0, 1, 3} {
		if _, err := g.Initiate("krb5", q, false); err != nil {
			t.Fatalf("Initiate quality=%d: %v", q, err)
		}
	}
	for _, q := range []int{-2, 4, 99} {
		if _, err := g.Initiate("krb5", q, false); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("Initiate quality=%d err=%v want ErrInvalidRequest", q, err)
		}
	}

	empty := impl.NewGssapiMessageContext(impl.GssConfig{})
	empty.SetNow(zzFixedNow)
	data, err := empty.Snapshot()
	if err != nil {
		t.Fatalf("empty snapshot: %v", err)
	}
	target := impl.NewGssapiMessageContext(impl.GssConfig{Mechanism: "other"})
	target.SetNow(zzFixedNow)
	if err := target.Restore(data); err != nil {
		t.Fatalf("restore empty snapshot: %v", err)
	}
	if _, ok := target.Context("x"); ok {
		t.Fatal("empty restore created a context")
	}
	before := target.Stats()
	for _, bad := range [][]byte{[]byte("{not json"), nil, []byte(`{"version":99}`)} {
		if err := target.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("restore %q err=%v want ErrBadSnapshot", string(bad), err)
		}
	}
	if after := target.Stats(); after != before {
		t.Fatalf("stats changed after rejected restore: %+v vs %+v", after, before)
	}
	if _, err := target.Seal("missing", "initiator", nil); !errors.Is(err, impl.ErrContextNotFound) {
		t.Fatalf("seal on target after rejected restores err=%v", err)
	}

	rg := zzEdgeRegistry(t)
	rid := zzEdgeEstablish(t, rg)
	rmsg := zzEdgeSeal(t, rg, rid, "revoke-me")
	if err := rg.Revoke(rid); err != nil {
		t.Fatal(err)
	}
	if err := rg.Revoke(rid); err != nil {
		t.Fatalf("repeat revoke: %v", err)
	}
	if _, err := rg.Open(rid, rmsg); !errors.Is(err, impl.ErrContextRevoked) {
		t.Fatalf("open after revoke err=%v", err)
	}
}

// TestZZGssNoGoroutineLeak runs several short acceptance engines and checks the
// runtime goroutine count returns to baseline (every worker pool joins).
func TestZZGssNoGoroutineLeak(t *testing.T) {
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	base := runtime.NumGoroutine()
	for i := 0; i < 3; i++ {
		opts := gssload.DefaultOptions()
		opts.Total = 4000
		opts.Workers = 8
		opts.Contexts = 2
		opts.ThroughputN = 2000
		opts.StreamCount = 2
		opts.PerStream = 200
		opts.Timeout = 60 * time.Second
		rep, err := gssload.Run(context.Background(), opts, t.Logf)
		if err != nil {
			t.Fatalf("engine run %d: %v", i, err)
		}
		if !rep.CriteriaPass {
			t.Fatalf("short engine run %d failed: %v", i, rep.Failures)
		}
	}
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > base+6 {
		t.Fatalf("goroutine leak: base=%d after=%d", base, after)
	}
}
