package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"sync"
)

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

const snapshotMagic = "ECOPOP01"

type EcoConfig struct {
	MaxSpecies   int
	Growth       int
	SettleBudget int
}

type SpeciesView struct {
	SpeciesID  string
	Population int
	Capacity   int
	Extinct    bool
	Generation uint64
	Revision   uint64
}

type RelationView struct {
	PredatorID string
	PreyID     string
}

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

type AdvanceReport struct {
	Examined   int
	Grown      int
	Births     int
	BudgetLeft int
	Cursor     int
	Generation uint64
	Revision   uint64
}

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

type ecoSpecies struct {
	id         string
	population int
	capacity   int
	alive      bool
	gen        uint64
	revision   uint64
}

type EcologyBoard struct {
	cfg EcoConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	species    map[string]*ecoSpecies
	diet       map[string][]string
	predators  map[string][]string
	order      []*ecoSpecies
	cursor     int
	stats      EcoStats
}

func NewEcologyBoard(cfg EcoConfig) *EcologyBoard {
	return &EcologyBoard{
		cfg:        cfg,
		generation: 1,
		species:    make(map[string]*ecoSpecies),
		diet:       make(map[string][]string),
		predators:  make(map[string][]string),
		stats:      EcoStats{Generation: 1},
	}
}

func speciesViewLocked(species *ecoSpecies) SpeciesView {
	return SpeciesView{
		SpeciesID:  species.id,
		Population: species.population,
		Capacity:   species.capacity,
		Extinct:    !species.alive,
		Generation: species.gen,
		Revision:   species.revision,
	}
}

func containsSorted(ids []string, id string) bool {
	index := searchStrings(ids, id)
	return index < len(ids) && ids[index] == id
}

func insertSorted(ids []string, id string) []string {
	index := searchStrings(ids, id)
	if index < len(ids) && ids[index] == id {
		return ids
	}
	ids = append(ids, "")
	copy(ids[index+1:], ids[index:])
	ids[index] = id
	return ids
}

func removeSorted(ids []string, id string) ([]string, bool) {
	index := searchStrings(ids, id)
	if index >= len(ids) || ids[index] != id {
		return ids, false
	}
	copy(ids[index:], ids[index+1:])
	ids[len(ids)-1] = ""
	return ids[:len(ids)-1], true
}

func hasDuplicateSorted(ids []string) bool {
	for index := 1; index < len(ids); index++ {
		if ids[index-1] == ids[index] {
			return true
		}
	}
	return false
}

func searchStrings(ids []string, value string) int {
	return sort.SearchStrings(ids, value)
}

func (b *EcologyBoard) Config() EcoConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

func (b *EcologyBoard) Configure(cfg EcoConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cfg.MaxSpecies <= 0 || cfg.Growth <= 0 || cfg.SettleBudget <= 0 {
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.generation++
	b.stats.Generation = b.generation
	return nil
}

func (b *EcologyBoard) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

func (b *EcologyBoard) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

func (b *EcologyBoard) Stats() EcoStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Generation = b.generation
	stats.Revision = b.revision
	return stats
}

func (b *EcologyBoard) Species(speciesID string) (SpeciesView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	species, exists := b.species[speciesID]
	if !exists {
		return SpeciesView{}, false
	}
	return speciesViewLocked(species), true
}

func (b *EcologyBoard) SpeciesList() []SpeciesView {
	b.mu.Lock()
	defer b.mu.Unlock()
	views := make([]SpeciesView, 0, len(b.order))
	for _, species := range b.order {
		views = append(views, speciesViewLocked(species))
	}
	sort.Slice(views, func(i, j int) bool {
		return views[i].SpeciesID < views[j].SpeciesID
	})
	return views
}

func (b *EcologyBoard) Population(speciesID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	species, exists := b.species[speciesID]
	if !exists {
		return 0, false
	}
	return species.population, true
}

func (b *EcologyBoard) Capacity(speciesID string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	species, exists := b.species[speciesID]
	if !exists {
		return 0, false
	}
	return species.capacity, true
}

