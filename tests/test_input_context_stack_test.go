package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-input-context-stack"
)

func testInputConfig() impl.InputConfig {
	return impl.InputConfig{
		MaxDepth:           4,
		MaxContextBindings: 3,
		MaxActions:         8,
		AuditBudget:        4,
	}
}

func newInputStack(t *testing.T, cfg impl.InputConfig) *impl.InputContextStack {
	t.Helper()
	return impl.NewInputContextStack(cfg)
}

func pushContext(t *testing.T, stack *impl.InputContextStack, contextID string, priority int) impl.ContextFrame {
	t.Helper()
	frame, err := stack.Push(contextID, priority)
	if err != nil {
		t.Fatalf("Push(%s, %d): %v", contextID, priority, err)
	}
	return frame
}

func bindAction(t *testing.T, stack *impl.InputContextStack, contextID, action, key string) {
	t.Helper()
	if err := stack.Bind(contextID, action, key); err != nil {
		t.Fatalf("Bind(%s, %s, %s): %v", contextID, action, key, err)
	}
}

func TestNewInputStackStartsEmpty(t *testing.T) {
	cfg := testInputConfig()
	stack := newInputStack(t, cfg)
	if got := stack.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := stack.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh stack", got)
	}
	if got := stack.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh stack", got)
	}
	if got := stack.Depth(); got != 0 {
		t.Fatalf("Depth() = %d, want 0", got)
	}
	if _, ok := stack.Top(); ok {
		t.Fatal("Top reported a context on an empty stack")
	}
	if got := stack.Stack(); len(got) != 0 {
		t.Fatalf("Stack() = %+v, want no frames", got)
	}
	if _, ok := stack.Context("hud"); ok {
		t.Fatal("Context reported a context that was never stacked")
	}
	if got := stack.PushPending(); got != 0 {
		t.Fatalf("PushPending() = %d, want 0", got)
	}
	if _, ok := stack.Binding("hud", "attack"); ok {
		t.Fatal("Binding reported a binding that was never made")
	}
	if got := stack.Bindings("hud"); len(got) != 0 {
		t.Fatalf("Bindings(hud) = %+v, want none", got)
	}
	stats := stack.Stats()
	if stats.Frames != 0 || stats.Bindings != 0 || stats.Pushes != 0 || stats.Rejected != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty stack at generation 1", stats)
	}
	frame := pushContext(t, stack, "hud", 10)
	if frame.ContextID != "hud" || frame.Priority != 10 || frame.Bindings != 0 || frame.Generation != 1 || frame.Revision != 1 {
		t.Fatalf("Push(hud) = %+v, want a fresh frame at revision 1", frame)
	}
	if got := stack.Depth(); got != 1 {
		t.Fatalf("Depth() = %d, want 1", got)
	}
	top, ok := stack.Top()
	if !ok || top.ContextID != "hud" || top.Priority != 10 {
		t.Fatalf("Top() = %+v/%v, want hud at priority 10", top, ok)
	}
	stats = stack.Stats()
	if stats.Frames != 1 || stats.Pushes != 1 || stats.Generation != 2 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one push at generation 2 and revision 1", stats)
	}
}

func TestConfigureInputBoundsAndShrink(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "hud", "pause", "P")
	if got := stack.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after two pushes and one bind", got)
	}
	narrow := impl.InputConfig{
		MaxDepth:           2,
		MaxContextBindings: 1,
		MaxActions:         1,
		AuditBudget:        2,
	}
	if err := stack.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := stack.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := stack.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4 after configuration", got)
	}
	if got := stack.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 because configuration leaves the generation alone", got)
	}
	if got := stack.Depth(); got != 2 {
		t.Fatalf("Depth() = %d, want the two existing contexts preserved", got)
	}
	if _, err := stack.Push("menu", 5); !errors.Is(err, impl.ErrContextLimit) {
		t.Fatalf("Push at the narrowed depth = %v, want ErrContextLimit", err)
	}
	if _, err := stack.BeginPush("menu", 5); !errors.Is(err, impl.ErrContextLimit) {
		t.Fatalf("BeginPush at the narrowed depth = %v, want ErrContextLimit", err)
	}
	if got := stack.Bindings("hud"); len(got) != 1 || got[0].Action != "pause" || got[0].Key != "P" {
		t.Fatalf("Bindings(hud) = %+v, want the preserved pause binding", got)
	}
	if err := stack.Bind("hud", "attack", "K"); !errors.Is(err, impl.ErrActionLimit) {
		t.Fatalf("Bind beyond the narrowed total = %v, want ErrActionLimit", err)
	}
	stats := stack.Stats()
	if stats.Frames != 2 || stats.Bindings != 1 || stats.Rejected != 3 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two frames, one binding and three rejections", stats)
	}
}

