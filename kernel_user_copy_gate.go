package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported while validating addresses and copying user buffers.
var (
	ErrInvalidRequest    = errors.New("invalid request")
	ErrSpaceExists       = errors.New("address space already registered")
	ErrSpaceNotFound     = errors.New("address space not found")
	ErrSpaceBudget       = errors.New("address space budget exhausted")
	ErrRangeOverflow     = errors.New("address range overflows")
	ErrOutOfRange        = errors.New("address range outside the user space")
	ErrKernelAddress     = errors.New("kernel side address rejected")
	ErrNullPointer       = errors.New("null user pointer rejected")
	ErrProtected         = errors.New("address range intersects a protected region")
	ErrCopyTooLong       = errors.New("copy length exceeds the budget")
	ErrCopyBudget        = errors.New("outstanding copy budget exhausted")
	ErrCopyFault         = errors.New("page fault during copy")
	ErrAttemptsExhausted = errors.New("copy attempts exhausted")
	ErrSpaceReplaced     = errors.New("address space generation replaced")
	ErrTicketState       = errors.New("copy ticket state does not allow the request")
	ErrTicketNotFound    = errors.New("copy ticket not found")
	ErrBadSnapshot       = errors.New("malformed copy snapshot")
)

// CopyRegion is a half open protected interval inside a user space.
type CopyRegion struct {
	Start uint64
	End   uint64
}

// CopyPolicy carries the fixed copy limits.
type CopyPolicy struct {
	MaxCopyLength  uint64
	MaxOutstanding int
	MaxAttempts    int
	MaxSpaces      int
	PageSize       uint64
}

// SpaceInfo is the observable state of one user address space.
type SpaceInfo struct {
	ID          string
	Base        uint64
	Size        uint64
	Generation  uint64
	HasFault    bool
	FaultOffset uint64
	Protected   []CopyRegion
}

// Copy ticket states.
const (
	CopyReserved  = "reserved"
	CopyWaiting   = "waiting"
	CopyCompleted = "completed"
	CopyFailed    = "failed"
)

// CopyTicket is one reserved user copy transaction.
type CopyTicket struct {
	ID          string
	Space       string
	Address     uint64
	Length      uint64
	Generation  uint64
	State       string
	Attempts    int
	Copied      int
	FaultOffset uint64
}

// CopyReport summarises one copy attempt.
type CopyReport struct {
	Ticket      string
	Space       string
	Address     uint64
	Length      uint64
	Copied      int
	Attempts    int
	State       string
	FaultOffset uint64
}

// CopyStats aggregates space and copy attempt counters.
type CopyStats struct {
	Spaces           int
	Rejected         int
	NullPointers     int
	KernelAddresses  int
	Overflows        int
	OutOfRange       int
	ProtectedRejects int
	TooLong          int
	BudgetRejects    int
	Faults           int
	Rollbacks        int
	Completed        int
	Active           int
}

type userSpace struct {
	id          string
	base        uint64
	size        uint64
	generation  uint64
	data        []byte
	hasFault    bool
	faultOffset uint64
	protected   []CopyRegion
}

// KernelUserCopyGate owns user address spaces and their copy tickets.
type KernelUserCopyGate struct {
	cfg CopyPolicy
	mu  sync.Mutex

	spaces      []*userSpace
	spacesByID  map[string]*userSpace
	tickets     map[string]*CopyTicket
	ticketOrder []string
	nextTicket  uint64
	stats       CopyStats
}

type gateSnapshot struct {
	Format     string          `json:"format"`
	Version    int             `json:"version"`
	Checksum   string          `json:"checksum"`
	Policy     CopyPolicy      `json:"policy"`
	Spaces     []spaceSnapshot `json:"spaces"`
	Tickets    []CopyTicket    `json:"tickets"`
	Stats      CopyStats       `json:"stats"`
	NextTicket uint64          `json:"next_ticket"`
}

type spaceSnapshot struct {
	ID          string       `json:"id"`
	Base        uint64       `json:"base"`
	Size        uint64       `json:"size"`
	Generation  uint64       `json:"generation"`
	Data        []byte       `json:"data"`
	HasFault    bool         `json:"has_fault"`
	FaultOffset uint64       `json:"fault_offset"`
	Protected   []CopyRegion `json:"protected"`
}

