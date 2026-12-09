package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-revocation-compaction"
)

func revocationTestConfig() impl.RevocationConfig {
	return impl.RevocationConfig{
		MaxTickets:          8,
		MaxIssuerTickets:    8,
		MaxTicketLifetime:   2,
		RevocationRetention: 1,
	}
}

func mustIssueTicket(t *testing.T, c *impl.TicketRevocationCompactor, ticketID, issuer string) impl.TicketRecord {
	t.Helper()
	record, err := c.IssueTicket(impl.TicketSpec{
		TicketID: ticketID,
		Issuer:   issuer,
		Subject:  "subject-" + ticketID,
	})
	if err != nil {
		t.Fatalf("IssueTicket(%q, %q): %v", ticketID, issuer, err)
	}
	return record
}

func mustRevokeTicket(t *testing.T, c *impl.TicketRevocationCompactor, ticketID, reason string) impl.RevocationRecord {
	t.Helper()
	record, err := c.Revoke(ticketID, reason)
	if err != nil {
		t.Fatalf("Revoke(%q, %q): %v", ticketID, reason, err)
	}
	return record
}

func TestConfigureRejectsDegenerateRevocationBounds(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	if err := c.Configure(impl.RevocationConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config().MaxTickets; got != 8 {
		t.Fatalf("MaxTickets after rejected configure = %d, want 8", got)
	}
	if got := c.Config().RevocationRetention; got != 1 {
		t.Fatalf("RevocationRetention after rejected configure = %d, want 1", got)
	}
}

func TestConfigureAppliesNewIssuerLimitAndRetention(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	cfg := revocationTestConfig()
	cfg.MaxTickets = 4
	cfg.MaxIssuerTickets = 1
	cfg.MaxTicketLifetime = 3
	cfg.RevocationRetention = 2
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got.MaxTickets != 4 || got.MaxIssuerTickets != 1 || got.MaxTicketLifetime != 3 || got.RevocationRetention != 2 {
		t.Fatalf("Config after configure = %+v, want the new bounds", got)
	}
	mustIssueTicket(t, c, "ticket-first", "issuer-a")
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-second", Issuer: "issuer-a", Subject: "subject"}); !errors.Is(err, impl.ErrIssuerBudget) {
		t.Fatalf("second issuer ticket error = %v, want ErrIssuerBudget", err)
	}
	mustIssueTicket(t, c, "ticket-other", "issuer-b")
	if got := c.IssuerUsage("issuer-a"); got != 1 {
		t.Fatalf("issuer-a usage = %d, want 1", got)
	}
}

