package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-infra-feature-flag-bucketing"
)

func testFlagConfig() impl.FlagConfig {
	return impl.FlagConfig{
		Buckets:        100,
		MaxAssignments: 32,
		MaxGroups:      4,
		CompactBudget:  4,
	}
}

func newBucketer(t *testing.T, cfg impl.FlagConfig) *impl.FlagBucketer {
	t.Helper()
	bucketer := impl.NewFlagBucketer(cfg)
	if bucketer == nil {
		t.Fatal("NewFlagBucketer returned nil")
	}
	return bucketer
}

func defineFlagGroup(t *testing.T, bucketer *impl.FlagBucketer, groupID string) {
	t.Helper()
	if err := bucketer.DefineGroup(groupID); err != nil {
		t.Fatalf("DefineGroup(%s): %v", groupID, err)
	}
}

func recordAttribution(t *testing.T, bucketer *impl.FlagBucketer, key, group string) impl.Assignment {
	t.Helper()
	assignment, err := bucketer.Record(key, group)
	if err != nil {
		t.Fatalf("Record(%s, %s): %v", key, group, err)
	}
	return assignment
}

func evalKey(t *testing.T, bucketer *impl.FlagBucketer, key string) impl.Evaluation {
	t.Helper()
	evaluation, err := bucketer.Eval(key)
	if err != nil {
		t.Fatalf("Eval(%s): %v", key, err)
	}
	return evaluation
}

