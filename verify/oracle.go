// Package verify contains the independent per-event oracle, a faithful
// naive (defective) baseline and the runtime acceptance harness for the
// lifesteal conversion warden. The oracle re-derives every expected value
// from the task brief without sharing implementation code with the warden.
package verify

import (
	"fmt"

	impl "gsb/batch67-go-game-dev-18"
)

// Oracle is a hand-written reference model of the correct lifesteal contract.
// It mirrors the public API surface so differential tests can drive the real
// warden and the oracle through identical operation scripts.
type Oracle struct {
	Cfg          impl.LifestealConfig
	Actors       map[string]*OracleActor
	Sources      map[string]int
	Immune       map[string]bool
	Results      map[string]impl.LifestealResult
	LastSequence int
	Stats        impl.LifestealStats
}

type OracleActor struct {
	MaxHealth int
	Health    int
	Reduction int
}

func NewOracle(cfg impl.LifestealConfig) *Oracle {
	return &Oracle{
		Cfg:     cfg,
		Actors:  map[string]*OracleActor{},
		Sources: map[string]int{},
		Immune:  map[string]bool{},
		Results: map[string]impl.LifestealResult{},
	}
}

func (o *Oracle) RegisterActor(id string, max int) error {
	if id == "" || max <= 0 {
		return impl.ErrInvalidRequest
	}
	if _, ok := o.Actors[id]; ok {
		return impl.ErrActorExists
	}
	o.Actors[id] = &OracleActor{MaxHealth: max, Health: max}
	return nil
}

func (o *Oracle) SetHealth(id string, cur int) error {
	if cur < 0 {
		return impl.ErrInvalidRequest
	}
	a, ok := o.Actors[id]
	if !ok {
		return impl.ErrActorUnknown
	}
	if cur > a.MaxHealth {
		return impl.ErrInvalidRequest
	}
	a.Health = cur
	return nil
}

func (o *Oracle) Health(id string) (int, error) {
	a, ok := o.Actors[id]
	if !ok {
		return 0, impl.ErrActorUnknown
	}
	return a.Health, nil
}

func (o *Oracle) RegisterSource(id string, rate int) error {
	if id == "" || rate < 0 || rate > 100 {
		return impl.ErrInvalidRequest
	}
	if _, ok := o.Sources[id]; ok {
		return impl.ErrSourceExists
	}
	o.Sources[id] = rate
	return nil
}

func (o *Oracle) SetHealReduction(id string, pct int) error {
	if pct < 0 || pct > 100 {
		return impl.ErrInvalidRequest
	}
	a, ok := o.Actors[id]
	if !ok {
		return impl.ErrActorUnknown
	}
	a.Reduction = pct
	return nil
}

func (o *Oracle) SetTargetImmune(id string, immune bool) error {
	if id == "" {
		return impl.ErrInvalidRequest
	}
	o.Immune[id] = immune
	return nil
}

func (o *Oracle) AdvanceFrame(frames int) (int, error) {
	if frames < 0 {
		return 0, impl.ErrInvalidRequest
	}
	wf := o.Cfg.WindowFrames
	if wf <= 0 {
		wf = 1
	}
	oldFrame := o.Stats.Frames
	newFrame := oldFrame + frames
	o.Stats.Frames = newFrame
	rolled := newFrame/wf - oldFrame/wf
	if rolled > 0 {
		o.Stats.WindowApplied = 0
	}
	return rolled, nil
}

