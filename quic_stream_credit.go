// Package task implements a QUIC stream credit ledger that tracks one
// connection-level credit pool, one credit window per stream and a generation
// that advances on every successful snapshot restore.
//
// Opening a stream reserves one full stream window from the connection pool.
// Sending consumes credit from that stream window and never touches the
// connection pool again. Receiving returns credit to the stream window up to
// the reserved size. Closing or resetting a stream returns the reservation to
// the connection pool and the remaining stream credit exactly once, after
// which the stream identifier is retired and can never be opened again.
//
// The ledger keeps the invariant that the connection usage equals the sum of
// the reservations of all open streams. The exported drift field is always
// zero; a snapshot that would break the invariant is rejected instead of being
// restored.
package task

import (
	"errors"
	"math"
	"sort"
	"sync"
)

// errNotImplemented is returned by every skeleton method that carries an error
// until the ledger behaviour described by the method comments is implemented.
var errNotImplemented = errors.New("not implemented")

// Errors reported while validating limits, opening and fencing streams,
// moving credit, terminating streams and restoring snapshots.
var (
	ErrBadLimits           = errors.New("quic credit ledger: invalid limits")
	ErrLimitsInUse         = errors.New("quic credit ledger: limits cannot change while streams exist")
	ErrLimitsBelowUsage    = errors.New("quic credit ledger: limits below current usage")
	ErrBadStreamID         = errors.New("quic credit ledger: invalid stream identifier")
	ErrStreamExists        = errors.New("quic credit ledger: stream is already open")
	ErrStreamRetired       = errors.New("quic credit ledger: stream identifier was retired")
	ErrStreamNotFound      = errors.New("quic credit ledger: stream not found")
	ErrStreamClosed        = errors.New("quic credit ledger: stream is closed")
	ErrStreamReset         = errors.New("quic credit ledger: stream was reset")
	ErrStreamTableFull     = errors.New("quic credit ledger: stream table is full")
	ErrConnCreditExhausted = errors.New("quic credit ledger: connection credit exhausted")
	ErrStreamCredit        = errors.New("quic credit ledger: stream credit exhausted")
	ErrBadAmount           = errors.New("quic credit ledger: invalid credit amount")
	ErrCreditOverflow      = errors.New("quic credit ledger: credit above the reserved window")
	ErrBadClock            = errors.New("quic credit ledger: clock moved backwards")
	ErrCorruptImage        = errors.New("quic credit ledger: malformed snapshot")
)

// Absolute bounds and the only snapshot encoding version accepted by Restore.
const (
	ConnCreditCeiling   = 1 << 20
	StreamCreditCeiling = 65535
	StreamTableCeiling  = 8192
	SnapshotVersion     = 1
)

// Stream lifecycle states recorded by the ledger.
const (
	StreamOpen   = "open"
	StreamClosed = "closed"
	StreamReset  = "reset"
)

// LedgerLimits carries the connection credit pool, the size of one stream
// window and the number of stream records the table may ever hold. Every field
// is mandatory and positive. The connection pool may not exceed
// ConnCreditCeiling, the stream window may not exceed StreamCreditCeiling or
// the connection pool, and the table bound may not exceed StreamTableCeiling.
type LedgerLimits struct {
	ConnCredit   int
	StreamCredit int
	MaxStreams   int
}

// StreamView is the externally visible state of one stream record. Credit is
// the credit still available to the stream, Reserved is the window reserved
// from the connection pool when it was opened, and Sent and Received are the
// cumulative amounts moved through this stream.
type StreamView struct {
	StreamID         uint32
	State            string
	Credit           int
	Reserved         int
	OpenedGeneration uint64
	OpenedAt         int64
	Sent             uint64
	Received         uint64
	ResetCode        uint32
}

// ConnectionView is the externally visible state of the connection credit
// pool.
type ConnectionView struct {
	Limit         int
	Used          int
	Available     int
	Generation    uint64
	OpenStreams   int
	Records       int
	ClosedStreams int
	ResetStreams  int
}

