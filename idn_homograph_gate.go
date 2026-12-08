package task

import (
	"container/list"
	"errors"
	"sync"
)

// Errors reported while publishing brand words and evaluating domains.
var (
	ErrInvalidRequest    = errors.New("invalid request")
	ErrInvalidBrand      = errors.New("invalid brand entry")
	ErrDuplicateBrand    = errors.New("duplicate brand and top level domain")
	ErrInvalidDomain     = errors.New("invalid domain")
	ErrPunycodeRoundTrip = errors.New("punycode round trip mismatch")
	ErrSegmentBudget     = errors.New("segment length budget exceeded")
	ErrCandidateBudget   = errors.New("brand candidate budget exceeded")
	ErrEditBudget        = errors.New("edit distance budget exceeded")
	ErrBadSnapshot       = errors.New("malformed brand snapshot")
)

// Domain verdict results.
const (
	ResultNormal    = "normal"
	ResultHomograph = "homograph"
	ResultRejected  = "rejected"
)

// BrandEntry is one protected brand word scoped to a top level domain.
type BrandEntry struct {
	Brand string
	Tld   string
}

// IdnConfig bounds segment length, candidate brands and edit work.
type IdnConfig struct {
	MaxSegmentRunes int
	MaxCandidates   int
	MaxDistance     int
	MaxEdits        int
}

// Verdict is the evaluation record of one domain.
type Verdict struct {
	Domain           string
	RawSegments      []string
	SkeletonSegments []string
	Scripts          []string
	Brand            string
	Distance         int
	MixedScript      bool
	BrandApprox      bool
	RoundTrip        bool
	Result           string
}

// IdnStats reports evaluation and budget counters.
type IdnStats struct {
	Evaluations        int
	Homographs         int
	Rejected           int
	MixedScriptHits    int
	BrandMatches       int
	BudgetRejections   int
	SnapshotGeneration string
	EditDistanceCalls  int
	CandidateChecks    int
	VerdictCacheHits   int
	VerdictCacheMisses int
}

// IdnHomographGate owns the protected brand snapshot and the verdict cache.
type IdnHomographGate struct {
	cfg IdnConfig
	mu  sync.Mutex

	generation string
	snapshot   *brandSnapshot
	cache      map[string]*list.Element
	lru        *list.List
	stats      IdnStats
}