// Settle is the independent recomputation of one event. The returned result
// and error are the exact expected values for the real warden call.
func (o *Oracle) Settle(ev impl.DamageEvent) (impl.LifestealResult, error) {
	if first, ok := o.Results[ev.EventID]; ok {
		o.Stats.Duplicates++
		return first, nil
	}
	if ev.EventID == "" || ev.Amount <= 0 {
		o.Stats.Rejected++
		return impl.LifestealResult{}, impl.ErrInvalidRequest
	}
	rate, ok := o.Sources[ev.SourceID]
	if !ok {
		o.Stats.Rejected++
		return impl.LifestealResult{}, impl.ErrSourceUnknown
	}
	actor, ok := o.Actors[ev.AttackerID]
	if !ok {
		o.Stats.Rejected++
		return impl.LifestealResult{}, impl.ErrActorUnknown
	}
	if ev.Sequence <= o.LastSequence {
		o.Stats.Rejected++
		return impl.LifestealResult{}, impl.ErrEventOrder
	}
	o.LastSequence = ev.Sequence
	o.Stats.Events++

	if o.Immune[ev.TargetID] {
		res := impl.LifestealResult{EventID: ev.EventID, Immune: true}
		o.Results[ev.EventID] = res
		o.Stats.Immune++
		return res, nil
	}

	base := OracleBase(ev)
	converted := PercentFloor(base, rate)

	effReduction := actor.Reduction
	if effReduction > o.Cfg.MaxReductionPercent {
		effReduction = o.Cfg.MaxReductionPercent
	}
	if effReduction < 0 {
		effReduction = 0
	}
	if effReduction > 100 {
		effReduction = 100
	}
	reduced := PercentFloor(converted, 100-effReduction)

	hitCap := o.Cfg.PerHitCap
	if hitCap < 0 {
		hitCap = 0
	}
	secCap := o.Cfg.PerSecondCap
	if secCap < 0 {
		secCap = 0
	}
	afterHit := MinInt(reduced, hitCap)
	remaining := secCap - o.Stats.WindowApplied
	if remaining < 0 {
		remaining = 0
	}
	applied := MinInt(afterHit, remaining)
	dropped := reduced - applied

	res := impl.LifestealResult{
		EventID:   ev.EventID,
		Base:      base,
		Converted: converted,
		Reduced:   reduced,
		Applied:   applied,
		Dropped:   dropped,
		Healing:   applied,
		Immune:    false,
	}
	o.Results[ev.EventID] = res

	o.Stats.WindowApplied += applied
	o.Stats.Applied += applied
	o.Stats.TotalHealing += applied
	o.Stats.Dropped += dropped

	room := actor.MaxHealth - actor.Health
	if room < 0 {
		room = 0
	}
	written := applied
	if written > room {
		written = room
	}
	actor.Health += written
	return res, nil
}

// OracleBase is the spec-correct conversion base: shield absorption and
// overkill/overflow are excluded.
func OracleBase(ev impl.DamageEvent) int {
	shielded := MaxInt(ev.Shielded, 0)
	toHealth := ev.Amount - shielded
	if toHealth < 0 {
		toHealth = 0
	}
	life := MaxInt(ev.LifeBefore, 0)
	return MinInt(toHealth, life)
}

// PercentFloor returns floor(value*percent/100) with overflow-safe arithmetic.
func PercentFloor(value, percent int) int {
	if percent <= 0 || value <= 0 {
		return 0
	}
	if percent >= 100 {
		return value
	}
	return (value/100)*percent + ((value%100)*percent)/100
}

func MinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func MaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// NaiveBaseline is a deliberately defective model that reproduces every
// behavior called out in the task brief. It exists so the verification
// harness can prove the trace matrix actually distinguishes the bugs; it is
// never used as the correctness oracle.
type NaiveBaseline struct {
	Cfg          impl.LifestealConfig
	Actors       map[string]*OracleActor
	Sources      map[string]int
	Immune       map[string]bool
	Seen         map[string]bool
	LastSequence int
	// WindowHistory records every event's post-hit healing that the naive
	// implementation rescans to (incorrectly) recompute the window usage.
	WindowHistory []int
	Carryover     int
	Stats         impl.LifestealStats
	ScanSteps     uint64
	PhaseSteps    uint64
}

func NewNaiveBaseline(cfg impl.LifestealConfig) *NaiveBaseline {
	return &NaiveBaseline{
		Cfg:     cfg,
		Actors:  map[string]*OracleActor{},
		Sources: map[string]int{},
		Immune:  map[string]bool{},
		Seen:    map[string]bool{},
	}
}

func (n *NaiveBaseline) RegisterActor(id string, max int) error {
	n.Actors[id] = &OracleActor{MaxHealth: max, Health: max}
	return nil
}

