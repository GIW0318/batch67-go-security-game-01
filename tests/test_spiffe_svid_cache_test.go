package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-spiffe-svid-cache"
)

func testBundleConfig() impl.BundleConfig {
	return impl.BundleConfig{
		MaxEntries:   8,
		SVIDTTL:      16,
		TrustDomains: 2,
		ExpireBudget: 4,
	}
}

func newIdentityBundle(t *testing.T, cfg impl.BundleConfig) *impl.IdentityBundle {
	t.Helper()
	return impl.NewIdentityBundle(cfg)
}

func registerWorkload(t *testing.T, bundle *impl.IdentityBundle, spiffeID string, selectors []string) impl.RegistrationRecord {
	t.Helper()
	record, err := bundle.Register(spiffeID, selectors)
	if err != nil {
		t.Fatalf("Register(%s, %+v): %v", spiffeID, selectors, err)
	}
	return record
}

func fetchSVID(t *testing.T, bundle *impl.IdentityBundle, spiffeID string, selectors []string) impl.SVIDRecord {
	t.Helper()
	record, err := bundle.Fetch(spiffeID, selectors)
	if err != nil {
		t.Fatalf("Fetch(%s, %+v): %v", spiffeID, selectors, err)
	}
	return record
}

func validateSVID(t *testing.T, bundle *impl.IdentityBundle, svidID string) impl.SVIDVerdict {
	t.Helper()
	verdict, err := bundle.Validate(svidID)
	if err != nil {
		t.Fatalf("Validate(%s): %v", svidID, err)
	}
	return verdict
}

func TestNewBundleStartsEmpty(t *testing.T) {
	cfg := testBundleConfig()
	bundle := newIdentityBundle(t, cfg)
	if got := bundle.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := bundle.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh bundle", got)
	}
	if got := bundle.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh bundle", got)
	}
	if got := bundle.RegistrationCount(); got != 0 {
		t.Fatalf("RegistrationCount() = %d, want no registrations", got)
	}
	if got := bundle.CachedCount(); got != 0 {
		t.Fatalf("CachedCount() = %d, want an empty cache", got)
	}
	if got := bundle.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want empty tables", got)
	}
	if _, ok := bundle.Registration("spiffe://td/web"); ok {
		t.Fatal("Registration reported a workload that was never registered")
	}
	if got := bundle.Registrations(); len(got) != 0 {
		t.Fatalf("Registrations() = %+v, want none", got)
	}
	if _, ok := bundle.SVID("svid-1"); ok {
		t.Fatal("SVID reported a document that was never issued")
	}
	if got := bundle.Domains(); len(got) != 0 {
		t.Fatalf("Domains() = %+v, want none", got)
	}
	stats := bundle.Stats()
	if stats.Entries != 0 || stats.Domains != 0 || stats.Cached != 0 || stats.Fetches != 0 || stats.Round != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty bundle at generation 1 and round 0", stats)
	}
	record := registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if record.EntryID != "spiffe://td/web" || record.TrustDomain != "td" || record.Path != "/web" || record.Round != 0 {
		t.Fatalf("Register = %+v, want the parsed workload identity", record)
	}
	if got := bundle.RegistrationCount(); got != 1 {
		t.Fatalf("RegistrationCount() = %d, want 1", got)
	}
	if got := bundle.Registrations(); len(got) != 1 || got[0] != "spiffe://td/web" {
		t.Fatalf("Registrations() = %+v, want the single workload", got)
	}
	if got := bundle.Domains(); len(got) != 1 || got[0] != "td" {
		t.Fatalf("Domains() = %+v, want td", got)
	}
	stored, ok := bundle.Registration("spiffe://td/web")
	if !ok || stored.TrustDomain != "td" || len(stored.Selectors) != 1 || stored.Selectors[0] != "sel-a" {
		t.Fatalf("Registration = %+v/%v, want the registered selectors", stored, ok)
	}
	if got := bundle.Match([]string{"sel-a"}); len(got) != 1 || got[0] != "spiffe://td/web" {
		t.Fatalf("Match(sel-a) = %+v, want the registered workload", got)
	}
	if stats := bundle.Stats(); stats.Entries != 1 || stats.Domains != 1 || stats.Registrations != 1 {
		t.Fatalf("Stats() = %+v, want one registration in one domain", stats)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	tight := impl.BundleConfig{MaxEntries: 2, SVIDTTL: 4, TrustDomains: 1, ExpireBudget: 1}
	if err := bundle.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := bundle.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := bundle.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	registerWorkload(t, bundle, "spiffe://td/api", []string{"sel-b"})
	if _, err := bundle.Register("spiffe://td/job", []string{"sel-c"}); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Register at the configured capacity = %v, want ErrEntryLimit", err)
	}
	if _, err := bundle.Register("spiffe://other/web", []string{"sel-a"}); !errors.Is(err, impl.ErrDomainLimit) {
		t.Fatalf("Register in a second domain = %v, want ErrDomainLimit", err)
	}
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if record.TrustDomain != "td" || record.ExpiresRound != 4 {
		t.Fatalf("Fetch = %+v, want an SVID for td expiring at round 4", record)
	}
	if got := bundle.RegistrationCount(); got != 2 {
		t.Fatalf("RegistrationCount() = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBundleConfig()
	bundle := newIdentityBundle(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BundleConfig
	}{
		{"zero entries", impl.BundleConfig{MaxEntries: 0, SVIDTTL: 2, TrustDomains: 2, ExpireBudget: 2}},
		{"negative lifetime", impl.BundleConfig{MaxEntries: 2, SVIDTTL: -1, TrustDomains: 2, ExpireBudget: 2}},
		{"zero domains", impl.BundleConfig{MaxEntries: 2, SVIDTTL: 2, TrustDomains: 0, ExpireBudget: 2}},
		{"negative expire budget", impl.BundleConfig{MaxEntries: 2, SVIDTTL: 2, TrustDomains: 2, ExpireBudget: -2}},
	}
	for _, testCase := range cases {
		if err := bundle.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := bundle.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := bundle.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	registerWorkload(t, bundle, "spiffe://td-one/web", []string{"sel-a"})
	registerWorkload(t, bundle, "spiffe://td-two/web", []string{"sel-b"})
	shrunk := cfg
	shrunk.MaxEntries = 1
	if err := bundle.Configure(shrunk); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the registration count = %v, want ErrInvalidArgument", err)
	}
	shrunk = cfg
	shrunk.TrustDomains = 1
	if err := bundle.Configure(shrunk); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the trust domain count = %v, want ErrInvalidArgument", err)
	}
	before := bundle.Generation()
	wider := cfg
	wider.MaxEntries = 12
	if err := bundle.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := bundle.Generation(); got != before+1 {
		t.Fatalf("Generation() = %d, want %d after one accepted configuration", got, before+1)
	}
}