func TestRotateGenerationStampsIssuedTickets(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	first := mustIssueTicket(t, c, "ticket-first", "issuer-a")
	if first.Generation != 1 {
		t.Fatalf("first ticket generation = %d, want 1", first.Generation)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := c.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustIssueTicket(t, c, "ticket-second", "issuer-a")
	if second.Generation != 2 {
		t.Fatalf("second ticket generation = %d, want 2", second.Generation)
	}
	if stored, ok := c.Ticket("ticket-first"); !ok || stored.Generation != 1 {
		t.Fatalf("first ticket after rotation = %+v/%v, want generation 1", stored, ok)
	}
}

func TestIssueTicketStartsValidAndCounts(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	record := mustIssueTicket(t, c, "ticket-valid", "issuer-a")
	if record.State != impl.TicketValid || record.Generation != 1 || record.TicketID != "ticket-valid" {
		t.Fatalf("issued ticket = %+v, want a valid ticket at generation 1", record)
	}
	if got := c.TicketCount(); got != 1 {
		t.Fatalf("TicketCount = %d, want 1", got)
	}
	if got := c.IssuerUsage("issuer-a"); got != 1 {
		t.Fatalf("IssuerUsage = %d, want 1", got)
	}
	stored, ok := c.Ticket("ticket-valid")
	if !ok || stored.Issuer != "issuer-a" || stored.Subject != "subject-ticket-valid" {
		t.Fatalf("stored ticket = %+v/%v, want the issued identity", stored, ok)
	}
	if tickets := c.Tickets(); len(tickets) != 1 || tickets[0].TicketID != "ticket-valid" {
		t.Fatalf("Tickets = %+v, want the single ticket", tickets)
	}
	if stats := c.Stats(); stats.Tickets != 1 || stats.Valid != 1 || stats.Issued != 1 {
		t.Fatalf("stats = %+v, want one valid issued ticket", stats)
	}
}

func TestRevokeRecordsTombstoneOnce(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	mustIssueTicket(t, c, "ticket-revoke", "issuer-a")
	record := mustRevokeTicket(t, c, "ticket-revoke", "fraud")
	if record.TicketID != "ticket-revoke" || record.Issuer != "issuer-a" || record.Reason != "fraud" || record.Generation != 1 {
		t.Fatalf("revocation record = %+v, want the ticket issuer, reason and generation 1", record)
	}
	stored, ok := c.Revocation("ticket-revoke")
	if !ok || stored.Reason != "fraud" {
		t.Fatalf("stored revocation = %+v/%v, want the tombstone", stored, ok)
	}
	if got := c.RevokedCount(); got != 1 {
		t.Fatalf("RevokedCount = %d, want 1", got)
	}
	if records := c.Revocations(); len(records) != 1 || records[0].TicketID != "ticket-revoke" {
		t.Fatalf("Revocations = %+v, want the single tombstone", records)
	}
	if ticket, ok := c.Ticket("ticket-revoke"); !ok || ticket.State != impl.TicketRevoked {
		t.Fatalf("ticket after revoke = %+v/%v, want revoked", ticket, ok)
	}
	verdict, err := c.Verify("ticket-revoke")
	if err != nil {
		t.Fatalf("Verify revoked ticket: %v", err)
	}
	if verdict.Usable || verdict.Reason != impl.ReasonRevoked || verdict.Generation != 1 {
		t.Fatalf("verdict = %+v, want an unusable revoked ticket", verdict)
	}
	if stats := c.Stats(); stats.Revoked != 1 || stats.Revocations != 1 {
		t.Fatalf("stats = %+v, want one revocation", stats)
	}
	if _, err := c.Revoke("ticket-revoke", "duplicate"); !errors.Is(err, impl.ErrAlreadyRevoked) {
		t.Fatalf("repeated revoke error = %v, want ErrAlreadyRevoked", err)
	}
	if stats := c.Stats(); stats.Revocations != 1 || c.RevokedCount() != 1 {
		t.Fatalf("state after repeated revoke = %+v, want one tombstone", stats)
	}
}

func TestReinstateWithinRetentionRestoresTicket(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	mustIssueTicket(t, c, "ticket-restore", "issuer-a")
	mustRevokeTicket(t, c, "ticket-restore", "false-positive")
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	record, err := c.Reinstate("ticket-restore")
	if err != nil {
		t.Fatalf("Reinstate: %v", err)
	}
	if record.State != impl.TicketValid || record.Generation != 1 {
		t.Fatalf("reinstated ticket = %+v, want the original valid ticket", record)
	}
	if _, ok := c.Revocation("ticket-restore"); ok {
		t.Fatal("reinstatement left the revocation tombstone behind")
	}
	if got := c.RevokedCount(); got != 0 {
		t.Fatalf("RevokedCount after reinstate = %d, want 0", got)
	}
	verdict, err := c.Verify("ticket-restore")
	if err != nil || !verdict.Usable || verdict.Reason != impl.ReasonUsable {
		t.Fatalf("verify after reinstate = %+v/%v, want usable", verdict, err)
	}
	if stats := c.Stats(); stats.Reinstatements != 1 || stats.Revoked != 0 {
		t.Fatalf("stats = %+v, want one reinstatement", stats)
	}
	if _, err := c.Reinstate("ticket-restore"); !errors.Is(err, impl.ErrTicketState) {
		t.Fatalf("second reinstate error = %v, want ErrTicketState", err)
	}
}

func TestVerifyReportsUsableExpiredAndStale(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	mustIssueTicket(t, c, "ticket-usable", "issuer-a")
	verdict, err := c.Verify("ticket-usable")
	if err != nil {
		t.Fatalf("Verify valid ticket: %v", err)
	}
	if !verdict.Usable || verdict.Reason != impl.ReasonUsable || verdict.Generation != 1 {
		t.Fatalf("verdict = %+v, want a usable ticket at generation 1", verdict)
	}
	if err := c.Expire("ticket-usable"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	verdict, err = c.Verify("ticket-usable")
	if err != nil {
		t.Fatalf("Verify expired ticket: %v", err)
	}
	if verdict.Usable || verdict.Reason != impl.ReasonExpired {
		t.Fatalf("verdict = %+v, want an expired ticket", verdict)
	}
	mustIssueTicket(t, c, "ticket-stale", "issuer-b")
	c.RotateGeneration()
	c.RotateGeneration()
	if got := c.RotateGeneration(); got != 4 {
		t.Fatalf("generation = %d, want 4", got)
	}
	verdict, err = c.Verify("ticket-stale")
	if err != nil {
		t.Fatalf("Verify stale ticket: %v", err)
	}
	if verdict.Usable || verdict.Reason != impl.ReasonStale || verdict.Generation != 4 {
		t.Fatalf("verdict = %+v, want a stale ticket at generation 4", verdict)
	}
	if _, err := c.Verify("ticket-missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown verify error = %v, want ErrTicketNotFound", err)
	}
	if stats := c.Stats(); stats.Expirations != 1 {
		t.Fatalf("stats = %+v, want one expiration", stats)
	}
}

func TestCompactReclaimsTombstonesAndStaleTickets(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	for i := 1; i <= 6; i++ {
		mustIssueTicket(t, c, fmt.Sprintf("ticket-compact-%d", i), fmt.Sprintf("issuer-%d", i))
	}
	mustRevokeTicket(t, c, "ticket-compact-1", "fraud")
	mustRevokeTicket(t, c, "ticket-compact-2", "fraud")
	mustRevokeTicket(t, c, "ticket-compact-3", "fraud")
	if err := c.Expire("ticket-compact-4"); err != nil {
		t.Fatalf("Expire 4: %v", err)
	}
	if err := c.Expire("ticket-compact-5"); err != nil {
		t.Fatalf("Expire 5: %v", err)
	}
	c.RotateGeneration()
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("generation after two rotations = %d, want 3", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.ReclaimedRevocations != 3 || report.ReclaimedTickets != 5 || report.Remaining != 1 || report.Generation != 3 {
		t.Fatalf("compaction report = %+v, want three tombstones, five tickets and one remaining", report)
	}
	if got := c.TicketCount(); got != 1 {
		t.Fatalf("TicketCount after compaction = %d, want 1", got)
	}
	if got := c.RevokedCount(); got != 0 {
		t.Fatalf("RevokedCount after compaction = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Compactions != 1 || stats.ReclaimedRevocations != 3 || stats.ReclaimedTickets != 5 || stats.Tickets != 1 {
		t.Fatalf("stats = %+v, want one compaction reclaiming three tombstones and five tickets", stats)
	}
	if last := c.Compaction(); last.ReclaimedRevocations != 3 || last.Generation != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
}

func TestIssueTicketRejectsEmptyAndDuplicate(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	mustIssueTicket(t, c, "ticket-reject", "issuer-a")
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "", Issuer: "issuer-a", Subject: "subject"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-no-issuer", Issuer: "", Subject: "subject"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty issuer error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-no-subject", Issuer: "issuer-a", Subject: ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty subject error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-reject", Issuer: "issuer-b", Subject: "subject"}); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("duplicate ticket error = %v, want ErrTicketExists", err)
	}
	if got := c.TicketCount(); got != 1 {
		t.Fatalf("TicketCount after rejected issues = %d, want 1", got)
	}
}

func TestRevokeRejectsUnknownExpiredAndRepeated(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	if _, err := c.Revoke("ticket-missing", "fraud"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown revoke error = %v, want ErrTicketNotFound", err)
	}
	mustIssueTicket(t, c, "ticket-expired", "issuer-a")
	if err := c.Expire("ticket-expired"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if _, err := c.Revoke("ticket-expired", "fraud"); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired revoke error = %v, want ErrTicketExpired", err)
	}
	mustIssueTicket(t, c, "ticket-repeated", "issuer-b")
	mustRevokeTicket(t, c, "ticket-repeated", "fraud")
	if _, err := c.Revoke("ticket-repeated", "again"); !errors.Is(err, impl.ErrAlreadyRevoked) {
		t.Fatalf("repeated revoke error = %v, want ErrAlreadyRevoked", err)
	}
	if got := c.RevokedCount(); got != 1 {
		t.Fatalf("RevokedCount = %d, want 1", got)
	}
}

func TestReinstateRejectsUnknownValidAndStale(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	if _, err := c.Reinstate("ticket-missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown reinstate error = %v, want ErrTicketNotFound", err)
	}
	mustIssueTicket(t, c, "ticket-valid", "issuer-a")
	if _, err := c.Reinstate("ticket-valid"); !errors.Is(err, impl.ErrTicketState) {
		t.Fatalf("valid reinstate error = %v, want ErrTicketState", err)
	}
	mustIssueTicket(t, c, "ticket-stale", "issuer-b")
	mustRevokeTicket(t, c, "ticket-stale", "fraud")
	c.RotateGeneration()
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("generation after two rotations = %d, want 3", got)
	}
	if _, err := c.Reinstate("ticket-stale"); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale reinstate error = %v, want ErrStaleGeneration", err)
	}
	if ticket, ok := c.Ticket("ticket-stale"); !ok || ticket.State != impl.TicketRevoked {
		t.Fatalf("stale ticket = %+v/%v, want it still revoked", ticket, ok)
	}
}