func (b *EcologyBoard) Extinct(speciesID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	species, exists := b.species[speciesID]
	return exists && !species.alive
}

func (b *EcologyBoard) Relation(predatorID, preyID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return containsSorted(b.diet[predatorID], preyID)
}

func (b *EcologyBoard) Diet(predatorID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	diet := b.diet[predatorID]
	if len(diet) == 0 {
		return nil
	}
	return append([]string(nil), diet...)
}

func (b *EcologyBoard) Predators(preyID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	predators := b.predators[preyID]
	if len(predators) == 0 {
		return nil
	}
	return append([]string(nil), predators...)
}

func (b *EcologyBoard) relationViewsLocked() []RelationView {
	predatorIDs := make([]string, 0, len(b.diet))
	for predatorID, diet := range b.diet {
		if len(diet) > 0 {
			predatorIDs = append(predatorIDs, predatorID)
		}
	}
	sort.Strings(predatorIDs)
	relations := make([]RelationView, 0, b.stats.Relations)
	for _, predatorID := range predatorIDs {
		for _, preyID := range b.diet[predatorID] {
			relations = append(relations, RelationView{PredatorID: predatorID, PreyID: preyID})
		}
	}
	return relations
}

func (b *EcologyBoard) Relations() []RelationView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.relationViewsLocked()
}

func (b *EcologyBoard) TotalPopulation() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats.Population
}

func (b *EcologyBoard) AddSpecies(speciesID string, capacity int) (SpeciesView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if speciesID == "" || capacity <= 0 {
		b.stats.Rejected++
		return SpeciesView{}, ErrInvalidArgument
	}
	if _, exists := b.species[speciesID]; exists {
		b.stats.Rejected++
		return SpeciesView{}, ErrSpeciesExists
	}
	if len(b.order) >= b.cfg.MaxSpecies {
		b.stats.Rejected++
		return SpeciesView{}, ErrSpeciesLimit
	}

	b.revision++
	b.generation++
	species := &ecoSpecies{
		id:       speciesID,
		capacity: capacity,
		alive:    true,
		gen:      1,
		revision: b.revision,
	}
	b.species[speciesID] = species
	b.order = append(b.order, species)
	b.stats.Species++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return speciesViewLocked(species), nil
}

func (b *EcologyBoard) RemoveSpecies(speciesID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	species, exists := b.species[speciesID]
	if !exists {
		b.stats.Rejected++
		return ErrSpeciesUnknown
	}

	for _, preyID := range append([]string(nil), b.diet[speciesID]...) {
		updated, _ := removeSorted(b.predators[preyID], speciesID)
		b.predators[preyID] = updated
		if len(updated) == 0 {
			delete(b.predators, preyID)
		}
		b.stats.Relations--
	}
	delete(b.diet, speciesID)

	for _, predatorID := range append([]string(nil), b.predators[speciesID]...) {
		updated, _ := removeSorted(b.diet[predatorID], speciesID)
		b.diet[predatorID] = updated
		if len(updated) == 0 {
			delete(b.diet, predatorID)
		}
		b.stats.Relations--
	}
	delete(b.predators, speciesID)
	delete(b.species, speciesID)

	removedIndex := -1
	for index, candidate := range b.order {
		if candidate.id == speciesID {
			removedIndex = index
			break
		}
	}
	if removedIndex >= 0 {
		copy(b.order[removedIndex:], b.order[removedIndex+1:])
		b.order[len(b.order)-1] = nil
		b.order = b.order[:len(b.order)-1]
		if b.cursor > removedIndex {
			b.cursor--
		} else if b.cursor == removedIndex && removedIndex == len(b.order) {
			b.cursor = 0
		}
	}
	if len(b.order) == 0 || b.cursor >= len(b.order) {
		b.cursor = 0
	}

	if !species.alive {
		b.stats.Extinct--
	}
	b.stats.Population -= species.population
	b.stats.Species--
	b.revision++
	b.generation++
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return nil
}

