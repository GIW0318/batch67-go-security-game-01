package task

import (
	"encoding/json"
	"errors"
	"math/big"
	"sort"
	"sync"
)

var (
	// ErrInvalidConfig 表示后坐力配置不满足约束。
	ErrInvalidConfig = errors.New("recoil_pattern_warden: invalid config")
	// ErrInvalidShot 表示射击输入本身不合法。
	ErrInvalidShot = errors.New("recoil_pattern_warden: invalid shot")
	// ErrDuplicateShot 表示射击序号重复或倒退。
	ErrDuplicateShot = errors.New("recoil_pattern_warden: duplicate or out-of-order shot sequence")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("recoil_pattern_warden: bad snapshot")
)

const recoilSnapshotVersion = 1

// RecoilConfig 描述后坐力曲线、封顶与回复参数。
type RecoilConfig struct {
	Curve               []int `json:"curve"`
	MaxShotDelta        int   `json:"max_shot_delta"`
	MaxOffset           int   `json:"max_offset"`
	HipRecoveryRate     int   `json:"hip_recovery_rate"`
	AimRecoveryRate     int   `json:"aim_recovery_rate"`
	AimAmplitudePercent int   `json:"aim_amplitude_percent"`
}

// RecoilState 是后坐力向量的可观察状态。
type RecoilState struct {
	Offset     int  `json:"offset"`
	BurstIndex int  `json:"burst_index"`
	Aiming     bool `json:"aiming"`
	Shots      int  `json:"shots"`
}

// ShotInput 是一次射击输入，Seq 为射击序号，IdleTicks 为距上一发的空闲帧数。
type ShotInput struct {
	Seq       int `json:"seq"`
	IdleTicks int `json:"idle_ticks"`
}

// ShotResult 是一发射击的结算结果。
type ShotResult struct {
	Seq        int  `json:"seq"`
	Applied    int  `json:"applied"`
	Offset     int  `json:"offset"`
	BurstIndex int  `json:"burst_index"`
	Recovered  int  `json:"recovered"`
	Capped     bool `json:"capped"`
}

// RecoilStats 汇总射击、拒绝与累计回复量。
type RecoilStats struct {
	Shots          int `json:"shots"`
	Rejected       int `json:"rejected"`
	RecoveredTotal int `json:"recovered_total"`
}

// RecoilPatternWarden 维护连射后坐力向量、连射序号与回复账。
type RecoilPatternWarden struct {
	mu             sync.Mutex
	cfg            RecoilConfig
	offset         int
	burstIndex     int
	aiming         bool
	lastSeq        int
	shots          int
	rejected       int
	recoveredTotal int
}

type recoilSnapshot struct {
	Version        int  `json:"version"`
	Offset         int  `json:"offset"`
	BurstIndex     int  `json:"burst_index"`
	Aiming         bool `json:"aiming"`
	LastSeq        int  `json:"last_seq"`
	Shots          int  `json:"shots"`
	Rejected       int  `json:"rejected"`
	RecoveredTotal int  `json:"recovered_total"`
}

// NewRecoilPatternWarden 校验配置并创建后坐力账。
func NewRecoilPatternWarden(cfg RecoilConfig) (*RecoilPatternWarden, error) {
	if len(cfg.Curve) == 0 {
		return nil, ErrInvalidConfig
	}
	for _, delta := range cfg.Curve {
		if delta <= 0 {
			return nil, ErrInvalidConfig
		}
	}
	if cfg.MaxShotDelta <= 0 ||
		cfg.MaxOffset <= 0 ||
		cfg.HipRecoveryRate < 0 ||
		cfg.AimRecoveryRate < 0 ||
		cfg.AimAmplitudePercent < 100 {
		return nil, ErrInvalidConfig
	}

	return &RecoilPatternWarden{
		cfg: RecoilConfig{
			Curve:               append([]int(nil), cfg.Curve...),
			MaxShotDelta:        cfg.MaxShotDelta,
			MaxOffset:           cfg.MaxOffset,
			HipRecoveryRate:     cfg.HipRecoveryRate,
			AimRecoveryRate:     cfg.AimRecoveryRate,
			AimAmplitudePercent: cfg.AimAmplitudePercent,
		},
	}, nil
}

// Config 返回当前配置副本。
func (w *RecoilPatternWarden) Config() RecoilConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.configLocked()
}

func (w *RecoilPatternWarden) configLocked() RecoilConfig {
	cfg := w.cfg
	cfg.Curve = append([]int(nil), w.cfg.Curve...)
	return cfg
}

// Fire 结算单发射击：先按空闲帧回复，再按曲线累加偏移。
func (w *RecoilPatternWarden) Fire(shot ShotInput) (ShotResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.validateShotLocked(shot); err != nil {
		w.rejected++
		return ShotResult{}, err
	}
	return w.fireLocked(shot), nil
}

func (w *RecoilPatternWarden) validateShotLocked(shot ShotInput) error {
	if shot.Seq <= 0 || shot.IdleTicks < 0 {
		return ErrInvalidShot
	}
	if shot.Seq <= w.lastSeq {
		return ErrDuplicateShot
	}
	return nil
}

