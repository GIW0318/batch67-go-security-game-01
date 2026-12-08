package main

import (
	"bytes"
	"math"
	"testing"
)

func BenchmarkSealMessage64(b *testing.B) {
	d := newChannel(4, 10_000_000, 4096, math.MaxInt64)
	session, err := openSession(d)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("P"), 64)
	for i := 0; i < 1000; i++ {
		if _, err := d.SealMessage(session.ID, payload); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := d.SealMessage(session.ID, payload); err != nil {
			b.Fatal(err)
		}
	}
}