func TestConfigureRejectsInvalidInputBounds(t *testing.T) {
	cfg := testInputConfig()
	stack := newInputStack(t, cfg)
	cases := []struct {
		name string
		cfg  impl.InputConfig
	}{
		{"zero depth", impl.InputConfig{MaxDepth: 0, MaxContextBindings: 2, MaxActions: 4, AuditBudget: 2}},
		{"negative bindings", impl.InputConfig{MaxDepth: 2, MaxContextBindings: -1, MaxActions: 4, AuditBudget: 2}},
		{"zero actions", impl.InputConfig{MaxDepth: 2, MaxContextBindings: 2, MaxActions: 0, AuditBudget: 2}},
		{"negative budget", impl.InputConfig{MaxDepth: 2, MaxContextBindings: 2, MaxActions: 4, AuditBudget: -3}},
	}
	for _, testCase := range cases {
		if err := stack.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := stack.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := stack.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := stack.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxDepth = 8
	if err := stack.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := stack.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	if got := stack.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after configuration", got)
	}
}

func TestPushAndPopKeepPriorityOrder(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	hud := pushContext(t, stack, "hud", 10)
	if hud.Revision != 1 || hud.Generation != 1 {
		t.Fatalf("Push(hud) = %+v, want revision 1 and generation 1", hud)
	}
	battle := pushContext(t, stack, "battle", 20)
	if battle.Revision != 2 || battle.Generation != 1 {
		t.Fatalf("Push(battle) = %+v, want revision 2 and generation 1", battle)
	}
	menu := pushContext(t, stack, "menu", 5)
	if menu.Revision != 3 || menu.Generation != 1 {
		t.Fatalf("Push(menu) = %+v, want revision 3 and generation 1", menu)
	}
	frames := stack.Stack()
	if len(frames) != 3 || frames[0].ContextID != "battle" || frames[1].ContextID != "hud" || frames[2].ContextID != "menu" {
		t.Fatalf("Stack() = %+v, want battle, hud, menu", frames)
	}
	if frames[0].Priority != 20 || frames[1].Priority != 10 || frames[2].Priority != 5 {
		t.Fatalf("Stack() priorities = %+v, want 20, 10, 5", frames)
	}
	if got := stack.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after three pushes", got)
	}
	popped, err := stack.Pop("menu")
	if err != nil {
		t.Fatalf("Pop(menu): %v", err)
	}
	if popped.ContextID != "menu" || popped.Priority != 5 || popped.Revision != 4 {
		t.Fatalf("Pop(menu) = %+v, want the menu frame at revision 4", popped)
	}
	if _, err := stack.Pop("hud"); !errors.Is(err, impl.ErrNotTop) {
		t.Fatalf("Pop(hud) while battle is on top = %v, want ErrNotTop", err)
	}
	if got := stack.Revision(); got != 4 {
		t.Fatalf("Revision() after a rejected pop = %d, want 4", got)
	}
	if _, err := stack.Pop("battle"); err != nil {
		t.Fatalf("Pop(battle): %v", err)
	}
	if got := stack.Depth(); got != 1 {
		t.Fatalf("Depth() = %d, want 1", got)
	}
	top, ok := stack.Top()
	if !ok || top.ContextID != "hud" {
		t.Fatalf("Top() = %+v/%v, want hud after the pops", top, ok)
	}
	stats := stack.Stats()
	if stats.Frames != 1 || stats.Pushes != 3 || stats.Pops != 2 || stats.Rejected != 1 || stats.Revision != 5 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want three pushes, two pops and one rejection", stats)
	}
}

