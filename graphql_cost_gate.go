package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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
	ErrDuplicateDirective = errors.New("directive repeated on one location")
	ErrPaginationLimit    = errors.New("pagination value outside the allowed range")
	ErrDepthExceeded      = errors.New("query depth exceeds the limit")
	ErrComplexityExceeded = errors.New("query complexity exceeds the limit")
	ErrAliasAmplified     = errors.New("alias amplification detected")
	ErrFragmentAmplified  = errors.New("fragment amplification detected")
	ErrBatchTooLarge      = errors.New("batch exceeds the operation limit")
	ErrStaleTick          = errors.New("logical time moves backwards")
	ErrBadSnapshot        = errors.New("malformed gate snapshot")
)

// GateConfig carries the structural limits, the per-window token budget and
// the logical window length used by the admission gate.
type GateConfig struct {
	MaxDepth           int
	MaxComplexity      int
	MaxAliases         int
	MaxFragments       int
	MaxFragmentUses    int
	MaxAliasFanout     int
	MaxBatchOperations int
	MaxPageSize        int
	MaxQueryBytes      int
	WindowTicks        int64
	WindowBudget       int
	DefaultWeight      int
}

// FieldSpec describes one field known to the cost model. Path is the dotted
// path from the operation root. List marks a field whose first/last argument
// multiplies the cost of the field and every descendant. Weight is the base
// cost of one occurrence of the field.
type FieldSpec struct {
	Path   string
	Weight int
	List   bool
}

// CostItem is one field occurrence returned by Explain.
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

// Operation reports the metrics of the single operation in a compiled query.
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
// expanded and variable defaults are already substituted.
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
// "pagination" and "budget". Path is the dotted field path without aliases or
// the operation name, and Line and Column are the 1-based position of the
// field name that owns the offending argument or repetition. Depth,
// Complexity, Aliases and Fragments carry the computed metrics even when the
// request is rejected.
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

// BatchRequest is a group of queries admitted atomically for one client.
type BatchRequest struct {
	Client    string
	Queries   []string
	Variables []map[string]any
	At        int64
}

// BatchDecision reports the outcome of a batch. A rejected batch consumes no
// budget and names the index that crossed the limit.
type BatchDecision struct {
	Allowed     bool
	Decisions   []Decision
	TotalCost   int
	Remaining   int
	RejectIndex int
	Fingerprint string
}

// BudgetState is the token budget of one client in the current logical window.
type BudgetState struct {
	Client      string
	WindowStart int64
	Remaining   int
	Refilled    int64
	Consumed    int
	Rejected    int
}

// GateStats reports the accumulated admission counters.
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
	Snapshots         int
	Restores          int
}

// GraphqlCostGate owns the field cost table, the per-client budgets and the
// admission counters.
type GraphqlCostGate struct {
	mu      sync.Mutex
	cfg     GateConfig
	fields  map[string]FieldSpec
	now     int64
	budgets map[string]BudgetState
	stats   GateStats
}

// NewGraphqlCostGate builds a gate with the supplied limits. The configuration
// is validated by SetLimits before the first admission.
func NewGraphqlCostGate(cfg GateConfig) *GraphqlCostGate {
	return &GraphqlCostGate{
		cfg:     cfg,
		fields:  make(map[string]FieldSpec),
		budgets: make(map[string]BudgetState),
	}
}

// DefaultGateConfig returns the baseline limits: depth 16, complexity 10000,
// 64 aliases, 32 fragments, 4 uses per fragment, 4 aliases per field, 8
// operations per batch, page size 100, 64 KiB per query and a 10000 token
// budget per 1000 logical ticks.
func DefaultGateConfig() GateConfig {
	return GateConfig{
		MaxDepth:           16,
		MaxComplexity:      10000,
		MaxAliases:         64,
		MaxFragments:       32,
		MaxFragmentUses:    4,
		MaxAliasFanout:     4,
		MaxBatchOperations: 8,
		MaxPageSize:        100,
		MaxQueryBytes:      65536,
		WindowTicks:        1000,
		WindowBudget:       10000,
		DefaultWeight:      1,
	}
}

