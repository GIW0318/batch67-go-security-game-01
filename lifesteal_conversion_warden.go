package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering actors, settling damage and restoring
// conversion state.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrActorExists    = errors.New("actor already registered")
	ErrActorUnknown   = errors.New("actor unknown")
	ErrSourceExists   = errors.New("source already registered")
	ErrSourceUnknown  = errors.New("source unknown")
	ErrEventOrder     = errors.New("damage event sequence out of order")
	ErrBadSnapshot    = errors.New("malformed lifesteal snapshot")
)

// LifestealConfig carries the healing caps and the per-second window of one
// conversion rule.
type LifestealConfig struct {
	PerHitCap           int
	PerSecondCap        int
	WindowFrames        int
	MaxReductionPercent int
}

// DamageEvent is one settled damage instance that asks for lifesteal.
type DamageEvent struct {
	EventID    string
	AttackerID string
	SourceID   string
	TargetID   string
	Amount     int
	Shielded   int
	LifeBefore int
	Sequence   int
}

// LifestealResult is the conversion outcome of one damage event.
type LifestealResult struct {
	EventID   string
	Base      int
	Converted int
	Reduced   int
	Applied   int
	Dropped   int
	Healing   int
	Immune    bool
}

// LifestealStats reports accepted and rejected damage events.
type LifestealStats struct {
	Events        int
	Applied       int
	Dropped       int
	TotalHealing  int
	Duplicates    int
	Immune        int
	Rejected      int
	Frames        int
	WindowApplied int
}

// LifestealConversionWarden owns actor health, source coefficients and the
// per-second healing budget.
type LifestealConversionWarden struct{}

// NewLifestealConversionWarden builds an empty warden with the given limits.
func NewLifestealConversionWarden(cfg LifestealConfig) *LifestealConversionWarden {
	return &LifestealConversionWarden{}
}

// Config returns the limits the warden was built with.
func (w *LifestealConversionWarden) Config() LifestealConfig {
	return LifestealConfig{}
}

// RegisterActor adds one health pool that can receive lifesteal healing.
func (w *LifestealConversionWarden) RegisterActor(actorID string, maxHealth int) error {
	return errNotImplemented
}

// SetHealth sets the current health of one actor.
func (w *LifestealConversionWarden) SetHealth(actorID string, current int) error {
	return errNotImplemented
}

// Health returns the current health of one actor.
func (w *LifestealConversionWarden) Health(actorID string) (int, error) {
	return 0, errNotImplemented
}

// RegisterSource adds one damage source with its lifesteal percentage.
func (w *LifestealConversionWarden) RegisterSource(sourceID string, ratePercent int) error {
	return errNotImplemented
}

// SetHealReduction sets the healing reduction percentage of one actor.
func (w *LifestealConversionWarden) SetHealReduction(actorID string, percent int) error {
	return errNotImplemented
}

// SetTargetImmune marks one target as immune to lifesteal healing.
func (w *LifestealConversionWarden) SetTargetImmune(targetID string, immune bool) error {
	return errNotImplemented
}

// SettleDamage converts one damage event into healing and writes it to the
// source health pool in the same step.
func (w *LifestealConversionWarden) SettleDamage(ev DamageEvent) (LifestealResult, error) {
	return LifestealResult{}, errNotImplemented
}

// AdvanceFrame advances the conversion clock and rolls the per-second window.
func (w *LifestealConversionWarden) AdvanceFrame(frames int) (int, error) {
	return 0, errNotImplemented
}

// Stats reports the conversion counters of the warden.
func (w *LifestealConversionWarden) Stats() LifestealStats {
	return LifestealStats{}
}

// Snapshot exports health pools, coefficients, event results and the
// per-second window.
func (w *LifestealConversionWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole warden state from a snapshot.
func (w *LifestealConversionWarden) Restore(data []byte) error {
	return errNotImplemented
}
