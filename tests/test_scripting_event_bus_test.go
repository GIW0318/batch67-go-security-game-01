package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-scripting-event-bus"
)

func testBusConfig() impl.BusConfig {
	return impl.BusConfig{
		MaxScripts:       8,
		MaxSubscriptions: 8,
		MaxEvents:        8,
		SealBudget:       4,
	}
}

func newBus(t *testing.T, cfg impl.BusConfig) *impl.ScriptEventBus {
	t.Helper()
	return impl.NewScriptEventBus(cfg)
}

func loadScript(t *testing.T, bus *impl.ScriptEventBus, scriptID string) impl.Script {
	t.Helper()
	script, err := bus.LoadScript(scriptID)
	if err != nil {
		t.Fatalf("LoadScript(%s): %v", scriptID, err)
	}
	return script
}

func subscribe(t *testing.T, bus *impl.ScriptEventBus, scriptID, eventType string) impl.Subscription {
	t.Helper()
	subscription, err := bus.Subscribe(scriptID, eventType)
	if err != nil {
		t.Fatalf("Subscribe(%s, %s): %v", scriptID, eventType, err)
	}
	return subscription
}

func publishEvent(t *testing.T, bus *impl.ScriptEventBus, eventType, payload string) impl.EventRecord {
	t.Helper()
	event, err := bus.Publish(eventType, payload)
	if err != nil {
		t.Fatalf("Publish(%s, %s): %v", eventType, payload, err)
	}
	return event
}

func TestNewBusStartsEmpty(t *testing.T) {
	cfg := testBusConfig()
	bus := newBus(t, cfg)
	if got := bus.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := bus.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh bus", got)
	}
	if got := bus.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh bus", got)
	}
	if got := bus.SealPending(); got != 0 {
		t.Fatalf("SealPending() = %d, want 0", got)
	}
	if got := bus.Scripts(); len(got) != 0 {
		t.Fatalf("Scripts() = %+v, want no scripts", got)
	}
	if got := bus.Events(); len(got) != 0 {
		t.Fatalf("Events() = %+v, want no events", got)
	}
	if got := bus.Subscriptions("script-a"); len(got) != 0 {
		t.Fatalf("Subscriptions(script-a) = %+v, want no subscriptions", got)
	}
	if got := bus.Subscribers("tick"); len(got) != 0 {
		t.Fatalf("Subscribers(tick) = %+v, want no subscribers", got)
	}
	if got := bus.Cursor("script-a"); got != 0 {
		t.Fatalf("Cursor(script-a) = %d, want 0", got)
	}
	if got := bus.Pending("script-a", "tick"); got != 0 {
		t.Fatalf("Pending(script-a, tick) = %d, want 0", got)
	}
	if _, ok := bus.Script("script-a"); ok {
		t.Fatal("Script reported a script that was never loaded")
	}
	if _, ok := bus.ReadCursor("script-a"); ok {
		t.Fatal("ReadCursor reported a script that was never loaded")
	}
	if _, ok := bus.Event(1); ok {
		t.Fatal("Event reported an event that was never published")
	}
	stats := bus.Stats()
	if stats.Scripts != 0 || stats.Events != 0 || stats.Publishes != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty bus at generation 1", stats)
	}
	script := loadScript(t, bus, "script-a")
	if script.ScriptID != "script-a" || script.Generation != 1 || !script.Loaded || script.Cursor != 0 || script.Revision != 1 {
		t.Fatalf("LoadScript = %+v, want a fresh loaded script at revision 1", script)
	}
	if got := bus.Revision(); got != 1 {
		t.Fatalf("Revision() after LoadScript = %d, want 1", got)
	}
	stored, ok := bus.Script("script-a")
	if !ok || !stored.Loaded || stored.Generation != 1 || len(stored.Subscriptions) != 0 {
		t.Fatalf("Script(script-a) = %+v/%v, want the loaded script", stored, ok)
	}
	stats = bus.Stats()
	if stats.Scripts != 1 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one loaded script", stats)
	}
}

