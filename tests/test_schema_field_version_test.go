package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-schema-field-version"
)

func testSchemaConfig() impl.SchemaConfig {
	return impl.SchemaConfig{MaxFields: 4, MaxVersion: 5}
}

func newTestRegistry(t *testing.T, cfg impl.SchemaConfig) *impl.FieldRegistry {
	t.Helper()
	return impl.NewFieldRegistry(cfg)
}

func mustAddField(t *testing.T, r *impl.FieldRegistry, id int, name string, version int, required bool) impl.SchemaField {
	t.Helper()
	f, err := r.AddField(id, name, version, required)
	if err != nil {
		t.Fatalf("AddField(%d, %q, %d) failed: %v", id, name, version, err)
	}
	return f
}

func TestNewRegistryStartsAtVersionOne(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	if got := r.CurrentVersion(); got != 1 {
		t.Fatalf("CurrentVersion() = %d, want 1", got)
	}
	if got := r.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	f := mustAddField(t, r, 1, "user_id", 1, true)
	if f.ID != 1 || f.Name != "user_id" || f.Version != 1 || !f.Required || f.State != impl.FieldActive {
		t.Fatalf("field = %+v, want an active required field at version 1", f)
	}
	if got := r.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestConfigureReplacesRegistryLimits(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	cfg := impl.SchemaConfig{MaxFields: 8, MaxVersion: 10}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 1; i <= 6; i++ {
		mustAddField(t, r, i, fmt.Sprintf("field_%d", i), 1, false)
	}
	if got := r.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := r.MaxVersion(); got != 10 {
		t.Fatalf("MaxVersion() = %d, want 10", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	cases := []impl.SchemaConfig{
		{MaxFields: 0, MaxVersion: 5},
		{MaxFields: 4, MaxVersion: 0},
		{MaxFields: 4, MaxVersion: -1},
	}
	for i, cfg := range cases {
		if err := r.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := r.Config(); got != testSchemaConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddFieldRecordsMetadata(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 7, "tenant_id", 1, false)
	f, ok := r.FieldOf(7)
	if !ok || f.Name != "tenant_id" || f.Version != 1 || f.Required || f.State != impl.FieldActive {
		t.Fatalf("FieldOf() = %+v/%v, want the registered field", f, ok)
	}
	if got := r.NameOf(7); got != "tenant_id" {
		t.Fatalf("NameOf() = %q, want tenant_id", got)
	}
	order := r.Order()
	if len(order) != 1 || order[0] != 7 {
		t.Fatalf("Order() = %v, want [7]", order)
	}
	if got := r.Stats().Fields; got != 1 {
		t.Fatalf("Stats().Fields = %d, want 1", got)
	}
}

func TestDraftInvisibleUntilPublished(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	f := mustAddField(t, r, 2, "tenant_id", 2, false)
	if f.State != impl.FieldDraft {
		t.Fatalf("field = %+v, want the draft state before publication", f)
	}
	if got, err := r.ViewAt(1); err != nil || len(got) != 1 {
		t.Fatalf("ViewAt(1) = %d fields/%v, want one field", len(got), err)
	}
	if got := r.CountAt(1); got != 1 {
		t.Fatalf("CountAt(1) = %d, want 1", got)
	}
	if err := r.Publish(2); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if got := r.CurrentVersion(); got != 2 {
		t.Fatalf("CurrentVersion() = %d, want 2", got)
	}
	if state, err := r.StateOf(2); err != nil || state != impl.FieldActive {
		t.Fatalf("StateOf(2) = %q/%v, want active", state, err)
	}
	if got, err := r.ViewAt(2); err != nil || len(got) != 2 {
		t.Fatalf("ViewAt(2) = %d fields/%v, want two fields", len(got), err)
	}
	if got := r.Stats().Publishes; got != 1 {
		t.Fatalf("Stats().Publishes = %d, want 1", got)
	}
}

func TestDeprecateKeepsFieldVisible(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	f, err := r.Deprecate(1)
	if err != nil {
		t.Fatalf("Deprecate failed: %v", err)
	}
	if f.State != impl.FieldDeprecated {
		t.Fatalf("field = %+v, want the deprecated state", f)
	}
	view, err := r.ViewAt(1)
	if err != nil || len(view) != 1 || view[0].State != impl.FieldDeprecated {
		t.Fatalf("ViewAt(1) = %+v/%v, want the deprecated field visible", view, err)
	}
	if got := r.Stats().Deprecated; got != 1 {
		t.Fatalf("Stats().Deprecated = %d, want 1", got)
	}
}

func TestRemoveHidesFieldFromView(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	mustAddField(t, r, 2, "tenant_id", 1, false)
	f, err := r.Remove(2)
	if err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if f.State != impl.FieldRemoved {
		t.Fatalf("field = %+v, want the removed state", f)
	}
	if got := r.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	view, err := r.ViewAt(1)
	if err != nil || len(view) != 1 || view[0].ID != 1 {
		t.Fatalf("ViewAt(1) = %+v/%v, want only the retained field", view, err)
	}
	if state, err := r.StateOf(2); err != nil || state != impl.FieldRemoved {
		t.Fatalf("StateOf(2) = %q/%v, want removed", state, err)
	}
}

func TestAddFieldRejectsDuplicateID(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	if _, err := r.AddField(1, "other", 1, false); !errors.Is(err, impl.ErrDuplicateField) {
		t.Fatalf("duplicate id error = %v, want ErrDuplicateField", err)
	}
	if got := r.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if got := r.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestAddFieldRejectsNameReuse(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	if _, err := r.AddField(2, "user_id", 1, false); !errors.Is(err, impl.ErrFieldConflict) {
		t.Fatalf("name reuse error = %v, want ErrFieldConflict", err)
	}
	if got := r.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
	if _, ok := r.FieldOf(2); ok {
		t.Fatalf("FieldOf(2) = true, want the conflicting field rejected")
	}
}

func TestPublishRejectsSkippedVersion(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	if err := r.Publish(3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("skipped version error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.AddField(2, "tenant_id", 6, false); !errors.Is(err, impl.ErrVersionCap) {
		t.Fatalf("field over version cap error = %v, want ErrVersionCap", err)
	}
	if got := r.CurrentVersion(); got != 1 {
		t.Fatalf("CurrentVersion() = %d, want 1", got)
	}
}

func TestRemoveRejectsRequiredField(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	if _, err := r.Remove(1); !errors.Is(err, impl.ErrRequiredField) {
		t.Fatalf("remove required error = %v, want ErrRequiredField", err)
	}
	if state, err := r.StateOf(1); err != nil || state != impl.FieldActive {
		t.Fatalf("StateOf(1) = %q/%v, want active", state, err)
	}
	if _, err := r.SetRequired(1, false); err != nil {
		t.Fatalf("SetRequired failed: %v", err)
	}
	if _, err := r.Remove(1); err != nil {
		t.Fatalf("Remove after clearing required failed: %v", err)
	}
	if got := r.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
}

func TestFieldCapEnforced(t *testing.T) {
	cfg := testSchemaConfig()
	cfg.MaxFields = 2
	r := newTestRegistry(t, cfg)
	mustAddField(t, r, 1, "a", 1, true)
	mustAddField(t, r, 2, "b", 1, false)
	if _, err := r.AddField(3, "c", 1, false); !errors.Is(err, impl.ErrFieldCap) {
		t.Fatalf("field cap error = %v, want ErrFieldCap", err)
	}
	if got := r.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if _, err := r.Remove(2); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	mustAddField(t, r, 3, "c", 1, false)
	if got := r.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want capacity to be reused", got)
	}
}

func TestVersionCapEnforced(t *testing.T) {
	cfg := testSchemaConfig()
	cfg.MaxVersion = 2
	r := newTestRegistry(t, cfg)
	mustAddField(t, r, 1, "a", 1, true)
	if err := r.Publish(2); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	mustAddField(t, r, 2, "b", 2, false)
	if _, err := r.AddField(3, "c", 3, false); !errors.Is(err, impl.ErrVersionCap) {
		t.Fatalf("field version cap error = %v, want ErrVersionCap", err)
	}
	if err := r.Publish(3); !errors.Is(err, impl.ErrVersionCap) {
		t.Fatalf("publish over cap error = %v, want ErrVersionCap", err)
	}
	if got := r.CurrentVersion(); got != 2 {
		t.Fatalf("CurrentVersion() = %d, want 2", got)
	}
}

func TestSnapshotRestoresFieldsAndVersion(t *testing.T) {
	r := newTestRegistry(t, testSchemaConfig())
	mustAddField(t, r, 1, "user_id", 1, true)
	mustAddField(t, r, 2, "tenant_id", 2, false)
	if err := r.Publish(2); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if _, err := r.Deprecate(1); err != nil {
		t.Fatalf("Deprecate failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFieldRegistry(testSchemaConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.CurrentVersion(); got != 2 {
		t.Fatalf("CurrentVersion() = %d, want 2", got)
	}
	if state, err := restored.StateOf(1); err != nil || state != impl.FieldDeprecated {
		t.Fatalf("StateOf(1) = %q/%v, want deprecated", state, err)
	}
	if state, err := restored.StateOf(2); err != nil || state != impl.FieldActive {
		t.Fatalf("StateOf(2) = %q/%v, want active", state, err)
	}
	if view, err := restored.ViewAt(2); err != nil || len(view) != 2 {
		t.Fatalf("ViewAt(2) = %d fields/%v, want two fields", len(view), err)
	}
	if got := restored.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
	if got := restored.Stats().Publishes; got != 1 {
		t.Fatalf("Stats().Publishes = %d, want 1", got)
	}
}

func TestConcurrentAddDifferentFields(t *testing.T) {
	cfg := testSchemaConfig()
	cfg.MaxFields = 16
	r := newTestRegistry(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.AddField(i+1, fmt.Sprintf("field_%d", i), 1, false)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("AddField %d failed: %v", i, err)
		}
	}
	if got := r.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := r.FieldOf(i + 1); !ok {
			t.Fatalf("field %d missing after concurrent registration", i)
		}
	}
	if got := r.Stats().Fields; got != workers {
		t.Fatalf("Stats().Fields = %d, want %d", got, workers)
	}
}
