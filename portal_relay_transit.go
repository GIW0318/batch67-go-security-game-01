package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrPortalUnknown     = errors.New("portal is not registered")
	ErrPortalExists      = errors.New("portal is already registered")
	ErrPortalRetired     = errors.New("portal is retired")
	ErrPortalLimit       = errors.New("portal capacity reached")
	ErrEntityUnknown     = errors.New("entity is not tracked")
	ErrEntityMisplaced   = errors.New("entity is not standing on the departure anchor")
	ErrEntityLimit       = errors.New("entity capacity reached")
	ErrCredentialUnknown = errors.New("credential is unknown")
	ErrCredentialStale   = errors.New("credential was issued for an older link")
	ErrCredentialUsed    = errors.New("credential was already used")
	ErrCredentialLimit   = errors.New("credential capacity reached")
	ErrAnchorUnknown     = errors.New("anchor is not known")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

type PortalConfig struct {
	MaxPortals     int
	MaxEntities    int
	MaxCredentials int
	SweepBudget    int
}

type PortalLink struct {
	PortalID   string
	From       string
	To         string
	Generation uint64
	Active     bool
	Transits   int
	Arrivals   int
}

type PortalEntity struct {
	ID         string
	Anchor     string
	PortalID   string
	Generation uint64
	Transits   int
	Revision   uint64
}

type TransitCredential struct {
	EntityID   string
	PortalID   string
	Token      uint64
	Generation uint64
	Revision   uint64
}

type PortalTransit struct {
	EntityID   string
	PortalID   string
	From       string
	To         string
	Token      uint64
	Generation uint64
	Revision   uint64
}

type PortalPurgeReport struct {
	Examined   int
	Dropped    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

type PortalStats struct {
	Portals     int
	Active      int
	Entities    int
	Credentials int
	Transits    int64
	Arrivals    int64
	Rejected    int64
	Revision    uint64
	Generation  uint64
}

type portalLinkState struct {
	link             PortalLink
	heldCredentials  int
	staleCredentials int
}

type portalEntityState struct {
	entity PortalEntity
}

type portalCredential struct {
	cred      TransitCredential
	used      bool
	seq       uint64
	prevToken uint64
	nextToken uint64
}

const (
	portalSnapshotMagic   = "gsb-batch67-portal-relay-transit"
	portalSnapshotVersion = 1
)

type portalSnapshotCredential struct {
	Credential TransitCredential `json:"credential"`
	Used       bool              `json:"used"`
	Seq        uint64            `json:"seq"`
}

type portalSnapshotData struct {
	Version     int                        `json:"version"`
	Config      PortalConfig               `json:"config"`
	Generation  uint64                     `json:"generation"`
	Revision    uint64                     `json:"revision"`
	Sequence    uint64                     `json:"sequence"`
	SweepNext   uint64                     `json:"sweep_next"`
	SweepDone   bool                       `json:"sweep_done"`
	Stats       PortalStats                `json:"stats"`
	Portals     []PortalLink               `json:"portals"`
	Entities    []PortalEntity             `json:"entities"`
	Credentials []portalSnapshotCredential `json:"credentials"`
}

type portalSnapshotEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	CRC     uint32          `json:"crc"`
	Payload json.RawMessage `json:"payload"`
}

type PortalRelayLedger struct {
	cfg PortalConfig

	mu sync.Mutex

	generation  uint64
	revision    uint64
	sequence    uint64
	portals     map[string]*portalLinkState
	entities    map[string]*portalEntityState
	credentials map[uint64]*portalCredential
	anchors     map[string]map[string]struct{}

	heldHead   uint64
	heldTail   uint64
	heldCount  int
	staleCount int
	sweepNext  uint64
	sweepDone  bool

	stats PortalStats
}

func NewPortalRelayLedger(cfg PortalConfig) *PortalRelayLedger {
	return &PortalRelayLedger{
		cfg:         cfg,
		generation:  1,
		portals:     make(map[string]*portalLinkState),
		entities:    make(map[string]*portalEntityState),
		credentials: make(map[uint64]*portalCredential),
		anchors:     make(map[string]map[string]struct{}),
		stats:       PortalStats{Generation: 1},
	}
}

