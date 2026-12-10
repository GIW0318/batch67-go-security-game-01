package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ssh-hostkey-rotation"
)

func testHostKeyConfig() impl.HostKeyConfig {
	return impl.HostKeyConfig{
		MaxHosts:          8,
		KeysPerHost:       4,
		RetainGenerations: 2,
		EvictBudget:       4,
	}
}

func newHostKeyRegistry(t *testing.T, cfg impl.HostKeyConfig) *impl.HostKeyRegistry {
	t.Helper()
	return impl.NewHostKeyRegistry(cfg)
}

func learnHost(t *testing.T, registry *impl.HostKeyRegistry, host, fingerprint string) impl.HostKeyRecord {
	t.Helper()
	record, err := registry.LearnHost(host, fingerprint)
	if err != nil {
		t.Fatalf("LearnHost(%s): %v", host, err)
	}
	return record
}

func aliasHost(t *testing.T, registry *impl.HostKeyRegistry, host, alias string) {
	t.Helper()
	if err := registry.AliasHost(host, alias); err != nil {
		t.Fatalf("AliasHost(%s, %s): %v", host, alias, err)
	}
}

func rotateHost(t *testing.T, registry *impl.HostKeyRegistry, host, fingerprint string) impl.HostRotationReport {
	t.Helper()
	report, err := registry.RotateHost(host, fingerprint)
	if err != nil {
		t.Fatalf("RotateHost(%s, %s): %v", host, fingerprint, err)
	}
	return report
}

func beginHostRotation(t *testing.T, registry *impl.HostKeyRegistry, host, fingerprint string) impl.HostRotationTicket {
	t.Helper()
	ticket, err := registry.BeginRotation(host, fingerprint)
	if err != nil {
		t.Fatalf("BeginRotation(%s, %s): %v", host, fingerprint, err)
	}
	return ticket
}

func commitHostRotation(t *testing.T, registry *impl.HostKeyRegistry, ticketID string) impl.HostRotationReport {
	t.Helper()
	report, err := registry.CommitRotation(ticketID)
	if err != nil {
		t.Fatalf("CommitRotation(%s): %v", ticketID, err)
	}
	return report
}

func verifyHostKey(t *testing.T, registry *impl.HostKeyRegistry, host, fingerprint string) impl.HostVerifyVerdict {
	t.Helper()
	verdict, err := registry.VerifyHost(host, fingerprint)
	if err != nil {
		t.Fatalf("VerifyHost(%s, %s): %v", host, fingerprint, err)
	}
	return verdict
}

func verifyHostAlias(t *testing.T, registry *impl.HostKeyRegistry, alias, fingerprint string) impl.HostVerifyVerdict {
	t.Helper()
	verdict, err := registry.VerifyAlias(alias, fingerprint)
	if err != nil {
		t.Fatalf("VerifyAlias(%s, %s): %v", alias, fingerprint, err)
	}
	return verdict
}

