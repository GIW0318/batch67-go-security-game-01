package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported while sending, opening, claiming and expiring mail.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrMailExists      = errors.New("mail already exists")
	ErrMailMissing     = errors.New("mail not found")
	ErrMailState       = errors.New("mail is not in a usable state")
	ErrMailLimit       = errors.New("mail limit reached")
	ErrMailboxFull     = errors.New("recipient mailbox is full")
	ErrAttachmentLimit = errors.New("attachment count exceeds the configured limit")
	ErrDayBackwards    = errors.New("day does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Mail states kept by the ledger.
const (
	MailUnread  = "unread"
	MailRead    = "read"
	MailClaimed = "claimed"
	MailExpired = "expired"
)

const (
	mailSnapshotVersion = 1
	maxExpireInspected  = 32
)

// MailConfig bounds one mail ledger.
type MailConfig struct {
	MaxMails       int // live mails, unread, read or claimed
	MaxMailbox     int // live mails one recipient may hold
	MaxAttachments int // attachments on one mail
	MailTTL        int // days a mail stays claimable
	ExpireBudget   int // mail records inspected by one expiry pass
}

// MailRequest asks to send one mail with attachments.
type MailRequest struct {
	MailID      string
	SenderID    string
	RecipientID string
	Attachments int
}

// Mail is the visible record of one mail. The attachment count is visible;
// the per-attachment claim marks stay inside the ledger.
type Mail struct {
	MailID      string
	SenderID    string
	RecipientID string
	Attachments int
	State       string
	Sent        uint64
	Expires     uint64
	Sequence    uint64
	Generation  uint64
}

// ClaimReport is the outcome of claiming the attachments of one mail.
type ClaimReport struct {
	MailID     string
	Claimed    int
	Generation uint64
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Day        uint64
	Examined   int // mail records inspected in this pass
	Expired    int // mails moved to the expired state
	Retained   int // inspected mails that stayed live
	Returned   int // unclaimed attachments credited back to their senders
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// CompactionReport is the outcome of one mail compaction.
type CompactionReport struct {
	MailsBefore int
	MailsAfter  int
	Dropped     int // expired mail records removed
	Generation  uint64
}

// MailboxReport summarises one recipient mailbox.
type MailboxReport struct {
	Mails       int // unread, read or claimed mails in the mailbox
	Unread      int
	Attachments int // unclaimed attachments in the mailbox
	Generation  uint64
}

// MailStats counts the activity of one mail ledger.
type MailStats struct {
	Live         int // unread plus read plus claimed
	Unread       int
	Read         int
	Claimed      int
	Mails        int // records retained, including expired records
	Attachments  int // unclaimed attachments in live mails
	Sent         int64
	Opened       int64
	ClaimedTotal int64
	Deleted      int64
	Expired      int64
	Returned     int64
	Rejected     int64
	Generation   uint64
}

type mailboxCounts struct {
	mails   int
	unread  int
	pending int
}

// mailRecord is one mail plus its claim summary and scan-list links.
type mailRecord struct {
	mail     Mail
	claimed  int
	boxPos   int
	scanPrev *mailRecord
	scanNext *mailRecord
}

// MailAttachmentLedger arbitrates mail records, recipient mailboxes, claim
// marks and attachment expiry over one shared book.
type MailAttachmentLedger struct {
	cfg MailConfig

	mu          sync.Mutex
	day         uint64
	generation  uint64
	sequence    uint64
	cursor      uint64
	mails       map[string]*mailRecord
	byRecipient map[string][]Mail
	bySender    map[string][]string
	mailboxes   map[string]*mailboxCounts

	scanHead   *mailRecord
	scanTail   *mailRecord
	scanCursor *mailRecord

	stats MailStats
}

// NewMailAttachmentLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at day 0 and generation 1.
func NewMailAttachmentLedger(cfg MailConfig) *MailAttachmentLedger {
	return &MailAttachmentLedger{
		cfg:         cfg,
		generation:  1,
		mails:       make(map[string]*mailRecord),
		byRecipient: make(map[string][]Mail),
		bySender:    make(map[string][]string),
		mailboxes:   make(map[string]*mailboxCounts),
		stats:       MailStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *MailAttachmentLedger) Config() MailConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// live mail in place. Invalid bounds are rejected unchanged.
func (l *MailAttachmentLedger) Configure(cfg MailConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validMailConfig(cfg) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

// Day reports the current ledger day.
func (l *MailAttachmentLedger) Day() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.day
}

// AdvanceDay moves the ledger to a day that is not earlier than the current
// one.
func (l *MailAttachmentLedger) AdvanceDay(day uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if day < l.day {
		return l.rejectLocked(ErrDayBackwards)
	}
	l.day = day
	return nil
}

// Generation reports the current book generation. Configure advances it.
func (l *MailAttachmentLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Send registers one unread mail with attachments for a recipient. The mail
// identifier must be new, sender and recipient must be set, the attachment
// count must fit the configured limit, the total mail headroom must not be
// exhausted and the recipient mailbox must have room. An accepted mail
// expires MailTTL days after the current day.
func (l *MailAttachmentLedger) Send(req MailRequest) (Mail, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blankIdentifier(req.MailID) || blankIdentifier(req.SenderID) || blankIdentifier(req.RecipientID) {
		return Mail{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.mails[req.MailID]; exists {
		return Mail{}, l.rejectLocked(ErrMailExists)
	}
	if req.Attachments < 0 {
		return Mail{}, l.rejectLocked(ErrInvalidArgument)
	}
	if req.Attachments > l.cfg.MaxAttachments {
		return Mail{}, l.rejectLocked(ErrAttachmentLimit)
	}
	if l.stats.Live >= l.cfg.MaxMails {
		return Mail{}, l.rejectLocked(ErrMailLimit)
	}
	recipient := l.mailboxes[req.RecipientID]
	if recipient != nil && recipient.mails >= l.cfg.MaxMailbox {
		return Mail{}, l.rejectLocked(ErrMailboxFull)
	}

	l.sequence++
	sequence := l.sequence
	mail := Mail{
		MailID:      req.MailID,
		SenderID:    req.SenderID,
		RecipientID: req.RecipientID,
		Attachments: req.Attachments,
		State:       MailUnread,
		Sent:        l.day,
		Expires:     addMailDays(l.day, l.cfg.MailTTL),
		Sequence:    sequence,
		Generation:  l.generation,
	}
	record := &mailRecord{mail: mail}
	l.mails[mail.MailID] = record

	recipientBox := l.byRecipient[mail.RecipientID]
	record.boxPos = len(recipientBox)
	l.byRecipient[mail.RecipientID] = append(recipientBox, mail)
	l.bySender[mail.SenderID] = append(l.bySender[mail.SenderID], mail.MailID)

	if recipient == nil {
		recipient = &mailboxCounts{}
		l.mailboxes[mail.RecipientID] = recipient
	}
	recipient.mails++
	recipient.unread++
	recipient.pending += mail.Attachments

	l.stats.Mails++
	l.stats.Live++
	l.stats.Unread++
	l.stats.Sent++
	l.stats.Attachments += mail.Attachments
	l.appendScanLocked(record)

	return record.mail, nil
}

// Open moves one unread mail to the read state. A read, claimed or expired
// mail cannot be opened again.
func (l *MailAttachmentLedger) Open(mailID string) (Mail, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blankIdentifier(mailID) {
		return Mail{}, l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.mails[mailID]
	if !exists {
		return Mail{}, l.rejectLocked(ErrMailMissing)
	}
	if record.mail.State != MailUnread {
		return Mail{}, l.rejectLocked(ErrMailState)
	}

	record.mail.State = MailRead
	l.stats.Unread--
	l.stats.Read++
	l.stats.Opened++
	if counts := l.mailboxes[record.mail.RecipientID]; counts != nil {
		counts.unread--
	}
	l.syncRecipientViewLocked(record)
	return record.mail, nil
}

// Claim hands the attachments of one read mail to its recipient exactly once.
// The mail must have been opened first; a claimed or expired mail cannot be
// claimed again.
func (l *MailAttachmentLedger) Claim(mailID string) (ClaimReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blankIdentifier(mailID) {
		return ClaimReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.mails[mailID]
	if !exists {
		return ClaimReport{}, l.rejectLocked(ErrMailMissing)
	}
	if record.mail.State != MailRead {
		return ClaimReport{}, l.rejectLocked(ErrMailState)
	}

	attachments := record.mail.Attachments
	record.mail.State = MailClaimed
	record.claimed = attachments
	if counts := l.mailboxes[record.mail.RecipientID]; counts != nil {
		counts.pending -= attachments
	}
	l.syncRecipientViewLocked(record)

	l.stats.Read--
	l.stats.Claimed++
	l.stats.ClaimedTotal++
	l.stats.Attachments -= attachments

	return ClaimReport{
		MailID:     mailID,
		Claimed:    attachments,
		Generation: l.generation,
	}, nil
}

// Delete removes one claimed or expired mail from the ledger and from its
// recipient mailbox. An unread or read mail cannot be deleted.
func (l *MailAttachmentLedger) Delete(mailID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blankIdentifier(mailID) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.mails[mailID]
	if !exists {
		return l.rejectLocked(ErrMailMissing)
	}

	switch record.mail.State {
	case MailClaimed:
		if counts := l.mailboxes[record.mail.RecipientID]; counts != nil {
			counts.mails--
		}
		l.stats.Live--
		l.stats.Claimed--
	case MailExpired:
		// Expiry already released the mailbox and live counters.
	default:
		return l.rejectLocked(ErrMailState)
	}

	senderID := record.mail.SenderID
	delete(l.mails, mailID)

	l.removeRecipientViewLocked(record)
	l.bySender[senderID] = removeMailID(l.bySender[senderID], mailID)
	if len(l.bySender[senderID]) == 0 {
		delete(l.bySender, senderID)
	}

	l.removeScanNodeLocked(record)
	l.stats.Mails--
	l.stats.Deleted++
	return nil
}

// Mail reports one mail, including expired records that have not been
// compacted yet.
func (l *MailAttachmentLedger) Mail(mailID string) (Mail, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.mails[mailID]
	if !ok {
		return Mail{}, false
	}
	return record.mail, true
}

// Mailbox reports every mail of one recipient in send order, including
// claimed and expired records that have not been compacted yet.
func (l *MailAttachmentLedger) Mailbox(recipientID string) []Mail {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.byRecipient[recipientID]
}

// MailboxCount reports how many unread, read or claimed mails one recipient
// holds. Expired mails no longer occupy the mailbox.
func (l *MailAttachmentLedger) MailboxCount(recipientID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if counts := l.mailboxes[recipientID]; counts != nil {
		return counts.mails
	}
	return 0
}

// Unread reports how many unread mails one recipient holds.
func (l *MailAttachmentLedger) Unread(recipientID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if counts := l.mailboxes[recipientID]; counts != nil {
		return counts.unread
	}
	return 0
}

// PendingAttachments reports the unclaimed attachments held by the unread
// and read mails of one recipient.
func (l *MailAttachmentLedger) PendingAttachments(recipientID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if counts := l.mailboxes[recipientID]; counts != nil {
		return counts.pending
	}
	return 0
}

// SenderMails reports every mail sent by one sender in send order, including
// terminal records that have not been compacted yet.
func (l *MailAttachmentLedger) SenderMails(senderID string) []Mail {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := l.bySender[senderID]
	mails := make([]Mail, 0, len(ids))
	for _, id := range ids {
		if record, ok := l.mails[id]; ok {
			mails = append(mails, record.mail)
		}
	}
	return mails
}

// MailboxStats reports the counters of one recipient mailbox.
func (l *MailAttachmentLedger) MailboxStats(recipientID string) MailboxReport {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := MailboxReport{Generation: l.generation}
	if counts := l.mailboxes[recipientID]; counts != nil {
		report.Mails = counts.mails
		report.Unread = counts.unread
		report.Attachments = counts.pending
	}
	return report
}

// Stats reports the counters of the ledger.
func (l *MailAttachmentLedger) Stats() MailStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Expire moves the ledger to the given day and moves mails whose expiry is at
// or before it to the expired state. One pass inspects at most ExpireBudget
// records and resumes from where the previous pass stopped. Attachments that
// were never claimed are credited back to their senders.
func (l *MailAttachmentLedger) Expire(day uint64) (ExpireReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := boundedExpireBudget(l.cfg.ExpireBudget)
	if budget <= 0 {
		return ExpireReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	if day < l.day {
		return ExpireReport{}, l.rejectLocked(ErrDayBackwards)
	}
	l.day = day

	report := ExpireReport{
		Day:        day,
		BudgetLeft: budget,
		Generation: l.generation,
	}
	current := l.scanCursor
	if current == nil {
		current = l.scanHead
	}

	for report.Examined < budget && current != nil {
		next := current.scanNext
		report.Examined++

		if current.mail.State != MailExpired && current.mail.Expires <= day {
			l.expireRecordLocked(current, &report)
		}

		if next != nil {
			l.scanCursor = next
			l.cursor = next.mail.Sequence
		} else {
			l.scanCursor = l.scanHead
			if l.scanHead != nil {
				l.cursor = l.scanHead.mail.Sequence
			} else {
				l.cursor = 0
			}
		}
		current = next
	}

	report.Retained = report.Examined - report.Expired
	report.BudgetLeft = budget - report.Examined
	report.Generation = l.generation
	return report, nil
}

// Compact drops expired mail records and their mailbox links. Unread, read
// and claimed mails, send order and mailbox counts must be preserved.
func (l *MailAttachmentLedger) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := CompactionReport{
		MailsBefore: len(l.mails),
		Generation:  l.generation,
	}

	var keptTail *mailRecord
	current := l.scanHead
	for current != nil {
		next := current.scanNext
		if current.mail.State == MailExpired {
			delete(l.mails, current.mail.MailID)

			if keptTail != nil {
				keptTail.scanNext = next
			} else {
				l.scanHead = next
			}
			if next != nil {
				next.scanPrev = keptTail
			} else {
				l.scanTail = keptTail
			}

			if l.scanCursor == current {
				l.scanCursor = next
				if next != nil {
					l.cursor = next.mail.Sequence
				} else {
					l.cursor = 0
				}
			}

			current.scanPrev = nil
			current.scanNext = nil
			report.Dropped++
		} else {
			keptTail = current
		}
		current = next
	}

	recipientMails := make(map[string][]Mail)
	senderIndex := make(map[string][]string)
	for current = l.scanHead; current != nil; current = current.scanNext {
		mailID := current.mail.MailID
		recipientBox := recipientMails[current.mail.RecipientID]
		current.boxPos = len(recipientBox)
		recipientMails[current.mail.RecipientID] = append(recipientBox, current.mail)
		senderIndex[current.mail.SenderID] = append(senderIndex[current.mail.SenderID], mailID)
	}
	l.byRecipient = recipientMails
	l.bySender = senderIndex

	report.MailsAfter = len(l.mails)
	l.stats.Mails = report.MailsAfter
	return report, nil
}

// Snapshot exports the ledger as opaque bytes.
func (l *MailAttachmentLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	recipientIndex := make(map[string][]string, len(l.byRecipient))
	for recipientID, box := range l.byRecipient {
		ids := make([]string, len(box))
		for index, mail := range box {
			ids[index] = mail.MailID
		}
		recipientIndex[recipientID] = ids
	}

	snapshot := mailAttachmentSnapshot{
		Version:        mailSnapshotVersion,
		Config:         l.cfg,
		Day:            l.day,
		Generation:     l.generation,
		Sequence:       l.sequence,
		Cursor:         l.cursor,
		Mails:          make([]Mail, 0, len(l.mails)),
		ClaimCounts:    make(map[string]int),
		RecipientIndex: recipientIndex,
		SenderIndex:    l.bySender,
		Stats:          l.stats,
	}

	for record := l.scanHead; record != nil; record = record.scanNext {
		snapshot.Mails = append(snapshot.Mails, record.mail)
		if record.claimed > 0 {
			snapshot.ClaimCounts[record.mail.MailID] = record.claimed
		}
	}
	return marshalMailAttachmentSnapshot(snapshot)
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries its own bounds.
func (l *MailAttachmentLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot mailAttachmentSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildMailLedgerFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.day = restored.day
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.cursor = restored.cursor
	l.mails = restored.mails
	l.byRecipient = restored.byRecipient
	l.bySender = restored.bySender
	l.mailboxes = restored.mailboxes
	l.scanHead = restored.scanHead
	l.scanTail = restored.scanTail
	l.scanCursor = restored.scanCursor
	l.stats = restored.stats
	return nil
}

// mailAttachmentSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the mailbox indexes or the claim marks
// directly.
type mailAttachmentSnapshot struct {
	Version        int
	Config         MailConfig
	Day            uint64
	Generation     uint64
	Sequence       uint64
	Cursor         uint64
	Mails          []Mail
	ClaimCounts    map[string]int
	RecipientIndex map[string][]string
	SenderIndex    map[string][]string
	Stats          MailStats
}

// validMailConfig reports whether the bounds are usable.
func validMailConfig(cfg MailConfig) bool {
	return cfg.MaxMails > 0 &&
		cfg.MaxMailbox > 0 &&
		cfg.MaxAttachments > 0 &&
		cfg.MailTTL > 0 &&
		cfg.ExpireBudget > 0
}

func boundedExpireBudget(configured int) int {
	if configured <= 0 {
		return 0
	}
	if configured > maxExpireInspected {
		return maxExpireInspected
	}
	return configured
}

func addMailDays(day uint64, ttl int) uint64 {
	added := uint64(ttl)
	if day > ^uint64(0)-added {
		return ^uint64(0)
	}
	return day + added
}

func blankIdentifier(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (l *MailAttachmentLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}

func (l *MailAttachmentLedger) appendScanLocked(record *mailRecord) {
	if l.scanTail == nil {
		l.scanHead = record
		l.scanTail = record
		return
	}
	l.scanTail.scanNext = record
	record.scanPrev = l.scanTail
	l.scanTail = record
}

func (l *MailAttachmentLedger) removeScanNodeLocked(record *mailRecord) {
	if record.scanPrev != nil {
		record.scanPrev.scanNext = record.scanNext
	} else {
		l.scanHead = record.scanNext
	}
	if record.scanNext != nil {
		record.scanNext.scanPrev = record.scanPrev
	} else {
		l.scanTail = record.scanPrev
	}

	if l.scanCursor == record {
		l.scanCursor = record.scanNext
		if l.scanCursor != nil {
			l.cursor = l.scanCursor.mail.Sequence
		} else {
			l.cursor = 0
		}
	}

	record.scanPrev = nil
	record.scanNext = nil
}

func removeMailID(ids []string, mailID string) []string {
	for index, id := range ids {
		if id == mailID {
			return append(ids[:index], ids[index+1:]...)
		}
	}
	return ids
}

func (l *MailAttachmentLedger) syncRecipientViewLocked(record *mailRecord) {
	box := l.byRecipient[record.mail.RecipientID]
	position := record.boxPos
	if position >= 0 && position < len(box) && box[position].MailID == record.mail.MailID {
		box[position] = record.mail
	}
}

func (l *MailAttachmentLedger) removeRecipientViewLocked(record *mailRecord) {
	recipientID := record.mail.RecipientID
	mailID := record.mail.MailID
	box := l.byRecipient[recipientID]
	position := record.boxPos
	if position < 0 || position >= len(box) || box[position].MailID != mailID {
		position = -1
		for index, mail := range box {
			if mail.MailID == mailID {
				position = index
				break
			}
		}
	}
	if position < 0 {
		return
	}

	box = append(box[:position], box[position+1:]...)
	for index := position; index < len(box); index++ {
		if remaining := l.mails[box[index].MailID]; remaining != nil {
			remaining.boxPos = index
		}
	}
	if len(box) == 0 {
		delete(l.byRecipient, recipientID)
		return
	}
	l.byRecipient[recipientID] = box
}

func (l *MailAttachmentLedger) expireRecordLocked(record *mailRecord, report *ExpireReport) {
	mail := &record.mail
	returned := 0
	counts := l.mailboxes[mail.RecipientID]

	switch mail.State {
	case MailUnread:
		returned = mail.Attachments
		l.stats.Unread--
		l.stats.Attachments -= returned
		if counts != nil {
			counts.unread--
			counts.pending -= returned
		}
	case MailRead:
		returned = mail.Attachments
		l.stats.Read--
		l.stats.Attachments -= returned
		if counts != nil {
			counts.pending -= returned
		}
	case MailClaimed:
		l.stats.Claimed--
	default:
		return
	}

	if counts != nil {
		counts.mails--
	}
	l.stats.Live--
	mail.State = MailExpired
	l.syncRecipientViewLocked(record)
	l.stats.Expired++
	l.stats.Returned += int64(returned)
	report.Expired++
	report.Returned += returned
}

func marshalMailAttachmentSnapshot(snap mailAttachmentSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func buildMailLedgerFromSnapshot(snapshot mailAttachmentSnapshot) (*MailAttachmentLedger, error) {
	if snapshot.Version != mailSnapshotVersion ||
		!validMailConfig(snapshot.Config) ||
		snapshot.Generation == 0 ||
		snapshot.Stats.Generation != snapshot.Generation ||
		snapshot.RecipientIndex == nil ||
		snapshot.SenderIndex == nil {
		return nil, ErrBadSnapshot
	}

	records := make(map[string]*mailRecord, len(snapshot.Mails))
	ordered := make([]*mailRecord, 0, len(snapshot.Mails))
	var maxSequence uint64

	for _, visible := range snapshot.Mails {
		if blankIdentifier(visible.MailID) ||
			blankIdentifier(visible.SenderID) ||
			blankIdentifier(visible.RecipientID) ||
			visible.Attachments < 0 ||
			visible.Attachments > snapshot.Config.MaxAttachments ||
			visible.Sequence == 0 ||
			visible.Generation == 0 ||
			visible.Generation > snapshot.Generation ||
			visible.Expires < visible.Sent {
			return nil, ErrBadSnapshot
		}

		switch visible.State {
		case MailUnread, MailRead, MailClaimed, MailExpired:
		default:
			return nil, ErrBadSnapshot
		}
		if _, exists := records[visible.MailID]; exists {
			return nil, ErrBadSnapshot
		}

		claimed := snapshot.ClaimCounts[visible.MailID]
		if claimed < 0 || claimed > visible.Attachments {
			return nil, ErrBadSnapshot
		}
		switch visible.State {
		case MailClaimed:
			if claimed != visible.Attachments {
				return nil, ErrBadSnapshot
			}
		case MailUnread, MailRead:
			if claimed != 0 {
				return nil, ErrBadSnapshot
			}
		}

		record := &mailRecord{mail: visible, claimed: claimed}
		records[visible.MailID] = record
		ordered = append(ordered, record)
		if visible.Sequence > maxSequence {
			maxSequence = visible.Sequence
		}
	}

	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].mail.Sequence < ordered[j].mail.Sequence
	})
	for index := 1; index < len(ordered); index++ {
		if ordered[index].mail.Sequence == ordered[index-1].mail.Sequence {
			return nil, ErrBadSnapshot
		}
	}
	if snapshot.Sequence < maxSequence {
		return nil, ErrBadSnapshot
	}

	bySequence := make(map[uint64]*mailRecord, len(ordered))
	for _, record := range ordered {
		bySequence[record.mail.Sequence] = record
	}
	if snapshot.Cursor != 0 {
		if _, ok := bySequence[snapshot.Cursor]; !ok {
			return nil, ErrBadSnapshot
		}
	}

	recipientCounts := make(map[string]*mailboxCounts, len(snapshot.RecipientIndex))
	indexedRecipients := make(map[string]struct{}, len(records))
	if err := validateRecipientSnapshotIndex(snapshot.RecipientIndex, records, recipientCounts, indexedRecipients); err != nil {
		return nil, err
	}

	senderIndexed := make(map[string]struct{}, len(records))
	if err := validateSenderSnapshotIndex(snapshot.SenderIndex, records, senderIndexed); err != nil {
		return nil, err
	}

	for mailID := range records {
		if _, ok := indexedRecipients[mailID]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := senderIndexed[mailID]; !ok {
			return nil, ErrBadSnapshot
		}
	}

	var live, unread, read, claimedCount, claimedHistory, currentExpired int
	var pendingAttachments int
	var expiredUnclaimed int
	for _, record := range ordered {
		mail := record.mail
		switch mail.State {
		case MailUnread:
			live++
			unread++
			pendingAttachments += mail.Attachments
		case MailRead:
			live++
			read++
			pendingAttachments += mail.Attachments
		case MailClaimed:
			live++
			claimedCount++
			claimedHistory++
		case MailExpired:
			currentExpired++
			if record.claimed == 0 {
				expiredUnclaimed += mail.Attachments
			}
			if record.claimed > 0 {
				claimedHistory++
			}
		}
	}

	stats := snapshot.Stats
	if stats.Mails != len(records) ||
		stats.Live != live ||
		stats.Unread != unread ||
		stats.Read != read ||
		stats.Claimed != claimedCount ||
		stats.Attachments != pendingAttachments ||
		stats.Generation != snapshot.Generation ||
		stats.Sent < int64(len(records)) ||
		stats.Opened < int64(read+claimedCount) ||
		stats.ClaimedTotal < int64(claimedHistory) ||
		stats.Expired < int64(currentExpired) ||
		stats.Returned < int64(expiredUnclaimed) {
		return nil, ErrBadSnapshot
	}

	recipientMails := make(map[string][]Mail, len(snapshot.RecipientIndex))
	for recipientID, ids := range snapshot.RecipientIndex {
		box := make([]Mail, 0, len(ids))
		for position, mailID := range ids {
			record := records[mailID]
			record.boxPos = position
			box = append(box, record.mail)
		}
		recipientMails[recipientID] = box
	}

	restored := &MailAttachmentLedger{
		cfg:         snapshot.Config,
		day:         snapshot.Day,
		generation:  snapshot.Generation,
		sequence:    snapshot.Sequence,
		cursor:      snapshot.Cursor,
		mails:       records,
		byRecipient: recipientMails,
		bySender:    snapshot.SenderIndex,
		mailboxes:   recipientCounts,
		stats:       stats,
	}

	for index, record := range ordered {
		if index > 0 {
			previous := ordered[index-1]
			previous.scanNext = record
			record.scanPrev = previous
		}
	}
	if len(ordered) > 0 {
		restored.scanHead = ordered[0]
		restored.scanTail = ordered[len(ordered)-1]
		if snapshot.Cursor != 0 {
			restored.scanCursor = bySequence[snapshot.Cursor]
		} else {
			restored.scanCursor = ordered[0]
		}
	}
	return restored, nil
}

func validateRecipientSnapshotIndex(
	index map[string][]string,
	records map[string]*mailRecord,
	counts map[string]*mailboxCounts,
	indexed map[string]struct{},
) error {
	for recipientID, ids := range index {
		if blankIdentifier(recipientID) {
			return ErrBadSnapshot
		}
		count := &mailboxCounts{}
		var previousSequence uint64
		seen := make(map[string]struct{}, len(ids))

		for _, mailID := range ids {
			if blankIdentifier(mailID) {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[mailID]; duplicate {
				return ErrBadSnapshot
			}
			seen[mailID] = struct{}{}

			record, ok := records[mailID]
			if !ok {
				return ErrBadSnapshot
			}
			mail := record.mail
			if mail.RecipientID != recipientID || mail.Sequence <= previousSequence {
				return ErrBadSnapshot
			}
			previousSequence = mail.Sequence
			indexed[mailID] = struct{}{}

			switch mail.State {
			case MailUnread:
				count.mails++
				count.unread++
				count.pending += mail.Attachments
			case MailRead:
				count.mails++
				count.pending += mail.Attachments
			case MailClaimed:
				count.mails++
			case MailExpired:
			}
		}
		counts[recipientID] = count
	}
	return nil
}

func validateSenderSnapshotIndex(
	index map[string][]string,
	records map[string]*mailRecord,
	indexed map[string]struct{},
) error {
	for senderID, ids := range index {
		if blankIdentifier(senderID) {
			return ErrBadSnapshot
		}
		var previousSequence uint64
		seen := make(map[string]struct{}, len(ids))

		for _, mailID := range ids {
			if blankIdentifier(mailID) {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[mailID]; duplicate {
				return ErrBadSnapshot
			}
			seen[mailID] = struct{}{}

			record, ok := records[mailID]
			if !ok {
				return ErrBadSnapshot
			}
			mail := record.mail
			if mail.SenderID != senderID || mail.Sequence <= previousSequence {
				return ErrBadSnapshot
			}
			previousSequence = mail.Sequence
			indexed[mailID] = struct{}{}
		}
	}
	return nil
}
