package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the notify broker.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrListenerExists       = errors.New("listener already exists")
	ErrListenerNotFound     = errors.New("listener not found")
	ErrListenerClosed       = errors.New("listener is closed")
	ErrListenerCap          = errors.New("listener capacity exhausted")
	ErrNotificationNotFound = errors.New("notification not found")
	ErrNotificationClosed   = errors.New("notification already resolved")
	ErrNotificationMismatch = errors.New("notification belongs to another listener")
	ErrPendingCap           = errors.New("pending notification capacity exhausted")
	ErrPendingPerListener   = errors.New("listener pending capacity exhausted")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// Listener, notification states and reply actions kept by the broker.
const (
	ListenerActive = "active"
	ListenerClosed = "closed"
	NotifyPending  = "pending"
	NotifyAllowed  = "allowed"
	NotifyDenied   = "denied"
	NotifyTimedOut = "timedout"
	ActionAllow    = "allow"
	ActionDeny     = "deny"
)

// BrokerConfig bounds one broker.
type BrokerConfig struct {
	MaxListeners          int
	MaxPending            int
	MaxPendingPerListener int
	MaxComparisons        int
}

// Listener is the externally visible state of one supervisor listener.
type Listener struct {
	ID      string
	PID     int
	State   string
	Pending int
}

// Notification is one syscall waiting for a supervisor decision.
type Notification struct {
	ID         string
	ListenerID string
	PID        int
	Syscall    string
	State      string
	Action     string
}

// BrokerStats counts the activity of one broker.
type BrokerStats struct {
	Listeners     int
	Notifications int
	Pending       int
	Allowed       int
	Denied        int
	TimedOut      int
	Rejected      int
	Comparisons   int
}

// NotifyBroker tracks supervisor listeners and the syscall notifications they
// must answer exactly once.
type NotifyBroker struct {
	cfg           BrokerConfig
	mu            sync.Mutex
	seq           uint64
	defaultAction string
	listeners     map[string]*listenerEntry
	notifies      map[string]*Notification
	stats         BrokerStats
}

// listenerEntry is one listener and the state that is not part of its public
// view.
type listenerEntry struct {
	view    Listener
	pending map[string]bool
}

// NewNotifyBroker builds an empty broker with the given bounds.
func NewNotifyBroker(cfg BrokerConfig) *NotifyBroker {
	return &NotifyBroker{
		cfg:           cfg,
		defaultAction: ActionDeny,
		listeners:     make(map[string]*listenerEntry),
		notifies:      make(map[string]*Notification),
	}
}

// Configure replaces the bounds of the broker.
func (b *NotifyBroker) Configure(cfg BrokerConfig) error {
	return errNotImplemented
}

// Config returns the bounds the broker was built with.
func (b *NotifyBroker) Config() BrokerConfig {
	return b.cfg
}

// SetDefaultAction selects the action used for timeouts and cancellations.
func (b *NotifyBroker) SetDefaultAction(action string) error {
	return errNotImplemented
}

// DefaultAction reports the action used for timeouts and cancellations.
func (b *NotifyBroker) DefaultAction() string {
	return ""
}

// RegisterListener admits one supervisor listener.
func (b *NotifyBroker) RegisterListener(id string, pid int) (Listener, error) {
	return Listener{}, errNotImplemented
}

// CloseListener closes one listener and resolves its pending notifications.
func (b *NotifyBroker) CloseListener(id string) (Listener, error) {
	return Listener{}, errNotImplemented
}

// ListenerView returns the public view of one listener.
func (b *NotifyBroker) ListenerView(id string) (Listener, bool) {
	return Listener{}, false
}

// ListListeners returns the public view of every listener.
func (b *NotifyBroker) ListListeners() []Listener {
	return nil
}

// SubmitNotification records one syscall waiting for a decision.
func (b *NotifyBroker) SubmitNotification(listenerID string, pid int, syscall string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// NotificationView returns the public view of one notification.
func (b *NotifyBroker) NotificationView(id string) (Notification, bool) {
	return Notification{}, false
}

// Reply resolves one notification with an explicit action.
func (b *NotifyBroker) Reply(notificationID, listenerID, action string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// ReplyAllow resolves one notification with the allow action.
func (b *NotifyBroker) ReplyAllow(notificationID, listenerID string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// ReplyDeny resolves one notification with the deny action.
func (b *NotifyBroker) ReplyDeny(notificationID, listenerID string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// CancelNotification resolves one pending notification with the default
// action.
func (b *NotifyBroker) CancelNotification(notificationID string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// ExpireNotification resolves one pending notification after its allowance is
// gone.
func (b *NotifyBroker) ExpireNotification(notificationID string) (Notification, error) {
	return Notification{}, errNotImplemented
}

// PendingForListener lists the pending notifications of one listener.
func (b *NotifyBroker) PendingForListener(listenerID string) ([]Notification, error) {
	return nil, errNotImplemented
}

// PendingForProcess lists the pending notifications of one process.
func (b *NotifyBroker) PendingForProcess(pid int) ([]Notification, error) {
	return nil, errNotImplemented
}

// PurgeListener removes one closed listener and reports how many notifications
// were dropped with it.
func (b *NotifyBroker) PurgeListener(listenerID string) (int, error) {
	return 0, errNotImplemented
}

// ListenerCount reports how many listeners are registered.
func (b *NotifyBroker) ListenerCount() int {
	return 0
}

// PendingCount reports how many notifications are pending.
func (b *NotifyBroker) PendingCount() int {
	return 0
}

// Revision reports how many changes the broker has accepted.
func (b *NotifyBroker) Revision() uint64 {
	return 0
}

// Stats reports the counters of the broker.
func (b *NotifyBroker) Stats() BrokerStats {
	return BrokerStats{}
}

// Snapshot exports the listeners, notifications, default action and counters.
func (b *NotifyBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole broker state with a snapshot.
func (b *NotifyBroker) Restore(data []byte) error {
	return errNotImplemented
}

// brokerSnapshot is the serialized form written by Snapshot.
type brokerSnapshot struct {
	Config        BrokerConfig
	Seq           uint64
	DefaultAction string
	Listeners     []Listener
	Notifications []Notification
	Stats         BrokerStats
}

// marshalBrokerSnapshot encodes a snapshot.
func marshalBrokerSnapshot(snap brokerSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validBrokerConfig reports whether the bounds are usable.
func validBrokerConfig(cfg BrokerConfig) bool {
	return cfg.MaxListeners > 0 && cfg.MaxPending > 0 &&
		cfg.MaxPendingPerListener > 0 && cfg.MaxComparisons > 0
}

// validAction reports whether a reply action is usable.
func validAction(action string) bool {
	return action == ActionAllow || action == ActionDeny
}