func TestConfigureAppliesBoundsAndKeepsScripts(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "tick")
	wider := impl.BusConfig{MaxScripts: 16, MaxSubscriptions: 16, MaxEvents: 16, SealBudget: 8}
	if err := bus.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := bus.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := bus.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := bus.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := bus.Scripts(); len(got) != 1 || got[0].ScriptID != "script-1" {
		t.Fatalf("Scripts() = %+v, want script-1 preserved", got)
	}
	if got := bus.Subscriptions("script-1"); len(got) != 1 || got[0] != "tick" {
		t.Fatalf("Subscriptions(script-1) = %+v, want tick preserved", got)
	}
	narrow := impl.BusConfig{MaxScripts: 1, MaxSubscriptions: 1, MaxEvents: 1, SealBudget: 2}
	if err := bus.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := bus.Scripts(); len(got) != 1 {
		t.Fatalf("Scripts() after shrinking = %+v, want the loaded script kept", got)
	}
	if _, err := bus.LoadScript("script-2"); !errors.Is(err, impl.ErrScriptLimit) {
		t.Fatalf("LoadScript beyond the narrowed bound = %v, want ErrScriptLimit", err)
	}
	stats := bus.Stats()
	if stats.Scripts != 1 || stats.Rejected != 1 || stats.Generation != 3 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want one script and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBusConfig()
	bus := newBus(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BusConfig
	}{
		{"zero scripts", impl.BusConfig{MaxScripts: 0, MaxSubscriptions: 4, MaxEvents: 4, SealBudget: 2}},
		{"negative subscriptions", impl.BusConfig{MaxScripts: 4, MaxSubscriptions: -1, MaxEvents: 4, SealBudget: 2}},
		{"zero events", impl.BusConfig{MaxScripts: 4, MaxSubscriptions: 4, MaxEvents: 0, SealBudget: 2}},
		{"zero seal budget", impl.BusConfig{MaxScripts: 4, MaxSubscriptions: 4, MaxEvents: 4, SealBudget: 0}},
	}
	for _, testCase := range cases {
		if err := bus.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := bus.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := bus.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := bus.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.SealBudget = 8
	if err := bus.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := bus.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	stats := bus.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want four rejected configurations", stats.Rejected)
	}
}

func TestLoadSubscribeAndPublish(t *testing.T) {
	bus := newBus(t, testBusConfig())
	script := loadScript(t, bus, "script-1")
	if script.Generation != 1 || !script.Loaded {
		t.Fatalf("LoadScript = %+v, want a loaded script at generation 1", script)
	}
	first := subscribe(t, bus, "script-1", "hit")
	second := subscribe(t, bus, "script-1", "move")
	if first.ScriptID != "script-1" || first.EventType != "hit" || first.Generation != 1 {
		t.Fatalf("Subscribe = %+v, want hit at generation 1", first)
	}
	if second.EventType != "move" {
		t.Fatalf("Subscribe second = %+v, want move", second)
	}
	if _, err := bus.Subscribe("script-1", "hit"); !errors.Is(err, impl.ErrSubscriptionExists) {
		t.Fatalf("duplicate Subscribe = %v, want ErrSubscriptionExists", err)
	}
	if _, err := bus.Subscribe("", "hit"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty script = %v, want ErrInvalidArgument", err)
	}
	if _, err := bus.Subscribe("script-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty event type = %v, want ErrInvalidArgument", err)
	}
	if _, err := bus.Subscribe("script-x", "hit"); !errors.Is(err, impl.ErrScriptUnknown) {
		t.Fatalf("Subscribe on an unknown script = %v, want ErrScriptUnknown", err)
	}
	one := publishEvent(t, bus, "hit", "alpha")
	two := publishEvent(t, bus, "move", "beta")
	if one.Seq != 1 || one.EventType != "hit" || one.Payload != "alpha" || one.Sealed || one.Revision != 4 {
		t.Fatalf("Publish = %+v, want sequence 1 at revision 4", one)
	}
	if two.Seq != 2 || two.Revision != 5 {
		t.Fatalf("Publish second = %+v, want sequence 2 at revision 5", two)
	}
	if _, err := bus.Publish("", "gamma"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Publish with an empty event type = %v, want ErrInvalidArgument", err)
	}
	stored, ok := bus.Event(1)
	if !ok || stored.Payload != "alpha" {
		t.Fatalf("Event(1) = %+v/%v, want the first event", stored, ok)
	}
	if _, ok := bus.Event(3); ok {
		t.Fatal("Event(3) reported an event that was never published")
	}
	if got := bus.Events(); len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("Events() = %+v, want two ascending events", got)
	}
	if got := bus.Pending("script-1", "hit"); got != 1 {
		t.Fatalf("Pending(script-1, hit) = %d, want 1", got)
	}
	if got := bus.Pending("script-1", "move"); got != 1 {
		t.Fatalf("Pending(script-1, move) = %d, want 1", got)
	}
	if got := bus.Pending("script-1", "idle"); got != 0 {
		t.Fatalf("Pending(script-1, idle) = %d, want 0", got)
	}
	if got := bus.Subscribers("hit"); len(got) != 1 || got[0] != "script-1" {
		t.Fatalf("Subscribers(hit) = %+v, want script-1", got)
	}
	if got := bus.Subscribers("idle"); len(got) != 0 {
		t.Fatalf("Subscribers(idle) = %+v, want no subscribers", got)
	}
	stats := bus.Stats()
	if stats.Scripts != 1 || stats.Subscriptions != 2 || stats.Events != 2 || stats.Publishes != 2 || stats.Rejected != 5 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want one script, two events and five rejections", stats)
	}
}

