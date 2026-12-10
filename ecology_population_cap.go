package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the ecology board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSpeciesUnknown  = errors.New("species is not registered")
	ErrSpeciesExists   = errors.New("species is already registered")
	ErrSpeciesLimit    = errors.New("species capacity reached")
	ErrSpeciesExtinct  = errors.New("species is extinct")
	ErrCapacityFull    = errors.New("population capacity reached")
	ErrRelationExists  = errors.New("predation relation already exists")
	ErrNoRelation      = errors.New("predation relation does not exist")
	ErrSelfPredation   = errors.New("a species cannot prey on itself")
	ErrPreyShort       = errors.New("prey population is too small")
	ErrStaleGeneration = errors.New("population generation is stale")
	ErrSnapshotBounds  = errors.New("snapshot does not fit the current bounds")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

// EcoConfig bounds one ecology board. Growth is the population added to each
// living species per natural round and SettleBudget is the number of living
// species one natural round may settle.
type EcoConfig struct {
	MaxSpecies   int
	Growth       int
	SettleBudget int
}

// SpeciesView reports one species. Generation is the per-species population
// generation, advanced by every accepted change of that species and required
// by the settlement calls.
type SpeciesView struct {
	SpeciesID  string
	Population int
	Capacity   int
	Extinct    bool
	Generation uint64
	Revision   uint64
}

// RelationView names one registered predation relation.
type RelationView struct {
	PredatorID string
	PreyID     string
}

// PredationReport is the outcome of one accepted predation.
type PredationReport struct {
	PredatorID         string
	PreyID             string
	Taken              int
	PredatorPopulation int
	PreyPopulation     int
	PredatorGeneration uint64
	PreyGeneration     uint64
	Revision           uint64
}

// AdvanceReport is the outcome of one bounded natural round.
type AdvanceReport struct {
	Examined   int
	Grown      int
	Births     int
	BudgetLeft int
	Cursor     int // species index the next round starts at
	Generation uint64
	Revision   uint64
}