func TestNewHostKeyRegistryStartsEmpty(t *testing.T) {
	cfg := testHostKeyConfig()
	registry := impl.NewHostKeyRegistry(cfg)
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh registry", got)
	}
	if got := registry.HostCount(); got != 0 {
		t.Fatalf("HostCount() = %d, want no hosts", got)
	}
	if got := registry.AliasCount(); got != 0 {
		t.Fatalf("AliasCount() = %d, want no aliases", got)
	}
	if got := registry.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty table", got)
	}
	if _, ok := registry.Host("web1"); ok {
		t.Fatal("Host reported a host that was never learned")
	}
	if got := registry.Hosts(); len(got) != 0 {
		t.Fatalf("Hosts() = %+v, want none", got)
	}
	if _, ok := registry.KeyRing("web1"); ok {
		t.Fatal("KeyRing reported a ring that was never opened")
	}
	if _, ok := registry.CurrentKey("web1"); ok {
		t.Fatal("CurrentKey reported a key that was never learned")
	}
	if _, ok := registry.Alias("alias-1"); ok {
		t.Fatal("Alias reported a binding that was never made")
	}
	if got := registry.Aliases(); len(got) != 0 {
		t.Fatalf("Aliases() = %+v, want none", got)
	}
	stats := registry.Stats()
	if stats.Hosts != 0 || stats.Keys != 0 || stats.Aliases != 0 || stats.Active != 0 || stats.Retired != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty registry at generation 1", stats)
	}
	record := learnHost(t, registry, "web1", "ed25519:k1")
	if record.Host != "web1" || record.Generation != 1 || record.Fingerprint != "ed25519:k1" || record.Keys != 1 || record.Aliases != 0 || record.Verifies != 0 {
		t.Fatalf("LearnHost = %+v, want one key at host generation 1", record)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() after the first host = %d, want 2", got)
	}
	key, ok := registry.CurrentKey("web1")
	if !ok || key.Fingerprint != "ed25519:k1" || key.Generation != 1 || key.State != impl.HostKeyActive {
		t.Fatalf("CurrentKey(web1) = %+v/%v, want the active first key", key, ok)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	tight := impl.HostKeyConfig{MaxHosts: 2, KeysPerHost: 2, RetainGenerations: 1, EvictBudget: 1}
	if err := registry.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := registry.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	learnHost(t, registry, "web1", "ed25519:k1")
	learnHost(t, registry, "web2", "ed25519:k2")
	if _, err := registry.LearnHost("web3", "ed25519:k3"); !errors.Is(err, impl.ErrHostLimit) {
		t.Fatalf("LearnHost beyond the configured capacity = %v, want ErrHostLimit", err)
	}
	if got := registry.HostCount(); got != 2 {
		t.Fatalf("HostCount() = %d, want the two accepted hosts", got)
	}
	verdict := verifyHostKey(t, registry, "web1", "ed25519:k1")
	if !verdict.Accepted || verdict.Reason != impl.HostKeyAccepted || verdict.Generation != 1 {
		t.Fatalf("VerifyHost = %+v, want an acceptance at host generation 1", verdict)
	}
	stats := registry.Stats()
	if stats.Hosts != 2 || stats.Keys != 2 || stats.Active != 2 || stats.Verifies != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two active hosts and one accepted check", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testHostKeyConfig()
	registry := impl.NewHostKeyRegistry(cfg)
	cases := []struct {
		name string
		cfg  impl.HostKeyConfig
	}{
		{"zero hosts", impl.HostKeyConfig{MaxHosts: 0, KeysPerHost: 2, RetainGenerations: 1, EvictBudget: 1}},
		{"negative hosts", impl.HostKeyConfig{MaxHosts: -2, KeysPerHost: 2, RetainGenerations: 1, EvictBudget: 1}},
		{"zero keys", impl.HostKeyConfig{MaxHosts: 2, KeysPerHost: 0, RetainGenerations: 1, EvictBudget: 1}},
		{"negative retain", impl.HostKeyConfig{MaxHosts: 2, KeysPerHost: 2, RetainGenerations: -1, EvictBudget: 1}},
		{"zero evict budget", impl.HostKeyConfig{MaxHosts: 2, KeysPerHost: 2, RetainGenerations: 1, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := registry.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := registry.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := registry.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxHosts = 12
	if err := registry.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := registry.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	learnHost(t, registry, "web1", "ed25519:k1")
	if got := registry.Generation(); got != 3 {
		t.Fatalf("Generation() after the first host = %d, want 3", got)
	}
}

func TestLearnHostAndAlias(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	first := learnHost(t, registry, "web1", "ed25519:k1")
	if first.Host != "web1" || first.Generation != 1 || first.Fingerprint != "ed25519:k1" || first.Keys != 1 {
		t.Fatalf("LearnHost(web1) = %+v, want one key at host generation 1", first)
	}
	aliasHost(t, registry, "web1", "alias-1")
	if got := registry.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one host and one alias", got)
	}
	learnHost(t, registry, "web2", "ed25519:k2")
	stored, ok := registry.Host("web1")
	if !ok || stored.Generation != 1 || stored.Fingerprint != "ed25519:k1" || stored.Keys != 1 || stored.Aliases != 1 || stored.Verifies != 0 {
		t.Fatalf("Host(web1) = %+v/%v, want one key and one alias at generation 1", stored, ok)
	}
	hosts := registry.Hosts()
	if len(hosts) != 2 || hosts[0].Host != "web1" || hosts[1].Host != "web2" {
		t.Fatalf("Hosts() = %+v, want web1 and web2 in host order", hosts)
	}
	view, ok := registry.Alias("alias-1")
	if !ok || view.Alias != "alias-1" || view.Host != "web1" || view.Generation != 1 || view.Fingerprint != "ed25519:k1" {
		t.Fatalf("Alias(alias-1) = %+v/%v, want the binding at host generation 1", view, ok)
	}
	aliases := registry.Aliases()
	if len(aliases) != 1 || aliases[0].Alias != "alias-1" {
		t.Fatalf("Aliases() = %+v, want alias-1 only", aliases)
	}
	if got := registry.AliasCount(); got != 1 {
		t.Fatalf("AliasCount() = %d, want 1", got)
	}
	stats := registry.Stats()
	if stats.Hosts != 2 || stats.Keys != 2 || stats.Aliases != 1 || stats.Active != 2 || stats.Retired != 0 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two hosts, two keys and one alias", stats)
	}
}

func TestVerifyActiveFingerprint(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	aliasHost(t, registry, "web1", "alias-1")
	verdict := verifyHostKey(t, registry, "web1", "ed25519:k1")
	if !verdict.Accepted || verdict.Reason != impl.HostKeyAccepted || verdict.Host != "web1" || verdict.Fingerprint != "ed25519:k1" || verdict.Generation != 1 || verdict.Alias != "" {
		t.Fatalf("VerifyHost = %+v, want an acceptance at host generation 1", verdict)
	}
	viaAlias := verifyHostAlias(t, registry, "alias-1", "ed25519:k1")
	if !viaAlias.Accepted || viaAlias.Reason != impl.HostKeyAccepted || viaAlias.Host != "web1" || viaAlias.Alias != "alias-1" || viaAlias.Generation != 1 {
		t.Fatalf("VerifyAlias = %+v, want an acceptance through the alias", viaAlias)
	}
	stored, ok := registry.Host("web1")
	if !ok || stored.Verifies != 2 || stored.Generation != 1 {
		t.Fatalf("Host(web1) = %+v/%v, want two accepted checks", stored, ok)
	}
	stats := registry.Stats()
	if stats.Verifies != 2 || stats.Failures != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two acceptances and no failures", stats)
	}
}

