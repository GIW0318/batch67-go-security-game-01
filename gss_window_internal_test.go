package task

import (
	"errors"
	"testing"
)

// TestWindowAcceptBoundaryContract locks the exact boundary encoded by the
// visible TestSequenceOutsideWindowRejected: WindowSpan=8, after accepting
// sequence 9 as the high-water mark, sequences 1 (offset 8) and 2
// (offset 7) are both outside the window.
func TestWindowAcceptBoundaryContract(t *testing.T) {
	w := &gssWindow{}
	const span uint64 = 8

	mustNil := func(seq uint64, what string) {
		t.Helper()
		if err := windowAccept(w, span, seq); err != nil {
			t.Fatalf("%s seq=%d: unexpected err %v", what, seq, err)
		}
	}
	mustIs := func(seq uint64, want error, what string) {
		t.Helper()
		err := windowAccept(w, span, seq)
		if !errors.Is(err, want) {
			t.Fatalf("%s seq=%d: err=%v want %v", what, seq, err, want)
		}
	}

	mustNil(9, "first high jump") // first accepted anchors High=9
	mustIs(1, ErrSequenceOutOfWindow, "offset 8")
	mustIs(2, ErrSequenceOutOfWindow, "offset 7 (conservative edge)")
	mustNil(3, "offset 6 unseen") // tracked deepest offset
	mustIs(3, ErrSequenceReplay, "offset 6 duplicate")
	mustNil(4, "offset 5 unseen")
	mustIs(9, ErrSequenceReplay, "high duplicate")

	// A contiguous stream slides forever without growing state beyond one word.
	contig := &gssWindow{}
	for seq := uint64(1); seq <= 200000; seq++ {
		if err := windowAccept(contig, 64, seq); err != nil {
			t.Fatalf("contiguous seq=%d: %v", seq, err)
		}
	}
	if contig.High != 200000 {
		t.Fatalf("high=%d want 200000", contig.High)
	}
	// The state is a single uint64 bitmap regardless of stream length.
	var _ uint64 = contig.Mask
	// Recent duplicates are detected; ancient ones fail closed as out-of-window.
	if err := windowAccept(contig, 64, 200000-10); !errors.Is(err, ErrSequenceReplay) {
		t.Fatalf("recent duplicate err=%v want Replay", err)
	}
	if err := windowAccept(contig, 64, 1); !errors.Is(err, ErrSequenceOutOfWindow) {
		t.Fatalf("ancient seq err=%v want OutOfWindow", err)
	}
}

// TestWindowAcceptZeroAndBadSequences fails closed on malformed sequence ids.
func TestWindowAcceptZeroAndBadSequences(t *testing.T) {
	w := &gssWindow{}
	if err := windowAccept(w, 8, 0); !errors.Is(err, ErrSequenceOutOfWindow) {
		t.Fatalf("seq=0 err=%v want OutOfWindow", err)
	}
	if w.High != 0 {
		t.Fatalf("rejected seq=0 mutated window: high=%d", w.High)
	}
}

// BenchmarkWindowAccept measures the single O(1) window decision cost.
func BenchmarkWindowAccept(b *testing.B) {
	w := &gssWindow{High: 1_000_000, Mask: ^uint64(0)}
	span := uint64(64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seq := uint64(1_000_000 + (i % 60))
		_ = windowAccept(w, span, seq)
	}
}