func (b *EcologyBoard) Breed(speciesID string, count int, expectedGen uint64) (SpeciesView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if speciesID == "" || count <= 0 {
		b.stats.Rejected++
		return SpeciesView{}, ErrInvalidArgument
	}
	species, exists := b.species[speciesID]
	if !exists {
		b.stats.Rejected++
		return SpeciesView{}, ErrSpeciesUnknown
	}
	if !species.alive {
		b.stats.Rejected++
		return SpeciesView{}, ErrSpeciesExtinct
	}
	if expectedGen != species.gen {
		b.stats.Rejected++
		return SpeciesView{}, ErrStaleGeneration
	}
	if count > species.capacity-species.population {
		b.stats.Rejected++
		return SpeciesView{}, ErrCapacityFull
	}

	species.population += count
	species.gen++
	b.revision++
	species.revision = b.revision
	b.stats.Population += count
	b.stats.Births += int64(count)
	b.stats.Revision = b.revision
	return speciesViewLocked(species), nil
}

func (b *EcologyBoard) Predate(predatorID, preyID string, count int, expectedGen uint64) (PredationReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if count <= 0 {
		b.stats.Rejected++
		return PredationReport{}, ErrInvalidArgument
	}
	predator, predatorExists := b.species[predatorID]
	prey, preyExists := b.species[preyID]
	if !predatorExists || !preyExists {
		b.stats.Rejected++
		return PredationReport{}, ErrSpeciesUnknown
	}
	if !predator.alive || !prey.alive {
		b.stats.Rejected++
		return PredationReport{}, ErrSpeciesExtinct
	}
	if !containsSorted(b.diet[predatorID], preyID) {
		b.stats.Rejected++
		return PredationReport{}, ErrNoRelation
	}
	if expectedGen != predator.gen {
		b.stats.Rejected++
		return PredationReport{}, ErrStaleGeneration
	}
	if count > prey.population {
		b.stats.Rejected++
		return PredationReport{}, ErrPreyShort
	}
	if count > predator.capacity-predator.population {
		b.stats.Rejected++
		return PredationReport{}, ErrCapacityFull
	}

	prey.population -= count
	predator.population += count
	if prey.population == 0 {
		prey.alive = false
		b.stats.Extinct++
	}
	prey.gen++
	predator.gen++
	b.revision++
	prey.revision = b.revision
	predator.revision = b.revision
	b.stats.Predations += int64(count)
	b.stats.Revision = b.revision

	return PredationReport{
		PredatorID:         predatorID,
		PreyID:             preyID,
		Taken:              count,
		PredatorPopulation: predator.population,
		PreyPopulation:     prey.population,
		PredatorGeneration: predator.gen,
		PreyGeneration:     prey.gen,
		Revision:           b.revision,
	}, nil
}

func (b *EcologyBoard) Bind(predatorID, preyID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	predator, predatorExists := b.species[predatorID]
	prey, preyExists := b.species[preyID]
	if !predatorExists || !preyExists {
		b.stats.Rejected++
		return ErrSpeciesUnknown
	}
	if predatorID == preyID {
		b.stats.Rejected++
		return ErrSelfPredation
	}
	if containsSorted(b.diet[predatorID], preyID) {
		b.stats.Rejected++
		return ErrRelationExists
	}

	b.diet[predatorID] = insertSorted(b.diet[predatorID], preyID)
	b.predators[preyID] = insertSorted(b.predators[preyID], predatorID)
	b.stats.Relations++
	b.revision++
	b.generation++
	predator.revision = b.revision
	prey.revision = b.revision
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return nil
}

func (b *EcologyBoard) Unbind(predatorID, preyID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	predator, predatorExists := b.species[predatorID]
	prey, preyExists := b.species[preyID]
	if !predatorExists || !preyExists {
		b.stats.Rejected++
		return ErrSpeciesUnknown
	}
	diet, relationExists := removeSorted(b.diet[predatorID], preyID)
	if !relationExists {
		b.stats.Rejected++
		return ErrNoRelation
	}
	b.diet[predatorID] = diet
	if len(diet) == 0 {
		delete(b.diet, predatorID)
	}
	predators, _ := removeSorted(b.predators[preyID], predatorID)
	b.predators[preyID] = predators
	if len(predators) == 0 {
		delete(b.predators, preyID)
	}

	b.stats.Relations--
	b.revision++
	b.generation++
	predator.revision = b.revision
	prey.revision = b.revision
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	return nil
}