func validPortalConfig(cfg PortalConfig) bool {
	return cfg.MaxPortals > 0 &&
		cfg.MaxEntities > 0 &&
		cfg.MaxCredentials > 0 &&
		cfg.SweepBudget > 0
}

func (p *PortalRelayLedger) rejectLocked(err error) error {
	p.stats.Rejected++
	return err
}

func (p *PortalRelayLedger) Config() PortalConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

func (p *PortalRelayLedger) Configure(cfg PortalConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !validPortalConfig(cfg) {
		return p.rejectLocked(ErrInvalidArgument)
	}

	p.cfg = cfg
	p.generation++
	p.stats.Generation = p.generation
	return nil
}

func (p *PortalRelayLedger) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

func (p *PortalRelayLedger) Revision() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.revision
}

func (p *PortalRelayLedger) Stats() PortalStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

func (p *PortalRelayLedger) sortedLinksLocked() []PortalLink {
	ids := make([]string, 0, len(p.portals))
	for portalID := range p.portals {
		ids = append(ids, portalID)
	}
	sort.Strings(ids)

	links := make([]PortalLink, 0, len(ids))
	for _, portalID := range ids {
		links = append(links, p.portals[portalID].link)
	}
	return links
}

func (p *PortalRelayLedger) sortedEntitiesLocked() []PortalEntity {
	ids := make([]string, 0, len(p.entities))
	for entityID := range p.entities {
		ids = append(ids, entityID)
	}
	sort.Strings(ids)

	entities := make([]PortalEntity, 0, len(ids))
	for _, entityID := range ids {
		entities = append(entities, p.entities[entityID].entity)
	}
	return entities
}

func (p *PortalRelayLedger) Link(portalID string) (PortalLink, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state, ok := p.portals[portalID]
	if !ok {
		return PortalLink{}, false
	}
	return state.link, true
}

func (p *PortalRelayLedger) Links() []PortalLink {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sortedLinksLocked()
}

func (p *PortalRelayLedger) Entity(entityID string) (PortalEntity, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state, ok := p.entities[entityID]
	if !ok {
		return PortalEntity{}, false
	}
	return state.entity, true
}

func (p *PortalRelayLedger) Entities() []PortalEntity {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sortedEntitiesLocked()
}

func (p *PortalRelayLedger) Endpoint(entityID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state, ok := p.entities[entityID]
	if !ok {
		return "", false
	}
	return state.entity.Anchor, true
}

func (p *PortalRelayLedger) EntitiesAt(anchor string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	members := p.anchors[anchor]
	entityIDs := make([]string, 0, len(members))
	for entityID := range members {
		entityIDs = append(entityIDs, entityID)
	}
	sort.Strings(entityIDs)
	return entityIDs
}

func (p *PortalRelayLedger) CredentialCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.heldCount
}

func (p *PortalRelayLedger) ActiveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats.Active
}

func (p *PortalRelayLedger) Credentials() []TransitCredential {
	p.mu.Lock()
	defer p.mu.Unlock()
	credentials := make([]TransitCredential, 0, p.heldCount)
	for token := p.heldHead; token != 0; {
		credential := p.credentials[token]
		if credential == nil {
			break
		}
		credentials = append(credentials, credential.cred)
		token = credential.nextToken
	}
	return credentials
}

func (p *PortalRelayLedger) addEntityAnchorLocked(entityID, anchor string) {
	members := p.anchors[anchor]
	if members == nil {
		members = make(map[string]struct{})
		p.anchors[anchor] = members
	}
	members[entityID] = struct{}{}
}

func (p *PortalRelayLedger) removeEntityAnchorLocked(entityID, anchor string) {
	members := p.anchors[anchor]
	if members == nil {
		return
	}
	delete(members, entityID)
	if len(members) == 0 {
		delete(p.anchors, anchor)
	}
}

func (p *PortalRelayLedger) appendHeldCredentialLocked(credential *portalCredential) {
	token := credential.cred.Token
	credential.prevToken = p.heldTail
	credential.nextToken = 0

	if p.heldTail != 0 {
		if tail := p.credentials[p.heldTail]; tail != nil {
			tail.nextToken = token
		}
	}
	p.heldTail = token
	if p.heldHead == 0 {
		p.heldHead = token
	}
	p.heldCount++

	if p.sweepDone {
		p.sweepDone = false
		p.sweepNext = token
	}
}

