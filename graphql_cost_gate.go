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
	mu        sync.Mutex
	cfg       GateConfig
	fields    map[string]FieldSpec
	now       int64
	budgets   map[string]BudgetState
	global    BudgetState
	persisted map[string]PersistedQuery
	stats     GateStats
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
	return g.cfg
}

// DefineField registers or replaces one field cost specification. The path
// must be a non-empty dotted path whose segments are non-empty, the weight must
// be positive and the path may not start or end with a dot. A malformed spec
// returns ErrInvalidFieldSpec and leaves the table untouched.
func (g *GraphqlCostGate) DefineField(spec FieldSpec) error {
	return errNotImplemented
}

// SetLimits validates and installs a new configuration. Every limit and the
// default weight must be positive; otherwise ErrInvalidConfig is returned and
// the previous configuration stays in place. Existing budgets are not reset.
func (g *GraphqlCostGate) SetLimits(cfg GateConfig) error {
	return errNotImplemented
}

// Compile parses one operation, expands named and inline fragments, resolves
// variable defaults and computes depth, complexity, field and alias counts.
// When a structural limit error is returned the returned Document still
// carries the computed metrics where possible. Complexity is the sum over
// field occurrences of the field weight multiplied by the page size of every
// enclosing list field and of the field itself; a list field without first or
// last has page size 1. An alias and every fragment spread create separate
// occurrences, and a fragment spread contributes the fragment fields again at
// the depth of the spread.
//
// A named fragment is expanded at the depth of its spread. A cycle is reported
// as ErrFragmentCycle. A chain of more than MaxFragmentDepth named fragments on
// one expansion path is reported as ErrFragmentDepth. More than
// MaxFragmentUses syntactic spreads of one fragment name, or more than
// MaxFragmentExpansions total spread occurrences after expansion, are reported
// as ErrFragmentAmplified. More than MaxFragments distinct definitions are also
// ErrFragmentAmplified. A directive repeated on the same field or operation is
// reported as ErrDuplicateDirective. A first/last value that is not a positive
// integer, that names both first and last, or that exceeds MaxPageSize is
// reported as ErrPaginationLimit. A query larger than MaxQueryBytes is
// reported as ErrQueryTooLarge before parsing. Empty or syntactically invalid
// text and documents without exactly one operation are ErrInvalidQuery.
//
// Compile does not enforce MaxDepth, MaxComplexity or the alias limits; those
// are admission policies enforced by Admit.
func (g *GraphqlCostGate) Compile(query string, vars map[string]any) (Document, error) {
	return Document{}, errNotImplemented
}

// Fingerprint returns a stable digest of the query text and the resolved
// variable values. Insignificant whitespace differences must not change the
// digest, while a different selection, alias, argument or variable value must.
// Fingerprint does not enforce admission limits.
func (g *GraphqlCostGate) Fingerprint(query string, vars map[string]any) (string, error) {
	return "", errNotImplemented
}

// Admit compiles one request and enforces depth, complexity, alias, fragment,
// pagination and token-budget limits. Policy rejections return a Decision with
// Allowed false and a nil error. A rejected request consumes no budget.
//
// An empty client or empty query is ErrInvalidRequest. A request whose At is
// older than the logical clock is ErrStaleTick. A request whose At is newer
// advances the clock through the same refill path as Advance before admission.
// Structural compile errors are converted into policy rejections with the
// stages "parse", "variable", "fragment" or "pagination" and a nil error.
// After a successful compile the checks run in the order depth, alias fanout,
// alias total, complexity, budget. The alias Path is the field name without
// the alias, and the location is the first occurrence that crosses the limit.
// Budget rejection names the stage "budget" when either the client budget or
// the shared global budget is exhausted. On success the cost is deducted from
// both budgets.
func (g *GraphqlCostGate) Admit(req Request) (Decision, error) {
	return Decision{}, errNotImplemented
}