func (n *NaiveBaseline) SetHealth(id string, cur int)       { n.Actors[id].Health = cur }
func (n *NaiveBaseline) RegisterSource(id string, rate int) { n.Sources[id] = rate }
func (n *NaiveBaseline) SetReduction(id string, pct int)    { n.Actors[id].Reduction = pct }
func (n *NaiveBaseline) SetImmune(id string, immune bool)   { n.Immune[id] = immune }

// SettleBuggy reproduces the eight described defects and returns the naive
// (wrong) result plus whether it diverged from the correct oracle expectation
// for this event.
func (n *NaiveBaseline) SettleBuggy(ev impl.DamageEvent) (impl.LifestealResult, string) {
	n.PhaseSteps += 2
	// Defect 3: duplicate events are reconverted instead of replayed.
	if n.Seen[ev.EventID] {
		n.Stats.Duplicates++
	} else {
		n.Seen[ev.EventID] = true
		n.Stats.Events++
	}
	// Defect 8: sequence order is ignored entirely.
	n.LastSequence = ev.Sequence

	actor := n.Actors[ev.AttackerID]
	rate := n.Sources[ev.SourceID]

	// Defect 1: the conversion base wrongly includes shield absorption and
	// overflow damage (uses raw Amount).
	base := ev.Amount
	converted := PercentFloor(base, rate)

	// Defect 4: reduction is not clamped to the coefficient floor.
	reduced := PercentFloor(converted, 100-actor.Reduction)
	if reduced < 0 {
		reduced = 0
	}

	// Defect 2: every hit independently eats the full per-hit cap.
	applied := MinInt(reduced, n.Cfg.PerHitCap)
	dropped := reduced - applied

	// Defect 5: the per-second window is recomputed by rescanning history and
	// the over-quota remainder is carried into the next second.
	var used int
	for _, v := range n.WindowHistory {
		n.ScanSteps++
		used += v
	}
	budget := n.Cfg.PerSecondCap + n.Carryover
	windowApplied := applied
	if used+applied > budget {
		windowApplied = MaxInt(0, budget-used)
		n.Carryover += applied - windowApplied // excess deferred, never dropped
	}
	n.WindowHistory = append(n.WindowHistory, windowApplied)

	// Defect 6: immune targets still receive healing.
	healing := windowApplied
	immune := false
	if n.Immune[ev.TargetID] {
		immune = true
	}

	// Defect 7: attacker health is written without the max-health clamp.
	actor.Health += healing

	n.Stats.Applied += windowApplied
	n.Stats.TotalHealing += healing
	n.Stats.Dropped += dropped
	if immune {
		n.Stats.Immune++
	}

	res := impl.LifestealResult{
		EventID: ev.EventID, Base: base, Converted: converted, Reduced: reduced,
		Applied: applied, Dropped: dropped, Healing: healing, Immune: immune,
	}
	divergence := ""
	if immune && healing != 0 {
		divergence = "immune-target-healed"
	}
	return res, divergence
}

// TraceRow is one per-event trace record for the reproduction report.
type TraceRow struct {
	Ordinal      int                  `json:"ordinal"`
	EventID      string               `json:"event_id"`
	Sequence     int                  `json:"sequence"`
	Oracle       impl.LifestealResult `json:"oracle"`
	Real         impl.LifestealResult `json:"real"`
	Naive        impl.LifestealResult `json:"naive"`
	RealHealth   int                  `json:"real_health"`
	OracleHealth int                  `json:"oracle_health"`
	Match        bool                 `json:"match"`
	NaiveDefect  string               `json:"naive_defect"`
}

func (r TraceRow) String() string {
	return fmt.Sprintf("#%02d %s seq=%d base=%d conv=%d red=%d app=%d drop=%d heal=%d immune=%v match=%v naiveDefect=%s",
		r.Ordinal, r.EventID, r.Sequence, r.Real.Base, r.Real.Converted, r.Real.Reduced,
		r.Real.Applied, r.Real.Dropped, r.Real.Healing, r.Real.Immune, r.Match, r.NaiveDefect)
}
