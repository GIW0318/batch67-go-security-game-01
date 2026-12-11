package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the rhythm judge.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrChartExists     = errors.New("chart already exists")
	ErrChartNotFound   = errors.New("chart not found")
	ErrChartRunning    = errors.New("chart is already playing")
	ErrChartFinished   = errors.New("chart is already finished")
	ErrChartCap        = errors.New("chart capacity exhausted")
	ErrNoteCap         = errors.New("note capacity exhausted")
	ErrNoteNotFound    = errors.New("note not found")
	ErrAlreadyJudged   = errors.New("note is already judged")
	ErrOutOfWindow     = errors.New("timing offset is outside the good window")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Chart states and judgement grades kept by the judge.
const (
	ChartReady    = "ready"
	ChartPlaying  = "playing"
	ChartFinished = "finished"

	GradePerfect = "perfect"
	GradeGood    = "good"
	GradeMiss    = "miss"
)

// RhythmConfig bounds one rhythm judge.
type RhythmConfig struct {
	MaxCharts     int
	MaxNotes      int
	PerfectWindow int64
	GoodWindow    int64
}

// ChartView is the externally visible state of one chart.
type ChartView struct {
	ID         string
	Notes      int
	Judged     int
	Combo      int
	MaxCombo   int
	Score      int
	State      string
	Generation uint64
}

// Note is one scheduled note of a chart.
type Note struct {
	ChartID string
	Index   int
	At      int64
}

// Judgement is one recorded note outcome.
type Judgement struct {
	ChartID string
	Index   int
	Offset  int64
	Grade   string
	Combo   int
}

// RhythmStats counts the activity of one judge.
type RhythmStats struct {
	Charts     int
	Notes      int
	Perfect    int
	Good       int
	Miss       int
	Rejections int
	Generation uint64
}

// RhythmJudge tracks charts, their notes, the judgement log and the combo and
// accuracy ledgers.
type RhythmJudge struct {
	cfg    RhythmConfig
	mu     sync.Mutex
	gen    uint64
	charts map[string]*chartEntry
	stats  RhythmStats
}

// chartEntry keeps the private note and judgement material of one chart.
type chartEntry struct {
	view   ChartView
	notes  []Note
	judged map[int]*Judgement
	log    []Judgement
}

// NewRhythmJudge builds an empty judge with the given bounds.
func NewRhythmJudge(cfg RhythmConfig) *RhythmJudge {
	return &RhythmJudge{
		cfg:    cfg,
		charts: make(map[string]*chartEntry),
	}
}

// Configure replaces the bounds of the judge.
func (j *RhythmJudge) Configure(cfg RhythmConfig) error {
	return errNotImplemented
}

// Config returns the bounds the judge was built with.
func (j *RhythmJudge) Config() RhythmConfig {
	return j.cfg
}

// LoadChart records one chart with strictly increasing note times.
func (j *RhythmJudge) LoadChart(id string, times []int64) (ChartView, error) {
	return ChartView{}, errNotImplemented
}

// StartChart begins play on one loaded chart.
func (j *RhythmJudge) StartChart(id string) (ChartView, error) {
	return ChartView{}, errNotImplemented
}

// Chart returns the public view of one chart.
func (j *RhythmJudge) Chart(id string) (ChartView, bool) {
	return ChartView{}, false
}

// Charts lists every chart.
func (j *RhythmJudge) Charts() []ChartView {
	return nil
}

// Judge records one perfect or good note and advances the combo.
func (j *RhythmJudge) Judge(id string, index int, offset int64) (Judgement, error) {
	return Judgement{}, errNotImplemented
}

// Miss records one missed note and resets the combo.
func (j *RhythmJudge) Miss(id string, index int) (Judgement, error) {
	return Judgement{}, errNotImplemented
}

// JudgementOf returns the recorded outcome of one note.
func (j *RhythmJudge) JudgementOf(id string, index int) (Judgement, bool) {
	return Judgement{}, false
}

// Judgements lists the recorded outcomes of one chart in order.
func (j *RhythmJudge) Judgements(id string) []Judgement {
	return nil
}

// Combo reports the current combo of one chart.
func (j *RhythmJudge) Combo(id string) int {
	return 0
}

// MaxCombo reports the largest combo reached on one chart.
func (j *RhythmJudge) MaxCombo(id string) int {
	return 0
}

// Score reports the current score of one chart.
func (j *RhythmJudge) Score(id string) int {
	return 0
}

// Accuracy reports the integer accuracy percentage of one chart.
func (j *RhythmJudge) Accuracy(id string) int {
	return 0
}

// NoteCount reports how many notes one chart holds.
func (j *RhythmJudge) NoteCount(id string) int {
	return 0
}

// JudgedCount reports how many notes have an outcome.
func (j *RhythmJudge) JudgedCount(id string) int {
	return 0
}

// State reports the state of one chart.
func (j *RhythmJudge) State(id string) string {
	return ""
}

// ResetChart clears the outcomes of one chart and returns it to ready.
func (j *RhythmJudge) ResetChart(id string) (ChartView, error) {
	return ChartView{}, errNotImplemented
}

// EndChart manually finishes one chart.
func (j *RhythmJudge) EndChart(id string) (ChartView, error) {
	return ChartView{}, errNotImplemented
}

// Stats reports the counters of the judge.
func (j *RhythmJudge) Stats() RhythmStats {
	return RhythmStats{}
}

// Generation reports the generation of the judge.
func (j *RhythmJudge) Generation() uint64 {
	return j.gen
}

// Snapshot exports the charts, notes, judgements and counters.
func (j *RhythmJudge) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole judge state with a snapshot.
func (j *RhythmJudge) Restore(data []byte) error {
	return errNotImplemented
}

// rhythmSnapshot is the serialized form written by Snapshot.
type rhythmSnapshot struct {
	Version    int
	Config     RhythmConfig
	Gen        uint64
	Charts     []ChartView
	Notes      map[string][]Note
	Judgements map[string][]Judgement
	Stats      RhythmStats
}

// marshalRhythmSnapshot encodes a snapshot.
func marshalRhythmSnapshot(snap rhythmSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validRhythmConfig reports whether the bounds are usable.
func validRhythmConfig(cfg RhythmConfig) bool {
	return cfg.MaxCharts > 0 && cfg.MaxNotes > 0 && cfg.PerfectWindow >= 0 && cfg.GoodWindow > cfg.PerfectWindow
}