// AdmitBatch evaluates every query and reserves the aggregate cost
// atomically. If any query or the aggregate budget fails, the whole batch is
// rejected, RejectIndex names the failing position and no budget is consumed.
// More than MaxBatchOperations queries returns ErrBatchTooLarge; an empty batch
// or a non-nil Variables slice whose length differs from the number of queries
// returns ErrInvalidRequest. A nil Variables slice applies to every query. A
// stale At is ErrStaleTick. The first batch attempt for a client, including a
// rejection, initializes its window and the shared window. Aggregate cost is
// checked against both the client and shared budgets, and the position that
// would cross either limit becomes the RejectIndex with stage "budget". On
// success the aggregate cost is deducted once from both budgets and TotalCost
// is the sum of the query costs. Fingerprint is a stable digest over the query
// fingerprints and variables.
func (g *GraphqlCostGate) AdmitBatch(req BatchRequest) (BatchDecision, error) {
	return BatchDecision{}, errNotImplemented
}

// Explain returns one CostItem per field occurrence in source order after
// fragment expansion. Paths are dotted and contain no operation name. For a
// field reached through a fragment spread the position is the field definition
// site.
func (g *GraphqlCostGate) Explain(query string, vars map[string]any) ([]CostItem, error) {
	return nil, errNotImplemented
}

// Budget returns the token budget of one client in the current window. A
// client that has not made an admission attempt in the current run reports a
// zero state.
func (g *GraphqlCostGate) Budget(client string) BudgetState {
	return BudgetState{}
}

// GlobalBudget returns the shared token budget of the current window. Client
// is empty in the returned state. Before the first admission attempt of a run
// it reports a zero state.
func (g *GraphqlCostGate) GlobalBudget() BudgetState {
	return BudgetState{}
}

// Advance moves the logical clock forward and refills every client and the
// shared budget whose window has elapsed. The new window start is At rounded
// down to a multiple of WindowTicks. Moving backwards is reported as
// ErrStaleTick and leaves the clock and budgets untouched.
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

// Reset clears budgets, the shared budget, the logical clock and the counters
// while keeping the configuration, the field cost table and the persisted
// query cache.
func (g *GraphqlCostGate) Reset() error {
	return errNotImplemented
}

// RegisterPersisted binds query to id. A new id starts at generation 1. The
// same id with a body that normalises to the same query is idempotent and
// returns the existing entry. The same id with a different body is
// ErrPersistedConflict and leaves the cache untouched. An empty id is
// ErrInvalidRequest and an empty body is ErrInvalidQuery.
func (g *GraphqlCostGate) RegisterPersisted(id, query string) (PersistedQuery, error) {
	return PersistedQuery{}, errNotImplemented
}

// InvalidatePersisted increments the generation of an existing persisted query
// so that requests carrying the previous generation are rejected. The body is
// kept. An unknown id is ErrUnknownPersisted.
func (g *GraphqlCostGate) InvalidatePersisted(id string) (PersistedQuery, error) {
	return PersistedQuery{}, errNotImplemented
}

// Persisted returns the current binding of a persisted query id.
func (g *GraphqlCostGate) Persisted(id string) (PersistedQuery, bool) {
	return PersistedQuery{}, false
}

// AdmitPersisted admits the stored body of a persisted query. An unknown id is
// ErrUnknownPersisted. A non-empty Query that does not normalise to the stored
// body is a "cache" rejection (cache pollution). A Generation that differs
// from the stored generation is also a "cache" rejection (stale generation).
// Otherwise the stored body is admitted exactly as Admit would admit it, with
// the same limits and budgets, and the decision fingerprint is the stored
// body's fingerprint. Cache rejections consume no budget but still initialize
// the client and shared windows.
func (g *GraphqlCostGate) AdmitPersisted(req PersistedRequest) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Snapshot serialises the configuration, the field table, the logical clock,
// the per-client budgets, the shared budget, the persisted query cache and the
// counters. It increments the Snapshots counter.
func (g *GraphqlCostGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot. The payload is
// validated completely into temporary structures before anything is swapped
// in. A malformed payload returns ErrBadSnapshot and leaves every part of the
// existing state untouched. A successful restore also increments Restores.
func (g *GraphqlCostGate) Restore(data []byte) error {
	return errNotImplemented
}