func TestRotateHostRetiresPreviousKey(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	report := rotateHost(t, registry, "web1", "ed25519:k2")
	if report.Host != "web1" || report.PreviousFingerprint != "ed25519:k1" || report.CurrentFingerprint != "ed25519:k2" {
		t.Fatalf("RotateHost = %+v, want k1 replaced by k2", report)
	}
	if report.PreviousGeneration != 1 || report.CurrentGeneration != 2 || report.Retired != 1 || report.Generation != 3 {
		t.Fatalf("RotateHost = %+v, want host generation 1 to 2 and registry generation 3", report)
	}
	stored, ok := registry.Host("web1")
	if !ok || stored.Generation != 2 || stored.Fingerprint != "ed25519:k2" || stored.Keys != 2 {
		t.Fatalf("Host(web1) = %+v/%v, want two keys at host generation 2", stored, ok)
	}
	ring, ok := registry.KeyRing("web1")
	if !ok || len(ring) != 2 {
		t.Fatalf("KeyRing(web1) = %+v/%v, want two keys", ring, ok)
	}
	if ring[0].Fingerprint != "ed25519:k2" || ring[0].Generation != 2 || ring[0].State != impl.HostKeyActive {
		t.Fatalf("KeyRing(web1)[0] = %+v, want the active second key first", ring[0])
	}
	if ring[1].Fingerprint != "ed25519:k1" || ring[1].Generation != 1 || ring[1].State != impl.HostKeyRetired {
		t.Fatalf("KeyRing(web1)[1] = %+v, want the retired first key", ring[1])
	}
	verdict := verifyHostKey(t, registry, "web1", "ed25519:k2")
	if !verdict.Accepted || verdict.Generation != 2 {
		t.Fatalf("VerifyHost on the current key = %+v, want an acceptance at generation 2", verdict)
	}
	stats := registry.Stats()
	if stats.Rotations != 1 || stats.Active != 1 || stats.Retired != 1 || stats.Keys != 2 || stats.Verifies != 1 {
		t.Fatalf("Stats() = %+v, want one rotation and one accepted check", stats)
	}
}