func (w *RecoilPatternWarden) fireLocked(shot ShotInput) ShotResult {
	recovered := w.recoverLocked(shot.IdleTicks)

	curveIndex := w.burstIndex
	if curveIndex >= len(w.cfg.Curve) {
		curveIndex = len(w.cfg.Curve) - 1
	}
	rawDelta := w.cfg.Curve[curveIndex]
	if w.aiming {
		rawDelta, _ = safeScalePercent(rawDelta, w.cfg.AimAmplitudePercent)
	}

	applied := rawDelta
	capped := false
	if applied > w.cfg.MaxShotDelta {
		applied = w.cfg.MaxShotDelta
		capped = true
	}
	if remaining := w.cfg.MaxOffset - w.offset; applied > remaining {
		applied = remaining
		capped = true
	}
	if applied < 0 {
		applied = 0
	}

	w.offset += applied
	w.burstIndex++
	w.lastSeq = shot.Seq
	w.shots++

	return ShotResult{
		Seq:        shot.Seq,
		Applied:    applied,
		Offset:     w.offset,
		BurstIndex: w.burstIndex,
		Recovered:  recovered,
		Capped:     capped,
	}
}

// FireVolley 结算同帧多发，按射击序号升序逐发累加。
func (w *RecoilPatternWarden) FireVolley(shots []ShotInput) ([]ShotResult, error) {
	if len(shots) == 0 {
		return []ShotResult{}, nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	for _, shot := range shots {
		if shot.Seq <= 0 || shot.IdleTicks < 0 {
			w.rejected += len(shots)
			return nil, ErrInvalidShot
		}
	}

	ordered := append([]ShotInput(nil), shots...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Seq < ordered[j].Seq
	})

	for i, shot := range ordered {
		if i == 0 && shot.Seq <= w.lastSeq {
			w.rejected += len(shots)
			return nil, ErrDuplicateShot
		}
		if i > 0 && shot.Seq == ordered[i-1].Seq {
			w.rejected += len(shots)
			return nil, ErrDuplicateShot
		}
	}

	results := make([]ShotResult, 0, len(ordered))
	for _, shot := range ordered {
		results = append(results, w.fireLocked(shot))
	}
	return results, nil
}

// Recover 按帧数把偏移向零回拉。
func (w *RecoilPatternWarden) Recover(ticks int) RecoilState {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.recoverLocked(ticks)
	return w.stateLocked()
}

func (w *RecoilPatternWarden) recoverLocked(ticks int) int {
	if ticks <= 0 || w.offset <= 0 {
		return 0
	}

	rate := w.cfg.HipRecoveryRate
	if w.aiming {
		rate = w.cfg.AimRecoveryRate
	}
	if rate <= 0 {
		return 0
	}

	recovered := w.offset
	if ticks <= w.offset/rate {
		recovered = rate * ticks
	}
	w.offset -= recovered
	w.recoveredTotal += recovered
	return recovered
}

// SetAiming 切换瞄准姿态，但不改动已有偏移。
func (w *RecoilPatternWarden) SetAiming(on bool) RecoilState {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.aiming = on
	return w.stateLocked()
}

// State 返回当前状态副本。
func (w *RecoilPatternWarden) State() RecoilState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stateLocked()
}

func (w *RecoilPatternWarden) stateLocked() RecoilState {
	return RecoilState{
		Offset:     w.offset,
		BurstIndex: w.burstIndex,
		Aiming:     w.aiming,
		Shots:      w.shots,
	}
}

// Reset 清空偏移、连射序号与统计。
func (w *RecoilPatternWarden) Reset() RecoilState {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.offset = 0
	w.burstIndex = 0
	w.aiming = false
	w.lastSeq = 0
	w.shots = 0
	w.rejected = 0
	w.recoveredTotal = 0
	return w.stateLocked()
}

// Snapshot 输出包含偏移与连射序号的绝对快照。
func (w *RecoilPatternWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	snapshot := recoilSnapshot{
		Version:        recoilSnapshotVersion,
		Offset:         w.offset,
		BurstIndex:     w.burstIndex,
		Aiming:         w.aiming,
		LastSeq:        w.lastSeq,
		Shots:          w.shots,
		Rejected:       w.rejected,
		RecoveredTotal: w.recoveredTotal,
	}
	return json.Marshal(snapshot)
}

// Restore 用快照整体替换状态。
func (w *RecoilPatternWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot recoilSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != recoilSnapshotVersion ||
		snapshot.Offset < 0 ||
		snapshot.Offset > w.cfg.MaxOffset ||
		snapshot.BurstIndex < 0 ||
		snapshot.LastSeq < 0 ||
		snapshot.Shots < 0 ||
		snapshot.Rejected < 0 ||
		snapshot.RecoveredTotal < 0 {
		return ErrBadSnapshot
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.offset = snapshot.Offset
	w.burstIndex = snapshot.BurstIndex
	w.aiming = snapshot.Aiming
	w.lastSeq = snapshot.LastSeq
	w.shots = snapshot.Shots
	w.rejected = snapshot.Rejected
	w.recoveredTotal = snapshot.RecoveredTotal
	return nil
}

// Stats 返回射击统计副本。
func (w *RecoilPatternWarden) Stats() RecoilStats {
	w.mu.Lock()
	defer w.mu.Unlock()

	return RecoilStats{
		Shots:          w.shots,
		Rejected:       w.rejected,
		RecoveredTotal: w.recoveredTotal,
	}
}

func safeScalePercent(value, percent int) (int, bool) {
	if value <= 0 || percent <= 0 {
		return 0, false
	}
	if percent == 100 {
		return value, false
	}

	maxInt := int(^uint(0) >> 1)
	if value <= maxInt/percent {
		return value * percent / 100, false
	}

	product := new(big.Int).Mul(big.NewInt(int64(value)), big.NewInt(int64(percent)))
	scaled := new(big.Int).Div(product, big.NewInt(100))
	if scaled.IsInt64() {
		return int(scaled.Int64()), false
	}
	return maxInt, true
}
