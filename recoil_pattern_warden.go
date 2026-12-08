package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("recoil_pattern_warden: not implemented")

	// ErrInvalidConfig 表示后坐力配置不满足约束。
	ErrInvalidConfig = errors.New("recoil_pattern_warden: invalid config")
	// ErrInvalidShot 表示射击输入本身不合法。
	ErrInvalidShot = errors.New("recoil_pattern_warden: invalid shot")
	// ErrDuplicateShot 表示射击序号重复或倒退。
	ErrDuplicateShot = errors.New("recoil_pattern_warden: duplicate or out-of-order shot sequence")
	// ErrBadSnapshot 表示快照为空或无法解析。
	ErrBadSnapshot = errors.New("recoil_pattern_warden: bad snapshot")
)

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

// NewRecoilPatternWarden 校验配置并创建后坐力账。
func NewRecoilPatternWarden(cfg RecoilConfig) (*RecoilPatternWarden, error) {
	return nil, errNotImplemented
}

// Config 返回当前配置副本。
func (w *RecoilPatternWarden) Config() RecoilConfig {
	return RecoilConfig{}
}

// Fire 结算单发射击：先按空闲帧回复，再按曲线累加偏移。
func (w *RecoilPatternWarden) Fire(shot ShotInput) (ShotResult, error) {
	return ShotResult{}, errNotImplemented
}

// FireVolley 结算同帧多发，按射击序号升序逐发累加。
func (w *RecoilPatternWarden) FireVolley(shots []ShotInput) ([]ShotResult, error) {
	return nil, errNotImplemented
}

// Recover 按帧数把偏移向零回拉。
func (w *RecoilPatternWarden) Recover(ticks int) RecoilState {
	return RecoilState{}
}

// SetAiming 切换瞄准姿态，但不改动已有偏移。
func (w *RecoilPatternWarden) SetAiming(on bool) RecoilState {
	return RecoilState{}
}

// State 返回当前状态副本。
func (w *RecoilPatternWarden) State() RecoilState {
	return RecoilState{}
}

// Reset 清空偏移、连射序号与统计。
func (w *RecoilPatternWarden) Reset() RecoilState {
	return RecoilState{}
}

// Snapshot 输出包含偏移与连射序号的绝对快照。
func (w *RecoilPatternWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore 用快照整体替换状态。
func (w *RecoilPatternWarden) Restore(data []byte) error {
	return errNotImplemented
}

// Stats 返回射击统计副本。
func (w *RecoilPatternWarden) Stats() RecoilStats {
	return RecoilStats{}
}
