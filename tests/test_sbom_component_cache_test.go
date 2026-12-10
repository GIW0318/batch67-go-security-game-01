package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-sbom-component-cache"
)

func sbomTestConfig() impl.Config {
	return impl.Config{
		MaxComponents:                  8,
		MaxVersionsPerName:             4,
		MaxVulnerabilitiesPerComponent: 4,
		RetentionGenerations:           1,
	}
}

func mustRegisterComponent(t *testing.T, c *impl.SBOMComponentCache, componentID, name, version, license string) impl.ComponentRecord {
	t.Helper()
	record, err := c.RegisterComponent(impl.ComponentSpec{
		ComponentID: componentID,
		Name:        name,
		Version:     version,
		License:     license,
	})
	if err != nil {
		t.Fatalf("RegisterComponent(%q, %q, %q): %v", componentID, name, version, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != sbomTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterVersionAndVulnerabilityCaps(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	cfg := impl.Config{
		MaxComponents:                  8,
		MaxVersionsPerName:             2,
		MaxVulnerabilitiesPerComponent: 2,
		RetentionGenerations:           1,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustRegisterComponent(t, c, "component-shared-one", "shared-lib", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-shared-two", "shared-lib", "2.0.0", "MIT")
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-shared-three", Name: "shared-lib", Version: "3.0.0", License: "MIT"}); !errors.Is(err, impl.ErrVersionCapacity) {
		t.Fatalf("over-capacity version error = %v, want ErrVersionCapacity", err)
	}
	mustRegisterComponent(t, c, "component-other", "other-lib", "1.0.0", "Apache-2.0")
	if _, err := c.MarkVulnerable("component-shared-one", "advisory-one"); err != nil {
		t.Fatalf("MarkVulnerable(first): %v", err)
	}
	if _, err := c.MarkVulnerable("component-shared-one", "advisory-two"); err != nil {
		t.Fatalf("MarkVulnerable(second): %v", err)
	}
	if _, err := c.MarkVulnerable("component-shared-one", "advisory-three"); !errors.Is(err, impl.ErrVulnerabilityCapacity) {
		t.Fatalf("over-capacity vulnerability error = %v, want ErrVulnerabilityCapacity", err)
	}
	if got := c.ComponentCount(); got != 3 {
		t.Fatalf("ComponentCount = %d, want 3", got)
	}
	if got := c.NameCount(); got != 2 {
		t.Fatalf("NameCount = %d, want 2", got)
	}
	if got := c.VersionCount("shared-lib"); got != 2 {
		t.Fatalf("VersionCount(shared-lib) = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Components != 3 || stats.Names != 2 || stats.Registrations != 3 || stats.Marked != 2 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want three components and two advisories", stats)
	}
}

func TestRotateGenerationStampsComponentsAndIndex(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	first := mustRegisterComponent(t, c, "component-first", "library", "1.0.0", "MIT")
	if first.Revision != 1 || first.Generation != 1 || first.State != impl.ComponentActive {
		t.Fatalf("first component = %+v, want an active record at revision 1 generation 1", first)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustRegisterComponent(t, c, "component-second", "library", "2.0.0", "MIT")
	if second.Revision != 2 || second.Generation != 2 {
		t.Fatalf("second component = %+v, want revision 2 at generation 2", second)
	}
	stored, ok := c.Component("component-first")
	if !ok || stored.Generation != 1 || stored.Revision != 1 {
		t.Fatalf("first component after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if latest, ok := c.LatestVersion("library"); !ok || latest.ComponentID != "component-second" || latest.Generation != 2 {
		t.Fatalf("latest version = %+v/%v, want the second component at generation 2", latest, ok)
	}
	versions := c.Versions("library")
	if len(versions) != 2 || versions[0].ComponentID != "component-first" || versions[1].ComponentID != "component-second" {
		t.Fatalf("Versions = %+v, want both versions in order", versions)
	}
	if versions[0].Generation != 1 || versions[1].Generation != 2 {
		t.Fatalf("version generations = %+v, want generations 1 and 2", versions)
	}
	stats := c.Stats()
	if stats.Generation != 2 || stats.Revision != 2 || stats.Registrations != 2 {
		t.Fatalf("stats = %+v, want two registrations at generation 2", stats)
	}
}

func TestRegisterComponentAndVersionIndex(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	first := mustRegisterComponent(t, c, "component-v-one", "library", "1.0.0", "MIT")
	if first.ComponentID != "component-v-one" || first.Name != "library" || first.Version != "1.0.0" || first.License != "MIT" {
		t.Fatalf("component = %+v, want the registered identity", first)
	}
	if first.State != impl.ComponentActive || first.Vulnerabilities != 0 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("component = %+v, want a fresh active record", first)
	}
	mustRegisterComponent(t, c, "component-v-two", "library", "1.2.0", "MIT")
	mustRegisterComponent(t, c, "component-v-three", "library", "1.1.0", "MIT")
	for version, wantID := range map[string]string{
		"1.0.0": "component-v-one",
		"1.1.0": "component-v-three",
		"1.2.0": "component-v-two",
	} {
		stored, ok := c.LookupVersion("library", version)
		if !ok || stored.ComponentID != wantID || stored.Version != version {
			t.Fatalf("LookupVersion(%q) = %+v/%v, want %q", version, stored, ok, wantID)
		}
	}
	versions := c.Versions("library")
	if len(versions) != 3 || versions[0].Version != "1.0.0" || versions[1].Version != "1.1.0" || versions[2].Version != "1.2.0" {
		t.Fatalf("Versions = %+v, want ascending numeric order", versions)
	}
	if latest, ok := c.LatestVersion("library"); !ok || latest.Version != "1.2.0" || latest.ComponentID != "component-v-two" {
		t.Fatalf("LatestVersion = %+v/%v, want 1.2.0", latest, ok)
	}
	if got := c.VersionCount("library"); got != 3 {
		t.Fatalf("VersionCount = %d, want 3", got)
	}
	if got := c.ComponentCount(); got != 3 {
		t.Fatalf("ComponentCount = %d, want 3", got)
	}
	if got := c.NameCount(); got != 1 {
		t.Fatalf("NameCount = %d, want 1", got)
	}
	if stats := c.Stats(); stats.Registrations != 3 || stats.Components != 3 || stats.Names != 1 {
		t.Fatalf("stats = %+v, want three registrations under one name", stats)
	}
}

func TestUpdateComponentMovesVersionIndex(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-update", "library", "1.0.0", "MIT")
	updated, err := c.UpdateComponent("component-update", "2.0.0", "Apache-2.0")
	if err != nil {
		t.Fatalf("UpdateComponent: %v", err)
	}
	if updated.Version != "2.0.0" || updated.License != "Apache-2.0" || updated.Revision != 2 || updated.State != impl.ComponentActive {
		t.Fatalf("updated component = %+v, want version 2.0.0 at revision 2", updated)
	}
	if _, ok := c.LookupVersion("library", "1.0.0"); ok {
		t.Fatal("stale version is still present in the index")
	}
	if stored, ok := c.LookupVersion("library", "2.0.0"); !ok || stored.ComponentID != "component-update" {
		t.Fatalf("LookupVersion(2.0.0) = %+v/%v, want the updated component", stored, ok)
	}
	if latest, ok := c.LatestVersion("library"); !ok || latest.Version != "2.0.0" {
		t.Fatalf("LatestVersion = %+v/%v, want 2.0.0", latest, ok)
	}
	if versions := c.Versions("library"); len(versions) != 1 || versions[0].Version != "2.0.0" {
		t.Fatalf("Versions = %+v, want only the updated version", versions)
	}
	again, err := c.UpdateComponent("component-update", "2.0.0", "Apache-2.0")
	if err != nil {
		t.Fatalf("repeated UpdateComponent: %v", err)
	}
	if again.Revision != 2 {
		t.Fatalf("repeated update revision = %d, want 2", again.Revision)
	}
	if stats := c.Stats(); stats.Updates != 1 || stats.Registrations != 1 {
		t.Fatalf("stats = %+v, want exactly one effective update", stats)
	}
}

func TestDeregisterComponentRemovesFromIndex(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-drop", "library", "1.0.0", "MIT")
	if err := c.DeregisterComponent("component-drop"); err != nil {
		t.Fatalf("DeregisterComponent: %v", err)
	}
	if _, ok := c.Component("component-drop"); ok {
		t.Fatal("deregistered component is still reported as live")
	}
	if _, ok := c.LookupVersion("library", "1.0.0"); ok {
		t.Fatal("deregistered component is still present in the index")
	}
	if got := c.VersionCount("library"); got != 0 {
		t.Fatalf("VersionCount after deregister = %d, want 0", got)
	}
	if got := c.ComponentCount(); got != 0 {
		t.Fatalf("ComponentCount after deregister = %d, want 0", got)
	}
	if got := c.NameCount(); got != 0 {
		t.Fatalf("NameCount after deregister = %d, want 0", got)
	}
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-drop", Name: "library", Version: "1.0.0", License: "MIT"}); !errors.Is(err, impl.ErrComponentExists) {
		t.Fatalf("re-register over a tombstone error = %v, want ErrComponentExists", err)
	}
	replacement := mustRegisterComponent(t, c, "component-replacement", "library", "1.0.0", "MIT")
	if replacement.Revision != 3 || replacement.Version != "1.0.0" {
		t.Fatalf("replacement = %+v, want a fresh version at revision 3", replacement)
	}
	if got := c.ComponentCount(); got != 1 {
		t.Fatalf("ComponentCount after replacement = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Registrations != 2 || stats.Removals != 1 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want two registrations and one removal", stats)
	}
}

func TestRejectEmptyAndMalformedSpecs(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	badSpecs := []impl.ComponentSpec{
		{ComponentID: "", Name: "library", Version: "1.0.0", License: "MIT"},
		{ComponentID: "component", Name: "", Version: "1.0.0", License: "MIT"},
		{ComponentID: "component", Name: "library", Version: "", License: "MIT"},
		{ComponentID: "component", Name: "library", Version: "1.0.0", License: ""},
	}
	for _, spec := range badSpecs {
		if _, err := c.RegisterComponent(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterComponent(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	for _, version := range []string{"1.2", "1.2.x", "01.2.3", "1..3", "1.2.3.4", "1.-2.3"} {
		if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-bad", Name: "library", Version: version, License: "MIT"}); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterComponent(version %q) error = %v, want ErrInvalidArgument", version, err)
		}
	}
	mustRegisterComponent(t, c, "component-dup", "library", "1.0.0", "MIT")
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-dup", Name: "other", Version: "2.0.0", License: "MIT"}); !errors.Is(err, impl.ErrComponentExists) {
		t.Fatalf("duplicate component error = %v, want ErrComponentExists", err)
	}
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-other", Name: "library", Version: "1.0.0", License: "MIT"}); !errors.Is(err, impl.ErrVersionExists) {
		t.Fatalf("duplicate version error = %v, want ErrVersionExists", err)
	}
	if _, err := c.UpdateComponent("component-dup", "1.2", "MIT"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid update version error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.UpdateComponent("component-dup", "2.0.0", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty update licence error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.UpdateComponent("component-missing", "2.0.0", "MIT"); !errors.Is(err, impl.ErrComponentNotFound) {
		t.Fatalf("unknown update error = %v, want ErrComponentNotFound", err)
	}
	if err := c.DeregisterComponent("component-missing"); !errors.Is(err, impl.ErrComponentNotFound) {
		t.Fatalf("unknown deregister error = %v, want ErrComponentNotFound", err)
	}
	if _, ok := c.LookupVersion("library", "not-a-version"); ok {
		t.Fatal("invalid version unexpectedly resolved")
	}
	if versions := c.Versions("missing-library"); len(versions) != 0 {
		t.Fatalf("Versions(missing) = %+v, want none", versions)
	}
	if _, err := c.MarkVulnerable("component-dup", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty advisory error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.MarkVulnerable("component-missing", "advisory"); !errors.Is(err, impl.ErrComponentNotFound) {
		t.Fatalf("unknown mark error = %v, want ErrComponentNotFound", err)
	}
	if _, err := c.ResolveVulnerability("component-missing", "advisory"); !errors.Is(err, impl.ErrComponentNotFound) {
		t.Fatalf("unknown resolve error = %v, want ErrComponentNotFound", err)
	}
	if got := c.ComponentCount(); got != 1 {
		t.Fatalf("ComponentCount after rejected inputs = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Registrations != 1 || stats.Updates != 0 || stats.Removals != 0 || stats.Marked != 0 {
		t.Fatalf("stats = %+v, want one registration and no other changes", stats)
	}
}

func TestMarkAndResolveVulnerability(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-vuln", "library", "1.0.0", "MIT")
	marked, err := c.MarkVulnerable("component-vuln", "advisory-one")
	if err != nil {
		t.Fatalf("MarkVulnerable(first): %v", err)
	}
	if marked.Vulnerabilities != 1 || marked.Revision != 2 {
		t.Fatalf("marked component = %+v, want one advisory at revision 2", marked)
	}
	marked, err = c.MarkVulnerable("component-vuln", "advisory-two")
	if err != nil {
		t.Fatalf("MarkVulnerable(second): %v", err)
	}
	if marked.Vulnerabilities != 2 || marked.Revision != 3 {
		t.Fatalf("marked component = %+v, want two advisories at revision 3", marked)
	}
	if got := c.VulnerabilityCount("component-vuln"); got != 2 {
		t.Fatalf("VulnerabilityCount = %d, want 2", got)
	}
	if _, err := c.MarkVulnerable("component-vuln", "advisory-one"); !errors.Is(err, impl.ErrAdvisoryExists) {
		t.Fatalf("duplicate advisory error = %v, want ErrAdvisoryExists", err)
	}
	resolved, err := c.ResolveVulnerability("component-vuln", "advisory-one")
	if err != nil {
		t.Fatalf("ResolveVulnerability: %v", err)
	}
	if resolved.Vulnerabilities != 1 || resolved.Revision != 4 {
		t.Fatalf("resolved component = %+v, want one advisory at revision 4", resolved)
	}
	if _, err := c.ResolveVulnerability("component-vuln", "advisory-one"); !errors.Is(err, impl.ErrAdvisoryUnknown) {
		t.Fatalf("repeated resolve error = %v, want ErrAdvisoryUnknown", err)
	}
	if _, err := c.ResolveVulnerability("component-vuln", "advisory-missing"); !errors.Is(err, impl.ErrAdvisoryUnknown) {
		t.Fatalf("unknown advisory error = %v, want ErrAdvisoryUnknown", err)
	}
	if stats := c.Stats(); stats.Marked != 2 || stats.Resolved != 1 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two marks and one resolve", stats)
	}
}

func TestVulnerabilityCapacityStopsAtLimit(t *testing.T) {
	cfg := sbomTestConfig()
	cfg.MaxVulnerabilitiesPerComponent = 2
	c := impl.NewSBOMComponentCache(cfg)
	mustRegisterComponent(t, c, "component-vuln-cap", "library", "1.0.0", "MIT")
	if _, err := c.MarkVulnerable("component-vuln-cap", "advisory-a"); err != nil {
		t.Fatalf("MarkVulnerable(a): %v", err)
	}
	if _, err := c.MarkVulnerable("component-vuln-cap", "advisory-b"); err != nil {
		t.Fatalf("MarkVulnerable(b): %v", err)
	}
	if _, err := c.MarkVulnerable("component-vuln-cap", "advisory-c"); !errors.Is(err, impl.ErrVulnerabilityCapacity) {
		t.Fatalf("over-capacity mark error = %v, want ErrVulnerabilityCapacity", err)
	}
	if _, err := c.ResolveVulnerability("component-vuln-cap", "advisory-a"); err != nil {
		t.Fatalf("ResolveVulnerability: %v", err)
	}
	if _, err := c.MarkVulnerable("component-vuln-cap", "advisory-c"); err != nil {
		t.Fatalf("MarkVulnerable after resolve: %v", err)
	}
	if got := c.VulnerabilityCount("component-vuln-cap"); got != 2 {
		t.Fatalf("VulnerabilityCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Marked != 3 || stats.Resolved != 1 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want three marks and one resolve at revision 5", stats)
	}
}

func TestComponentCapacityStopsAtLimit(t *testing.T) {
	cfg := sbomTestConfig()
	cfg.MaxComponents = 3
	c := impl.NewSBOMComponentCache(cfg)
	mustRegisterComponent(t, c, "component-cap-a", "name-a", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-cap-b", "name-b", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-cap-c", "name-c", "1.0.0", "MIT")
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-cap-d", Name: "name-d", Version: "1.0.0", License: "MIT"}); !errors.Is(err, impl.ErrComponentCapacity) {
		t.Fatalf("over-capacity register error = %v, want ErrComponentCapacity", err)
	}
	if err := c.DeregisterComponent("component-cap-a"); err != nil {
		t.Fatalf("DeregisterComponent: %v", err)
	}
	if got := c.ComponentCount(); got != 2 {
		t.Fatalf("ComponentCount after deregister = %d, want 2", got)
	}
	mustRegisterComponent(t, c, "component-cap-d", "name-d", "1.0.0", "MIT")
	if got := c.ComponentCount(); got != 3 {
		t.Fatalf("ComponentCount after reinstall = %d, want 3", got)
	}
	if got := c.NameCount(); got != 3 {
		t.Fatalf("NameCount after reinstall = %d, want 3", got)
	}
	stats := c.Stats()
	if stats.Registrations != 4 || stats.Removals != 1 || stats.Components != 3 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want four registrations and one removal at revision 5", stats)
	}
}

func TestVersionCapacityStopsAtLimit(t *testing.T) {
	cfg := sbomTestConfig()
	cfg.MaxVersionsPerName = 2
	c := impl.NewSBOMComponentCache(cfg)
	mustRegisterComponent(t, c, "component-version-one", "library", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-version-two", "library", "2.0.0", "MIT")
	if _, err := c.RegisterComponent(impl.ComponentSpec{ComponentID: "component-version-three", Name: "library", Version: "3.0.0", License: "MIT"}); !errors.Is(err, impl.ErrVersionCapacity) {
		t.Fatalf("over-capacity version error = %v, want ErrVersionCapacity", err)
	}
	if err := c.DeregisterComponent("component-version-one"); err != nil {
		t.Fatalf("DeregisterComponent: %v", err)
	}
	if got := c.VersionCount("library"); got != 1 {
		t.Fatalf("VersionCount after deregister = %d, want 1", got)
	}
	mustRegisterComponent(t, c, "component-version-three", "library", "3.0.0", "MIT")
	if got := c.VersionCount("library"); got != 2 {
		t.Fatalf("VersionCount after reinstall = %d, want 2", got)
	}
	if latest, ok := c.LatestVersion("library"); !ok || latest.Version != "3.0.0" {
		t.Fatalf("LatestVersion = %+v/%v, want 3.0.0", latest, ok)
	}
	versions := c.Versions("library")
	if len(versions) != 2 || versions[0].Version != "2.0.0" || versions[1].Version != "3.0.0" {
		t.Fatalf("Versions = %+v, want 2.0.0 and 3.0.0", versions)
	}
	stats := c.Stats()
	if stats.Registrations != 3 || stats.Removals != 1 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want three registrations and one removal at revision 4", stats)
	}
}

func TestVersionOrderingIsNumeric(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-alpha-two", "alpha", "2.0.0", "MIT")
	mustRegisterComponent(t, c, "component-alpha-ten", "alpha", "10.0.0", "MIT")
	mustRegisterComponent(t, c, "component-alpha-one", "alpha", "1.5.3", "MIT")
	mustRegisterComponent(t, c, "component-beta", "beta", "1.0.0", "MIT")
	versions := c.Versions("alpha")
	if len(versions) != 3 || versions[0].Version != "1.5.3" || versions[1].Version != "2.0.0" || versions[2].Version != "10.0.0" {
		t.Fatalf("Versions(alpha) = %+v, want numeric ascending order", versions)
	}
	if latest, ok := c.LatestVersion("alpha"); !ok || latest.Version != "10.0.0" || latest.ComponentID != "component-alpha-ten" {
		t.Fatalf("LatestVersion(alpha) = %+v/%v, want 10.0.0", latest, ok)
	}
	if got := c.VersionCount("alpha"); got != 3 {
		t.Fatalf("VersionCount(alpha) = %d, want 3", got)
	}
	if got := c.NameCount(); got != 2 {
		t.Fatalf("NameCount = %d, want 2", got)
	}
	if stored, ok := c.LookupVersion("alpha", "10.0.0"); !ok || stored.ComponentID != "component-alpha-ten" {
		t.Fatalf("LookupVersion(10.0.0) = %+v/%v, want the ten component", stored, ok)
	}
}

func TestCompactReclaimsDeregisteredComponents(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-compact-one", "library", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-compact-two", "other", "1.0.0", "MIT")
	if err := c.DeregisterComponent("component-compact-one"); err != nil {
		t.Fatalf("DeregisterComponent: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedComponents != 0 || report.RemainingComponents != 1 || report.RemainingNames != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedComponents != 1 || report.RemainingComponents != 1 || report.RemainingNames != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want one component reclaimed", report)
	}
	if _, ok := c.Component("component-compact-one"); ok {
		t.Fatal("compaction kept the deregistered component")
	}
	reinstalled := mustRegisterComponent(t, c, "component-compact-one", "library", "1.0.0", "MIT")
	if reinstalled.Revision != 4 || reinstalled.Generation != 3 {
		t.Fatalf("reinstalled component = %+v, want revision 4 at generation 3", reinstalled)
	}
	if got := c.ComponentCount(); got != 2 {
		t.Fatalf("ComponentCount after reinstall = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedComponents != 1 || stats.Components != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two compactions and two live components", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedComponents != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesComponentCache(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	mustRegisterComponent(t, c, "component-snap-one", "library", "1.0.0", "MIT")
	mustRegisterComponent(t, c, "component-snap-two", "library", "2.0.0", "Apache-2.0")
	if _, err := c.MarkVulnerable("component-snap-one", "advisory-snap"); err != nil {
		t.Fatalf("MarkVulnerable: %v", err)
	}
	if _, err := c.UpdateComponent("component-snap-two", "2.0.0", "BSD-3-Clause"); err != nil {
		t.Fatalf("UpdateComponent: %v", err)
	}
	if err := c.DeregisterComponent("component-snap-two"); err != nil {
		t.Fatalf("DeregisterComponent: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewSBOMComponentCache(sbomTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.Revision(); got != 5 {
		t.Fatalf("restored revision = %d, want 5", got)
	}
	if got := restored.ComponentCount(); got != 1 {
		t.Fatalf("restored ComponentCount = %d, want 1", got)
	}
	if got := restored.NameCount(); got != 1 {
		t.Fatalf("restored NameCount = %d, want 1", got)
	}
	if got := restored.VersionCount("library"); got != 1 {
		t.Fatalf("restored VersionCount = %d, want 1", got)
	}
	if _, ok := restored.LookupVersion("library", "2.0.0"); ok {
		t.Fatal("restored index still contains the deregistered version")
	}
	first, ok := restored.Component("component-snap-one")
	if !ok || first.Version != "1.0.0" || first.License != "MIT" || first.Vulnerabilities != 1 || first.Revision != 3 || first.Generation != 1 {
		t.Fatalf("restored component = %+v/%v, want the snapshotted component", first, ok)
	}
	if _, ok := restored.Component("component-snap-two"); ok {
		t.Fatal("restored cache reports the deregistered component as live")
	}
	updated, err := restored.UpdateComponent("component-snap-one", "1.1.0", "MIT")
	if err != nil {
		t.Fatalf("UpdateComponent after restore: %v", err)
	}
	if updated.Revision != 6 || updated.Generation != 2 || updated.Version != "1.1.0" {
		t.Fatalf("updated component after restore = %+v, want revision 6 at generation 2", updated)
	}
	marked, err := restored.MarkVulnerable("component-snap-one", "advisory-second")
	if err != nil {
		t.Fatalf("MarkVulnerable after restore: %v", err)
	}
	if marked.Revision != 7 || marked.Vulnerabilities != 2 {
		t.Fatalf("marked component after restore = %+v, want two advisories at revision 7", marked)
	}
	if stored, ok := restored.LookupVersion("library", "1.1.0"); !ok || stored.ComponentID != "component-snap-one" {
		t.Fatalf("LookupVersion after restore = %+v/%v, want the updated component", stored, ok)
	}
	if _, ok := restored.LookupVersion("library", "1.0.0"); ok {
		t.Fatal("stale version survived the post-restore update")
	}
	versions := restored.Versions("library")
	if len(versions) != 1 || versions[0].Version != "1.1.0" || versions[0].Generation != 2 {
		t.Fatalf("Versions after restore = %+v, want only 1.1.0", versions)
	}
	stats := restored.Stats()
	if stats.Registrations != 2 || stats.Updates != 2 || stats.Removals != 1 || stats.Marked != 2 || stats.Revision != 7 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one update and one mark", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.ComponentCount(); got != 1 {
		t.Fatalf("ComponentCount after rejected restore = %d, want 1", got)
	}
	if got := restored.Revision(); got != 7 {
		t.Fatalf("revision after rejected restore = %d, want 7", got)
	}
	if stored, ok := restored.LookupVersion("library", "1.1.0"); !ok || stored.Version != "1.1.0" {
		t.Fatalf("version after rejected restore = %+v/%v, want 1.1.0", stored, ok)
	}
}

func TestConcurrentRegisterDistinctComponents(t *testing.T) {
	c := impl.NewSBOMComponentCache(sbomTestConfig())
	const count = 8
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			record, err := c.RegisterComponent(impl.ComponentSpec{
				ComponentID: fmt.Sprintf("component-concurrent-%d", index),
				Name:        fmt.Sprintf("library-concurrent-%d", index),
				Version:     "1.0.0",
				License:     "MIT",
			})
			if err != nil {
				failures <- fmt.Errorf("RegisterComponent(%d): %w", index, err)
				return
			}
			if record.State != impl.ComponentActive || record.Version != "1.0.0" {
				failures <- fmt.Errorf("registration %d = %+v", index, record)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent register: %v", err)
	}
	if got := c.ComponentCount(); got != count {
		t.Fatalf("ComponentCount = %d, want %d", got, count)
	}
	if got := c.NameCount(); got != count {
		t.Fatalf("NameCount = %d, want %d", got, count)
	}
	for i := 0; i < count; i++ {
		componentID := fmt.Sprintf("component-concurrent-%d", i)
		stored, ok := c.Component(componentID)
		if !ok || stored.State != impl.ComponentActive || stored.Generation != 1 {
			t.Fatalf("component %q = %+v/%v, want an active record", componentID, stored, ok)
		}
		version, ok := c.LookupVersion(fmt.Sprintf("library-concurrent-%d", i), "1.0.0")
		if !ok || version.ComponentID != componentID {
			t.Fatalf("version lookup %q = %+v/%v, want the registered component", componentID, version, ok)
		}
	}
	stats := c.Stats()
	if stats.Registrations != count || stats.Components != count || stats.Names != count || stats.Revision != count {
		t.Fatalf("stats = %+v, want %d registrations", stats, count)
	}
}
