package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-saml-metadata-cache"
)

func testMetadataConfig() impl.MetadataConfig {
	return impl.MetadataConfig{
		MaxEntities:   64,
		MaxPerRole:    32,
		MaxAttributes: 8,
		MetadataTTL:   5,
		RefreshBudget: 4,
		PurgeBudget:   4,
	}
}

func newMetadataCache(t *testing.T) *impl.SAMLMetadataCache {
	t.Helper()
	return impl.NewSAMLMetadataCache(testMetadataConfig())
}

func publishMetadata(t *testing.T, cache *impl.SAMLMetadataCache, entityID, role string, attributes int) impl.Metadata {
	t.Helper()
	metadata, err := cache.Publish(impl.PublishRequest{EntityID: entityID, Role: role, Attributes: attributes})
	if err != nil {
		t.Fatalf("Publish(%s, %s, %d): %v", entityID, role, attributes, err)
	}
	return metadata
}

func refreshMetadata(t *testing.T, cache *impl.SAMLMetadataCache, entityID string) impl.RefreshReport {
	t.Helper()
	report, err := cache.Refresh(entityID)
	if err != nil {
		t.Fatalf("Refresh(%s): %v", entityID, err)
	}
	return report
}

func TestNewMetadataCacheReportsEmptyState(t *testing.T) {
	cache := newMetadataCache(t)
	if got := cache.Config(); got != testMetadataConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testMetadataConfig())
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh cache", got)
	}
	if got := cache.Now(); got != 0 {
		t.Fatalf("Now() = %d, want 0", got)
	}
	if got := cache.TotalEntities(); got != 0 {
		t.Fatalf("TotalEntities() = %d, want 0", got)
	}
	if got := cache.Due(); got != 0 {
		t.Fatalf("Due() = %d, want 0", got)
	}
	if got := cache.EntityCount("idp"); got != 0 {
		t.Fatalf("EntityCount(idp) = %d, want 0", got)
	}
	if got := cache.EntityIndex("idp", 3); len(got) != 0 {
		t.Fatalf("EntityIndex(idp, 3) = %+v, want no entity", got)
	}
	if _, ok := cache.Metadata("entity-1"); ok {
		t.Fatal("Metadata(entity-1) reported an entity that was never published")
	}
	if got := cache.Roles(); len(got) != 0 {
		t.Fatalf("Roles() = %+v, want no role", got)
	}
	if got := cache.LastRefresh(); got.Examined != 0 || got.Refreshed != 0 {
		t.Fatalf("LastRefresh() = %+v, want an empty pass", got)
	}
	if got := cache.LastPurge(); got.Examined != 0 || got.Purged != 0 {
		t.Fatalf("LastPurge() = %+v, want an empty pass", got)
	}
	stats := cache.Stats()
	if stats.Entities != 0 || stats.Roles != 0 || stats.Attributes != 0 {
		t.Fatalf("Stats() = %+v, want an empty cache", stats)
	}
	if stats.Published != 0 || stats.Refreshed != 0 || stats.Dropped != 0 || stats.Purged != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := publishMetadata(t, cache, "entity-1", "idp", 3)
	want := impl.Metadata{EntityID: "entity-1", Role: "idp", Version: 1, Attributes: 3, Refreshed: 0, Expires: 5, Sequence: 1, Generation: 1}
	if first != want {
		t.Fatalf("Publish(entity-1, idp, 3) = %+v, want %+v", first, want)
	}
	if got := cache.TotalEntities(); got != 1 {
		t.Fatalf("TotalEntities() = %d, want 1", got)
	}
	if got := cache.EntityCount("idp"); got != 1 {
		t.Fatalf("EntityCount(idp) = %d, want 1", got)
	}
	index := cache.EntityIndex("idp", 3)
	if len(index) != 1 || index[0] != first {
		t.Fatalf("EntityIndex(idp, 3) = %+v, want the published entity", index)
	}
	roles := cache.Roles()
	if len(roles) != 1 || roles[0].Role != "idp" || roles[0].Entities != 1 {
		t.Fatalf("Roles() = %+v, want one idp entity", roles)
	}
	stats = cache.Stats()
	if stats.Entities != 1 || stats.Roles != 1 || stats.Attributes != 3 || stats.Published != 1 {
		t.Fatalf("Stats() = %+v, want one published entity", stats)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cache := newMetadataCache(t)
	tight := testMetadataConfig()
	tight.MaxEntities = 3
	tight.MaxPerRole = 1
	tight.MaxAttributes = 2
	tight.MetadataTTL = 1
	tight.RefreshBudget = 2
	tight.PurgeBudget = 2
	if err := cache.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := cache.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := cache.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := publishMetadata(t, cache, "entity-1", "idp", 2)
	second := publishMetadata(t, cache, "entity-2", "sp", 1)
	if first.Expires != 1 || second.Sequence != 2 {
		t.Fatalf("published metadata = %+v/%+v, want the tightened bounds applied", first, second)
	}
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-3", Role: "idp", Attributes: 1}); !errors.Is(err, impl.ErrRoleLimit) {
		t.Fatalf("Publish past the configured role = %v, want ErrRoleLimit", err)
	}
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-4", Role: "sp", Attributes: 1}); !errors.Is(err, impl.ErrRoleLimit) {
		t.Fatalf("Publish past the configured role = %v, want ErrRoleLimit", err)
	}
	if err := cache.AdvanceTo(1); err != nil {
		t.Fatalf("AdvanceTo(1): %v", err)
	}
	pass, err := cache.RefreshDue()
	if err != nil {
		t.Fatalf("RefreshDue: %v", err)
	}
	if pass.Examined != 2 || pass.Refreshed != 2 || pass.Retained != 0 || pass.BudgetLeft != 0 {
		t.Fatalf("RefreshDue() = %+v, want the two due entities refreshed", pass)
	}
	refreshed, ok := cache.Metadata("entity-1")
	if !ok || refreshed.Version != 2 || refreshed.Expires != 2 {
		t.Fatalf("Metadata(entity-1) = %+v/%v, want the refreshed entity", refreshed, ok)
	}
	stats := cache.Stats()
	if stats.Published != 2 || stats.Refreshed != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two publishes and two rejections", stats)
	}
	if stats.Generation != 3 {
		t.Fatalf("Stats().Generation = %d, want 3 after the clock advance", stats.Generation)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cache := newMetadataCache(t)
	base := cache.Config()
	invalid := []impl.MetadataConfig{
		{MaxEntities: 0, MaxPerRole: 32, MaxAttributes: 8, MetadataTTL: 5, RefreshBudget: 4, PurgeBudget: 4},
		{MaxEntities: 64, MaxPerRole: 0, MaxAttributes: 8, MetadataTTL: 5, RefreshBudget: 4, PurgeBudget: 4},
		{MaxEntities: 64, MaxPerRole: 32, MaxAttributes: 0, MetadataTTL: 5, RefreshBudget: 4, PurgeBudget: 4},
		{MaxEntities: 64, MaxPerRole: 32, MaxAttributes: 8, MetadataTTL: 0, RefreshBudget: 4, PurgeBudget: 4},
		{MaxEntities: 64, MaxPerRole: 32, MaxAttributes: 8, MetadataTTL: 5, RefreshBudget: 0, PurgeBudget: 4},
		{MaxEntities: 64, MaxPerRole: 32, MaxAttributes: 8, MetadataTTL: 5, RefreshBudget: 4, PurgeBudget: 0},
	}
	for i, cfg := range invalid {
		if err := cache.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := cache.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := cache.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := cache.Stats().Generation; got != 1 {
		t.Fatalf("Stats().Generation after rejected bounds = %d, want 1", got)
	}
}

func TestPublishCachesMetadata(t *testing.T) {
	cache := newMetadataCache(t)
	first := publishMetadata(t, cache, "entity-1", "idp", 3)
	second := publishMetadata(t, cache, "entity-2", "sp", 1)
	third := publishMetadata(t, cache, "entity-3", "idp", 0)
	if first.Sequence != 1 || second.Sequence != 2 || third.Sequence != 3 {
		t.Fatalf("entity sequences = %d/%d/%d, want 1/2/3", first.Sequence, second.Sequence, third.Sequence)
	}
	if first.Version != 1 || first.Expires != 5 || first.Refreshed != 0 {
		t.Fatalf("first metadata = %+v, want version 1 due at tick 5", first)
	}
	stored, ok := cache.Metadata("entity-2")
	if !ok || stored != second {
		t.Fatalf("Metadata(entity-2) = %+v/%v, want the published metadata", stored, ok)
	}
	if _, ok := cache.Metadata("entity-9"); ok {
		t.Fatal("Metadata(entity-9) reported an entity that was never published")
	}
	if got := cache.TotalEntities(); got != 3 {
		t.Fatalf("TotalEntities() = %d, want 3", got)
	}
	if got := cache.EntityCount("idp"); got != 2 {
		t.Fatalf("EntityCount(idp) = %d, want 2", got)
	}
	if got := cache.EntityCount("sp"); got != 1 {
		t.Fatalf("EntityCount(sp) = %d, want 1", got)
	}
	index := cache.EntityIndex("idp", 10)
	if len(index) != 2 || index[0].EntityID != "entity-1" || index[1].EntityID != "entity-3" {
		t.Fatalf("EntityIndex(idp, 10) = %+v, want entity-1 then entity-3", index)
	}
	if got := cache.EntityIndex("idp", 0); len(got) != 0 {
		t.Fatalf("EntityIndex(idp, 0) = %+v, want no entity", got)
	}
	if got := cache.EntityIndex("", 10); len(got) != 0 {
		t.Fatalf("EntityIndex(empty, 10) = %+v, want no entity", got)
	}
	if got := cache.EntityIndex("other", 10); len(got) != 0 {
		t.Fatalf("EntityIndex(other, 10) = %+v, want no entity", got)
	}
	roles := cache.Roles()
	if len(roles) != 2 || roles[0].Role != "idp" || roles[0].Entities != 2 || roles[1].Role != "sp" || roles[1].Entities != 1 {
		t.Fatalf("Roles() = %+v, want idp then sp", roles)
	}
	stats := cache.Stats()
	if stats.Entities != 3 || stats.Roles != 2 || stats.Attributes != 4 || stats.Published != 3 {
		t.Fatalf("Stats() = %+v, want three published entities", stats)
	}
}

func TestRefreshBumpsVersionWhenDue(t *testing.T) {
	cache := newMetadataCache(t)
	publishMetadata(t, cache, "entity-1", "idp", 2)
	if _, err := cache.Refresh("entity-1"); !errors.Is(err, impl.ErrNotDue) {
		t.Fatalf("Refresh before the metadata is due = %v, want ErrNotDue", err)
	}
	if err := cache.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo(5): %v", err)
	}
	if got := cache.Due(); got != 1 {
		t.Fatalf("Due() at tick 5 = %d, want 1", got)
	}
	report := refreshMetadata(t, cache, "entity-1")
	want := impl.RefreshReport{EntityID: "entity-1", Version: 2, Refreshed: 5, Expires: 10, Generation: 2}
	if report != want {
		t.Fatalf("Refresh(entity-1) = %+v, want %+v", report, want)
	}
	stored, ok := cache.Metadata("entity-1")
	if !ok || stored.Version != 2 || stored.Refreshed != 5 || stored.Expires != 10 || stored.Attributes != 2 {
		t.Fatalf("Metadata(entity-1) = %+v/%v, want the refreshed entity", stored, ok)
	}
	if got := cache.Due(); got != 0 {
		t.Fatalf("Due() after the refresh = %d, want 0", got)
	}
	if _, err := cache.Refresh("entity-1"); !errors.Is(err, impl.ErrNotDue) {
		t.Fatalf("repeated Refresh = %v, want ErrNotDue", err)
	}
	if err := cache.AdvanceTo(4); !errors.Is(err, impl.ErrClockBack) {
		t.Fatalf("AdvanceTo(4) after tick 5 = %v, want ErrClockBack", err)
	}
	if got := cache.Now(); got != 5 {
		t.Fatalf("Now() after a backwards advance = %d, want 5", got)
	}
	stats := cache.Stats()
	if stats.Refreshed != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one refresh and three rejections", stats)
	}
}