func TestIssuerBudgetStopsAtLimit(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	if err := c.SetIssuerLimit("issuer-a", 2); err != nil {
		t.Fatalf("SetIssuerLimit: %v", err)
	}
	mustIssueTicket(t, c, "ticket-issuer-a1", "issuer-a")
	mustIssueTicket(t, c, "ticket-issuer-a2", "issuer-a")
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-issuer-a3", Issuer: "issuer-a", Subject: "subject"}); !errors.Is(err, impl.ErrIssuerBudget) {
		t.Fatalf("over-budget issuer error = %v, want ErrIssuerBudget", err)
	}
	mustIssueTicket(t, c, "ticket-issuer-b1", "issuer-b")
	if got := c.IssuerUsage("issuer-a"); got != 2 {
		t.Fatalf("issuer-a usage = %d, want 2", got)
	}
	if got := c.IssuerUsage("issuer-b"); got != 1 {
		t.Fatalf("issuer-b usage = %d, want 1", got)
	}
	if err := c.SetIssuerLimit("issuer-a", 3); err != nil {
		t.Fatalf("raise SetIssuerLimit: %v", err)
	}
	mustIssueTicket(t, c, "ticket-issuer-a3", "issuer-a")
	if err := c.SetIssuerLimit("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty issuer limit error = %v, want ErrInvalidArgument", err)
	}
	if got := c.TicketCount(); got != 4 {
		t.Fatalf("TicketCount = %d, want 4", got)
	}
}

