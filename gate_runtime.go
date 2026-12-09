package task

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

func (g *GraphqlCostGate) DefineField(spec FieldSpec) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateFieldSpec(spec); err != nil {
		return err
	}
	if g.fields == nil {
		g.fields = make(map[string]FieldSpec)
	}
	g.fields[spec.Path] = spec
	return nil
}

func (g *GraphqlCostGate) SetLimits(config GateConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateGateConfig(config); err != nil {
		return err
	}
	g.cfg = config
	return nil
}

func (g *GraphqlCostGate) Compile(query string, variables map[string]any) (Document, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	document, _, err := g.compileLocked(query, variables)
	return document, err
}

func (g *GraphqlCostGate) Explain(query string, variables map[string]any) ([]CostItem, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, items, err := g.compileLocked(query, variables)
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (g *GraphqlCostGate) Fingerprint(query string, variables map[string]any) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.fingerprintLocked(query, variables)
}

func (g *GraphqlCostGate) fingerprintLocked(query string, variables map[string]any) (string, error) {
	document, err := parseGraphQLDocument(query)
	if err != nil {
		return "", err
	}
	return fingerprintGraphQLDocument(document, variables)
}

func (g *GraphqlCostGate) Budget(client string) BudgetState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.budgets[client]
}

func (g *GraphqlCostGate) GlobalBudget() BudgetState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.global
}

func (g *GraphqlCostGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *GraphqlCostGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

func (g *GraphqlCostGate) Advance(now int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now < g.now {
		return fmt.Errorf("%w: advance to %d while logical clock is %d", ErrStaleTick, now, g.now)
	}
	g.advanceWindowLocked(now)
	return nil
}

func (g *GraphqlCostGate) Reset() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.budgets = make(map[string]BudgetState)
	g.global = BudgetState{}
	g.globalReady = false
	g.now = 0
	g.stats = GateStats{}
	return nil
}

func (g *GraphqlCostGate) advanceWindowLocked(now int64) {
	g.now = now
	windowStart := floorWindowStart(now, g.cfg.WindowTicks)
	for client, state := range g.budgets {
		if state.WindowStart == windowStart {
			continue
		}
		state.WindowStart = windowStart
		state.Remaining = g.cfg.WindowBudget
		state.Consumed = 0
		state.Rejected = 0
		state.Refilled += int64(g.cfg.WindowBudget)
		g.budgets[client] = state
	}
	if g.globalReady && g.global.WindowStart != windowStart {
		g.global.WindowStart = windowStart
		g.global.Remaining = g.cfg.GlobalWindowBudget
		g.global.Consumed = 0
		g.global.Rejected = 0
		g.global.Refilled += int64(g.cfg.GlobalWindowBudget)
	}
}

func (g *GraphqlCostGate) prepareWindowLocked(client string, at int64) (BudgetState, error) {
	if at < g.now {
		return BudgetState{}, fmt.Errorf("%w: request time %d is before clock %d", ErrStaleTick, at, g.now)
	}
	if at > g.now {
		g.advanceWindowLocked(at)
	}
	windowStart := floorWindowStart(g.now, g.cfg.WindowTicks)
	state, exists := g.budgets[client]
	if !exists {
		state = BudgetState{Client: client, WindowStart: windowStart, Remaining: g.cfg.WindowBudget}
		g.budgets[client] = state
	} else if state.WindowStart != windowStart {
		state.WindowStart = windowStart
		state.Remaining = g.cfg.WindowBudget
		state.Consumed = 0
		state.Rejected = 0
		state.Refilled += int64(g.cfg.WindowBudget)
		g.budgets[client] = state
	}
	if !g.globalReady {
		g.global = BudgetState{WindowStart: windowStart, Remaining: g.cfg.GlobalWindowBudget}
		g.globalReady = true
	} else if g.global.WindowStart != windowStart {
		g.global.WindowStart = windowStart
		g.global.Remaining = g.cfg.GlobalWindowBudget
		g.global.Consumed = 0
		g.global.Rejected = 0
		g.global.Refilled += int64(g.cfg.GlobalWindowBudget)
	}
	return g.budgets[client], nil
}