func TestBindAndPressRouteThroughTop(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "battle", "attack", "K")
	bindAction(t, stack, "hud", "attack", "J")
	receipt, err := stack.Press("attack")
	if err != nil {
		t.Fatalf("Press(attack): %v", err)
	}
	if receipt.ContextID != "battle" || receipt.Key != "K" || receipt.Depth != 2 || receipt.Masked != 1 {
		t.Fatalf("Press(attack) = %+v, want battle key K with one masked lower binding", receipt)
	}
	if got := stack.Revision(); got != 4 {
		t.Fatalf("Revision() after routing = %d, want 4 because routing changes nothing", got)
	}
	bindAction(t, stack, "hud", "inventory", "I")
	if _, err := stack.Press("inventory"); !errors.Is(err, impl.ErrActionMasked) {
		t.Fatalf("Press(inventory) through the battle top = %v, want ErrActionMasked", err)
	}
	if err := stack.Unbind("hud", "attack"); err != nil {
		t.Fatalf("Unbind(hud, attack): %v", err)
	}
	if _, ok := stack.Binding("hud", "attack"); ok {
		t.Fatal("Binding(hud, attack) reported a binding that was removed")
	}
	if got := stack.Bindings("hud"); len(got) != 1 || got[0].Action != "inventory" || got[0].Key != "I" {
		t.Fatalf("Bindings(hud) = %+v, want inventory only", got)
	}
	if _, err := stack.Pop("battle"); err != nil {
		t.Fatalf("Pop(battle): %v", err)
	}
	receipt, err = stack.Press("inventory")
	if err != nil {
		t.Fatalf("Press(inventory) after the pop: %v", err)
	}
	if receipt.ContextID != "hud" || receipt.Key != "I" || receipt.Depth != 1 || receipt.Masked != 0 {
		t.Fatalf("Press(inventory) after the pop = %+v, want hud key I", receipt)
	}
	if _, err := stack.Pop("hud"); err != nil {
		t.Fatalf("Pop(hud): %v", err)
	}
	if _, err := stack.Press("inventory"); !errors.Is(err, impl.ErrNoContext) {
		t.Fatalf("Press on an empty stack = %v, want ErrNoContext", err)
	}
	stats := stack.Stats()
	if stats.Frames != 0 || stats.Bindings != 0 || stats.Routes != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two routes and two rejections", stats)
	}
}

func TestBeginPushCommitsAtomically(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	ticket, err := stack.BeginPush("hud", 10)
	if err != nil {
		t.Fatalf("BeginPush(hud): %v", err)
	}
	if ticket.ContextID != "hud" || ticket.Priority != 10 || ticket.Position != 0 {
		t.Fatalf("BeginPush(hud) = %+v, want a prepared hud push at position 0", ticket)
	}
	if got := stack.PushPending(); got != 1 {
		t.Fatalf("PushPending() = %d, want 1", got)
	}
	if got := stack.Revision(); got != 0 {
		t.Fatalf("Revision() after preparing = %d, want 0", got)
	}
	committed, err := stack.CommitPush(ticket)
	if err != nil {
		t.Fatalf("CommitPush: %v", err)
	}
	if committed.ContextID != "hud" || committed.Priority != 10 || committed.Revision != 1 || committed.Generation != 1 {
		t.Fatalf("CommitPush = %+v, want a hud frame at revision 1", committed)
	}
	if got := stack.PushPending(); got != 0 {
		t.Fatalf("PushPending() after commit = %d, want 0", got)
	}
	second, err := stack.BeginPush("battle", 20)
	if err != nil {
		t.Fatalf("BeginPush(battle): %v", err)
	}
	if err := stack.AbortPush(second); err != nil {
		t.Fatalf("AbortPush: %v", err)
	}
	if got := stack.PushPending(); got != 0 {
		t.Fatalf("PushPending() after abort = %d, want 0", got)
	}
	if _, err := stack.CommitPush(second); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitPush after abort = %v, want ErrTicketUnknown", err)
	}
	if _, err := stack.CommitPush(ticket); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitPush twice = %v, want ErrTicketUnknown", err)
	}
	frame := pushContext(t, stack, "battle", 20)
	if frame.Revision != 2 || frame.Generation != 1 {
		t.Fatalf("Push(battle) = %+v, want revision 2", frame)
	}
	stats := stack.Stats()
	if stats.Frames != 2 || stats.Pushes != 2 || stats.Rejected != 3 || stats.Revision != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two accepted pushes and three rejections", stats)
	}
}