func TestConsumeAdvancesCursor(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	publishEvent(t, bus, "hit", "alpha")
	publishEvent(t, bus, "hit", "beta")
	first, err := bus.Consume("script-1", "hit")
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if first.EventSeq != 1 || first.Payload != "alpha" || first.Cursor != 1 || first.ScriptGeneration != 1 || first.Revision != 5 {
		t.Fatalf("Consume = %+v, want sequence 1 at cursor 1", first)
	}
	view, ok := bus.ReadCursor("script-1")
	if !ok || view.Cursor != 1 || view.Delivered != 1 || view.Generation != 1 || view.Revision != 5 {
		t.Fatalf("ReadCursor = %+v/%v, want cursor 1 after one delivery", view, ok)
	}
	second, err := bus.Consume("script-1", "hit")
	if err != nil {
		t.Fatalf("Consume second: %v", err)
	}
	if second.EventSeq != 2 || second.Cursor != 2 || second.Revision != 6 {
		t.Fatalf("Consume second = %+v, want sequence 2 at cursor 2", second)
	}
	if _, err := bus.Consume("script-1", "hit"); !errors.Is(err, impl.ErrNoEvent) {
		t.Fatalf("Consume with no event left = %v, want ErrNoEvent", err)
	}
	if got := bus.Cursor("script-1"); got != 2 {
		t.Fatalf("Cursor(script-1) = %d, want 2", got)
	}
	if _, err := bus.AdvanceCursor("script-1", 2); err != nil {
		t.Fatalf("AdvanceCursor to the current position: %v", err)
	}
	if got := bus.Revision(); got != 6 {
		t.Fatalf("Revision() after a no-op advance = %d, want 6", got)
	}
	if _, err := bus.AdvanceCursor("script-1", 1); !errors.Is(err, impl.ErrCursorBack) {
		t.Fatalf("AdvanceCursor backwards = %v, want ErrCursorBack", err)
	}
	if _, err := bus.AdvanceCursor("script-1", 3); !errors.Is(err, impl.ErrCursorAhead) {
		t.Fatalf("AdvanceCursor past the tail = %v, want ErrCursorAhead", err)
	}
	stats := bus.Stats()
	if stats.Deliveries != 2 || stats.Rejected != 3 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two deliveries and three rejections", stats)
	}
}

