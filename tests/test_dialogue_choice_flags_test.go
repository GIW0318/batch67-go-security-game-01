package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-dialogue-choice-flags"
)

func testDialogueConfig() impl.DialogueConfig {
	return impl.DialogueConfig{
		MaxDialogues:        6,
		MaxNodesPerDialogue: 6,
		MaxChoicesPerNode:   3,
		MaxFlags:            10,
	}
}

func newTestLedger(t *testing.T, cfg impl.DialogueConfig) *impl.DialogueLedger {
	t.Helper()
	return impl.NewDialogueLedger(cfg)
}

func addDialogue(t *testing.T, l *impl.DialogueLedger, id, start string) impl.Dialogue {
	t.Helper()
	dialogue, err := l.AddDialogue(id, start)
	if err != nil {
		t.Fatalf("AddDialogue(%q) failed: %v", id, err)
	}
	return dialogue
}

func addNode(t *testing.T, l *impl.DialogueLedger, id, dialogue, kind, flag, next string) impl.Node {
	t.Helper()
	node, err := l.AddNode(id, dialogue, kind, flag, next)
	if err != nil {
		t.Fatalf("AddNode(%q) failed: %v", id, err)
	}
	return node
}

func addChoice(t *testing.T, l *impl.DialogueLedger, node, choice, target, required string) impl.Choice {
	t.Helper()
	option, err := l.AddChoice(node, choice, target, required)
	if err != nil {
		t.Fatalf("AddChoice(%q) failed: %v", choice, err)
	}
	return option
}

func TestNewDialogueLedgerStartsEmpty(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	if got := l.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(l.Dialogues()); got != 0 {
		t.Fatalf("len(Dialogues()) = %d, want 0", got)
	}
	dialogue := addDialogue(t, l, "dlg-1", "n1")
	if dialogue.ID != "dlg-1" || dialogue.StartNode != "n1" || dialogue.Nodes != 0 || dialogue.Generation == 0 {
		t.Fatalf("dialogue = %+v, want a dialogue starting at n1", dialogue)
	}
	node := addNode(t, l, "n1", "dlg-1", impl.NodeEnd, "done", "")
	if node.Kind != impl.NodeEnd || node.Flag != "done" || node.Generation == 0 {
		t.Fatalf("node = %+v, want an end node setting the done flag", node)
	}
	if stats := l.Stats(); stats.Dialogues != 1 || stats.Nodes != 1 || stats.Flags != 0 {
		t.Fatalf("stats = %+v, want one dialogue and one node", stats)
	}
}