func (b *EcologyBoard) settleSpeciesLocked(species *ecoSpecies) (bool, int) {
	if !species.alive {
		return false, 0
	}
	growth := b.cfg.Growth
	if room := species.capacity - species.population; growth > room {
		growth = room
	}
	if growth <= 0 {
		return false, 0
	}
	species.population += growth
	species.gen++
	return true, growth
}

func (b *EcologyBoard) Advance() (AdvanceReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.SettleBudget
	report := AdvanceReport{
		BudgetLeft: budget,
		Cursor:     b.cursor,
		Generation: b.generation,
		Revision:   b.revision,
	}
	n := len(b.order)
	if n == 0 || budget <= 0 {
		if budget < 0 {
			report.BudgetLeft = 0
		}
		return report, nil
	}
	if b.cursor < 0 || b.cursor >= n {
		b.cursor = 0
		report.Cursor = 0
	}

	examined := 0
	grown := 0
	births := 0
	advanced := false

	settle := func(species *ecoSpecies) {
		didGrow, added := b.settleSpeciesLocked(species)
		if !didGrow {
			return
		}
		if !advanced {
			b.revision++
			b.generation++
			advanced = true
		}
		species.revision = b.revision
		grown++
		births += added
		b.stats.Population += added
		b.stats.Births += int64(added)
	}

	if n <= 2*budget {
		for examined < budget && examined < n {
			index := (b.cursor + examined) % n
			examined++
			settle(b.order[index])
		}
		b.cursor = (b.cursor + examined) % n
	} else {
		end := b.cursor + budget
		if end > n {
			end = n
		}
		for index := b.cursor; index < end; index++ {
			examined++
			settle(b.order[index])
		}
		b.cursor = end
		if b.cursor >= n {
			b.cursor = 0
		}
	}

	if advanced {
		b.stats.Revision = b.revision
		b.stats.Generation = b.generation
	}
	report.Examined = examined
	report.Grown = grown
	report.Births = births
	report.BudgetLeft = budget - examined
	report.Cursor = b.cursor
	report.Generation = b.generation
	report.Revision = b.revision
	return report, nil
}

func (b *EcologyBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.validateLocked()
}

