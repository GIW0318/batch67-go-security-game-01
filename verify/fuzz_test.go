package verify

import (
	"testing"
)

func FuzzNormalizeTarget(f *testing.F) {
	gate, err := NewAuditGate()
	if err != nil {
		f.Fatal(err)
	}
	seeds := []string{
		"", "https://shop.example.test/", "//evil.example/x",
		`https:\\evil.example\landing`, `https:/\evil.example\landing`,
		"https://evil%2Eexample/", "https://shop.example.test@evil.example/",
		`/\evil.example/x`, `\\evil.example\x`, "https://shop.example.test:8443/",
		"http://shop.example.test/", "javascript:alert(1)", "https://[::1]/",
		"https://shop.example.test/" + string(make([]byte, 2100)),
		"\t\n\r  https://SHOP.example.test/  ", "////evil.example/",
		"https://shop.example.test%2f@evil.example/",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		target, err := gate.NormalizeTarget(raw)
		if len(raw) > MaxURLLength && err == nil {
			t.Fatalf("length budget not enforced for %d bytes", len(raw))
		}
		if err == nil {
			if target.Scheme != "http" && target.Scheme != "https" {
				t.Fatalf("unexpected scheme %q", target.Scheme)
			}
			if target.Host == "" {
				t.Fatalf("empty host on successful normalization of %q", raw)
			}
		}
		result, evalErr := gate.EvaluateChain(Purpose, []string{raw})
		if evalErr != nil {
			t.Fatalf("EvaluateChain error on fuzz input: %v", evalErr)
		}
		if result.HopCount != 1 {
			t.Fatalf("HopCount=%d want 1", result.HopCount)
		}
	})
}
