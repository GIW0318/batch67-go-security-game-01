package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-seccomp-notify-broker"
)

func testBrokerConfig() impl.BrokerConfig {
	return impl.BrokerConfig{
		MaxListeners:          8,
		MaxPending:            8,
		MaxPendingPerListener: 4,
		MaxComparisons:        8,
	}
}

func registerTestListener(t *testing.T, b *impl.NotifyBroker, id string, pid int) impl.Listener {
	t.Helper()
	listener, err := b.RegisterListener(id, pid)
	if err != nil {
		t.Fatalf("RegisterListener(%q) failed: %v", id, err)
	}
	return listener
}

func submitTestNotification(t *testing.T, b *impl.NotifyBroker, listenerID string, pid int) impl.Notification {
	t.Helper()
	notification, err := b.SubmitNotification(listenerID, pid, "openat")
	if err != nil {
		t.Fatalf("SubmitNotification(%q) failed: %v", listenerID, err)
	}
	return notification
}

func TestRegisterListenerStartsActive(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	listener := registerTestListener(t, b, "listener-1", 100)
	if listener.ID != "listener-1" || listener.PID != 100 || listener.State != impl.ListenerActive || listener.Pending != 0 {
		t.Fatalf("listener = %+v, want an active listener without pending work", listener)
	}
	view, ok := b.ListenerView("listener-1")
	if !ok || view.State != impl.ListenerActive {
		t.Fatalf("ListenerView = %+v/%v, want the active listener", view, ok)
	}
	if stats := b.Stats(); stats.Listeners != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one listener", stats)
	}
}

func TestConfigureReplacesBrokerLimits(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	cfg := impl.BrokerConfig{
		MaxListeners:          6,
		MaxPending:            6,
		MaxPendingPerListener: 3,
		MaxComparisons:        10,
	}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		registerTestListener(t, b, fmt.Sprintf("listener-%d", i), 100+i)
	}
	if listeners := b.ListListeners(); len(listeners) != 5 {
		t.Fatalf("listeners = %+v, want five entries", listeners)
	}
}

func TestRejectsInvalidBrokerConfigAndAction(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	if err := b.Configure(impl.BrokerConfig{MaxListeners: 0, MaxPending: 4, MaxPendingPerListener: 2, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero listener limit error = %v, want ErrInvalidArgument", err)
	}
	if err := b.Configure(impl.BrokerConfig{MaxListeners: 4, MaxPending: 4, MaxPendingPerListener: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero per-listener limit error = %v, want ErrInvalidArgument", err)
	}
	if err := b.SetDefaultAction("maybe"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid default action error = %v, want ErrInvalidArgument", err)
	}
	if action := b.DefaultAction(); action != impl.ActionDeny {
		t.Fatalf("DefaultAction = %q, want deny", action)
	}
	if got := b.Config(); got != testBrokerConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestSubmitNotificationRecordsPending(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-submit", 100)
	notification := submitTestNotification(t, b, "listener-submit", 200)
	if notification.ID == "" || notification.ListenerID != "listener-submit" || notification.PID != 200 || notification.Syscall != "openat" || notification.State != impl.NotifyPending || notification.Action != "" {
		t.Fatalf("notification = %+v, want a pending openat notification", notification)
	}
	listener, _ := b.ListenerView("listener-submit")
	if listener.Pending != 1 {
		t.Fatalf("listener = %+v, want one pending notification", listener)
	}
	if pending, err := b.PendingForListener("listener-submit"); err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v/%v, want one notification", pending, err)
	}
	if pending, err := b.PendingForProcess(200); err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v/%v, want one notification for the process", pending, err)
	}
	if stats := b.Stats(); stats.Notifications != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one pending notification", stats)
	}
}

func TestReplyAllowResolvesNotification(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-allow", 100)
	notification := submitTestNotification(t, b, "listener-allow", 200)
	resolved, err := b.ReplyAllow(notification.ID, "listener-allow")
	if err != nil {
		t.Fatalf("ReplyAllow failed: %v", err)
	}
	if resolved.State != impl.NotifyAllowed || resolved.Action != impl.ActionAllow {
		t.Fatalf("notification = %+v, want the allowed state", resolved)
	}
	listener, _ := b.ListenerView("listener-allow")
	if listener.Pending != 0 {
		t.Fatalf("listener = %+v, want no pending notification", listener)
	}
	if stats := b.Stats(); stats.Allowed != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one allowed notification", stats)
	}
}