// LedgerStats is the cumulative accounting of one ledger. Streams counts open
// streams, Records counts every stream record including closed and reset
// tombstones, and CreditDrift is the difference between the connection usage
// and the sum of open reservations, which is always zero.
type LedgerStats struct {
	Generation           uint64
	Streams              int
	Records              int
	ConnLimit            int
	ConnUsed             int
	ConnAvailable        int
	CreditDrift          int
	Opened               uint64
	Sent                 uint64
	Received             uint64
	Closed               uint64
	Resets               uint64
	ReturnedStreamCredit uint64
	ReturnedConnCredit   uint64
	Restores             uint64
}

// LedgerImage is the serialized form of a whole ledger. The stream list is
// ordered by stream identifier, so equal ledgers produce equal images.
type LedgerImage struct {
	Version    int
	Limits     LedgerLimits
	Generation uint64
	ConnUsed   int
	Clock      int64
	Streams    []StreamView
	Report     LedgerStats
}

// QUICStreamCreditLedger is one connection credit ledger.
type QUICStreamCreditLedger struct {
	mu            sync.Mutex
	cfg           LedgerLimits
	generation    uint64
	connUsed      int
	clock         int64
	streams       map[uint32]StreamView
	openStreams   int
	closedStreams int
	resetStreams  int
	report        LedgerStats
}

// NewQUICStreamCreditLedger builds an empty ledger with the given limits,
// generation one and clock zero. The returned ledger is always usable; limits
// are validated on Configure, OpenStream and Restore.
func NewQUICStreamCreditLedger(limits LedgerLimits) *QUICStreamCreditLedger {
	return &QUICStreamCreditLedger{
		cfg:        limits,
		generation: 1,
		streams:    make(map[uint32]StreamView),
	}
}