func TestEntityIndexFiltersByRole(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MaxEntities = 10
	cfg.MaxPerRole = 10
	cache := impl.NewSAMLMetadataCache(cfg)
	publishMetadata(t, cache, "entity-1", "idp", 1)
	publishMetadata(t, cache, "entity-2", "idp", 2)
	publishMetadata(t, cache, "entity-3", "idp", 3)
	publishMetadata(t, cache, "entity-4", "sp", 4)
	publishMetadata(t, cache, "entity-5", "sp", 5)
	indexIDP := cache.EntityIndex("idp", 10)
	if len(indexIDP) != 3 || indexIDP[0].EntityID != "entity-1" || indexIDP[1].EntityID != "entity-2" || indexIDP[2].EntityID != "entity-3" {
		t.Fatalf("EntityIndex(idp, 10) = %+v, want three idp entities in order", indexIDP)
	}
	limited := cache.EntityIndex("idp", 2)
	if len(limited) != 2 || limited[0].EntityID != "entity-1" || limited[1].EntityID != "entity-2" {
		t.Fatalf("EntityIndex(idp, 2) = %+v, want the first two idp entities", limited)
	}
	indexSP := cache.EntityIndex("sp", 10)
	if len(indexSP) != 2 || indexSP[0].EntityID != "entity-4" || indexSP[1].EntityID != "entity-5" {
		t.Fatalf("EntityIndex(sp, 10) = %+v, want two sp entities in order", indexSP)
	}
	if got := cache.EntityIndex("other", 10); len(got) != 0 {
		t.Fatalf("EntityIndex(other, 10) = %+v, want no entity", got)
	}
	if got := cache.EntityCount("idp"); got != 3 {
		t.Fatalf("EntityCount(idp) = %d, want 3", got)
	}
	if got := cache.EntityCount("sp"); got != 2 {
		t.Fatalf("EntityCount(sp) = %d, want 2", got)
	}
	if got := cache.TotalEntities(); got != 5 {
		t.Fatalf("TotalEntities() = %d, want 5", got)
	}
	roles := cache.Roles()
	if len(roles) != 2 || roles[0].Role != "idp" || roles[0].Entities != 3 || roles[1].Role != "sp" || roles[1].Entities != 2 {
		t.Fatalf("Roles() = %+v, want idp with three and sp with two", roles)
	}
}

