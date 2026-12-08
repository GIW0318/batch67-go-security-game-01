package main

import (
	"fmt"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var benchSink []byte

func newBenchHierarchy() *impl.TrustedListHierarchy {
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: entries + 16, MaxListBytes: 32 << 20, CacheTTL: time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC))
	root := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0, Location: "mem://root-1",
		IssuedAt: time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC),
		Entries: []impl.ServiceEntry{{
			ServiceID: "bench-issuer", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted,
			EffectiveAt: time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC), Key: benchIssuerK,
		}},
	}
	body := impl.MarshalList(root)
	if _, err := h.RegisterRoot(body, impl.SignList(rootKey, body)); err != nil {
		panic(err)
	}
	return h
}

func BenchmarkMarshalList5000(b *testing.B) {
	big := buildBigList()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSink = impl.MarshalList(big)
	}
}

func BenchmarkDigestSign5000(b *testing.B) {
	big := buildBigList()
	body := impl.MarshalList(big)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d := impl.DigestList(body)
		s := impl.SignList(benchIssuerK, body)
		benchSink = []byte(d + s)
	}
}

func BenchmarkResolveFull5000(b *testing.B) {
	h := newBenchHierarchy()
	big := buildBigList()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		big.Version = i + 1
		body := impl.MarshalList(big)
		ptr := impl.ListPointer{ListID: big.ListID, Location: big.Location, Digest: impl.DigestList(body)}
		signature := impl.SignList(benchIssuerK, body)
		if _, err := h.Resolve(ptr, body, signature); err != nil {
			b.Fatalf("resolve iteration %d: %v", i, err)
		}
	}
}

func BenchmarkLookupIndexed(b *testing.B) {
	h := newBenchHierarchy()
	big := buildBigList()
	body := impl.MarshalList(big)
	ptr := impl.ListPointer{ListID: big.ListID, Location: big.Location, Digest: impl.DigestList(body)}
	if _, err := h.Resolve(ptr, body, impl.SignList(benchIssuerK, body)); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("bench-service-%05d", i%entries)
		if _, ok := h.LookupService(id); !ok {
			b.Fatalf("missing %s", id)
		}
	}
}
