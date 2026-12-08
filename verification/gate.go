// Package verification provides runtime reproduction, sampling and load
// checks for the SAE commit/confirm gate acceptance thresholds.
//
// The same attack matrix is driven against the production implementation
// (gsb/batch67-go-safety-net-12) and against NaiveGate, a deliberately
// vulnerable reference that reproduces the three defects from the task
// brief. The harness is only meaningful if it catches the reference defects,
// which the self-check tests assert.
package verification

import (
	"errors"
	"fmt"

	impl "gsb/batch67-go-safety-net-12"
)

// GateAPI is the surface exercised by the acceptance harness. Both the
// production gate and the vulnerable reference implement it.
type GateAPI interface {
	Begin(address string) (impl.AntiFloodToken, error)
	SubmitCommit(address string, msg impl.CommitMessage) (impl.CommitVerdict, error)
	DeriveConfirm(address string) ([]byte, error)
	Confirm(address string, value []byte) (impl.ConfirmVerdict, error)
	PeerState(address string) (impl.PeerSnapshot, bool)
	PMK(address string) (impl.PMKEntry, bool)
	PMKCount() int
	Stats() impl.SaeStats
	OperationTotals() impl.OperationCounters
}

// Harness frame dimensions and groups. The widths are small so a full matrix
// runs quickly while still making every scalar/element step observable.
const (
	HarnessScalarSize   = 8
	HarnessElementSize  = 16
	HarnessAllowedGroup = uint16(19)
	HarnessSecondGroup  = uint16(20)
	DisallowedGroup     = uint16(21)
	WeakGroup           = uint16(99)
	NaiveDefaultGroup   = uint16(19)
	BudgetMaxAttempts   = 4
)

// HarnessConfig builds a gate config sized for a matrix with addresses per
// attack class (four address prefixes are used by RunMatrix).
func HarnessConfig(addresses int) impl.SaeConfig {
	return impl.SaeConfig{
		MaxAttempts:   8,
		MaxPeers:      addresses*8 + 128,
		MaxPMKEntries: addresses*4 + 128,
		PMKLifetime:   1_000_000,
		ScalarSize:    HarnessScalarSize,
		ElementSize:   HarnessElementSize,
		AllowedGroups: []uint16{HarnessAllowedGroup, HarnessSecondGroup},
	}
}

// BudgetConfig is the tight per-address budget used by the budget scenario.
func BudgetConfig() impl.SaeConfig {
	return impl.SaeConfig{
		MaxAttempts:   BudgetMaxAttempts,
		MaxPeers:      64,
		MaxPMKEntries: 64,
		PMKLifetime:   1_000_000,
		ScalarSize:    HarnessScalarSize,
		ElementSize:   HarnessElementSize,
		AllowedGroups: []uint16{HarnessAllowedGroup, HarnessSecondGroup},
	}
}

// ScalarBytes returns a deterministic non-zero scalar of the harness width.
func ScalarBytes() []byte {
	b := make([]byte, HarnessScalarSize)
	for i := range b {
		b[i] = byte(i + 1)
	}
	return b
}

// ElementBytes returns a deterministic non-degenerate element of the harness
// width.
func ElementBytes() []byte {
	b := make([]byte, HarnessElementSize)
	for i := range b {
		b[i] = byte(17 + i)
	}
	return b
}

// CommitFrame builds one valid commit frame for the given token and group.
func CommitFrame(token string, group uint16) impl.CommitMessage {
	return impl.CommitMessage{
		Token:   token,
		Group:   group,
		Scalar:  ScalarBytes(),
		Element: ElementBytes(),
	}
}

// ClassReport is the measured disposition of one attack class.
type ClassReport struct {
	Name             string   `json:"name"`
	Inputs           int64    `json:"inputs"`
	Terminated       int64    `json:"terminated"`
	Rejected         int64    `json:"rejected"`
	RejectionRate    float64  `json:"rejectionRate"`
	IllegalPassed    int64    `json:"illegalPassed"`
	Aborted          int64    `json:"aborted"`
	PMKWrites        int64    `json:"pmkWrites"`
	ComputePassDelta int64    `json:"computePassDelta"`
	ScalarOpDelta    uint64   `json:"scalarOpDelta"`
	ElementOpDelta   uint64   `json:"elementOpDelta"`
	MaxAddrPasses    int      `json:"maxAddrComputePasses"`
	ReuseChecks      int64    `json:"reuseChecks"`
	ReuseBlocked     int64    `json:"reuseBlocked"`
	Violations       []string `json:"violations,omitempty"`
}

func (c *ClassReport) addViolation(format string, args ...any) {
	c.Violations = append(c.Violations, fmt.Sprintf(format, args...))
}

// MatrixReport aggregates every scenario of one gate run.
type MatrixReport struct {
	Mode    string       `json:"mode"`
	Replay  ClassReport  `json:"replay"`
	Group   ClassReport  `json:"group"`
	Confirm ClassReport  `json:"confirm"`
	Budget  BudgetReport `json:"budget"`
	Happy   HappyReport  `json:"happy"`
}

// BudgetReport checks the per-address compute budget.
type BudgetReport struct {
	MaxAttempts  int      `json:"maxAttempts"`
	Addresses    int      `json:"addresses"`
	Submissions  int64    `json:"submissions"`
	StoppedEarly int64    `json:"stoppedEarly"`
	MaxPasses    int      `json:"maxComputePasses"`
	WithinBudget bool     `json:"withinBudget"`
	Violations   []string `json:"violations,omitempty"`
}

// HappyReport checks that normal submissions still complete one auth.
type HappyReport struct {
	Addresses int   `json:"addresses"`
	Successes int64 `json:"successes"`
	PMKs      int   `json:"pmkPresent"`
	OK        bool  `json:"ok"`
}

// Violations returns every threshold violation across the matrix.
func (r *MatrixReport) Violations() []string {
	var violations []string
	violations = append(violations, r.Replay.Violations...)
	violations = append(violations, r.Group.Violations...)
	violations = append(violations, r.Confirm.Violations...)
	violations = append(violations, r.Budget.Violations...)
	if !r.Happy.OK {
		violations = append(violations, fmt.Sprintf("happy path completed %d/%d authentications", r.Happy.Successes, r.Happy.Addresses))
	}
	return violations
}

// RunOptions scales the matrix.
type RunOptions struct {
	Addresses int
	Replays   int
	BadGroup  uint16
}

// DefaultRunOptions returns the standard matrix scale.
func DefaultRunOptions() RunOptions {
	return RunOptions{Addresses: 128, Replays: 32, BadGroup: DisallowedGroup}
}

func rate(numerator, denominator int64) float64 {
	if denominator == 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

func isError(err error, target error) bool { return errors.Is(err, target) }
