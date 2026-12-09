package task

import (
	"errors"
	"sync"
)

// Errors reported while validating configuration, parsing a query, expanding
// fragments and enforcing the admission limits.
var (
	ErrInvalidConfig      = errors.New("invalid gate configuration")
	ErrInvalidRequest     = errors.New("invalid admission request")
	ErrInvalidFieldSpec   = errors.New("invalid field specification")
	ErrInvalidQuery       = errors.New("invalid query")
	ErrQueryTooLarge      = errors.New("query exceeds the byte limit")
	ErrMissingVariable    = errors.New("variable has no value and no default")
	ErrFragmentCycle      = errors.New("fragment cycle detected")
	ErrFragmentDepth      = errors.New("fragment nesting depth exceeds the limit")
	ErrDuplicateDirective = errors.New("directive repeated on one location")
	ErrPaginationLimit    = errors.New("pagination value outside the allowed range")
	ErrDepthExceeded      = errors.New("query depth exceeds the limit")
	ErrComplexityExceeded = errors.New("query complexity exceeds the limit")
	ErrAliasAmplified     = errors.New("alias amplification detected")
	ErrFragmentAmplified  = errors.New("fragment amplification detected")
	ErrBatchTooLarge      = errors.New("batch exceeds the operation limit")
	ErrStaleTick          = errors.New("logical time moves backwards")
	ErrBadSnapshot        = errors.New("malformed gate snapshot")

	// ErrPersistedConflict is returned when a persisted query id is already
	// bound to a different body. The existing binding is never replaced.
	ErrPersistedConflict = errors.New("persisted query id is bound to a different body")
	// ErrUnknownPersisted is returned for an id that was never registered.
	ErrUnknownPersisted = errors.New("unknown persisted query id")
)

// GateConfig carries the structural limits, the per-window token budgets and
// the logical window length used by the admission gate. Every field must be
// positive.
//
// MaxFragmentDepth limits how many named fragments may appear on one
// expansion path, counting the first spread as 1. MaxFragmentUses limits the
// number of syntactic spreads of one fragment name. MaxFragmentExpansions
// limits the total number of spread occurrences produced while expanding the
// document, including spreads nested inside other fragments. WindowBudget is
// the per-client token allowance of one window and GlobalWindowBudget is the
// allowance shared by every client in the same window.
type GateConfig struct {
	MaxDepth              int
	MaxComplexity         int
	MaxAliases            int
	MaxFragments          int
	MaxFragmentUses       int
	MaxFragmentDepth      int
	MaxFragmentExpansions int
	MaxAliasFanout        int
	MaxBatchOperations    int
	MaxPageSize           int
	MaxQueryBytes         int
	WindowTicks           int64
	WindowBudget          int
	GlobalWindowBudget    int
	DefaultWeight         int
}

// FieldSpec describes one field known to the cost model. Path is the dotted
// path from the operation root. List marks a field whose first/last argument
// multiplies the cost of the field and every descendant. Weight is the base
// cost of one occurrence of the field. An unregistered path uses
// DefaultWeight and is not a list.
type FieldSpec struct {
	Path   string
	Weight int
	List   bool
}

// CostItem is one field occurrence returned by Explain. PageSize is the page
// size of the field itself (1 for a non-list field or a list field without
// first/last). Multiplier is the product of the page size of every enclosing
// list field and of the field itself. Cost is Weight multiplied by Multiplier.
type CostItem struct {
	Path       string
	Alias      string
	Weight     int
	PageSize   int
	Multiplier int
	Cost       int
	Line       int
	Column     int
}

// Operation reports the metrics of one operation in a compiled query.
// Fragments is the number of named fragment definitions in the document.
type Operation struct {
	Name       string
	Kind       string
	Depth      int
	Complexity int
	Fields     int
	Aliases    int
	Fragments  int
}

// Document is the compiled form of one query. Fragment spreads are already
// expanded and variable defaults are already substituted. Fragments is the
// number of distinct named fragment definitions.
type Document struct {
	Operations  []Operation
	Depth       int
	Complexity  int
	Fields      int
	Aliases     int
	Fragments   int
	Fingerprint string
}

// Request is one admission request from a client.
type Request struct {
	Client    string
	Query     string
	Variables map[string]any
	At        int64
}

