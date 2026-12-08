package main

import (
	"testing"
	"time"
)

func TestScenarioNarratives(t *testing.T) {
	if failures := runScenarios(); failures != 0 {
		t.Fatalf("deterministic scenario narratives failures=%d", failures)
	}
}

func TestConcurrentViewInvariants(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode skips concurrent invariant run")
	}
	if failures := runConcurrentInvariants(1500 * time.Millisecond); failures != 0 {
		t.Fatalf("concurrent view invariant failures=%d", failures)
	}
}