func (b *EcologyBoard) validateLocked() error {
	if b.generation < 1 || b.revision < 0 {
		return fmt.Errorf("%w: invalid board generation or revision", ErrInvariant)
	}
	if b.stats.Generation != b.generation || b.stats.Revision != b.revision {
		return fmt.Errorf("%w: board counters are out of sync", ErrInvariant)
	}
	if len(b.order) != len(b.species) {
		return fmt.Errorf("%w: chain and species map differ", ErrInvariant)
	}

	population := 0
	extinct := 0
	seen := make(map[string]struct{}, len(b.species))
	for _, species := range b.order {
		if species == nil {
			return fmt.Errorf("%w: nil species in chain", ErrInvariant)
		}
		record, ok := b.species[species.id]
		if !ok || record != species {
			return fmt.Errorf("%w: species %q is not the map record", ErrInvariant, species.id)
		}
		if _, duplicate := seen[species.id]; duplicate {
			return fmt.Errorf("%w: duplicate chain species %q", ErrInvariant, species.id)
		}
		seen[species.id] = struct{}{}
		if species.capacity <= 0 || species.population < 0 || species.population > species.capacity {
			return fmt.Errorf("%w: species %q has invalid population bounds", ErrInvariant, species.id)
		}
		if species.gen == 0 || species.revision > b.revision {
			return fmt.Errorf("%w: species %q has invalid generation", ErrInvariant, species.id)
		}
		if species.population > 0 && !species.alive {
			return fmt.Errorf("%w: species %q is extinct with population", ErrInvariant, species.id)
		}
		if !species.alive {
			extinct++
		}
		population += species.population
	}
	if len(seen) != len(b.species) {
		return fmt.Errorf("%w: species map has an untracked record", ErrInvariant)
	}
	if b.stats.Species != len(b.species) || b.stats.Extinct != extinct || b.stats.Population != population {
		return fmt.Errorf("%w: species counters disagree", ErrInvariant)
	}
	if b.stats.Births < 0 || b.stats.Predations < 0 || b.stats.Rejected < 0 {
		return fmt.Errorf("%w: negative activity counter", ErrInvariant)
	}

	if len(b.order) == 0 {
		if b.cursor != 0 {
			return fmt.Errorf("%w: cursor is nonzero on an empty chain", ErrInvariant)
		}
	} else if b.cursor < 0 || b.cursor >= len(b.order) {
		return fmt.Errorf("%w: cursor %d is outside chain length %d", ErrInvariant, b.cursor, len(b.order))
	}

	dietEdges := 0
	for predatorID, diet := range b.diet {
		predator, ok := b.species[predatorID]
		if !ok || predator.id != predatorID {
			return fmt.Errorf("%w: diet index has unknown predator %q", ErrInvariant, predatorID)
		}
		if !sort.StringsAreSorted(diet) || hasDuplicateSorted(diet) {
			return fmt.Errorf("%w: diet for %q is not sorted or unique", ErrInvariant, predatorID)
		}
		for _, preyID := range diet {
			prey, ok := b.species[preyID]
			if !ok || prey.id != preyID || predatorID == preyID {
				return fmt.Errorf("%w: diet edge %q -> %q is invalid", ErrInvariant, predatorID, preyID)
			}
			if !containsSorted(b.predators[preyID], predatorID) {
				return fmt.Errorf("%w: reverse index missing %q -> %q", ErrInvariant, predatorID, preyID)
			}
			dietEdges++
		}
	}
	predatorEdges := 0
	for preyID, predators := range b.predators {
		prey, ok := b.species[preyID]
		if !ok || prey.id != preyID {
			return fmt.Errorf("%w: predator index has unknown prey %q", ErrInvariant, preyID)
		}
		if !sort.StringsAreSorted(predators) || hasDuplicateSorted(predators) {
			return fmt.Errorf("%w: predators for %q are not sorted or unique", ErrInvariant, preyID)
		}
		for _, predatorID := range predators {
			if !containsSorted(b.diet[predatorID], preyID) {
				return fmt.Errorf("%w: forward index missing %q -> %q", ErrInvariant, predatorID, preyID)
			}
			predatorEdges++
		}
	}
	if dietEdges != predatorEdges || dietEdges != b.stats.Relations {
		return fmt.Errorf("%w: relation indexes or counter disagree", ErrInvariant)
	}
	return nil
}

type snapshotWriter struct {
	buf []byte
}

func (w *snapshotWriter) writeBytes(value []byte) {
	w.buf = append(w.buf, value...)
}

func (w *snapshotWriter) writeUint64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	w.buf = append(w.buf, encoded[:]...)
}

func (w *snapshotWriter) writeInt64(value int64) {
	w.writeUint64(uint64(value))
}

func (w *snapshotWriter) writeString(value string) {
	w.writeUint64(uint64(len(value)))
	w.buf = append(w.buf, value...)
}

type snapshotReader struct {
	data []byte
	pos  int
}

func (r *snapshotReader) readBytes(count int) ([]byte, error) {
	if count < 0 || r.pos+count > len(r.data) {
		return nil, ErrBadSnapshot
	}
	value := r.data[r.pos : r.pos+count]
	r.pos += count
	return value, nil
}

func (r *snapshotReader) readUint64() (uint64, error) {
	encoded, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(encoded), nil
}

func (r *snapshotReader) readInt64() (int64, error) {
	value, err := r.readUint64()
	return int64(value), err
}