func TestFetchIssuesAndReusesSVID(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if record.SVIDID == "" || record.EntryID != "spiffe://td/web" || record.TrustDomain != "td" {
		t.Fatalf("Fetch = %+v, want an SVID for the registration", record)
	}
	if record.IssuedRound != 0 || record.ExpiresRound != 16 || record.State != impl.SVIDLive {
		t.Fatalf("Fetch = %+v, want a live SVID expiring at round 16", record)
	}
	repeated := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if repeated.SVIDID != record.SVIDID {
		t.Fatalf("repeated Fetch = %+v, want the cached SVID %s", repeated, record.SVIDID)
	}
	if got := bundle.CachedCount(); got != 1 {
		t.Fatalf("CachedCount() = %d, want 1", got)
	}
	stored, ok := bundle.SVID(record.SVIDID)
	if !ok || stored.EntryID != record.EntryID || stored.State != impl.SVIDLive {
		t.Fatalf("SVID = %+v/%v, want the cached document", stored, ok)
	}
	stats := bundle.Stats()
	if stats.Fetches != 2 || stats.Hits != 1 || stats.Misses != 1 || stats.Issued != 1 || stats.Cached != 1 {
		t.Fatalf("Stats() = %+v, want one issue and one cache hit", stats)
	}
}

func TestSelectorMatching(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a", "sel-b"})
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	both := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a", "sel-b"})
	if both.SVIDID != record.SVIDID {
		t.Fatalf("Fetch with both selectors = %+v, want the same cached SVID", both)
	}
	if _, err := bundle.Fetch("spiffe://td/web", []string{"sel-c"}); !errors.Is(err, impl.ErrSelectorMismatch) {
		t.Fatalf("Fetch with a foreign selector = %v, want ErrSelectorMismatch", err)
	}
	if got := bundle.Match([]string{"sel-b"}); len(got) != 1 || got[0] != "spiffe://td/web" {
		t.Fatalf("Match(sel-b) = %+v, want the workload", got)
	}
	if got := bundle.Match([]string{"sel-a", "sel-c"}); len(got) != 0 {
		t.Fatalf("Match(sel-a, sel-c) = %+v, want no workload", got)
	}
	if got := bundle.Match(nil); len(got) != 0 {
		t.Fatalf("empty Match = %+v, want no workload", got)
	}
}