func TestDropRemovesEntity(t *testing.T) {
	cache := newMetadataCache(t)
	publishMetadata(t, cache, "entity-1", "idp", 1)
	publishMetadata(t, cache, "entity-2", "sp", 2)
	if err := cache.Drop("entity-1"); err != nil {
		t.Fatalf("Drop(entity-1): %v", err)
	}
	if _, ok := cache.Metadata("entity-1"); ok {
		t.Fatal("Metadata(entity-1) still reports a dropped entity")
	}
	if got := cache.EntityCount("idp"); got != 0 {
		t.Fatalf("EntityCount(idp) = %d, want 0 after the drop", got)
	}
	if got := cache.TotalEntities(); got != 1 {
		t.Fatalf("TotalEntities() = %d, want 1 after the drop", got)
	}
	if got := cache.EntityIndex("idp", 10); len(got) != 0 {
		t.Fatalf("EntityIndex(idp, 10) = %+v, want no entity after the drop", got)
	}
	republished := publishMetadata(t, cache, "entity-1", "idp", 3)
	if republished.Version != 1 || republished.Attributes != 3 {
		t.Fatalf("Publish after the drop = %+v, want a fresh entity", republished)
	}
	if got := cache.EntityCount("idp"); got != 1 {
		t.Fatalf("EntityCount(idp) = %d, want 1 after republishing", got)
	}
	if got := cache.TotalEntities(); got != 2 {
		t.Fatalf("TotalEntities() = %d, want 2", got)
	}
	stats := cache.Stats()
	if stats.Published != 3 || stats.Dropped != 1 || stats.Entities != 2 || stats.Attributes != 5 {
		t.Fatalf("Stats() = %+v, want two cached entities after one drop", stats)
	}
}