func (p *PortalRelayLedger) removeHeldCredentialLocked(credential *portalCredential) {
	token := credential.cred.Token
	prevToken := credential.prevToken
	nextToken := credential.nextToken

	if prevToken != 0 {
		if previous := p.credentials[prevToken]; previous != nil {
			previous.nextToken = nextToken
		}
	} else {
		p.heldHead = nextToken
	}

	if nextToken != 0 {
		if next := p.credentials[nextToken]; next != nil {
			next.prevToken = prevToken
		}
	} else {
		p.heldTail = prevToken
	}

	credential.prevToken = 0
	credential.nextToken = 0
	p.heldCount--

	if p.sweepNext == token {
		p.sweepNext = nextToken
		if nextToken == 0 {
			p.sweepDone = true
		}
	}
}

func (p *PortalRelayLedger) credentialStaleLocked(credential *portalCredential) bool {
	linkState, ok := p.portals[credential.cred.PortalID]
	if !ok || !linkState.link.Active {
		return true
	}
	return credential.cred.Generation != linkState.link.Generation
}

func (p *PortalRelayLedger) invalidatePortalCredentialsLocked(linkState *portalLinkState, advanceGeneration bool) {
	previousHeld := linkState.heldCredentials
	previousStale := linkState.staleCredentials

	if advanceGeneration {
		linkState.link.Generation++
	}
	linkState.staleCredentials = previousHeld
	p.staleCount += previousHeld - previousStale

	p.sweepNext = 0
	p.sweepDone = false
}

