package task

import (
	"fmt"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-net-13"
)

func benchmarkThroughputConfig() impl.FastopenConfig {
	return impl.FastopenConfig{
		MaxIssuesPerAddress: 8,
		MaxEarlyDataBytes:   64,
		MaxUnackedBytes:     1 << 30,
		OverlapGenerations:  1,
		MaxConnections:      1 << 30,
	}
}

func BenchmarkAcceptValidCredential(b *testing.B) {
	gate := impl.NewTcpFastopenCookieGate(benchmarkThroughputConfig())
	cookie, err := gate.IssueCookie("bench-source")
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte("0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		verdict, err := gate.Accept(impl.FastopenRequest{
			ConnID:    fmt.Sprintf("bench-valid-%d", index),
			Address:   "bench-source",
			Cookie:    cookie,
			EarlyData: payload,
		})
		if err != nil {
			b.Fatal(err)
		}
		if !verdict.EarlyDataAccepted || verdict.Reason != impl.ReasonAccepted {
			b.Fatalf("unexpected verdict %+v", verdict)
		}
	}
}

func BenchmarkAcceptAddressMismatchFallback(b *testing.B) {
	gate := impl.NewTcpFastopenCookieGate(benchmarkThroughputConfig())
	cookie, err := gate.IssueCookie("bench-owner")
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte("0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		verdict, err := gate.Accept(impl.FastopenRequest{
			ConnID:    fmt.Sprintf("bench-mismatch-%d", index),
			Address:   "bench-wire-peer",
			Cookie:    cookie,
			EarlyData: payload,
		})
		if err != nil {
			b.Fatal(err)
		}
		if !verdict.Fallback || verdict.Reason != impl.ReasonAddressMismatch {
			b.Fatalf("unexpected verdict %+v", verdict)
		}
	}
}

func BenchmarkAcceptGenerationExpiredFallback(b *testing.B) {
	gate := impl.NewTcpFastopenCookieGate(benchmarkThroughputConfig())
	cookie, err := gate.IssueCookie("bench-old-generation")
	if err != nil {
		b.Fatal(err)
	}
	gate.RotateKey()
	gate.RotateKey()
	payload := []byte("0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		verdict, err := gate.Accept(impl.FastopenRequest{
			ConnID:    fmt.Sprintf("bench-expired-%d", index),
			Address:   "bench-old-generation",
			Cookie:    cookie,
			EarlyData: payload,
		})
		if err != nil {
			b.Fatal(err)
		}
		if !verdict.Fallback || verdict.Reason != impl.ReasonGenerationExpired {
			b.Fatalf("unexpected verdict %+v", verdict)
		}
	}
}

func BenchmarkAcceptMixedParallel(b *testing.B) {
	cfg := benchmarkThroughputConfig()
	validGate := impl.NewTcpFastopenCookieGate(cfg)
	validCookie, _ := validGate.IssueCookie("bench-mixed-source")
	mismatchGate := impl.NewTcpFastopenCookieGate(cfg)
	mismatchCookie, _ := mismatchGate.IssueCookie("bench-mixed-owner")
	expiredGate := impl.NewTcpFastopenCookieGate(cfg)
	expiredCookie, _ := expiredGate.IssueCookie("bench-mixed-old")
	expiredGate.RotateKey()
	expiredGate.RotateKey()

	payload := []byte("0123456789abcdef")
	var sequence atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			index := sequence.Add(1)
			connID := fmt.Sprintf("bench-parallel-%d", index)
			switch index % 3 {
			case 0:
				verdict, err := validGate.Accept(impl.FastopenRequest{ConnID: connID, Address: "bench-mixed-source", Cookie: validCookie, EarlyData: payload})
				if err != nil || !verdict.EarlyDataAccepted {
					b.Errorf("valid verdict=%+v err=%v", verdict, err)
					return
				}
			case 1:
				verdict, err := mismatchGate.Accept(impl.FastopenRequest{ConnID: connID, Address: "bench-mixed-wire", Cookie: mismatchCookie, EarlyData: payload})
				if err != nil || !verdict.Fallback || verdict.Reason != impl.ReasonAddressMismatch {
					b.Errorf("mismatch verdict=%+v err=%v", verdict, err)
					return
				}
			default:
				verdict, err := expiredGate.Accept(impl.FastopenRequest{ConnID: connID, Address: "bench-mixed-old", Cookie: expiredCookie, EarlyData: payload})
				if err != nil || !verdict.Fallback || verdict.Reason != impl.ReasonGenerationExpired {
					b.Errorf("expired verdict=%+v err=%v", verdict, err)
					return
				}
			}
		}
	})
}
