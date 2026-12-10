package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-mail-attachment-ledger"
)

func testMailConfig() impl.MailConfig {
	return impl.MailConfig{
		MaxMails:       64,
		MaxMailbox:     8,
		MaxAttachments: 4,
		MailTTL:        2,
		ExpireBudget:   4,
	}
}

func newMailLedger(t *testing.T) *impl.MailAttachmentLedger {
	t.Helper()
	return impl.NewMailAttachmentLedger(testMailConfig())
}

func sendMail(t *testing.T, ledger *impl.MailAttachmentLedger, mailID, senderID, recipientID string, attachments int) impl.Mail {
	t.Helper()
	mail, err := ledger.Send(impl.MailRequest{MailID: mailID, SenderID: senderID, RecipientID: recipientID, Attachments: attachments})
	if err != nil {
		t.Fatalf("Send(%s, %s, %s, %d): %v", mailID, senderID, recipientID, attachments, err)
	}
	return mail
}

func openMail(t *testing.T, ledger *impl.MailAttachmentLedger, mailID string) impl.Mail {
	t.Helper()
	mail, err := ledger.Open(mailID)
	if err != nil {
		t.Fatalf("Open(%s): %v", mailID, err)
	}
	return mail
}

func claimMail(t *testing.T, ledger *impl.MailAttachmentLedger, mailID string) impl.ClaimReport {
	t.Helper()
	report, err := ledger.Claim(mailID)
	if err != nil {
		t.Fatalf("Claim(%s): %v", mailID, err)
	}
	return report
}

