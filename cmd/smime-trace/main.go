package main

import (
	"flag"
	"fmt"
	"os"

	"gsb/batch67-go-safety-auth-08/internal/smimeaccept"
)

func main() {
	outputPath := flag.String("out", "artifacts/our-trace-examples.jsonl", "JSONL trace output path")
	flag.Parse()

	examples, err := smimeaccept.BuildTraceExamples()
	if err != nil {
		fmt.Fprintf(os.Stderr, "trace generation failed: %v\n", err)
		os.Exit(1)
	}
	if err := smimeaccept.WriteTraceJSONL(*outputPath, examples); err != nil {
		fmt.Fprintf(os.Stderr, "write trace failed: %v\n", err)
		os.Exit(1)
	}
	for _, example := range examples {
		steps := make([]string, 0, len(example.Trace.Steps))
		for _, step := range example.Trace.Steps {
			steps = append(steps, step.Step)
		}
		fmt.Printf("%-42s %-24s steps=%d %v\n", example.Name, example.MessageID, len(steps), steps)
	}
	fmt.Printf("wrote %d trace examples to %s\n", len(examples), *outputPath)
}