func (r *snapshotReader) readString() (string, error) {
	length, err := r.readUint64()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.data)-r.pos) {
		return "", ErrBadSnapshot
	}
	value, err := r.readBytes(int(length))
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func readSnapshotCounter(reader *snapshotReader) (int, error) {
	value, err := reader.readInt64()
	if err != nil {
		return 0, fmt.Errorf("%w: truncated counter", ErrBadSnapshot)
	}
	if value < 0 {
		return 0, fmt.Errorf("%w: negative counter", ErrBadSnapshot)
	}
	return int(value), nil
}

type snapshotSpecies struct {
	id         string
	population int64
	capacity   int64
	alive      bool
	generation uint64
	revision   uint64
}

type snapshotRelation struct {
	predator string
	prey     string
}

type snapshotState struct {
	generation uint64
	revision   uint64
	cursor     int64
	stats      EcoStats
	species    []snapshotSpecies
	relations  []snapshotRelation
}

func (b *EcologyBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	writer := snapshotWriter{buf: make([]byte, 0, 4096)}
	writer.writeBytes([]byte(snapshotMagic))
	writer.writeUint64(b.generation)
	writer.writeUint64(b.revision)
	writer.writeInt64(int64(b.cursor))
	writer.writeInt64(int64(b.stats.Species))
	writer.writeInt64(int64(b.stats.Extinct))
	writer.writeInt64(int64(b.stats.Relations))
	writer.writeInt64(int64(b.stats.Population))
	writer.writeInt64(b.stats.Births)
	writer.writeInt64(b.stats.Predations)
	writer.writeInt64(b.stats.Rejected)
	writer.writeUint64(b.stats.Generation)
	writer.writeUint64(b.stats.Revision)

	writer.writeUint64(uint64(len(b.order)))
	for _, species := range b.order {
		writer.writeString(species.id)
		writer.writeInt64(int64(species.population))
		writer.writeInt64(int64(species.capacity))
		if species.alive {
			writer.buf = append(writer.buf, 1)
		} else {
			writer.buf = append(writer.buf, 0)
		}
		writer.writeUint64(species.gen)
		writer.writeUint64(species.revision)
	}

	relations := b.relationViewsLocked()
	writer.writeUint64(uint64(len(relations)))
	for _, relation := range relations {
		writer.writeString(relation.PredatorID)
		writer.writeString(relation.PreyID)
	}
	return writer.buf, nil
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	reader := snapshotReader{data: data}
	magic, err := reader.readBytes(len(snapshotMagic))
	if err != nil || string(magic) != snapshotMagic {
		return nil, fmt.Errorf("%w: unrecognized snapshot", ErrBadSnapshot)
	}

	state := &snapshotState{}
	if state.generation, err = reader.readUint64(); err != nil {
		return nil, fmt.Errorf("%w: truncated generation", ErrBadSnapshot)
	}
	if state.revision, err = reader.readUint64(); err != nil {
		return nil, fmt.Errorf("%w: truncated revision", ErrBadSnapshot)
	}
	if state.cursor, err = reader.readInt64(); err != nil {
		return nil, fmt.Errorf("%w: truncated cursor", ErrBadSnapshot)
	}
	if state.stats.Species, err = readSnapshotCounter(&reader); err != nil {
		return nil, err
	}
	if state.stats.Extinct, err = readSnapshotCounter(&reader); err != nil {
		return nil, err
	}
	if state.stats.Relations, err = readSnapshotCounter(&reader); err != nil {
		return nil, err
	}
	if state.stats.Population, err = readSnapshotCounter(&reader); err != nil {
		return nil, err
	}
	if state.stats.Births, err = reader.readInt64(); err != nil {
		return nil, fmt.Errorf("%w: truncated births", ErrBadSnapshot)
	}
	if state.stats.Predations, err = reader.readInt64(); err != nil {
		return nil, fmt.Errorf("%w: truncated predations", ErrBadSnapshot)
	}
	if state.stats.Rejected, err = reader.readInt64(); err != nil {
		return nil, fmt.Errorf("%w: truncated rejected", ErrBadSnapshot)
	}
	if state.stats.Generation, err = reader.readUint64(); err != nil {
		return nil, fmt.Errorf("%w: truncated stats generation", ErrBadSnapshot)
	}
	if state.stats.Revision, err = reader.readUint64(); err != nil {
		return nil, fmt.Errorf("%w: truncated stats revision", ErrBadSnapshot)
	}

	speciesCount, err := reader.readUint64()
	if err != nil {
		return nil, fmt.Errorf("%w: truncated species count", ErrBadSnapshot)
	}
	if speciesCount > uint64(len(data)) {
		return nil, fmt.Errorf("%w: species count is out of range", ErrBadSnapshot)
	}
	state.species = make([]snapshotSpecies, 0, speciesCount)
	for index := uint64(0); index < speciesCount; index++ {
		record := snapshotSpecies{}
		if record.id, err = reader.readString(); err != nil {
			return nil, fmt.Errorf("%w: truncated species id", ErrBadSnapshot)
		}
		if record.population, err = reader.readInt64(); err != nil {
			return nil, fmt.Errorf("%w: truncated population", ErrBadSnapshot)
		}
		if record.capacity, err = reader.readInt64(); err != nil {
			return nil, fmt.Errorf("%w: truncated capacity", ErrBadSnapshot)
		}
		alive, err := reader.readBytes(1)
		if err != nil {
			return nil, fmt.Errorf("%w: truncated alive flag", ErrBadSnapshot)
		}
		record.alive = alive[0] == 1
		if record.generation, err = reader.readUint64(); err != nil {
			return nil, fmt.Errorf("%w: truncated species generation", ErrBadSnapshot)
		}
		if record.revision, err = reader.readUint64(); err != nil {
			return nil, fmt.Errorf("%w: truncated species revision", ErrBadSnapshot)
		}
		state.species = append(state.species, record)
	}

	relationCount, err := reader.readUint64()
	if err != nil {
		return nil, fmt.Errorf("%w: truncated relation count", ErrBadSnapshot)
	}
	if relationCount > uint64(len(data)) {
		return nil, fmt.Errorf("%w: relation count is out of range", ErrBadSnapshot)
	}
	state.relations = make([]snapshotRelation, 0, relationCount)
	for index := uint64(0); index < relationCount; index++ {
		relation := snapshotRelation{}
		if relation.predator, err = reader.readString(); err != nil {
			return nil, fmt.Errorf("%w: truncated predator id", ErrBadSnapshot)
		}
		if relation.prey, err = reader.readString(); err != nil {
			return nil, fmt.Errorf("%w: truncated prey id", ErrBadSnapshot)
		}
		state.relations = append(state.relations, relation)
	}
	if reader.pos != len(data) {
		return nil, fmt.Errorf("%w: trailing snapshot bytes", ErrBadSnapshot)
	}
	return state, nil
}

