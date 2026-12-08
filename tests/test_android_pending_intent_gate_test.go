package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-06"
)

var (
	creatorHigh = impl.Identity{App: "com.example.high", UID: 10001, Privileged: true}
	creatorLow  = impl.Identity{App: "com.example.low", UID: 10002}
	receiverA   = impl.Identity{App: "com.example.receiver-a", UID: 20001}
	receiverB   = impl.Identity{App: "com.example.receiver-b", UID: 20002}
	receiverC   = impl.Identity{App: "com.example.receiver-c", UID: 20003}
	baseIntent  = impl.BaseIntent{
		Action:    "android.intent.action.VIEW",
		Component: "com.example.target/.Main",
		Package:   "com.example.target",
		Data:      "https://example.test/base",
		Category:  "base-category",
		Protected: true,
	}
)

func defaultPendingGate() *impl.AndroidPendingIntentGate {
	return impl.NewAndroidPendingIntentGate(impl.PendingConfig{
		MaxUnconsumedPerCreator: 6,
		MaxTriggersPerReceiver:  8,
		MaxFillFields:           2,
		MaxFillDepth:            3,
	})
}

func mustCreate(t *testing.T, g *impl.AndroidPendingIntentGate, id string, creator impl.Identity, base impl.BaseIntent, mutable, oneShot bool, allowed []string) impl.PendingRecord {
	t.Helper()
	record, err := g.CreateRecord(id, creator, base, mutable, oneShot, allowed)
	if err != nil {
		t.Fatalf("CreateRecord(%q) failed: %v", id, err)
	}
	return record
}

func TestCreateRecordValidates(t *testing.T) {
	g := defaultPendingGate()
	if _, err := g.CreateRecord("", creatorHigh, baseIntent, false, false, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty record id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", impl.Identity{}, baseIntent, false, false, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty creator app error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", impl.Identity{App: "com.example.high"}, baseIntent, false, false, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero creator uid error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, impl.BaseIntent{Action: "view", Package: "com.example.target"}, false, false, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing component error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, impl.BaseIntent{Action: "view", Component: "com.example.target/.Main"}, false, false, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("missing package error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, baseIntent, true, false, []string{"component"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("component in the fill allow list error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, baseIntent, true, false, []string{"data", "data"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("duplicate fill field error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, baseIntent, false, false, []string{"data"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("fill allow list on an immutable record error = %v, want ErrInvalidRequest", err)
	}
	record := mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	if record.ID != "p1" || record.Creator != creatorHigh || record.Base != baseIntent || record.Consumed || record.TriggerCount != 0 {
		t.Fatalf("record = %+v, want a fresh record for the creator", record)
	}
	if _, err := g.CreateRecord("p1", creatorHigh, baseIntent, false, false, nil); !errors.Is(err, impl.ErrRecordExists) {
		t.Fatalf("duplicate record error = %v, want ErrRecordExists", err)
	}
}

func TestCreatorUnconsumedBudget(t *testing.T) {
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 2, MaxTriggersPerReceiver: 8, MaxFillFields: 2, MaxFillDepth: 3})
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, true, nil)
	mustCreate(t, g, "p2", creatorHigh, baseIntent, false, false, nil)
	if _, err := g.CreateRecord("p3", creatorHigh, baseIntent, false, false, nil); !errors.Is(err, impl.ErrCreatorBudget) {
		t.Fatalf("over-budget create error = %v, want ErrCreatorBudget", err)
	}
	if stats := g.Stats(); stats.CreatorBudgetDenied != 1 || stats.Records != 2 {
		t.Fatalf("stats = %+v, want one creator budget denial and two records", stats)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("Trigger of the one-shot record failed: %v", err)
	}
	mustCreate(t, g, "p3", creatorHigh, baseIntent, false, false, nil)
	if err := g.Cancel("p2", creatorHigh); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	mustCreate(t, g, "p4", creatorHigh, baseIntent, false, false, nil)
	if stats := g.Stats(); stats.Unconsumed != 2 || stats.Consumed != 1 || stats.Canceled != 1 {
		t.Fatalf("stats = %+v, want one consumed, one canceled and two unconsumed", stats)
	}
}

