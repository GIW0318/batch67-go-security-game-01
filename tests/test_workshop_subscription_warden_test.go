package task

import (
	"errors"
	"hash/crc32"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-other-03"
)

func workshopConfig() impl.WorkshopConfig {
	return impl.WorkshopConfig{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 5}
}

func newWarden(cfg impl.WorkshopConfig) *impl.WorkshopSubscriptionWarden {
	return impl.NewWorkshopSubscriptionWarden(cfg)
}

func subItem(id string, size int64, checksum uint32, deps ...string) impl.SubItem {
	return impl.SubItem{ItemID: id, Version: 1, Bytes: size, Checksum: checksum, Deps: deps}
}

func subscription(id string, items ...impl.SubItem) impl.Subscription {
	return impl.Subscription{ID: id, Items: items}
}

func checksumOf(chunks ...[]byte) uint32 {
	var joined []byte
	for _, chunk := range chunks {
		joined = append(joined, chunk...)
	}
	return crc32.ChecksumIEEE(joined)
}

func mustSubscribe(t *testing.T, w *impl.WorkshopSubscriptionWarden, sub impl.Subscription) impl.SubResult {
	t.Helper()
	res, err := w.Subscribe(sub)
	if err != nil {
		t.Fatalf("Subscribe(%s) failed: %v", sub.ID, err)
	}
	return res
}

func mustAdmit(t *testing.T, w *impl.WorkshopSubscriptionWarden, id string, frame int) impl.SubResult {
	t.Helper()
	res, err := w.Admit(id, frame)
	if err != nil {
		t.Fatalf("Admit(%s) failed: %v", id, err)
	}
	return res
}

func mustStage(t *testing.T, w *impl.WorkshopSubscriptionWarden, id, itemID string, chunk int, data []byte) {
	t.Helper()
	if err := w.StageChunk(id, itemID, chunk, data); err != nil {
		t.Fatalf("StageChunk(%s/%s chunk %d) failed: %v", id, itemID, chunk, err)
	}
}

func TestConfigValidation(t *testing.T) {
	bad := []impl.WorkshopConfig{
		{DiskBudget: 0, MaxBatchItems: 8, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 0, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 65, RetainFrames: 5},
		{DiskBudget: 1000, MaxBatchItems: 8, RetainFrames: 0},
	}
	sub := subscription("s1", subItem("a", 10, 0))
	for i, cfg := range bad {
		if _, err := newWarden(cfg).Subscribe(sub); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d config %+v error = %v, want ErrInvalidConfig", i, cfg, err)
		}
	}
	cfg := workshopConfig()
	if got := newWarden(cfg).Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
}

func TestSubscribeValidation(t *testing.T) {
	w := newWarden(workshopConfig())
	cases := []impl.Subscription{
		subscription(""),
		subscription("s1"),
		subscription("s1", subItem("a", 10, 0), subItem("a", 20, 0)),
		subscription("s1", impl.SubItem{ItemID: "a", Version: 0, Bytes: 10}),
		subscription("s1", impl.SubItem{ItemID: "a", Version: 1, Bytes: 0}),
		subscription("s1", subItem("a", 10, 0, "missing")),
	}
	for i, sub := range cases {
		if _, err := w.Subscribe(sub); !errors.Is(err, impl.ErrBadSubscription) {
			t.Fatalf("case %d error = %v, want ErrBadSubscription", i, err)
		}
	}
}

func TestDependencyCycle(t *testing.T) {
	w := newWarden(workshopConfig())
	cycle := subscription("s1", subItem("a", 10, 0, "b"), subItem("b", 10, 0, "a"))
	if _, err := w.Subscribe(cycle); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("cycle error = %v, want ErrDependencyCycle", err)
	}
	self := subscription("s2", subItem("a", 10, 0, "a"))
	if _, err := w.Subscribe(self); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("self dependency error = %v, want ErrDependencyCycle", err)
	}
}

func TestDuplicateSubscribeReturnsFirst(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 100, 0), subItem("b", 50, 0))
	first := mustSubscribe(t, w, sub)
	if first.Generation != 1 || first.AlreadySubscribed {
		t.Fatalf("first result = %+v, want generation 1", first)
	}
	second := mustSubscribe(t, w, sub)
	if !second.AlreadySubscribed || second.Generation != first.Generation {
		t.Fatalf("second result = %+v, want the first generation marked as repeated", second)
	}
	if stats := w.Stats(); stats.Subscriptions != 1 {
		t.Fatalf("subscriptions = %d, want 1", stats.Subscriptions)
	}
	if got := w.BudgetLeft(); got != 1000 {
		t.Fatalf("budget left = %d, want the full budget before admission", got)
	}
}