// NewKernelUserCopyGate builds an empty gate with fixed limits.
func NewKernelUserCopyGate(policy CopyPolicy) *KernelUserCopyGate {
	return &KernelUserCopyGate{
		cfg:        policy,
		spacesByID: make(map[string]*userSpace),
		tickets:    make(map[string]*CopyTicket),
	}
}

// Policy returns the limits fixed at construction.
func (g *KernelUserCopyGate) Policy() CopyPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// CreateSpace registers one user address space with its initial bytes.
func (g *KernelUserCopyGate) CreateSpace(id string, base, size uint64, data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if id == "" {
		return ErrInvalidRequest
	}
	if g.spacesByID == nil {
		g.spacesByID = make(map[string]*userSpace)
	}
	if _, ok := g.spacesByID[id]; ok {
		return ErrSpaceExists
	}
	if size == 0 || uint64(len(data)) != size {
		return ErrInvalidRequest
	}
	if size > ^uint64(0)-base {
		g.stats.Rejected++
		g.stats.Overflows++
		return ErrRangeOverflow
	}
	if g.cfg.MaxSpaces <= 0 || len(g.spaces) >= g.cfg.MaxSpaces {
		g.stats.Rejected++
		return ErrSpaceBudget
	}

	space := &userSpace{
		id:         id,
		base:       base,
		size:       size,
		generation: 1,
		data:       append([]byte(nil), data...),
	}
	g.spaces = append(g.spaces, space)
	g.spacesByID[id] = space
	g.stats.Spaces = len(g.spaces)
	return nil
}

// ReplaceSpace swaps the space bytes and advances the generation.
func (g *KernelUserCopyGate) ReplaceSpace(id string, data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	functionSpace, ok := g.spacesByID[id]
	if !ok {
		return ErrSpaceNotFound
	}
	if uint64(len(data)) != functionSpace.size {
		return ErrInvalidRequest
	}
	functionSpace.data = append([]byte(nil), data...)
	functionSpace.generation++
	return nil
}

// Protect marks a region inside the space as inaccessible.
func (g *KernelUserCopyGate) Protect(id string, start, end uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if id == "" {
		return ErrInvalidRequest
	}
	space, ok := g.spacesByID[id]
	if !ok {
		return ErrSpaceNotFound
	}
	if start < space.base || end > space.base+space.size || start >= end {
		return ErrInvalidRequest
	}
	for _, region := range space.protected {
		if region.Start == start && region.End == end {
			return nil
		}
	}
	space.protected = append(space.protected, CopyRegion{Start: start, End: end})
	sort.Slice(space.protected, func(i, j int) bool {
		if space.protected[i].Start == space.protected[j].Start {
			return space.protected[i].End < space.protected[j].End
		}
		return space.protected[i].Start < space.protected[j].Start
	})
	return nil
}

// SetFault makes the copy fail at the given offset inside the space.
func (g *KernelUserCopyGate) SetFault(id string, offset uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	space, ok := g.spacesByID[id]
	if !ok {
		return ErrSpaceNotFound
	}
	if offset >= space.size {
		return ErrInvalidRequest
	}
	space.hasFault = true
	space.faultOffset = offset
	return nil
}

// ClearFault removes the injected fault from the space.
func (g *KernelUserCopyGate) ClearFault(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	space, ok := g.spacesByID[id]
	if !ok {
		return ErrSpaceNotFound
	}
	space.hasFault = false
	space.faultOffset = 0
	return nil
}

// Reserve validates one range and books an outstanding copy ticket.
func (g *KernelUserCopyGate) Reserve(id string, addr, length uint64) (CopyTicket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	space, ok := g.spacesByID[id]
	if !ok {
		return CopyTicket{}, ErrSpaceNotFound
	}
	if err := g.validateRange(space, addr, length); err != nil {
		return CopyTicket{}, err
	}

	g.nextTicket++
	ticketID := "copy-" + strconv.FormatUint(g.nextTicket, 10)
	if g.tickets == nil {
		g.tickets = make(map[string]*CopyTicket)
	}
	for {
		if _, exists := g.tickets[ticketID]; !exists {
			break
		}
		g.nextTicket++
		ticketID = "copy-" + strconv.FormatUint(g.nextTicket, 10)
	}

	ticket := &CopyTicket{
		ID:         ticketID,
		Space:      id,
		Address:    addr,
		Length:     length,
		Generation: space.generation,
		State:      CopyReserved,
	}
	g.tickets[ticketID] = ticket
	g.ticketOrder = append(g.ticketOrder, ticketID)
	g.stats.Active++
	return *ticket, nil
}