func TestTriggerUnknownAndCanceledRecords(t *testing.T) {
	g := defaultPendingGate()
	if _, err := g.Trigger("missing", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("trigger of an unknown record error = %v, want ErrRecordNotFound", err)
	}
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	if err := g.Cancel("p1", creatorHigh); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordCanceled) {
		t.Fatalf("trigger of a canceled record error = %v, want ErrRecordCanceled", err)
	}
	mustCreate(t, g, "p2", creatorHigh, baseIntent, false, true, nil)
	if _, err := g.Trigger("p2", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("first Trigger failed: %v", err)
	}
	if _, err := g.Trigger("p2", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordConsumed) {
		t.Fatalf("trigger of a consumed record error = %v, want ErrRecordConsumed", err)
	}
}

func TestPermissionUsesCreatorIdentity(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	result, err := g.Trigger("p1", receiverA, impl.Fill{})
	if err != nil {
		t.Fatalf("Trigger by a low-privilege receiver failed: %v", err)
	}
	if result.Creator != creatorHigh || result.Trigger != receiverA || result.Component != baseIntent.Component {
		t.Fatalf("result = %+v, want the creator identity and base component recorded", result)
	}
	if result.Reason != impl.ReasonSent || result.Consumed {
		t.Fatalf("result = %+v, want a sent non-consuming trigger", result)
	}
	if stats := g.Stats(); stats.Triggers != 1 || stats.PermissionDenied != 0 {
		t.Fatalf("stats = %+v, want one trigger decided by the creator identity", stats)
	}
}

func TestPermissionDeniesUnprivilegedCreator(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorLow, baseIntent, false, false, nil)
	if _, err := g.Trigger("p1", creatorHigh, impl.Fill{}); !errors.Is(err, impl.ErrPermissionDenied) {
		t.Fatalf("protected record with an unprivileged creator error = %v, want ErrPermissionDenied", err)
	}
	record, _ := g.Record("p1")
	if record.TriggerCount != 0 || record.Consumed {
		t.Fatalf("record = %+v, want the denied trigger to leave no effect", record)
	}
	if stats := g.Stats(); stats.PermissionDenied != 1 {
		t.Fatalf("stats = %+v, want one permission denial", stats)
	}
	openBase := baseIntent
	openBase.Protected = false
	mustCreate(t, g, "p2", creatorLow, openBase, false, false, nil)
	if _, err := g.Trigger("p2", creatorHigh, impl.Fill{}); err != nil {
		t.Fatalf("unprotected record Trigger failed: %v", err)
	}
}

func TestImmutableRecordRejectsFills(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	if _, err := g.Trigger("p1", receiverA, impl.Fill{Data: "https://evil.test"}); !errors.Is(err, impl.ErrFillNotAllowed) {
		t.Fatalf("fill on an immutable record error = %v, want ErrFillNotAllowed", err)
	}
	record, _ := g.Record("p1")
	if record.TriggerCount != 0 || record.Consumed {
		t.Fatalf("record = %+v, want the rejected fill to leave no effect", record)
	}
	if stats := g.Stats(); stats.FillRejected != 1 || stats.Triggers != 0 {
		t.Fatalf("stats = %+v, want one fill rejection and no trigger", stats)
	}
	result, err := g.Trigger("p1", receiverA, impl.Fill{})
	if err != nil || result.Data != baseIntent.Data {
		t.Fatalf("Trigger without a fill = %+v/%v, want the base data", result, err)
	}
}

func TestMutableRecordMergesAllowedFill(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, true, false, []string{impl.FillFieldData, impl.FillFieldCategory})
	result, err := g.Trigger("p1", receiverA, impl.Fill{Data: "https://example.test/fill", Category: "fill-category"})
	if err != nil {
		t.Fatalf("Trigger with an allowed fill failed: %v", err)
	}
	if result.Data != "https://example.test/fill" || result.Category != "fill-category" {
		t.Fatalf("result = %+v, want the filled data and category", result)
	}
	if result.Action != baseIntent.Action || result.Component != baseIntent.Component || result.Package != baseIntent.Package {
		t.Fatalf("result = %+v, want untouched action, component and package", result)
	}
	result, err = g.Trigger("p1", receiverA, impl.Fill{})
	if err != nil {
		t.Fatalf("second Trigger failed: %v", err)
	}
	if result.Data != baseIntent.Data || result.Category != baseIntent.Category {
		t.Fatalf("result = %+v, want the base payload for an empty fill", result)
	}
	record, _ := g.Record("p1")
	if record.Base != baseIntent || record.TriggerCount != 2 {
		t.Fatalf("record = %+v, want the base intent unchanged and two triggers", record)
	}
}