func TestTwoPhaseConsumeCommitsAtomically(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	publishEvent(t, bus, "hit", "alpha")
	ticket, err := bus.BeginConsume("script-1", "hit")
	if err != nil {
		t.Fatalf("BeginConsume: %v", err)
	}
	if ticket.EventSeq != 1 || ticket.ScriptGeneration != 1 || ticket.SealSeq != 0 || ticket.Revision != 3 {
		t.Fatalf("BeginConsume = %+v, want sequence 1 at generation 1 and revision 3", ticket)
	}
	if got := bus.Cursor("script-1"); got != 0 {
		t.Fatalf("Cursor() after staging = %d, want 0", got)
	}
	if got := bus.Revision(); got != 3 {
		t.Fatalf("Revision() after staging = %d, want 3", got)
	}
	first, err := bus.CommitConsume(ticket)
	if err != nil {
		t.Fatalf("CommitConsume: %v", err)
	}
	if first.EventSeq != 1 || first.Cursor != 1 || first.Revision != 4 {
		t.Fatalf("CommitConsume = %+v, want sequence 1 at cursor 1", first)
	}
	if err := bus.AbortConsume(ticket); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("AbortConsume after commit = %v, want ErrTicketUsed", err)
	}
	if _, err := bus.BeginConsume("script-x", "hit"); !errors.Is(err, impl.ErrScriptUnknown) {
		t.Fatalf("BeginConsume on an unknown script = %v, want ErrScriptUnknown", err)
	}
	if _, err := bus.BeginConsume("script-1", "hit"); !errors.Is(err, impl.ErrNoEvent) {
		t.Fatalf("BeginConsume with no event left = %v, want ErrNoEvent", err)
	}
	publishEvent(t, bus, "hit", "beta")
	second, err := bus.BeginConsume("script-1", "hit")
	if err != nil {
		t.Fatalf("BeginConsume second: %v", err)
	}
	if err := bus.AbortConsume(second); err != nil {
		t.Fatalf("AbortConsume: %v", err)
	}
	if _, err := bus.CommitConsume(second); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("CommitConsume after abort = %v, want ErrTicketUsed", err)
	}
	third, err := bus.BeginConsume("script-1", "hit")
	if err != nil {
		t.Fatalf("BeginConsume third: %v", err)
	}
	last, err := bus.CommitConsume(third)
	if err != nil {
		t.Fatalf("CommitConsume third: %v", err)
	}
	if last.EventSeq != 2 || last.Cursor != 2 || last.Revision != 6 {
		t.Fatalf("CommitConsume third = %+v, want sequence 2 at cursor 2", last)
	}
	stats := bus.Stats()
	if stats.Deliveries != 2 || stats.Rejected != 4 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want two deliveries and four rejections", stats)
	}
}

func TestAdvanceCursorRespectsSealBarrier(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	for i := 0; i < 4; i++ {
		publishEvent(t, bus, "hit", fmt.Sprintf("event-%d", i))
	}
	report, err := bus.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if report.Examined != 2 || report.Sealed != 2 || report.Remaining != 2 || report.BudgetLeft != 2 || report.SealSeq != 2 || report.Revision != 7 {
		t.Fatalf("Seal = %+v, want the first two events sealed", report)
	}
	if _, err := bus.AdvanceCursor("script-1", 2); err != nil {
		t.Fatalf("AdvanceCursor to the sealed point: %v", err)
	}
	if _, err := bus.AdvanceCursor("script-1", 3); err != nil {
		t.Fatalf("AdvanceCursor past the sealed point: %v", err)
	}
	if _, err := bus.AdvanceCursor("script-1", 1); !errors.Is(err, impl.ErrCursorBack) {
		t.Fatalf("AdvanceCursor backwards = %v, want ErrCursorBack", err)
	}
	if _, err := bus.AdvanceCursor("script-1", 5); !errors.Is(err, impl.ErrCursorAhead) {
		t.Fatalf("AdvanceCursor past the tail = %v, want ErrCursorAhead", err)
	}
	second, err := bus.Seal()
	if err != nil {
		t.Fatalf("Seal second: %v", err)
	}
	if second.Examined != 2 || second.Sealed != 2 || second.Remaining != 0 || second.BudgetLeft != 2 || second.SealSeq != 4 || second.Revision != 10 {
		t.Fatalf("Seal second = %+v, want the last two events sealed", second)
	}
	if _, err := bus.AdvanceCursor("script-1", 4); err != nil {
		t.Fatalf("AdvanceCursor after the second seal: %v", err)
	}
	stats := bus.Stats()
	if stats.Seals != 2 || stats.Sealed != 4 || stats.Rejected != 2 || stats.Revision != 11 {
		t.Fatalf("Stats() = %+v, want two seal passes and four sealed events", stats)
	}
}

