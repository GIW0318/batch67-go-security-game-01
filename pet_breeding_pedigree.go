package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the pedigree registry.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPetExists       = errors.New("pet already registered")
	ErrPetNotFound     = errors.New("pet not found")
	ErrPetRetired      = errors.New("pet is retired")
	ErrSameSex         = errors.New("pets have the same sex")
	ErrSpeciesMismatch = errors.New("pets have different species")
	ErrInbred          = errors.New("pets share too close an ancestor")
	ErrCooldown        = errors.New("pet is still on breeding cooldown")
	ErrBreedCap        = errors.New("breeding record capacity exhausted")
	ErrPetCap          = errors.New("pet capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Pet states kept by the registry.
const (
	PetReady    = "ready"
	PetCooldown = "cooldown"
	PetRetired  = "retired"
)

// BreedingConfig bounds one pedigree registry.
type BreedingConfig struct {
	MaxPets       int
	MaxBreeds     int
	MaxLitter     int
	CooldownTicks int64
	MaxLineage    int
}

// Pet is the externally visible state of one pet.
type Pet struct {
	ID            string
	Owner         string
	Species       string
	Sex           string
	Generation    int
	Breeds        int
	CooldownUntil int64
	State         string
}

// Breeding is one completed pairing.
type Breeding struct {
	Sire       string
	Dam        string
	Offspring  string
	Generation int
	At         int64
}

// PetStats counts the activity of one registry.
type PetStats struct {
	Pets       int
	Ready      int
	Cooldown   int
	Retired    int
	Breedings  int
	Offspring  int
	Rejections int
	Generation uint64
}

// PedigreeRegistry tracks pets, their parent links and the breeding cooldown
// that travels with every animal.
type PedigreeRegistry struct {
	cfg    BreedingConfig
	mu     sync.Mutex
	now    int64
	gen    uint64
	pets   map[string]*petEntry
	owners map[string][]string
	breeds []Breeding
	stats  PetStats
}

// petEntry keeps the private material of one pet.
type petEntry struct {
	view      Pet
	sire      string
	dam       string
	offspring []string
}

// NewPedigreeRegistry builds an empty registry with the given bounds.
func NewPedigreeRegistry(cfg BreedingConfig) *PedigreeRegistry {
	return &PedigreeRegistry{
		cfg:    cfg,
		pets:   make(map[string]*petEntry),
		owners: make(map[string][]string),
	}
}

// Configure replaces the bounds of the registry.
func (r *PedigreeRegistry) Configure(cfg BreedingConfig) error {
	return errNotImplemented
}

// Config returns the bounds the registry was built with.
func (r *PedigreeRegistry) Config() BreedingConfig {
	return r.cfg
}

// SetClock advances the logical clock of the registry.
func (r *PedigreeRegistry) SetClock(now int64) error {
	return errNotImplemented
}

// Advance moves the clock forward and returns how many pets became ready.
func (r *PedigreeRegistry) Advance(ticks int64) int {
	return 0
}

// RegisterPet records one founder animal.
func (r *PedigreeRegistry) RegisterPet(id, owner, species, sex string) (Pet, error) {
	return Pet{}, errNotImplemented
}

// ReleasePet removes one pet and its own record from the registry.
func (r *PedigreeRegistry) ReleasePet(id string) (Pet, error) {
	return Pet{}, errNotImplemented
}

// RetirePet stops one pet from breeding.
func (r *PedigreeRegistry) RetirePet(id string) (Pet, error) {
	return Pet{}, errNotImplemented
}

// Pair breeds two compatible pets and registers one offspring.
func (r *PedigreeRegistry) Pair(sireID, damID, offspringID, offspringSex string) (Breeding, error) {
	return Breeding{}, errNotImplemented
}

// Pet returns the public view of one pet.
func (r *PedigreeRegistry) Pet(id string) (Pet, bool) {
	return Pet{}, false
}

// Pets lists the pets owned by one player.
func (r *PedigreeRegistry) Pets(owner string) []string {
	return nil
}

// Pedigree lists the direct parents of one pet.
func (r *PedigreeRegistry) Pedigree(petID string) []string {
	return nil
}

// Ancestors lists the ancestors of one pet inside the lineage window.
func (r *PedigreeRegistry) Ancestors(petID string) []string {
	return nil
}

// Related reports whether two pets share a recent ancestor.
func (r *PedigreeRegistry) Related(a, b string) bool {
	return false
}

// OffspringOf lists the offspring produced by one pet.
func (r *PedigreeRegistry) OffspringOf(petID string) []string {
	return nil
}

// Siblings lists the pets that share both parents with one pet.
func (r *PedigreeRegistry) Siblings(petID string) []string {
	return nil
}

// PetGeneration reports the generation depth of one pet.
func (r *PedigreeRegistry) PetGeneration(petID string) int {
	return 0
}

// BreedCount reports how many times one pet has bred.
func (r *PedigreeRegistry) BreedCount(petID string) int {
	return 0
}

// CooldownUntil reports when one pet can breed again.
func (r *PedigreeRegistry) CooldownUntil(petID string) int64 {
	return 0
}

// Ready reports whether one pet can breed now.
func (r *PedigreeRegistry) Ready(petID string) bool {
	return false
}

// Species lists the species currently registered.
func (r *PedigreeRegistry) Species() []string {
	return nil
}

// RetiredPets lists the identifiers of retired pets.
func (r *PedigreeRegistry) RetiredPets() []string {
	return nil
}

// Breedings lists the completed pairings in order.
func (r *PedigreeRegistry) Breedings() []Breeding {
	return nil
}

// Stats reports the counters of the registry.
func (r *PedigreeRegistry) Stats() PetStats {
	return PetStats{}
}

// LedgerGeneration reports the generation of the registry.
func (r *PedigreeRegistry) LedgerGeneration() uint64 {
	return r.gen
}

// Snapshot exports the pets, parent links, cooldowns and counters.
func (r *PedigreeRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with a snapshot.
func (r *PedigreeRegistry) Restore(data []byte) error {
	return errNotImplemented
}

// pedigreeSnapshot is the serialized form written by Snapshot.
type pedigreeSnapshot struct {
	Version   int
	Config    BreedingConfig
	Now       int64
	Gen       uint64
	Pets      []Pet
	Parents   map[string][2]string
	Breedings []Breeding
	Stats     PetStats
}

// marshalPedigreeSnapshot encodes a snapshot.
func marshalPedigreeSnapshot(snap pedigreeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validBreedingConfig reports whether the bounds are usable.
func validBreedingConfig(cfg BreedingConfig) bool {
	return cfg.MaxPets > 0 && cfg.MaxBreeds > 0 && cfg.MaxLitter > 0 &&
		cfg.CooldownTicks > 0 && cfg.MaxLineage > 0
}
