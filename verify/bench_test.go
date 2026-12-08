package verify

import (
	"testing"

	impl "gsb/batch67-go-safety-net-11"
)

func benchmarkGate(b *testing.B) *impl.AspaRouteLeakGate {
	b.Helper()
	gate := impl.NewAspaRouteLeakGate(HeadlineConfig())
	if err := gate.LoadRelations(BaseRelations(), 1); err != nil {
		b.Fatalf("load: %v", err)
	}
	return gate
}

// BenchmarkEvaluateAuthorizedChain measures the happy path where every hop is
// an authorized direct map hit.
func BenchmarkEvaluateAuthorizedChain(b *testing.B) {
	gate := benchmarkGate(b)
	path := []uint32{1, 2, 3, 4, 5}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decision, err := gate.EvaluatePath("bench/accepted", path)
		if err != nil || !decision.Accepted {
			b.Fatalf("unexpected decision=%+v err=%v", decision, err)
		}
	}
}

// BenchmarkEvaluateMiddleLeak measures a path with an interior leak and an
// authorized tail; the full hop scan still happens once per hop.
func BenchmarkEvaluateMiddleLeak(b *testing.B) {
	gate := benchmarkGate(b)
	path := []uint32{1, 2, 900, 70, 71, 72}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decision, err := gate.EvaluatePath("bench/leak", path)
		if err != nil || decision.Reason != impl.ReasonLeak {
			b.Fatalf("decision=%+v err=%v", decision, err)
		}
	}
}

// BenchmarkEvaluateUnknownHop measures the scope-less downstream miss path.
func BenchmarkEvaluateUnknownHop(b *testing.B) {
	gate := benchmarkGate(b)
	path := []uint32{800, 801}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decision, err := gate.EvaluatePath("bench/unknown", path)
		if err != nil || decision.Reason != impl.ReasonUnknownAS {
			b.Fatalf("decision=%+v err=%v", decision, err)
		}
	}
}

// BenchmarkEvaluateWithGenerationChurn runs judgements while a background
// goroutine publishes generations, matching the online cross-generation
// workload the tail threshold cares about.
func BenchmarkEvaluateWithGenerationChurn(b *testing.B) {
	gate := benchmarkGate(b)
	path := []uint32{1, 2, 3}
	stop := make(chan struct{})
	go func() {
		id := uint64(1)
		epoch := 0
		for {
			select {
			case <-stop:
				return
			default:
				id++
				epoch++
				_ = gate.LoadRelations(EpochRelations(epoch), id)
			}
		}
	}()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := gate.EvaluatePath("bench/churn", path); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	close(stop)
}

// BenchmarkRelationsSorted measures the deterministic export path used by
// snapshots and diagnostics.
func BenchmarkRelationsSorted(b *testing.B) {
	gate := benchmarkGate(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		relations := gate.Relations()
		if len(relations) != len(BaseRelations()) {
			b.Fatalf("relations=%d", len(relations))
		}
	}
}