func TestReprioritizeReordersStack(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	battle := pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "hud", "pause", "P")
	hud, ok := stack.Context("hud")
	if !ok || hud.Generation != 2 {
		t.Fatalf("Context(hud) = %+v/%v, want generation 2 after the bind", hud, ok)
	}
	moved, err := stack.Reprioritize("hud", 30, 2)
	if err != nil {
		t.Fatalf("Reprioritize(hud, 30): %v", err)
	}
	if moved.Priority != 30 || moved.Generation != 3 || moved.Revision != 4 {
		t.Fatalf("Reprioritize(hud, 30) = %+v, want priority 30 at generation 3 and revision 4", moved)
	}
	frames := stack.Stack()
	if len(frames) != 2 || frames[0].ContextID != "hud" || frames[1].ContextID != "battle" {
		t.Fatalf("Stack() = %+v, want hud above battle", frames)
	}
	if got := stack.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the reorder", got)
	}
	if _, err := stack.Reprioritize("hud", 40, 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Reprioritize with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := stack.Reprioritize("hud", 20, 3); !errors.Is(err, impl.ErrPriorityConflict) {
		t.Fatalf("Reprioritize onto battle's priority = %v, want ErrPriorityConflict", err)
	}
	lowered, err := stack.Reprioritize("battle", 15, battle.Generation)
	if err != nil {
		t.Fatalf("Reprioritize(battle, 15): %v", err)
	}
	if lowered.Priority != 15 || lowered.Generation != 2 || lowered.Revision != 5 {
		t.Fatalf("Reprioritize(battle, 15) = %+v, want priority 15 at revision 5", lowered)
	}
	receipt, err := stack.Press("pause")
	if err != nil {
		t.Fatalf("Press(pause): %v", err)
	}
	if receipt.ContextID != "hud" || receipt.Key != "P" {
		t.Fatalf("Press(pause) = %+v, want hud key P", receipt)
	}
	if got := stack.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5 after the reorders", got)
	}
	stats := stack.Stats()
	if stats.Rejected != 2 || stats.Pushes != 2 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two rejections and two pushes", stats)
	}
}

func TestPushRejectsDuplicateAndOverflow(t *testing.T) {
	cfg := testInputConfig()
	cfg.MaxDepth = 3
	stack := newInputStack(t, cfg)
	pushContext(t, stack, "hud", 10)
	if _, err := stack.Push("hud", 10); !errors.Is(err, impl.ErrContextExists) {
		t.Fatalf("duplicate Push = %v, want ErrContextExists", err)
	}
	if _, err := stack.Push("battle", 10); !errors.Is(err, impl.ErrPriorityConflict) {
		t.Fatalf("Push onto an occupied priority = %v, want ErrPriorityConflict", err)
	}
	if _, err := stack.Push("", 20); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Push with an empty context = %v, want ErrInvalidArgument", err)
	}
	if _, err := stack.Push("menu", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Push with a zero priority = %v, want ErrInvalidArgument", err)
	}
	pushContext(t, stack, "battle", 20)
	pushContext(t, stack, "menu", 5)
	if _, err := stack.Push("extra", 1); !errors.Is(err, impl.ErrContextLimit) {
		t.Fatalf("Push at the depth limit = %v, want ErrContextLimit", err)
	}
	if got := stack.Depth(); got != 3 {
		t.Fatalf("Depth() = %d, want 3", got)
	}
	if got := stack.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	stats := stack.Stats()
	if stats.Rejected != 5 || stats.Pushes != 3 || stats.Frames != 3 {
		t.Fatalf("Stats() = %+v, want three pushes and five rejections", stats)
	}
}