func (g *GraphqlCostGate) Admit(request Request) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if request.Client == "" {
		return Decision{}, fmt.Errorf("%w: client is required", ErrInvalidRequest)
	}
	if request.Query == "" {
		return Decision{}, fmt.Errorf("%w: query is required", ErrInvalidRequest)
	}
	if request.At < g.now {
		return Decision{}, fmt.Errorf("%w: request time %d is before clock %d", ErrStaleTick, request.At, g.now)
	}
	if _, err := g.prepareWindowLocked(request.Client, request.At); err != nil {
		return Decision{}, err
	}
	g.stats.Requests++
	return g.evaluateAdmissionLocked(request.Client, request.Query, request.Variables), nil
}

func (g *GraphqlCostGate) evaluateAdmissionLocked(client string, query string, variables map[string]any) Decision {
	state := g.budgets[client]
	document, items, err := g.compileLocked(query, variables)
	if err != nil {
		decision := compileRejectionDecision(err, document, state.Remaining)
		g.stats.Rejected++
		g.countCompileRejection(err)
		return decision
	}
	if rejection, ok, stage := policyRejection(document, items, g.cfg, state.Remaining); ok {
		g.stats.Rejected++
		g.countPolicyRejection(stage)
		return rejection
	}
	if document.Complexity > state.Remaining || document.Complexity > g.global.Remaining {
		decision := decisionFromDocument(document, state.Remaining)
		decision.Stage = "budget"
		var reason string
		if document.Complexity > state.Remaining {
			reason = fmt.Sprintf("client %q window budget exhausted: cost %d exceeds remaining %d", client, document.Complexity, state.Remaining)
		}
		if document.Complexity > g.global.Remaining {
			if reason != "" {
				reason += "; "
			}
			reason += fmt.Sprintf("global window budget exhausted: cost %d exceeds remaining %d", document.Complexity, g.global.Remaining)
		}
		decision.Reason = reason
		g.stats.Rejected++
		g.stats.BudgetRejects++
		return decision
	}

	state.Remaining -= document.Complexity
	state.Consumed += document.Complexity
	g.budgets[client] = state
	g.global.Remaining -= document.Complexity
	g.global.Consumed += document.Complexity
	g.stats.Allowed++
	return Decision{
		Allowed:     true,
		Stage:       "ok",
		Depth:       document.Depth,
		Complexity:  document.Complexity,
		Cost:        document.Complexity,
		Aliases:     document.Aliases,
		Fragments:   document.Fragments,
		Remaining:   state.Remaining,
		Fingerprint: document.Fingerprint,
	}
}

func (g *GraphqlCostGate) countCompileRejection(err error) {
	switch {
	case errors.Is(err, ErrFragmentCycle):
		g.stats.FragmentRejects++
		g.stats.CycleRejects++
	case errors.Is(err, ErrFragmentDepth), errors.Is(err, ErrFragmentAmplified):
		g.stats.FragmentRejects++
	case errors.Is(err, ErrPaginationLimit):
		g.stats.PaginationRejects++
	case errors.Is(err, ErrMissingVariable):
		g.stats.VariableRejects++
	case errors.Is(err, ErrDuplicateDirective):
		g.stats.DirectiveRejects++
	case errors.Is(err, ErrInvalidQuery), errors.Is(err, ErrQueryTooLarge):
		g.stats.ParseRejects++
	default:
		g.stats.ParseRejects++
	}
}

func (g *GraphqlCostGate) countPolicyRejection(stage string) {
	switch stage {
	case "depth":
		g.stats.DepthRejects++
	case "alias":
		g.stats.AliasRejects++
	case "complexity":
		g.stats.ComplexityRejects++
	case "budget":
		g.stats.BudgetRejects++
	}
}

