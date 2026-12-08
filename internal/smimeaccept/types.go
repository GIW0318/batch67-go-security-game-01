package smimeaccept

import (
	"time"

	task "gsb/batch67-go-safety-auth-08"
)

const CorpusSeed int64 = 20261209

// Options controls the deterministic acceptance corpus and runtime probes.
type Options struct {
	TotalSamples         int
	CacheCalls           int
	ConcurrencyWorkers   int
	ConcurrencyCalls     int
	IncludeTraceExamples bool
}

// CategoryReport summarizes one adversarial sample family.
type CategoryReport struct {
	Name             string         `json:"name"`
	Samples          int            `json:"samples"`
	FalseVerified    int            `json:"falseVerified"`
	Unexpected       int            `json:"unexpectedErrors"`
	ScanViolations   int            `json:"scanViolations"`
	MaxParts         int            `json:"maxParts"`
	MaxPartBytes     int            `json:"maxPartBytes"`
	ExpectedErrors   map[string]int `json:"expectedErrors"`
	UnexpectedErrors map[string]int `json:"unexpectedErrorKinds,omitempty"`
}

// PositiveReport records controls that must remain accepted.
type PositiveReport struct {
	HistoricalRevokedSamples  int `json:"historicalRevokedSamples"`
	HistoricalRevokedAccepted int `json:"historicalRevokedAccepted"`
	CurrentValidSamples       int `json:"currentValidSamples"`
	CurrentValidAccepted      int `json:"currentValidAccepted"`
	RenewedCurrentSamples     int `json:"renewedCurrentSamples"`
	RenewedCurrentAccepted    int `json:"renewedCurrentAccepted"`
	UnexpectedRejections      int `json:"unexpectedRejections"`
}

// CacheReport measures the 256-part / 1 MiB boundary and cache latency.
type CacheReport struct {
	MessageID      string        `json:"messageId"`
	PartsScanned   int           `json:"partsScanned"`
	MaxPartBytes   int           `json:"maxPartBytes"`
	CacheCalls     int           `json:"cacheCalls"`
	CacheHits      int           `json:"cacheHits"`
	TotalLatency   time.Duration `json:"totalLatency"`
	AverageLatency time.Duration `json:"averageLatency"`
	Error          string        `json:"error,omitempty"`
}

// ConcurrencyReport records the online same-key concurrency probe.
type ConcurrencyReport struct {
	Workers      int           `json:"workers"`
	Calls        int           `json:"calls"`
	Failures     int64         `json:"failures"`
	Duration     time.Duration `json:"duration"`
	CacheEntries int           `json:"cacheEntries"`
	Generation   uint64        `json:"generation"`
}

// TraceExample is one sampled verification plus its ordered trace.
type TraceExample struct {
	Name      string                 `json:"name"`
	Group     string                 `json:"group"`
	MessageID string                 `json:"messageId"`
	Want      string                 `json:"want"`
	Error     string                 `json:"error,omitempty"`
	Result    any                    `json:"result"`
	Trace     task.VerificationTrace `json:"trace"`
}

// Report is the machine-readable acceptance evidence.
type Report struct {
	StartedAt        time.Time         `json:"startedAt"`
	Duration         time.Duration     `json:"duration"`
	Seed             int64             `json:"seed"`
	Total            int               `json:"total"`
	FalseVerified    int               `json:"falseVerified"`
	UnexpectedErrors int               `json:"unexpectedErrors"`
	ScanViolations   int               `json:"scanViolations"`
	Pass             bool              `json:"pass"`
	Categories       []CategoryReport  `json:"categories"`
	PositiveControls PositiveReport    `json:"positiveControls"`
	Cache            CacheReport       `json:"cache"`
	Concurrency      ConcurrencyReport `json:"concurrency"`
	TraceExamples    []TraceExample    `json:"traceExamples,omitempty"`
}
