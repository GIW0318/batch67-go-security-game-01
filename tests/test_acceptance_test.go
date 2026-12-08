package task

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-render-01"
)

func acceptanceConfig() impl.RefitConfig {
	return impl.RefitConfig{
		MaxLeafSize:     4,
		BinCount:        8,
		MaxDepth:        16,
		MaxTriangles:    4096,
		RefitNodeBudget: 4096,
		RebinPrimBudget: 20000,
	}
}

func alternatingTri(id string, i int) impl.Triangle {
	x := float64(i%17) * 3
	y := float64((i/17)%11) * 2
	z := float64((i/187)%5) * 1.5
	return impl.Triangle{
		ID: id,
		V0: impl.Vec3{X: x, Y: y, Z: z},
		V1: impl.Vec3{X: x + 0.7, Y: y + 0.05, Z: z},
		V2: impl.Vec3{X: x + 0.1, Y: y + 0.8, Z: z + 0.2},
	}
}

func TestAcceptance100RegistrationOrders(t *testing.T) {
	cfg := acceptanceConfig()
	cfg.MaxLeafSize = 3
	const count = 43
	tris := make([]impl.Triangle, count)
	for i := range tris {
		tris[i] = alternatingTri(fmt.Sprintf("tri-%03d", i), i)
	}

	var referenceNodes []impl.Node
	var referenceLeafMembers map[int][]string
	var referenceSnapshot []byte
	for seed := 0; seed < 100; seed++ {
		rng := rand.New(rand.NewSource(int64(seed)))
		order := rng.Perm(count)
		a := impl.NewRtxAccelRefit(cfg)
		for _, i := range order {
			if err := a.AddTriangle(tris[i]); err != nil {
				t.Fatalf("seed %d AddTriangle failed: %v", seed, err)
			}
		}
		if _, err := a.Build(); err != nil {
			t.Fatalf("seed %d Build failed: %v", seed, err)
		}
		nodes := a.Nodes()
		members := make(map[int][]string)
		for n := range nodes {
			ids, err := a.LeafTriangles(n)
			if err == nil {
				members[n] = ids
			}
		}
		snapshot, err := a.Snapshot()
		if err != nil {
			t.Fatalf("seed %d Snapshot failed: %v", seed, err)
		}
		if seed == 0 {
			referenceNodes = nodes
			referenceLeafMembers = members
			referenceSnapshot = snapshot
			continue
		}
		if !reflect.DeepEqual(nodes, referenceNodes) {
			t.Fatalf("seed %d node table differs", seed)
		}
		if !reflect.DeepEqual(members, referenceLeafMembers) {
			t.Fatalf("seed %d leaf membership differs", seed)
		}
		if !bytes.Equal(snapshot, referenceSnapshot) {
			t.Fatalf("seed %d snapshot bytes differ", seed)
		}
	}
}

func TestAcceptance100000RaysMatchLinearAfterMoves(t *testing.T) {
	cfg := acceptanceConfig()
	a := impl.NewRtxAccelRefit(cfg)
	const count = 96
	for i := 0; i < count; i++ {
		if err := a.AddTriangle(alternatingTri(fmt.Sprintf("ray-%03d", i), i)); err != nil {
			t.Fatalf("AddTriangle failed: %v", err)
		}
	}
	if _, err := a.Build(); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	// Force boxes and all ancestors to grow outside the original build range.
	for i := 0; i < count; i += 4 {
		base := float64(500 + i*3)
		tri := alternatingTri(fmt.Sprintf("ray-%03d", i), i)
		tri.V0 = impl.Vec3{X: base, Y: -base, Z: base / 4}
		tri.V1 = impl.Vec3{X: base + 1.25, Y: -base + 0.1, Z: base / 4}
		tri.V2 = impl.Vec3{X: base + 0.2, Y: -base + 1.5, Z: base/4 + 0.7}
		if err := a.MoveTriangle(tri.ID, tri.V0, tri.V1, tri.V2); err != nil {
			t.Fatalf("MoveTriangle failed: %v", err)
		}
	}
	result, err := a.Refit()
	if err != nil {
		t.Fatalf("Refit failed: %v", err)
	}
	if result.Nodes > cfg.RefitNodeBudget || result.Rebinned > cfg.RebinPrimBudget {
		t.Fatalf("refit exceeded budgets: %+v", result)
	}

	rng := rand.New(rand.NewSource(20261209))
	hits := 0
	for i := 0; i < 100000; i++ {
		origin := impl.Vec3{
			X: (rng.Float64()-0.5)*1600 + 250,
			Y: (rng.Float64()-0.5)*1600 - 250,
			Z: (rng.Float64()-0.5)*100 + 220,
		}
		target := impl.Vec3{
			X: (rng.Float64()-0.5)*900 + 250,
			Y: (rng.Float64()-0.5)*900 - 250,
			Z: (rng.Float64() - 0.5) * 900,
		}
		direction := impl.Vec3{X: target.X - origin.X, Y: target.Y - origin.Y, Z: target.Z - origin.Z}
		accel, err := a.IntersectAll(origin, direction)
		if err != nil {
			t.Fatalf("ray %d IntersectAll failed: %v", i, err)
		}
		linear := a.IntersectLinearAll(origin, direction)
		if !reflect.DeepEqual(accel, linear) {
			t.Fatalf("ray %d accel/linear mismatch:\naccel=%+v\nlinear=%+v", i, accel, linear)
		}
		hits += len(accel)
	}
	if hits == 0 {
		t.Fatalf("random ray set produced no hits; comparison was vacuous")
	}
}