// Config returns the limits currently in force.
func (l *QUICStreamCreditLedger) Config() LedgerLimits {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces every limit after validating the new set. The call
// reports ErrBadLimits when a field is non-positive, when the connection pool
// exceeds ConnCreditCeiling, when the stream window exceeds
// StreamCreditCeiling or the connection pool, or when the table bound exceeds
// StreamTableCeiling. It reports ErrLimitsInUse when the stream window changes
// while any stream record exists, and ErrLimitsBelowUsage when the connection
// pool is smaller than the current usage or the table bound is smaller than
// the current record count. On any rejection the previous limits stay in force
// and no state changes.
func (l *QUICStreamCreditLedger) Configure(limits LedgerLimits) error {
	if !validLimits(limits) {
		return ErrBadLimits
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	records := len(l.streams)
	if limits.StreamCredit != l.cfg.StreamCredit && records != 0 {
		return ErrLimitsInUse
	}
	if limits.ConnCredit < l.connUsed || limits.MaxStreams < records {
		return ErrLimitsBelowUsage
	}

	l.cfg = limits
	l.ensureMaps()
	return nil
}

// SetClock advances the ledger clock to now and reports ErrBadClock when now is
// negative or smaller than the current value; an equal value is accepted. Every
// stream records the clock value observed when it was opened.
func (l *QUICStreamCreditLedger) SetClock(now int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now < 0 || now < l.clock {
		return ErrBadClock
	}
	l.clock = now
	return nil
}

// OpenStream opens one stream in the current generation. A zero identifier
// reports ErrBadStreamID, an identifier that is already open reports
// ErrStreamExists and an identifier that was closed or reset reports
// ErrStreamRetired. The call reserves one full stream window from the
// connection pool, so it reports ErrConnCreditExhausted when the pool has less
// than one window left and ErrStreamTableFull when the table bound is reached;
// closed and reset records keep their table slot, so they also count towards
// the bound. A successful open returns the stream with full credit and the
// current generation.
func (l *QUICStreamCreditLedger) OpenStream(streamID uint32) (StreamView, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validLimits(l.cfg) {
		return StreamView{}, ErrBadLimits
	}
	if streamID == 0 {
		return StreamView{}, ErrBadStreamID
	}
	if existing, ok := l.streams[streamID]; ok {
		if existing.State == StreamOpen {
			return StreamView{}, ErrStreamExists
		}
		return StreamView{}, ErrStreamRetired
	}
	if len(l.streams) >= l.cfg.MaxStreams {
		return StreamView{}, ErrStreamTableFull
	}
	if l.cfg.ConnCredit-l.connUsed < l.cfg.StreamCredit {
		return StreamView{}, ErrConnCreditExhausted
	}

	l.ensureMaps()
	view := StreamView{
		StreamID:         streamID,
		State:            StreamOpen,
		Credit:           l.cfg.StreamCredit,
		Reserved:         l.cfg.StreamCredit,
		OpenedGeneration: l.generation,
		OpenedAt:         l.clock,
	}
	l.streams[streamID] = view
	l.connUsed += view.Reserved
	l.openStreams++
	l.report.Opened++
	return view, nil
}

// Send consumes amount credits from one open stream. A non-positive amount
// reports ErrBadAmount, an unknown identifier ErrStreamNotFound, a closed
// stream ErrStreamClosed and a reset stream ErrStreamReset. The call reports
// ErrStreamCredit when the stream window holds less than amount; on any
// rejection the stream credit and cumulative counters are unchanged. A
// successful send never touches the connection pool, because the whole window
// was already reserved at open time.
func (l *QUICStreamCreditLedger) Send(streamID uint32, amount int) (StreamView, error) {
	if amount <= 0 {
		return StreamView{}, ErrBadAmount
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	stream, ok := l.streams[streamID]
	if !ok {
		return StreamView{}, ErrStreamNotFound
	}
	if err := streamStateError(stream.State); err != nil {
		return StreamView{}, err
	}
	if stream.Credit < amount {
		return StreamView{}, ErrStreamCredit
	}

	stream.Credit -= amount
	stream.Sent += uint64(amount)
	l.streams[streamID] = stream
	l.report.Sent += uint64(amount)
	return stream, nil
}

// Receive returns amount credits to one open stream. A non-positive amount
// reports ErrBadAmount, an unknown identifier ErrStreamNotFound, a closed
// stream ErrStreamClosed and a reset stream ErrStreamReset. The call reports
// ErrCreditOverflow when the returned credit would exceed the reserved window;
// otherwise the stream credit grows by exactly amount and the cumulative
// received counter grows by the same value. The connection pool is untouched.
func (l *QUICStreamCreditLedger) Receive(streamID uint32, amount int) (StreamView, error) {
	if amount <= 0 {
		return StreamView{}, ErrBadAmount
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	stream, ok := l.streams[streamID]
	if !ok {
		return StreamView{}, ErrStreamNotFound
	}
	if err := streamStateError(stream.State); err != nil {
		return StreamView{}, err
	}
	if amount > stream.Reserved-stream.Credit {
		return StreamView{}, ErrCreditOverflow
	}

	stream.Credit += amount
	stream.Received += uint64(amount)
	l.streams[streamID] = stream
	l.report.Received += uint64(amount)
	return stream, nil
}

// CloseStream terminates one open stream. An unknown identifier reports
// ErrStreamNotFound, a closed stream ErrStreamClosed and a reset stream
// ErrStreamReset. A successful close returns the stream's reservation to the
// connection pool, returns the remaining stream credit exactly once, zeroes the
// stream credit, marks the record closed and keeps its table slot so the
// identifier can never be reused. The returned stream state has zero credit.
func (l *QUICStreamCreditLedger) CloseStream(streamID uint32) (StreamView, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.terminate(streamID, StreamClosed, 0)
}

// ResetStream terminates one open stream with a reset code. The validation and
// accounting are the same as CloseStream: the connection reservation and the
// remaining stream credit are returned exactly once, the stream credit becomes
// zero and the record becomes a reset tombstone. A stream that is already
// closed reports ErrStreamClosed, one that is already reset reports
// ErrStreamReset and an unknown identifier reports ErrStreamNotFound.
func (l *QUICStreamCreditLedger) ResetStream(streamID uint32, code uint32) (StreamView, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.terminate(streamID, StreamReset, code)
}

// ConnectionState reports the connection credit pool. Used is the sum of the
// reservations of all open streams, Available is the remaining pool and
// Generation is the current ledger generation.
func (l *QUICStreamCreditLedger) ConnectionState() ConnectionView {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.connectionLocked()
}

// StreamState returns a copy of one stream record. Unknown identifiers report
// false. Closed and reset tombstones remain queryable with zero credit.
func (l *QUICStreamCreditLedger) StreamState(streamID uint32) (StreamView, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	stream, ok := l.streams[streamID]
	return stream, ok
}

// Stats returns the cumulative ledger accounting. CreditDrift is always zero:
// the connection usage equals the sum of the reservations of all open streams.
// ConnAvailable is the connection limit minus the usage.
func (l *QUICStreamCreditLedger) Stats() LedgerStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.statsLocked()
}

// Snapshot returns a deep copy of the whole ledger: limits, generation,
// connection usage, clock, stream records and cumulative report. Records are
// ordered by stream identifier.
func (l *QUICStreamCreditLedger) Snapshot() (LedgerImage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	streams := make([]StreamView, 0, len(l.streams))
	for _, stream := range l.streams {
		streams = append(streams, stream)
	}
	sort.Slice(streams, func(i, j int) bool {
		return streams[i].StreamID < streams[j].StreamID
	})

	return LedgerImage{
		Version:    SnapshotVersion,
		Limits:     l.cfg,
		Generation: l.generation,
		ConnUsed:   l.connUsed,
		Clock:      l.clock,
		Streams:    streams,
		Report:     l.statsLocked(),
	}, nil
}

// Restore validates an image and only then replaces the whole ledger state. An
// image is rejected with ErrCorruptImage when its version is not
// SnapshotVersion, its limits are invalid, its generation is zero, its clock is
// negative, a stream identifier is zero or repeated, a stream state is unknown,
// a reservation differs from the configured stream window, a credit is negative
// or above its reservation, a closed or reset record still carries credit, a
// record was opened in a generation or at a clock value ahead of the image or
// at a negative clock, the connection usage differs from the sum of open
// reservations or exceeds the pool, or the report's generation, usage,
// available credit, stream counts, drift or record count disagree with the
// payload. A rejected restore changes nothing. A successful restore
// deep-copies the payload and advances the ledger generation by one, so every
// generation value observed before the restore is stale.
func (l *QUICStreamCreditLedger) Restore(image LedgerImage) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validLimits(image.Limits) || image.Version != SnapshotVersion || image.Generation == 0 || image.Clock < 0 {
		return ErrCorruptImage
	}
	if len(image.Streams) > image.Limits.MaxStreams {
		return ErrCorruptImage
	}

	seen := make(map[uint32]struct{}, len(image.Streams))
	openCount, closedCount, resetCount := 0, 0, 0
	var openReserved int64
	var sumSent, sumReceived uint64
	var returnedConn, returnedStream uint64

	for _, stream := range image.Streams {
		if stream.StreamID == 0 {
			return ErrCorruptImage
		}
		if _, exists := seen[stream.StreamID]; exists {
			return ErrCorruptImage
		}
		seen[stream.StreamID] = struct{}{}

		if stream.State != StreamOpen && stream.State != StreamClosed && stream.State != StreamReset {
			return ErrCorruptImage
		}
		if stream.Reserved != image.Limits.StreamCredit || stream.Credit < 0 || stream.Credit > stream.Reserved {
			return ErrCorruptImage
		}
		if stream.OpenedGeneration == 0 || stream.OpenedGeneration > image.Generation {
			return ErrCorruptImage
		}
		if stream.OpenedAt < 0 || stream.OpenedAt > image.Clock {
			return ErrCorruptImage
		}
		if stream.Sent < stream.Received || stream.Sent-stream.Received > uint64(stream.Reserved) {
			return ErrCorruptImage
		}
		if stream.State == StreamClosed {
			if stream.Credit != 0 || stream.ResetCode != 0 {
				return ErrCorruptImage
			}
			closedCount++
			returnedConn += uint64(stream.Reserved)
			remaining := uint64(stream.Reserved) - (stream.Sent - stream.Received)
			if returnedStream > math.MaxUint64-remaining {
				return ErrCorruptImage
			}
			returnedStream += remaining
		} else if stream.State == StreamReset {
			if stream.Credit != 0 {
				return ErrCorruptImage
			}
			resetCount++
			returnedConn += uint64(stream.Reserved)
			remaining := uint64(stream.Reserved) - (stream.Sent - stream.Received)
			if returnedStream > math.MaxUint64-remaining {
				return ErrCorruptImage
			}
			returnedStream += remaining
		} else {
			if stream.Credit != int(uint64(stream.Reserved)-(stream.Sent-stream.Received)) || stream.ResetCode != 0 {
				return ErrCorruptImage
			}
			openCount++
			openReserved += int64(stream.Reserved)
		}

		if sumSent > math.MaxUint64-stream.Sent {
			return ErrCorruptImage
		}
		sumSent += stream.Sent
		if sumReceived > math.MaxUint64-stream.Received {
			return ErrCorruptImage
		}
		sumReceived += stream.Received
	}

	if openReserved < 0 || openReserved > int64(image.Limits.ConnCredit) || int(openReserved) != image.ConnUsed {
		return ErrCorruptImage
	}
	if image.ConnUsed < 0 || image.ConnUsed > image.Limits.ConnCredit {
		return ErrCorruptImage
	}

	report := image.Report
	if report.Generation != image.Generation ||
		report.ConnLimit != image.Limits.ConnCredit ||
		report.ConnUsed != image.ConnUsed ||
		report.ConnAvailable != image.Limits.ConnCredit-image.ConnUsed ||
		report.Streams != openCount ||
		report.Records != len(image.Streams) ||
		report.CreditDrift != 0 ||
		report.Opened != uint64(len(image.Streams)) ||
		report.Closed != uint64(closedCount) ||
		report.Resets != uint64(resetCount) ||
		report.Sent != sumSent ||
		report.Received != sumReceived ||
		report.ReturnedConnCredit != returnedConn ||
		report.ReturnedStreamCredit != returnedStream {
		return ErrCorruptImage
	}
	if report.Restores == math.MaxUint64 {
		return ErrCorruptImage
	}

	streams := make(map[uint32]StreamView, len(image.Streams))
	for _, stream := range image.Streams {
		streams[stream.StreamID] = stream
	}

	l.cfg = image.Limits
	l.generation = image.Generation + 1
	l.connUsed = int(openReserved)
	l.clock = image.Clock
	l.streams = streams
	l.openStreams = openCount
	l.closedStreams = closedCount
	l.resetStreams = resetCount
	report.Restores++
	l.report = report
	return nil
}

func validLimits(limits LedgerLimits) bool {
	return limits.ConnCredit > 0 &&
		limits.ConnCredit <= ConnCreditCeiling &&
		limits.StreamCredit > 0 &&
		limits.StreamCredit <= StreamCreditCeiling &&
		limits.StreamCredit <= limits.ConnCredit &&
		limits.MaxStreams > 0 &&
		limits.MaxStreams <= StreamTableCeiling
}

func (l *QUICStreamCreditLedger) ensureMaps() {
	if l.streams == nil {
		l.streams = make(map[uint32]StreamView)
	}
}

func streamStateError(state string) error {
	switch state {
	case StreamOpen:
		return nil
	case StreamClosed:
		return ErrStreamClosed
	case StreamReset:
		return ErrStreamReset
	default:
		return ErrStreamNotFound
	}
}

func (l *QUICStreamCreditLedger) terminate(streamID uint32, state string, code uint32) (StreamView, error) {
	stream, ok := l.streams[streamID]
	if !ok {
		return StreamView{}, ErrStreamNotFound
	}
	if err := streamStateError(stream.State); err != nil {
		return StreamView{}, err
	}

	l.connUsed -= stream.Reserved
	l.report.ReturnedConnCredit += uint64(stream.Reserved)
	l.report.ReturnedStreamCredit += uint64(stream.Credit)
	l.openStreams--

	stream.Credit = 0
	stream.State = state
	if state == StreamReset {
		stream.ResetCode = code
		l.resetStreams++
		l.report.Resets++
	} else {
		l.closedStreams++
		l.report.Closed++
	}
	l.streams[streamID] = stream
	return stream, nil
}

func (l *QUICStreamCreditLedger) connectionLocked() ConnectionView {
	return ConnectionView{
		Limit:         l.cfg.ConnCredit,
		Used:          l.connUsed,
		Available:     l.cfg.ConnCredit - l.connUsed,
		Generation:    l.generation,
		OpenStreams:   l.openStreams,
		Records:       len(l.streams),
		ClosedStreams: l.closedStreams,
		ResetStreams:  l.resetStreams,
	}
}

func (l *QUICStreamCreditLedger) statsLocked() LedgerStats {
	report := l.report
	report.Generation = l.generation
	report.Streams = l.openStreams
	report.Records = len(l.streams)
	report.ConnLimit = l.cfg.ConnCredit
	report.ConnUsed = l.connUsed
	report.ConnAvailable = l.cfg.ConnCredit - l.connUsed
	report.CreditDrift = 0
	return report
}