func TestAdmitFillsDependencyClosure(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1",
		subItem("a", 100, 0, "c"),
		subItem("b", 50, 0, "a"),
		subItem("c", 30, 0))
	mustSubscribe(t, w, sub)
	res := mustAdmit(t, w, "s1", 0)
	if !reflect.DeepEqual(res.Admitted, []string{"a", "c", "b"}) {
		t.Fatalf("admitted = %v, want [a c b] with the closure filled first", res.Admitted)
	}
	if len(res.Deferred) != 0 {
		t.Fatalf("deferred = %v, want none", res.Deferred)
	}
	if got := w.BudgetLeft(); got != 820 {
		t.Fatalf("budget left = %d, want 820", got)
	}
}

func TestBudgetPartialAdmitPreservesOrder(t *testing.T) {
	w := newWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	sub := subscription("s1", subItem("a", 60, 0), subItem("b", 70, 0), subItem("c", 40, 0))
	mustSubscribe(t, w, sub)
	res := mustAdmit(t, w, "s1", 0)
	if !reflect.DeepEqual(res.Admitted, []string{"a", "c"}) {
		t.Fatalf("admitted = %v, want [a c] in manifest order", res.Admitted)
	}
	if !reflect.DeepEqual(res.Deferred, []string{"b"}) {
		t.Fatalf("deferred = %v, want [b]", res.Deferred)
	}
	if got := w.BudgetLeft(); got != 0 {
		t.Fatalf("budget left = %d, want 0", got)
	}
}

func TestRepeatedAdmitIsIdempotent(t *testing.T) {
	w := newWarden(impl.WorkshopConfig{DiskBudget: 100, MaxBatchItems: 8, RetainFrames: 5})
	sub := subscription("s1", subItem("a", 60, 0), subItem("b", 70, 0), subItem("c", 40, 0))
	mustSubscribe(t, w, sub)
	first := mustAdmit(t, w, "s1", 0)
	second := mustAdmit(t, w, "s1", 1)
	if !reflect.DeepEqual(second.Admitted, first.Admitted) || !reflect.DeepEqual(second.Deferred, first.Deferred) {
		t.Fatalf("second admit = %+v, want the first result %+v", second, first)
	}
	if got := w.BudgetLeft(); got != 0 {
		t.Fatalf("budget left = %d, want no double reservation", got)
	}
}

func TestStageChunkValidation(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 4, checksumOf([]byte("abcd"))))
	mustSubscribe(t, w, sub)
	if err := w.StageChunk("s1", "a", 0, []byte("ab")); !errors.Is(err, impl.ErrNotAdmitted) {
		t.Fatalf("staging before admission error = %v, want ErrNotAdmitted", err)
	}
	if err := w.StageChunk("ghost", "a", 0, []byte("ab")); !errors.Is(err, impl.ErrSubscriptionGone) {
		t.Fatalf("unknown subscription error = %v, want ErrSubscriptionGone", err)
	}
	mustAdmit(t, w, "s1", 0)
	if err := w.StageChunk("s1", "a", -1, []byte("ab")); !errors.Is(err, impl.ErrBadChunk) {
		t.Fatalf("negative chunk error = %v, want ErrBadChunk", err)
	}
	if err := w.StageChunk("s1", "missing", 0, []byte("ab")); !errors.Is(err, impl.ErrNotAdmitted) {
		t.Fatalf("unknown item error = %v, want ErrNotAdmitted", err)
	}
}

func TestStageAndVerify(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 4, checksumOf([]byte("abcd"))))
	mustSubscribe(t, w, sub)
	res := mustAdmit(t, w, "s1", 0)
	if !reflect.DeepEqual(res.Admitted, []string{"a"}) {
		t.Fatalf("admitted = %v, want [a]", res.Admitted)
	}
	mustStage(t, w, "s1", "a", 0, []byte("ab"))
	mustStage(t, w, "s1", "a", 0, []byte("zz"))
	mustStage(t, w, "s1", "a", 1, []byte("cd"))
	if err := w.VerifyItem("s1", "a"); err != nil {
		t.Fatalf("VerifyItem failed, a repeated chunk must keep the first copy: %v", err)
	}
	if got := w.Staged("s1"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("staged = %v, want [a]", got)
	}
}