func TestAcceptanceBudgetAndFailureState(t *testing.T) {
	cfg := acceptanceConfig()
	a := impl.NewRtxAccelRefit(cfg)
	const count = 512
	for i := 0; i < count; i++ {
		if err := a.AddTriangle(alternatingTri(fmt.Sprintf("budget-%03d", i), i)); err != nil {
			t.Fatalf("AddTriangle failed: %v", err)
		}
	}
	if _, err := a.Build(); err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	for i := 0; i < count; i += 7 {
		base := float64(200 + i)
		id := fmt.Sprintf("budget-%03d", i)
		if err := a.MoveTriangle(id,
			impl.Vec3{X: base, Y: base, Z: 10},
			impl.Vec3{X: base + 0.5, Y: base, Z: 10},
			impl.Vec3{X: base, Y: base + 0.5, Z: 11},
		); err != nil {
			t.Fatalf("MoveTriangle failed: %v", err)
		}
	}
	result, err := a.Refit()
	if err != nil {
		t.Fatalf("Refit failed: %v", err)
	}
	if result.Nodes > cfg.RefitNodeBudget {
		t.Fatalf("node visits %d exceed %d", result.Nodes, cfg.RefitNodeBudget)
	}
	if result.Rebinned > cfg.RebinPrimBudget {
		t.Fatalf("rebinned %d exceed %d", result.Rebinned, cfg.RebinPrimBudget)
	}

	cfg.RefitNodeBudget = result.Nodes - 1
	if cfg.RefitNodeBudget < 0 {
		cfg.RefitNodeBudget = 0
	}
	limited := impl.NewRtxAccelRefit(cfg)
	for i := 0; i < count; i++ {
		if err := limited.AddTriangle(alternatingTri(fmt.Sprintf("budget-%03d", i), i)); err != nil {
			t.Fatalf("limited AddTriangle failed: %v", err)
		}
	}
	if _, err := limited.Build(); err != nil {
		t.Fatalf("limited Build failed: %v", err)
	}
	for i := 0; i < count; i += 7 {
		base := float64(200 + i)
		id := fmt.Sprintf("budget-%03d", i)
		if err := limited.MoveTriangle(id,
			impl.Vec3{X: base, Y: base, Z: 10},
			impl.Vec3{X: base + 0.5, Y: base, Z: 10},
			impl.Vec3{X: base, Y: base + 0.5, Z: 11},
		); err != nil {
			t.Fatalf("limited MoveTriangle failed: %v", err)
		}
	}
	oldGen := limited.Generation()
	if _, err := limited.Refit(); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("over-budget error = %v", err)
	}
	if limited.Available() {
		t.Fatalf("over-budget structure is still available")
	}
	if limited.Generation() != oldGen {
		t.Fatalf("over-budget refit changed generation")
	}
	if _, err := limited.IntersectAll(impl.Vec3{Z: 1000}, impl.Vec3{Z: -1}); !errors.Is(err, impl.ErrStructureUnavailable) {
		t.Fatalf("over-budget query error = %v", err)
	}
	if _, err := limited.Build(); err != nil {
		t.Fatalf("recovery Build failed: %v", err)
	}
}

func TestAcceptanceConcurrentOnlineAndSnapshotCorruption(t *testing.T) {
	cfg := acceptanceConfig()
	a := impl.NewRtxAccelRefit(cfg)
	for i := 0; i < 64; i++ {
		if err := a.AddTriangle(alternatingTri(fmt.Sprintf("online-%03d", i), i)); err != nil {
			t.Fatalf("AddTriangle failed: %v", err)
		}
	}
	if _, err := a.Build(); err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(worker) + 17))
			for {
				select {
				case <-stop:
					return
				default:
				}
				origin := impl.Vec3{X: rng.Float64() * 60, Y: rng.Float64() * 30, Z: 40}
				direction := impl.Vec3{X: rng.Float64() - 0.5, Y: rng.Float64() - 0.5, Z: -1}
				_, _ = a.IntersectAll(origin, direction)
				_ = a.Stats()
			}
		}()
	}

	for frame := 0; frame < 80; frame++ {
		id := fmt.Sprintf("online-%03d", frame%64)
		base := float64(frame * 5)
		_ = a.MoveTriangle(id,
			impl.Vec3{X: base, Y: base, Z: base / 2},
			impl.Vec3{X: base + 0.5, Y: base, Z: base / 2},
			impl.Vec3{X: base, Y: base + 0.5, Z: base/2 + 1},
		)
		if _, err := a.Refit(); err != nil && !errors.Is(err, impl.ErrNoDirtyWork) {
			t.Fatalf("frame %d Refit failed: %v", frame, err)
		}
	}
	close(stop)
	wg.Wait()

	if !a.Available() {
		t.Fatalf("final structure is unavailable")
	}
	origin := impl.Vec3{X: 300, Y: 300, Z: 100}
	direction := impl.Vec3{Z: -1}
	accel, err := a.IntersectAll(origin, direction)
	if err != nil {
		t.Fatalf("final IntersectAll failed: %v", err)
	}
	if !reflect.DeepEqual(accel, a.IntersectLinearAll(origin, direction)) {
		t.Fatalf("final accel/linear mismatch")
	}

	snapshot, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	before := a.Stats()
	for i := 0; i < 1000; i++ {
		n := rand.Intn(len(snapshot) + 1)
		bad := append([]byte(nil), snapshot[:n]...)
		if n > 0 && n < len(snapshot) {
			bad[n-1] ^= byte(1 << uint(i%8))
		}
		if err := a.Restore(bad); err != nil && !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("corrupt snapshot %d error = %v", i, err)
		}
		if after := a.Stats(); after != before {
			t.Fatalf("corrupt snapshot %d mutated stats: %+v -> %+v", i, before, after)
		}
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v", err)
	}
	if err := a.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty object snapshot error = %v", err)
	}
}