func TestConfigureReplacesDialogueLimits(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	cfg := impl.DialogueConfig{MaxDialogues: 10, MaxNodesPerDialogue: 10, MaxChoicesPerNode: 5, MaxFlags: 20}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 8; i++ {
		addDialogue(t, l, fmt.Sprintf("dlg-cfg-%d", i), fmt.Sprintf("n-cfg-%d", i))
	}
	if got := len(l.Dialogues()); got != 8 {
		t.Fatalf("len(Dialogues()) = %d, want 8", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	cases := []impl.DialogueConfig{
		{MaxDialogues: 0, MaxNodesPerDialogue: 6, MaxChoicesPerNode: 3, MaxFlags: 10},
		{MaxDialogues: 6, MaxNodesPerDialogue: 0, MaxChoicesPerNode: 3, MaxFlags: 10},
		{MaxDialogues: 6, MaxNodesPerDialogue: 6, MaxChoicesPerNode: 0, MaxFlags: 10},
		{MaxDialogues: 6, MaxNodesPerDialogue: 6, MaxChoicesPerNode: 3, MaxFlags: 0},
	}
	for i, cfg := range cases {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := l.Config(); got != testDialogueConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddGraphRecordsNodesAndChoices(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeLine, "intro", "n2")
	addNode(t, l, "n2", "dlg-a", impl.NodeChoice, "hub", "")
	addChoice(t, l, "n2", "c1", "n3", "")
	addNode(t, l, "n3", "dlg-a", impl.NodeEnd, "done", "")
	dialogue, ok := l.Dialogue("dlg-a")
	if !ok || dialogue.Nodes != 3 || dialogue.StartNode != "n1" {
		t.Fatalf("dialogue = %+v/%v, want three nodes starting at n1", dialogue, ok)
	}
	if nodes := l.Nodes("dlg-a"); len(nodes) != 3 || nodes[1] != "n2" {
		t.Fatalf("Nodes() = %v, want [n1 n2 n3]", nodes)
	}
	node, ok := l.Node("n1")
	if !ok || node.Kind != impl.NodeLine || node.Flag != "intro" || node.Next != "n2" {
		t.Fatalf("node = %+v/%v, want the intro line pointing at n2", node, ok)
	}
	option, ok := l.Choice("n2", "c1")
	if !ok || option.Target != "n3" || option.RequiredFlag != "" {
		t.Fatalf("choice = %+v/%v, want the option leading to n3", option, ok)
	}
	if choices := l.Choices("n2"); len(choices) != 1 || choices[0] != "c1" {
		t.Fatalf("Choices() = %v, want [c1]", choices)
	}
}

func TestStartSetsEntryFlagAndVisit(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeLine, "intro", "n2")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "done", "")
	visit, err := l.Start("alice", "dlg-a")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if visit.Player != "alice" || visit.Dialogue != "dlg-a" || visit.Node != "n1" || visit.State != impl.VisitActive || visit.Generation == 0 {
		t.Fatalf("visit = %+v, want an active visit at n1", visit)
	}
	if !l.HasFlag("alice", "intro") {
		t.Fatalf("HasFlag(intro) = false, want true")
	}
	if got := l.FlagCount("alice"); got != 1 {
		t.Fatalf("FlagCount() = %d, want 1", got)
	}
	if dialogues := l.PlayerDialogues("alice"); len(dialogues) != 1 || dialogues[0] != "dlg-a" {
		t.Fatalf("PlayerDialogues() = %v, want [dlg-a]", dialogues)
	}
	if stats := l.Stats(); stats.Visits != 1 || stats.Active != 1 || stats.Flags != 1 {
		t.Fatalf("stats = %+v, want one active visit setting one flag", stats)
	}
}

func TestChooseAdvancesAndSetsFlag(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeChoice, "hub", "")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "done", "")
	addChoice(t, l, "n1", "c1", "n2", "")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	visit, err := l.Choose("alice", "dlg-a", "c1")
	if err != nil {
		t.Fatalf("Choose failed: %v", err)
	}
	if visit.Node != "n2" || visit.Choices != 1 || visit.State != impl.VisitActive {
		t.Fatalf("visit = %+v, want n2 with one recorded choice", visit)
	}
	if !l.HasFlag("alice", "done") {
		t.Fatalf("HasFlag(done) = false, want the target flag")
	}
	if got := l.FlagCount("alice"); got != 2 {
		t.Fatalf("FlagCount() = %d, want 2", got)
	}
	if stats := l.Stats(); stats.Stepped != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one step", stats)
	}
}

func TestContinueAndEndVisit(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeLine, "intro", "n2")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "done", "")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	visit, err := l.Continue("alice", "dlg-a")
	if err != nil {
		t.Fatalf("Continue failed: %v", err)
	}
	if visit.Node != "n2" || !l.HasFlag("alice", "done") {
		t.Fatalf("visit = %+v, want n2 and the done flag", visit)
	}
	if _, err := l.Continue("alice", "dlg-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("continue on end error = %v, want ErrInvalidArgument", err)
	}
	ended, err := l.End("alice", "dlg-a")
	if err != nil {
		t.Fatalf("End failed: %v", err)
	}
	if ended.State != impl.VisitEnded {
		t.Fatalf("visit = %+v, want the ended state", ended)
	}
	if stats := l.Stats(); stats.Ended != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one ended visit", stats)
	}
}

func TestAddGraphRejectsDuplicateIdentity(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	if _, err := l.AddDialogue("dlg-a", "n2"); !errors.Is(err, impl.ErrDialogueExists) {
		t.Fatalf("duplicate dialogue error = %v, want ErrDialogueExists", err)
	}
	addNode(t, l, "n1", "dlg-a", impl.NodeChoice, "", "")
	if _, err := l.AddNode("n1", "dlg-a", impl.NodeEnd, "", ""); !errors.Is(err, impl.ErrNodeExists) {
		t.Fatalf("duplicate node error = %v, want ErrNodeExists", err)
	}
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "", "")
	addChoice(t, l, "n1", "c1", "n2", "")
	if _, err := l.AddChoice("n1", "c1", "n2", ""); !errors.Is(err, impl.ErrChoiceExists) {
		t.Fatalf("duplicate choice error = %v, want ErrChoiceExists", err)
	}
}

