package task

import (
	"fmt"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-16"
)

func benchRegistry(b *testing.B, span uint64) (*impl.GssapiMessageContext, string) {
	b.Helper()
	cfg := impl.GssConfig{
		Mechanism:           "krb5",
		MinQuality:          1,
		MaxMessageBytes:     256,
		WindowSpan:          span,
		MaxPendingRotations: 4,
		MaxLifetime:         time.Hour,
	}
	g := impl.NewGssapiMessageContext(cfg)
	g.SetNow(time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC))
	token, err := g.Initiate("krb5", 2, true)
	if err != nil {
		b.Fatal(err)
	}
	id, reply, err := g.Accept(token)
	if err != nil {
		b.Fatal(err)
	}
	if err := g.Activate(id, reply); err != nil {
		b.Fatal(err)
	}
	return g, id
}

// BenchmarkGssOpenSequential measures the single-message verification cost:
// one HMAC-SHA256 and one O(1) bitmap window decision per Open.
func BenchmarkGssOpenSequential(b *testing.B) {
	g, id := benchRegistry(b, 64)
	msgs := make([]impl.GssMessage, b.N)
	for i := 0; i < b.N; i++ {
		msg, err := g.Seal(id, "initiator", []byte(fmt.Sprintf("bench-payload-%d", i)))
		if err != nil {
			b.Fatal(err)
		}
		msgs[i] = msg
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.Open(id, msgs[i]); err != nil {
			b.Fatalf("open %d: %v", i, err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "open/s")
}

// BenchmarkGssSeal measures protection cost including MAC and envelope build.
func BenchmarkGssSeal(b *testing.B) {
	g, id := benchRegistry(b, 64)
	payload := []byte("benchmark seal payload of fixed size 32 bytes!!")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := g.Seal(id, "initiator", payload); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "seal/s")
}