func TestTwoPhaseRotationCommit(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	ticket := beginHostRotation(t, registry, "web1", "ed25519:k2")
	if ticket.TicketID == "" || ticket.Host != "web1" || ticket.Fingerprint != "ed25519:k2" || ticket.BaseGeneration != 1 || ticket.Serial != 1 {
		t.Fatalf("BeginRotation = %+v, want a ticket against host generation 1", ticket)
	}
	if got := registry.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginRotation = %d, want 2", got)
	}
	report := commitHostRotation(t, registry, ticket.TicketID)
	if report.PreviousGeneration != 1 || report.CurrentGeneration != 2 || report.CurrentFingerprint != "ed25519:k2" || report.Generation != 3 {
		t.Fatalf("CommitRotation = %+v, want host generation 1 to 2 at registry generation 3", report)
	}
	verifyHostKey(t, registry, "web1", "ed25519:k2")
	second := beginHostRotation(t, registry, "web1", "ed25519:k3")
	if second.BaseGeneration != 2 || second.Serial != 2 {
		t.Fatalf("second BeginRotation = %+v, want a ticket against generation 2", second)
	}
	if err := registry.AbortRotation(second.TicketID); err != nil {
		t.Fatalf("AbortRotation: %v", err)
	}
	ring, ok := registry.KeyRing("web1")
	if !ok || len(ring) != 2 || ring[0].Fingerprint != "ed25519:k2" || ring[1].Fingerprint != "ed25519:k1" {
		t.Fatalf("KeyRing(web1) after the abort = %+v/%v, want the committed ring only", ring, ok)
	}
	stats := registry.Stats()
	if stats.Rotations != 1 || stats.Verifies != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one committed rotation", stats)
	}
}

func TestLearnAndAliasRejectInvalidInput(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	learnHost(t, registry, "web2", "ed25519:k2")
	aliasHost(t, registry, "web1", "alias-1")
	if _, err := registry.LearnHost("", "ed25519:k3"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LearnHost with an empty host = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.LearnHost("web3", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("LearnHost with an empty fingerprint = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.LearnHost("web1", "ed25519:k3"); !errors.Is(err, impl.ErrHostExists) {
		t.Fatalf("duplicate LearnHost = %v, want ErrHostExists", err)
	}
	if err := registry.AliasHost("", "alias-2"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AliasHost with an empty host = %v, want ErrInvalidArgument", err)
	}
	if err := registry.AliasHost("web1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AliasHost with an empty alias = %v, want ErrInvalidArgument", err)
	}
	if err := registry.AliasHost("web9", "alias-2"); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("AliasHost for an unknown host = %v, want ErrHostUnknown", err)
	}
	if err := registry.AliasHost("web2", "alias-1"); !errors.Is(err, impl.ErrAliasExists) {
		t.Fatalf("AliasHost over an existing alias = %v, want ErrAliasExists", err)
	}
	if got := registry.HostCount(); got != 2 {
		t.Fatalf("HostCount() = %d, want 2", got)
	}
	if got := registry.AliasCount(); got != 1 {
		t.Fatalf("AliasCount() = %d, want 1", got)
	}
	if got := registry.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after the two hosts and one alias", got)
	}
}

