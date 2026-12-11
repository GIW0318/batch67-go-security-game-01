package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-http2-priority-tree"
)

func testPriorityConfig() impl.PriorityConfig {
	return impl.PriorityConfig{
		MaxStreams: 4,
		MaxWeight:  8,
		MaxDepth:   2,
	}
}

func mustOpenStream(t *testing.T, p *impl.PriorityTree, id, parent, weight int) impl.Stream {
	t.Helper()
	stream, err := p.OpenStream(id, parent, weight)
	if err != nil {
		t.Fatalf("OpenStream(%d) failed: %v", id, err)
	}
	return stream
}

func TestNewTreeStartsEmpty(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	stream := mustOpenStream(t, p, 1, 0, 1)
	if stream.ID != 1 || stream.Parent != 0 || stream.Weight != 1 || stream.State != impl.StreamOpen || stream.Sent != 0 {
		t.Fatalf("stream = %+v, want a fresh root stream", stream)
	}
	if got := p.Depth(1); got != 0 {
		t.Fatalf("Depth = %d, want 0", got)
	}
	if stats := p.Stats(); stats.Streams != 1 || stats.Open != 1 {
		t.Fatalf("stats = %+v, want one open stream", stats)
	}
}

func TestConfigureReplacesPriorityLimits(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	cfg := impl.PriorityConfig{MaxStreams: 8, MaxWeight: 16, MaxDepth: 3}
	if err := p.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := p.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustOpenStream(t, p, 2, 0, 4)
	if got := p.Weight(2); got != 4 {
		t.Fatalf("Weight = %d, want 4", got)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	cases := []impl.PriorityConfig{
		{MaxStreams: 0, MaxWeight: 8, MaxDepth: 2},
		{MaxStreams: 2, MaxWeight: 0, MaxDepth: 2},
		{MaxStreams: 2, MaxWeight: 8, MaxDepth: 0},
	}
	for i, cfg := range cases {
		if err := p.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestOpenStreamRecordsDependency(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	child := mustOpenStream(t, p, 2, 1, 4)
	if child.Parent != 1 || child.Weight != 4 {
		t.Fatalf("stream = %+v, want a child of stream 1 with weight 4", child)
	}
	if got := p.Depth(2); got != 1 {
		t.Fatalf("Depth = %d, want 1", got)
	}
	children := p.Children(1)
	if len(children) != 1 || children[0].ID != 2 {
		t.Fatalf("Children = %+v, want stream 2", children)
	}
	if roots := p.Children(0); len(roots) != 1 || roots[0].ID != 1 {
		t.Fatalf("Children(0) = %+v, want the root stream", roots)
	}
}

func TestReparentRejectsCycleAndMovesStream(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	mustOpenStream(t, p, 2, 1, 1)
	mustOpenStream(t, p, 3, 2, 1)
	if _, err := p.Reparent(1, 3, 1); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("cycle error = %v, want ErrDependencyCycle", err)
	}
	moved, err := p.Reparent(2, 0, 3)
	if err != nil {
		t.Fatalf("Reparent failed: %v", err)
	}
	if moved.Parent != 0 || moved.Weight != 3 || p.Depth(2) != 0 {
		t.Fatalf("stream = %+v, want the stream moved to the root", moved)
	}
	if children := p.Children(1); len(children) != 0 {
		t.Fatalf("Children(1) = %+v, want no children after the move", children)
	}
	if stats := p.Stats(); stats.Reparent != 1 {
		t.Fatalf("stats = %+v, want one reparent", stats)
	}
}

func TestSetWeightValidatesRange(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	updated, err := p.SetWeight(1, 6)
	if err != nil {
		t.Fatalf("SetWeight failed: %v", err)
	}
	if updated.Weight != 6 {
		t.Fatalf("stream = %+v, want weight 6", updated)
	}
	if _, err := p.SetWeight(1, 9); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("overweight error = %v, want ErrInvalidArgument", err)
	}
	if _, err := p.SetWeight(1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero weight error = %v, want ErrInvalidArgument", err)
	}
	if got := p.Weight(1); got != 6 {
		t.Fatalf("Weight = %d, want the accepted 6", got)
	}
}

func TestCloseStreamRemovesFromSelection(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	mustOpenStream(t, p, 2, 0, 2)
	closed, err := p.CloseStream(2)
	if err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	if closed.State != impl.StreamClosed {
		t.Fatalf("stream = %+v, want the closed state", closed)
	}
	selected, err := p.Select()
	if err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if selected.ID != 1 {
		t.Fatalf("selected = %+v, want the only open stream", selected)
	}
	if stats := p.Stats(); stats.Closed != 1 || stats.Open != 1 {
		t.Fatalf("stats = %+v, want one closed and one open stream", stats)
	}
}

func TestCloseStreamRejectsParentWithChildren(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	mustOpenStream(t, p, 2, 1, 1)
	if _, err := p.CloseStream(1); !errors.Is(err, impl.ErrStreamHasChildren) {
		t.Fatalf("close parent error = %v, want ErrStreamHasChildren", err)
	}
	stored, ok := p.Stream(1)
	if !ok || stored.State != impl.StreamOpen {
		t.Fatalf("stream = %+v/%v, want the open parent", stored, ok)
	}
}

func TestSelectHonorsWeightAndSentCount(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 2)
	mustOpenStream(t, p, 2, 0, 5)
	mustOpenStream(t, p, 3, 0, 5)
	first, err := p.Select()
	if err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if first.ID != 2 {
		t.Fatalf("first = %+v, want stream 2 on the identifier tie", first)
	}
	second, err := p.Select()
	if err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if second.ID != 3 {
		t.Fatalf("second = %+v, want stream 3 on the sent-count tie", second)
	}
	if stats := p.Stats(); stats.Selected != 2 {
		t.Fatalf("stats = %+v, want two selections", stats)
	}
}