func (p *PortalRelayLedger) Pair(portalID, from, to string) (PortalLink, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if portalID == "" || from == "" || to == "" {
		return PortalLink{}, p.rejectLocked(ErrInvalidArgument)
	}
	if from == to {
		return PortalLink{}, p.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := p.portals[portalID]; exists {
		return PortalLink{}, p.rejectLocked(ErrPortalExists)
	}
	if len(p.portals) >= p.cfg.MaxPortals {
		return PortalLink{}, p.rejectLocked(ErrPortalLimit)
	}

	p.generation++
	p.revision++
	link := PortalLink{
		PortalID:   portalID,
		From:       from,
		To:         to,
		Generation: 1,
		Active:     true,
	}
	p.portals[portalID] = &portalLinkState{link: link}
	p.stats.Portals++
	p.stats.Active++
	p.stats.Generation = p.generation
	p.stats.Revision = p.revision
	return link, nil
}

func (p *PortalRelayLedger) Relink(portalID, to string) (PortalLink, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if portalID == "" || to == "" {
		return PortalLink{}, p.rejectLocked(ErrInvalidArgument)
	}
	linkState, ok := p.portals[portalID]
	if !ok {
		return PortalLink{}, p.rejectLocked(ErrPortalUnknown)
	}
	if !linkState.link.Active {
		return PortalLink{}, p.rejectLocked(ErrPortalRetired)
	}
	if to == linkState.link.From {
		return PortalLink{}, p.rejectLocked(ErrInvalidArgument)
	}

	linkState.link.To = to
	p.invalidatePortalCredentialsLocked(linkState, true)

	p.generation++
	p.revision++
	p.stats.Generation = p.generation
	p.stats.Revision = p.revision
	return linkState.link, nil
}

func (p *PortalRelayLedger) Retire(portalID string) (PortalLink, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if portalID == "" {
		return PortalLink{}, p.rejectLocked(ErrInvalidArgument)
	}
	linkState, ok := p.portals[portalID]
	if !ok {
		return PortalLink{}, p.rejectLocked(ErrPortalUnknown)
	}
	if !linkState.link.Active {
		return PortalLink{}, p.rejectLocked(ErrPortalRetired)
	}

	linkState.link.Active = false
	p.invalidatePortalCredentialsLocked(linkState, false)
	p.stats.Active--

	p.generation++
	p.revision++
	p.stats.Generation = p.generation
	p.stats.Revision = p.revision
	return linkState.link, nil
}

func (p *PortalRelayLedger) IssueTransit(entityID, portalID string) (TransitCredential, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if entityID == "" {
		return TransitCredential{}, p.rejectLocked(ErrInvalidArgument)
	}
	if portalID == "" {
		return TransitCredential{}, p.rejectLocked(ErrInvalidArgument)
	}

	linkState, ok := p.portals[portalID]
	if !ok {
		return TransitCredential{}, p.rejectLocked(ErrPortalUnknown)
	}
	if !linkState.link.Active {
		return TransitCredential{}, p.rejectLocked(ErrPortalRetired)
	}

	entityState, entityExists := p.entities[entityID]
	if entityExists && entityState.entity.Anchor != linkState.link.From {
		return TransitCredential{}, p.rejectLocked(ErrEntityMisplaced)
	}
	if !entityExists && len(p.entities) >= p.cfg.MaxEntities {
		return TransitCredential{}, p.rejectLocked(ErrEntityLimit)
	}
	if p.heldCount >= p.cfg.MaxCredentials {
		return TransitCredential{}, p.rejectLocked(ErrCredentialLimit)
	}

	p.revision++
	revision := p.revision

	if !entityExists {
		entity := PortalEntity{
			ID:         entityID,
			Anchor:     linkState.link.From,
			Generation: linkState.link.Generation,
			Revision:   revision,
		}
		p.entities[entityID] = &portalEntityState{entity: entity}
		p.addEntityAnchorLocked(entityID, linkState.link.From)
		p.stats.Entities++
	}

	p.sequence++
	token := p.sequence
	credential := TransitCredential{
		EntityID:   entityID,
		PortalID:   portalID,
		Token:      token,
		Generation: linkState.link.Generation,
		Revision:   revision,
	}
	record := &portalCredential{
		cred: credential,
		seq:  token,
	}
	p.credentials[token] = record
	linkState.heldCredentials++
	p.appendHeldCredentialLocked(record)

	p.stats.Credentials = p.heldCount
	p.stats.Revision = revision
	return credential, nil
}

func (p *PortalRelayLedger) Transit(entityID, portalID string, cred TransitCredential) (PortalTransit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if entityID == "" || portalID == "" {
		return PortalTransit{}, p.rejectLocked(ErrInvalidArgument)
	}
	if cred.Token == 0 {
		return PortalTransit{}, p.rejectLocked(ErrCredentialUnknown)
	}

	record, ok := p.credentials[cred.Token]
	if !ok {
		return PortalTransit{}, p.rejectLocked(ErrCredentialUnknown)
	}
	if record.cred.EntityID != entityID || record.cred.PortalID != portalID {
		return PortalTransit{}, p.rejectLocked(ErrCredentialUnknown)
	}
	if record.used {
		return PortalTransit{}, p.rejectLocked(ErrCredentialUsed)
	}

	linkState, ok := p.portals[record.cred.PortalID]
	if !ok {
		return PortalTransit{}, p.rejectLocked(ErrPortalUnknown)
	}
	if record.cred.Generation != linkState.link.Generation {
		return PortalTransit{}, p.rejectLocked(ErrCredentialStale)
	}
	if !linkState.link.Active {
		return PortalTransit{}, p.rejectLocked(ErrPortalRetired)
	}

	entityState, ok := p.entities[entityID]
	if !ok {
		return PortalTransit{}, p.rejectLocked(ErrEntityUnknown)
	}
	if entityState.entity.Anchor != linkState.link.From {
		return PortalTransit{}, p.rejectLocked(ErrEntityMisplaced)
	}

	p.revision++
	revision := p.revision

	entity := entityState.entity
	from := linkState.link.From
	to := linkState.link.To

	p.removeEntityAnchorLocked(entity.ID, entity.Anchor)
	entity.Anchor = to
	entity.PortalID = linkState.link.PortalID
	entity.Generation = record.cred.Generation
	entity.Transits++
	entity.Revision = revision
	entityState.entity = entity
	p.addEntityAnchorLocked(entity.ID, to)

	record.used = true
	p.removeHeldCredentialLocked(record)
	linkState.heldCredentials--

	linkState.link.Transits++
	linkState.link.Arrivals++
	p.stats.Transits++
	p.stats.Arrivals++
	p.stats.Credentials = p.heldCount
	p.stats.Revision = revision

	return PortalTransit{
		EntityID:   entity.ID,
		PortalID:   linkState.link.PortalID,
		From:       from,
		To:         to,
		Token:      record.cred.Token,
		Generation: record.cred.Generation,
		Revision:   revision,
	}, nil
}

func (p *PortalRelayLedger) PurgeStale() (PortalPurgeReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	budget := p.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}
	report := PortalPurgeReport{Generation: p.generation}

	if budget == 0 {
		report.Remaining = p.staleCount
		report.BudgetLeft = budget
		return report, nil
	}

	current := uint64(0)
	if !p.sweepDone {
		if p.sweepNext != 0 {
			current = p.sweepNext
		} else {
			current = p.heldHead
		}
	}

	examined := 0
	dropped := 0
	for examined < budget && current != 0 {
		record := p.credentials[current]
		if record == nil || record.used {
			nextToken := uint64(0)
			if record != nil {
				nextToken = record.nextToken
			}
			if p.sweepNext == current {
				p.sweepNext = nextToken
			}
			current = nextToken
			continue
		}

		examined++
		nextToken := record.nextToken
		if p.credentialStaleLocked(record) {
			p.removeHeldCredentialLocked(record)
			delete(p.credentials, record.cred.Token)

			if linkState := p.portals[record.cred.PortalID]; linkState != nil {
				linkState.heldCredentials--
				linkState.staleCredentials--
			}
			p.staleCount--
			dropped++
		}

		p.sweepNext = nextToken
		current = nextToken
		if current == 0 {
			p.sweepDone = true
			p.sweepNext = 0
		}
	}

	report.Examined = examined
	report.Dropped = dropped
	report.Remaining = p.staleCount
	report.BudgetLeft = budget - examined
	report.Generation = p.generation
	p.stats.Credentials = p.heldCount

	if dropped > 0 {
		p.generation++
		p.stats.Generation = p.generation
		report.Generation = p.generation
	}
	return report, nil
}