func TestVerifyRejectsUnknownInputs(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	if _, err := registry.VerifyHost("", "ed25519:k1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyHost with an empty host = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.VerifyHost("web1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyHost with an empty fingerprint = %v, want ErrInvalidArgument", err)
	}
	if _, err := registry.VerifyHost("web9", "ed25519:k1"); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("VerifyHost for an unknown host = %v, want ErrHostUnknown", err)
	}
	if _, err := registry.VerifyHost("web1", "ed25519:k9"); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("VerifyHost with an unknown fingerprint = %v, want ErrKeyUnknown", err)
	}
	if _, err := registry.VerifyAlias("alias-1", "ed25519:k1"); !errors.Is(err, impl.ErrAliasUnknown) {
		t.Fatalf("VerifyAlias for an unknown alias = %v, want ErrAliasUnknown", err)
	}
	if _, err := registry.VerifyAlias("", "ed25519:k1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyAlias with an empty alias = %v, want ErrInvalidArgument", err)
	}
	verdict := verifyHostKey(t, registry, "web1", "ed25519:k1")
	if !verdict.Accepted || verdict.Generation != 1 {
		t.Fatalf("VerifyHost after the rejections = %+v, want the first key accepted", verdict)
	}
	stats := registry.Stats()
	if stats.Verifies != 1 || stats.Hosts != 1 || stats.Keys != 1 {
		t.Fatalf("Stats() = %+v, want one accepted check on one host", stats)
	}
}

func TestForgetHostReleasesAliases(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	aliasHost(t, registry, "web1", "alias-1")
	learnHost(t, registry, "web2", "ed25519:k2")
	if _, err := registry.ForgetHost("web9"); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("ForgetHost for an unknown host = %v, want ErrHostUnknown", err)
	}
	removed, err := registry.ForgetHost("web1")
	if err != nil || !removed {
		t.Fatalf("ForgetHost(web1) = %v/%v, want a removal", removed, err)
	}
	if _, ok := registry.Host("web1"); ok {
		t.Fatal("Host(web1) after ForgetHost succeeded, want the record removed")
	}
	if _, ok := registry.Alias("alias-1"); ok {
		t.Fatal("Alias(alias-1) after ForgetHost succeeded, want the binding removed")
	}
	if _, err := registry.VerifyHost("web1", "ed25519:k1"); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("VerifyHost after the removal = %v, want ErrHostUnknown", err)
	}
	if _, err := registry.VerifyAlias("alias-1", "ed25519:k1"); !errors.Is(err, impl.ErrAliasUnknown) {
		t.Fatalf("VerifyAlias after the removal = %v, want ErrAliasUnknown", err)
	}
	if _, err := registry.ForgetHost("web1"); !errors.Is(err, impl.ErrHostUnknown) {
		t.Fatalf("repeated ForgetHost = %v, want ErrHostUnknown", err)
	}
	if got := registry.HostCount(); got != 1 {
		t.Fatalf("HostCount() = %d, want web2 only", got)
	}
	if got := registry.AliasCount(); got != 0 {
		t.Fatalf("AliasCount() = %d, want the alias released", got)
	}
	stats := registry.Stats()
	if stats.Hosts != 1 || stats.Keys != 1 || stats.Active != 1 || stats.Aliases != 0 {
		t.Fatalf("Stats() = %+v, want one remaining host and no aliases", stats)
	}
}

