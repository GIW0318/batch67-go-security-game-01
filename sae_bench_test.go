package task

import (
	"fmt"
	"testing"
)

func newBenchExchange() *SaeCommitExchange {
	return NewSaeCommitExchange(SaeConfig{
		Groups:             []SaeGroup{{ID: "grp23", P: "23", Q: "11", G: "2"}},
		WeakGroups:         []string{"legacy-modp"},
		TokenWindow:        10,
		MaxTokensPerWindow: 1_000_000,
		MaxPendingCommits:  1_000_000,
		MaxFailures:        1_000_000,
		MaxGroupOps:        32,
	})
}

// BenchmarkFullAssociation times the complete receive -> issue -> accept ->
// confirm path with the cached canonical element.
func BenchmarkFullAssociation(b *testing.B) {
	ex := newBenchExchange()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		peer := fmt.Sprintf("bench-full-%d", i)
		if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
			b.Fatal(err)
		}
		tok, err := ex.IssueAntiCloggingToken(peer)
		if err != nil {
			b.Fatal(err)
		}
		m, err := ex.AcceptCommit(peer, tok.Value)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ex.ExchangeConfirm(peer, m.Confirm); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReceiveCachedElement times commit recording when the subgroup
// verdict for the element is already cached (zero group exponentiations).
func BenchmarkReceiveCachedElement(b *testing.B) {
	ex := newBenchExchange()
	const peer = "bench-recv-cached"
	if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkConcurrentAcceptSingleToken contends one token across goroutines,
// mirroring the single-winner redemption path.
func BenchmarkConcurrentAcceptSingleToken(b *testing.B) {
	ex := newBenchExchange()
	if _, err := ex.ReceiveCommit("bench-race", "grp23", "2"); err != nil {
		b.Fatal(err)
	}
	tok, err := ex.IssueAntiCloggingToken("bench-race")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = ex.AcceptCommit("bench-race", tok.Value)
		}
	})
}