func TestVerifyChecksumMismatch(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 4, checksumOf([]byte("abcd"))))
	mustSubscribe(t, w, sub)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("abce"))
	if err := w.VerifyItem("s1", "a"); !errors.Is(err, impl.ErrVerifyFailed) {
		t.Fatalf("checksum mismatch error = %v, want ErrVerifyFailed", err)
	}
}

func TestCommitRollbackOnFailure(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 100, checksumOf([]byte("aa"))), subItem("b", 50, checksumOf([]byte("bb"))))
	mustSubscribe(t, w, sub)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("aa"))
	if err := w.VerifyItem("s1", "a"); err != nil {
		t.Fatalf("VerifyItem(a) failed: %v", err)
	}
	if _, err := w.Commit("s1", 1); !errors.Is(err, impl.ErrBatchVerification) {
		t.Fatalf("commit error = %v, want ErrBatchVerification", err)
	}
	if got := w.Enabled(); len(got) != 0 {
		t.Fatalf("enabled = %v, want an empty set after rollback", got)
	}
	if got := w.BudgetLeft(); got != 1000 {
		t.Fatalf("budget left = %d, want the whole batch released", got)
	}
	if got := w.Staged("s1"); len(got) != 0 {
		t.Fatalf("staged = %v, want cleared staging", got)
	}
	if stats := w.Stats(); stats.Rollbacks != 1 || stats.Commits != 0 {
		t.Fatalf("stats = %+v, want one rollback and no commit", stats)
	}
	if _, err := w.Commit("s1", 2); !errors.Is(err, impl.ErrNoBatch) {
		t.Fatalf("commit after rollback error = %v, want ErrNoBatch", err)
	}
}

func TestCommitSwitchesEnabledSet(t *testing.T) {
	w := newWarden(workshopConfig())
	first := subscription("s1", subItem("a", 100, checksumOf([]byte("aa"))), subItem("b", 50, checksumOf([]byte("bb"))))
	mustSubscribe(t, w, first)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("aa"))
	mustStage(t, w, "s1", "b", 0, []byte("bb"))
	for _, id := range []string{"a", "b"} {
		if err := w.VerifyItem("s1", id); err != nil {
			t.Fatalf("VerifyItem(%s) failed: %v", id, err)
		}
	}
	res, err := w.Commit("s1", 1)
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if !reflect.DeepEqual(res.Enabled, []string{"a", "b"}) || len(res.Replaced) != 0 {
		t.Fatalf("commit result = %+v, want [a b] enabled with nothing replaced", res)
	}
	if got := w.Enabled(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("Enabled = %v, want [a b]", got)
	}
	if got := w.BudgetLeft(); got != 850 {
		t.Fatalf("budget left = %d, want the enabled bytes still reserved", got)
	}

	second := subscription("s2", subItem("c", 30, checksumOf([]byte("cc"))))
	mustSubscribe(t, w, second)
	mustAdmit(t, w, "s2", 2)
	mustStage(t, w, "s2", "c", 0, []byte("cc"))
	if err := w.VerifyItem("s2", "c"); err != nil {
		t.Fatalf("VerifyItem(c) failed: %v", err)
	}
	res, err = w.Commit("s2", 3)
	if err != nil {
		t.Fatalf("second Commit failed: %v", err)
	}
	if !reflect.DeepEqual(res.Enabled, []string{"c"}) || !reflect.DeepEqual(res.Replaced, []string{"a", "b"}) {
		t.Fatalf("second commit = %+v, want [c] enabled and [a b] replaced", res)
	}
	if got := w.BudgetLeft(); got != 970 {
		t.Fatalf("budget left = %d, want the replaced bytes released", got)
	}
}

