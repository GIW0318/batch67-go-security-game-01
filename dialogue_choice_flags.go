package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the dialogue ledger.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrDialogueExists   = errors.New("dialogue already exists")
	ErrDialogueNotFound = errors.New("dialogue not found")
	ErrNodeExists       = errors.New("node already exists")
	ErrNodeNotFound     = errors.New("node not found")
	ErrChoiceExists     = errors.New("choice already exists")
	ErrChoiceNotFound   = errors.New("choice not found")
	ErrChoiceTaken      = errors.New("choice already taken")
	ErrVisitActive      = errors.New("dialogue visit already active")
	ErrVisitNotFound    = errors.New("dialogue visit not found")
	ErrFlagLocked       = errors.New("required flag is not set")
	ErrDialogueCap      = errors.New("dialogue capacity exhausted")
	ErrNodeCap          = errors.New("node capacity exhausted")
	ErrChoiceCap        = errors.New("choice capacity exhausted")
	ErrFlagCap          = errors.New("flag capacity exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Node kinds kept by the ledger.
const (
	NodeLine   = "line"
	NodeChoice = "choice"
	NodeEnd    = "end"
)

// Visit states kept by the ledger.
const (
	VisitActive = "active"
	VisitEnded  = "ended"
)

// DialogueConfig bounds one dialogue ledger.
type DialogueConfig struct {
	MaxDialogues        int
	MaxNodesPerDialogue int
	MaxChoicesPerNode   int
	MaxFlags            int
}

// Dialogue is one dialogue and its entry node.
type Dialogue struct {
	ID         string
	StartNode  string
	Nodes      int
	Generation uint64
}

// Node is one dialogue node.
type Node struct {
	ID         string
	Dialogue   string
	Kind       string
	Flag       string
	Next       string
	Choices    int
	Generation uint64
}

// Choice is one option attached to a choice node.
type Choice struct {
	NodeID       string
	ChoiceID     string
	Target       string
	RequiredFlag string
	Generation   uint64
}

// Visit is the externally visible state of one player's dialogue visit.
type Visit struct {
	Player     string
	Dialogue   string
	Node       string
	State      string
	Choices    int
	Generation uint64
}

// DialogueStats counts the activity of one ledger.
type DialogueStats struct {
	Dialogues int
	Nodes     int
	Choices   int
	Visits    int
	Active    int
	Ended     int
	Flags     int
	Stepped   int
}

// DialogueLedger tracks dialogue graphs, flags and player visits.
type DialogueLedger struct {
	cfg       DialogueConfig
	mu        sync.Mutex
	seq       uint64
	dialogues map[string]*dialogueEntry
	nodes     map[string]*nodeEntry
	visits    map[string]*visitEntry
	flags     map[string]map[string]bool
	order     []string
	stats     DialogueStats
}

// dialogueEntry is one dialogue and its node identifiers.
type dialogueEntry struct {
	dialogue Dialogue
	nodes    []string
}

// nodeEntry is one node and its choices.
type nodeEntry struct {
	node    Node
	choices map[string]*Choice
	order   []string
}

// visitEntry is one player's progress through one dialogue.
type visitEntry struct {
	visit Visit
	taken map[string]bool
}

// NewDialogueLedger builds an empty ledger with the given bounds.
func NewDialogueLedger(cfg DialogueConfig) *DialogueLedger {
	return &DialogueLedger{
		cfg:       cfg,
		dialogues: make(map[string]*dialogueEntry),
		nodes:     make(map[string]*nodeEntry),
		visits:    make(map[string]*visitEntry),
		flags:     make(map[string]map[string]bool),
	}
}

// Configure replaces the bounds of the ledger.
func (l *DialogueLedger) Configure(cfg DialogueConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *DialogueLedger) Config() DialogueConfig {
	return l.cfg
}

// AddDialogue records one dialogue with its start node.
func (l *DialogueLedger) AddDialogue(dialogueID, startNode string) (Dialogue, error) {
	return Dialogue{}, errNotImplemented
}

// RemoveDialogue removes one dialogue and its nodes.
func (l *DialogueLedger) RemoveDialogue(dialogueID string) error {
	return errNotImplemented
}

// Dialogue returns the public view of one dialogue.
func (l *DialogueLedger) Dialogue(dialogueID string) (Dialogue, bool) {
	return Dialogue{}, false
}

// Dialogues lists dialogue identifiers in insertion order.
func (l *DialogueLedger) Dialogues() []string {
	return nil
}

// AddNode records one node in a dialogue.
func (l *DialogueLedger) AddNode(nodeID, dialogueID, kind, flag, next string) (Node, error) {
	return Node{}, errNotImplemented
}

// Node returns the public view of one node.
func (l *DialogueLedger) Node(nodeID string) (Node, bool) {
	return Node{}, false
}

// Nodes lists the nodes of one dialogue in insertion order.
func (l *DialogueLedger) Nodes(dialogueID string) []string {
	return nil
}

// AddChoice attaches one option to a choice node.
func (l *DialogueLedger) AddChoice(nodeID, choiceID, targetNode, requiredFlag string) (Choice, error) {
	return Choice{}, errNotImplemented
}

// Choice returns one option of one node.
func (l *DialogueLedger) Choice(nodeID, choiceID string) (Choice, bool) {
	return Choice{}, false
}

// Choices lists the options of one node in insertion order.
func (l *DialogueLedger) Choices(nodeID string) []string {
	return nil
}

// Start begins one dialogue for one player.
func (l *DialogueLedger) Start(playerID, dialogueID string) (Visit, error) {
	return Visit{}, errNotImplemented
}

// Choose takes one option and advances the visit to its target node.
func (l *DialogueLedger) Choose(playerID, dialogueID, choiceID string) (Visit, error) {
	return Visit{}, errNotImplemented
}

// Continue advances a line node to its next node.
func (l *DialogueLedger) Continue(playerID, dialogueID string) (Visit, error) {
	return Visit{}, errNotImplemented
}

// End ends one active visit.
func (l *DialogueLedger) End(playerID, dialogueID string) (Visit, error) {
	return Visit{}, errNotImplemented
}

// VisitOf returns one player's visit to one dialogue.
func (l *DialogueLedger) VisitOf(playerID, dialogueID string) (Visit, bool) {
	return Visit{}, false
}

// HasFlag reports whether one player has one story flag.
func (l *DialogueLedger) HasFlag(playerID, flag string) bool {
	return false
}

// Flags lists the story flags of one player.
func (l *DialogueLedger) Flags(playerID string) []string {
	return nil
}

// FlagCount reports the story flags of one player.
func (l *DialogueLedger) FlagCount(playerID string) int {
	return 0
}

// PlayerDialogues lists the dialogues one player has visited.
func (l *DialogueLedger) PlayerDialogues(playerID string) []string {
	return nil
}

// Generation reports the current generation of one dialogue.
func (l *DialogueLedger) Generation(dialogueID string) uint64 {
	return 0
}

// Stats reports the counters of the ledger.
func (l *DialogueLedger) Stats() DialogueStats {
	return DialogueStats{}
}

// Snapshot exports the dialogues, nodes, visits, flags and counters.
func (l *DialogueLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *DialogueLedger) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the ledger and its counters.
func (l *DialogueLedger) Reset() error {
	return errNotImplemented
}

// Usage reports the number of dialogue visits.
func (l *DialogueLedger) Usage() int {
	return 0
}

// Order lists dialogue identifiers in insertion order.
func (l *DialogueLedger) Order() []string {
	return nil
}

// dialogueSnapshot is the serialized form written by Snapshot.
type dialogueSnapshot struct {
	Config    DialogueConfig
	Seq       uint64
	Dialogues []Dialogue
	Nodes     []Node
	Visits    []Visit
	Flags     map[string][]string
	Stats     DialogueStats
}

// marshalDialogueSnapshot encodes a snapshot.
func marshalDialogueSnapshot(snap dialogueSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDialogueConfig reports whether the bounds are usable.
func validDialogueConfig(cfg DialogueConfig) bool {
	return cfg.MaxDialogues > 0 && cfg.MaxNodesPerDialogue > 0 && cfg.MaxChoicesPerNode > 0 && cfg.MaxFlags > 0
}
