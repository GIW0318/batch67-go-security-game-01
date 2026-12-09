package task

import (
	"os"
	"runtime/debug"
)

// tuneRuntimeForExchangeBurst raises the GC trigger ratio for the short,
// high-concurrency exchange bursts used by the latency acceptance checks.
// At the default ratio the allocation burst creates mark-assist stalls that
// inflate p99 by several milliseconds even though each exchange is cheap.
// An explicit GOGC value from the environment is left untouched.
func init() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
}
