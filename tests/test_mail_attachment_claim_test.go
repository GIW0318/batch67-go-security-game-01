package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-mail-attachment-claim"
)

func testMailboxConfig() impl.MailboxConfig {
	return impl.MailboxConfig{
		MaxMails:       8,
		MaxAttachments: 20,
		MaxClaimUnits:  10,
	}
}

func newTestMailbox(t *testing.T, cfg impl.MailboxConfig) *impl.Mailbox {
	t.Helper()
	return impl.NewMailbox(cfg)
}

func deliverMail(t *testing.T, m *impl.Mailbox, id, sender string, items map[string]int, expireAt int64) impl.Mail {
	t.Helper()
	mail, err := m.Deliver(id, sender, "reward", items, expireAt)
	if err != nil {
		t.Fatalf("Deliver(%q) failed: %v", id, err)
	}
	return mail
}

func TestNewMailboxStartsEmpty(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	if got := m.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := m.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	mail := deliverMail(t, m, "mail-1", "system", map[string]int{"ore": 2}, 1000)
	if mail.ID != "mail-1" || mail.State != impl.MailUnread || mail.Units != 2 || mail.Items != 1 {
		t.Fatalf("mail = %+v, want one unread message with two units", mail)
	}
	if stats := m.Stats(); stats.Mails != 1 || stats.Unread != 1 || stats.Attachments != 2 {
		t.Fatalf("stats = %+v, want one unread mail holding two units", stats)
	}
}

func TestConfigureReplacesMailboxLimits(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	cfg := impl.MailboxConfig{MaxMails: 12, MaxAttachments: 40, MaxClaimUnits: 15}
	if err := m.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := m.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		deliverMail(t, m, fmt.Sprintf("mail-cfg-%d", i), "system", map[string]int{"ore": 3}, int64(1000+i))
	}
	if got := m.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10 mails under the new limits", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	cases := []impl.MailboxConfig{
		{MaxMails: 0, MaxAttachments: 20, MaxClaimUnits: 10},
		{MaxMails: 8, MaxAttachments: 0, MaxClaimUnits: 10},
		{MaxMails: 8, MaxAttachments: 20, MaxClaimUnits: 0},
	}
	for i, cfg := range cases {
		if err := m.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := m.Config(); got != testMailboxConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestDeliverRecordsAttachments(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	mail := deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 2, "gem": 1}, 500)
	if mail.Units != 3 || mail.Items != 2 {
		t.Fatalf("mail = %+v, want three units across two kinds", mail)
	}
	if got := m.AttachmentCount("mail-a"); got != 2 {
		t.Fatalf("AttachmentCount() = %d, want 2", got)
	}
	if got := m.AttachmentUnits("mail-a"); got != 3 {
		t.Fatalf("AttachmentUnits() = %d, want 3", got)
	}
	if got := m.TotalAttachments(); got != 3 {
		t.Fatalf("TotalAttachments() = %d, want 3", got)
	}
	if index := m.Order(); len(index) != 1 || index[0] != "mail-a" {
		t.Fatalf("Order() = %v, want [mail-a]", index)
	}
}

func TestClaimMovesAttachmentsAndMarksMail(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 2, "gem": 3}, 500)
	claim, err := m.Claim("mail-a", 100)
	if err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	if claim.MailID != "mail-a" || claim.Units != 5 || claim.Items["ore"] != 2 || claim.Items["gem"] != 3 {
		t.Fatalf("claim = %+v, want five units across ore and gem", claim)
	}
	mail, ok := m.Mail("mail-a")
	if !ok || mail.State != impl.MailClaimed {
		t.Fatalf("mail = %+v/%v, want the claimed state", mail, ok)
	}
	if got := m.TotalAttachments(); got != 0 {
		t.Fatalf("TotalAttachments() = %d, want 0 after claim", got)
	}
	if history, ok := m.ClaimHistory("mail-a"); !ok || history.Units != 5 {
		t.Fatalf("ClaimHistory() = %+v/%v, want the five-unit claim", history, ok)
	}
	if stats := m.Stats(); stats.Claims != 1 || stats.ClaimedUnits != 5 || stats.Unread != 0 {
		t.Fatalf("stats = %+v, want one claim of five units", stats)
	}
}

func TestClaimAllSkipsExpiredMessages(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 1}, 500)
	deliverMail(t, m, "mail-b", "guild", map[string]int{"wood": 2}, 800)
	deliverMail(t, m, "mail-c", "guild", map[string]int{"gem": 3}, 50)
	claims, err := m.ClaimAll(100)
	if err != nil {
		t.Fatalf("ClaimAll failed: %v", err)
	}
	if len(claims) != 2 {
		t.Fatalf("ClaimAll() returned %d claims, want 2", len(claims))
	}
	if got := m.CountByState(impl.MailClaimed); got != 2 {
		t.Fatalf("CountByState(claimed) = %d, want 2", got)
	}
	if got := m.CountByState(impl.MailExpired); got != 1 {
		t.Fatalf("CountByState(expired) = %d, want 1", got)
	}
	if got := m.TotalAttachments(); got != 0 {
		t.Fatalf("TotalAttachments() = %d, want 0", got)
	}
}

