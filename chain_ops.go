package task

import (
	"fmt"
)

// NormalizeTarget resolves and normalizes one redirect destination against
// the configured site origin. It is a pure function of the immutable config
// and is safe for concurrent use.
func (g *OpenRedirectChainGate) NormalizeTarget(raw string) (Target, error) {
	return normalizeReference(raw, g.origin, g.cfg.MaxURLLength)
}

// checkHop normalizes one location and judges it against the pinned snapshot.
func (g *OpenRedirectChainGate) checkHop(raw string, snapshot *allowSnapshot, index int) HopCheck {
	check := HopCheck{Index: index, Raw: raw}
	target, err := normalizeReference(raw, g.origin, g.cfg.MaxURLLength)
	if err != nil {
		check.Allowed = false
		check.Reason = hopReasonForError(err)
		return check
	}
	check.Target = target
	check.Allowed, check.Reason = matchTarget(target, snapshot)
	return check
}

// maxPositions is the number of hop positions the gate inspects for one
// chain. The first supplied position is the chain start; MaxHops budgets the
// subsequent redirect positions, so the inspected window is MaxHops+1.
func (g *OpenRedirectChainGate) maxPositions() int {
	return g.cfg.MaxHops + 1
}

// EvaluateChain judges a complete list of targets against the current set.
// Security verdicts are returned in ChainResult; only usage/state faults are
// returned as errors. Every position inside the hop window is checked.
func (g *OpenRedirectChainGate) EvaluateChain(purpose string, targets []string) (ChainResult, error) {
	chainID := g.newChainID()

	g.mu.RLock()
	snapshot, ok := g.purposes[purpose]
	g.mu.RUnlock()
	if !ok {
		result := ChainResult{
			ChainID: chainID,
			Purpose: purpose,
			Allowed: false,
			Reason:  ReasonUnknownPurpose,
		}
		g.mu.Lock()
		g.stats.Chains++
		g.stats.Rejected++
		g.stats.Unknown++
		g.mu.Unlock()
		return result, nil
	}

	result := ChainResult{
		ChainID:    chainID,
		Purpose:    purpose,
		Generation: snapshot.Generation,
		Hops:       make([]HopCheck, 0, len(targets)),
	}
	if len(targets) > 0 {
		result.Start = targets[0]
	}

	firstDenial := ""
	budgetExceeded := false
	for index, raw := range targets {
		if index > g.cfg.MaxHops {
			budgetExceeded = true
			break
		}
		check := g.checkHop(raw, snapshot, index)
		result.Hops = append(result.Hops, check)
		if !check.Allowed && firstDenial == "" {
			firstDenial = check.Reason
		}
	}
	result.HopCount = len(result.Hops)

	switch {
	case len(targets) == 0:
		result.Allowed = false
		result.Reason = ReasonBadTarget
	case firstDenial != "":
		result.Allowed = false
		result.Reason = firstDenial
	case budgetExceeded:
		result.Allowed = false
		result.Reason = ReasonTooManyHops
	default:
		result.Allowed = true
		result.Reason = ReasonAllowed
	}

	g.mu.Lock()
	g.accountChainLocked(result, budgetExceeded)
	g.mu.Unlock()
	return result, nil
}

// BeginChain starts a chain pinned to the current allow-set generation.
// The start location is judged immediately against the pinned snapshot.
func (g *OpenRedirectChainGate) BeginChain(purpose string, start string) (string, error) {
	g.mu.RLock()
	snapshot, ok := g.purposes[purpose]
	g.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownPurpose, purpose)
	}

	chainID := g.newChainID()
	startCheck := g.checkHop(start, snapshot, 0)
	chain := &chainState{
		id:       chainID,
		purpose:  purpose,
		gen:      snapshot.Generation,
		snapshot: snapshot,
		start:    start,
		hops:     []HopCheck{startCheck},
	}

	g.mu.Lock()
	g.chains[chainID] = chain
	g.mu.Unlock()
	return chainID, nil
}

