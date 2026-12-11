package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-ip-fragment-reassembly"
)

func testFragmentConfig() impl.FragmentConfig {
	return impl.FragmentConfig{
		MaxSets:            4,
		MaxFragmentsPerSet: 6,
		MaxDatagramBytes:   1000,
		TimeoutTicks:       30,
	}
}

func newTestSet(t *testing.T, cfg impl.FragmentConfig) *impl.FragmentSet {
	t.Helper()
	return impl.NewFragmentSet(cfg)
}

func mustStart(t *testing.T, s *impl.FragmentSet, id string, tick int64) impl.Datagram {
	t.Helper()
	d, err := s.Start(id, "ipv4", "10.0.0.1", "10.0.0.2", tick)
	if err != nil {
		t.Fatalf("Start(%q) failed: %v", id, err)
	}
	return d
}

func mustAdd(t *testing.T, s *impl.FragmentSet, id string, offset, length int, more bool, tick int64) impl.Datagram {
	t.Helper()
	d, err := s.AddFragment(id, offset, length, more, tick)
	if err != nil {
		t.Fatalf("AddFragment(%q, %d, %d, %v) failed: %v", id, offset, length, more, err)
	}
	return d
}

func TestNewSetStartsEmpty(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	if got := s.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := s.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	d := mustStart(t, s, "d1", 1)
	if d.ID != "d1" || d.State != impl.DatagramCollecting || d.Received != 0 || d.TotalBytes != 0 || d.Fragments != 0 {
		t.Fatalf("datagram = %+v, want an empty collecting datagram", d)
	}
	if got := s.Stats().Sets; got != 1 {
		t.Fatalf("Stats().Sets = %d, want 1", got)
	}
}