// Config returns the limits currently installed.
func (g *GraphqlCostGate) Config() GateConfig {
	return g.cfg
}

// DefineField registers or replaces one field cost specification. The path
// must be a non-empty dotted path and the weight must be positive.
func (g *GraphqlCostGate) DefineField(spec FieldSpec) error {
	return errNotImplemented
}

// SetLimits validates and installs a new configuration. Every limit and the
// default weight must be positive; otherwise ErrInvalidConfig is returned and
// the previous configuration stays in place.
func (g *GraphqlCostGate) SetLimits(cfg GateConfig) error {
	return errNotImplemented
}

// Compile parses one operation, expands named and inline fragments, resolves
// variable defaults and computes depth, complexity, field and alias counts.
// When a limit error is returned the returned Document still carries the
// computed metrics. Complexity is the sum over field occurrences of the field
// weight multiplied by the page size of every enclosing list field and of the
// field itself; a list field without first or last has page size 1. An alias
// and every fragment spread create separate occurrences.
//
// A named fragment is expanded at the depth of its spread and every spread
// contributes the fragment fields again. A cycle is reported as
// ErrFragmentCycle. A directive repeated on the same field or operation is
// reported as ErrDuplicateDirective. A first/last value that is not a positive
// integer, that names both first and last, or that exceeds MaxPageSize is
// reported as ErrPaginationLimit. A query larger than MaxQueryBytes is
// reported as ErrQueryTooLarge before parsing.
func (g *GraphqlCostGate) Compile(query string, vars map[string]any) (Document, error) {
	return Document{}, errNotImplemented
}

// Fingerprint returns a stable digest of the query text and the resolved
// variable values. Whitespace differences must not change the digest.
func (g *GraphqlCostGate) Fingerprint(query string, vars map[string]any) (string, error) {
	return "", errNotImplemented
}

// Admit compiles one request and enforces depth, complexity, alias, fragment,
// pagination and token-budget limits. Policy rejections return a Decision with
// Allowed false and a nil error. A rejected request consumes no budget.
func (g *GraphqlCostGate) Admit(req Request) (Decision, error) {
	return Decision{}, errNotImplemented
}

// AdmitBatch evaluates every query and reserves the aggregate cost
// atomically. If any query or the aggregate budget fails, the whole batch is
// rejected, RejectIndex names the failing position and no budget is consumed.
// More than MaxBatchOperations queries returns ErrBatchTooLarge. A nil
// Variables slice applies to every query; otherwise its length must equal the
// number of queries.
func (g *GraphqlCostGate) AdmitBatch(req BatchRequest) (BatchDecision, error) {
	return BatchDecision{}, errNotImplemented
}

// Explain returns one CostItem per field occurrence in source order after
// fragment expansion. Paths are dotted and contain no operation name.
func (g *GraphqlCostGate) Explain(query string, vars map[string]any) ([]CostItem, error) {
	return nil, errNotImplemented
}

// Budget returns the token budget of one client in the current window.
func (g *GraphqlCostGate) Budget(client string) BudgetState {
	return BudgetState{}
}

// Advance moves the logical clock forward and refills every client whose
// window has elapsed. Moving backwards is reported as ErrStaleTick.
func (g *GraphqlCostGate) Advance(now int64) error {
	return errNotImplemented
}

// Now returns the logical clock of the gate.
func (g *GraphqlCostGate) Now() int64 {
	return 0
}

// Stats returns the accumulated admission counters.
func (g *GraphqlCostGate) Stats() GateStats {
	return GateStats{}
}

// Reset clears budgets, the logical clock and the counters while keeping the
// configuration and the field cost table.
func (g *GraphqlCostGate) Reset() error {
	return errNotImplemented
}

// Snapshot serialises the configuration, the field table, the logical clock,
// the per-client budgets and the counters.
func (g *GraphqlCostGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot. A malformed payload
// returns ErrBadSnapshot and leaves the existing state untouched.
func (g *GraphqlCostGate) Restore(data []byte) error {
	return errNotImplemented
}