func TestCancelReleasesUnenabledOnly(t *testing.T) {
	w := newWarden(workshopConfig())
	first := subscription("s1", subItem("a", 100, checksumOf([]byte("aa"))), subItem("b", 50, checksumOf([]byte("bb"))))
	mustSubscribe(t, w, first)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("aa"))
	mustStage(t, w, "s1", "b", 0, []byte("bb"))
	for _, id := range []string{"a", "b"} {
		if err := w.VerifyItem("s1", id); err != nil {
			t.Fatalf("VerifyItem(%s) failed: %v", id, err)
		}
	}
	if _, err := w.Commit("s1", 1); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	second := subscription("s2", subItem("c", 30, checksumOf([]byte("cc"))))
	mustSubscribe(t, w, second)
	mustAdmit(t, w, "s2", 2)
	canceled, err := w.Cancel("s2")
	if err != nil {
		t.Fatalf("Cancel(s2) failed: %v", err)
	}
	if !reflect.DeepEqual(canceled.Released, []string{"c"}) || len(canceled.Retained) != 0 {
		t.Fatalf("cancel result = %+v, want [c] released", canceled)
	}
	if got := w.BudgetLeft(); got != 850 {
		t.Fatalf("budget left = %d, want c released", got)
	}

	kept, err := w.Cancel("s1")
	if err != nil {
		t.Fatalf("Cancel(s1) failed: %v", err)
	}
	if len(kept.Released) != 0 || !reflect.DeepEqual(kept.Retained, []string{"a", "b"}) {
		t.Fatalf("cancel of an enabled batch = %+v, want [a b] retained", kept)
	}
	if got := w.Enabled(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("enabled after cancel = %v, want [a b]", got)
	}
	if got := w.BudgetLeft(); got != 850 {
		t.Fatalf("budget left = %d, want enabled bytes still reserved", got)
	}
}

func TestTickAbandonsStaleBatch(t *testing.T) {
	w := newWarden(workshopConfig())
	sub := subscription("s1", subItem("a", 100, checksumOf([]byte("aa"))))
	mustSubscribe(t, w, sub)
	mustAdmit(t, w, "s1", 1)
	mustStage(t, w, "s1", "a", 0, []byte("aa"))
	abandoned, err := w.Tick(5)
	if err != nil {
		t.Fatalf("Tick(5) failed: %v", err)
	}
	if len(abandoned) != 0 {
		t.Fatalf("abandoned at frame 5 = %v, want none inside the retention", abandoned)
	}
	abandoned, err = w.Tick(7)
	if err != nil {
		t.Fatalf("Tick(7) failed: %v", err)
	}
	if !reflect.DeepEqual(abandoned, []string{"s1"}) {
		t.Fatalf("abandoned = %v, want [s1]", abandoned)
	}
	if got := w.BudgetLeft(); got != 1000 {
		t.Fatalf("budget left = %d, want the batch released", got)
	}
	if got := w.Staged("s1"); len(got) != 0 {
		t.Fatalf("staged = %v, want cleared", got)
	}
	if stats := w.Stats(); stats.Abandoned != 1 {
		t.Fatalf("abandoned counter = %d, want 1", stats.Abandoned)
	}
}

func TestSnapshotRestoreResumeVerification(t *testing.T) {
	cfg := workshopConfig()
	w := newWarden(cfg)
	sub := subscription("s1",
		subItem("a", 100, checksumOf([]byte("abcd"))),
		subItem("b", 50, checksumOf([]byte("wxyz"))))
	mustSubscribe(t, w, sub)
	mustAdmit(t, w, "s1", 0)
	mustStage(t, w, "s1", "a", 0, []byte("ab"))
	mustStage(t, w, "s1", "a", 1, []byte("cd"))
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Staged("s1"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("restored staged = %v, want [a b]", got)
	}
	if got := restored.BudgetLeft(); got != 850 {
		t.Fatalf("restored budget = %d, want 850", got)
	}
	mustStage(t, restored, "s1", "a", 0, []byte("zz"))
	if err := restored.VerifyItem("s1", "a"); err != nil {
		t.Fatalf("verification after restore failed: %v", err)
	}
	mustStage(t, restored, "s1", "b", 0, []byte("wxyz"))
	if err := restored.VerifyItem("s1", "b"); err != nil {
		t.Fatalf("verification of b failed: %v", err)
	}
	res, err := restored.Commit("s1", 1)
	if err != nil {
		t.Fatalf("Commit after restore failed: %v", err)
	}
	if !reflect.DeepEqual(res.Enabled, []string{"a", "b"}) {
		t.Fatalf("enabled after restore = %v, want [a b]", res.Enabled)
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Enabled(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("enabled after bad restore = %v, want [a b]", got)
	}
}
