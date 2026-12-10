package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-rpki-roa-cache"
)

func testValidatorConfig() impl.Config {
	return impl.Config{
		MaxROAs:      8,
		MaxPrefixLen: 28,
		SerialWindow: 3,
		SweepBudget:  4,
	}
}

func newTestValidator(t *testing.T, cfg impl.Config) *impl.OriginValidator {
	t.Helper()
	return impl.NewOriginValidator(cfg)
}

func addTestROA(t *testing.T, v *impl.OriginValidator, asn, prefix string, maxLength int, serial string) impl.ROARecord {
	t.Helper()
	rec, err := v.AddROA(impl.ROARecord{ASN: asn, Prefix: prefix, MaxLength: maxLength, Serial: serial})
	if err != nil {
		t.Fatalf("AddROA(%s, %s, %d, %s): %v", asn, prefix, maxLength, serial, err)
	}
	return rec
}

func TestNewValidatorStartsEmpty(t *testing.T) {
	cfg := testValidatorConfig()
	v := newTestValidator(t, cfg)
	if got := v.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := v.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh validator", got)
	}
	if got := v.ROCount(); got != 0 {
		t.Fatalf("ROCount() = %d, want no records", got)
	}
	if got := v.Records(); len(got) != 0 {
		t.Fatalf("Records() = %+v, want no records", got)
	}
	if got := v.Covered("asn-64500"); len(got) != 0 {
		t.Fatalf("Covered(asn-64500) = %+v, want no records", got)
	}
	if got := v.Withdrawn(); len(got) != 0 {
		t.Fatalf("Withdrawn() = %+v, want no tombstones", got)
	}
	if _, ok := v.Record("serial-1"); ok {
		t.Fatal("Record(serial-1) reported a record that was never added")
	}
	if stats := v.Stats(); stats.Records != 0 || stats.Valid != 0 || stats.Withdrawn != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh validator at generation 1", stats)
	}
	audit, err := v.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Records != 0 || audit.Withdrawn != 0 || audit.Cached != 0 || audit.Orphans != 0 || audit.Generation != 1 {
		t.Fatalf("Audit() = %+v, want an empty index at generation 1", audit)
	}
	rec, err := v.AddROA(impl.ROARecord{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-1"})
	if err != nil {
		t.Fatalf("AddROA: %v", err)
	}
	if rec.Generation != 2 || v.Generation() != 2 {
		t.Fatalf("AddROA generation = %d and validator generation = %d, want 2", rec.Generation, v.Generation())
	}
	if got := v.ROCount(); got != 1 {
		t.Fatalf("ROCount() = %d, want 1", got)
	}
	if got := v.Records(); len(got) != 1 || got[0].Serial != "serial-1" {
		t.Fatalf("Records() = %+v, want serial-1", got)
	}
	stored, ok := v.Record("serial-1")
	if !ok || stored.ASN != "asn-64500" || stored.Prefix != "203.0.113.0/24" || stored.MaxLength != 24 {
		t.Fatalf("Record(serial-1) = %+v/%v, want the added record", stored, ok)
	}
	if got := v.Covered("asn-64500"); len(got) != 1 || got[0].Serial != "serial-1" {
		t.Fatalf("Covered(asn-64500) = %+v, want serial-1", got)
	}
	if stats := v.Stats(); stats.Records != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one record at generation 2", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	tighter := impl.Config{MaxROAs: 4, MaxPrefixLen: 26, SerialWindow: 2, SweepBudget: 2}
	if err := v.Configure(tighter); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := v.Config(); got != tighter {
		t.Fatalf("Config() = %+v, want %+v", got, tighter)
	}
	if got := v.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 after two adds and one configuration", got)
	}
	tight := tighter
	tight.MaxROAs = 1
	if err := v.Configure(tight); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("Configure below the active count = %v, want ErrRecordLimit", err)
	}
	if got := v.Config(); got != tighter {
		t.Fatalf("Config() after the rejected configuration = %+v, want %+v", got, tighter)
	}
	rec := addTestROA(t, v, "asn-64500", "10.0.0.0/24", 24, "serial-3")
	if rec.Generation != 5 {
		t.Fatalf("AddROA generation = %d, want 5", rec.Generation)
	}
	if got := v.ROCount(); got != 3 {
		t.Fatalf("ROCount() = %d, want 3", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testValidatorConfig()
	v := newTestValidator(t, cfg)
	cases := []struct {
		name string
		cfg  impl.Config
	}{
		{"zero records", impl.Config{MaxROAs: 0, MaxPrefixLen: 24, SerialWindow: 2, SweepBudget: 2}},
		{"negative records", impl.Config{MaxROAs: -4, MaxPrefixLen: 24, SerialWindow: 2, SweepBudget: 2}},
		{"zero prefix length", impl.Config{MaxROAs: 4, MaxPrefixLen: 0, SerialWindow: 2, SweepBudget: 2}},
		{"prefix length beyond the address size", impl.Config{MaxROAs: 4, MaxPrefixLen: 33, SerialWindow: 2, SweepBudget: 2}},
		{"zero serial window", impl.Config{MaxROAs: 4, MaxPrefixLen: 24, SerialWindow: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.Config{MaxROAs: 4, MaxPrefixLen: 24, SerialWindow: 2, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := v.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := v.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := v.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestAddAndQueryROARecords(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	first := addTestROA(t, v, "asn-64500", "203.0.113.0/24", 26, "serial-1")
	if first.Generation != 2 {
		t.Fatalf("first AddROA generation = %d, want 2", first.Generation)
	}
	second := addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	if second.Generation != 3 {
		t.Fatalf("second AddROA generation = %d, want 3", second.Generation)
	}
	third := addTestROA(t, v, "asn-64501", "203.0.113.0/24", 24, "serial-3")
	if third.Generation != 4 {
		t.Fatalf("third AddROA generation = %d, want 4", third.Generation)
	}
	if got := v.ROCount(); got != 3 {
		t.Fatalf("ROCount() = %d, want 3", got)
	}
	records := v.Records()
	if len(records) != 3 || records[0].Serial != "serial-2" || records[1].Serial != "serial-1" || records[2].Serial != "serial-3" {
		t.Fatalf("Records() = %+v, want serial-2, serial-1, serial-3", records)
	}
	covered := v.Covered("asn-64500")
	if len(covered) != 2 || covered[0].Serial != "serial-2" || covered[1].Serial != "serial-1" {
		t.Fatalf("Covered(asn-64500) = %+v, want serial-2 then serial-1", covered)
	}
	stored, ok := v.Record("serial-2")
	if !ok || stored.ASN != "asn-64500" || stored.Prefix != "198.51.100.0/24" || stored.MaxLength != 24 || stored.Generation != 3 {
		t.Fatalf("Record(serial-2) = %+v/%v, want the second record", stored, ok)
	}
	if stats := v.Stats(); stats.Records != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want three records at generation 4", stats)
	}
}

func TestValidateAgainstCoveringROA(t *testing.T) {
	v := newTestValidator(t, impl.Config{MaxROAs: 8, MaxPrefixLen: 28, SerialWindow: 3, SweepBudget: 4})
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 26, "serial-1")
	generation := v.Generation()
	exact, err := v.Validate("asn-64500", "203.0.113.0/24", generation)
	if err != nil {
		t.Fatalf("Validate exact prefix: %v", err)
	}
	if exact.Status != impl.OriginValid || exact.Serial != "serial-1" || exact.Generation != generation {
		t.Fatalf("Validate exact prefix = %+v, want a valid verdict backed by serial-1", exact)
	}
	moreSpecific, err := v.Validate("asn-64500", "203.0.113.128/25", generation)
	if err != nil {
		t.Fatalf("Validate more specific prefix: %v", err)
	}
	if moreSpecific.Status != impl.OriginValid {
		t.Fatalf("Validate more specific prefix = %+v, want valid", moreSpecific)
	}
	otherASN, err := v.Validate("asn-64501", "203.0.113.0/24", generation)
	if err != nil {
		t.Fatalf("Validate other ASN: %v", err)
	}
	if otherASN.Status != impl.OriginInvalid {
		t.Fatalf("Validate other ASN = %+v, want invalid", otherASN)
	}
	uncovered, err := v.Validate("asn-64500", "192.0.2.0/24", generation)
	if err != nil {
		t.Fatalf("Validate uncovered prefix: %v", err)
	}
	if uncovered.Status != impl.OriginUnknown {
		t.Fatalf("Validate uncovered prefix = %+v, want unknown", uncovered)
	}
	batch, err := v.ValidateBatch([]impl.OriginQuery{
		{ASN: "asn-64500", Prefix: "203.0.113.0/24", Generation: generation},
		{ASN: "asn-64502", Prefix: "203.0.113.0/24", Generation: generation},
	})
	if err != nil {
		t.Fatalf("ValidateBatch: %v", err)
	}
	if len(batch) != 2 || batch[0].Status != impl.OriginValid || batch[1].Status != impl.OriginInvalid {
		t.Fatalf("ValidateBatch = %+v, want valid then invalid", batch)
	}
	if stats := v.Stats(); stats.Valid != 2 || stats.Invalid != 1 || stats.Unknown != 1 {
		t.Fatalf("Stats() = %+v, want two valid, one invalid and one unknown verdict", stats)
	}
}

func TestWithdrawRemovesRecordAndReservesSerial(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	before := v.Generation()
	retired, err := v.WithdrawROA("serial-1")
	if err != nil {
		t.Fatalf("WithdrawROA: %v", err)
	}
	if retired != 1 {
		t.Fatalf("WithdrawROA retired %d records, want 1", retired)
	}
	if got := v.Generation(); got <= before {
		t.Fatalf("Generation() = %d, want it to advance past %d", got, before)
	}
	if got := v.ROCount(); got != 1 {
		t.Fatalf("ROCount() = %d, want 1", got)
	}
	if _, ok := v.Record("serial-1"); ok {
		t.Fatal("Record(serial-1) still reported a withdrawn record")
	}
	if got := v.Withdrawn(); len(got) != 1 || got[0] != "serial-1" {
		t.Fatalf("Withdrawn() = %+v, want serial-1", got)
	}
	if _, err := v.AddROA(impl.ROARecord{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-1"}); !errors.Is(err, impl.ErrSerialDuplicate) {
		t.Fatalf("AddROA with a retained serial = %v, want ErrSerialDuplicate", err)
	}
	if _, err := v.WithdrawROA("serial-1"); !errors.Is(err, impl.ErrSerialUnknown) {
		t.Fatalf("repeated WithdrawROA = %v, want ErrSerialUnknown", err)
	}
	retired, err = v.WithdrawASN("asn-64500")
	if err != nil {
		t.Fatalf("WithdrawASN: %v", err)
	}
	if retired != 1 {
		t.Fatalf("WithdrawASN retired %d records, want 1", retired)
	}
	if got := v.ROCount(); got != 0 {
		t.Fatalf("ROCount() = %d, want 0", got)
	}
	if stats := v.Stats(); stats.Withdrawn != 2 {
		t.Fatalf("Stats() = %+v, want two withdrawals", stats)
	}
}

func TestReloadReplacesIndex(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	before := v.Generation()
	report, err := v.Reload([]impl.ROARecord{
		{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-1"},
		{ASN: "asn-64502", Prefix: "10.0.0.0/24", MaxLength: 24, Serial: "serial-9"},
		{ASN: "asn-64503", Prefix: "10.0.1.0/24", MaxLength: 24, Serial: "serial-10"},
	})
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if report.Added != 2 || report.Removed != 1 || report.Kept != 1 || report.Records != 3 {
		t.Fatalf("Reload = %+v, want two added, one removed, one kept and three records", report)
	}
	if report.Generation <= before {
		t.Fatalf("Reload generation = %d, want it to advance past %d", report.Generation, before)
	}
	if _, ok := v.Record("serial-2"); ok {
		t.Fatal("Record(serial-2) survived a reload that dropped it")
	}
	if _, ok := v.Record("serial-9"); !ok {
		t.Fatal("Record(serial-9) is missing after the reload")
	}
	records := v.Records()
	if len(records) != 3 || records[0].Serial != "serial-9" || records[1].Serial != "serial-10" || records[2].Serial != "serial-1" {
		t.Fatalf("Records() = %+v, want serial-9, serial-10, serial-1", records)
	}
	if _, err := v.Reload([]impl.ROARecord{
		{ASN: "asn-64504", Prefix: "10.0.2.0/24", MaxLength: 24, Serial: "serial-20"},
		{ASN: "asn-64505", Prefix: "10.0.3.0/24", MaxLength: 24, Serial: "serial-20"},
	}); !errors.Is(err, impl.ErrSerialDuplicate) {
		t.Fatalf("Reload with a duplicate serial = %v, want ErrSerialDuplicate", err)
	}
	if got := v.ROCount(); got != 3 {
		t.Fatalf("ROCount() after the rejected reload = %d, want 3", got)
	}
	if _, ok := v.Record("serial-9"); !ok {
		t.Fatal("Record(serial-9) disappeared after a rejected reload")
	}
	staged, err := v.BeginReload([]impl.ROARecord{
		{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-1"},
		{ASN: "asn-64506", Prefix: "10.0.4.0/24", MaxLength: 24, Serial: "serial-30"},
	})
	if err != nil {
		t.Fatalf("BeginReload: %v", err)
	}
	if staged.TicketID == "" || staged.Records != 2 || staged.Generation != v.Generation() {
		t.Fatalf("BeginReload = %+v, want a staged batch of two records", staged)
	}
	if err := v.AbortReload(staged.TicketID); err != nil {
		t.Fatalf("AbortReload: %v", err)
	}
	if _, ok := v.Record("serial-30"); ok {
		t.Fatal("Record(serial-30) exists after the reload was aborted")
	}
	second, err := v.BeginReload([]impl.ROARecord{
		{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-1"},
		{ASN: "asn-64506", Prefix: "10.0.4.0/24", MaxLength: 24, Serial: "serial-30"},
	})
	if err != nil {
		t.Fatalf("second BeginReload: %v", err)
	}
	committed, err := v.CommitReload(second.TicketID)
	if err != nil {
		t.Fatalf("CommitReload: %v", err)
	}
	if committed.Added != 1 || committed.Kept != 1 || committed.Records != 2 {
		t.Fatalf("CommitReload = %+v, want one added and one kept record", committed)
	}
	if _, ok := v.Record("serial-30"); !ok {
		t.Fatal("Record(serial-30) is missing after the staged reload")
	}
	if got := v.ROCount(); got != 2 {
		t.Fatalf("ROCount() after the staged reload = %d, want 2", got)
	}
}

func TestAddROARejectsInvalidRecords(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	cases := []struct {
		name string
		rec  impl.ROARecord
		want error
	}{
		{"empty asn", impl.ROARecord{ASN: "", Prefix: "10.0.0.0/24", MaxLength: 24, Serial: "serial-2"}, impl.ErrInvalidArgument},
		{"empty prefix", impl.ROARecord{ASN: "asn-64500", Prefix: "", MaxLength: 24, Serial: "serial-2"}, impl.ErrInvalidArgument},
		{"empty serial", impl.ROARecord{ASN: "asn-64500", Prefix: "10.0.0.0/24", MaxLength: 24, Serial: ""}, impl.ErrInvalidArgument},
		{"prefix without a length", impl.ROARecord{ASN: "asn-64500", Prefix: "10.0.0.0", MaxLength: 24, Serial: "serial-2"}, impl.ErrInvalidArgument},
		{"maximum length below the prefix length", impl.ROARecord{ASN: "asn-64500", Prefix: "10.0.0.0/24", MaxLength: 8, Serial: "serial-2"}, impl.ErrPrefixLength},
		{"duplicate serial", impl.ROARecord{ASN: "asn-64501", Prefix: "10.0.1.0/24", MaxLength: 24, Serial: "serial-1"}, impl.ErrSerialDuplicate},
		{"duplicate origin", impl.ROARecord{ASN: "asn-64500", Prefix: "203.0.113.0/24", MaxLength: 24, Serial: "serial-2"}, impl.ErrRecordExists},
	}
	for _, testCase := range cases {
		if _, err := v.AddROA(testCase.rec); !errors.Is(err, testCase.want) {
			t.Fatalf("AddROA(%s) = %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if got := v.ROCount(); got != 1 {
		t.Fatalf("ROCount() after rejected records = %d, want 1", got)
	}
	if got := v.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected records = %d, want 2", got)
	}
	if stats := v.Stats(); stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestValidateReportsUnknownAndRejectsEmpty(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	generation := v.Generation()
	foreign, err := v.Validate("asn-64501", "203.0.113.0/24", generation)
	if err != nil {
		t.Fatalf("Validate foreign origin: %v", err)
	}
	if foreign.Status != impl.OriginInvalid || foreign.Reason == "" {
		t.Fatalf("Validate foreign origin = %+v, want invalid with a reason", foreign)
	}
	uncovered, err := v.Validate("asn-64500", "192.0.2.0/24", generation)
	if err != nil {
		t.Fatalf("Validate uncovered prefix: %v", err)
	}
	if uncovered.Status != impl.OriginUnknown || uncovered.Serial != "" {
		t.Fatalf("Validate uncovered prefix = %+v, want unknown without a backing serial", uncovered)
	}
	if _, err := v.Validate("", "203.0.113.0/24", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Validate with an empty ASN = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.Validate("asn-64500", "", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Validate with an empty prefix = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.Validate("asn-64500", "203.0.113.0", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Validate with a prefix that has no length = %v, want ErrInvalidArgument", err)
	}
	if stats := v.Stats(); stats.Invalid != 1 || stats.Unknown != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want one invalid, one unknown and three rejections", stats)
	}
}

func TestWithdrawRejectsUnknownSerial(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	before := v.Generation()
	if _, err := v.WithdrawROA("serial-x"); !errors.Is(err, impl.ErrSerialUnknown) {
		t.Fatalf("WithdrawROA(serial-x) = %v, want ErrSerialUnknown", err)
	}
	if _, err := v.WithdrawROA(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("WithdrawROA with an empty serial = %v, want ErrInvalidArgument", err)
	}
	if _, err := v.WithdrawASN("asn-64599"); !errors.Is(err, impl.ErrRecordMissing) {
		t.Fatalf("WithdrawASN(asn-64599) = %v, want ErrRecordMissing", err)
	}
	if got := v.Generation(); got != before {
		t.Fatalf("Generation() after rejected withdrawals = %d, want %d", got, before)
	}
	if got := v.ROCount(); got != 1 {
		t.Fatalf("ROCount() after rejected withdrawals = %d, want 1", got)
	}
	if _, ok := v.Record("serial-1"); !ok {
		t.Fatal("Record(serial-1) disappeared after rejected withdrawals")
	}
	if got := v.Withdrawn(); len(got) != 0 {
		t.Fatalf("Withdrawn() = %+v, want no tombstones", got)
	}
	if stats := v.Stats(); stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three rejections", stats)
	}
}

func TestROACapacityEnforced(t *testing.T) {
	cfg := testValidatorConfig()
	cfg.MaxROAs = 4
	v := newTestValidator(t, cfg)
	for i := 0; i < 4; i++ {
		addTestROA(t, v, "asn-64500", fmt.Sprintf("10.0.%d.0/24", i), 24, fmt.Sprintf("serial-%d", i))
	}
	before := v.Generation()
	if _, err := v.AddROA(impl.ROARecord{ASN: "asn-64500", Prefix: "10.0.4.0/24", MaxLength: 24, Serial: "serial-4"}); !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("AddROA beyond the capacity = %v, want ErrRecordLimit", err)
	}
	if got := v.ROCount(); got != 4 {
		t.Fatalf("ROCount() = %d, want 4", got)
	}
	if got := v.Generation(); got != before {
		t.Fatalf("Generation() after a rejected add = %d, want %d", got, before)
	}
	if _, err := v.WithdrawROA("serial-0"); err != nil {
		t.Fatalf("WithdrawROA: %v", err)
	}
	addTestROA(t, v, "asn-64500", "10.0.5.0/24", 24, "serial-5")
	if got := v.ROCount(); got != 4 {
		t.Fatalf("ROCount() after freeing a slot = %d, want 4", got)
	}
	if _, ok := v.Record("serial-5"); !ok {
		t.Fatal("Record(serial-5) is missing after freeing a slot")
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := impl.Config{MaxROAs: 8, MaxPrefixLen: 24, SerialWindow: 2, SweepBudget: 3}
	v := newTestValidator(t, cfg)
	for i := 0; i < 8; i++ {
		addTestROA(t, v, "asn-64500", fmt.Sprintf("10.0.%d.0/24", i), 24, fmt.Sprintf("serial-%d", i))
	}
	for i := 0; i < 8; i++ {
		if _, err := v.WithdrawROA(fmt.Sprintf("serial-%d", i)); err != nil {
			t.Fatalf("WithdrawROA(serial-%d): %v", i, err)
		}
	}
	if got := len(v.Withdrawn()); got != 8 {
		t.Fatalf("Withdrawn() holds %d tombstones, want 8", got)
	}
	before := v.Generation()
	purged := 0
	rounds := 0
	for len(v.Withdrawn()) > cfg.SerialWindow && rounds < 5 {
		report, err := v.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d tombstones, want between 1 and %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.Purged < 1 || report.Purged > report.Examined {
			t.Fatalf("Sweep round %d = %+v, want a purge inside the examined range", rounds, report)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d budget left = %d, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Retained != len(v.Withdrawn()) {
			t.Fatalf("Sweep round %d retained = %d, want %d", rounds, report.Retained, len(v.Withdrawn()))
		}
		purged += report.Purged
		rounds++
	}
	if got := len(v.Withdrawn()); got != cfg.SerialWindow {
		t.Fatalf("Withdrawn() holds %d tombstones after sweeping, want %d", got, cfg.SerialWindow)
	}
	if purged != 6 {
		t.Fatalf("sweeps purged %d tombstones, want 6", purged)
	}
	if got := v.Generation(); got <= before {
		t.Fatalf("Generation() = %d, want it to advance past %d", got, before)
	}
	settled := v.Generation()
	empty, err := v.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Purged != 0 || empty.BudgetLeft != cfg.SweepBudget || empty.Generation != settled {
		t.Fatalf("empty Sweep = %+v, want no change at generation %d", empty, settled)
	}
}

func TestSnapshotRoundTripKeepsIndex(t *testing.T) {
	cfg := testValidatorConfig()
	v := newTestValidator(t, cfg)
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	addTestROA(t, v, "asn-64501", "192.0.2.0/24", 24, "serial-3")
	if _, err := v.WithdrawROA("serial-3"); err != nil {
		t.Fatalf("WithdrawROA: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewOriginValidator(impl.Config{MaxROAs: 2, MaxPrefixLen: 20, SerialWindow: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != v.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, v.Generation())
	}
	if got := fresh.ROCount(); got != 2 {
		t.Fatalf("ROCount() after restore = %d, want 2", got)
	}
	if _, ok := fresh.Record("serial-1"); !ok {
		t.Fatal("Record(serial-1) is missing after restore")
	}
	if _, ok := fresh.Record("serial-3"); ok {
		t.Fatal("Record(serial-3) was not withdrawn in the snapshot")
	}
	if got := fresh.Withdrawn(); len(got) != 1 || got[0] != "serial-3" {
		t.Fatalf("Withdrawn() after restore = %+v, want serial-3", got)
	}
	verdict, err := fresh.Validate("asn-64500", "198.51.100.0/24", fresh.Generation())
	if err != nil {
		t.Fatalf("Validate after restore: %v", err)
	}
	if verdict.Status != impl.OriginValid || verdict.Serial != "serial-2" {
		t.Fatalf("Validate after restore = %+v, want a valid verdict backed by serial-2", verdict)
	}
	next := addTestROA(t, fresh, "asn-64509", "10.9.0.0/24", 24, "serial-9")
	if next.Generation != v.Generation()+1 {
		t.Fatalf("AddROA after restore generation = %d, want %d", next.Generation, v.Generation()+1)
	}
	if stats := fresh.Stats(); stats.Records != 3 || stats.Withdrawn != 1 {
		t.Fatalf("Stats() after restore = %+v, want three records and one withdrawal", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	v := newTestValidator(t, testValidatorConfig())
	addTestROA(t, v, "asn-64500", "203.0.113.0/24", 24, "serial-1")
	addTestROA(t, v, "asn-64500", "198.51.100.0/24", 24, "serial-2")
	good, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-roa-index"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	generation := v.Generation()
	for i, payload := range payloads {
		if err := v.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := v.ROCount(); got != 2 {
			t.Fatalf("ROCount() after rejected payload %d = %d, want 2", i, got)
		}
		if _, ok := v.Record("serial-1"); !ok {
			t.Fatalf("Record(serial-1) disappeared after rejected payload %d", i)
		}
		if got := v.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
		if got := v.Withdrawn(); len(got) != 0 {
			t.Fatalf("Withdrawn() after rejected payload %d = %+v, want none", i, got)
		}
	}
	addTestROA(t, v, "asn-64500", "10.0.0.0/24", 24, "serial-3")
	if got := v.ROCount(); got != 3 {
		t.Fatalf("ROCount() after the rejected payloads = %d, want 3", got)
	}
	if stats := v.Stats(); stats.Rejected != 0 || stats.Records != 3 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live index untouched", stats)
	}
}

func TestParallelAddsAndValidations(t *testing.T) {
	cfg := testValidatorConfig()
	cfg.MaxROAs = 16
	v := newTestValidator(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := v.AddROA(impl.ROARecord{
				ASN:       "asn-64500",
				Prefix:    fmt.Sprintf("10.1.%d.0/24", index),
				MaxLength: 24,
				Serial:    fmt.Sprintf("serial-%d", index),
			})
			if err != nil {
				failures <- fmt.Errorf("AddROA(10.1.%d.0/24): %w", index, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel add: %v", err)
	}
	if got := v.ROCount(); got != 6 {
		t.Fatalf("ROCount() = %d, want 6", got)
	}
	if got := v.Records(); len(got) != 6 {
		t.Fatalf("Records() = %+v, want six records", got)
	}
	generation := v.Generation()
	for i := 0; i < 6; i++ {
		verdict, err := v.Validate("asn-64500", fmt.Sprintf("10.1.%d.0/24", i), generation)
		if err != nil {
			t.Fatalf("Validate(10.1.%d.0/24): %v", i, err)
		}
		if verdict.Status != impl.OriginValid {
			t.Fatalf("Validate(10.1.%d.0/24) = %+v, want valid", i, verdict)
		}
	}
	if stats := v.Stats(); stats.Records != 6 || stats.Valid != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six records and six valid verdicts", stats)
	}
}