func (g *KernelUserCopyGate) validateRange(space *userSpace, addr, length uint64) error {
	if addr == 0 {
		g.stats.Rejected++
		g.stats.NullPointers++
		return ErrNullPointer
	}
	if length == 0 {
		g.stats.Rejected++
		return ErrInvalidRequest
	}
	if length > g.cfg.MaxCopyLength {
		g.stats.Rejected++
		g.stats.TooLong++
		return ErrCopyTooLong
	}
	if length > ^uint64(0)-addr {
		g.stats.Rejected++
		g.stats.Overflows++
		return ErrRangeOverflow
	}
	if addr < space.base {
		g.stats.Rejected++
		g.stats.KernelAddresses++
		return ErrKernelAddress
	}
	offset := addr - space.base
	if offset >= space.size || length > space.size-offset {
		g.stats.Rejected++
		g.stats.OutOfRange++
		return ErrOutOfRange
	}
	if intersectsProtected(space.protected, addr, length) {
		g.stats.Rejected++
		g.stats.ProtectedRejects++
		return ErrProtected
	}
	if g.cfg.MaxOutstanding <= 0 || g.stats.Active >= g.cfg.MaxOutstanding {
		g.stats.Rejected++
		g.stats.BudgetRejects++
		return ErrCopyBudget
	}
	return nil
}

// CopyIn copies from the user space into the destination buffer.
func (g *KernelUserCopyGate) CopyIn(ticketID string, dst []byte) (CopyReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ticket, ok := g.tickets[ticketID]
	if !ok {
		return CopyReport{Ticket: ticketID}, ErrTicketNotFound
	}
	report := ticketReport(ticket)
	if ticket.State != CopyReserved && ticket.State != CopyWaiting {
		return report, ErrTicketState
	}
	space, ok := g.spacesByID[ticket.Space]
	if !ok {
		g.failActive(ticket)
		clear(dst)
		return ticketReport(ticket), ErrSpaceNotFound
	}
	if space.generation != ticket.Generation {
		g.failActive(ticket)
		clear(dst)
		return ticketReport(ticket), ErrSpaceReplaced
	}
	if protectedRange(space, ticket) {
		g.stats.Rejected++
		g.stats.ProtectedRejects++
		g.failActive(ticket)
		clear(dst)
		return ticketReport(ticket), ErrProtected
	}
	if uint64(len(dst)) < ticket.Length {
		g.stats.Rejected++
		clear(dst)
		return ticketReport(ticket), ErrInvalidRequest
	}
	if !g.beginAttempt(ticket) {
		g.failActive(ticket)
		clear(dst)
		return ticketReport(ticket), ErrAttemptsExhausted
	}
	if fault, ok := faultAddress(space, ticket); ok {
		clear(dst)
		ticket.State = CopyWaiting
		ticket.Copied = 0
		ticket.FaultOffset = fault
		g.stats.Faults++
		g.stats.Rollbacks++
		return ticketReport(ticket), ErrCopyFault
	}

	offset := int(ticket.Address - space.base)
	n := int(ticket.Length)
	copyByPage(dst[:n], space.data[offset:offset+n], ticket.Address, g.effectivePageSize())

	ticket.State = CopyCompleted
	ticket.Copied = n
	ticket.FaultOffset = 0
	g.stats.Active--
	g.stats.Completed++
	return ticketReport(ticket), nil
}

