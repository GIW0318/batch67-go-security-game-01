package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	cfg := Config{}
	flag.IntVar(&cfg.Total, "total", 50000, "number of mixed jobs")
	flag.IntVar(&cfg.Accounts, "accounts", 500, "number of distinct accounts")
	flag.IntVar(&cfg.Workers, "workers", 128, "concurrent worker goroutines")
	flag.StringVar(&cfg.Group, "group", "toy", "group preset: toy or rfc3526-2048")
	flag.StringVar(&cfg.Prime, "prime", "", "decimal prime for custom group")
	flag.StringVar(&cfg.Generator, "generator", "", "decimal generator for custom group")
	flag.IntVar(&cfg.ModulusBits, "modulus-bits", -1, "maximum prime bit length; -1 uses preset default")
	flag.IntVar(&cfg.MaxHandshakes, "max-handshakes", 0, "per-epoch per-account handshake budget; 0 disables")
	flag.IntVar(&cfg.MaxPending, "max-pending", 0, "per-account pending handshake limit; 0 disables")
	flag.IntVar(&cfg.RatePerAccount, "rate-per-account", 120, "pacer cap in begins per account per 60s; 0 disables")
	flag.StringVar(&cfg.ReportPath, "report", "artifacts/load-report.json", "JSON report path; empty disables")
	flag.StringVar(&cfg.CPUProfilePath, "cpu-profile", "", "write CPU pprof to path")
	flag.StringVar(&cfg.MemoryProfilePath, "mem-profile", "", "write heap pprof to path")
	flag.StringVar(&cfg.TracePath, "trace", "", "write Go execution trace to path")
	flag.Int64Var(&cfg.Seed, "seed", 20261209, "seed used for deterministic setup passwords")
	flag.BoolVar(&cfg.Cleanup, "cleanup", true, "Abort completed handshakes to bound retained state")
	flag.Parse()

	report, err := executeLoad(&cfg)
	if err != nil {
		if report != nil {
			fmt.Fprintf(os.Stderr, "report criteria: pass=%v failures=%v\n", report.Criteria.Pass, report.Criteria.Failures)
		}
		fmt.Fprintf(os.Stderr, "load test failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("LOAD_TEST_OK")
}