func TestReplyDenyResolvesNotification(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-deny", 100)
	notification := submitTestNotification(t, b, "listener-deny", 200)
	resolved, err := b.Reply(notification.ID, "listener-deny", impl.ActionDeny)
	if err != nil {
		t.Fatalf("Reply failed: %v", err)
	}
	if resolved.State != impl.NotifyDenied || resolved.Action != impl.ActionDeny {
		t.Fatalf("notification = %+v, want the denied state", resolved)
	}
	if stats := b.Stats(); stats.Denied != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one denied notification", stats)
	}
}

func TestExpireNotificationUsesDefaultAction(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	if err := b.SetDefaultAction(impl.ActionAllow); err != nil {
		t.Fatalf("SetDefaultAction failed: %v", err)
	}
	registerTestListener(t, b, "listener-expire", 100)
	notification := submitTestNotification(t, b, "listener-expire", 200)
	expired, err := b.ExpireNotification(notification.ID)
	if err != nil {
		t.Fatalf("ExpireNotification failed: %v", err)
	}
	if expired.State != impl.NotifyTimedOut || expired.Action != impl.ActionAllow {
		t.Fatalf("notification = %+v, want a timed out notification using the default action", expired)
	}
	if _, err := b.ReplyAllow(notification.ID, "listener-expire"); !errors.Is(err, impl.ErrNotificationClosed) {
		t.Fatalf("reply after expiry error = %v, want ErrNotificationClosed", err)
	}
	if stats := b.Stats(); stats.TimedOut != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want one timeout", stats)
	}
}

func TestRejectReplyFromWrongListener(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-owner", 100)
	registerTestListener(t, b, "listener-other", 101)
	notification := submitTestNotification(t, b, "listener-owner", 200)
	if _, err := b.ReplyAllow(notification.ID, "listener-other"); !errors.Is(err, impl.ErrNotificationMismatch) {
		t.Fatalf("wrong listener error = %v, want ErrNotificationMismatch", err)
	}
	if view, ok := b.NotificationView(notification.ID); !ok || view.State != impl.NotifyPending {
		t.Fatalf("notification = %+v/%v, want the notification still pending", view, ok)
	}
	if stats := b.Stats(); stats.Rejected != 1 || stats.Allowed != 0 {
		t.Fatalf("stats = %+v, want one rejection", stats)
	}
}

func TestRejectUnknownAndAlreadyResolvedNotifications(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-resolved", 100)
	if _, err := b.ReplyAllow("ghost", "listener-resolved"); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("unknown notification error = %v, want ErrNotificationNotFound", err)
	}
	notification := submitTestNotification(t, b, "listener-resolved", 200)
	if _, err := b.ReplyAllow(notification.ID, "listener-resolved"); err != nil {
		t.Fatalf("first reply failed: %v", err)
	}
	if _, err := b.ReplyDeny(notification.ID, "listener-resolved"); !errors.Is(err, impl.ErrNotificationClosed) {
		t.Fatalf("second reply error = %v, want ErrNotificationClosed", err)
	}
}

func TestRejectDuplicateAndClosedListeners(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-dup", 100)
	if _, err := b.RegisterListener("listener-dup", 101); !errors.Is(err, impl.ErrListenerExists) {
		t.Fatalf("duplicate listener error = %v, want ErrListenerExists", err)
	}
	notification := submitTestNotification(t, b, "listener-dup", 200)
	closed, err := b.CloseListener("listener-dup")
	if err != nil {
		t.Fatalf("CloseListener failed: %v", err)
	}
	if closed.State != impl.ListenerClosed || closed.Pending != 0 {
		t.Fatalf("listener = %+v, want the closed state without pending work", closed)
	}
	if _, err := b.SubmitNotification("listener-dup", 201, "openat"); !errors.Is(err, impl.ErrListenerClosed) {
		t.Fatalf("submit to closed listener error = %v, want ErrListenerClosed", err)
	}
	if _, err := b.ReplyAllow(notification.ID, "listener-dup"); !errors.Is(err, impl.ErrListenerClosed) {
		t.Fatalf("reply through closed listener error = %v, want ErrListenerClosed", err)
	}
	if stats := b.Stats(); stats.TimedOut != 1 || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want the pending notification resolved on close", stats)
	}
}

func TestGlobalPendingCapacityIsEnforced(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxPending = 2
	b := impl.NewNotifyBroker(cfg)
	registerTestListener(t, b, "listener-global", 100)
	first := submitTestNotification(t, b, "listener-global", 200)
	submitTestNotification(t, b, "listener-global", 201)
	if _, err := b.SubmitNotification("listener-global", 202, "openat"); !errors.Is(err, impl.ErrPendingCap) {
		t.Fatalf("global over capacity error = %v, want ErrPendingCap", err)
	}
	if _, err := b.ReplyAllow(first.ID, "listener-global"); err != nil {
		t.Fatalf("ReplyAllow failed: %v", err)
	}
	submitTestNotification(t, b, "listener-global", 202)
	if count := b.PendingCount(); count != 2 {
		t.Fatalf("PendingCount = %d, want 2", count)
	}
}