// Decision is the outcome of one admission. Policy rejections are reported by
// Allowed, Stage and Reason with a nil error; malformed requests and stale
// logical time are returned as errors. Stage is "ok" on success or one of
// "parse", "variable", "depth", "complexity", "alias", "fragment",
// "pagination", "budget" and "cache". Every rejection carries a non-empty
// Reason. Path is the dotted field path without aliases or the operation name,
// and Line and Column are the 1-based position of the field name that owns the
// offending argument or repetition. Depth, Complexity, Aliases and Fragments
// carry the computed metrics even when the request is rejected. Remaining is
// the client budget remaining after the decision; a rejection consumes
// nothing. The first admission attempt for a client, including a policy or
// cache rejection, initializes its window and the shared window, so Remaining
// starts at the full allowance.
type Decision struct {
	Allowed     bool
	Stage       string
	Reason      string
	Path        string
	Line        int
	Column      int
	Depth       int
	Complexity  int
	Cost        int
	Aliases     int
	Fragments   int
	Remaining   int
	Fingerprint string
}

// BatchRequest is a group of queries admitted atomically for one client. A nil
// Variables slice applies to every query; otherwise its length must equal the
// number of queries.
type BatchRequest struct {
	Client    string
	Queries   []string
	Variables []map[string]any
	At        int64
}

// BatchDecision reports the outcome of a batch. A rejected batch consumes no
// budget and names the index that crossed the limit. Decisions always has one
// entry per query; entries after RejectIndex are zero because they are not
// evaluated. TotalCost is the aggregate cost of an allowed batch and 0 for a
// rejected batch.
type BatchDecision struct {
	Allowed     bool
	Decisions   []Decision
	TotalCost   int
	Remaining   int
	RejectIndex int
	Fingerprint string
}

// BudgetState is the token budget of one client in the current logical window.
// Refilled is the number of tokens added by window refills.
type BudgetState struct {
	Client      string
	WindowStart int64
	Remaining   int
	Refilled    int64
	Consumed    int
	Rejected    int
}

// GateStats reports the accumulated admission counters. Requests counts one
// entry per Admit or AdmitPersisted call and one per query in AdmitBatch.
// Allowed and Rejected count admissions, not batch containers. BatchRejects
// counts rejected batches, CacheRejects counts persisted-query policy
// rejections and CycleRejects counts fragment cycles separately from the other
// fragment rejections.
type GateStats struct {
	Requests          int
	Allowed           int
	Rejected          int
	DepthRejects      int
	ComplexityRejects int
	AliasRejects      int
	FragmentRejects   int
	CycleRejects      int
	DirectiveRejects  int
	PaginationRejects int
	VariableRejects   int
	ParseRejects      int
	BatchRejects      int
	BudgetRejects     int
	CacheRejects      int
	Snapshots         int
	Restores          int
}

// PersistedQuery is one server-side query body bound to a client supplied id.
// Generation starts at 1 and is incremented by InvalidatePersisted.
type PersistedQuery struct {
	ID         string
	Query      string
	Generation int64
}

// PersistedRequest is one admission against the persisted query cache. Query
// is optional: when non-empty it must normalise to the stored body. Generation
// must equal the current generation of the stored entry.
type PersistedRequest struct {
	Client     string
	QueryID    string
	Query      string
	Generation int64
	Variables  map[string]any
	At         int64
}

// GraphqlCostGate owns the field cost table, the per-client budgets, the
// shared window budget, the persisted query cache and the admission counters.
type GraphqlCostGate struct {
	mu          sync.Mutex
	cfg         GateConfig
	fields      map[string]FieldSpec
	now         int64
	budgets     map[string]BudgetState
	global      BudgetState
	persisted   map[string]PersistedQuery
	stats       GateStats
	globalReady bool
}

// NewGraphqlCostGate builds a gate with the supplied limits. The configuration
// is validated by SetLimits before the first admission.
func NewGraphqlCostGate(cfg GateConfig) *GraphqlCostGate {
	return &GraphqlCostGate{
		cfg:       cfg,
		fields:    make(map[string]FieldSpec),
		budgets:   make(map[string]BudgetState),
		persisted: make(map[string]PersistedQuery),
	}
}

// DefaultGateConfig returns the baseline limits: depth 16, complexity 10000,
// 64 aliases, 32 fragments, 4 uses per fragment, fragment nesting depth 8, 64
// total fragment expansions, 4 aliases per field, 8 operations per batch, page
// size 100, 64 KiB per query, a 10000 token budget per client per 1000 logical
// ticks and a 10000 token shared budget per window.
func DefaultGateConfig() GateConfig {
	return GateConfig{
		MaxDepth:              16,
		MaxComplexity:         10000,
		MaxAliases:            64,
		MaxFragments:          32,
		MaxFragmentUses:       4,
		MaxFragmentDepth:      8,
		MaxFragmentExpansions: 64,
		MaxAliasFanout:        4,
		MaxBatchOperations:    8,
		MaxPageSize:           100,
		MaxQueryBytes:         65536,
		WindowTicks:           1000,
		WindowBudget:          10000,
		GlobalWindowBudget:    10000,
		DefaultWeight:         1,
	}
}

// Config returns the limits currently installed.
func (g *GraphqlCostGate) Config() GateConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}