// CopyOut copies from the source buffer into the user space.
func (g *KernelUserCopyGate) CopyOut(ticketID string, src []byte) (CopyReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ticket, ok := g.tickets[ticketID]
	if !ok {
		return CopyReport{Ticket: ticketID}, ErrTicketNotFound
	}
	report := ticketReport(ticket)
	if ticket.State != CopyReserved && ticket.State != CopyWaiting {
		return report, ErrTicketState
	}
	space, ok := g.spacesByID[ticket.Space]
	if !ok {
		g.failActive(ticket)
		return ticketReport(ticket), ErrSpaceNotFound
	}
	if space.generation != ticket.Generation {
		g.failActive(ticket)
		return ticketReport(ticket), ErrSpaceReplaced
	}
	if protectedRange(space, ticket) {
		g.stats.Rejected++
		g.stats.ProtectedRejects++
		g.failActive(ticket)
		return ticketReport(ticket), ErrProtected
	}
	if uint64(len(src)) < ticket.Length {
		g.stats.Rejected++
		return ticketReport(ticket), ErrInvalidRequest
	}
	if !g.beginAttempt(ticket) {
		g.failActive(ticket)
		return ticketReport(ticket), ErrAttemptsExhausted
	}
	if fault, ok := faultAddress(space, ticket); ok {
		ticket.State = CopyWaiting
		ticket.Copied = 0
		ticket.FaultOffset = fault
		g.stats.Faults++
		g.stats.Rollbacks++
		return ticketReport(ticket), ErrCopyFault
	}

	offset := int(ticket.Address - space.base)
	n := int(ticket.Length)
	copyByPage(space.data[offset:offset+n], src[:n], ticket.Address, g.effectivePageSize())

	ticket.State = CopyCompleted
	ticket.Copied = n
	ticket.FaultOffset = 0
	g.stats.Active--
	g.stats.Completed++
	return ticketReport(ticket), nil
}

// Read reserves and copies one range from the user space.
func (g *KernelUserCopyGate) Read(id string, addr uint64, dst []byte) (CopyReport, error) {
	ticket, err := g.Reserve(id, addr, uint64(len(dst)))
	if err != nil {
		return CopyReport{}, err
	}
	return g.CopyIn(ticket.ID, dst)
}

// Write reserves and copies one range into the user space.
func (g *KernelUserCopyGate) Write(id string, addr uint64, src []byte) (CopyReport, error) {
	ticket, err := g.Reserve(id, addr, uint64(len(src)))
	if err != nil {
		return CopyReport{}, err
	}
	return g.CopyOut(ticket.ID, src)
}

// Abandon releases an outstanding copy ticket.
func (g *KernelUserCopyGate) Abandon(ticketID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ticket, ok := g.tickets[ticketID]
	if !ok {
		return ErrTicketNotFound
	}
	if ticket.State != CopyReserved && ticket.State != CopyWaiting {
		return ErrTicketState
	}
	delete(g.tickets, ticketID)
	g.removeTicketOrder(ticketID)
	if g.stats.Active > 0 {
		g.stats.Active--
	}
	return nil
}

// Space returns one address space record.
func (g *KernelUserCopyGate) Space(id string) (SpaceInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	space, ok := g.spacesByID[id]
	if !ok {
		return SpaceInfo{}, false
	}
	return spaceInfo(space), true
}

// Spaces returns every address space in registration order.
func (g *KernelUserCopyGate) Spaces() []SpaceInfo {
	g.mu.Lock()
	defer g.mu.Unlock()

	out := make([]SpaceInfo, 0, len(g.spaces))
	for _, space := range g.spaces {
		out = append(out, spaceInfo(space))
	}
	return out
}

// Ticket returns one copy ticket.
func (g *KernelUserCopyGate) Ticket(ticketID string) (CopyTicket, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ticket, ok := g.tickets[ticketID]
	if !ok {
		return CopyTicket{}, false
	}
	return *ticket, true
}