func TestGlobalTicketCapacityStopsAtLimit(t *testing.T) {
	cfg := revocationTestConfig()
	cfg.MaxTickets = 3
	c := impl.NewTicketRevocationCompactor(cfg)
	mustIssueTicket(t, c, "ticket-cap-a", "issuer-a")
	mustIssueTicket(t, c, "ticket-cap-b", "issuer-b")
	mustIssueTicket(t, c, "ticket-cap-c", "issuer-c")
	if _, err := c.IssueTicket(impl.TicketSpec{TicketID: "ticket-cap-d", Issuer: "issuer-d", Subject: "subject"}); !errors.Is(err, impl.ErrTicketCapacity) {
		t.Fatalf("over-capacity issue error = %v, want ErrTicketCapacity", err)
	}
	if got := c.TicketCount(); got != 3 {
		t.Fatalf("TicketCount = %d, want 3", got)
	}
}

func TestSnapshotRestorePreservesRevocationsAndGeneration(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	mustIssueTicket(t, c, "ticket-snap-revoked", "issuer-a")
	mustIssueTicket(t, c, "ticket-snap-valid", "issuer-b")
	mustRevokeTicket(t, c, "ticket-snap-revoked", "fraud")
	before := c.Stats()
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewTicketRevocationCompactor(revocationTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 1 {
		t.Fatalf("restored generation = %d, want 1", got)
	}
	if got := restored.TicketCount(); got != 2 {
		t.Fatalf("restored TicketCount = %d, want 2", got)
	}
	if got := restored.RevokedCount(); got != 1 {
		t.Fatalf("restored RevokedCount = %d, want 1", got)
	}
	if ticket, ok := restored.Ticket("ticket-snap-revoked"); !ok || ticket.State != impl.TicketRevoked {
		t.Fatalf("restored revoked ticket = %+v/%v, want revoked", ticket, ok)
	}
	verdict, err := restored.Verify("ticket-snap-revoked")
	if err != nil || verdict.Usable || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("restored revocation verdict = %+v/%v, want unusable", verdict, err)
	}
	verdict, err = restored.Verify("ticket-snap-valid")
	if err != nil || !verdict.Usable || verdict.Reason != impl.ReasonUsable {
		t.Fatalf("restored valid verdict = %+v/%v, want usable", verdict, err)
	}
	if _, err := restored.Revoke("ticket-snap-revoked", "again"); !errors.Is(err, impl.ErrAlreadyRevoked) {
		t.Fatalf("repeated revoke after restore error = %v, want ErrAlreadyRevoked", err)
	}
	mustRevokeTicket(t, restored, "ticket-snap-valid", "lost")
	if stats := restored.Stats(); stats.Revocations != before.Revocations+1 || stats.Revoked != 2 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one revocation", stats)
	}
}

