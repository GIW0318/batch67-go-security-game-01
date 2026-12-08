package verification_test

import (
	"fmt"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-net-12"
	"gsb/batch67-go-safety-net-12/verification"
)

func newBenchGate(b *testing.B) *impl.SaeCommitConfirmGate {
	b.Helper()
	return impl.NewSaeCommitConfirmGate(verification.HarnessConfig(32))
}

// BenchmarkValidCommit measures the full accepted commit path (reset + begin
// + token/group/validation + instrumented scalar/element work).
func BenchmarkValidCommit(b *testing.B) {
	g := newBenchGate(b)
	const address = "bench-commit"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := g.ResetPeer(address); err != nil {
			b.Fatal(err)
		}
		token, err := g.Begin(address)
		if err != nil {
			b.Fatal(err)
		}
		verdict, err := g.SubmitCommit(address, verification.CommitFrame(token.Value, 19))
		if err != nil || !verdict.Accepted || !verdict.Computed {
			b.Fatalf("commit failed: err=%v verdict=%+v", err, verdict)
		}
	}
}

// BenchmarkReplayZeroCompute measures the replay fast path; the counted
// scalar/element counters must never move.
func BenchmarkReplayZeroCompute(b *testing.B) {
	g := newBenchGate(b)
	const address = "bench-replay"
	token, err := g.Begin(address)
	if err != nil {
		b.Fatal(err)
	}
	frame := verification.CommitFrame(token.Value, 19)
	if verdict, err := g.SubmitCommit(address, frame); err != nil || !verdict.Accepted {
		b.Fatalf("setup commit failed: %v %+v", err, verdict)
	}
	before := g.OperationTotals()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		verdict, err := g.SubmitCommit(address, frame)
		if err != nil {
			b.Fatal(err)
		}
		if verdict.Computed {
			b.Fatal("replay unexpectedly ran computation")
		}
	}
	b.StopTimer()
	after := g.OperationTotals()
	if after.ComputePasses != before.ComputePasses || after.ScalarOps != before.ScalarOps || after.ElementOps != before.ElementOps {
		b.Fatalf("replay moved operation counters: before=%+v after=%+v", before, after)
	}
}

// BenchmarkBadGroupReject measures the whitelist early-reject path.
func BenchmarkBadGroupReject(b *testing.B) {
	g := newBenchGate(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		address := fmt.Sprintf("bench-group-%d", i%64)
		if err := g.ResetPeer(address); err != nil {
			b.Fatal(err)
		}
		token, err := g.Begin(address)
		if err != nil {
			b.Fatal(err)
		}
		_, err = g.SubmitCommit(address, verification.CommitFrame(token.Value, verification.DisallowedGroup))
		if err == nil {
			b.Fatal("expected group rejection")
		}
	}
}

// BenchmarkConcurrentMixed hammers one shared gate from parallel goroutines.
func BenchmarkConcurrentMixed(b *testing.B) {
	g := newBenchGate(b)
	var counter uint64
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			index := atomic.AddUint64(&counter, 1) % 32
			address := fmt.Sprintf("bench-conc-%d", index)
			token, err := g.Begin(address)
			if err != nil {
				continue
			}
			_, _ = g.SubmitCommit(address, verification.CommitFrame(token.Value, 19))
		}
	})
}