func TestListenerAndPerListenerCapsAreEnforced(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxListeners = 2
	cfg.MaxPendingPerListener = 2
	b := impl.NewNotifyBroker(cfg)
	registerTestListener(t, b, "listener-a", 100)
	registerTestListener(t, b, "listener-b", 101)
	if _, err := b.RegisterListener("listener-c", 102); !errors.Is(err, impl.ErrListenerCap) {
		t.Fatalf("listener over capacity error = %v, want ErrListenerCap", err)
	}
	submitTestNotification(t, b, "listener-a", 200)
	submitTestNotification(t, b, "listener-a", 201)
	if _, err := b.SubmitNotification("listener-a", 202, "openat"); !errors.Is(err, impl.ErrPendingPerListener) {
		t.Fatalf("per-listener over capacity error = %v, want ErrPendingPerListener", err)
	}
	if _, err := b.SubmitNotification("listener-b", 203, "openat"); err != nil {
		t.Fatalf("notification on the other listener failed: %v", err)
	}
}

func TestCancelAndPurgeListener(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	registerTestListener(t, b, "listener-purge", 100)
	notification := submitTestNotification(t, b, "listener-purge", 200)
	canceled, err := b.CancelNotification(notification.ID)
	if err != nil {
		t.Fatalf("CancelNotification failed: %v", err)
	}
	if canceled.State != impl.NotifyDenied || canceled.Action != impl.ActionDeny {
		t.Fatalf("notification = %+v, want the default deny action", canceled)
	}
	if _, err := b.CloseListener("listener-purge"); err != nil {
		t.Fatalf("CloseListener failed: %v", err)
	}
	if dropped, err := b.PurgeListener("listener-purge"); err != nil || dropped != 1 {
		t.Fatalf("PurgeListener = %d/%v, want 1", dropped, err)
	}
	if _, ok := b.ListenerView("listener-purge"); ok {
		t.Fatalf("listener still present after purge")
	}
	if stats := b.Stats(); stats.Denied != 1 || stats.Listeners != 0 {
		t.Fatalf("stats = %+v, want one denied notification and no listener", stats)
	}
}

func TestSnapshotRestoresNotificationsAndDefault(t *testing.T) {
	b := impl.NewNotifyBroker(testBrokerConfig())
	if err := b.SetDefaultAction(impl.ActionAllow); err != nil {
		t.Fatalf("SetDefaultAction failed: %v", err)
	}
	registerTestListener(t, b, "listener-p1", 100)
	registerTestListener(t, b, "listener-p2", 101)
	pending := submitTestNotification(t, b, "listener-p1", 200)
	resolved := submitTestNotification(t, b, "listener-p2", 201)
	if _, err := b.ReplyDeny(resolved.ID, "listener-p2"); err != nil {
		t.Fatalf("ReplyDeny failed: %v", err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewNotifyBroker(testBrokerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if action := restored.DefaultAction(); action != impl.ActionAllow {
		t.Fatalf("DefaultAction = %q, want allow", action)
	}
	if view, ok := restored.NotificationView(pending.ID); !ok || view.State != impl.NotifyPending {
		t.Fatalf("notification = %+v/%v, want the pending notification", view, ok)
	}
	if view, ok := restored.NotificationView(resolved.ID); !ok || view.State != impl.NotifyDenied {
		t.Fatalf("notification = %+v/%v, want the denied notification", view, ok)
	}
	if _, err := restored.ReplyAllow(pending.ID, "listener-p1"); err != nil {
		t.Fatalf("ReplyAllow after restore failed: %v", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if view, ok := restored.NotificationView(resolved.ID); !ok || view.State != impl.NotifyDenied {
		t.Fatalf("notification after rejected restore = %+v/%v, want it intact", view, ok)
	}
}

func TestConcurrentDistinctNotifications(t *testing.T) {
	cfg := testBrokerConfig()
	cfg.MaxPending = 8
	cfg.MaxPendingPerListener = 8
	b := impl.NewNotifyBroker(cfg)
	registerTestListener(t, b, "listener-c", 100)
	const workers = 8
	notifications := make([]impl.Notification, workers)
	for i := 0; i < workers; i++ {
		notifications[i] = submitTestNotification(t, b, "listener-c", 200+i)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.ReplyAllow(notifications[i].ID, "listener-c")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("reply %d failed: %v", i, err)
		}
	}
	if count := b.PendingCount(); count != 0 {
		t.Fatalf("PendingCount = %d, want 0", count)
	}
	if stats := b.Stats(); stats.Allowed != workers || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want %d allowed notifications", stats, workers)
	}
}