func TestConfigureReplacesSetLimits(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	cfg := impl.FragmentConfig{
		MaxSets:            8,
		MaxFragmentsPerSet: 10,
		MaxDatagramBytes:   2000,
		TimeoutTicks:       60,
	}
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := s.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		mustStart(t, s, fmt.Sprintf("d-%d", i), 1)
	}
	if got := s.Usage(); got != 6 {
		t.Fatalf("Usage() = %d, want 6", got)
	}
	if got := s.Timeout(); got != 60 {
		t.Fatalf("Timeout() = %d, want 60", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	cases := []impl.FragmentConfig{
		{MaxSets: 0, MaxFragmentsPerSet: 6, MaxDatagramBytes: 1000, TimeoutTicks: 30},
		{MaxSets: 4, MaxFragmentsPerSet: 0, MaxDatagramBytes: 1000, TimeoutTicks: 30},
		{MaxSets: 4, MaxFragmentsPerSet: 6, MaxDatagramBytes: 0, TimeoutTicks: 30},
		{MaxSets: 4, MaxFragmentsPerSet: 6, MaxDatagramBytes: 1000, TimeoutTicks: 0},
	}
	for i, cfg := range cases {
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := s.Config(); got != testFragmentConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAddFragmentRecordsRange(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	d := mustAdd(t, s, "d1", 0, 100, true, 5)
	if d.Fragments != 1 || d.TotalBytes != 100 || d.Received != 1 || d.LastSeen != 5 || d.State != impl.DatagramCollecting {
		t.Fatalf("datagram = %+v, want one 100-byte fragment still collecting", d)
	}
	frags := s.OrderFragments("d1")
	if len(frags) != 1 || frags[0].Offset != 0 || frags[0].Length != 100 || !frags[0].More {
		t.Fatalf("fragments = %+v, want the recorded range", frags)
	}
	if got := s.FragmentCount("d1"); got != 1 {
		t.Fatalf("FragmentCount() = %d, want 1", got)
	}
	if got := s.TotalBytes("d1"); got != 100 {
		t.Fatalf("TotalBytes() = %d, want 100", got)
	}
	if got := s.Stats().Fragments; got != 1 {
		t.Fatalf("Stats().Fragments = %d, want 1", got)
	}
}

func TestOutOfOrderFragmentsComplete(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	partial := mustAdd(t, s, "d1", 100, 100, false, 1)
	if partial.State != impl.DatagramCollecting || partial.TotalBytes != 200 {
		t.Fatalf("datagram = %+v, want a collecting datagram spanning 200 bytes", partial)
	}
	d := mustAdd(t, s, "d1", 0, 100, true, 2)
	if d.State != impl.DatagramComplete || d.TotalBytes != 200 || d.Fragments != 2 {
		t.Fatalf("datagram = %+v, want the complete datagram", d)
	}
	if got := s.Pending(); got != 0 {
		t.Fatalf("Pending() = %d, want 0", got)
	}
	if got := s.CompleteCount(); got != 1 {
		t.Fatalf("CompleteCount() = %d, want 1", got)
	}
	stats := s.Stats()
	if stats.Complete != 1 || stats.Collecting != 0 || stats.Bytes != 200 {
		t.Fatalf("stats = %+v, want one complete datagram spanning 200 bytes", stats)
	}
}

func TestDuplicateFragmentIsIgnored(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	mustAdd(t, s, "d1", 0, 100, true, 1)
	d := mustAdd(t, s, "d1", 0, 100, true, 2)
	if d.Fragments != 1 || d.TotalBytes != 100 || d.Received != 1 {
		t.Fatalf("datagram = %+v, want the duplicate to leave the datagram unchanged", d)
	}
	if got := s.Stats().Fragments; got != 1 {
		t.Fatalf("Stats().Fragments = %d, want 1", got)
	}
}

func TestDropReleasesDatagram(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	mustAdd(t, s, "d1", 0, 100, true, 1)
	dropped, err := s.Drop("d1")
	if err != nil {
		t.Fatalf("Drop failed: %v", err)
	}
	if dropped.State != impl.DatagramDropped {
		t.Fatalf("datagram = %+v, want the dropped state", dropped)
	}
	if got := s.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := s.Stats().Dropped; got != 1 {
		t.Fatalf("Stats().Dropped = %d, want 1", got)
	}
}

func TestStartRejectsDuplicateAndBadIdentity(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	if _, err := s.Start("d1", "ipv4", "10.0.0.3", "10.0.0.4", 1); !errors.Is(err, impl.ErrDuplicateDatagram) {
		t.Fatalf("duplicate datagram error = %v, want ErrDuplicateDatagram", err)
	}
	bad := []struct {
		id, proto, src, dst string
	}{
		{"", "ipv4", "10.0.0.1", "10.0.0.2"},
		{"d2", "", "10.0.0.1", "10.0.0.2"},
		{"d2", "sctp", "10.0.0.1", "10.0.0.2"},
		{"d2", "ipv4", "", "10.0.0.2"},
		{"d2", "ipv4", "10.0.0.1", ""},
	}
	for i, tc := range bad {
		if _, err := s.Start(tc.id, tc.proto, tc.src, tc.dst, 1); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Start error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := s.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want the original datagram only", got)
	}
}

func TestAddFragmentRejectsUnknownDatagram(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	if _, err := s.AddFragment("missing", 0, 10, true, 1); !errors.Is(err, impl.ErrDatagramNotFound) {
		t.Fatalf("add unknown error = %v, want ErrDatagramNotFound", err)
	}
	if _, err := s.Drop("missing"); !errors.Is(err, impl.ErrDatagramNotFound) {
		t.Fatalf("drop unknown error = %v, want ErrDatagramNotFound", err)
	}
	if _, ok := s.DatagramOf("missing"); ok {
		t.Fatalf("DatagramOf(missing) = true, want false")
	}
}

func TestAddFragmentRejectsOverlap(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	mustAdd(t, s, "d1", 0, 100, true, 1)
	if _, err := s.AddFragment("d1", 50, 100, true, 2); !errors.Is(err, impl.ErrOverlap) {
		t.Fatalf("overlap error = %v, want ErrOverlap", err)
	}
	if got := s.FragmentCount("d1"); got != 1 {
		t.Fatalf("FragmentCount() = %d, want 1", got)
	}
	if got := s.TotalBytes("d1"); got != 100 {
		t.Fatalf("TotalBytes() = %d, want 100", got)
	}
	if got := s.Stats().Overlaps; got != 1 {
		t.Fatalf("Stats().Overlaps = %d, want 1", got)
	}
}

func TestAddFragmentRejectsBadRange(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "d1", 0)
	cases := []struct {
		offset int
		length int
	}{
		{-1, 10},
		{0, 0},
		{0, -5},
	}
	for i, tc := range cases {
		if _, err := s.AddFragment("d1", tc.offset, tc.length, true, 1); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := s.FragmentCount("d1"); got != 0 {
		t.Fatalf("FragmentCount() = %d, want 0", got)
	}
	if got := s.TotalBytes("d1"); got != 0 {
		t.Fatalf("TotalBytes() = %d, want 0", got)
	}
}

func TestSetCapEnforcedAndReused(t *testing.T) {
	cfg := testFragmentConfig()
	cfg.MaxSets = 2
	s := newTestSet(t, cfg)
	mustStart(t, s, "d1", 0)
	mustStart(t, s, "d2", 0)
	if _, err := s.Start("d3", "ipv4", "10.0.0.1", "10.0.0.2", 1); !errors.Is(err, impl.ErrSetFull) {
		t.Fatalf("start over cap error = %v, want ErrSetFull", err)
	}
	if _, err := s.Drop("d1"); err != nil {
		t.Fatalf("Drop failed: %v", err)
	}
	mustStart(t, s, "d3", 0)
	if got := s.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want capacity to be reused", got)
	}
}

func TestFragmentAndSizeCapsEnforced(t *testing.T) {
	cfg := testFragmentConfig()
	cfg.MaxFragmentsPerSet = 2
	s := newTestSet(t, cfg)
	mustStart(t, s, "d1", 0)
	mustAdd(t, s, "d1", 0, 100, true, 1)
	mustAdd(t, s, "d1", 100, 100, true, 2)
	if _, err := s.AddFragment("d1", 200, 100, true, 3); !errors.Is(err, impl.ErrFragmentCap) {
		t.Fatalf("fragment cap error = %v, want ErrFragmentCap", err)
	}
	if got := s.FragmentCount("d1"); got != 2 {
		t.Fatalf("FragmentCount() = %d, want 2", got)
	}
	if _, err := s.AddFragment("d1", 900, 200, true, 3); !errors.Is(err, impl.ErrDatagramTooLarge) {
		t.Fatalf("oversized datagram error = %v, want ErrDatagramTooLarge", err)
	}
}

func TestSnapshotRestoresPartialAndComplete(t *testing.T) {
	s := newTestSet(t, testFragmentConfig())
	mustStart(t, s, "partial", 0)
	mustAdd(t, s, "partial", 0, 100, true, 1)
	mustAdd(t, s, "partial", 100, 100, true, 2)
	mustStart(t, s, "complete", 3)
	mustAdd(t, s, "complete", 0, 150, false, 4)
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFragmentSet(testFragmentConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	partial, ok := restored.DatagramOf("partial")
	if !ok || partial.State != impl.DatagramCollecting || partial.Fragments != 2 || partial.TotalBytes != 200 {
		t.Fatalf("restored datagram = %+v/%v, want the collecting datagram", partial, ok)
	}
	complete, ok := restored.DatagramOf("complete")
	if !ok || complete.State != impl.DatagramComplete || complete.TotalBytes != 150 {
		t.Fatalf("restored datagram = %+v/%v, want the complete datagram", complete, ok)
	}
	if got := restored.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}
	if got := restored.CompleteCount(); got != 1 {
		t.Fatalf("CompleteCount() = %d, want 1", got)
	}
	if got := len(restored.OrderFragments("partial")); got != 2 {
		t.Fatalf("OrderFragments(partial) = %d, want 2", got)
	}
	order := restored.Order()
	if len(order) != 2 || order[0] != "partial" || order[1] != "complete" {
		t.Fatalf("Order() = %v, want [partial complete]", order)
	}
}

func TestConcurrentStartDifferentDatagrams(t *testing.T) {
	cfg := testFragmentConfig()
	cfg.MaxSets = 16
	s := newTestSet(t, cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Start(fmt.Sprintf("con-%02d", i), "ipv4", "10.9.0.1", "10.8.0.1", 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Start %d failed: %v", i, err)
		}
	}
	if got := s.Usage(); got != workers {
		t.Fatalf("Usage() = %d, want %d", got, workers)
	}
	if got := s.Pending(); got != workers {
		t.Fatalf("Pending() = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if _, ok := s.DatagramOf(fmt.Sprintf("con-%02d", i)); !ok {
			t.Fatalf("datagram %d missing after concurrent starts", i)
		}
	}
}