func TestNewMailLedgerReportsEmptyState(t *testing.T) {
	ledger := newMailLedger(t)
	if got := ledger.Config(); got != testMailConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testMailConfig())
	}
	if got := ledger.Day(); got != 0 {
		t.Fatalf("Day() = %d, want 0 before any advance", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Mail("mail-1"); ok {
		t.Fatal("Mail reported a mail that was never sent")
	}
	if got := ledger.Mailbox("alice"); len(got) != 0 {
		t.Fatalf("Mailbox(alice) = %+v, want no mail", got)
	}
	if got := ledger.MailboxCount("alice"); got != 0 {
		t.Fatalf("MailboxCount(alice) = %d, want 0", got)
	}
	if got := ledger.Unread("alice"); got != 0 {
		t.Fatalf("Unread(alice) = %d, want 0", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 0 {
		t.Fatalf("PendingAttachments(alice) = %d, want 0", got)
	}
	if got := ledger.SenderMails("bob"); len(got) != 0 {
		t.Fatalf("SenderMails(bob) = %+v, want no mail", got)
	}
	mailbox := ledger.MailboxStats("alice")
	if mailbox.Mails != 0 || mailbox.Unread != 0 || mailbox.Attachments != 0 {
		t.Fatalf("MailboxStats(alice) = %+v, want an empty mailbox", mailbox)
	}
	stats := ledger.Stats()
	if stats.Live != 0 || stats.Unread != 0 || stats.Read != 0 || stats.Claimed != 0 || stats.Mails != 0 || stats.Attachments != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Sent != 0 || stats.Opened != 0 || stats.ClaimedTotal != 0 || stats.Deleted != 0 || stats.Expired != 0 || stats.Returned != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want no rejections at generation 1", stats)
	}
	first := sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	if first.MailID != "mail-1" || first.SenderID != "bob" || first.RecipientID != "alice" {
		t.Fatalf("first mail = %+v, want mail-1 from bob to alice", first)
	}
	if first.Attachments != 2 || first.State != impl.MailUnread {
		t.Fatalf("first mail = %+v, want two unread attachments", first)
	}
	if first.Sent != 0 || first.Expires != 2 || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first mail = %+v, want sequence 1 until day 2", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	ledger := newMailLedger(t)
	tight := testMailConfig()
	tight.MaxMailbox = 2
	tight.MaxAttachments = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	sendMail(t, ledger, "mail-1", "bob", "alice", 1)
	sendMail(t, ledger, "mail-2", "carol", "alice", 1)
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-3", SenderID: "dave", RecipientID: "alice", Attachments: 1}); !errors.Is(err, impl.ErrMailboxFull) {
		t.Fatalf("Send past the configured mailbox = %v, want ErrMailboxFull", err)
	}
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-4", SenderID: "dave", RecipientID: "alice", Attachments: 2}); !errors.Is(err, impl.ErrAttachmentLimit) {
		t.Fatalf("Send past the configured attachments = %v, want ErrAttachmentLimit", err)
	}
	stats := ledger.Stats()
	if stats.Sent != 2 || stats.Live != 2 || stats.Unread != 2 || stats.Attachments != 2 {
		t.Fatalf("Stats() = %+v, want two unread mails holding two attachments", stats)
	}
	if stats.Rejected != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", stats.Rejected)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newMailLedger(t)
	base := ledger.Config()
	invalid := []impl.MailConfig{
		{MaxMails: 0, MaxMailbox: 8, MaxAttachments: 4, MailTTL: 2, ExpireBudget: 4},
		{MaxMails: 64, MaxMailbox: 0, MaxAttachments: 4, MailTTL: 2, ExpireBudget: 4},
		{MaxMails: 64, MaxMailbox: 8, MaxAttachments: 0, MailTTL: 2, ExpireBudget: 4},
		{MaxMails: 64, MaxMailbox: 8, MaxAttachments: 4, MailTTL: 0, ExpireBudget: 4},
		{MaxMails: 64, MaxMailbox: 8, MaxAttachments: 4, MailTTL: 2, ExpireBudget: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() after a backwards advance = %d, want 1", got)
	}
}

func TestSendCreatesUnreadMail(t *testing.T) {
	ledger := newMailLedger(t)
	first := sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	if first.MailID != "mail-1" || first.SenderID != "bob" || first.RecipientID != "alice" {
		t.Fatalf("first mail = %+v, want mail-1 from bob to alice", first)
	}
	if first.Attachments != 2 || first.State != impl.MailUnread {
		t.Fatalf("first mail = %+v, want two unread attachments", first)
	}
	if first.Sent != 0 || first.Expires != 2 || first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first mail = %+v, want sequence 1 until day 2", first)
	}
	second := sendMail(t, ledger, "mail-2", "carol", "alice", 1)
	if second.Sequence != 2 || second.Expires != 2 {
		t.Fatalf("second mail = %+v, want sequence 2 until day 2", second)
	}
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-1", SenderID: "dave", RecipientID: "alice", Attachments: 1}); !errors.Is(err, impl.ErrMailExists) {
		t.Fatalf("duplicate Send = %v, want ErrMailExists", err)
	}
	if got := ledger.Mailbox("alice"); len(got) != 2 || got[0].MailID != "mail-1" || got[1].MailID != "mail-2" {
		t.Fatalf("Mailbox(alice) = %+v, want mail-1 then mail-2", got)
	}
	if got := ledger.MailboxCount("alice"); got != 2 {
		t.Fatalf("MailboxCount(alice) = %d, want 2", got)
	}
	if got := ledger.Unread("alice"); got != 2 {
		t.Fatalf("Unread(alice) = %d, want 2", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 3 {
		t.Fatalf("PendingAttachments(alice) = %d, want 3", got)
	}
	if got := ledger.SenderMails("bob"); len(got) != 1 || got[0].MailID != "mail-1" {
		t.Fatalf("SenderMails(bob) = %+v, want only mail-1", got)
	}
	mailbox := ledger.MailboxStats("alice")
	if mailbox.Mails != 2 || mailbox.Unread != 2 || mailbox.Attachments != 3 {
		t.Fatalf("MailboxStats(alice) = %+v, want two mails holding three attachments", mailbox)
	}
	if mailbox.Generation != 1 {
		t.Fatalf("MailboxStats(alice).Generation = %d, want 1", mailbox.Generation)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Unread != 2 || stats.Mails != 2 || stats.Attachments != 3 {
		t.Fatalf("Stats() = %+v, want two unread mails", stats)
	}
	if stats.Sent != 2 || stats.Rejected != 1 || stats.Opened != 0 {
		t.Fatalf("Stats() = %+v, want two sent mails and one rejection", stats)
	}
}

func TestOpenAndClaimMail(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 3)
	opened := openMail(t, ledger, "mail-1")
	if opened.State != impl.MailRead || opened.Attachments != 3 {
		t.Fatalf("Open = %+v, want a read mail with three attachments", opened)
	}
	if _, err := ledger.Open("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("repeated Open = %v, want ErrMailState", err)
	}
	report := claimMail(t, ledger, "mail-1")
	if report.MailID != "mail-1" || report.Claimed != 3 {
		t.Fatalf("Claim = %+v, want three claimed attachments", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Claim.Generation = %d, want 1", report.Generation)
	}
	if _, err := ledger.Claim("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("repeated Claim = %v, want ErrMailState", err)
	}
	stored, ok := ledger.Mail("mail-1")
	if !ok || stored.State != impl.MailClaimed || stored.Attachments != 3 {
		t.Fatalf("Mail(mail-1) = %+v/%v, want the claimed record", stored, ok)
	}
	if got := ledger.MailboxCount("alice"); got != 1 {
		t.Fatalf("MailboxCount(alice) = %d, want the claimed mail still in the mailbox", got)
	}
	if got := ledger.Unread("alice"); got != 0 {
		t.Fatalf("Unread(alice) = %d, want 0", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 0 {
		t.Fatalf("PendingAttachments(alice) = %d, want 0 after claiming", got)
	}
	if err := ledger.Delete("mail-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := ledger.Mail("mail-1"); ok {
		t.Fatal("Mail(mail-1) still reports a deleted mail")
	}
	if got := ledger.MailboxCount("alice"); got != 0 {
		t.Fatalf("MailboxCount(alice) = %d, want 0 after deleting the claimed mail", got)
	}
	if got := ledger.Mailbox("alice"); len(got) != 0 {
		t.Fatalf("Mailbox(alice) = %+v, want no mail after deletion", got)
	}
	stats := ledger.Stats()
	if stats.Opened != 1 || stats.ClaimedTotal != 1 || stats.Deleted != 1 {
		t.Fatalf("Stats() = %+v, want one opened, one claimed and one deleted mail", stats)
	}
	if stats.Live != 0 || stats.Claimed != 0 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want no live mail and two rejections", stats)
	}
}

func TestDeleteRequiresTerminalState(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 0)
	if err := ledger.Delete("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("Delete of an unread mail = %v, want ErrMailState", err)
	}
	openMail(t, ledger, "mail-1")
	if err := ledger.Delete("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("Delete of a read mail = %v, want ErrMailState", err)
	}
	report := claimMail(t, ledger, "mail-1")
	if report.Claimed != 0 {
		t.Fatalf("Claim = %+v, want no attachments claimed", report)
	}
	if err := ledger.Delete("mail-1"); err != nil {
		t.Fatalf("Delete of a claimed mail: %v", err)
	}
	if _, ok := ledger.Mail("mail-1"); ok {
		t.Fatal("Mail(mail-1) still reports a deleted mail")
	}
	sendMail(t, ledger, "mail-2", "carol", "bob", 1)
	if err := ledger.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	reportExpire, err := ledger.Expire(2)
	if err != nil {
		t.Fatalf("Expire(2): %v", err)
	}
	if reportExpire.Expired != 1 || reportExpire.Returned != 1 {
		t.Fatalf("Expire(2) = %+v, want one expired mail returning one attachment", reportExpire)
	}
	if err := ledger.Delete("mail-2"); err != nil {
		t.Fatalf("Delete of an expired mail: %v", err)
	}
	stats := ledger.Stats()
	if stats.Deleted != 2 || stats.ClaimedTotal != 1 || stats.Opened != 1 || stats.Expired != 1 {
		t.Fatalf("Stats() = %+v, want two deletions and one expiry", stats)
	}
	if stats.Rejected != 2 || stats.Returned != 1 {
		t.Fatalf("Stats() = %+v, want two rejections and one returned attachment", stats)
	}
}

func TestExpireReturnsUnclaimedAttachments(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	sendMail(t, ledger, "mail-2", "carol", "alice", 3)
	openMail(t, ledger, "mail-1")
	if err := ledger.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	report, err := ledger.Expire(2)
	if err != nil {
		t.Fatalf("Expire(2): %v", err)
	}
	if report.Day != 2 || report.Examined != 2 || report.Expired != 2 || report.Retained != 0 {
		t.Fatalf("Expire(2) = %+v, want two expired mails", report)
	}
	if report.Returned != 5 {
		t.Fatalf("Expire(2).Returned = %d, want the five unclaimed attachments", report.Returned)
	}
	if report.BudgetLeft != 2 {
		t.Fatalf("Expire(2).BudgetLeft = %d, want 2", report.BudgetLeft)
	}
	for _, mailID := range []string{"mail-1", "mail-2"} {
		stored, ok := ledger.Mail(mailID)
		if !ok || stored.State != impl.MailExpired {
			t.Fatalf("Mail(%s) = %+v/%v, want an expired mail", mailID, stored, ok)
		}
	}
	if got := ledger.MailboxCount("alice"); got != 0 {
		t.Fatalf("MailboxCount(alice) = %d, want 0 after expiry", got)
	}
	if got := ledger.Unread("alice"); got != 0 {
		t.Fatalf("Unread(alice) = %d, want 0 after expiry", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 0 {
		t.Fatalf("PendingAttachments(alice) = %d, want 0 after expiry", got)
	}
	if got := ledger.Mailbox("alice"); len(got) != 2 {
		t.Fatalf("Mailbox(alice) has %d records, want the expired records retained", len(got))
	}
	stats := ledger.Stats()
	if stats.Live != 0 || stats.Unread != 0 || stats.Read != 0 || stats.Expired != 2 || stats.Returned != 5 {
		t.Fatalf("Stats() = %+v, want two expired mails returning five attachments", stats)
	}
}

func TestCompactDropsExpiredMails(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 1)
	openMail(t, ledger, "mail-1")
	claimMail(t, ledger, "mail-1")
	if err := ledger.Delete("mail-1"); err != nil {
		t.Fatalf("Delete(mail-1): %v", err)
	}
	sendMail(t, ledger, "mail-2", "bob", "alice", 2)
	openMail(t, ledger, "mail-2")
	claimMail(t, ledger, "mail-2")
	sendMail(t, ledger, "mail-3", "bob", "alice", 3)
	sendMail(t, ledger, "mail-4", "carol", "bob", 1)
	if err := ledger.AdvanceDay(2); err != nil {
		t.Fatalf("AdvanceDay(2): %v", err)
	}
	reportExpire, err := ledger.Expire(2)
	if err != nil {
		t.Fatalf("Expire(2): %v", err)
	}
	if reportExpire.Expired != 3 || reportExpire.Returned != 4 {
		t.Fatalf("Expire(2) = %+v, want three expired mails returning four attachments", reportExpire)
	}
	sendMail(t, ledger, "mail-5", "dave", "alice", 1)
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.MailsBefore != 4 || report.MailsAfter != 1 || report.Dropped != 3 {
		t.Fatalf("Compact = %+v, want three expired mails dropped of four", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Compact.Generation = %d, want 1", report.Generation)
	}
	for _, mailID := range []string{"mail-2", "mail-3", "mail-4"} {
		if _, ok := ledger.Mail(mailID); ok {
			t.Fatalf("Mail(%s) still reports an expired record after compaction", mailID)
		}
	}
	if _, ok := ledger.Mail("mail-5"); !ok {
		t.Fatal("Mail(mail-5) is missing after compaction")
	}
	if got := ledger.Mailbox("alice"); len(got) != 1 || got[0].MailID != "mail-5" {
		t.Fatalf("Mailbox(alice) = %+v, want only mail-5", got)
	}
	if got := ledger.Mailbox("bob"); len(got) != 0 {
		t.Fatalf("Mailbox(bob) = %+v, want no mail after compaction", got)
	}
	if got := ledger.MailboxCount("alice"); got != 1 {
		t.Fatalf("MailboxCount(alice) = %d, want 1", got)
	}
	if got := ledger.Unread("alice"); got != 1 {
		t.Fatalf("Unread(alice) = %d, want 1", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 1 {
		t.Fatalf("PendingAttachments(alice) = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Mails != 1 || stats.Live != 1 || stats.Unread != 1 || stats.Expired != 3 {
		t.Fatalf("Stats() = %+v, want one live mail and three expired records", stats)
	}
	if stats.ClaimedTotal != 2 || stats.Deleted != 1 || stats.Returned != 4 || stats.Sent != 5 {
		t.Fatalf("Stats() = %+v, want two claims, one deletion and four returned attachments", stats)
	}
}

func TestSendRejectsInvalidRequest(t *testing.T) {
	cfg := testMailConfig()
	cfg.MaxMails = 2
	cfg.MaxMailbox = 2
	cfg.MaxAttachments = 2
	ledger := impl.NewMailAttachmentLedger(cfg)
	cases := []impl.MailRequest{
		{MailID: "", SenderID: "bob", RecipientID: "alice", Attachments: 1},
		{MailID: "mail-1", SenderID: "", RecipientID: "alice", Attachments: 1},
		{MailID: "mail-1", SenderID: "bob", RecipientID: "", Attachments: 1},
		{MailID: "mail-1", SenderID: "bob", RecipientID: "alice", Attachments: -1},
		{MailID: "mail-1", SenderID: "bob", RecipientID: "alice", Attachments: 3},
	}
	for i, req := range cases {
		if _, err := ledger.Send(req); !errors.Is(err, impl.ErrInvalidArgument) && !errors.Is(err, impl.ErrAttachmentLimit) {
			t.Fatalf("Send(invalid %d) = %v, want ErrInvalidArgument or ErrAttachmentLimit", i, err)
		}
	}
	sendMail(t, ledger, "mail-1", "bob", "alice", 1)
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-1", SenderID: "carol", RecipientID: "bob", Attachments: 1}); !errors.Is(err, impl.ErrMailExists) {
		t.Fatalf("duplicate Send = %v, want ErrMailExists", err)
	}
	sendMail(t, ledger, "mail-2", "carol", "bob", 1)
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-3", SenderID: "dave", RecipientID: "carol", Attachments: 1}); !errors.Is(err, impl.ErrMailLimit) {
		t.Fatalf("Send past the mail headroom = %v, want ErrMailLimit", err)
	}
	stats := ledger.Stats()
	if stats.Sent != 2 || stats.Live != 2 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want two sent mails and seven rejections", stats)
	}
	if got := ledger.Mailbox("alice"); len(got) != 1 {
		t.Fatalf("Mailbox(alice) has %d mails, want 1", len(got))
	}
}

func TestOpenClaimRejectsUnknownMail(t *testing.T) {
	ledger := newMailLedger(t)
	if _, err := ledger.Open("mail-9"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("Open of an unknown mail = %v, want ErrMailMissing", err)
	}
	if _, err := ledger.Claim("mail-9"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("Claim of an unknown mail = %v, want ErrMailMissing", err)
	}
	if err := ledger.Delete("mail-9"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("Delete of an unknown mail = %v, want ErrMailMissing", err)
	}
	sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	openMail(t, ledger, "mail-1")
	claimMail(t, ledger, "mail-1")
	if err := ledger.Delete("mail-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := ledger.Open("mail-1"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("Open of a deleted mail = %v, want ErrMailMissing", err)
	}
	if _, err := ledger.Claim("mail-1"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("Claim of a deleted mail = %v, want ErrMailMissing", err)
	}
	if err := ledger.Delete("mail-1"); !errors.Is(err, impl.ErrMailMissing) {
		t.Fatalf("second Delete = %v, want ErrMailMissing", err)
	}
	stats := ledger.Stats()
	if stats.Sent != 1 || stats.Opened != 1 || stats.ClaimedTotal != 1 || stats.Deleted != 1 {
		t.Fatalf("Stats() = %+v, want one sent, opened, claimed and deleted mail", stats)
	}
	if stats.Rejected != 6 || stats.Live != 0 {
		t.Fatalf("Stats() = %+v, want six rejections and no live mail", stats)
	}
}

func TestClaimRejectsUnreadMail(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	if _, err := ledger.Claim("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("Claim of an unread mail = %v, want ErrMailState", err)
	}
	openMail(t, ledger, "mail-1")
	report := claimMail(t, ledger, "mail-1")
	if report.Claimed != 2 {
		t.Fatalf("Claim after Open = %+v, want two claimed attachments", report)
	}
	if _, err := ledger.Claim("mail-1"); !errors.Is(err, impl.ErrMailState) {
		t.Fatalf("second Claim = %v, want ErrMailState", err)
	}
	stored, ok := ledger.Mail("mail-1")
	if !ok || stored.State != impl.MailClaimed {
		t.Fatalf("Mail(mail-1) = %+v/%v, want the claimed mail untouched", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Opened != 1 || stats.ClaimedTotal != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one claim and two rejections", stats)
	}
	if got := ledger.PendingAttachments("alice"); got != 0 {
		t.Fatalf("PendingAttachments(alice) = %d, want 0", got)
	}
}

func TestMailboxCapacityIsSharedPerRecipient(t *testing.T) {
	cfg := testMailConfig()
	cfg.MaxMails = 10
	cfg.MaxMailbox = 2
	ledger := impl.NewMailAttachmentLedger(cfg)
	sendMail(t, ledger, "mail-1", "bob", "alice", 1)
	sendMail(t, ledger, "mail-2", "carol", "alice", 1)
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-3", SenderID: "dave", RecipientID: "alice", Attachments: 1}); !errors.Is(err, impl.ErrMailboxFull) {
		t.Fatalf("Send past alice's mailbox = %v, want ErrMailboxFull", err)
	}
	sendMail(t, ledger, "mail-4", "bob", "bob", 1)
	sendMail(t, ledger, "mail-5", "carol", "bob", 1)
	if _, err := ledger.Send(impl.MailRequest{MailID: "mail-6", SenderID: "dave", RecipientID: "bob", Attachments: 1}); !errors.Is(err, impl.ErrMailboxFull) {
		t.Fatalf("Send past bob's mailbox = %v, want ErrMailboxFull", err)
	}
	openMail(t, ledger, "mail-1")
	claimMail(t, ledger, "mail-1")
	if err := ledger.Delete("mail-1"); err != nil {
		t.Fatalf("Delete(mail-1): %v", err)
	}
	sendMail(t, ledger, "mail-7", "dave", "alice", 1)
	if got := ledger.MailboxCount("alice"); got != 2 {
		t.Fatalf("MailboxCount(alice) = %d, want the freed slot reused", got)
	}
	if got := ledger.MailboxCount("bob"); got != 2 {
		t.Fatalf("MailboxCount(bob) = %d, want 2", got)
	}
	stats := ledger.Stats()
	if stats.Sent != 5 || stats.Live != 4 || stats.Deleted != 1 {
		t.Fatalf("Stats() = %+v, want five sent mails and one deletion", stats)
	}
	if stats.Rejected != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", stats.Rejected)
	}
}

func TestExpireStaysWithinBudget(t *testing.T) {
	cfg := testMailConfig()
	cfg.MaxMails = 100
	cfg.MaxMailbox = 100
	cfg.MailTTL = 1
	cfg.ExpireBudget = 16
	ledger := impl.NewMailAttachmentLedger(cfg)
	for i := 0; i < 40; i++ {
		sendMail(t, ledger, fmt.Sprintf("mail-%02d", i), "bob", "alice", 1)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	expired := 0
	returned := 0
	rounds := 0
	for expired < 40 && rounds < 8 {
		report, err := ledger.Expire(1)
		if err != nil {
			t.Fatalf("Expire round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.ExpireBudget {
			t.Fatalf("Expire round %d examined %d mails, want at most %d", rounds, report.Examined, cfg.ExpireBudget)
		}
		if report.Expired > report.Examined || report.Retained != report.Examined-report.Expired {
			t.Fatalf("Expire round %d = %+v, want consistent counts", rounds, report)
		}
		if report.BudgetLeft != cfg.ExpireBudget-report.Examined {
			t.Fatalf("Expire round %d left %d records of budget, want %d", rounds, report.BudgetLeft, cfg.ExpireBudget-report.Examined)
		}
		expired += report.Expired
		returned += report.Returned
		rounds++
	}
	if expired != 40 {
		t.Fatalf("expired %d mails over %d passes, want 40", expired, rounds)
	}
	if rounds < 3 {
		t.Fatalf("40 expired mails were processed in %d passes, want at least 3 bounded passes", rounds)
	}
	if returned != 40 {
		t.Fatalf("returned %d attachments over %d passes, want 40", returned, rounds)
	}
	if got := ledger.MailboxCount("alice"); got != 0 {
		t.Fatalf("MailboxCount(alice) = %d, want 0", got)
	}
	if got := ledger.PendingAttachments("alice"); got != 0 {
		t.Fatalf("PendingAttachments(alice) = %d, want 0", got)
	}
	if got := ledger.Mailbox("alice"); len(got) != 40 {
		t.Fatalf("Mailbox(alice) has %d records, want the 40 expired records retained", len(got))
	}
	stats := ledger.Stats()
	if stats.Expired != 40 || stats.Returned != 40 || stats.Live != 0 || stats.Sent != 40 {
		t.Fatalf("Stats() = %+v, want 40 expired mails returning 40 attachments", stats)
	}
}

func TestCheckpointRestoresLedger(t *testing.T) {
	ledger := newMailLedger(t)
	sendMail(t, ledger, "mail-1", "bob", "alice", 2)
	openMail(t, ledger, "mail-1")
	claimMail(t, ledger, "mail-1")
	sendMail(t, ledger, "mail-2", "carol", "alice", 3)
	sendMail(t, ledger, "mail-3", "dave", "bob", 1)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMailAttachmentLedger(impl.MailConfig{
		MaxMails:       2,
		MaxMailbox:     1,
		MaxAttachments: 1,
		MailTTL:        9,
		ExpireBudget:   1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testMailConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Day(); got != 0 {
		t.Fatalf("Day() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	claimed, ok := fresh.Mail("mail-1")
	if !ok || claimed.State != impl.MailClaimed || claimed.Attachments != 2 {
		t.Fatalf("Mail(mail-1) after restore = %+v/%v, want the claimed mail", claimed, ok)
	}
	unread, ok := fresh.Mail("mail-2")
	if !ok || unread.State != impl.MailUnread || unread.Attachments != 3 || unread.Expires != 2 {
		t.Fatalf("Mail(mail-2) after restore = %+v/%v, want the unread mail", unread, ok)
	}
	if got := fresh.Mailbox("alice"); len(got) != 2 || got[0].MailID != "mail-1" || got[1].MailID != "mail-2" {
		t.Fatalf("Mailbox(alice) after restore = %+v, want mail-1 then mail-2", got)
	}
	if got := fresh.MailboxCount("alice"); got != 2 {
		t.Fatalf("MailboxCount(alice) after restore = %d, want 2", got)
	}
	if got := fresh.Unread("alice"); got != 1 {
		t.Fatalf("Unread(alice) after restore = %d, want 1", got)
	}
	if got := fresh.PendingAttachments("alice"); got != 3 {
		t.Fatalf("PendingAttachments(alice) after restore = %d, want 3", got)
	}
	mailbox := fresh.MailboxStats("alice")
	if mailbox.Mails != 2 || mailbox.Unread != 1 || mailbox.Attachments != 3 {
		t.Fatalf("MailboxStats(alice) after restore = %+v, want two mails holding three pending attachments", mailbox)
	}
	stats := fresh.Stats()
	if stats.Live != 3 || stats.Unread != 2 || stats.Claimed != 1 || stats.Attachments != 4 {
		t.Fatalf("Stats() after restore = %+v, want three live mails", stats)
	}
	if stats.Sent != 3 || stats.ClaimedTotal != 1 || stats.Mails != 3 {
		t.Fatalf("Stats() after restore = %+v, want three sent mails", stats)
	}
	continued := openMail(t, fresh, "mail-2")
	if continued.State != impl.MailRead {
		t.Fatalf("Open after restore = %+v, want the mailbox to continue", continued)
	}
}

func TestParallelSendsForSeparateRecipients(t *testing.T) {
	ledger := newMailLedger(t)
	const mails = 6
	var wg sync.WaitGroup
	results := make(chan impl.Mail, mails)
	failures := make(chan error, mails)
	for i := 0; i < mails; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			mail, err := ledger.Send(impl.MailRequest{
				MailID:      fmt.Sprintf("mail-%d", index),
				SenderID:    fmt.Sprintf("sender-%d", index),
				RecipientID: fmt.Sprintf("recipient-%d", index),
				Attachments: 1,
			})
			if err != nil {
				failures <- err
				return
			}
			results <- mail
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Send: %v", err)
	}
	seen := make(map[string]bool)
	for mail := range results {
		if mail.State != impl.MailUnread || mail.Attachments != 1 {
			t.Fatalf("parallel mail = %+v, want one unread attachment", mail)
		}
		if seen[mail.MailID] {
			t.Fatalf("duplicate mail identifier %s", mail.MailID)
		}
		seen[mail.MailID] = true
	}
	if len(seen) != mails {
		t.Fatalf("collected %d mails, want %d", len(seen), mails)
	}
	for i := 0; i < mails; i++ {
		if got := ledger.MailboxCount(fmt.Sprintf("recipient-%d", i)); got != 1 {
			t.Fatalf("MailboxCount(recipient-%d) = %d, want 1", i, got)
		}
	}
	stats := ledger.Stats()
	if stats.Sent != mails || stats.Live != mails || stats.Unread != mails || stats.Attachments != mails {
		t.Fatalf("Stats() = %+v, want %d unread mails", stats, mails)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