func TestOpenStreamRejectsDuplicateID(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	if _, err := p.OpenStream(1, 0, 2); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("duplicate stream error = %v, want ErrStreamExists", err)
	}
	if got := p.Stats().Streams; got != 1 {
		t.Fatalf("Streams = %d, want 1", got)
	}
}

func TestUnknownStreamAndParentRejected(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	if _, err := p.OpenStream(2, 99, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown parent error = %v, want ErrStreamNotFound", err)
	}
	if _, err := p.SetWeight(99, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown weight error = %v, want ErrStreamNotFound", err)
	}
	if _, err := p.Reparent(99, 0, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown reparent error = %v, want ErrStreamNotFound", err)
	}
	if _, err := p.Select(); !errors.Is(err, impl.ErrNoStream) {
		t.Fatalf("empty select error = %v, want ErrNoStream", err)
	}
}

func TestStreamCapEnforced(t *testing.T) {
	cfg := testPriorityConfig()
	cfg.MaxStreams = 2
	p := impl.NewPriorityTree(cfg)
	mustOpenStream(t, p, 1, 0, 1)
	mustOpenStream(t, p, 2, 0, 1)
	if _, err := p.OpenStream(3, 0, 1); !errors.Is(err, impl.ErrStreamCap) {
		t.Fatalf("stream cap error = %v, want ErrStreamCap", err)
	}
	if got := p.Stats().Streams; got != 2 {
		t.Fatalf("Streams = %d, want 2", got)
	}
}

func TestWeightAndDepthLimitsEnforced(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 1)
	mustOpenStream(t, p, 2, 1, 1)
	mustOpenStream(t, p, 3, 2, 1)
	if _, err := p.OpenStream(4, 3, 1); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("depth error = %v, want ErrDepthExceeded", err)
	}
	if got := p.Depth(3); got != 2 {
		t.Fatalf("Depth = %d, want 2", got)
	}
}

func TestSnapshotRestoresTree(t *testing.T) {
	p := impl.NewPriorityTree(testPriorityConfig())
	mustOpenStream(t, p, 1, 0, 3)
	mustOpenStream(t, p, 2, 1, 5)
	mustOpenStream(t, p, 3, 0, 1)
	if _, err := p.Select(); err != nil {
		t.Fatalf("Select failed: %v", err)
	}
	if _, err := p.CloseStream(3); err != nil {
		t.Fatalf("CloseStream failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPriorityTree(testPriorityConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	child, ok := restored.Stream(2)
	if !ok || child.Parent != 1 || child.Weight != 5 {
		t.Fatalf("restored stream = %+v/%v, want the child of stream 1", child, ok)
	}
	closed, ok := restored.Stream(3)
	if !ok || closed.State != impl.StreamClosed {
		t.Fatalf("restored stream = %+v/%v, want the closed stream", closed, ok)
	}
	if got := restored.Depth(2); got != 1 {
		t.Fatalf("Depth = %d, want 1", got)
	}
	selected, err := restored.Select()
	if err != nil {
		t.Fatalf("Select after restore failed: %v", err)
	}
	if selected.ID != 2 || selected.Sent != 2 {
		t.Fatalf("selected = %+v, want the restored high-weight stream with the continued send count", selected)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentOpenOnDifferentStreams(t *testing.T) {
	cfg := impl.PriorityConfig{MaxStreams: 16, MaxWeight: 8, MaxDepth: 2}
	p := impl.NewPriorityTree(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = p.OpenStream(i+1, 0, 1+i%8)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("stream %d failed: %v", i, err)
		}
	}
	if stats := p.Stats(); stats.Streams != workers || stats.Open != workers {
		t.Fatalf("stats = %+v, want %d open streams", stats, workers)
	}
}