func TestPurgeRemovesExpiredEntities(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MetadataTTL = 2
	cfg.PurgeBudget = 4
	cache := impl.NewSAMLMetadataCache(cfg)
	publishMetadata(t, cache, "entity-1", "idp", 1)
	publishMetadata(t, cache, "entity-2", "sp", 2)
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	publishMetadata(t, cache, "entity-3", "idp", 3)
	report, err := cache.Purge()
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if report.Examined != 3 || report.Purged != 2 || report.Retained != 1 || report.BudgetLeft != 1 {
		t.Fatalf("Purge() = %+v, want the two expired entities removed", report)
	}
	if got := cache.LastPurge(); got != report {
		t.Fatalf("LastPurge() = %+v, want the latest pass", got)
	}
	if _, ok := cache.Metadata("entity-1"); ok {
		t.Fatal("Metadata(entity-1) still reports a purged entity")
	}
	if _, ok := cache.Metadata("entity-2"); ok {
		t.Fatal("Metadata(entity-2) still reports a purged entity")
	}
	if _, ok := cache.Metadata("entity-3"); !ok {
		t.Fatal("Metadata(entity-3) is missing after the purge")
	}
	if got := cache.TotalEntities(); got != 1 {
		t.Fatalf("TotalEntities() = %d, want 1 after the purge", got)
	}
	if got := cache.EntityCount("idp"); got != 1 {
		t.Fatalf("EntityCount(idp) = %d, want 1 after the purge", got)
	}
	if got := cache.EntityCount("sp"); got != 0 {
		t.Fatalf("EntityCount(sp) = %d, want 0 after the purge", got)
	}
	again, err := cache.Purge()
	if err != nil {
		t.Fatalf("Purge again: %v", err)
	}
	if again.Examined != 1 || again.Purged != 0 || again.Retained != 1 {
		t.Fatalf("Purge again = %+v, want the fresh entity retained", again)
	}
	stats := cache.Stats()
	if stats.Published != 3 || stats.Purged != 2 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want two purged entities and one cached", stats)
	}
}