func TestBindRejectsDuplicateAndUnknown(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "hud", "attack", "J")
	if err := stack.Bind("hud", "attack", "K"); !errors.Is(err, impl.ErrBindingExists) {
		t.Fatalf("duplicate Bind = %v, want ErrBindingExists", err)
	}
	if err := stack.Bind("ghost", "attack", "K"); !errors.Is(err, impl.ErrContextUnknown) {
		t.Fatalf("Bind on an unknown context = %v, want ErrContextUnknown", err)
	}
	if err := stack.Bind("hud", "", "K"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with an empty action = %v, want ErrInvalidArgument", err)
	}
	if err := stack.Bind("hud", "jump", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Bind with an empty key = %v, want ErrInvalidArgument", err)
	}
	if err := stack.Unbind("hud", "jump"); !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("Unbind of a missing action = %v, want ErrBindingMissing", err)
	}
	if err := stack.Unbind("ghost", "attack"); !errors.Is(err, impl.ErrContextUnknown) {
		t.Fatalf("Unbind on an unknown context = %v, want ErrContextUnknown", err)
	}
	binding, ok := stack.Binding("hud", "attack")
	if !ok || binding.Key != "J" || binding.ContextID != "hud" || binding.Generation != 2 {
		t.Fatalf("Binding(hud, attack) = %+v/%v, want key J at generation 2", binding, ok)
	}
	if err := stack.Unbind("hud", "attack"); err != nil {
		t.Fatalf("Unbind(hud, attack): %v", err)
	}
	if _, ok := stack.Binding("hud", "attack"); ok {
		t.Fatal("Binding(hud, attack) survived its removal")
	}
	hud, _ := stack.Context("hud")
	if hud.Generation != 3 || hud.Bindings != 0 || hud.Revision != 4 {
		t.Fatalf("Context(hud) = %+v, want generation 3, no bindings and revision 4", hud)
	}
	stats := stack.Stats()
	if stats.Bindings != 0 || stats.Rejected != 6 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want six rejections and revision 4", stats)
	}
}

func TestPopRejectsNonTopAndUnknown(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	pushContext(t, stack, "battle", 20)
	if _, err := stack.Pop("hud"); !errors.Is(err, impl.ErrNotTop) {
		t.Fatalf("Pop(hud) below the top = %v, want ErrNotTop", err)
	}
	if _, err := stack.Pop("ghost"); !errors.Is(err, impl.ErrContextUnknown) {
		t.Fatalf("Pop on an unknown context = %v, want ErrContextUnknown", err)
	}
	if _, err := stack.Pop(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pop with an empty context = %v, want ErrInvalidArgument", err)
	}
	popped, err := stack.Pop("battle")
	if err != nil {
		t.Fatalf("Pop(battle): %v", err)
	}
	if popped.ContextID != "battle" || popped.Revision != 3 {
		t.Fatalf("Pop(battle) = %+v, want revision 3", popped)
	}
	if _, err := stack.Pop("hud"); err != nil {
		t.Fatalf("Pop(hud): %v", err)
	}
	if _, err := stack.Pop("hud"); !errors.Is(err, impl.ErrContextUnknown) {
		t.Fatalf("Pop of an already popped context = %v, want ErrContextUnknown", err)
	}
	frame := pushContext(t, stack, "battle", 20)
	if frame.Generation != 1 || frame.Revision != 5 {
		t.Fatalf("Push after the pops = %+v, want a fresh frame at revision 5", frame)
	}
	stats := stack.Stats()
	if stats.Pops != 2 || stats.Pushes != 3 || stats.Rejected != 4 || stats.Revision != 5 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two pops, three pushes and four rejections", stats)
	}
}

func TestBindingLimitAndActionBudget(t *testing.T) {
	cfg := impl.InputConfig{
		MaxDepth:           4,
		MaxContextBindings: 2,
		MaxActions:         4,
		AuditBudget:        2,
	}
	stack := newInputStack(t, cfg)
	pushContext(t, stack, "hud", 10)
	bindAction(t, stack, "hud", "attack", "J")
	bindAction(t, stack, "hud", "jump", "K")
	if err := stack.Bind("hud", "pause", "P"); !errors.Is(err, impl.ErrBindingLimit) {
		t.Fatalf("Bind beyond the per-context limit = %v, want ErrBindingLimit", err)
	}
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "battle", "attack", "L")
	bindAction(t, stack, "battle", "jump", "M")
	pushContext(t, stack, "menu", 5)
	if err := stack.Bind("menu", "attack", "N"); !errors.Is(err, impl.ErrActionLimit) {
		t.Fatalf("Bind beyond the total limit = %v, want ErrActionLimit", err)
	}
	if got := stack.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7", got)
	}
	stats := stack.Stats()
	if stats.Frames != 3 || stats.Bindings != 4 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want three frames, four bindings and two rejections", stats)
	}
	narrow := cfg
	narrow.MaxActions = 2
	if err := stack.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := stack.Revision(); got != 8 {
		t.Fatalf("Revision() = %d, want 8 after configuration", got)
	}
	if got := stack.Stats().Bindings; got != 4 {
		t.Fatalf("Bindings after shrinking the total bound = %d, want the four existing bindings preserved", got)
	}
	if err := stack.Bind("menu", "attack", "N"); !errors.Is(err, impl.ErrActionLimit) {
		t.Fatalf("Bind under the narrowed total = %v, want ErrActionLimit", err)
	}
	if got := stack.Bindings("hud"); len(got) != 2 || got[0].Action != "attack" || got[1].Action != "jump" {
		t.Fatalf("Bindings(hud) = %+v, want attack and jump in ascending order", got)
	}
}