func (p *PortalRelayLedger) Validate() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.generation == 0 || p.stats.Generation != p.generation {
		return fmt.Errorf("portal ledger generation mismatch: ledger=%d stats=%d", p.generation, p.stats.Generation)
	}
	if p.revision != p.stats.Revision {
		return fmt.Errorf("portal ledger revision mismatch: ledger=%d stats=%d", p.revision, p.stats.Revision)
	}
	if len(p.portals) != p.stats.Portals {
		return fmt.Errorf("portal count mismatch: maps=%d stats=%d", len(p.portals), p.stats.Portals)
	}

	activePortals := 0
	sumLinkTransits := 0
	sumLinkArrivals := 0
	portalHeld := make(map[string]int, len(p.portals))
	portalStale := make(map[string]int, len(p.portals))
	for portalID, state := range p.portals {
		link := state.link
		if link.PortalID != portalID {
			return fmt.Errorf("portal key %q does not match record %q", portalID, link.PortalID)
		}
		if link.Generation == 0 || link.From == "" || link.To == "" || link.From == link.To {
			return fmt.Errorf("portal %q has an invalid link fact", portalID)
		}
		if link.Transits < 0 || link.Arrivals < 0 {
			return fmt.Errorf("portal %q has negative counters", portalID)
		}
		if state.heldCredentials < 0 || state.staleCredentials < 0 || state.staleCredentials > state.heldCredentials {
			return fmt.Errorf("portal %q has invalid credential counters", portalID)
		}
		if link.Active {
			activePortals++
		}
		sumLinkTransits += link.Transits
		sumLinkArrivals += link.Arrivals
		portalHeld[portalID] = 0
		portalStale[portalID] = 0
	}
	if activePortals != p.stats.Active {
		return fmt.Errorf("active portal mismatch: computed=%d stats=%d", activePortals, p.stats.Active)
	}

	anchorCounts := make(map[string]int, len(p.entities))
	sumEntityTransits := 0
	for entityID, state := range p.entities {
		entity := state.entity
		if entity.ID != entityID {
			return fmt.Errorf("entity key %q does not match record %q", entityID, entity.ID)
		}
		if entity.Anchor == "" || entity.Generation == 0 {
			return fmt.Errorf("entity %q has an invalid endpoint", entityID)
		}
		if entity.Transits < 0 {
			return fmt.Errorf("entity %q has a negative transit count", entityID)
		}
		if entity.PortalID != "" {
			if _, ok := p.portals[entity.PortalID]; !ok {
				return fmt.Errorf("entity %q references unknown portal %q", entityID, entity.PortalID)
			}
		}
		anchorCounts[entity.Anchor]++
		sumEntityTransits += entity.Transits
	}
	if len(p.entities) != p.stats.Entities {
		return fmt.Errorf("entity count mismatch: maps=%d stats=%d", len(p.entities), p.stats.Entities)
	}
	if int(p.stats.Transits) != sumEntityTransits || int(p.stats.Transits) != sumLinkTransits {
		return fmt.Errorf("transit count mismatch: stats=%d entities=%d links=%d", p.stats.Transits, sumEntityTransits, sumLinkTransits)
	}
	if int(p.stats.Arrivals) != sumLinkArrivals {
		return fmt.Errorf("arrival count mismatch: stats=%d links=%d", p.stats.Arrivals, sumLinkArrivals)
	}

	indexedEntities := 0
	for anchor, members := range p.anchors {
		if anchor == "" {
			return errors.New("anchor index contains an empty anchor")
		}
		if len(members) != anchorCounts[anchor] {
			return fmt.Errorf("anchor %q index size=%d entities=%d", anchor, len(members), anchorCounts[anchor])
		}
		for entityID := range members {
			state, ok := p.entities[entityID]
			if !ok || state.entity.Anchor != anchor {
				return fmt.Errorf("anchor index for %q contains misplaced entity %q", anchor, entityID)
			}
		}
		indexedEntities += len(members)
	}
	if indexedEntities != len(p.entities) {
		return fmt.Errorf("anchor index covers %d entities but ledger has %d", indexedEntities, len(p.entities))
	}
	for anchor, count := range anchorCounts {
		if len(p.anchors[anchor]) != count {
			return fmt.Errorf("entity anchor %q is missing from the index", anchor)
		}
	}

	mapHeld := 0
	mapStale := 0
	for token, record := range p.credentials {
		if token == 0 || record.cred.Token != token {
			return fmt.Errorf("credential map key %d does not match token %d", token, record.cred.Token)
		}
		if record.seq != token {
			return fmt.Errorf("credential %d has sequence %d", token, record.seq)
		}
		if record.used {
			continue
		}
		mapHeld++
		if record.cred.EntityID == "" || record.cred.PortalID == "" || record.cred.Generation == 0 {
			return fmt.Errorf("credential %d has an invalid binding", token)
		}
		if _, ok := p.entities[record.cred.EntityID]; !ok {
			return fmt.Errorf("credential %d references unknown entity", token)
		}
		_, ok := p.portals[record.cred.PortalID]
		if !ok {
			return fmt.Errorf("credential %d references unknown portal", token)
		}
		portalHeld[record.cred.PortalID]++
		if p.credentialStaleLocked(record) {
			mapStale++
			portalStale[record.cred.PortalID]++
		}
	}
	if mapHeld != p.heldCount || mapHeld != p.stats.Credentials {
		return fmt.Errorf("held credential count mismatch: map=%d list=%d stats=%d", mapHeld, p.heldCount, p.stats.Credentials)
	}
	if mapStale != p.staleCount {
		return fmt.Errorf("stale credential count mismatch: scan=%d cached=%d", mapStale, p.staleCount)
	}
	for portalID, state := range p.portals {
		if state.heldCredentials != portalHeld[portalID] {
			return fmt.Errorf("portal %q held credentials mismatch: cached=%d scan=%d", portalID, state.heldCredentials, portalHeld[portalID])
		}
		if state.staleCredentials != portalStale[portalID] {
			return fmt.Errorf("portal %q stale credentials mismatch: cached=%d scan=%d", portalID, state.staleCredentials, portalStale[portalID])
		}
	}

	listCount := 0
	previousToken := uint64(0)
	lastSequence := uint64(0)
	for token := p.heldHead; token != 0; {
		record := p.credentials[token]
		if record == nil || record.used {
			return fmt.Errorf("held list token %d is not a live credential", token)
		}
		if record.prevToken != previousToken {
			return fmt.Errorf("held list predecessor mismatch at token %d", token)
		}
		if listCount > 0 && record.seq <= lastSequence {
			return fmt.Errorf("held list is not ordered at token %d", token)
		}
		lastSequence = record.seq
		previousToken = token
		listCount++
		token = record.nextToken
	}
	if listCount != p.heldCount || p.heldTail != previousToken {
		return fmt.Errorf("held list tail/count mismatch: list=%d cached=%d tail=%d last=%d", listCount, p.heldCount, p.heldTail, previousToken)
	}
	if p.sweepDone && p.sweepNext != 0 {
		return errors.New("completed sweep cursor must not point at a credential")
	}
	if !p.sweepDone && p.sweepNext != 0 {
		record, ok := p.credentials[p.sweepNext]
		if !ok || record.used {
			return fmt.Errorf("sweep cursor %d does not reference a held credential", p.sweepNext)
		}
	}
	return nil
}

