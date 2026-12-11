package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the mailbox.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrMailExists      = errors.New("mail already exists")
	ErrMailNotFound    = errors.New("mail not found")
	ErrMailClaimed     = errors.New("mail already claimed")
	ErrMailExpired     = errors.New("mail expired")
	ErrMailboxFull     = errors.New("mailbox capacity exhausted")
	ErrAttachmentCap   = errors.New("attachment capacity exhausted")
	ErrClaimCap        = errors.New("claim units exceed the limit")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Mail states kept by the mailbox.
const (
	MailUnread  = "unread"
	MailClaimed = "claimed"
	MailExpired = "expired"
)

// MailboxConfig bounds one mailbox.
type MailboxConfig struct {
	MaxMails       int
	MaxAttachments int
	MaxClaimUnits  int
}

// Mail is one delivered message and its attachment summary.
type Mail struct {
	ID         string
	Sender     string
	Subject    string
	State      string
	ExpireAt   int64
	Generation uint64
	Items      int
	Units      int
}

// Claim is the disposition of one attachment claim.
type Claim struct {
	MailID string
	Items  map[string]int
	Units  int
}

// MailStats counts the activity of one mailbox.
type MailStats struct {
	Mails        int
	Unread       int
	Claimed      int
	Expired      int
	Deleted      int
	Attachments  int
	Claims       int
	ClaimedUnits int64
	ExpiredMails int
	CapacityPeak int
}

// Mailbox tracks messages, their attachments and the claim history.
type Mailbox struct {
	cfg    MailboxConfig
	mu     sync.Mutex
	seq    uint64
	mails  map[string]*mailEntry
	order  []string
	claims map[string]Claim
	stats  MailStats
}

// mailEntry is one message and the attachments that remain unclaimed.
type mailEntry struct {
	mail        Mail
	attachments map[string]int
}

// NewMailbox builds an empty mailbox with the given bounds.
func NewMailbox(cfg MailboxConfig) *Mailbox {
	return &Mailbox{
		cfg:    cfg,
		mails:  make(map[string]*mailEntry),
		claims: make(map[string]Claim),
	}
}

// Configure replaces the bounds of the mailbox.
func (m *Mailbox) Configure(cfg MailboxConfig) error {
	return errNotImplemented
}

// Config returns the bounds the mailbox was built with.
func (m *Mailbox) Config() MailboxConfig {
	return m.cfg
}

// Deliver records one message with its attachments and expiry time.
func (m *Mailbox) Deliver(mailID, sender, subject string, attachments map[string]int, expireAt int64) (Mail, error) {
	return Mail{}, errNotImplemented
}

// Mail returns the public view of one message.
func (m *Mailbox) Mail(mailID string) (Mail, bool) {
	return Mail{}, false
}

// Mailbox lists message identifiers in delivery order.
func (m *Mailbox) Mailbox() []string {
	return nil
}

// Claim removes the unclaimed attachments of one message into a claim.
func (m *Mailbox) Claim(mailID string, now int64) (Claim, error) {
	return Claim{}, errNotImplemented
}

// ClaimAll claims every unread and unexpired message at once.
func (m *Mailbox) ClaimAll(now int64) ([]Claim, error) {
	return nil, errNotImplemented
}

// Delete removes one message and releases its attachment capacity.
func (m *Mailbox) Delete(mailID string) error {
	return errNotImplemented
}

// MarkRead marks one message as read without claiming its attachments.
func (m *Mailbox) MarkRead(mailID string) (Mail, error) {
	return Mail{}, errNotImplemented
}

// Expire marks every message whose expiry has passed and reports how many.
func (m *Mailbox) Expire(now int64) int {
	return 0
}

// SetExpiry changes the expiry time of one message and advances its generation.
func (m *Mailbox) SetExpiry(mailID string, expireAt int64) (Mail, error) {
	return Mail{}, errNotImplemented
}

// AttachmentCount reports how many attachment kinds one message carries.
func (m *Mailbox) AttachmentCount(mailID string) int {
	return 0
}

// AttachmentUnits reports the unclaimed attachment units of one message.
func (m *Mailbox) AttachmentUnits(mailID string) int {
	return 0
}

// TotalAttachments reports the unclaimed attachment units of the mailbox.
func (m *Mailbox) TotalAttachments() int {
	return 0
}

// Claimed reports whether one message has been claimed.
func (m *Mailbox) Claimed(mailID string) bool {
	return false
}

// Pending reports the number of unread messages.
func (m *Mailbox) Pending() int {
	return 0
}

// CountByState reports the messages in one state.
func (m *Mailbox) CountByState(state string) int {
	return 0
}

// Stats reports the counters of the mailbox.
func (m *Mailbox) Stats() MailStats {
	return MailStats{}
}

// Snapshot exports the messages, unclaimed attachments, claims and counters.
func (m *Mailbox) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole mailbox state with a snapshot.
func (m *Mailbox) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the mailbox and its counters.
func (m *Mailbox) Reset() error {
	return errNotImplemented
}

// Usage reports the number of stored messages.
func (m *Mailbox) Usage() int {
	return 0
}

// Order lists message identifiers in delivery order.
func (m *Mailbox) Order() []string {
	return nil
}

// NextExpiry reports the message with the earliest expiry time.
func (m *Mailbox) NextExpiry() (string, bool) {
	return "", false
}

// ClaimHistory returns the claim recorded for one message.
func (m *Mailbox) ClaimHistory(mailID string) (Claim, bool) {
	return Claim{}, false
}

// mailSnapshot is the serialized form written by Snapshot.
type mailSnapshot struct {
	Config MailboxConfig
	Seq    uint64
	Mails  []Mail
	Claims []Claim
	Stats  MailStats
}

// marshalMailSnapshot encodes a snapshot.
func marshalMailSnapshot(snap mailSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validMailboxConfig reports whether the bounds are usable.
func validMailboxConfig(cfg MailboxConfig) bool {
	return cfg.MaxMails > 0 && cfg.MaxAttachments > 0 && cfg.MaxClaimUnits > 0
}