func TestReconcileMatchesFramesAndBindings(t *testing.T) {
	cfg := impl.InputConfig{
		MaxDepth:           4,
		MaxContextBindings: 4,
		MaxActions:         8,
		AuditBudget:        2,
	}
	stack := newInputStack(t, cfg)
	pushContext(t, stack, "hud", 10)
	bindAction(t, stack, "hud", "attack", "J")
	bindAction(t, stack, "hud", "jump", "K")
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "battle", "attack", "L")
	report, err := stack.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if report.Frames != 2 || report.Bindings != 3 || report.Masked != 1 || report.Examined != 2 || report.Mismatched != 0 || report.BudgetLeft != 1 {
		t.Fatalf("Reconcile = %+v, want two frames, three bindings, one masked pair and a two binding pass", report)
	}
	if report.Generation != 3 {
		t.Fatalf("Reconcile generation = %d, want 3", report.Generation)
	}
	again, err := stack.Reconcile()
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if again != report {
		t.Fatalf("second Reconcile = %+v, want the same report %+v", again, report)
	}
	if err := stack.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := stack.Pop("battle"); err != nil {
		t.Fatalf("Pop(battle): %v", err)
	}
	after, err := stack.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile after the pop: %v", err)
	}
	if after.Frames != 1 || after.Bindings != 2 || after.Masked != 0 || after.Examined != 2 || after.BudgetLeft != 0 {
		t.Fatalf("Reconcile after the pop = %+v, want one frame and two bindings", after)
	}
	if after.Generation != 4 {
		t.Fatalf("Reconcile generation after the pop = %d, want 4", after.Generation)
	}
	stats := stack.Stats()
	if stats.Audits != 3 || stats.Frames != 1 || stats.Bindings != 2 {
		t.Fatalf("Stats() = %+v, want three audits", stats)
	}
}

