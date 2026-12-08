package task

import (
	"math"
	"math/rand"
	"testing"
)

// zzOracleRear 是测试内独立的 atan2 全角差预言机，口径与实现注释一致：
// RearSectorDegrees 为背后锥区总张角，中心为朝向反方向，边界含等号（同量级数值容差）。
func zzOracleRear(facing Facing, targetPos, hitPoint Point, rearDegrees int) bool {
	hx := hitPoint.X - targetPos.X
	hy := hitPoint.Y - targetPos.Y
	if (hx == 0 && hy == 0) || (facing.X == 0 && facing.Y == 0) {
		return false
	}
	af := math.Atan2(facing.Y, facing.X)
	ah := math.Atan2(hy, hx)
	d := math.Abs(ah - af)
	if d > math.Pi {
		d = 2*math.Pi - d
	}
	threshold := math.Pi - float64(rearDegrees)*math.Pi/360
	eps := rearAngleEpsDeg * math.Pi / 180
	return d >= threshold-eps
}

func TestZZRearSectorDifferentialSampling(t *testing.T) {
	rng := rand.New(rand.NewSource(74340))
	const probes = 2_000_000
	mismatches := 0
	var maxRearDev float64 = -1
	var minFrontDev float64 = 1e9
	rearChoices := []int{1, 2, 3, 15, 30, 45, 60, 90, 120, 150, 179, 180}
	for i := 0; i < probes; i++ {
		rear := rearChoices[rng.Intn(len(rearChoices))]
		fa := rng.Float64() * 2 * math.Pi
		// 故意使用非单位、甚至带缩放的朝向向量，验证归一化与角度无关性。
		scale := 0.2 + rng.Float64()*9.8
		facing := Facing{X: math.Cos(fa) * scale, Y: math.Sin(fa) * scale}
		targetPos := Point{X: (rng.Float64() - 0.5) * 100, Y: (rng.Float64() - 0.5) * 100}
		ha := rng.Float64() * 2 * math.Pi
		radius := rng.Float64()*200 + 0.001
		if i%997 == 0 {
			radius = 0 // 零方向边界
		}
		hitPoint := Point{X: targetPos.X + radius*math.Cos(ha), Y: targetPos.Y + radius*math.Sin(ha)}

		got, dev := rearSectorHit(facing, targetPos, hitPoint, rear)
		want := zzOracleRear(facing, targetPos, hitPoint, rear)
		if got != want {
			mismatches++
			if mismatches <= 10 {
				t.Errorf("probe %d R=%d facing=%+v pos=%+v hit=%+v dev=%.12f got=%v want=%v",
					i, rear, facing, targetPos, hitPoint, dev, got, want)
			}
		}
		if got {
			if dev > float64(rear)/2+rearAngleEpsDeg+1e-12 {
				t.Fatalf("probe %d rear verdict but deviation %.9f exceeds half aperture %.3f", i, dev, float64(rear)/2)
			}
			if dev > maxRearDev {
				maxRearDev = dev
			}
		} else if !math.IsNaN(dev) && dev < minFrontDev {
			minFrontDev = dev
		}
	}
	t.Logf("direct geometry differential probes=%d mismatches=%d maxRearDev=%.9f minFrontDev=%.9f",
		probes, mismatches, maxRearDev, minFrontDev)
	if mismatches != 0 {
		t.Fatalf("geometry mismatches=%d", mismatches)
	}
}

func TestZZRearSectorBoundaryTable(t *testing.T) {
	for _, rear := range []int{1, 30, 60, 90, 120, 150, 180} {
		half := float64(rear) / 2
		cases := []struct {
			offsetDeg float64
			want      bool
		}{
			{0, true},
			{-1e-7, true},
			{1e-7, false},
			{1e-3, false},
			{-1e-3, true},
		}
		for _, tc := range cases {
			dev := half + tc.offsetDeg
			if dev < 0 {
				dev = 0
			}
			if dev > 180 {
				dev = 180
			}
			rad := dev * math.Pi / 180
			p := Point{X: 100 * math.Cos(math.Pi+rad), Y: 100 * math.Sin(math.Pi+rad)}
			got, actualDev := rearSectorHit(Facing{X: 1, Y: 0}, Point{}, p, rear)
			if got != tc.want {
				t.Errorf("R=%d offset=%g dev=%.12f actual=%.12f got=%v want=%v", rear, tc.offsetDeg, dev, actualDev, got, tc.want)
			}
		}
	}
}

func FuzzZZRearSector(f *testing.F) {
	f.Add(120, 1.0, 0.0, 0.0, 0.0, -5.0, 0.0)
	f.Add(120, 1.0, 0.0, 0.0, 0.0, 0.0, 10.0)
	f.Add(180, 0.6, 0.8, 1.0, 2.0, -100.0, 0.0)
	f.Fuzz(func(t *testing.T, rear int, fx, fy, px, py, hx, hy float64) {
		if rear < 1 || rear > 180 {
			rear = 120
		}
		facing := Facing{X: fx, Y: fy}
		targetPos := Point{X: px, Y: py}
		hitPoint := Point{X: px + hx, Y: py + hy}
		got, dev := rearSectorHit(facing, targetPos, hitPoint, rear)
		if got && (!math.IsNaN(dev) && dev > float64(rear)/2+rearAngleEpsDeg+1e-9) {
			t.Fatalf("rear outside configured sector: dev=%v half=%v", dev, float64(rear)/2)
		}
		_ = zzOracleRear(facing, targetPos, hitPoint, rear)
	})
}