func TestPublishRejectsInvalidRequest(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MaxAttributes = 3
	cache := impl.NewSAMLMetadataCache(cfg)
	invalid := []impl.PublishRequest{
		{EntityID: "", Role: "idp", Attributes: 1},
		{EntityID: "entity-1", Role: "", Attributes: 1},
		{EntityID: "entity-1", Role: "idp", Attributes: -1},
		{EntityID: "entity-1", Role: "idp", Attributes: 4},
	}
	for i, req := range invalid {
		if _, err := cache.Publish(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Publish(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	publishMetadata(t, cache, "entity-1", "idp", 2)
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-1", Role: "sp", Attributes: 1}); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Publish = %v, want ErrEntityExists", err)
	}
	stats := cache.Stats()
	if stats.Published != 1 || stats.Entities != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want one published entity and five rejections", stats)
	}
}

func TestPublishRejectsEntityCapacity(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MaxEntities = 2
	cfg.MaxPerRole = 2
	cache := impl.NewSAMLMetadataCache(cfg)
	publishMetadata(t, cache, "entity-1", "idp", 1)
	publishMetadata(t, cache, "entity-2", "sp", 1)
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-1", Role: "idp", Attributes: 1}); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Publish = %v, want ErrEntityExists", err)
	}
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-3", Role: "idp", Attributes: 1}); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Publish past the entity capacity = %v, want ErrEntityLimit", err)
	}
	stats := cache.Stats()
	if stats.Published != 2 || stats.Entities != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two entities and two rejections", stats)
	}
}

func TestRefreshRejectsUnknownEntity(t *testing.T) {
	cache := newMetadataCache(t)
	if _, err := cache.Refresh(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Refresh with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := cache.Refresh("entity-9"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("Refresh of an unknown entity = %v, want ErrEntityMissing", err)
	}
	publishMetadata(t, cache, "entity-1", "idp", 1)
	if _, err := cache.Refresh("entity-1"); !errors.Is(err, impl.ErrNotDue) {
		t.Fatalf("Refresh before the metadata is due = %v, want ErrNotDue", err)
	}
	if err := cache.Drop("entity-1"); err != nil {
		t.Fatalf("Drop(entity-1): %v", err)
	}
	if _, err := cache.Refresh("entity-1"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("Refresh after the drop = %v, want ErrEntityMissing", err)
	}
	if err := cache.Drop("entity-1"); !errors.Is(err, impl.ErrEntityMissing) {
		t.Fatalf("repeated Drop = %v, want ErrEntityMissing", err)
	}
	stats := cache.Stats()
	if stats.Dropped != 1 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want one drop and five rejections", stats)
	}
}