func TestRenewReplacesCachedSVID(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	original := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	renewed, err := bundle.Renew(original.SVIDID)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.SVIDID == original.SVIDID || renewed.EntryID != original.EntryID || renewed.ExpiresRound != 16 {
		t.Fatalf("Renew = %+v, want a fresh SVID for the same registration", renewed)
	}
	if _, ok := bundle.SVID(original.SVIDID); ok {
		t.Fatal("SVID reported the replaced document, want it gone")
	}
	if _, err := bundle.Validate(original.SVIDID); !errors.Is(err, impl.ErrSVIDUnknown) {
		t.Fatalf("Validate of the replaced SVID = %v, want ErrSVIDUnknown", err)
	}
	verdict := validateSVID(t, bundle, renewed.SVIDID)
	if !verdict.Accepted || verdict.Reason != impl.SVIDAccepted {
		t.Fatalf("Validate of the renewed SVID = %+v, want an acceptance", verdict)
	}
	if got := bundle.CachedCount(); got != 1 {
		t.Fatalf("CachedCount() = %d, want 1", got)
	}
	if stats := bundle.Stats(); stats.Issued != 2 || stats.Renewals != 1 {
		t.Fatalf("Stats() = %+v, want two issues and one renewal", stats)
	}
}

func TestValidateTracksRound(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	report, err := bundle.AdvanceRound(3)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if report.Round != 3 {
		t.Fatalf("AdvanceRound = %+v, want round 3", report)
	}
	verdict := validateSVID(t, bundle, record.SVIDID)
	if !verdict.Accepted || verdict.Round != 3 {
		t.Fatalf("Validate = %+v, want an acceptance at round 3", verdict)
	}
	if verdict.EntryID != record.EntryID || verdict.TrustDomain != "td" {
		t.Fatalf("Validate = %+v, want the registration reported", verdict)
	}
	if stats := bundle.Stats(); stats.Validations != 1 || stats.Accepted != 1 {
		t.Fatalf("Stats() = %+v, want one accepted validation", stats)
	}
}