func TestConcurrentRevokeDistinctTickets(t *testing.T) {
	c := impl.NewTicketRevocationCompactor(revocationTestConfig())
	const count = 8
	ids := make([]string, count)
	for i := 0; i < count; i++ {
		ids[i] = fmt.Sprintf("ticket-concurrent-%d", i)
		mustIssueTicket(t, c, ids[i], "issuer-concurrent")
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for _, id := range ids {
		wg.Add(1)
		go func(ticketID string) {
			defer wg.Done()
			record, err := c.Revoke(ticketID, "concurrency")
			if err != nil {
				failures <- fmt.Errorf("Revoke(%q): %w", ticketID, err)
				return
			}
			if record.TicketID != ticketID || record.Reason != "concurrency" {
				failures <- fmt.Errorf("Revoke(%q) record = %+v", ticketID, record)
			}
		}(id)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent revoke: %v", err)
	}
	if got := c.RevokedCount(); got != count {
		t.Fatalf("RevokedCount = %d, want %d", got, count)
	}
	if stats := c.Stats(); stats.Revocations != count || stats.Revoked != count {
		t.Fatalf("stats = %+v, want %d revocations", stats, count)
	}
	for _, id := range ids {
		if ticket, ok := c.Ticket(id); !ok || ticket.State != impl.TicketRevoked {
			t.Fatalf("ticket %q = %+v/%v, want revoked", id, ticket, ok)
		}
	}
}