func TestEntityCapacityIsSharedPerRole(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MaxEntities = 3
	cfg.MaxPerRole = 2
	cache := impl.NewSAMLMetadataCache(cfg)
	publishMetadata(t, cache, "entity-1", "idp", 1)
	publishMetadata(t, cache, "entity-2", "idp", 1)
	publishMetadata(t, cache, "entity-3", "sp", 1)
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-4", Role: "idp", Attributes: 1}); !errors.Is(err, impl.ErrRoleLimit) {
		t.Fatalf("Publish past the role capacity = %v, want ErrRoleLimit", err)
	}
	if _, err := cache.Publish(impl.PublishRequest{EntityID: "entity-5", Role: "sp", Attributes: 1}); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Publish past the entity capacity = %v, want ErrEntityLimit", err)
	}
	if err := cache.Drop("entity-1"); err != nil {
		t.Fatalf("Drop(entity-1): %v", err)
	}
	publishMetadata(t, cache, "entity-4", "idp", 2)
	if got := cache.EntityCount("idp"); got != 2 {
		t.Fatalf("EntityCount(idp) = %d, want the freed slot reused", got)
	}
	if got := cache.EntityCount("sp"); got != 1 {
		t.Fatalf("EntityCount(sp) = %d, want 1", got)
	}
	if got := cache.TotalEntities(); got != 3 {
		t.Fatalf("TotalEntities() = %d, want 3", got)
	}
	stats := cache.Stats()
	if stats.Published != 4 || stats.Dropped != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want four publishes and two rejections", stats)
	}
}