// EcoStats counts the activity of one ecology board.
type EcoStats struct {
	Species    int
	Extinct    int
	Relations  int
	Population int
	Births     int64
	Predations int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

// ecoSpecies is one registered species plus its predation edges.
type ecoSpecies struct {
	id         string
	population int
	capacity   int
	alive      bool
	gen        uint64
	revision   uint64
}

// EcologyBoard arbitrates the species chain, per-species capacity, the
// predation matrix, per-species population generations, the natural rounds and
// the bounded snapshots.
type EcologyBoard struct {
	cfg EcoConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	species    map[string]*ecoSpecies
	prey       map[string]map[string]struct{}
	predators  map[string]map[string]struct{}
	order      []string
	cursor     int
	stats      EcoStats
}

// NewEcologyBoard builds a usable, empty board with the given bounds. The
// board starts at generation 1 and revision 0.
func NewEcologyBoard(cfg EcoConfig) *EcologyBoard {
	return &EcologyBoard{
		cfg:        cfg,
		generation: 1,
		species:    make(map[string]*ecoSpecies),
		prey:       make(map[string]map[string]struct{}),
		predators:  make(map[string]map[string]struct{}),
		stats:      EcoStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *EcologyBoard) Config() EcoConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds without touching species, populations or
// relations. Every bound must be positive and a successful configuration
// advances the generation. MaxSpecies may be narrowed below the current
// species count; existing species are preserved and later registrations are
// rejected until the chain fits again.
func (b *EcologyBoard) Configure(cfg EcoConfig) error {
	return errNotImplemented
}

// Generation reports the current chain generation of the board.
func (b *EcologyBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the board.
func (b *EcologyBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the board.
func (b *EcologyBoard) Stats() EcoStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// AddSpecies registers one species with its population capacity. The
// identifier must not be empty, the capacity must be positive, the identifier
// must be unused and the chain must fit MaxSpecies. A new species starts alive
// with population 0 and population generation 1. An accepted registration
// advances the revision and the chain generation.
func (b *EcologyBoard) AddSpecies(speciesID string, capacity int) (SpeciesView, error) {
	return SpeciesView{}, errNotImplemented
}

// RemoveSpecies removes one species together with every predation relation it
// takes part in. An accepted removal advances the revision and the chain
// generation.
func (b *EcologyBoard) RemoveSpecies(speciesID string) error {
	return errNotImplemented
}

// Species reports one registered species.
func (b *EcologyBoard) Species(speciesID string) (SpeciesView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return SpeciesView{}, false
}

// SpeciesList reports every registered species in ascending identifier order.
func (b *EcologyBoard) SpeciesList() []SpeciesView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Population reports the current population of one species.
func (b *EcologyBoard) Population(speciesID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0, false
}

// Capacity reports the population capacity of one species.
func (b *EcologyBoard) Capacity(speciesID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0, false
}

// Extinct reports whether one species has lost its last member. A species that
// was just registered has population 0 but is not extinct.
func (b *EcologyBoard) Extinct(speciesID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return false
}

// Breed adds members to one species. The count must be positive, the species
// must exist and must not be extinct, the expected generation must match the
// per-species population generation and the new population must not exceed the
// species capacity. An accepted breeding advances the revision and the
// per-species generation.
func (b *EcologyBoard) Breed(speciesID string, count int, expectedGen uint64) (SpeciesView, error) {
	return SpeciesView{}, errNotImplemented
}

// Predate transfers members from one prey species to one predator species.
// The count must be positive, both species must exist and must not be extinct,
// the predation relation must be registered, the expected generation must
// match the predator population generation, the prey must hold at least the
// taken count and the predator must have room under its capacity. An accepted
// predation advances the revision and the generations of both species.
func (b *EcologyBoard) Predate(predatorID, preyID string, count int, expectedGen uint64) (PredationReport, error) {
	return PredationReport{}, errNotImplemented
}

// Bind registers one predation relation. Both species must exist, must differ
// and the relation must not already exist. An accepted binding advances the
// revision and the chain generation.
func (b *EcologyBoard) Bind(predatorID, preyID string) error {
	return errNotImplemented
}

// Unbind removes one predation relation. The relation must exist. An accepted
// removal advances the revision and the chain generation.
func (b *EcologyBoard) Unbind(predatorID, preyID string) error {
	return errNotImplemented
}

// Relation reports whether one predation relation is registered.
func (b *EcologyBoard) Relation(predatorID, preyID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return false
}

// Diet reports, in ascending identifier order, every prey species one predator
// may hunt.
func (b *EcologyBoard) Diet(predatorID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Predators reports, in ascending identifier order, every predator that may
// hunt one prey species.
func (b *EcologyBoard) Predators(preyID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Relations reports every registered predation relation in ascending predator
// then prey order.
func (b *EcologyBoard) Relations() []RelationView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// TotalPopulation reports the sum of every species population.
func (b *EcologyBoard) TotalPopulation() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0
}

// Advance runs one natural round: at most SettleBudget living species are
// examined, oldest first, and each gains Growth members up to its capacity.
// The round continues where the previous one stopped and wraps around at the
// end of the species chain. A round that grows anything advances the revision
// and the board generation once, and advances the population generation of
// every settled species.
func (b *EcologyBoard) Advance() (AdvanceReport, error) {
	return AdvanceReport{}, errNotImplemented
}

// Validate checks that every species, population, capacity, generation,
// predation edge and counter agrees with the tracked records.
func (b *EcologyBoard) Validate() error {
	return errNotImplemented
}

// Snapshot exports the board as opaque bytes. The payload carries the species
// chain with populations, capacities and per-species generations, the
// predation matrix, the natural round cursor and the counters, but not the
// bounds.
func (b *EcologyBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole board state with one snapshot atomically. The
// payload is validated against the bounds the live instance was built with: a
// payload with more species than MaxSpecies or a population above a capacity
// is rejected with ErrSnapshotBounds, so a narrowed configuration cannot be
// widened by an older snapshot. A malformed payload is rejected with
// ErrBadSnapshot and leaves the current state untouched.
func (b *EcologyBoard) Restore(data []byte) error {
	return errNotImplemented
}