func TestExpireReleasesAttachmentCapacity(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 4}, 100)
	deliverMail(t, m, "mail-b", "guild", map[string]int{"wood": 1}, 900)
	if got := m.Expire(200); got != 1 {
		t.Fatalf("Expire() = %d, want 1", got)
	}
	if mail, _ := m.Mail("mail-a"); mail.State != impl.MailExpired {
		t.Fatalf("mail = %+v, want the expired state", mail)
	}
	if got := m.TotalAttachments(); got != 1 {
		t.Fatalf("TotalAttachments() = %d, want only the live mail", got)
	}
	if next, ok := m.NextExpiry(); !ok || next != "mail-b" {
		t.Fatalf("NextExpiry() = %q/%v, want mail-b", next, ok)
	}
}

func TestDeliverRejectsDuplicateMailID(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 1}, 500)
	if _, err := m.Deliver("mail-a", "other", "again", map[string]int{"ore": 1}, 600); !errors.Is(err, impl.ErrMailExists) {
		t.Fatalf("duplicate mail error = %v, want ErrMailExists", err)
	}
	if got := m.TotalAttachments(); got != 1 {
		t.Fatalf("TotalAttachments() = %d, want the original unit only", got)
	}
}

func TestClaimRejectsUnknownMail(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	if _, err := m.Claim("mail-missing", 100); !errors.Is(err, impl.ErrMailNotFound) {
		t.Fatalf("unknown claim error = %v, want ErrMailNotFound", err)
	}
	if got := m.Stats().Claims; got != 0 {
		t.Fatalf("Stats().Claims = %d, want 0", got)
	}
}

func TestClaimRejectsExpiredMail(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 2}, 100)
	if _, err := m.Claim("mail-a", 200); !errors.Is(err, impl.ErrMailExpired) {
		t.Fatalf("expired claim error = %v, want ErrMailExpired", err)
	}
	if got := m.TotalAttachments(); got != 2 {
		t.Fatalf("TotalAttachments() = %d, want the attachments still recorded", got)
	}
	deliverMail(t, m, "mail-b", "guild", map[string]int{"gem": 1}, 900)
	if _, err := m.Claim("mail-b", 100); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	if _, err := m.Claim("mail-b", 100); !errors.Is(err, impl.ErrMailClaimed) {
		t.Fatalf("repeat claim error = %v, want ErrMailClaimed", err)
	}
}

func TestMailboxCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testMailboxConfig()
	cfg.MaxMails = 2
	m := newTestMailbox(t, cfg)
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 1}, 500)
	deliverMail(t, m, "mail-b", "guild", map[string]int{"ore": 1}, 500)
	if _, err := m.Deliver("mail-c", "guild", "full", map[string]int{"ore": 1}, 500); !errors.Is(err, impl.ErrMailboxFull) {
		t.Fatalf("mail over capacity error = %v, want ErrMailboxFull", err)
	}
	if err := m.Delete("mail-a"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	deliverMail(t, m, "mail-c", "guild", map[string]int{"ore": 1}, 500)
	if got := m.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2 after the slot was released", got)
	}
}

func TestAttachmentCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testMailboxConfig()
	cfg.MaxAttachments = 4
	m := newTestMailbox(t, cfg)
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 3}, 500)
	if _, err := m.Deliver("mail-b", "guild", "over", map[string]int{"wood": 2}, 500); !errors.Is(err, impl.ErrAttachmentCap) {
		t.Fatalf("attachment over capacity error = %v, want ErrAttachmentCap", err)
	}
	if _, err := m.Claim("mail-a", 100); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	deliverMail(t, m, "mail-b", "guild", map[string]int{"wood": 2}, 500)
	if got := m.TotalAttachments(); got != 2 {
		t.Fatalf("TotalAttachments() = %d, want 2 after the claim released space", got)
	}
}

func TestSnapshotRestoresClaimsAndAttachments(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 2}, 500)
	deliverMail(t, m, "mail-b", "guild", map[string]int{"gem": 3}, 700)
	if _, err := m.Claim("mail-a", 100); err != nil {
		t.Fatalf("Claim failed: %v", err)
	}
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMailbox(testMailboxConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.TotalAttachments(); got != 3 {
		t.Fatalf("restored TotalAttachments() = %d, want 3", got)
	}
	if history, ok := restored.ClaimHistory("mail-a"); !ok || history.Units != 2 {
		t.Fatalf("restored claim = %+v/%v, want the two-unit claim", history, ok)
	}
	claim, err := restored.Claim("mail-b", 100)
	if err != nil {
		t.Fatalf("Claim after restore failed: %v", err)
	}
	if claim.Units != 3 {
		t.Fatalf("claim units = %d, want 3", claim.Units)
	}
	if got := restored.Stats().Claims; got != 2 {
		t.Fatalf("Stats().Claims = %d, want 2", got)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	m := newTestMailbox(t, testMailboxConfig())
	deliverMail(t, m, "mail-a", "guild", map[string]int{"ore": 2}, 500)
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := m.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := m.Restore([]byte("{not-mail")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if mail, ok := m.Mail("mail-a"); !ok || mail.State != impl.MailUnread || mail.Units != 2 {
		t.Fatalf("mail after rejected restore = %+v/%v, want the unread mail", mail, ok)
	}
}

func TestConcurrentClaimDifferentMails(t *testing.T) {
	cfg := testMailboxConfig()
	cfg.MaxMails = 16
	cfg.MaxAttachments = 64
	m := newTestMailbox(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		deliverMail(t, m, fmt.Sprintf("mail-c%02d", i), "guild", map[string]int{"ore": i + 1}, 500)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = m.Claim(fmt.Sprintf("mail-c%02d", i), 100)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claim %d failed: %v", i, err)
		}
	}
	if got := m.Stats().Claims; got != workers {
		t.Fatalf("Stats().Claims = %d, want %d", got, workers)
	}
	if got := m.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
}