func validateSnapshotState(state *snapshotState) error {
	if state.generation < 1 || state.revision < 0 {
		return fmt.Errorf("%w: invalid snapshot generation", ErrBadSnapshot)
	}
	if state.stats.Generation != state.generation || state.stats.Revision != state.revision {
		return fmt.Errorf("%w: snapshot counters are out of sync", ErrBadSnapshot)
	}
	if state.cursor < 0 || (len(state.species) > 0 && state.cursor >= int64(len(state.species))) {
		return fmt.Errorf("%w: invalid snapshot cursor", ErrBadSnapshot)
	}
	if state.stats.Species != len(state.species) || state.stats.Relations != len(state.relations) {
		return fmt.Errorf("%w: snapshot counts disagree", ErrBadSnapshot)
	}

	ids := make(map[string]struct{}, len(state.species))
	population := int64(0)
	extinct := 0
	for _, species := range state.species {
		if species.id == "" {
			return fmt.Errorf("%w: empty species id", ErrBadSnapshot)
		}
		if _, exists := ids[species.id]; exists {
			return fmt.Errorf("%w: duplicate species %q", ErrBadSnapshot, species.id)
		}
		ids[species.id] = struct{}{}
		if species.capacity <= 0 {
			return fmt.Errorf("%w: species %q has invalid capacity", ErrBadSnapshot, species.id)
		}
		if species.population < 0 {
			return fmt.Errorf("%w: species %q has negative population", ErrBadSnapshot, species.id)
		}
		if species.population > species.capacity {
			return fmt.Errorf("%w: species %q population exceeds capacity", ErrSnapshotBounds, species.id)
		}
		if species.generation == 0 || species.revision > state.revision {
			return fmt.Errorf("%w: species %q has invalid generation", ErrBadSnapshot, species.id)
		}
		if species.population > 0 && !species.alive {
			return fmt.Errorf("%w: extinct species %q has population", ErrBadSnapshot, species.id)
		}
		if !species.alive {
			extinct++
		}
		population += species.population
	}
	if state.stats.Extinct != extinct || state.stats.Population != int(population) {
		return fmt.Errorf("%w: snapshot population counters disagree", ErrBadSnapshot)
	}
	if state.stats.Births < 0 || state.stats.Predations < 0 || state.stats.Rejected < 0 {
		return fmt.Errorf("%w: negative activity counter", ErrBadSnapshot)
	}

	edges := make(map[RelationView]struct{}, len(state.relations))
	for _, relation := range state.relations {
		if relation.predator == "" || relation.prey == "" {
			return fmt.Errorf("%w: empty relation endpoint", ErrBadSnapshot)
		}
		if relation.predator == relation.prey {
			return fmt.Errorf("%w: self relation in snapshot", ErrBadSnapshot)
		}
		if _, ok := ids[relation.predator]; !ok {
			return fmt.Errorf("%w: relation references unknown predator %q", ErrBadSnapshot, relation.predator)
		}
		if _, ok := ids[relation.prey]; !ok {
			return fmt.Errorf("%w: relation references unknown prey %q", ErrBadSnapshot, relation.prey)
		}
		key := RelationView{PredatorID: relation.predator, PreyID: relation.prey}
		if _, duplicate := edges[key]; duplicate {
			return fmt.Errorf("%w: duplicate relation %q -> %q", ErrBadSnapshot, relation.predator, relation.prey)
		}
		edges[key] = struct{}{}
	}
	return nil
}

