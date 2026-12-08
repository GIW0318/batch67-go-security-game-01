package main

import (
	"fmt"
	"math/rand"
	"os"
	"time"
)

func newRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func usage() {
	fmt.Println(`floodverify - runtime verification for mac_learning_flood_gate

usage:
  go run ./floodverify repro           # naive buggy baseline vs fixed on one storm
  go run ./floodverify accept          # full acceptance labs (4096 / OOB / retention)
  go run ./floodverify accept-smoke    # smaller acceptance suite (used by go test)
  go run ./floodverify edge            # empty/duplicate/range/snapshot/timing matrix
  go run ./floodverify stress [dur]    # concurrent stability soak, default 20s
  go run ./floodverify profile         # CPU profile + trace of 120k churn frames
  go run ./floodverify all             # repro + smoke accept + edge + 3s stress`)
}

func main() {
	mode := "all"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	var failures int
	switch mode {
	case "repro":
		failures = RunRepro()
	case "accept":
		failures = RunAcceptSuite(ScaleFull)
	case "accept-smoke":
		failures = RunAcceptSuite(ScaleSmoke)
	case "edge":
		failures = RunEdgeMatrix()
	case "stress":
		duration := 20 * time.Second
		if len(os.Args) > 2 {
			if parsed, err := time.ParseDuration(os.Args[2]); err == nil {
				duration = parsed
			} else {
				fmt.Printf("invalid duration %q: %v\n", os.Args[2], err)
				failures = 1
			}
		}
		if failures == 0 {
			failures = RunStress(duration)
		}
	case "profile":
		failures = RunProfile("artifacts/cpu-flood.prof", "artifacts/flood-trace.out")
	case "all":
		fmt.Println("==================== REPRO ====================")
		failures += RunRepro()
		fmt.Println("==================== ACCEPT (smoke) ====================")
		failures += RunAcceptSuite(ScaleSmoke)
		fmt.Println("==================== EDGE ====================")
		failures += RunEdgeMatrix()
		fmt.Println("==================== STRESS (3s) ====================")
		failures += RunStress(3 * time.Second)
	default:
		usage()
		if mode != "-h" && mode != "--help" && mode != "help" {
			failures = 1
		}
	}
	if failures > 0 {
		fmt.Printf("floodverify finished with %d failing group(s)\n", failures)
		os.Exit(1)
	}
	fmt.Println("floodverify: all verification groups passed")
}