func TestMutableRecordRejectsComponentFill(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, true, false, []string{impl.FillFieldData})
	fills := []impl.Fill{
		{Component: "com.example.attacker/.Steal"},
		{Action: "android.intent.action.SEND"},
		{Package: "com.example.attacker"},
	}
	for _, fill := range fills {
		if _, err := g.Trigger("p1", receiverA, fill); !errors.Is(err, impl.ErrFillNotAllowed) {
			t.Fatalf("fill %+v error = %v, want ErrFillNotAllowed", fill, err)
		}
	}
	record, _ := g.Record("p1")
	if record.TriggerCount != 0 {
		t.Fatalf("record = %+v, want every rejected fill to leave the record untouched", record)
	}
	if stats := g.Stats(); stats.FillRejected != 3 {
		t.Fatalf("stats = %+v, want three fill rejections", stats)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{Data: "ok"}); err != nil {
		t.Fatalf("allowed fill after rejections failed: %v", err)
	}
}

func TestFillFieldCountAndDepthBudget(t *testing.T) {
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 4, MaxTriggersPerReceiver: 8, MaxFillFields: 1, MaxFillDepth: 2})
	mustCreate(t, g, "p1", creatorHigh, baseIntent, true, false, []string{impl.FillFieldData, impl.FillFieldCategory})
	if _, err := g.Trigger("p1", receiverA, impl.Fill{Data: "a", Category: "b"}); !errors.Is(err, impl.ErrFillBudget) {
		t.Fatalf("two-field fill error = %v, want ErrFillBudget", err)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{Data: "a", Depth: 3}); !errors.Is(err, impl.ErrFillBudget) {
		t.Fatalf("over-depth fill error = %v, want ErrFillBudget", err)
	}
	if stats := g.Stats(); stats.BudgetRejected != 2 || stats.Triggers != 0 {
		t.Fatalf("stats = %+v, want two budget rejections and no trigger", stats)
	}
	result, err := g.Trigger("p1", receiverA, impl.Fill{Data: "ok", Depth: 2})
	if err != nil || result.Data != "ok" {
		t.Fatalf("fill at the depth limit = %+v/%v, want it accepted", result, err)
	}
}

func TestOneShotConsumesExactlyOnce(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, true, true, []string{impl.FillFieldData})
	result, err := g.Trigger("p1", receiverA, impl.Fill{Data: "once"})
	if err != nil {
		t.Fatalf("first Trigger failed: %v", err)
	}
	if !result.Consumed || result.Reason != impl.ReasonSent {
		t.Fatalf("result = %+v, want a consuming sent result", result)
	}
	record, _ := g.Record("p1")
	if !record.Consumed || record.TriggerCount != 1 {
		t.Fatalf("record = %+v, want it consumed after one trigger", record)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordConsumed) {
		t.Fatalf("second Trigger error = %v, want ErrRecordConsumed", err)
	}
	if stats := g.Stats(); stats.Triggers != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want one trigger and one consumed record", stats)
	}
}

func TestNonOneShotReceiverBudget(t *testing.T) {
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 4, MaxTriggersPerReceiver: 2, MaxFillFields: 2, MaxFillDepth: 3})
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	for i := 0; i < 2; i++ {
		if _, err := g.Trigger("p1", receiverA, impl.Fill{}); err != nil {
			t.Fatalf("trigger %d failed: %v", i+1, err)
		}
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
		t.Fatalf("third trigger from the same receiver error = %v, want ErrReceiverBudget", err)
	}
	if _, err := g.Trigger("p1", receiverB, impl.Fill{}); err != nil {
		t.Fatalf("trigger from another receiver failed: %v", err)
	}
	record, _ := g.Record("p1")
	if record.TriggerCount != 3 {
		t.Fatalf("record = %+v, want three successful triggers", record)
	}
	if stats := g.Stats(); stats.BudgetRejected != 1 {
		t.Fatalf("stats = %+v, want one receiver budget rejection", stats)
	}
}