func buildSnapshotBoard(state *snapshotState, cfg EcoConfig) *EcologyBoard {
	board := NewEcologyBoard(cfg)
	board.generation = state.generation
	board.revision = state.revision
	board.cursor = int(state.cursor)
	board.stats = state.stats
	board.stats.Generation = state.generation
	board.stats.Revision = state.revision

	for _, record := range state.species {
		species := &ecoSpecies{
			id:         record.id,
			population: int(record.population),
			capacity:   int(record.capacity),
			alive:      record.alive,
			gen:        record.generation,
			revision:   record.revision,
		}
		board.species[record.id] = species
		board.order = append(board.order, species)
	}
	for _, relation := range state.relations {
		board.diet[relation.predator] = insertSorted(board.diet[relation.predator], relation.prey)
		board.predators[relation.prey] = insertSorted(board.predators[relation.prey], relation.predator)
	}
	return board
}

func (b *EcologyBoard) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	if err := validateSnapshotState(state); err != nil {
		return err
	}
	if len(state.species) > b.cfg.MaxSpecies {
		return fmt.Errorf("%w: snapshot has %d species but current MaxSpecies is %d",
			ErrSnapshotBounds, len(state.species), b.cfg.MaxSpecies)
	}

	candidate := buildSnapshotBoard(state, b.cfg)
	if err := candidate.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	b.cfg = candidate.cfg
	b.generation = candidate.generation
	b.revision = candidate.revision
	b.species = candidate.species
	b.diet = candidate.diet
	b.predators = candidate.predators
	b.order = candidate.order
	b.cursor = candidate.cursor
	b.stats = candidate.stats
	return nil
}