func TestRefreshDueStaysWithinBudget(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MaxEntities = 100
	cfg.MaxPerRole = 100
	cfg.MetadataTTL = 2
	cfg.RefreshBudget = 16
	cache := impl.NewSAMLMetadataCache(cfg)
	for i := 0; i < 40; i++ {
		publishMetadata(t, cache, fmt.Sprintf("entity-%02d", i), "idp", 1)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	refreshed := 0
	rounds := 0
	for refreshed < 40 && rounds < 8 {
		report, err := cache.RefreshDue()
		if err != nil {
			t.Fatalf("RefreshDue round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.RefreshBudget {
			t.Fatalf("RefreshDue round %d examined %d entities, want at most %d", rounds, report.Examined, cfg.RefreshBudget)
		}
		if report.Retained != report.Examined-report.Refreshed {
			t.Fatalf("RefreshDue round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.RefreshBudget-report.Examined {
			t.Fatalf("RefreshDue round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.RefreshBudget-report.Examined)
		}
		refreshed += report.Refreshed
		rounds++
	}
	if refreshed != 40 {
		t.Fatalf("refreshed %d entities over %d passes, want 40", refreshed, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 entities were refreshed in %d passes, want at least 3 bounded passes", rounds)
	}
	for _, entityID := range []string{"entity-00", "entity-39"} {
		metadata, ok := cache.Metadata(entityID)
		if !ok || metadata.Version != 2 || metadata.Refreshed != 2 || metadata.Expires != 4 {
			t.Fatalf("Metadata(%s) = %+v/%v, want the refreshed metadata", entityID, metadata, ok)
		}
	}
	extra, err := cache.RefreshDue()
	if err != nil {
		t.Fatalf("RefreshDue after every entity was refreshed: %v", err)
	}
	if extra.Examined != 16 || extra.Refreshed != 0 || extra.Retained != 16 {
		t.Fatalf("RefreshDue after every entity was refreshed = %+v, want sixteen retained", extra)
	}
	stats := cache.Stats()
	if stats.Refreshed != 40 || stats.Published != 40 || stats.Entities != 40 {
		t.Fatalf("Stats() = %+v, want forty refreshed entities", stats)
	}
}

func TestSnapshotRestoresCache(t *testing.T) {
	cache := newMetadataCache(t)
	publishMetadata(t, cache, "entity-1", "idp", 2)
	publishMetadata(t, cache, "entity-2", "sp", 3)
	if err := cache.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo(5): %v", err)
	}
	refreshMetadata(t, cache, "entity-1")
	data, err := cache.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewSAMLMetadataCache(impl.MetadataConfig{
		MaxEntities:   1,
		MaxPerRole:    1,
		MaxAttributes: 1,
		MetadataTTL:   1,
		RefreshBudget: 1,
		PurgeBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testMetadataConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Now(); got != 5 {
		t.Fatalf("Now() after restore = %d, want 5", got)
	}
	if got := fresh.TotalEntities(); got != 2 {
		t.Fatalf("TotalEntities() after restore = %d, want 2", got)
	}
	refreshed, ok := fresh.Metadata("entity-1")
	if !ok || refreshed.Version != 2 || refreshed.Refreshed != 5 || refreshed.Expires != 10 || refreshed.Attributes != 2 {
		t.Fatalf("Metadata(entity-1) after restore = %+v/%v, want the refreshed metadata", refreshed, ok)
	}
	untouched, ok := fresh.Metadata("entity-2")
	if !ok || untouched.Version != 1 || untouched.Refreshed != 0 || untouched.Expires != 5 {
		t.Fatalf("Metadata(entity-2) after restore = %+v/%v, want the untouched metadata", untouched, ok)
	}
	indexIDP := fresh.EntityIndex("idp", 10)
	if len(indexIDP) != 1 || indexIDP[0].EntityID != "entity-1" {
		t.Fatalf("EntityIndex(idp, 10) after restore = %+v, want only entity-1", indexIDP)
	}
	indexSP := fresh.EntityIndex("sp", 10)
	if len(indexSP) != 1 || indexSP[0].EntityID != "entity-2" {
		t.Fatalf("EntityIndex(sp, 10) after restore = %+v, want only entity-2", indexSP)
	}
	if got := fresh.EntityCount("idp"); got != 1 {
		t.Fatalf("EntityCount(idp) after restore = %d, want 1", got)
	}
	if got := fresh.EntityCount("sp"); got != 1 {
		t.Fatalf("EntityCount(sp) after restore = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Entities != 2 || stats.Roles != 2 || stats.Attributes != 5 {
		t.Fatalf("Stats() after restore = %+v, want two cached entities", stats)
	}
	if stats.Published != 2 || stats.Refreshed != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() after restore = %+v, want two publishes and one refresh", stats)
	}
	continued := refreshMetadata(t, fresh, "entity-2")
	if continued.Version != 2 || continued.Refreshed != 5 || continued.Expires != 10 {
		t.Fatalf("Refresh after restore = %+v, want the cache to continue", continued)
	}
	publishMetadata(t, fresh, "entity-3", "idp", 4)
	if got := fresh.TotalEntities(); got != 3 {
		t.Fatalf("TotalEntities() after continuing = %d, want 3", got)
	}
}

func TestParallelRefreshesForSeparateEntities(t *testing.T) {
	cfg := testMetadataConfig()
	cfg.MetadataTTL = 2
	cache := impl.NewSAMLMetadataCache(cfg)
	const entities = 6
	for i := 0; i < entities; i++ {
		publishMetadata(t, cache, fmt.Sprintf("entity-%d", i), "idp", 1)
	}
	if err := cache.AdvanceTo(2); err != nil {
		t.Fatalf("AdvanceTo(2): %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan impl.RefreshReport, entities)
	failures := make(chan error, entities)
	for i := 0; i < entities; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			report, err := cache.Refresh(fmt.Sprintf("entity-%d", index))
			if err != nil {
				failures <- err
				return
			}
			results <- report
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Refresh: %v", err)
	}
	seen := make(map[string]bool)
	for report := range results {
		if report.Version != 2 || report.Refreshed != 2 || report.Expires != 4 {
			t.Fatalf("parallel refresh = %+v, want one version bump at tick 2", report)
		}
		if seen[report.EntityID] {
			t.Fatalf("duplicate refresh for entity %s", report.EntityID)
		}
		seen[report.EntityID] = true
	}
	if len(seen) != entities {
		t.Fatalf("collected %d refreshes, want %d", len(seen), entities)
	}
	for i := 0; i < entities; i++ {
		metadata, ok := cache.Metadata(fmt.Sprintf("entity-%d", i))
		if !ok || metadata.Version != 2 || metadata.Expires != 4 {
			t.Fatalf("Metadata(entity-%d) = %+v/%v, want version 2", i, metadata, ok)
		}
	}
	stats := cache.Stats()
	if stats.Refreshed != entities || stats.Published != entities {
		t.Fatalf("Stats() = %+v, want %d refreshed entities", stats, entities)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