func TestSnapshotRoundTripKeepsStack(t *testing.T) {
	cfg := testInputConfig()
	stack := newInputStack(t, cfg)
	pushContext(t, stack, "hud", 10)
	pushContext(t, stack, "battle", 20)
	bindAction(t, stack, "battle", "attack", "K")
	bindAction(t, stack, "hud", "pause", "P")
	data, err := stack.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewInputContextStack(impl.InputConfig{
		MaxDepth:           2,
		MaxContextBindings: 2,
		MaxActions:         2,
		AuditBudget:        1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Depth(); got != 2 {
		t.Fatalf("Depth() after restore = %d, want 2", got)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	frames := fresh.Stack()
	if len(frames) != 2 || frames[0].ContextID != "battle" || frames[1].ContextID != "hud" {
		t.Fatalf("Stack() after restore = %+v, want battle then hud", frames)
	}
	if frames[0].Generation != 2 || frames[0].Bindings != 1 || frames[0].Revision != 3 {
		t.Fatalf("top frame after restore = %+v, want generation 2, one binding and revision 3", frames[0])
	}
	if frames[1].Generation != 2 || frames[1].Bindings != 1 || frames[1].Revision != 4 {
		t.Fatalf("lower frame after restore = %+v, want generation 2, one binding and revision 4", frames[1])
	}
	binding, ok := fresh.Binding("battle", "attack")
	if !ok || binding.Key != "K" || binding.Generation != 2 {
		t.Fatalf("Binding(battle, attack) after restore = %+v/%v, want key K", binding, ok)
	}
	receipt, err := fresh.Press("attack")
	if err != nil {
		t.Fatalf("Press after restore: %v", err)
	}
	if receipt.ContextID != "battle" || receipt.Key != "K" || receipt.Masked != 0 {
		t.Fatalf("Press after restore = %+v, want battle key K", receipt)
	}
	if _, err := fresh.Pop("battle"); err != nil {
		t.Fatalf("Pop after restore: %v", err)
	}
	receipt, err = fresh.Press("pause")
	if err != nil {
		t.Fatalf("Press(pause) after restore: %v", err)
	}
	if receipt.ContextID != "hud" || receipt.Key != "P" {
		t.Fatalf("Press(pause) after restore = %+v, want hud key P", receipt)
	}
	frame, err := fresh.Push("menu", 5)
	if err != nil {
		t.Fatalf("Push after restore: %v", err)
	}
	if frame.Revision != 6 {
		t.Fatalf("Push after restore = %+v, want revision 6", frame)
	}
	stats := fresh.Stats()
	if stats.Frames != 2 || stats.Bindings != 1 || stats.Pushes != 3 || stats.Pops != 1 || stats.Routes != 2 || stats.Revision != 6 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the later operations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	stack := newInputStack(t, testInputConfig())
	pushContext(t, stack, "hud", 10)
	bindAction(t, stack, "hud", "attack", "J")
	good, err := stack.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-an-input-stack-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := stack.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := stack.Depth(); got != 1 {
			t.Fatalf("Depth() after rejected payload %d = %d, want 1", i, got)
		}
		if got := stack.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := stack.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if binding, ok := stack.Binding("hud", "attack"); !ok || binding.Key != "J" {
			t.Fatalf("Binding after rejected payload %d = %+v/%v, want key J", i, binding, ok)
		}
	}
	frame := pushContext(t, stack, "battle", 20)
	if frame.Revision != 3 || frame.Generation != 1 {
		t.Fatalf("Push after rejected payloads = %+v, want revision 3", frame)
	}
	stats := stack.Stats()
	if stats.Frames != 2 || stats.Bindings != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live stack untouched", stats)
	}
}

func TestParallelContextsPushAndBindIndependently(t *testing.T) {
	cfg := testInputConfig()
	cfg.MaxDepth = 8
	cfg.MaxActions = 12
	stack := newInputStack(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			contextID := fmt.Sprintf("context-%d", index)
			action := fmt.Sprintf("action-%d", index)
			key := fmt.Sprintf("key-%d", index)
			frame, err := stack.Push(contextID, 10+index)
			if err != nil {
				failures <- fmt.Errorf("Push(%s): %w", contextID, err)
				return
			}
			if frame.Priority != 10+index {
				failures <- fmt.Errorf("Push(%s) priority = %d, want %d", contextID, frame.Priority, 10+index)
				return
			}
			if err := stack.Bind(contextID, action, key); err != nil {
				failures <- fmt.Errorf("Bind(%s): %w", contextID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel context: %v", err)
	}
	if got := stack.Depth(); got != 6 {
		t.Fatalf("Depth() = %d, want 6", got)
	}
	for i := 0; i < 6; i++ {
		contextID := fmt.Sprintf("context-%d", i)
		action := fmt.Sprintf("action-%d", i)
		key := fmt.Sprintf("key-%d", i)
		binding, ok := stack.Binding(contextID, action)
		if !ok || binding.Key != key {
			t.Fatalf("Binding(%s, %s) = %+v/%v, want key %s", contextID, action, binding, ok, key)
		}
		if frame, ok := stack.Context(contextID); !ok || frame.Bindings != 1 {
			t.Fatalf("Context(%s) = %+v/%v, want one binding", contextID, frame, ok)
		}
	}
	if got := stack.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six pushes", got)
	}
	if got := stack.Revision(); got != 12 {
		t.Fatalf("Revision() = %d, want 12 after six pushes and six binds", got)
	}
	stats := stack.Stats()
	if stats.Frames != 6 || stats.Bindings != 6 || stats.Pushes != 6 || stats.Rejected != 0 || stats.Revision != 12 {
		t.Fatalf("Stats() = %+v, want six independent contexts", stats)
	}
	for index := 5; index >= 0; index-- {
		contextID := fmt.Sprintf("context-%d", index)
		if _, err := stack.Pop(contextID); err != nil {
			t.Fatalf("Pop(%s): %v", contextID, err)
		}
	}
	if got := stack.Depth(); got != 0 {
		t.Fatalf("Depth() after the pops = %d, want 0", got)
	}
	stats = stack.Stats()
	if stats.Frames != 0 || stats.Bindings != 0 || stats.Pops != 6 {
		t.Fatalf("Stats() after the pops = %+v, want six pops", stats)
	}
}