func parsePortalSnapshot(data []byte) (*portalSnapshotData, error) {
	var envelope portalSnapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if envelope.Magic != portalSnapshotMagic || envelope.Version != portalSnapshotVersion ||
		len(envelope.Payload) == 0 || crc32.ChecksumIEEE(envelope.Payload) != envelope.CRC {
		return nil, ErrBadSnapshot
	}

	var snapshot portalSnapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validatePortalSnapshot(&snapshot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return &snapshot, nil
}

func validatePortalSnapshot(snapshot *portalSnapshotData) error {
	if snapshot.Version != portalSnapshotVersion || !validPortalConfig(snapshot.Config) {
		return errors.New("unsupported snapshot version or configuration")
	}
	if snapshot.Generation == 0 || snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return errors.New("snapshot generation/revision is inconsistent")
	}

	portalIDs := make(map[string]struct{}, len(snapshot.Portals))
	for _, link := range snapshot.Portals {
		if link.PortalID == "" || link.From == "" || link.To == "" || link.From == link.To || link.Generation == 0 {
			return errors.New("snapshot contains an invalid link")
		}
		if _, exists := portalIDs[link.PortalID]; exists {
			return fmt.Errorf("duplicate portal %q", link.PortalID)
		}
		portalIDs[link.PortalID] = struct{}{}
	}

	entityIDs := make(map[string]struct{}, len(snapshot.Entities))
	for _, entity := range snapshot.Entities {
		if entity.ID == "" || entity.Anchor == "" || entity.Generation == 0 {
			return errors.New("snapshot contains an invalid entity")
		}
		if _, exists := entityIDs[entity.ID]; exists {
			return fmt.Errorf("duplicate entity %q", entity.ID)
		}
		entityIDs[entity.ID] = struct{}{}
		if entity.PortalID != "" {
			if _, ok := portalIDs[entity.PortalID]; !ok {
				return fmt.Errorf("entity %q references unknown portal", entity.ID)
			}
		}
	}

	tokenIDs := make(map[uint64]struct{}, len(snapshot.Credentials))
	maxSequence := uint64(0)
	for _, item := range snapshot.Credentials {
		credential := item.Credential
		if credential.Token == 0 || credential.EntityID == "" || credential.PortalID == "" || credential.Generation == 0 {
			return errors.New("snapshot contains an invalid credential")
		}
		if _, exists := tokenIDs[credential.Token]; exists {
			return fmt.Errorf("duplicate credential token %d", credential.Token)
		}
		tokenIDs[credential.Token] = struct{}{}
		if _, ok := entityIDs[credential.EntityID]; !ok {
			return fmt.Errorf("credential %d references unknown entity", credential.Token)
		}
		if _, ok := portalIDs[credential.PortalID]; !ok {
			return fmt.Errorf("credential %d references unknown portal", credential.Token)
		}
		sequence := item.Seq
		if sequence == 0 {
			sequence = credential.Token
		}
		if sequence > maxSequence {
			maxSequence = sequence
		}
	}
	if snapshot.Sequence < maxSequence {
		return errors.New("snapshot sequence precedes a credential sequence")
	}
	if snapshot.SweepDone && snapshot.SweepNext != 0 {
		return errors.New("snapshot sweep cursor is inconsistent")
	}
	if snapshot.SweepNext != 0 {
		for _, credential := range snapshot.Credentials {
			if credential.Credential.Token == snapshot.SweepNext && credential.Used {
				return errors.New("snapshot sweep cursor references a used credential")
			}
		}
	}
	return nil
}