// AppendHop judges one more location against the chain's pinned generation.
// The commit is serialized so concurrent appends receive stable indices and
// cannot overrun the hop window.
func (g *OpenRedirectChainGate) AppendHop(chainID string, location string) (HopCheck, error) {
	g.mu.Lock()
	chain, ok := g.chains[chainID]
	if !ok {
		g.mu.Unlock()
		return HopCheck{}, fmt.Errorf("%w: %s", ErrUnknownChain, chainID)
	}
	if chain.stale {
		g.stats.Stale++
		g.mu.Unlock()
		return HopCheck{}, fmt.Errorf("%w: %s", ErrChainStale, chainID)
	}
	if len(chain.hops) >= g.maxPositions() {
		if !chain.budgetHit {
			chain.budgetHit = true
			g.stats.TooManyHops++
		}
		index := len(chain.hops)
		g.mu.Unlock()
		return HopCheck{Index: index, Raw: location, Allowed: false, Reason: ReasonTooManyHops}, nil
	}
	index := len(chain.hops)
	snapshot := chain.snapshot
	g.mu.Unlock()

	check := g.checkHop(location, snapshot, index)

	g.mu.Lock()
	defer g.mu.Unlock()
	current, ok := g.chains[chainID]
	if !ok || current != chain {
		return HopCheck{}, fmt.Errorf("%w: %s", ErrUnknownChain, chainID)
	}
	if chain.stale {
		g.stats.Stale++
		return HopCheck{}, fmt.Errorf("%w: %s", ErrChainStale, chainID)
	}
	if len(chain.hops) >= g.maxPositions() {
		if !chain.budgetHit {
			chain.budgetHit = true
			g.stats.TooManyHops++
		}
		return HopCheck{Index: len(chain.hops), Raw: location, Allowed: false, Reason: ReasonTooManyHops}, nil
	}
	check.Index = len(chain.hops)
	chain.hops = append(chain.hops, check)
	return check, nil
}

// FinishChain returns the final verdict for a chain and removes its record.
func (g *OpenRedirectChainGate) FinishChain(chainID string) (ChainResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	chain, ok := g.chains[chainID]
	if !ok {
		return ChainResult{}, fmt.Errorf("%w: %s", ErrUnknownChain, chainID)
	}
	if chain.stale {
		return ChainResult{}, fmt.Errorf("%w: %s", ErrChainStale, chainID)
	}
	result := g.buildResultLocked(chain)
	g.accountChainLocked(result, chain.budgetHit)
	delete(g.chains, chainID)
	return result, nil
}

// ChainProgress returns the current hops of an unfinished chain.
func (g *OpenRedirectChainGate) ChainProgress(chainID string) (ChainResult, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	chain, ok := g.chains[chainID]
	if !ok {
		return ChainResult{}, false
	}
	return g.buildResultLocked(chain), true
}

// DropChain forgets an unfinished chain.
func (g *OpenRedirectChainGate) DropChain(chainID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.chains[chainID]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownChain, chainID)
	}
	delete(g.chains, chainID)
	g.stats.Dropped++
	return nil
}

func (g *OpenRedirectChainGate) buildResultLocked(chain *chainState) ChainResult {
	hops := make([]HopCheck, len(chain.hops))
	copy(hops, chain.hops)
	result := ChainResult{
		ChainID:    chain.id,
		Purpose:    chain.purpose,
		Generation: chain.gen,
		Start:      chain.start,
		Hops:       hops,
		HopCount:   len(hops),
	}
	firstDenial := ""
	for _, check := range hops {
		if !check.Allowed && firstDenial == "" {
			firstDenial = check.Reason
		}
	}
	switch {
	case firstDenial != "":
		result.Allowed = false
		result.Reason = firstDenial
	case chain.budgetHit:
		result.Allowed = false
		result.Reason = ReasonTooManyHops
	default:
		result.Allowed = true
		result.Reason = ReasonAllowed
	}
	return result
}

func (g *OpenRedirectChainGate) accountChainLocked(result ChainResult, budgetExceeded bool) {
	g.stats.Chains++
	if result.Allowed {
		g.stats.Allowed++
	} else {
		g.stats.Rejected++
	}
	g.stats.Hops += len(result.Hops)
	for _, check := range result.Hops {
		if check.Allowed {
			continue
		}
		switch check.Reason {
		case ReasonHostDenied:
			g.stats.HostDenied++
		case ReasonPortDenied:
			g.stats.PortDenied++
		case ReasonSchemeDenied, ReasonBadScheme:
			g.stats.SchemeDenied++
		case ReasonTooManyHops:
			g.stats.TooManyHops++
		case ReasonTargetTooLong:
			g.stats.TooLong++
		case ReasonHostAmbiguity:
			g.stats.AmbiguousHost++
		case ReasonUserInfo:
			g.stats.UserInfo++
		default:
			g.stats.Unknown++
		}
	}
	if budgetExceeded {
		g.stats.TooManyHops++
	}
}