func (g *GraphqlCostGate) AdmitBatch(request BatchRequest) (BatchDecision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if request.Client == "" {
		return BatchDecision{}, fmt.Errorf("%w: client is required", ErrInvalidRequest)
	}
	if len(request.Queries) == 0 {
		return BatchDecision{}, fmt.Errorf("%w: batch must contain at least one query", ErrInvalidRequest)
	}
	if len(request.Queries) > g.cfg.MaxBatchOperations {
		return BatchDecision{}, fmt.Errorf("%w: batch contains %d queries; limit is %d", ErrBatchTooLarge, len(request.Queries), g.cfg.MaxBatchOperations)
	}
	if request.Variables != nil && len(request.Variables) != len(request.Queries) {
		return BatchDecision{}, fmt.Errorf("%w: variables slice length %d does not match %d queries", ErrInvalidRequest, len(request.Variables), len(request.Queries))
	}
	if request.At < g.now {
		return BatchDecision{}, fmt.Errorf("%w: request time %d is before clock %d", ErrStaleTick, request.At, g.now)
	}
	state, err := g.prepareWindowLocked(request.Client, request.At)
	if err != nil {
		return BatchDecision{}, err
	}

	queryCount := len(request.Queries)
	decisions := make([]Decision, queryCount)
	g.stats.Requests += queryCount
	aggregateCost := 0

	for index, query := range request.Queries {
		var variables map[string]any
		if request.Variables != nil {
			variables = request.Variables[index]
		}
		document, items, compileErr := g.compileLocked(query, variables)
		if compileErr != nil {
			decisions[index] = compileRejectionDecision(compileErr, document, state.Remaining)
			g.stats.Rejected++
			g.countCompileRejection(compileErr)
			g.stats.BatchRejects++
			return BatchDecision{
				Allowed:     false,
				Decisions:   decisions,
				TotalCost:   0,
				Remaining:   state.Remaining,
				RejectIndex: index,
				Fingerprint: g.batchFingerprintLocked(request),
			}, nil
		}
		if rejection, ok, stage := policyRejection(document, items, g.cfg, state.Remaining); ok {
			decisions[index] = rejection
			g.stats.Rejected++
			g.countPolicyRejection(stage)
			g.stats.BatchRejects++
			return BatchDecision{
				Allowed:     false,
				Decisions:   decisions,
				TotalCost:   0,
				Remaining:   state.Remaining,
				RejectIndex: index,
				Fingerprint: g.batchFingerprintLocked(request),
			}, nil
		}

		aggregateCost = saturatingAdd(aggregateCost, document.Complexity)
		decisions[index] = Decision{
			Allowed:     true,
			Stage:       "ok",
			Depth:       document.Depth,
			Complexity:  document.Complexity,
			Cost:        document.Complexity,
			Aliases:     document.Aliases,
			Fragments:   document.Fragments,
			Remaining:   state.Remaining,
			Fingerprint: document.Fingerprint,
		}
		if aggregateCost > state.Remaining || aggregateCost > g.global.Remaining {
			budgetDecision := decisionFromDocument(document, state.Remaining)
			budgetDecision.Stage = "budget"
			budgetDecision.Reason = fmt.Sprintf("batch aggregate cost %d crosses a window budget at query %d; client remaining %d, global remaining %d", aggregateCost, index, state.Remaining, g.global.Remaining)
			decisions[index] = budgetDecision
			g.stats.Rejected++
			g.stats.BudgetRejects++
			g.stats.BatchRejects++
			return BatchDecision{
				Allowed:     false,
				Decisions:   decisions,
				TotalCost:   0,
				Remaining:   state.Remaining,
				RejectIndex: index,
				Fingerprint: g.batchFingerprintLocked(request),
			}, nil
		}
	}

	state.Remaining -= aggregateCost
	state.Consumed += aggregateCost
	g.budgets[request.Client] = state
	g.global.Remaining -= aggregateCost
	g.global.Consumed += aggregateCost
	g.stats.Allowed += queryCount
	for index := range decisions {
		decisions[index].Allowed = true
		decisions[index].Stage = "ok"
		decisions[index].Reason = ""
		decisions[index].Remaining = state.Remaining
	}
	return BatchDecision{
		Allowed:     true,
		Decisions:   decisions,
		TotalCost:   aggregateCost,
		Remaining:   state.Remaining,
		RejectIndex: -1,
		Fingerprint: g.batchFingerprintLocked(request),
	}, nil
}