func TestConsumeRejectsUnloadedAndUnsubscribed(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	publishEvent(t, bus, "hit", "alpha")
	if _, err := bus.Consume("", "hit"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Consume with an empty script = %v, want ErrInvalidArgument", err)
	}
	if _, err := bus.Consume("script-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Consume with an empty event type = %v, want ErrInvalidArgument", err)
	}
	if _, err := bus.Consume("script-x", "hit"); !errors.Is(err, impl.ErrScriptUnknown) {
		t.Fatalf("Consume on an unknown script = %v, want ErrScriptUnknown", err)
	}
	if err := bus.Unsubscribe("script-1", "move"); !errors.Is(err, impl.ErrSubscriptionUnknown) {
		t.Fatalf("Unsubscribe of an absent type = %v, want ErrSubscriptionUnknown", err)
	}
	if _, err := bus.Consume("script-1", "move"); !errors.Is(err, impl.ErrSubscriptionUnknown) {
		t.Fatalf("Consume of an unsubscribed type = %v, want ErrSubscriptionUnknown", err)
	}
	if _, err := bus.UnloadScript("script-1"); err != nil {
		t.Fatalf("UnloadScript: %v", err)
	}
	if _, err := bus.Consume("script-1", "hit"); !errors.Is(err, impl.ErrScriptUnloaded) {
		t.Fatalf("Consume on an unloaded script = %v, want ErrScriptUnloaded", err)
	}
	reloaded := loadScript(t, bus, "script-1")
	if !reloaded.Loaded || reloaded.Generation != 2 || reloaded.Cursor != 0 {
		t.Fatalf("LoadScript after unload = %+v, want a fresh generation and the old cursor", reloaded)
	}
	if got := bus.Subscriptions("script-1"); len(got) != 1 || got[0] != "hit" {
		t.Fatalf("Subscriptions(script-1) = %+v, want hit kept across unload", got)
	}
	delivery, err := bus.Consume("script-1", "hit")
	if err != nil {
		t.Fatalf("Consume after reload: %v", err)
	}
	if delivery.EventSeq != 1 || delivery.ScriptGeneration != 2 || delivery.Revision != 6 {
		t.Fatalf("Consume after reload = %+v, want sequence 1 on generation 2", delivery)
	}
	stats := bus.Stats()
	if stats.Deliveries != 1 || stats.Rejected != 6 || stats.Revision != 6 {
		t.Fatalf("Stats() = %+v, want one delivery and six rejections", stats)
	}
}

func TestSubscribeAndLoadRejectInvalidInput(t *testing.T) {
	cfg := testBusConfig()
	cfg.MaxSubscriptions = 2
	bus := newBus(t, cfg)
	loadScript(t, bus, "script-1")
	if _, err := bus.Publish("", "alpha"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Publish with an empty type = %v, want ErrInvalidArgument", err)
	}
	if _, err := bus.Subscribe("script-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Subscribe with an empty type = %v, want ErrInvalidArgument", err)
	}
	if err := bus.Unsubscribe("script-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Unsubscribe with an empty type = %v, want ErrInvalidArgument", err)
	}
	if err := bus.Unsubscribe("script-1", "tick"); !errors.Is(err, impl.ErrSubscriptionUnknown) {
		t.Fatalf("Unsubscribe of an absent type = %v, want ErrSubscriptionUnknown", err)
	}
	subscribe(t, bus, "script-1", "hit")
	subscribe(t, bus, "script-1", "move")
	if _, err := bus.Subscribe("script-1", "idle"); !errors.Is(err, impl.ErrSubscriptionLimit) {
		t.Fatalf("Subscribe beyond the subscription bound = %v, want ErrSubscriptionLimit", err)
	}
	if _, err := bus.ReloadScript("script-x"); !errors.Is(err, impl.ErrScriptUnknown) {
		t.Fatalf("ReloadScript on an unknown script = %v, want ErrScriptUnknown", err)
	}
	if _, err := bus.UnloadScript("script-x"); !errors.Is(err, impl.ErrScriptUnknown) {
		t.Fatalf("UnloadScript on an unknown script = %v, want ErrScriptUnknown", err)
	}
	if _, err := bus.LoadScript("script-1"); !errors.Is(err, impl.ErrScriptExists) {
		t.Fatalf("LoadScript on a loaded script = %v, want ErrScriptExists", err)
	}
	stats := bus.Stats()
	if stats.Scripts != 1 || stats.Subscriptions != 2 || stats.Rejected != 8 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one script, two subscriptions and eight rejections", stats)
	}
}

