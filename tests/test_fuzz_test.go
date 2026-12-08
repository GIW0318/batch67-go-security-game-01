package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-render-01"
)

func FuzzRestoreNoPanic(f *testing.F) {
	cfg := acceptanceConfig()
	a := impl.NewRtxAccelRefit(cfg)
	for i := 0; i < 12; i++ {
		if err := a.AddTriangle(alternatingTri(fmt.Sprintf("fuzz-%02d", i), i)); err != nil {
			f.Fatalf("AddTriangle failed: %v", err)
		}
	}
	if _, err := a.Build(); err != nil {
		f.Fatalf("Build failed: %v", err)
	}
	if err := a.MoveTriangle("fuzz-00", impl.Vec3{X: 100}, impl.Vec3{X: 101}, impl.Vec3{Y: 1}); err != nil {
		f.Fatalf("MoveTriangle failed: %v", err)
	}
	snapshot, err := a.Snapshot()
	if err != nil {
		f.Fatalf("Snapshot failed: %v", err)
	}

	f.Add([]byte(nil))
	f.Add([]byte("{}"))
	f.Add(snapshot)
	f.Add([]byte(`{"magic":"rtx-accel-refit","version":1}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		target := impl.NewRtxAccelRefit(cfg)
		err := target.Restore(data)
		if err != nil && !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore returned unexpected error: %v", err)
		}
		_ = target.Stats()
		_ = target.Nodes()
		_ = target.NodeCount()
		_ = target.Available()
		_ = target.Generation()
		_, _ = target.IntersectAll(impl.Vec3{Z: 10}, impl.Vec3{Z: -1})
		_ = target.IntersectLinearAll(impl.Vec3{Z: 10}, impl.Vec3{Z: -1})
	})
}
