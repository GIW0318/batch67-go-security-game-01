package task

import (
	"math/rand"
	"testing"
)

func TestRuntimeAcceptanceAdversarialRandomBoundaryNoPanic(t *testing.T) {
	gate := newRuntimeAcceptGate(t)
	rng := rand.New(rand.NewSource(7431603))
	alphabet := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-.!_ \t\x00" +
		"ааррӏеαππλε​️ｑｐｐｌｅ")
	aceAlphabet := []rune("abcdefghijklmnopqrstuvwxyz0123456789-!_./")
	rootSuffixes := []string{".", "..", ".com", "com.", "com..", "xn--zz.", "xn--zz.com"}

	for iteration := 0; iteration < 20000; iteration++ {
		var domain string
		switch iteration % 5 {
		case 0, 1:
			labelCount := 1 + rng.Intn(5)
			labels := make([]string, labelCount)
			for index := range labels {
				length := rng.Intn(80)
				runes := make([]rune, length)
				for position := range runes {
					runes[position] = alphabet[rng.Intn(len(alphabet))]
				}
				labels[index] = string(runes)
			}
			domain = joinRuntimeLabels(labels)
		case 2:
			length := rng.Intn(80)
			payload := make([]rune, length)
			for position := range payload {
				payload[position] = aceAlphabet[rng.Intn(len(aceAlphabet))]
			}
			tld := rootSuffixes[rng.Intn(len(rootSuffixes))]
			domain = "xn--" + string(payload) + "." + tld
		case 3:
			length := rng.Intn(140)
			runes := make([]rune, length)
			for position := range runes {
				runes[position] = alphabet[rng.Intn(len(alphabet))]
			}
			domain = string(runes)
		default:
			domain = rootSuffixes[rng.Intn(len(rootSuffixes))]
		}

		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("Evaluate(%q) panicked: %v", domain, recovered)
				}
			}()
			_, _ = gate.Evaluate(domain)
		}()
	}
}

func joinRuntimeLabels(labels []string) string {
	result := ""
	for index, label := range labels {
		if index > 0 {
			result += "."
		}
		result += label
	}
	return result
}