func TestScriptAndEventCapacity(t *testing.T) {
	cfg := impl.BusConfig{MaxScripts: 2, MaxSubscriptions: 2, MaxEvents: 3, SealBudget: 2}
	bus := newBus(t, cfg)
	loadScript(t, bus, "script-1")
	loadScript(t, bus, "script-2")
	if _, err := bus.LoadScript("script-3"); !errors.Is(err, impl.ErrScriptLimit) {
		t.Fatalf("LoadScript beyond the script bound = %v, want ErrScriptLimit", err)
	}
	subscribe(t, bus, "script-1", "hit")
	subscribe(t, bus, "script-1", "move")
	if _, err := bus.Subscribe("script-1", "idle"); !errors.Is(err, impl.ErrSubscriptionLimit) {
		t.Fatalf("Subscribe beyond the subscription bound = %v, want ErrSubscriptionLimit", err)
	}
	publishEvent(t, bus, "hit", "one")
	publishEvent(t, bus, "hit", "two")
	publishEvent(t, bus, "hit", "three")
	if _, err := bus.Publish("hit", "four"); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("Publish beyond the event bound = %v, want ErrEventLimit", err)
	}
	if _, err := bus.UnloadScript("script-2"); err != nil {
		t.Fatalf("UnloadScript: %v", err)
	}
	third := loadScript(t, bus, "script-3")
	if !third.Loaded || third.Generation != 1 {
		t.Fatalf("LoadScript after unloading = %+v, want a loaded record", third)
	}
	if got := bus.Scripts(); len(got) != 3 {
		t.Fatalf("Scripts() = %+v, want three records", got)
	}
	stats := bus.Stats()
	if stats.Scripts != 2 || stats.Events != 3 || stats.Rejected != 3 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want two loaded scripts and three events", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := impl.BusConfig{MaxScripts: 4, MaxSubscriptions: 4, MaxEvents: 24, SealBudget: 4}
	bus := newBus(t, cfg)
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	for i := 0; i < 24; i++ {
		publishEvent(t, bus, "hit", fmt.Sprintf("event-%02d", i))
	}
	if got := bus.SealPending(); got != 24 {
		t.Fatalf("SealPending() = %d, want 24", got)
	}
	sealed := 0
	passes := 0
	for bus.SealPending() > 0 && passes < 10 {
		report, err := bus.Seal()
		if err != nil {
			t.Fatalf("Seal pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SealBudget {
			t.Fatalf("Seal pass %d examined %d events, want between 1 and %d", passes, report.Examined, cfg.SealBudget)
		}
		if report.Sealed != report.Examined {
			t.Fatalf("Seal pass %d sealed %d of %d examined", passes, report.Sealed, report.Examined)
		}
		if report.BudgetLeft != cfg.SealBudget-report.Examined {
			t.Fatalf("Seal pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.SealBudget-report.Examined)
		}
		if report.Remaining != bus.SealPending() {
			t.Fatalf("Seal pass %d remaining = %d, want %d", passes, report.Remaining, bus.SealPending())
		}
		if report.SealSeq != uint64(sealed+report.Sealed) {
			t.Fatalf("Seal pass %d seal point = %d, want %d", passes, report.SealSeq, sealed+report.Sealed)
		}
		sealed += report.Sealed
		passes++
	}
	if sealed != 24 || passes != 6 || bus.SealPending() != 0 {
		t.Fatalf("sealed %d events over %d passes with %d pending, want 24 over 6 with none pending", sealed, passes, bus.SealPending())
	}
	if got := bus.Revision(); got != 32 {
		t.Fatalf("Revision() after sealing = %d, want 32", got)
	}
	empty, err := bus.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Examined != 0 || empty.Sealed != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.SealBudget || empty.SealSeq != 24 {
		t.Fatalf("empty Seal = %+v, want no work at seal point 24", empty)
	}
	stats := bus.Stats()
	if stats.Seals != 6 || stats.Sealed != 24 || stats.Events != 24 || stats.Revision != 32 {
		t.Fatalf("Stats() = %+v, want six seal passes over 24 events", stats)
	}
}

func TestSnapshotRoundTripKeepsCursors(t *testing.T) {
	cfg := testBusConfig()
	bus := newBus(t, cfg)
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	publishEvent(t, bus, "hit", "alpha")
	publishEvent(t, bus, "hit", "beta")
	publishEvent(t, bus, "hit", "gamma")
	if _, err := bus.Consume("script-1", "hit"); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if _, err := bus.Consume("script-1", "hit"); err != nil {
		t.Fatalf("Consume second: %v", err)
	}
	if _, err := bus.Seal(); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if got := bus.Revision(); got != 8 {
		t.Fatalf("Revision() before snapshot = %d, want 8", got)
	}
	data, err := bus.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewScriptEventBus(impl.BusConfig{MaxScripts: 1, MaxSubscriptions: 1, MaxEvents: 1, SealBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 8 {
		t.Fatalf("Revision() after restore = %d, want 8", got)
	}
	script, ok := fresh.Script("script-1")
	if !ok || !script.Loaded || script.Generation != 1 || script.Cursor != 2 {
		t.Fatalf("Script(script-1) after restore = %+v/%v, want the loaded cursor", script, ok)
	}
	if got := fresh.Subscriptions("script-1"); len(got) != 1 || got[0] != "hit" {
		t.Fatalf("Subscriptions(script-1) after restore = %+v, want hit", got)
	}
	if got := fresh.Events(); len(got) != 3 {
		t.Fatalf("Events() after restore = %+v, want three events", got)
	}
	if got := fresh.SealPending(); got != 1 {
		t.Fatalf("SealPending() after restore = %d, want the third event", got)
	}
	view, ok := fresh.ReadCursor("script-1")
	if !ok || view.Cursor != 2 || view.Delivered != 2 {
		t.Fatalf("ReadCursor after restore = %+v/%v, want cursor 2", view, ok)
	}
	replay, err := fresh.Replay("script-1")
	if err != nil {
		t.Fatalf("Replay after restore: %v", err)
	}
	if len(replay.Events) != 1 || replay.Events[0].EventSeq != 3 || replay.Events[0].Payload != "gamma" || replay.From != 2 || replay.To != 3 {
		t.Fatalf("Replay after restore = %+v, want the third event only", replay)
	}
	delivery, err := fresh.Consume("script-1", "hit")
	if err != nil {
		t.Fatalf("Consume after restore: %v", err)
	}
	if delivery.EventSeq != 3 || delivery.Cursor != 3 || delivery.Revision != 9 {
		t.Fatalf("Consume after restore = %+v, want sequence 3 at cursor 3", delivery)
	}
	stats := fresh.Stats()
	if stats.Deliveries != 3 || stats.Seals != 1 || stats.Events != 3 || stats.Revision != 9 {
		t.Fatalf("Stats() after restore = %+v, want three deliveries and one seal", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	publishEvent(t, bus, "hit", "alpha")
	good, err := bus.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-script-event-bus-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := bus.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := bus.Scripts(); len(got) != 1 || got[0].ScriptID != "script-1" {
			t.Fatalf("Scripts() after rejected payload %d = %+v, want the live script", i, got)
		}
		if got := bus.Events(); len(got) != 1 || got[0].Payload != "alpha" {
			t.Fatalf("Events() after rejected payload %d = %+v, want the live event", i, got)
		}
		if got := bus.Revision(); got != 3 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 3", i, got)
		}
		if got := bus.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if view, ok := bus.ReadCursor("script-1"); !ok || view.Cursor != 0 {
			t.Fatalf("ReadCursor after rejected payload %d = %+v/%v, want cursor 0", i, view, ok)
		}
	}
	publishEvent(t, bus, "hit", "beta")
	stats := bus.Stats()
	if stats.Rejected != 0 || stats.Events != 2 || stats.Revision != 4 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live bus untouched", stats)
	}
}

func TestReplayReturnsEventsInOrder(t *testing.T) {
	bus := newBus(t, testBusConfig())
	loadScript(t, bus, "script-1")
	subscribe(t, bus, "script-1", "hit")
	for i := 1; i <= 4; i++ {
		publishEvent(t, bus, "hit", fmt.Sprintf("event-%d", i))
	}
	first, err := bus.Consume("script-1", "hit")
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if first.EventSeq != 1 {
		t.Fatalf("Consume = %+v, want sequence 1", first)
	}
	replay, err := bus.Replay("script-1")
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(replay.Events) != 3 || replay.Events[0].EventSeq != 2 || replay.Events[1].EventSeq != 3 || replay.Events[2].EventSeq != 4 {
		t.Fatalf("Replay = %+v, want sequences 2, 3 and 4 in order", replay)
	}
	if replay.From != 1 || replay.To != 4 || replay.Generation != 1 {
		t.Fatalf("Replay report = %+v, want from 1 to 4 at generation 1", replay)
	}
	if got := bus.Cursor("script-1"); got != 1 {
		t.Fatalf("Cursor() after replay = %d, want the cursor unchanged at 1", got)
	}
	if _, err := bus.Consume("script-1", "hit"); err != nil {
		t.Fatalf("Consume second: %v", err)
	}
	second, err := bus.Replay("script-1")
	if err != nil {
		t.Fatalf("Replay second: %v", err)
	}
	if len(second.Events) != 2 || second.Events[0].EventSeq != 3 || second.Events[1].EventSeq != 4 {
		t.Fatalf("Replay second = %+v, want sequences 3 and 4", second)
	}
	if _, err := bus.UnloadScript("script-1"); err != nil {
		t.Fatalf("UnloadScript: %v", err)
	}
	if _, err := bus.Replay("script-1"); !errors.Is(err, impl.ErrScriptUnloaded) {
		t.Fatalf("Replay on an unloaded script = %v, want ErrScriptUnloaded", err)
	}
	stats := bus.Stats()
	if stats.Deliveries != 2 || stats.Rejected != 1 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want two deliveries and one rejection", stats)
	}
}

func TestParallelConsumeSeparateScripts(t *testing.T) {
	cfg := impl.BusConfig{MaxScripts: 8, MaxSubscriptions: 8, MaxEvents: 8, SealBudget: 4}
	bus := newBus(t, cfg)
	for i := 0; i < 6; i++ {
		scriptID := fmt.Sprintf("script-%d", i)
		loadScript(t, bus, scriptID)
		subscribe(t, bus, scriptID, fmt.Sprintf("tick-%d", i))
	}
	for i := 0; i < 6; i++ {
		publishEvent(t, bus, fmt.Sprintf("tick-%d", i), fmt.Sprintf("payload-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			scriptID := fmt.Sprintf("script-%d", index)
			delivery, err := bus.Consume(scriptID, fmt.Sprintf("tick-%d", index))
			if err != nil {
				failures <- fmt.Errorf("Consume(%s): %w", scriptID, err)
				return
			}
			if delivery.EventSeq != uint64(index+1) || delivery.Cursor != uint64(index+1) {
				failures <- fmt.Errorf("Consume(%s) = %+v, want sequence and cursor %d", scriptID, delivery, index+1)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel consume: %v", err)
	}
	if got := bus.Revision(); got != 24 {
		t.Fatalf("Revision() = %d, want 24 after six loads, subscriptions, publishes and deliveries", got)
	}
	for i := 0; i < 6; i++ {
		if got := bus.Cursor(fmt.Sprintf("script-%d", i)); got != uint64(i+1) {
			t.Fatalf("Cursor(script-%d) = %d, want %d", i, got, i+1)
		}
	}
	stats := bus.Stats()
	if stats.Scripts != 6 || stats.Subscriptions != 6 || stats.Events != 6 || stats.Deliveries != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent deliveries", stats)
	}
}