func TestHostCapacityRejectsExtraLearn(t *testing.T) {
	cfg := testHostKeyConfig()
	cfg.MaxHosts = 2
	registry := impl.NewHostKeyRegistry(cfg)
	learnHost(t, registry, "web1", "ed25519:k1")
	learnHost(t, registry, "web2", "ed25519:k2")
	if _, err := registry.LearnHost("web3", "ed25519:k3"); !errors.Is(err, impl.ErrHostLimit) {
		t.Fatalf("LearnHost beyond the host capacity = %v, want ErrHostLimit", err)
	}
	if got := registry.HostCount(); got != 2 {
		t.Fatalf("HostCount() after the rejected learn = %d, want 2", got)
	}
	verdict := verifyHostKey(t, registry, "web1", "ed25519:k1")
	if !verdict.Accepted {
		t.Fatalf("VerifyHost after the rejected learn = %+v, want an acceptance", verdict)
	}
	stats := registry.Stats()
	if stats.Hosts != 2 || stats.Keys != 2 || stats.Active != 2 || stats.Verifies != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want the two accepted hosts", stats)
	}
}

func TestKeyRingCapacityAndEvictionBudget(t *testing.T) {
	cfg := impl.HostKeyConfig{MaxHosts: 4, KeysPerHost: 4, RetainGenerations: 1, EvictBudget: 2}
	registry := impl.NewHostKeyRegistry(cfg)
	learnHost(t, registry, "web1", "ed25519:k1")
	rotateHost(t, registry, "web1", "ed25519:k2")
	rotateHost(t, registry, "web1", "ed25519:k3")
	rotateHost(t, registry, "web1", "ed25519:k4")
	if got := registry.Generation(); got != 5 {
		t.Fatalf("Generation() after three rotations = %d, want 5", got)
	}
	if _, err := registry.RotateHost("web1", "ed25519:k5"); !errors.Is(err, impl.ErrRingFull) {
		t.Fatalf("RotateHost beyond the key ring capacity = %v, want ErrRingFull", err)
	}
	if got := registry.Generation(); got != 5 {
		t.Fatalf("Generation() after the rejected rotation = %d, want 5", got)
	}
	report, err := registry.EvictRetired()
	if err != nil {
		t.Fatalf("EvictRetired: %v", err)
	}
	if report.Examined != 2 || report.Evicted != 2 || report.BudgetLeft != 0 || report.Generation != 6 {
		t.Fatalf("EvictRetired = %+v, want two older retired keys evicted at generation 6", report)
	}
	ring, ok := registry.KeyRing("web1")
	if !ok || len(ring) != 2 || ring[0].Fingerprint != "ed25519:k4" || ring[1].Fingerprint != "ed25519:k3" {
		t.Fatalf("KeyRing(web1) after eviction = %+v/%v, want the active k4 and retired k3", ring, ok)
	}
	empty, err := registry.EvictRetired()
	if err != nil {
		t.Fatalf("empty EvictRetired: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != 2 || empty.Generation != 6 {
		t.Fatalf("empty EvictRetired = %+v, want no change at generation 6", empty)
	}
	stats := registry.Stats()
	if stats.Keys != 2 || stats.Active != 1 || stats.Retired != 1 || stats.Rotations != 3 || stats.Evictions != 2 {
		t.Fatalf("Stats() = %+v, want three rotations and two evictions", stats)
	}
}

func TestSnapshotRoundTripKeepsHostKeys(t *testing.T) {
	cfg := testHostKeyConfig()
	registry := impl.NewHostKeyRegistry(cfg)
	learnHost(t, registry, "web1", "ed25519:k1")
	rotateHost(t, registry, "web1", "ed25519:k2")
	aliasHost(t, registry, "web1", "alias-1")
	learnHost(t, registry, "web2", "ed25519:k2")
	data, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHostKeyRegistry(impl.HostKeyConfig{MaxHosts: 1, KeysPerHost: 1, RetainGenerations: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 5 {
		t.Fatalf("Generation() after restore = %d, want 5", got)
	}
	if got := fresh.HostCount(); got != 2 {
		t.Fatalf("HostCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Host("web1")
	if !ok || stored.Generation != 2 || stored.Fingerprint != "ed25519:k2" || stored.Keys != 2 || stored.Aliases != 1 {
		t.Fatalf("Host(web1) after restore = %+v/%v, want the rotated record at generation 2", stored, ok)
	}
	ring, ok := fresh.KeyRing("web1")
	if !ok || len(ring) != 2 || ring[0].Fingerprint != "ed25519:k2" || ring[1].Fingerprint != "ed25519:k1" {
		t.Fatalf("KeyRing(web1) after restore = %+v/%v, want both keys", ring, ok)
	}
	view, ok := fresh.Alias("alias-1")
	if !ok || view.Host != "web1" || view.Generation != 2 || view.Fingerprint != "ed25519:k2" {
		t.Fatalf("Alias(alias-1) after restore = %+v/%v, want the current generation", view, ok)
	}
	verdict := verifyHostKey(t, fresh, "web1", "ed25519:k2")
	if !verdict.Accepted || verdict.Generation != 2 {
		t.Fatalf("VerifyHost after restore = %+v, want an acceptance at generation 2", verdict)
	}
	learnHost(t, fresh, "web3", "ed25519:k3")
	stats := fresh.Stats()
	if stats.Hosts != 3 || stats.Keys != 4 || stats.Active != 3 || stats.Aliases != 1 || stats.Verifies != 1 {
		t.Fatalf("Stats() after restore and the new host = %+v, want three hosts and one check", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	registry := newHostKeyRegistry(t, testHostKeyConfig())
	learnHost(t, registry, "web1", "ed25519:k1")
	verifyHostKey(t, registry, "web1", "ed25519:k1")
	good, err := registry.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-host-key-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := registry.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		stored, ok := registry.Host("web1")
		if !ok || stored.Fingerprint != "ed25519:k1" || stored.Generation != 1 || stored.Verifies != 1 {
			t.Fatalf("Host(web1) after rejected payload %d = %+v/%v, want the live record", index, stored, ok)
		}
		if got := registry.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
	}
	learnHost(t, registry, "web2", "ed25519:k2")
	stats := registry.Stats()
	if stats.Hosts != 2 || stats.Keys != 2 || stats.Verifies != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live state untouched", stats)
	}
}

func TestParallelHostsLearnAndVerify(t *testing.T) {
	cfg := testHostKeyConfig()
	cfg.MaxHosts = 16
	registry := impl.NewHostKeyRegistry(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			host := fmt.Sprintf("web-%d", position)
			fingerprint := fmt.Sprintf("ed25519:k%d", position)
			if _, err := registry.LearnHost(host, fingerprint); err != nil {
				failures <- fmt.Errorf("LearnHost(%s): %w", host, err)
				return
			}
			verdict, err := registry.VerifyHost(host, fingerprint)
			if err != nil {
				failures <- fmt.Errorf("VerifyHost(%s): %w", host, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("VerifyHost(%s) = %+v, want an acceptance", host, verdict)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel host: %v", err)
	}
	if got := registry.HostCount(); got != 6 {
		t.Fatalf("HostCount() = %d, want six independent hosts", got)
	}
	for index := 0; index < 6; index++ {
		host := fmt.Sprintf("web-%d", index)
		stored, ok := registry.Host(host)
		if !ok || stored.Generation != 1 || stored.Fingerprint != fmt.Sprintf("ed25519:k%d", index) || stored.Verifies != 1 {
			t.Fatalf("Host(%s) = %+v/%v, want one accepted check at generation 1", host, stored, ok)
		}
	}
	stats := registry.Stats()
	if stats.Hosts != 6 || stats.Keys != 6 || stats.Active != 6 || stats.Verifies != 6 || stats.Failures != 0 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent hosts and checks", stats)
	}
}