func (g *GraphqlCostGate) batchFingerprintLocked(request BatchRequest) string {
	hash := sha256.New()
	for index, query := range request.Queries {
		var variables map[string]any
		if request.Variables != nil {
			variables = request.Variables[index]
		}
		fingerprint, err := g.fingerprintLocked(query, variables)
		if err != nil {
			sum := sha256.Sum256([]byte(query))
			fingerprint = hex.EncodeToString(sum[:])
		}
		_, _ = hash.Write([]byte(fmt.Sprintf("%d:", index)))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(fingerprint))
		_, _ = hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (g *GraphqlCostGate) RegisterPersisted(id string, query string) (PersistedQuery, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if id == "" {
		return PersistedQuery{}, fmt.Errorf("%w: persisted query id is required", ErrInvalidRequest)
	}
	if strings.TrimSpace(query) == "" {
		return PersistedQuery{}, fmt.Errorf("%w: persisted query body is empty", ErrInvalidQuery)
	}
	canonical, err := canonicalQueryText(query)
	if err != nil {
		return PersistedQuery{}, err
	}
	if existing, exists := g.persisted[id]; exists {
		existingCanonical, canonicalErr := canonicalQueryText(existing.Query)
		if canonicalErr == nil && existingCanonical == canonical {
			return existing, nil
		}
		return PersistedQuery{}, fmt.Errorf("%w: id %q is already bound to a different body", ErrPersistedConflict, id)
	}
	entry := PersistedQuery{ID: id, Query: query, Generation: 1}
	g.persisted[id] = entry
	return entry, nil
}

func (g *GraphqlCostGate) InvalidatePersisted(id string) (PersistedQuery, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, exists := g.persisted[id]
	if !exists {
		return PersistedQuery{}, fmt.Errorf("%w: id %q", ErrUnknownPersisted, id)
	}
	entry.Generation++
	g.persisted[id] = entry
	return entry, nil
}

func (g *GraphqlCostGate) Persisted(id string) (PersistedQuery, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, exists := g.persisted[id]
	return entry, exists
}

func (g *GraphqlCostGate) AdmitPersisted(request PersistedRequest) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if request.Client == "" {
		return Decision{}, fmt.Errorf("%w: client is required", ErrInvalidRequest)
	}
	if request.At < g.now {
		return Decision{}, fmt.Errorf("%w: request time %d is before clock %d", ErrStaleTick, request.At, g.now)
	}
	if _, err := g.prepareWindowLocked(request.Client, request.At); err != nil {
		return Decision{}, err
	}
	g.stats.Requests++

	entry, exists := g.persisted[request.QueryID]
	if !exists {
		return Decision{}, fmt.Errorf("%w: id %q", ErrUnknownPersisted, request.QueryID)
	}

	if request.Query != "" {
		storedCanonical, storedErr := canonicalQueryText(entry.Query)
		suppliedCanonical, suppliedErr := canonicalQueryText(request.Query)
		if storedErr != nil || suppliedErr != nil || storedCanonical != suppliedCanonical {
			decision := g.cacheRejectionLocked(entry, request.Client, "supplied query body does not match the body bound to this persisted id")
			g.stats.Rejected++
			g.stats.CacheRejects++
			return decision, nil
		}
	}
	if request.Generation != entry.Generation {
		decision := g.cacheRejectionLocked(entry, request.Client, fmt.Sprintf("persisted generation %d is stale; current generation is %d", request.Generation, entry.Generation))
		g.stats.Rejected++
		g.stats.CacheRejects++
		return decision, nil
	}
	return g.evaluateAdmissionLocked(request.Client, entry.Query, request.Variables), nil
}

func (g *GraphqlCostGate) cacheRejectionLocked(entry PersistedQuery, client string, reason string) Decision {
	state := g.budgets[client]
	fingerprint := ""
	if computed, err := g.fingerprintLocked(entry.Query, nil); err == nil {
		fingerprint = computed
	}
	return Decision{
		Allowed:     false,
		Stage:       "cache",
		Reason:      reason,
		Fragments:   0,
		Remaining:   state.Remaining,
		Fingerprint: fingerprint,
	}
}