// Stats reports space and copy counters.
func (g *KernelUserCopyGate) Stats() CopyStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports the policy, spaces, tickets and counters.
func (g *KernelUserCopyGate) Snapshot() ([]byte, error) {
	g.mu.Lock()

	document := gateSnapshot{
		Format:     "kernel-user-copy-gate",
		Version:    1,
		Policy:     g.cfg,
		Spaces:     make([]spaceSnapshot, 0, len(g.spaces)),
		Tickets:    make([]CopyTicket, 0, len(g.tickets)),
		Stats:      g.stats,
		NextTicket: g.nextTicket,
	}
	for _, space := range g.spaces {
		document.Spaces = append(document.Spaces, spaceSnapshot{
			ID:          space.id,
			Base:        space.base,
			Size:        space.size,
			Generation:  space.generation,
			Data:        append([]byte(nil), space.data...),
			HasFault:    space.hasFault,
			FaultOffset: space.faultOffset,
			Protected:   append([]CopyRegion(nil), space.protected...),
		})
	}

	ordered := make([]string, 0, len(g.tickets))
	seen := make(map[string]struct{}, len(g.tickets))
	for _, ticketID := range g.ticketOrder {
		ticket, ok := g.tickets[ticketID]
		if !ok {
			continue
		}
		seen[ticketID] = struct{}{}
		ordered = append(ordered, ticketID)
		document.Tickets = append(document.Tickets, *ticket)
	}
	remaining := make([]string, 0, len(g.tickets)-len(ordered))
	for ticketID := range g.tickets {
		if _, ok := seen[ticketID]; !ok {
			remaining = append(remaining, ticketID)
		}
	}
	sort.Strings(remaining)
	for _, ticketID := range remaining {
		document.Tickets = append(document.Tickets, *g.tickets[ticketID])
	}

	g.mu.Unlock()

	canonical, err := json.Marshal(document)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(canonical)
	document.Checksum = hex.EncodeToString(sum[:])
	data, err := json.Marshal(document)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the gate state from a snapshot.
func (g *KernelUserCopyGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var document gateSnapshot
	if err := json.Unmarshal(data, &document); err != nil {
		return ErrBadSnapshot
	}
	if document.Format != "kernel-user-copy-gate" || document.Version != 1 {
		return ErrBadSnapshot
	}
	savedChecksum := document.Checksum
	document.Checksum = ""
	canonical, err := json.Marshal(document)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(canonical)
	if savedChecksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	spaces := make([]*userSpace, 0, len(document.Spaces))
	spacesByID := make(map[string]*userSpace, len(document.Spaces))
	for _, saved := range document.Spaces {
		if saved.ID == "" || saved.Size == 0 || uint64(len(saved.Data)) != saved.Size || saved.Generation == 0 {
			return ErrBadSnapshot
		}
		if saved.Size > ^uint64(0)-saved.Base {
			return ErrBadSnapshot
		}
		if _, ok := spacesByID[saved.ID]; ok {
			return ErrBadSnapshot
		}
		if saved.HasFault && saved.FaultOffset >= saved.Size {
			return ErrBadSnapshot
		}
		for _, region := range saved.Protected {
			if region.Start < saved.Base || region.End > saved.Base+saved.Size || region.Start >= region.End {
				return ErrBadSnapshot
			}
		}
		space := &userSpace{
			id:          saved.ID,
			base:        saved.Base,
			size:        saved.Size,
			generation:  saved.Generation,
			data:        append([]byte(nil), saved.Data...),
			hasFault:    saved.HasFault,
			faultOffset: saved.FaultOffset,
			protected:   append([]CopyRegion(nil), saved.Protected...),
		}
		spaces = append(spaces, space)
		spacesByID[space.id] = space
	}

	tickets := make(map[string]*CopyTicket, len(document.Tickets))
	ticketOrder := make([]string, 0, len(document.Tickets))
	active := 0
	for i := range document.Tickets {
		saved := document.Tickets[i]
		if saved.ID == "" || saved.Space == "" || saved.Length == 0 || saved.Length > document.Policy.MaxCopyLength || saved.Attempts < 0 || saved.Copied < 0 {
			return ErrBadSnapshot
		}
		if _, ok := tickets[saved.ID]; ok {
			return ErrBadSnapshot
		}
		space, ok := spacesByID[saved.Space]
		if !ok {
			return ErrBadSnapshot
		}
		if saved.Address < space.base || saved.Address-space.base >= space.size ||
			saved.Length > space.size-(saved.Address-space.base) || uint64(saved.Copied) > saved.Length {
			return ErrBadSnapshot
		}
		switch saved.State {
		case CopyReserved, CopyWaiting:
			active++
		case CopyCompleted, CopyFailed:
		default:
			return ErrBadSnapshot
		}
		ticket := saved
		tickets[ticket.ID] = &ticket
		ticketOrder = append(ticketOrder, ticket.ID)
	}
	if document.Stats.Spaces != len(spaces) || document.Stats.Active != active ||
		len(spaces) > document.Policy.MaxSpaces || active > document.Policy.MaxOutstanding {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = document.Policy
	g.spaces = spaces
	g.spacesByID = spacesByID
	g.tickets = tickets
	g.ticketOrder = ticketOrder
	nextTicket := g.nextTicket
	if document.NextTicket > nextTicket {
		nextTicket = document.NextTicket
	}
	g.nextTicket = nextTicket
	g.stats = document.Stats
	g.stats.Spaces = len(spaces)
	g.stats.Active = active
	return nil
}

func (g *KernelUserCopyGate) beginAttempt(ticket *CopyTicket) bool {
	wasWaiting := ticket.State == CopyWaiting
	ticket.Attempts++
	maxAttempts := g.cfg.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	return !wasWaiting || ticket.Attempts < maxAttempts
}

func (g *KernelUserCopyGate) failActive(ticket *CopyTicket) {
	if ticket.State == CopyReserved || ticket.State == CopyWaiting {
		if g.stats.Active > 0 {
			g.stats.Active--
		}
	}
	ticket.State = CopyFailed
	ticket.Copied = 0
}

func (g *KernelUserCopyGate) effectivePageSize() uint64 {
	if g.cfg.PageSize == 0 {
		return 4096
	}
	return g.cfg.PageSize
}

func (g *KernelUserCopyGate) removeTicketOrder(ticketID string) {
	for i, id := range g.ticketOrder {
		if id == ticketID {
			g.ticketOrder = append(g.ticketOrder[:i], g.ticketOrder[i+1:]...)
			return
		}
	}
}

func ticketReport(ticket *CopyTicket) CopyReport {
	return CopyReport{
		Ticket:      ticket.ID,
		Space:       ticket.Space,
		Address:     ticket.Address,
		Length:      ticket.Length,
		Copied:      ticket.Copied,
		Attempts:    ticket.Attempts,
		State:       ticket.State,
		FaultOffset: ticket.FaultOffset,
	}
}

func spaceInfo(space *userSpace) SpaceInfo {
	return SpaceInfo{
		ID:          space.id,
		Base:        space.base,
		Size:        space.size,
		Generation:  space.generation,
		HasFault:    space.hasFault,
		FaultOffset: space.faultOffset,
		Protected:   append([]CopyRegion(nil), space.protected...),
	}
}

func intersectsProtected(regions []CopyRegion, addr, length uint64) bool {
	end := addr + length
	for _, region := range regions {
		if region.Start < end && addr < region.End {
			return true
		}
	}
	return false
}

func protectedRange(space *userSpace, ticket *CopyTicket) bool {
	if ticket.Length > ^uint64(0)-ticket.Address {
		return true
	}
	return intersectsProtected(space.protected, ticket.Address, ticket.Length)
}

func faultAddress(space *userSpace, ticket *CopyTicket) (uint64, bool) {
	if !space.hasFault || ticket.Length > ^uint64(0)-ticket.Address {
		return 0, false
	}
	fault := space.base + space.faultOffset
	end := ticket.Address + ticket.Length
	if fault >= ticket.Address && fault < end {
		return fault, true
	}
	return 0, false
}

func copyByPage(dst, src []byte, start, pageSize uint64) {
	if pageSize == 0 {
		pageSize = 4096
	}
	dstOffset, srcOffset := 0, 0
	cursor := start
	for srcOffset < len(src) {
		remaining := len(src) - srcOffset
		toBoundary := pageSize - cursor%pageSize
		n := remaining
		if uint64(n) > toBoundary {
			n = int(toBoundary)
		}
		copy(dst[dstOffset:dstOffset+n], src[srcOffset:srcOffset+n])
		dstOffset += n
		srcOffset += n
		cursor += uint64(n)
	}
}