func (p *PortalRelayLedger) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	credentials := make([]portalSnapshotCredential, 0, len(p.credentials))
	for _, record := range p.credentials {
		credentials = append(credentials, portalSnapshotCredential{
			Credential: record.cred,
			Used:       record.used,
			Seq:        record.seq,
		})
	}
	sort.Slice(credentials, func(i, j int) bool {
		if credentials[i].Seq != credentials[j].Seq {
			return credentials[i].Seq < credentials[j].Seq
		}
		return credentials[i].Credential.Token < credentials[j].Credential.Token
	})

	snapshot := portalSnapshotData{
		Version:     portalSnapshotVersion,
		Config:      p.cfg,
		Generation:  p.generation,
		Revision:    p.revision,
		Sequence:    p.sequence,
		SweepNext:   p.sweepNext,
		SweepDone:   p.sweepDone,
		Stats:       p.stats,
		Portals:     p.sortedLinksLocked(),
		Entities:    p.sortedEntitiesLocked(),
		Credentials: credentials,
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	envelope := portalSnapshotEnvelope{
		Magic:   portalSnapshotMagic,
		Version: portalSnapshotVersion,
		CRC:     crc32.ChecksumIEEE(payload),
		Payload: payload,
	}
	return json.Marshal(envelope)
}

