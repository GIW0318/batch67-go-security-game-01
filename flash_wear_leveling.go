package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the wear leveler.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBlockNotFound   = errors.New("block not found")
	ErrBlockExists     = errors.New("block already registered")
	ErrPageNotFound    = errors.New("logical page not found")
	ErrNoSpace         = errors.New("no free page slot")
	ErrTargetFull      = errors.New("garbage collection target is full")
	ErrWearLimit       = errors.New("block erase budget exhausted")
	ErrBlockCap        = errors.New("block capacity exhausted")
	ErrSealed          = errors.New("leveler is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Block states kept by the leveler.
const (
	BlockFree    = "free"
	BlockActive  = "active"
	BlockGarbage = "garbage"
)

// WearConfig bounds one wear leveler.
type WearConfig struct {
	MaxBlocks     int
	PagesPerBlock int
	MaxWear       int
}

// Block is the externally visible state of one flash block.
type Block struct {
	ID         int
	State      string
	EraseCount int
	ValidPages int
	Capacity   int
}

// Page is one logical page mapped to a physical slot.
type Page struct {
	LogicalID string
	BlockID   int
	Index     int
	Payload   string
}

// GCResult describes one garbage collection pass.
type GCResult struct {
	Source int
	Target int
	Moved  int
	Erased bool
	Wear   int
}

// WearStats counts the activity of one leveler.
type WearStats struct {
	Blocks     int
	Active     int
	Free       int
	Pages      int
	Invalid    int
	GCs        int
	Moved      int
	Erased     int
	Rejections int
}

// WearLeveler allocates logical pages into flash blocks and reclaims blocks by
// moving valid pages before erasing.
type WearLeveler struct {
	cfg    WearConfig
	mu     sync.Mutex
	seq    uint64
	gen    uint64
	blocks map[int]*blockEntry
	pages  map[string]Page
	stats  WearStats
	sealed bool
}

// blockEntry is one block and the state that is not part of its public view.
type blockEntry struct {
	block Block
	slots []string
}

// NewWearLeveler builds an empty leveler with the given bounds.
func NewWearLeveler(cfg WearConfig) *WearLeveler {
	return &WearLeveler{
		cfg:    cfg,
		blocks: make(map[int]*blockEntry),
		pages:  make(map[string]Page),
	}
}

// Configure replaces the bounds of the leveler.
func (l *WearLeveler) Configure(cfg WearConfig) error {
	return errNotImplemented
}

// Config returns the bounds the leveler was built with.
func (l *WearLeveler) Config() WearConfig {
	return l.cfg
}

// RegisterBlock adds one empty block to the leveler.
func (l *WearLeveler) RegisterBlock(id int) (Block, error) {
	return Block{}, errNotImplemented
}

// WritePage stores one logical page in the least worn block with a free slot.
func (l *WearLeveler) WritePage(logicalID, payload string) (Page, error) {
	return Page{}, errNotImplemented
}

// ReadPage returns the current physical mapping of one logical page.
func (l *WearLeveler) ReadPage(logicalID string) (Page, bool) {
	return Page{}, false
}

// Invalidate removes one logical page and frees its physical slot.
func (l *WearLeveler) Invalidate(logicalID string) (Page, error) {
	return Page{}, errNotImplemented
}

// PlanGC returns the block that should be reclaimed next.
func (l *WearLeveler) PlanGC() (Block, bool) {
	return Block{}, false
}

// CollectGarbage moves the valid pages of one block into another and erases
// the source block.
func (l *WearLeveler) CollectGarbage(sourceID, targetID int) (GCResult, error) {
	return GCResult{}, errNotImplemented
}

// Block returns the public view of one block.
func (l *WearLeveler) Block(id int) (Block, bool) {
	return Block{}, false
}

// Blocks returns every block ordered by identifier.
func (l *WearLeveler) Blocks() []Block {
	return nil
}

// Pages returns every live logical page ordered by logical identifier.
func (l *WearLeveler) Pages() []Page {
	return nil
}

// EraseCount reports how many times one block has been erased.
func (l *WearLeveler) EraseCount(blockID int) int {
	return 0
}

// FreeSlots reports how many page slots one block can still take.
func (l *WearLeveler) FreeSlots(blockID int) int {
	return 0
}

// Stats reports the counters of the leveler.
func (l *WearLeveler) Stats() WearStats {
	return WearStats{}
}

// Snapshot exports the blocks, page mappings and counters.
func (l *WearLeveler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole leveler state with a snapshot.
func (l *WearLeveler) Restore(data []byte) error {
	return errNotImplemented
}

// SetMaxWear replaces the per-block erase budget.
func (l *WearLeveler) SetMaxWear(n int) error {
	return errNotImplemented
}

// SetPagesPerBlock replaces the capacity of newly registered blocks.
func (l *WearLeveler) SetPagesPerBlock(n int) error {
	return errNotImplemented
}

// Seal stops the leveler from accepting writes and new blocks.
func (l *WearLeveler) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the leveler has been sealed.
func (l *WearLeveler) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (l *WearLeveler) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every block.
func (l *WearLeveler) Audit() []Block {
	return nil
}

// wearSnapshot is the serialized form written by Snapshot.
type wearSnapshot struct {
	Config WearConfig
	Seq    uint64
	Gen    uint64
	Blocks []Block
	Pages  []Page
	Stats  WearStats
	Sealed bool
}

// marshalWearSnapshot encodes a snapshot.
func marshalWearSnapshot(snap wearSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validWearConfig reports whether the bounds are usable.
func validWearConfig(cfg WearConfig) bool {
	return cfg.MaxBlocks > 0 && cfg.PagesPerBlock > 0 && cfg.MaxWear > 0
}