func TestNewBucketerStartsEmpty(t *testing.T) {
	cfg := testFlagConfig()
	bucketer := newBucketer(t, cfg)
	if got := bucketer.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := bucketer.Version(); got != 1 {
		t.Fatalf("Version() = %d, want 1 for a fresh bucketer", got)
	}
	if got := bucketer.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh bucketer", got)
	}
	if got := bucketer.GroupCount(); got != 0 {
		t.Fatalf("GroupCount() = %d, want no groups", got)
	}
	if got := bucketer.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want no attributions", got)
	}
	if got := bucketer.RetiredCount(); got != 0 {
		t.Fatalf("RetiredCount() = %d, want no retired attributions", got)
	}
	if got := bucketer.Groups(); len(got) != 0 {
		t.Fatalf("Groups() = %+v, want no groups", got)
	}
	if _, ok := bucketer.Group("group-a"); ok {
		t.Fatal("Group reported a group that was never defined")
	}
	if _, ok := bucketer.Lookup("user-7"); ok {
		t.Fatal("Lookup reported an attribution that was never recorded")
	}
	if got := bucketer.Assignments(); len(got) != 0 {
		t.Fatalf("Assignments() = %+v, want no attributions", got)
	}
	if got := bucketer.BucketView(); len(got) != 0 {
		t.Fatalf("BucketView() = %+v, want no attributions", got)
	}
	stats := bucketer.Stats()
	if stats.Groups != 0 || stats.Assignments != 0 || stats.Retired != 0 || stats.Pending != 0 || stats.Version != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty bucketer at version 1", stats)
	}
	audit, err := bucketer.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !audit.Consistent || audit.Groups != 0 || audit.Assignments != 0 || audit.Version != 1 {
		t.Fatalf("Audit() = %+v, want a consistent empty bucketer", audit)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	cfg := testFlagConfig()
	bucketer := newBucketer(t, cfg)
	wider := cfg
	wider.Buckets = 200
	wider.MaxAssignments = 64
	wider.MaxGroups = 8
	wider.CompactBudget = 8
	if err := bucketer.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := bucketer.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := bucketer.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	defineFlagGroup(t, bucketer, "group-a")
	if got := bucketer.GroupCount(); got != 1 {
		t.Fatalf("GroupCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFlagConfig()
	bucketer := newBucketer(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FlagConfig
	}{
		{"zero buckets", impl.FlagConfig{Buckets: 0, MaxAssignments: 8, MaxGroups: 2, CompactBudget: 2}},
		{"negative assignments", impl.FlagConfig{Buckets: 10, MaxAssignments: -1, MaxGroups: 2, CompactBudget: 2}},
		{"zero groups", impl.FlagConfig{Buckets: 10, MaxAssignments: 8, MaxGroups: 0, CompactBudget: 2}},
		{"zero compact budget", impl.FlagConfig{Buckets: 10, MaxAssignments: 8, MaxGroups: 2, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := bucketer.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := bucketer.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := bucketer.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestDefineGroupAndEvaluateKey(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	defineFlagGroup(t, bucketer, "group-a")
	defineFlagGroup(t, bucketer, "group-b")
	if got := bucketer.Groups(); len(got) != 2 || got[0].GroupID != "group-a" || got[1].GroupID != "group-b" {
		t.Fatalf("Groups() = %+v, want group-a and group-b in order", got)
	}
	definition, ok := bucketer.Group("group-b")
	if !ok || definition.GroupID != "group-b" {
		t.Fatalf("Group(group-b) = %+v/%v, want the registered group", definition, ok)
	}
	evaluation := evalKey(t, bucketer, "user-7")
	if evaluation.Key != "user-7" || evaluation.Version != 1 || evaluation.Recorded {
		t.Fatalf("Eval(user-7) = %+v, want an unrecorded decision for version 1", evaluation)
	}
	if evaluation.Group != "group-a" && evaluation.Group != "group-b" {
		t.Fatalf("Eval(user-7).Group = %q, want a registered group", evaluation.Group)
	}
	if evaluation.Bucket < 0 || evaluation.Bucket >= 100 {
		t.Fatalf("Eval(user-7).Bucket = %d, want a bucket below 100", evaluation.Bucket)
	}
	stats := bucketer.Stats()
	if stats.Groups != 2 || stats.Evaluations != 1 || stats.Recorded != 0 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two groups and one decision at generation 3", stats)
	}
}

func TestEvalStaysStableWithinVersion(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	defineFlagGroup(t, bucketer, "group-a")
	defineFlagGroup(t, bucketer, "group-b")
	first := evalKey(t, bucketer, "user-7")
	second := evalKey(t, bucketer, "user-7")
	if first.Group != second.Group || first.Bucket != second.Bucket {
		t.Fatalf("repeated Eval(user-7) = %+v then %+v, want the same decision", first, second)
	}
	recorded := recordAttribution(t, bucketer, "user-7", "group-b")
	if recorded.Group != "group-b" || recorded.Version != 1 || recorded.Revision != 1 {
		t.Fatalf("Record(user-7, group-b) = %+v, want version 1 at revision 1", recorded)
	}
	after := evalKey(t, bucketer, "user-7")
	if after.Group != "group-b" || !after.Recorded || after.Version != 1 {
		t.Fatalf("Eval(user-7) after the record = %+v, want the recorded group", after)
	}
	if got := bucketer.AssignmentCount(); got != 1 {
		t.Fatalf("AssignmentCount() = %d, want 1", got)
	}
}

func TestRecordAttributesKey(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	defineFlagGroup(t, bucketer, "group-a")
	defineFlagGroup(t, bucketer, "group-b")
	assignment := recordAttribution(t, bucketer, "user-7", "group-b")
	if assignment.Key != "user-7" || assignment.Group != "group-b" || assignment.Version != 1 || assignment.Revision != 1 {
		t.Fatalf("Record = %+v, want user-7 in group-b at revision 1", assignment)
	}
	if assignment.Bucket < 0 || assignment.Bucket >= 100 {
		t.Fatalf("Record.Bucket = %d, want a bucket below 100", assignment.Bucket)
	}
	stored, ok := bucketer.Lookup("user-7")
	if !ok || stored.Group != "group-b" || stored.Version != 1 {
		t.Fatalf("Lookup(user-7) = %+v/%v, want the recorded attribution", stored, ok)
	}
	assignments := bucketer.Assignments()
	if len(assignments) != 1 || assignments[0].Key != "user-7" || assignments[0].Group != "group-b" {
		t.Fatalf("Assignments() = %+v, want the recorded attribution", assignments)
	}
	view := bucketer.BucketView()
	if len(view) != 1 || view[0].Key != "user-7" || view[0].Group != "group-b" {
		t.Fatalf("BucketView() = %+v, want the recorded attribution", view)
	}
	stats := bucketer.Stats()
	if stats.Assignments != 1 || stats.Recorded != 1 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one recorded attribution at generation 4", stats)
	}
}

func TestRotateRetiresPreviousVersion(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	defineFlagGroup(t, bucketer, "group-a")
	defineFlagGroup(t, bucketer, "group-b")
	recordAttribution(t, bucketer, "user-7", "group-b")
	report, err := bucketer.Rotate(2)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if report.Previous != 1 || report.Version != 2 || report.Retired != 1 {
		t.Fatalf("Rotate = %+v, want version 1 to 2 with one retired attribution", report)
	}
	if got := bucketer.Version(); got != 2 {
		t.Fatalf("Version() = %d, want 2", got)
	}
	if got := bucketer.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want no attribution in version 2", got)
	}
	if got := bucketer.RetiredCount(); got != 1 {
		t.Fatalf("RetiredCount() = %d, want the version 1 attribution", got)
	}
	if _, ok := bucketer.Lookup("user-7"); ok {
		t.Fatal("Lookup(user-7) after the rotation reported an attribution of the earlier version")
	}
	after := evalKey(t, bucketer, "user-7")
	if after.Version != 2 || after.Recorded {
		t.Fatalf("Eval(user-7) after the rotation = %+v, want a fresh version 2 decision", after)
	}
	stats := bucketer.Stats()
	if stats.Rotations != 1 || stats.Assignments != 0 || stats.Retired != 1 || stats.Version != 2 {
		t.Fatalf("Stats() = %+v, want one rotation with one retired attribution", stats)
	}
}

func TestRecordRejectsInvalidAttribution(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	if _, err := bucketer.Record("", "group-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Record with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := bucketer.Record("user-7", "group-x"); !errors.Is(err, impl.ErrGroupUndefined) {
		t.Fatalf("Record with an unknown group = %v, want ErrGroupUndefined", err)
	}
	defineFlagGroup(t, bucketer, "group-a")
	recordAttribution(t, bucketer, "user-7", "group-a")
	if _, err := bucketer.Record("user-8", "group-a"); err != nil {
		t.Fatalf("Record(user-8): %v", err)
	}
	stats := bucketer.Stats()
	if stats.Rejected != 2 || stats.Assignments != 2 || stats.Assignments != bucketer.AssignmentCount() {
		t.Fatalf("Stats() = %+v, want two rejections and two attributions", stats)
	}
}

func TestEvalRejectsUnusableKey(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	if _, err := bucketer.Eval(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Eval with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := bucketer.Eval("user-7"); !errors.Is(err, impl.ErrGroupUndefined) {
		t.Fatalf("Eval without a group = %v, want ErrGroupUndefined", err)
	}
	defineFlagGroup(t, bucketer, "group-a")
	evaluation := evalKey(t, bucketer, "user-7")
	if evaluation.Group != "group-a" || evaluation.Version != 1 {
		t.Fatalf("Eval(user-7) = %+v, want group-a in version 1", evaluation)
	}
	stats := bucketer.Stats()
	if stats.Rejected != 2 || stats.Evaluations != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one decision", stats)
	}
}

func TestCommitRejectsUnknownTicket(t *testing.T) {
	bucketer := newBucketer(t, testFlagConfig())
	defineFlagGroup(t, bucketer, "group-a")
	if _, err := bucketer.CommitRecord(impl.RecordTicket{Sequence: 99, Key: "user-7", Group: "group-a", Version: 1}); !errors.Is(err, impl.ErrTicketMissing) {
		t.Fatalf("CommitRecord with an unknown ticket = %v, want ErrTicketMissing", err)
	}
	if got := bucketer.AssignmentCount(); got != 0 {
		t.Fatalf("AssignmentCount() = %d, want no attribution after a rejected commit", got)
	}
	if _, err := bucketer.CommitRecord(impl.RecordTicket{Sequence: 100, Key: "user-7", Group: "group-a", Version: 2}); !errors.Is(err, impl.ErrTicketMissing) && !errors.Is(err, impl.ErrTicketStale) {
		t.Fatalf("CommitRecord with an unknown ticket for another version = %v, want a ticket error", err)
	}
	stats := bucketer.Stats()
	if stats.Rejected != 2 || stats.Recorded != 0 {
		t.Fatalf("Stats() = %+v, want two rejections and no recording", stats)
	}
}

func TestAttributionCapacityQuota(t *testing.T) {
	cfg := testFlagConfig()
	cfg.MaxAssignments = 2
	bucketer := newBucketer(t, cfg)
	defineFlagGroup(t, bucketer, "group-a")
	defineFlagGroup(t, bucketer, "group-b")
	recordAttribution(t, bucketer, "user-1", "group-a")
	recordAttribution(t, bucketer, "user-2", "group-b")
	if _, err := bucketer.Record("user-3", "group-a"); !errors.Is(err, impl.ErrAssignmentLimit) {
		t.Fatalf("Record beyond the attribution ceiling = %v, want ErrAssignmentLimit", err)
	}
	if got := bucketer.AssignmentCount(); got != 2 {
		t.Fatalf("AssignmentCount() = %d, want the two accepted attributions", got)
	}
	stats := bucketer.Stats()
	if stats.Rejected != 1 || stats.Recorded != 2 {
		t.Fatalf("Stats() = %+v, want two recordings and one rejection", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testFlagConfig()
	cfg.CompactBudget = 2
	bucketer := newBucketer(t, cfg)
	defineFlagGroup(t, bucketer, "group-a")
	recordAttribution(t, bucketer, "user-1", "group-a")
	recordAttribution(t, bucketer, "user-2", "group-a")
	recordAttribution(t, bucketer, "user-3", "group-a")
	if _, err := bucketer.Rotate(2); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	first, err := bucketer.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("first Compact = %+v, want two of three retired attributions dropped", first)
	}
	if got := bucketer.RetiredCount(); got != 1 {
		t.Fatalf("RetiredCount() = %d, want 1", got)
	}
	second, err := bucketer.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Examined != 1 || second.Dropped != 1 || second.Remaining != 0 {
		t.Fatalf("second Compact = %+v, want the last retired attribution dropped", second)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("Compact generations = %d then %d, want the second pass to advance", first.Generation, second.Generation)
	}
	empty, err := bucketer.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.BudgetLeft != cfg.CompactBudget || empty.Generation != second.Generation {
		t.Fatalf("empty Compact = %+v, want no change", empty)
	}
}

func TestSnapshotRoundTripKeepsAttributions(t *testing.T) {
	cfg := testFlagConfig()
	bucketer := newBucketer(t, cfg)
	defineFlagGroup(t, bucketer, "group-a")
	recordAttribution(t, bucketer, "user-1", "group-a")
	recordAttribution(t, bucketer, "user-2", "group-a")
	data, err := bucketer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFlagBucketer(impl.FlagConfig{
		Buckets:        10,
		MaxAssignments: 4,
		MaxGroups:      1,
		CompactBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Version(); got != 1 {
		t.Fatalf("Version() after restore = %d, want 1", got)
	}
	if got := fresh.AssignmentCount(); got != 2 {
		t.Fatalf("AssignmentCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Lookup("user-2")
	if !ok || stored.Group != "group-a" || stored.Revision != 2 {
		t.Fatalf("Lookup(user-2) after restore = %+v/%v, want the second recorded attribution", stored, ok)
	}
	third := recordAttribution(t, fresh, "user-3", "group-a")
	if third.Revision != 3 || third.Version != 1 {
		t.Fatalf("Record after restore = %+v, want revision 3 in version 1", third)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	cfg := testFlagConfig()
	bucketer := newBucketer(t, cfg)
	defineFlagGroup(t, bucketer, "group-a")
	recordAttribution(t, bucketer, "user-7", "group-a")
	good, err := bucketer.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-bucketer-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := bucketer.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := bucketer.AssignmentCount(); got != 1 {
			t.Fatalf("AssignmentCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := bucketer.Version(); got != 1 {
			t.Fatalf("Version() after rejected payload %d = %d, want 1", i, got)
		}
		if got := bucketer.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", i, got)
		}
	}
	recordAttribution(t, bucketer, "user-8", "group-a")
	if got := bucketer.AssignmentCount(); got != 2 {
		t.Fatalf("AssignmentCount() after the rejected payloads = %d, want 2", got)
	}
}

func TestParallelKeysRecordSeparately(t *testing.T) {
	cfg := testFlagConfig()
	cfg.MaxAssignments = 16
	bucketer := newBucketer(t, cfg)
	defineFlagGroup(t, bucketer, "group-a")
	const keys = 6
	var wg sync.WaitGroup
	failures := make(chan error, keys)
	for i := 0; i < keys; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			key := fmt.Sprintf("user-%d", index)
			if _, err := bucketer.Record(key, "group-a"); err != nil {
				failures <- fmt.Errorf("Record(%s): %w", key, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel record: %v", err)
	}
	if got := bucketer.AssignmentCount(); got != keys {
		t.Fatalf("AssignmentCount() = %d, want %d", got, keys)
	}
	for i := 0; i < keys; i++ {
		key := fmt.Sprintf("user-%d", i)
		if stored, ok := bucketer.Lookup(key); !ok || stored.Group != "group-a" {
			t.Fatalf("Lookup(%s) = %+v/%v, want group-a", key, stored, ok)
		}
	}
	stats := bucketer.Stats()
	if stats.Assignments != keys || stats.Recorded != keys || stats.Generation != 2+keys {
		t.Fatalf("Stats() = %+v, want %d recordings at generation %d", stats, keys, 2+keys)
	}
}