func TestChooseRejectsLockedChoice(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeChoice, "hub", "")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "done", "")
	addChoice(t, l, "n1", "c1", "n2", "key")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Choose("alice", "dlg-a", "c1"); !errors.Is(err, impl.ErrFlagLocked) {
		t.Fatalf("locked choice error = %v, want ErrFlagLocked", err)
	}
	visit, ok := l.VisitOf("alice", "dlg-a")
	if !ok || visit.Node != "n1" || visit.Choices != 0 {
		t.Fatalf("visit = %+v/%v, want the visit still at n1", visit, ok)
	}
	if l.HasFlag("alice", "done") {
		t.Fatalf("done flag set by a rejected choice")
	}
}

func TestChooseRejectsWrongNode(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeLine, "", "n2")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "", "")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Choose("alice", "dlg-a", "missing"); !errors.Is(err, impl.ErrChoiceNotFound) {
		t.Fatalf("choice on line node error = %v, want ErrChoiceNotFound", err)
	}
	if _, err := l.Choose("bob", "dlg-a", "missing"); !errors.Is(err, impl.ErrVisitNotFound) {
		t.Fatalf("choose without visit error = %v, want ErrVisitNotFound", err)
	}
	if _, err := l.Continue("alice", "dlg-b"); !errors.Is(err, impl.ErrVisitNotFound) {
		t.Fatalf("continue unknown dialogue error = %v, want ErrVisitNotFound", err)
	}
}

func TestDialogueCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testDialogueConfig()
	cfg.MaxDialogues = 1
	l := newTestLedger(t, cfg)
	addDialogue(t, l, "dlg-a", "n1")
	if _, err := l.AddDialogue("dlg-b", "n2"); !errors.Is(err, impl.ErrDialogueCap) {
		t.Fatalf("dialogue over capacity error = %v, want ErrDialogueCap", err)
	}
	if err := l.RemoveDialogue("dlg-a"); err != nil {
		t.Fatalf("RemoveDialogue failed: %v", err)
	}
	addDialogue(t, l, "dlg-b", "n2")
	if got := len(l.Dialogues()); got != 1 {
		t.Fatalf("len(Dialogues()) = %d, want 1", got)
	}
}

func TestChoiceCapEnforced(t *testing.T) {
	cfg := testDialogueConfig()
	cfg.MaxChoicesPerNode = 1
	l := newTestLedger(t, cfg)
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeChoice, "", "")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "", "")
	addNode(t, l, "n3", "dlg-a", impl.NodeEnd, "", "")
	addChoice(t, l, "n1", "c1", "n2", "")
	if _, err := l.AddChoice("n1", "c2", "n3", ""); !errors.Is(err, impl.ErrChoiceCap) {
		t.Fatalf("choice over capacity error = %v, want ErrChoiceCap", err)
	}
	if got := len(l.Choices("n1")); got != 1 {
		t.Fatalf("len(Choices()) = %d, want 1", got)
	}
}

func TestSnapshotRestoresVisitAndFlags(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeChoice, "hub", "")
	addNode(t, l, "n2", "dlg-a", impl.NodeEnd, "done", "")
	addChoice(t, l, "n1", "c1", "n2", "")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := l.Choose("alice", "dlg-a", "c1"); err != nil {
		t.Fatalf("Choose failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDialogueLedger(testDialogueConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !restored.HasFlag("alice", "hub") || !restored.HasFlag("alice", "done") {
		t.Fatalf("restored flags are incomplete")
	}
	visit, ok := restored.VisitOf("alice", "dlg-a")
	if !ok || visit.Node != "n2" || visit.Choices != 1 || visit.State != impl.VisitActive {
		t.Fatalf("restored visit = %+v/%v, want the active visit at n2", visit, ok)
	}
	if _, err := restored.End("alice", "dlg-a"); err != nil {
		t.Fatalf("End after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestLedger(t, testDialogueConfig())
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeEnd, "done", "")
	if _, err := l.Start("alice", "dlg-a"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-dialogue")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if !l.HasFlag("alice", "done") {
		t.Fatalf("flag lost after rejected restore")
	}
}

func TestConcurrentStartDifferentPlayers(t *testing.T) {
	cfg := testDialogueConfig()
	cfg.MaxFlags = 20
	l := newTestLedger(t, cfg)
	addDialogue(t, l, "dlg-a", "n1")
	addNode(t, l, "n1", "dlg-a", impl.NodeEnd, "done", "")
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Start(fmt.Sprintf("player-%02d", i), "dlg-a")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("start %d failed: %v", i, err)
		}
	}
	if got := l.Stats().Active; got != workers {
		t.Fatalf("Stats().Active = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		player := fmt.Sprintf("player-%02d", i)
		if !l.HasFlag(player, "done") {
			t.Fatalf("player %d missing the entry flag", i)
		}
	}
}