func (p *PortalRelayLedger) rebuildCredentialIndexesLocked(snapshot *portalSnapshotData) {
	orderedTokens := make([]uint64, 0, len(snapshot.Credentials))
	for _, item := range snapshot.Credentials {
		if !item.Used {
			orderedTokens = append(orderedTokens, item.Credential.Token)
		}
	}
	sort.Slice(orderedTokens, func(i, j int) bool {
		left := p.credentials[orderedTokens[i]]
		right := p.credentials[orderedTokens[j]]
		return left.seq < right.seq
	})

	var previousToken uint64
	for _, token := range orderedTokens {
		record := p.credentials[token]
		record.prevToken = previousToken
		record.nextToken = 0
		if previousToken != 0 {
			p.credentials[previousToken].nextToken = token
		} else {
			p.heldHead = token
		}
		p.heldTail = token
		previousToken = token
		p.heldCount++

		if linkState := p.portals[record.cred.PortalID]; linkState != nil {
			linkState.heldCredentials++
			if p.credentialStaleLocked(record) {
				linkState.staleCredentials++
				p.staleCount++
			}
		}
	}
}

func (p *PortalRelayLedger) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	snapshot, err := parsePortalSnapshot(data)
	if err != nil {
		return err
	}

	portals := make(map[string]*portalLinkState, len(snapshot.Portals))
	for _, link := range snapshot.Portals {
		link := link
		portals[link.PortalID] = &portalLinkState{link: link}
	}

	entities := make(map[string]*portalEntityState, len(snapshot.Entities))
	anchors := make(map[string]map[string]struct{})
	for _, entity := range snapshot.Entities {
		entity := entity
		entities[entity.ID] = &portalEntityState{entity: entity}
		members := anchors[entity.Anchor]
		if members == nil {
			members = make(map[string]struct{})
			anchors[entity.Anchor] = members
		}
		members[entity.ID] = struct{}{}
	}

	credentials := make(map[uint64]*portalCredential, len(snapshot.Credentials))
	for _, item := range snapshot.Credentials {
		sequence := item.Seq
		if sequence == 0 {
			sequence = item.Credential.Token
		}
		credentials[item.Credential.Token] = &portalCredential{
			cred: item.Credential,
			used: item.Used,
			seq:  sequence,
		}
	}

	p.cfg = snapshot.Config
	p.generation = snapshot.Generation
	p.revision = snapshot.Revision
	p.sequence = snapshot.Sequence
	p.portals = portals
	p.entities = entities
	p.credentials = credentials
	p.anchors = anchors
	p.heldHead = 0
	p.heldTail = 0
	p.heldCount = 0
	p.staleCount = 0
	p.sweepNext = snapshot.SweepNext
	p.sweepDone = snapshot.SweepDone
	p.stats = snapshot.Stats

	p.rebuildCredentialIndexesLocked(snapshot)

	activePortals := 0
	for _, state := range p.portals {
		if state.link.Active {
			activePortals++
		}
	}
	p.stats.Portals = len(p.portals)
	p.stats.Active = activePortals
	p.stats.Entities = len(p.entities)
	p.stats.Credentials = p.heldCount
	p.stats.Revision = p.revision
	p.stats.Generation = p.generation
	return nil
}
