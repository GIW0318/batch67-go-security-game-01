package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-port-knock-sequence"
)

func testKnockConfig() impl.KnockConfig {
	return impl.KnockConfig{
		MaxSessions: 16,
		SequenceLen: 3,
		KnockTTL:    4,
	}
}

func newKnockGate(t *testing.T, cfg impl.KnockConfig) *impl.KnockGate {
	t.Helper()
	return impl.NewKnockGate(cfg)
}

func knockStep(t *testing.T, gate *impl.KnockGate, source, step string) impl.KnockState {
	t.Helper()
	state, err := gate.Knock(source, step)
	if err != nil {
		t.Fatalf("Knock(%s, %s): %v", source, step, err)
	}
	return state
}

func beginOpen(t *testing.T, gate *impl.KnockGate, source string) impl.OpenIntent {
	t.Helper()
	intent, err := gate.BeginOpen(source)
	if err != nil {
		t.Fatalf("BeginOpen(%s): %v", source, err)
	}
	return intent
}

func commitOpen(t *testing.T, gate *impl.KnockGate, source string) impl.KnockPass {
	t.Helper()
	pass, err := gate.CommitOpen(source)
	if err != nil {
		t.Fatalf("CommitOpen(%s): %v", source, err)
	}
	return pass
}

func TestNewKnockGateStartsEmpty(t *testing.T) {
	cfg := testKnockConfig()
	gate := newKnockGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.SessionCount(); got != 0 {
		t.Fatalf("SessionCount() = %d, want 0", got)
	}
	if got := gate.IntentCount(); got != 0 {
		t.Fatalf("IntentCount() = %d, want 0", got)
	}
	if got := gate.PassCount(); got != 0 {
		t.Fatalf("PassCount() = %d, want 0", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want 0", got)
	}
	if _, ok := gate.Session("198.51.100.7"); ok {
		t.Fatal("Session reported a source that was never knocked")
	}
	if got := gate.Sessions(); len(got) != 0 {
		t.Fatalf("Sessions() = %+v, want none", got)
	}
	if got := gate.Watermark("198.51.100.7"); got != 0 {
		t.Fatalf("Watermark() = %d, want 0 for an unknown source", got)
	}
	if got := gate.Steps("198.51.100.7"); len(got) != 0 {
		t.Fatalf("Steps() = %+v, want none for an unknown source", got)
	}
	if gate.Complete("198.51.100.7") {
		t.Fatal("Complete reported an unknown source as complete")
	}
	if got := gate.SequenceGeneration("198.51.100.7"); got != 0 {
		t.Fatalf("SequenceGeneration() = %d, want 0 for an unknown source", got)
	}
	if got := gate.Intents(); len(got) != 0 {
		t.Fatalf("Intents() = %+v, want none", got)
	}
	if got := gate.Passes(); len(got) != 0 {
		t.Fatalf("Passes() = %+v, want none", got)
	}
	if gate.Allowed("198.51.100.7") {
		t.Fatal("Allowed reported an unknown source as released")
	}
	stats := gate.Stats()
	if stats.Sessions != 0 || stats.Knocks != 0 || stats.Passes != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	state := knockStep(t, gate, "198.51.100.7", "step-1")
	if state.Source != "198.51.100.7" || state.Step != "step-1" || state.Watermark != 1 {
		t.Fatalf("Knock = %+v, want the first step accepted for the source", state)
	}
	if state.Complete || state.SequenceGeneration != 0 || state.Round != 0 {
		t.Fatalf("Knock = %+v, want an incomplete sequence at generation 0 in round 0", state)
	}
	if state.Revision != 1 || state.Generation != 1 {
		t.Fatalf("Knock = %+v, want revision 1 and generation 1", state)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want the source enrolled by the first knock", got)
	}
}

func TestConfigureAppliesWiderBounds(t *testing.T) {
	cfg := testKnockConfig()
	cfg.MaxSessions = 2
	cfg.SequenceLen = 2
	cfg.KnockTTL = 2
	gate := newKnockGate(t, cfg)
	knockStep(t, gate, "198.51.100.1", "step-1")
	knockStep(t, gate, "198.51.100.2", "step-1")
	wider := cfg
	wider.MaxSessions = 8
	wider.SequenceLen = 3
	wider.KnockTTL = 4
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3 after one accepted configuration", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	knockStep(t, gate, "198.51.100.3", "step-1")
	for index := 4; index <= 8; index++ {
		knockStep(t, gate, fmt.Sprintf("198.51.100.%d", index), "step-1")
	}
	if got := gate.SessionCount(); got != 8 {
		t.Fatalf("SessionCount() = %d, want the eight sources the widened cap allows", got)
	}
	if _, err := gate.Knock("198.51.100.9", "step-1"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Knock beyond the widened cap = %v, want ErrSessionLimit", err)
	}
	if got := gate.Watermark("198.51.100.3"); got != 1 {
		t.Fatalf("Watermark() = %d, want 1", got)
	}
	if got := gate.Revision(); got != 9 {
		t.Fatalf("Revision() = %d, want 9", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testKnockConfig()
	cfg.MaxSessions = 2
	cfg.SequenceLen = 2
	cfg.KnockTTL = 2
	gate := newKnockGate(t, cfg)
	knockStep(t, gate, "198.51.100.1", "step-1")
	knockStep(t, gate, "198.51.100.2", "step-1")
	cases := []struct {
		name string
		cfg  impl.KnockConfig
	}{
		{"zero sessions", impl.KnockConfig{MaxSessions: 0, SequenceLen: 2, KnockTTL: 2}},
		{"zero sequence", impl.KnockConfig{MaxSessions: 2, SequenceLen: 0, KnockTTL: 2}},
		{"negative ttl", impl.KnockConfig{MaxSessions: 2, SequenceLen: 2, KnockTTL: -1}},
		{"cap below the held sessions", impl.KnockConfig{MaxSessions: 1, SequenceLen: 2, KnockTTL: 2}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := gate.Revision(); got != 2 {
		t.Fatalf("Revision() after rejected configurations = %d, want 2", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestKnockSequenceAndRelease(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	first := knockStep(t, gate, "198.51.100.7", "step-1")
	if first.Watermark != 1 || first.Revision != 1 || first.Complete {
		t.Fatalf("Knock = %+v, want watermark 1 at revision 1", first)
	}
	second := knockStep(t, gate, "198.51.100.7", "step-2")
	if second.Watermark != 2 || second.Revision != 2 {
		t.Fatalf("Knock = %+v, want watermark 2 at revision 2", second)
	}
	third := knockStep(t, gate, "198.51.100.7", "step-3")
	if third.Watermark != 3 || third.Complete != true || third.Revision != 3 {
		t.Fatalf("Knock = %+v, want a complete sequence at revision 3", third)
	}
	steps := gate.Steps("198.51.100.7")
	if len(steps) != 3 || steps[0] != "step-1" || steps[1] != "step-2" || steps[2] != "step-3" {
		t.Fatalf("Steps() = %+v, want the three steps in arrival order", steps)
	}
	if !gate.Complete("198.51.100.7") {
		t.Fatal("Complete() = false, want a complete sequence")
	}
	intent := beginOpen(t, gate, "198.51.100.7")
	if intent.IntentID != "intent-1" || intent.Source != "198.51.100.7" || intent.Watermark != 3 {
		t.Fatalf("BeginOpen = %+v, want intent-1 for the complete sequence", intent)
	}
	if intent.Round != 0 || intent.ExpiresRound != 4 || intent.SequenceGeneration != 0 {
		t.Fatalf("BeginOpen = %+v, want an intent from round 0 expiring in round 4", intent)
	}
	if intent.Revision != 4 || intent.Generation != 1 {
		t.Fatalf("BeginOpen = %+v, want revision 4 and generation 1", intent)
	}
	if got := gate.IntentCount(); got != 1 {
		t.Fatalf("IntentCount() = %d, want 1", got)
	}
	pass := commitOpen(t, gate, "198.51.100.7")
	if pass.PassID != "pass-1" || pass.Source != "198.51.100.7" || pass.StepCount != 3 {
		t.Fatalf("CommitOpen = %+v, want pass-1 for the three step sequence", pass)
	}
	if pass.Round != 0 || pass.Revision != 5 || pass.Generation != 2 {
		t.Fatalf("CommitOpen = %+v, want revision 5 and generation 2", pass)
	}
	if got := gate.PassCount(); got != 1 {
		t.Fatalf("PassCount() = %d, want 1", got)
	}
	if got := gate.IntentCount(); got != 0 {
		t.Fatalf("IntentCount() = %d, want the intent closed", got)
	}
	if !gate.Allowed("198.51.100.7") {
		t.Fatal("Allowed() = false, want the source released")
	}
	passes := gate.Passes()
	if len(passes) != 1 || passes[0].PassID != "pass-1" {
		t.Fatalf("Passes() = %+v, want pass-1", passes)
	}
	stats := gate.Stats()
	if stats.Knocks != 3 || stats.Opened != 1 || stats.Committed != 1 || stats.Passes != 1 || stats.Intents != 0 {
		t.Fatalf("Stats() = %+v, want three knocks, one open and one release", stats)
	}
}

func TestExpireClearsSequenceAndIntent(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	knockStep(t, gate, "198.51.100.7", "step-1")
	knockStep(t, gate, "198.51.100.7", "step-2")
	knockStep(t, gate, "198.51.100.7", "step-3")
	beginOpen(t, gate, "198.51.100.7")
	if err := gate.Expire("198.51.100.7"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if got := gate.Watermark("198.51.100.7"); got != 0 {
		t.Fatalf("Watermark() = %d, want the sequence cleared", got)
	}
	if got := gate.Steps("198.51.100.7"); len(got) != 0 {
		t.Fatalf("Steps() = %+v, want the steps dropped", got)
	}
	if gate.Complete("198.51.100.7") {
		t.Fatal("Complete() = true, want the sequence invalidated")
	}
	if got := gate.SequenceGeneration("198.51.100.7"); got != 1 {
		t.Fatalf("SequenceGeneration() = %d, want the generation advanced", got)
	}
	if gate.Allowed("198.51.100.7") {
		t.Fatal("Allowed() = true, want no release for an expired sequence")
	}
	if got := gate.Revision(); got != 5 {
		t.Fatalf("Revision() = %d, want 5", got)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
	if err := gate.AbortOpen("198.51.100.7"); err != nil {
		t.Fatalf("AbortOpen: %v", err)
	}
	if got := gate.IntentCount(); got != 0 {
		t.Fatalf("IntentCount() = %d, want 0", got)
	}
	restarted := knockStep(t, gate, "198.51.100.7", "step-1")
	if restarted.Watermark != 1 || restarted.Revision != 7 {
		t.Fatalf("Knock after the expiry = %+v, want watermark 1 at revision 7", restarted)
	}
	stats := gate.Stats()
	if stats.Expired != 1 || stats.Aborted != 1 || stats.Knocks != 4 {
		t.Fatalf("Stats() = %+v, want one expiry, one abort and four knocks", stats)
	}
}

func TestKnockRejectsBrokenOrder(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	knockStep(t, gate, "198.51.100.7", "step-1")
	knockStep(t, gate, "198.51.100.7", "step-2")
	if _, err := gate.Knock("198.51.100.7", "step-1"); !errors.Is(err, impl.ErrKnockOrder) {
		t.Fatalf("repeated step = %v, want ErrKnockOrder", err)
	}
	knockStep(t, gate, "198.51.100.7", "step-3")
	if _, err := gate.Knock("198.51.100.7", "step-4"); !errors.Is(err, impl.ErrKnockComplete) {
		t.Fatalf("step after a complete sequence = %v, want ErrKnockComplete", err)
	}
	if _, err := gate.Knock("", "step-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Knock with an empty source = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Knock("198.51.100.7", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Knock with an empty step = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Watermark("198.51.100.7"); got != 3 {
		t.Fatalf("Watermark() = %d, want 3", got)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := gate.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
}

func TestBeginAndCommitRejectStagedMisuse(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	if _, err := gate.BeginOpen("198.51.100.7"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("BeginOpen for an unknown source = %v, want ErrSessionMissing", err)
	}
	knockStep(t, gate, "198.51.100.7", "step-1")
	knockStep(t, gate, "198.51.100.7", "step-2")
	if _, err := gate.BeginOpen("198.51.100.7"); !errors.Is(err, impl.ErrSequenceIncomplete) {
		t.Fatalf("BeginOpen before the sequence is complete = %v, want ErrSequenceIncomplete", err)
	}
	knockStep(t, gate, "198.51.100.7", "step-3")
	if _, err := gate.BeginOpen("198.51.100.7"); err != nil {
		t.Fatalf("BeginOpen: %v", err)
	}
	if _, err := gate.BeginOpen("198.51.100.7"); !errors.Is(err, impl.ErrIntentExists) {
		t.Fatalf("second BeginOpen = %v, want ErrIntentExists", err)
	}
	if err := gate.AbortOpen("198.51.100.8"); !errors.Is(err, impl.ErrIntentMissing) {
		t.Fatalf("AbortOpen for an unknown source = %v, want ErrIntentMissing", err)
	}
	if _, err := gate.CommitOpen("198.51.100.7"); err != nil {
		t.Fatalf("CommitOpen: %v", err)
	}
	if _, err := gate.BeginOpen("198.51.100.9"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("BeginOpen for another unknown source = %v, want ErrSessionMissing", err)
	}
	if got := gate.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if got := gate.PassCount(); got != 1 {
		t.Fatalf("PassCount() = %d, want 1", got)
	}
}

func TestCommitRejectsMissingIntent(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	if _, err := gate.CommitOpen("198.51.100.7"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("CommitOpen for an unknown source = %v, want ErrSessionMissing", err)
	}
	knockStep(t, gate, "198.51.100.7", "step-1")
	if _, err := gate.CommitOpen("198.51.100.7"); !errors.Is(err, impl.ErrIntentMissing) {
		t.Fatalf("CommitOpen without an intent = %v, want ErrIntentMissing", err)
	}
	if err := gate.AbortOpen("198.51.100.7"); !errors.Is(err, impl.ErrIntentMissing) {
		t.Fatalf("AbortOpen without an intent = %v, want ErrIntentMissing", err)
	}
	if got := gate.Stats().Rejected; got != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", got)
	}
	if got := gate.SessionCount(); got != 1 {
		t.Fatalf("SessionCount() = %d, want 1", got)
	}
}

func TestKnockRejectsInvalidAndCompleteInput(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	if _, err := gate.Knock("", "step-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Knock with an empty source = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Knock("198.51.100.7", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Knock with an empty step = %v, want ErrInvalidArgument", err)
	}
	for _, step := range []string{"step-1", "step-2", "step-3"} {
		knockStep(t, gate, "198.51.100.7", step)
	}
	if _, err := gate.Knock("198.51.100.7", "step-4"); !errors.Is(err, impl.ErrKnockComplete) {
		t.Fatalf("Knock after completion = %v, want ErrKnockComplete", err)
	}
	if _, err := gate.AdvanceRound(0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.AdvanceRound(-2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AdvanceRound(-2) = %v, want ErrInvalidArgument", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 5 || stats.Knocks != 3 || stats.Sessions != 1 {
		t.Fatalf("Stats() = %+v, want three knocks and five rejections", stats)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
}

func TestExpireAndAbortRejectInvalidTargets(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	if err := gate.Expire("198.51.100.7"); !errors.Is(err, impl.ErrSessionMissing) {
		t.Fatalf("Expire for an unknown source = %v, want ErrSessionMissing", err)
	}
	if err := gate.Expire(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Expire with an empty source = %v, want ErrInvalidArgument", err)
	}
	if err := gate.AbortOpen(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AbortOpen with an empty source = %v, want ErrInvalidArgument", err)
	}
	stats := gate.Stats()
	if stats.Rejected != 3 || stats.Sessions != 0 {
		t.Fatalf("Stats() = %+v, want three rejections and no session", stats)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want rejected calls to leave it at 0", got)
	}
}

func TestSessionCapacityIsEnforced(t *testing.T) {
	cfg := testKnockConfig()
	cfg.MaxSessions = 3
	cfg.SequenceLen = 2
	gate := newKnockGate(t, cfg)
	for index := 0; index < 3; index++ {
		knockStep(t, gate, fmt.Sprintf("198.51.100.%d", index+1), "step-1")
	}
	if got := gate.SessionCount(); got != 3 {
		t.Fatalf("SessionCount() = %d, want 3", got)
	}
	if _, err := gate.Knock("198.51.100.9", "step-1"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("Knock beyond the session cap = %v, want ErrSessionLimit", err)
	}
	if got := gate.SessionCount(); got != 3 {
		t.Fatalf("SessionCount() = %d, want 3", got)
	}
	if got := gate.Watermark("198.51.100.1"); got != 1 {
		t.Fatalf("Watermark() = %d, want 1", got)
	}
	if got := gate.Stats().Rejected; got != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", got)
	}
}

func TestRoundSweepCountsInvalidatedSequences(t *testing.T) {
	cfg := testKnockConfig()
	cfg.MaxSessions = 64
	cfg.SequenceLen = 2
	cfg.KnockTTL = 3
	gate := newKnockGate(t, cfg)
	for index := 0; index < 10; index++ {
		source := fmt.Sprintf("198.51.100.%d", index+1)
		knockStep(t, gate, source, "step-1")
		knockStep(t, gate, source, "step-2")
	}
	if got := gate.Revision(); got != 20 {
		t.Fatalf("Revision() = %d, want 20 after twenty knocks", got)
	}
	first, err := gate.AdvanceRound(2)
	if err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	if first.Current != 2 || first.Expired != 0 || first.Revision != 21 || first.Generation != 1 {
		t.Fatalf("AdvanceRound(2) = %+v, want no invalidation at round 2", first)
	}
	second, err := gate.AdvanceRound(1)
	if err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	if second.Current != 3 || second.Expired != 10 || second.Revision != 22 || second.Generation != 2 {
		t.Fatalf("AdvanceRound(1) = %+v, want ten invalidated sequences at round 3", second)
	}
	stats := gate.Stats()
	if stats.Expired != 10 || stats.Sessions != 10 || stats.Knocks != 20 {
		t.Fatalf("Stats() = %+v, want ten invalidated sequences over ten sessions", stats)
	}
	if got := gate.Round(); got != 3 {
		t.Fatalf("Round() = %d, want 3", got)
	}
}

func TestSnapshotRoundTripKeepsSequencesAndPasses(t *testing.T) {
	cfg := testKnockConfig()
	gate := newKnockGate(t, cfg)
	knockStep(t, gate, "198.51.100.1", "step-1")
	knockStep(t, gate, "198.51.100.1", "step-2")
	for _, step := range []string{"step-1", "step-2", "step-3"} {
		knockStep(t, gate, "198.51.100.2", step)
	}
	beginOpen(t, gate, "198.51.100.2")
	commitOpen(t, gate, "198.51.100.2")
	for _, step := range []string{"step-1", "step-2", "step-3"} {
		knockStep(t, gate, "198.51.100.3", step)
	}
	beginOpen(t, gate, "198.51.100.3")
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewKnockGate(impl.KnockConfig{MaxSessions: 1, SequenceLen: 1, KnockTTL: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.SessionCount(); got != 3 {
		t.Fatalf("SessionCount() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 11 {
		t.Fatalf("Revision() after restore = %d, want 11", got)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.IntentCount(); got != 1 {
		t.Fatalf("IntentCount() after restore = %d, want 1", got)
	}
	if got := fresh.PassCount(); got != 1 {
		t.Fatalf("PassCount() after restore = %d, want 1", got)
	}
	if got := fresh.Watermark("198.51.100.1"); got != 2 {
		t.Fatalf("Watermark(198.51.100.1) after restore = %d, want 2", got)
	}
	steps := fresh.Steps("198.51.100.1")
	if len(steps) != 2 || steps[0] != "step-1" || steps[1] != "step-2" {
		t.Fatalf("Steps(198.51.100.1) after restore = %+v, want the saved steps", steps)
	}
	intents := fresh.Intents()
	if len(intents) != 1 || intents[0].Source != "198.51.100.3" || intents[0].Watermark != 3 || intents[0].ExpiresRound != 4 {
		t.Fatalf("Intents() after restore = %+v, want the saved intent", intents)
	}
	passes := fresh.Passes()
	if len(passes) != 1 || passes[0].PassID != "pass-1" || passes[0].Source != "198.51.100.2" || passes[0].StepCount != 3 {
		t.Fatalf("Passes() after restore = %+v, want pass-1", passes)
	}
	stats := fresh.Stats()
	if stats.Knocks != 8 || stats.Opened != 2 || stats.Committed != 1 || stats.Passes != 1 {
		t.Fatalf("Stats() after restore = %+v, want the saved counters", stats)
	}
	second := commitOpen(t, fresh, "198.51.100.3")
	if second.PassID != "pass-2" || second.Revision != 12 || second.Generation != 3 {
		t.Fatalf("CommitOpen after restore = %+v, want pass-2 at revision 12", second)
	}
	if !fresh.Allowed("198.51.100.3") {
		t.Fatal("Allowed(198.51.100.3) = false, want the restored intent released")
	}
	for _, step := range []string{"step-1", "step-2", "step-3"} {
		knockStep(t, fresh, "198.51.100.4", step)
	}
	beginOpen(t, fresh, "198.51.100.4")
	third := commitOpen(t, fresh, "198.51.100.4")
	if third.PassID != "pass-3" || third.Revision != 17 || third.Generation != 4 {
		t.Fatalf("CommitOpen after restore = %+v, want pass-3 at revision 17 and generation 4", third)
	}
	if got := fresh.PassCount(); got != 3 {
		t.Fatalf("PassCount() after restore = %d, want 3", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newKnockGate(t, testKnockConfig())
	for _, step := range []string{"step-1", "step-2", "step-3"} {
		knockStep(t, gate, "198.51.100.7", step)
	}
	beginOpen(t, gate, "198.51.100.7")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-port-knock-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if got := gate.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", index, got)
		}
		if got := gate.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.SessionCount(); got != 1 {
			t.Fatalf("SessionCount() after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.IntentCount(); got != 1 {
			t.Fatalf("IntentCount() after rejected payload %d = %d, want 1", index, got)
		}
		if got := gate.Watermark("198.51.100.7"); got != 3 {
			t.Fatalf("Watermark() after rejected payload %d = %d, want 3", index, got)
		}
	}
	if got := gate.Stats().Rejected; got != 0 {
		t.Fatalf("Stats().Rejected = %d, want unreadable payloads to stay out of the business counters", got)
	}
	pass := commitOpen(t, gate, "198.51.100.7")
	if pass.Revision != 5 || pass.Generation != 2 {
		t.Fatalf("CommitOpen after rejected payloads = %+v, want revision 5 and generation 2", pass)
	}
}

func TestParallelSourcesKnockAndRelease(t *testing.T) {
	cfg := testKnockConfig()
	cfg.MaxSessions = 16
	gate := newKnockGate(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(sourceIndex int) {
			defer wg.Done()
			source := fmt.Sprintf("198.51.100.%d", sourceIndex+1)
			for _, step := range []string{"step-1", "step-2", "step-3"} {
				if _, err := gate.Knock(source, step); err != nil {
					failures <- fmt.Errorf("Knock(%s, %s): %w", source, step, err)
					return
				}
			}
			if _, err := gate.BeginOpen(source); err != nil {
				failures <- fmt.Errorf("BeginOpen(%s): %w", source, err)
				return
			}
			if _, err := gate.CommitOpen(source); err != nil {
				failures <- fmt.Errorf("CommitOpen(%s): %w", source, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel source: %v", err)
	}
	if got := gate.SessionCount(); got != 6 {
		t.Fatalf("SessionCount() = %d, want 6", got)
	}
	if got := gate.PassCount(); got != 6 {
		t.Fatalf("PassCount() = %d, want 6", got)
	}
	if got := gate.IntentCount(); got != 0 {
		t.Fatalf("IntentCount() = %d, want every intent committed", got)
	}
	if got := gate.Revision(); got != 30 {
		t.Fatalf("Revision() = %d, want 30", got)
	}
	if got := gate.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7", got)
	}
	audit, err := gate.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if audit.Sessions != 6 || audit.Intents != 0 || audit.Passes != 6 || audit.Mismatched != 0 {
		t.Fatalf("Reconcile = %+v, want six released sources and no mismatch", audit)
	}
	if audit.Bytes <= 0 || audit.Bytes != gate.ResidentBytes() {
		t.Fatalf("Reconcile bytes = %d, want a positive size equal to ResidentBytes() %d", audit.Bytes, gate.ResidentBytes())
	}
	if audit.Revision != 30 || audit.Generation != 7 {
		t.Fatalf("Reconcile = %+v, want the live counters", audit)
	}
	for index := 0; index < 6; index++ {
		source := fmt.Sprintf("198.51.100.%d", index+1)
		if !gate.Allowed(source) {
			t.Fatalf("Allowed(%s) = false, want the source released", source)
		}
	}
}