func TestRegisterRejectsInvalid(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	cases := []struct {
		name      string
		spiffeID  string
		selectors []string
		want      error
	}{
		{"empty identity", "", []string{"sel-a"}, impl.ErrInvalidArgument},
		{"missing scheme", "td/web", []string{"sel-a"}, impl.ErrInvalidArgument},
		{"missing path", "spiffe://td", []string{"sel-a"}, impl.ErrInvalidArgument},
		{"empty path segment", "spiffe://td/", []string{"sel-a"}, impl.ErrInvalidArgument},
		{"empty selectors", "spiffe://td/web", nil, impl.ErrInvalidArgument},
		{"empty selector", "spiffe://td/web", []string{""}, impl.ErrInvalidArgument},
	}
	for _, testCase := range cases {
		if _, err := bundle.Register(testCase.spiffeID, testCase.selectors); !errors.Is(err, testCase.want) {
			t.Fatalf("Register(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := bundle.RegistrationCount(); got != 0 {
		t.Fatalf("RegistrationCount() after rejected registrations = %d, want 0", got)
	}
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if _, err := bundle.Register("spiffe://td/web", []string{"sel-b"}); !errors.Is(err, impl.ErrRegistrationExists) {
		t.Fatalf("duplicate Register = %v, want ErrRegistrationExists", err)
	}
	if got := bundle.RegistrationCount(); got != 1 {
		t.Fatalf("RegistrationCount() = %d, want 1", got)
	}
}

func TestFetchRejectsUnknownAndEmpty(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if _, err := bundle.Fetch("spiffe://td/api", []string{"sel-a"}); !errors.Is(err, impl.ErrRegistrationUnknown) {
		t.Fatalf("Fetch for an unknown workload = %v, want ErrRegistrationUnknown", err)
	}
	if _, err := bundle.Fetch("spiffe://td/web", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Fetch without selectors = %v, want ErrInvalidArgument", err)
	}
	if _, err := bundle.Deregister("spiffe://td/api"); !errors.Is(err, impl.ErrRegistrationUnknown) {
		t.Fatalf("Deregister of an unknown workload = %v, want ErrRegistrationUnknown", err)
	}
	if _, err := bundle.Validate("svid-x"); !errors.Is(err, impl.ErrSVIDUnknown) {
		t.Fatalf("Validate of an unknown SVID = %v, want ErrSVIDUnknown", err)
	}
	if _, err := bundle.Renew("svid-x"); !errors.Is(err, impl.ErrSVIDUnknown) {
		t.Fatalf("Renew of an unknown SVID = %v, want ErrSVIDUnknown", err)
	}
	if records, err := bundle.FetchBatch(nil); err != nil || len(records) != 0 {
		t.Fatalf("empty FetchBatch = %+v/%v, want no records and no error", records, err)
	}
	if got := bundle.CachedCount(); got != 0 {
		t.Fatalf("CachedCount() = %d, want an empty cache", got)
	}
}

func TestDomainLimitCapsTrustDomains(t *testing.T) {
	cfg := testBundleConfig()
	cfg.TrustDomains = 2
	bundle := newIdentityBundle(t, cfg)
	registerWorkload(t, bundle, "spiffe://td-one/web", []string{"sel-a"})
	registerWorkload(t, bundle, "spiffe://td-two/web", []string{"sel-a"})
	if _, err := bundle.Register("spiffe://td-three/web", []string{"sel-a"}); !errors.Is(err, impl.ErrDomainLimit) {
		t.Fatalf("Register in a third domain = %v, want ErrDomainLimit", err)
	}
	if got := bundle.Domains(); len(got) != 2 || got[0] != "td-one" || got[1] != "td-two" {
		t.Fatalf("Domains() = %+v, want the two used domains", got)
	}
	if got := bundle.RegistrationCount(); got != 2 {
		t.Fatalf("RegistrationCount() = %d, want 2", got)
	}
	if _, err := bundle.Fetch("spiffe://td-three/web", []string{"sel-a"}); !errors.Is(err, impl.ErrRegistrationUnknown) {
		t.Fatalf("Fetch in the rejected domain = %v, want ErrRegistrationUnknown", err)
	}
}

func TestEntryCapacityRejectsExtra(t *testing.T) {
	cfg := testBundleConfig()
	cfg.MaxEntries = 2
	bundle := newIdentityBundle(t, cfg)
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	registerWorkload(t, bundle, "spiffe://td/api", []string{"sel-b"})
	if _, err := bundle.Register("spiffe://td/job", []string{"sel-c"}); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Register beyond the entry capacity = %v, want ErrEntryLimit", err)
	}
	if got := bundle.RegistrationCount(); got != 2 {
		t.Fatalf("RegistrationCount() = %d, want 2", got)
	}
	fetchSVID(t, bundle, "spiffe://td/api", []string{"sel-b"})
	wider := cfg
	wider.MaxEntries = 3
	if err := bundle.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	registerWorkload(t, bundle, "spiffe://td/job", []string{"sel-c"})
	if got := bundle.RegistrationCount(); got != 3 {
		t.Fatalf("RegistrationCount() after widening = %d, want 3", got)
	}
}

func TestExpireBudgetPurgesStaleSVIDs(t *testing.T) {
	cfg := testBundleConfig()
	cfg.SVIDTTL = 2
	cfg.ExpireBudget = 2
	cfg.TrustDomains = 3
	bundle := newIdentityBundle(t, cfg)
	for i := 1; i <= 3; i++ {
		spiffeID := fmt.Sprintf("spiffe://td-%d/workload-%d", i, i)
		registerWorkload(t, bundle, spiffeID, []string{"sel-a"})
		fetchSVID(t, bundle, spiffeID, []string{"sel-a"})
	}
	if got := bundle.CachedCount(); got != 3 {
		t.Fatalf("CachedCount() = %d, want 3", got)
	}
	if _, err := bundle.AdvanceRound(3); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	first, err := bundle.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if first.Round != 3 || first.Examined != 2 || first.Expired != 2 || first.BudgetLeft != 0 {
		t.Fatalf("Expire = %+v, want two stale SVIDs removed", first)
	}
	if got := bundle.CachedCount(); got != 1 {
		t.Fatalf("CachedCount() after the first pass = %d, want 1", got)
	}
	second, err := bundle.Expire()
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if second.Examined != 1 || second.Expired != 1 || second.BudgetLeft != 1 {
		t.Fatalf("second Expire = %+v, want the last stale SVID removed", second)
	}
	if got := bundle.CachedCount(); got != 0 {
		t.Fatalf("CachedCount() after the passes = %d, want 0", got)
	}
	fresh := fetchSVID(t, bundle, "spiffe://td-1/workload-1", []string{"sel-a"})
	if fresh.IssuedRound != 3 || fresh.ExpiresRound != 5 {
		t.Fatalf("Fetch after the passes = %+v, want a fresh SVID issued at round 3", fresh)
	}
	if stats := bundle.Stats(); stats.Expired != 3 || stats.Issued != 4 {
		t.Fatalf("Stats() = %+v, want three expired and four issued", stats)
	}
}

func TestSnapshotRoundTripKeepsCache(t *testing.T) {
	cfg := testBundleConfig()
	bundle := newIdentityBundle(t, cfg)
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a", "sel-b"})
	registerWorkload(t, bundle, "spiffe://td/api", []string{"sel-c"})
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	if _, err := bundle.AdvanceRound(5); err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	data, err := bundle.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewIdentityBundle(impl.BundleConfig{MaxEntries: 1, SVIDTTL: 1, TrustDomains: 1, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got, want := fresh.Generation(), bundle.Generation(); got != want {
		t.Fatalf("Generation() after restore = %d, want %d", got, want)
	}
	if got := fresh.Round(); got != 5 {
		t.Fatalf("Round() after restore = %d, want 5", got)
	}
	if got := fresh.RegistrationCount(); got != 2 {
		t.Fatalf("RegistrationCount() after restore = %d, want 2", got)
	}
	if got := fresh.CachedCount(); got != 1 {
		t.Fatalf("CachedCount() after restore = %d, want 1", got)
	}
	stored, ok := fresh.SVID(record.SVIDID)
	if !ok || stored.EntryID != record.EntryID || stored.IssuedRound != 0 || stored.ExpiresRound != 16 || stored.State != impl.SVIDLive {
		t.Fatalf("SVID after restore = %+v/%v, want the live document", stored, ok)
	}
	registerWorkload(t, fresh, "spiffe://td/job", []string{"sel-d"})
	if got := fresh.RegistrationCount(); got != 3 {
		t.Fatalf("RegistrationCount() after another registration = %d, want 3", got)
	}
	stats := fresh.Stats()
	if stats.Entries != 3 || stats.Cached != 1 || stats.Round != 5 {
		t.Fatalf("Stats() after restore = %+v, want three registrations and one cached SVID", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	bundle := newIdentityBundle(t, testBundleConfig())
	registerWorkload(t, bundle, "spiffe://td/web", []string{"sel-a"})
	record := fetchSVID(t, bundle, "spiffe://td/web", []string{"sel-a"})
	good, err := bundle.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	live := bundle.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-svid-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := bundle.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := bundle.RegistrationCount(); got != 1 {
			t.Fatalf("RegistrationCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := bundle.CachedCount(); got != 1 {
			t.Fatalf("CachedCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := bundle.Generation(); got != live {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, live)
		}
		if verdict := validateSVID(t, bundle, record.SVIDID); !verdict.Accepted {
			t.Fatalf("Validate after rejected payload %d = %+v, want the live SVID", i, verdict)
		}
	}
	registerWorkload(t, bundle, "spiffe://td/api", []string{"sel-b"})
	if got := bundle.RegistrationCount(); got != 2 {
		t.Fatalf("RegistrationCount() after rejected payloads = %d, want 2", got)
	}
}

func TestParallelEntriesFetchSeparately(t *testing.T) {
	cfg := testBundleConfig()
	cfg.MaxEntries = 16
	cfg.TrustDomains = 8
	bundle := newIdentityBundle(t, cfg)
	for i := 0; i < 6; i++ {
		registerWorkload(t, bundle, fmt.Sprintf("spiffe://td-%d/workload-%d", i, i), []string{"sel-a"})
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	records := make([]impl.SVIDRecord, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			spiffeID := fmt.Sprintf("spiffe://td-%d/workload-%d", index, index)
			record, err := bundle.Fetch(spiffeID, []string{"sel-a"})
			if err != nil {
				failures <- fmt.Errorf("Fetch(%s): %w", spiffeID, err)
				return
			}
			records[index] = record
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel fetch: %v", err)
	}
	seen := make(map[string]struct{}, 6)
	for i := 0; i < 6; i++ {
		record := records[i]
		if record.SVIDID == "" || record.TrustDomain != fmt.Sprintf("td-%d", i) {
			t.Fatalf("record %d = %+v, want an SVID for its own domain", i, record)
		}
		if _, ok := seen[record.SVIDID]; ok {
			t.Fatalf("record %d reused an SVID identifier", i)
		}
		seen[record.SVIDID] = struct{}{}
	}
	if got := bundle.CachedCount(); got != 6 {
		t.Fatalf("CachedCount() = %d, want 6", got)
	}
	stats := bundle.Stats()
	if stats.Entries != 6 || stats.Cached != 6 || stats.Issued != 6 || stats.Hits != 0 {
		t.Fatalf("Stats() = %+v, want six independent SVIDs", stats)
	}
}