func TestCancelInvalidatesAllReferences(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorLow, baseIntent, false, false, nil)
	openBase := baseIntent
	openBase.Protected = false
	mustCreate(t, g, "p2", creatorLow, openBase, false, false, nil)
	if _, err := g.Trigger("p2", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("Trigger before cancel failed: %v", err)
	}
	if err := g.Cancel("p2", creatorHigh); !errors.Is(err, impl.ErrPermissionDenied) {
		t.Fatalf("cancel by a non-creator error = %v, want ErrPermissionDenied", err)
	}
	if err := g.Cancel("p2", creatorLow); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if _, err := g.Trigger("p2", receiverB, impl.Fill{}); !errors.Is(err, impl.ErrRecordCanceled) {
		t.Fatalf("trigger after cancel error = %v, want ErrRecordCanceled", err)
	}
	if err := g.Cancel("p2", creatorLow); err != nil {
		t.Fatalf("repeated Cancel failed: %v", err)
	}
	mustCreate(t, g, "p3", creatorLow, openBase, false, true, nil)
	if _, err := g.Trigger("p3", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("Trigger of the one-shot record failed: %v", err)
	}
	if err := g.Cancel("p3", creatorLow); !errors.Is(err, impl.ErrRecordConsumed) {
		t.Fatalf("cancel of a consumed record error = %v, want ErrRecordConsumed", err)
	}
	if stats := g.Stats(); stats.Canceled != 1 {
		t.Fatalf("stats = %+v, want one canceled record", stats)
	}
	if err := g.Cancel("p1", creatorLow); err != nil {
		t.Fatalf("cancel of p1 failed: %v", err)
	}
}

func TestConcurrentOneShotTriggerOnlyOneSucceeds(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, true, nil)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Trigger("p1", receiverA, impl.Fill{})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	succeeded := 0
	for err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, impl.ErrRecordConsumed):
		default:
			t.Fatalf("concurrent Trigger error = %v, want nil or ErrRecordConsumed", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful triggers = %d, want exactly 1", succeeded)
	}
	record, _ := g.Record("p1")
	if !record.Consumed || record.TriggerCount != 1 {
		t.Fatalf("record = %+v, want one atomic consumption", record)
	}
	if stats := g.Stats(); stats.Triggers != 1 || stats.Consumed != 1 {
		t.Fatalf("stats = %+v, want a single successful trigger", stats)
	}
}

func TestSnapshotRestorePreservesConsumption(t *testing.T) {
	g := impl.NewAndroidPendingIntentGate(impl.PendingConfig{MaxUnconsumedPerCreator: 6, MaxTriggersPerReceiver: 2, MaxFillFields: 2, MaxFillDepth: 3})
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, true, nil)
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("Trigger of p1 failed: %v", err)
	}
	mustCreate(t, g, "p2", creatorLow, baseIntent, false, false, nil)
	if err := g.Cancel("p2", creatorLow); err != nil {
		t.Fatalf("Cancel of p2 failed: %v", err)
	}
	mustCreate(t, g, "p3", creatorHigh, baseIntent, false, false, nil)
	for i := 0; i < 2; i++ {
		if _, err := g.Trigger("p3", receiverB, impl.Fill{}); err != nil {
			t.Fatalf("Trigger %d of p3 failed: %v", i+1, err)
		}
	}
	records := g.Records()
	if len(records) != 3 || records[0].ID != "p1" || records[1].ID != "p2" || records[2].ID != "p3" {
		t.Fatalf("Records = %+v, want identifier order p1, p2, p3", records)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAndroidPendingIntentGate(impl.PendingConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() {
		t.Fatalf("restored cfg %+v stats %+v, want %+v and %+v", restored.Config(), restored.Stats(), g.Config(), g.Stats())
	}
	if _, err := restored.Trigger("p1", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordConsumed) {
		t.Fatalf("trigger of the restored consumed record error = %v, want ErrRecordConsumed", err)
	}
	if _, err := restored.Trigger("p2", receiverA, impl.Fill{}); !errors.Is(err, impl.ErrRecordCanceled) {
		t.Fatalf("trigger of the restored canceled record error = %v, want ErrRecordCanceled", err)
	}
	if _, err := restored.Trigger("p3", receiverB, impl.Fill{}); !errors.Is(err, impl.ErrReceiverBudget) {
		t.Fatalf("restored receiver budget error = %v, want ErrReceiverBudget", err)
	}
	if _, err := restored.Trigger("p3", receiverC, impl.Fill{}); err != nil {
		t.Fatalf("trigger from a fresh receiver after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	g := defaultPendingGate()
	mustCreate(t, g, "p1", creatorHigh, baseIntent, false, false, nil)
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("Trigger failed: %v", err)
	}
	before := g.Stats()
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not a pending snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	if after := g.Stats(); after != before {
		t.Fatalf("stats after failed restore = %+v, want %+v", after, before)
	}
	record, ok := g.Record("p1")
	if !ok || record.TriggerCount != 1 {
		t.Fatalf("record after failed restore = %+v/%v, want the original record", record, ok)
	}
	if _, err := g.Trigger("p1", receiverA, impl.Fill{}); err != nil {
		t.Fatalf("trigger after failed restore failed: %v", err)
	}
}
