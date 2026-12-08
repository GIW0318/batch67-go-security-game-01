package task

import (
	"errors"
	"testing"
)

func TestPunycodeKnownRFCAndCorpusVectors(t *testing.T) {
	cases := []struct {
		label   string
		decoded string
	}{
		{"xn--80ak6aa92e", "\u0430\u0440\u0440\u04cf\u0435"},
		{"xn--bcher-kva", "b\u00fccher"},
		{"xn--mxairta", "\u03b1\u03c0\u03c0\u03bb\u03b5"},
		{"xn--qxa9vtba92e", "\u0430\u0440\u0440\u04cf\u03b5"},
		{"xn--pple-43d", "\u0430pple"},
		{"xn--pypl-53dc", "p\u0430yp\u0430l"},
		{"xn--exmple-4nf", "ex\u0430mple"},
		{"xn--mxacd", "\u03b1\u03b2\u03b3"},
	}

	for _, tc := range cases {
		decoded, canonical, err := verifyPunycodeLabel(tc.label)
		if err != nil {
			t.Fatalf("verifyPunycodeLabel(%q) error: %v", tc.label, err)
		}
		if decoded != tc.decoded {
			t.Fatalf("decode(%q) = %q (% x), want %q (% x)", tc.label, decoded, decoded, tc.decoded, tc.decoded)
		}
		if canonical != tc.label {
			t.Fatalf("canonical(%q) = %q", tc.label, canonical)
		}
		if reencoded := encodePunycodePayload(decoded); "xn--"+reencoded != tc.label {
			t.Fatalf("re-encode %q = xn--%q, want %q", decoded, reencoded, tc.label)
		}
	}
}

func TestPunycodeRejectsTruncatedAndInvalidLabels(t *testing.T) {
	labels := []string{
		"xn--",
		"xn--zz",
		"xn--0",
		"xn--abc!",
		"xn--80ak6aa92",
		"xn--bcher-kv",
		"xn--pple-43",
	}
	for _, label := range labels {
		if _, _, err := verifyPunycodeLabel(label); !errors.Is(err, ErrPunycodeRoundTrip) {
			t.Fatalf("verifyPunycodeLabel(%q) error = %v, want ErrPunycodeRoundTrip", label, err)
		}
	}
}

func TestLevenshteinRunesBasic(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"apple", "apple", 0},
		{"appl3", "apple", 1},
		{"", "abc", 3},
		{"\u0430pple", "apple", 1}, // raw rune distance before skeleton mapping
	}
	for _, tc := range cases {
		if got := levenshteinRunes(tc.left, tc.right); got != tc.want {
			t.Fatalf("levenshteinRunes(%q,%q) = %d, want %d", tc.left, tc.right, got, tc.want)
		}
	}
}
