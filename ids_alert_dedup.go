package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the alert dedup index.
var (
	ErrInvalidInput        = errors.New("invalid input")
	ErrAlertQuota          = errors.New("alert quota exhausted")
	ErrAlertMissing        = errors.New("alert not tracked")
	ErrAlreadyAcknowledged = errors.New("alert already acknowledged")
	ErrAlertClosed         = errors.New("alert closed before acknowledgement")
	ErrNotAcknowledged     = errors.New("alert not acknowledged")
	ErrAlreadyClosed       = errors.New("alert already closed")
	ErrBudget              = errors.New("payload byte budget exhausted")
	ErrCorruptSnapshot     = errors.New("malformed snapshot")
)

// Lifecycle states of one alert.
const (
	StatusOpen         = "open"
	StatusAcknowledged = "acknowledged"
	StatusClosed       = "closed"
)

const (
	statusOpen uint8 = iota + 1
	statusAcknowledged
	statusClosed
)

// Config bounds one alert dedup index instance.
type Config struct {
	MaxAlerts       int
	MaxPayloadBytes int
	ByteBudget      int
	BatchLimit      int
	WindowSize      int
}

// Stats counts the activity of one alert dedup index instance.
type Stats struct {
	Alerts       int
	Submitted    int
	Created      int
	Duplicates   int
	Acknowledged int
	Closed       int
	Rejected     int
	Batches      int
	Evicted      int
	Bytes        int
	Sensors      int
	Generation   uint64
}

// AlertInput is one alert reported by a sensor.
type AlertInput struct {
	Signature   string
	Source      string
	Destination string
	Sensor      string
	Severity    string
	Payload     []byte
}

// Receipt is the disposition of one submitted alert.
type Receipt struct {
	AlertID   string
	Duplicate bool
	Status    string
	Hits      int
	Alerts    int
	Bytes     int
}

// Alert is the externally visible shape of one tracked alert.
type Alert struct {
	ID          string
	Signature   string
	Source      string
	Destination string
	Sensor      string
	Severity    string
	Status      string
	Hits        int
	Bytes       int
}

// BatchResult summarises one batch submission.
type BatchResult struct {
	Submitted  int
	Created    int
	Duplicates int
	Rejected   int
	Alerts     int
	Receipts   []Receipt
}

// AckResult is the disposition of one acknowledgement.
type AckResult struct {
	AlertID      string
	Status       string
	Acknowledged bool
	Hits         int
}

// Closure is the disposition of one close request.
type Closure struct {
	AlertID string
	Status  string
	Closed  bool
	Hits    int
}

// Bucket is the visible aggregate of one sensor group.
type Bucket struct {
	Sensor       string
	Alerts       int
	Open         int
	Acknowledged int
	Closed       int
	Bytes        int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Alerts     int
	Sensors    int
	Bytes      int
}

// alertRecord is the private state of one tracked alert. The dedup window is
// an intrusive doubly linked list over these records, so window maintenance
// does not need a second allocation per alert.
type alertRecord struct {
	id          string
	signature   string
	source      string
	destination string
	sensor      string
	severity    string
	fingerprint string
	status      uint8
	hits        int
	bytes       int
	prev        *alertRecord
	next        *alertRecord
	indexed     bool
}

type sensorAggregate struct {
	alerts       int
	open         int
	acknowledged int
	closed       int
	bytes        int
}

// AlertDedup couples the alert table with the fingerprint dedup index and one
// shared payload byte budget. All externally visible operations take the same
// lock so table, index, quota, counters, buckets and watermark are updated as
// one atomic state.
type AlertDedup struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	alerts     map[string]*alertRecord
	dedup      map[string]*alertRecord
	dedupHead  *alertRecord
	dedupTail  *alertRecord
	dedupLen   int
	buckets    map[string]sensorAggregate
	severities map[string]int
	stats      Stats
	mark       Watermark
	marked     bool
}

// NewAlertDedup builds an empty index with the given bounds.
func NewAlertDedup(cfg Config) *AlertDedup {
	return &AlertDedup{
		cfg:        cfg,
		generation: 1,
		alerts:     make(map[string]*alertRecord),
		dedup:      make(map[string]*alertRecord),
		buckets:    make(map[string]sensorAggregate),
		severities: make(map[string]int),
		stats:      Stats{Generation: 1},
	}
}

// Config returns the bounds the instance was built with.
func (d *AlertDedup) Config() Config {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// Configure replaces the bounds after validating them.
func (d *AlertDedup) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg = cfg
	d.evictToWindowLimit()
	return nil
}

// Submit records one reported alert, folding a repeat inside the dedup window
// into the already tracked alert.
func (d *AlertDedup) Submit(input AlertInput) (Receipt, error) {
	fp, err := prepareInput(input)
	if err != nil {
		d.mu.Lock()
		d.stats.Rejected++
		d.mu.Unlock()
		return Receipt{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.submitLocked(input, fp)
}

// SubmitBatch records a run of reported alerts in one call.
func (d *AlertDedup) SubmitBatch(inputs []AlertInput) (BatchResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(inputs) > d.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	result := BatchResult{Receipts: make([]Receipt, 0, len(inputs))}
	for _, input := range inputs {
		fp, err := prepareInput(input)
		if err != nil {
			result.Rejected++
			d.stats.Rejected++
			continue
		}
		receipt, err := d.submitLocked(input, fp)
		if err != nil {
			result.Rejected++
			continue
		}
		result.Submitted++
		if receipt.Duplicate {
			result.Duplicates++
		} else {
			result.Created++
		}
		result.Receipts = append(result.Receipts, receipt)
	}
	result.Alerts = len(d.alerts)
	d.stats.Batches++
	return result, nil
}

// Acknowledge marks one open alert as acknowledged.
func (d *AlertDedup) Acknowledge(alertID string) (AckResult, error) {
	if alertID == "" {
		return AckResult{}, ErrInvalidInput
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.alerts[alertID]
	if !ok {
		return AckResult{}, ErrAlertMissing
	}
	switch rec.status {
	case statusOpen:
		rec.status = statusAcknowledged
		d.stats.Acknowledged++
		d.adjustBucketAck(rec.sensor)
		return AckResult{
			AlertID:      rec.id,
			Status:       StatusAcknowledged,
			Acknowledged: true,
			Hits:         rec.hits,
		}, nil
	case statusAcknowledged:
		return AckResult{}, ErrAlreadyAcknowledged
	default:
		return AckResult{}, ErrAlertClosed
	}
}

// Close marks one acknowledged alert as closed.
func (d *AlertDedup) Close(alertID string) (Closure, error) {
	if alertID == "" {
		return Closure{}, ErrInvalidInput
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.alerts[alertID]
	if !ok {
		return Closure{}, ErrAlertMissing
	}
	switch rec.status {
	case statusOpen:
		return Closure{}, ErrNotAcknowledged
	case statusAcknowledged:
		rec.status = statusClosed
		d.stats.Closed++
		d.adjustBucketClose(rec.sensor)
		return Closure{
			AlertID: rec.id,
			Status:  StatusClosed,
			Closed:  true,
			Hits:    rec.hits,
		}, nil
	default:
		return Closure{}, ErrAlreadyClosed
	}
}

// Alert reports one tracked alert by identifier.
func (d *AlertDedup) Alert(alertID string) (Alert, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.alerts[alertID]
	if !ok {
		return Alert{}, false
	}
	return visibleAlert(rec), true
}

// AlertIDs reports the tracked alert identifiers in lexical order.
func (d *AlertDedup) AlertIDs() []string {
	d.mu.Lock()
	ids := make([]string, 0, len(d.alerts))
	for id := range d.alerts {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	sort.Strings(ids)
	return ids
}

// Lookup reports the alert folded from one fingerprint.
func (d *AlertDedup) Lookup(signature, source, destination, sensor string) (Alert, bool) {
	fp := makeFingerprint(signature, source, destination, sensor)
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.dedup[fp]
	if !ok || !rec.indexed {
		return Alert{}, false
	}
	return visibleAlert(rec), true
}

// SensorBucket reports the aggregate of one sensor group.
func (d *AlertDedup) SensorBucket(sensor string) (Bucket, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	agg, ok := d.buckets[sensor]
	if !ok {
		return Bucket{}, false
	}
	return Bucket{
		Sensor:       sensor,
		Alerts:       agg.alerts,
		Open:         agg.open,
		Acknowledged: agg.acknowledged,
		Closed:       agg.closed,
		Bytes:        agg.bytes,
	}, true
}

// Sensors reports the sensor names present in the index in lexical order.
func (d *AlertDedup) Sensors() []string {
	d.mu.Lock()
	names := make([]string, 0, len(d.buckets))
	for name := range d.buckets {
		names = append(names, name)
	}
	d.mu.Unlock()
	sort.Strings(names)
	return names
}

// SeverityCount reports how many tracked alerts carry one severity.
func (d *AlertDedup) SeverityCount(severity string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.severities[severity]
}

// OpenCount reports how many tracked alerts are open.
func (d *AlertDedup) OpenCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.alerts) - d.stats.Acknowledged
}

// AcknowledgedCount reports how many tracked alerts are acknowledged.
func (d *AlertDedup) AcknowledgedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats.Acknowledged - d.stats.Closed
}

// ClosedCount reports how many tracked alerts are closed.
func (d *AlertDedup) ClosedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats.Closed
}

// Bytes reports the retained payload bytes of the instance.
func (d *AlertDedup) Bytes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats.Bytes
}

// Budget reports the current payload byte budget.
func (d *AlertDedup) Budget() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.ByteBudget
}

// SetBudget replaces the payload byte budget after validating it.
func (d *AlertDedup) SetBudget(bytes int) error {
	if bytes <= 0 {
		return ErrInvalidInput
	}
	d.mu.Lock()
	d.cfg.ByteBudget = bytes
	d.mu.Unlock()
	return nil
}

// Window reports the current dedup window size.
func (d *AlertDedup) Window() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.WindowSize
}

// SetWindow replaces the dedup window size after validating it.
func (d *AlertDedup) SetWindow(size int) error {
	if size <= 0 {
		return ErrInvalidInput
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg.WindowSize = size
	d.evictToWindowLimit()
	return nil
}

// Generation reports the current checkpoint generation.
func (d *AlertDedup) Generation() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generation
}

// Checkpoint advances the instance generation and returns the new marker.
func (d *AlertDedup) Checkpoint() (Watermark, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.generation++
	d.mark = Watermark{
		Generation: d.generation,
		Alerts:     len(d.alerts),
		Sensors:    len(d.buckets),
		Bytes:      d.stats.Bytes,
	}
	d.marked = true
	d.stats.Generation = d.generation
	return d.mark, nil
}

// Watermark reports the current checkpoint marker.
func (d *AlertDedup) Watermark() (Watermark, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mark, d.marked
}

// Stats reports the counters of the instance.
func (d *AlertDedup) Stats() Stats {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.stats
	out.Alerts = len(d.alerts)
	out.Sensors = len(d.buckets)
	out.Bytes = d.stats.Bytes
	out.Generation = d.generation
	return out
}

// Snapshot exports an opaque copy of the whole instance.
func (d *AlertDedup) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var payload snapshotWriter
	payload.uint64(uint64(d.cfg.MaxAlerts))
	payload.uint64(uint64(d.cfg.MaxPayloadBytes))
	payload.uint64(uint64(d.cfg.ByteBudget))
	payload.uint64(uint64(d.cfg.BatchLimit))
	payload.uint64(uint64(d.cfg.WindowSize))
	payload.uint64(d.generation)
	payload.uint64(d.seq)
	payload.uint64(uint64(len(d.alerts)))
	payload.uint64(uint64(d.stats.Submitted))
	payload.uint64(uint64(d.stats.Created))
	payload.uint64(uint64(d.stats.Duplicates))
	payload.uint64(uint64(d.stats.Acknowledged))
	payload.uint64(uint64(d.stats.Closed))
	payload.uint64(uint64(d.stats.Rejected))
	payload.uint64(uint64(d.stats.Batches))
	payload.uint64(uint64(d.stats.Evicted))
	payload.uint64(uint64(d.stats.Bytes))
	payload.uint64(uint64(len(d.buckets)))
	payload.uint64(d.generation)
	if d.marked {
		payload.byte(1)
	} else {
		payload.byte(0)
	}
	payload.uint64(d.mark.Generation)
	payload.uint64(uint64(d.mark.Alerts))
	payload.uint64(uint64(d.mark.Sensors))
	payload.uint64(uint64(d.mark.Bytes))

	payload.uint64(uint64(len(d.alerts)))
	for _, rec := range d.alerts {
		payload.string(rec.id)
		payload.string(rec.signature)
		payload.string(rec.source)
		payload.string(rec.destination)
		payload.string(rec.sensor)
		payload.string(rec.severity)
		payload.byte(rec.status)
		payload.uint64(uint64(rec.hits))
		payload.uint64(uint64(rec.bytes))
	}
	payload.uint64(uint64(d.dedupLen))
	for rec := d.dedupHead; rec != nil; rec = rec.next {
		payload.string(rec.id)
	}

	out := make([]byte, 0, snapshotHeaderSize+len(payload.data))
	out = append(out, snapshotMagic...)
	out = binary.LittleEndian.AppendUint32(out, snapshotVersion)
	out = binary.LittleEndian.AppendUint64(out, uint64(len(payload.data)))
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(payload.data))
	out = append(out, payload.data...)
	return out, nil
}

// Restore replaces the instance state with a snapshot.
func (d *AlertDedup) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.cfg = restored.cfg
	d.generation = restored.generation
	d.seq = restored.seq
	d.alerts = restored.alerts
	d.dedup = restored.dedup
	d.dedupHead = restored.dedupHead
	d.dedupTail = restored.dedupTail
	d.dedupLen = restored.dedupLen
	d.buckets = restored.buckets
	d.severities = restored.severities
	d.stats = restored.stats
	d.mark = restored.mark
	d.marked = restored.marked
	d.mu.Unlock()
	return nil
}

func validConfig(cfg Config) bool {
	return cfg.MaxAlerts > 0 &&
		cfg.MaxPayloadBytes > 0 &&
		cfg.ByteBudget > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.WindowSize > 0
}

func prepareInput(input AlertInput) (string, error) {
	if input.Signature == "" ||
		input.Source == "" ||
		input.Destination == "" ||
		input.Sensor == "" ||
		input.Severity == "" {
		return "", ErrInvalidInput
	}
	return makeFingerprint(input.Signature, input.Source, input.Destination, input.Sensor), nil
}

func makeFingerprint(signature, source, destination, sensor string) string {
	var b strings.Builder
	b.Grow(len(signature) + len(source) + len(destination) + len(sensor) + 16)
	writeFingerprintField(&b, signature)
	writeFingerprintField(&b, source)
	writeFingerprintField(&b, destination)
	writeFingerprintField(&b, sensor)
	return b.String()
}

func writeFingerprintField(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
}

func (d *AlertDedup) submitLocked(input AlertInput, fingerprint string) (Receipt, error) {
	if len(input.Payload) > d.cfg.MaxPayloadBytes {
		d.stats.Rejected++
		return Receipt{}, ErrInvalidInput
	}
	if rec := d.dedup[fingerprint]; rec != nil && rec.indexed {
		rec.hits++
		d.touchDedup(rec)
		d.stats.Submitted++
		d.stats.Duplicates++
		return d.receipt(rec, true), nil
	}
	if len(d.alerts) >= d.cfg.MaxAlerts {
		d.stats.Rejected++
		return Receipt{}, ErrAlertQuota
	}
	if d.stats.Bytes+len(input.Payload) > d.cfg.ByteBudget {
		d.stats.Rejected++
		return Receipt{}, ErrBudget
	}

	d.seq++
	rec := &alertRecord{
		id:          makeAlertID(d.seq),
		signature:   input.Signature,
		source:      input.Source,
		destination: input.Destination,
		sensor:      input.Sensor,
		severity:    input.Severity,
		fingerprint: fingerprint,
		status:      statusOpen,
		hits:        1,
		bytes:       len(input.Payload),
	}
	d.alerts[rec.id] = rec
	d.stats.Alerts++
	d.stats.Submitted++
	d.stats.Created++
	d.stats.Bytes += rec.bytes
	d.severities[rec.severity]++
	d.addToBucket(rec)
	d.indexDedup(rec)
	return d.receipt(rec, false), nil
}

func (d *AlertDedup) receipt(rec *alertRecord, duplicate bool) Receipt {
	return Receipt{
		AlertID:   rec.id,
		Duplicate: duplicate,
		Status:    statusName(rec.status),
		Hits:      rec.hits,
		Alerts:    len(d.alerts),
		Bytes:     rec.bytes,
	}
}

func makeAlertID(seq uint64) string {
	var buf [32]byte
	copy(buf[:4], "alt-")
	return string(strconv.AppendUint(buf[:4], seq, 10))
}

func statusName(status uint8) string {
	switch status {
	case statusAcknowledged:
		return StatusAcknowledged
	case statusClosed:
		return StatusClosed
	default:
		return StatusOpen
	}
}

func visibleAlert(rec *alertRecord) Alert {
	return Alert{
		ID:          rec.id,
		Signature:   rec.signature,
		Source:      rec.source,
		Destination: rec.destination,
		Sensor:      rec.sensor,
		Severity:    rec.severity,
		Status:      statusName(rec.status),
		Hits:        rec.hits,
		Bytes:       rec.bytes,
	}
}

func (d *AlertDedup) addToBucket(rec *alertRecord) {
	agg := d.buckets[rec.sensor]
	if agg.alerts == 0 {
		d.stats.Sensors++
	}
	agg.alerts++
	agg.open++
	agg.bytes += rec.bytes
	d.buckets[rec.sensor] = agg
}

func (d *AlertDedup) adjustBucketAck(sensor string) {
	agg := d.buckets[sensor]
	agg.open--
	agg.acknowledged++
	d.buckets[sensor] = agg
}

func (d *AlertDedup) adjustBucketClose(sensor string) {
	agg := d.buckets[sensor]
	agg.acknowledged--
	agg.closed++
	d.buckets[sensor] = agg
}

func (d *AlertDedup) indexDedup(rec *alertRecord) {
	d.dedup[rec.fingerprint] = rec
	rec.indexed = true
	rec.prev = d.dedupTail
	rec.next = nil
	if d.dedupTail != nil {
		d.dedupTail.next = rec
	} else {
		d.dedupHead = rec
	}
	d.dedupTail = rec
	d.dedupLen++
	d.evictToWindowLimit()
}

func (d *AlertDedup) touchDedup(rec *alertRecord) {
	if rec == d.dedupTail || !rec.indexed {
		return
	}
	d.unlinkDedup(rec)
	rec.prev = d.dedupTail
	rec.next = nil
	if d.dedupTail != nil {
		d.dedupTail.next = rec
	} else {
		d.dedupHead = rec
	}
	d.dedupTail = rec
}

func (d *AlertDedup) unlinkDedup(rec *alertRecord) {
	if rec.prev != nil {
		rec.prev.next = rec.next
	} else if d.dedupHead == rec {
		d.dedupHead = rec.next
	}
	if rec.next != nil {
		rec.next.prev = rec.prev
	} else if d.dedupTail == rec {
		d.dedupTail = rec.prev
	}
	rec.prev = nil
	rec.next = nil
}

func (d *AlertDedup) evictToWindowLimit() {
	for d.dedupLen > d.cfg.WindowSize && d.dedupHead != nil {
		rec := d.dedupHead
		d.unlinkDedup(rec)
		delete(d.dedup, rec.fingerprint)
		rec.fingerprint = ""
		rec.indexed = false
		d.dedupLen--
		d.stats.Evicted++
	}
}

const snapshotMagic = "ALRTDED1"

const (
	snapshotVersion    uint32 = 1
	snapshotHeaderSize        = len(snapshotMagic) + 4 + 8 + 4
)

type snapshotWriter struct {
	data []byte
}

func (w *snapshotWriter) uint64(value uint64) {
	w.data = binary.LittleEndian.AppendUint64(w.data, value)
}

func (w *snapshotWriter) byte(value byte) {
	w.data = append(w.data, value)
}

func (w *snapshotWriter) string(value string) {
	w.uint64(uint64(len(value)))
	w.data = append(w.data, value...)
}

type snapshotReader struct {
	data []byte
	off  int
	err  error
}

func (r *snapshotReader) uint64() uint64 {
	if r.err != nil || len(r.data)-r.off < 8 {
		r.err = ErrCorruptSnapshot
		return 0
	}
	value := binary.LittleEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value
}

func (r *snapshotReader) byte() byte {
	if r.err != nil || len(r.data)-r.off < 1 {
		r.err = ErrCorruptSnapshot
		return 0
	}
	value := r.data[r.off]
	r.off++
	return value
}

func (r *snapshotReader) string() string {
	n := r.uint64()
	if r.err != nil {
		return ""
	}
	remaining := uint64(len(r.data) - r.off)
	if n > remaining || n > uint64(maxInt()) {
		r.err = ErrCorruptSnapshot
		return ""
	}
	value := string(r.data[r.off : r.off+int(n)])
	r.off += int(n)
	return value
}

func (r *snapshotReader) remaining() int {
	return len(r.data) - r.off
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

type restoredState struct {
	cfg        Config
	generation uint64
	seq        uint64
	alerts     map[string]*alertRecord
	dedup      map[string]*alertRecord
	dedupHead  *alertRecord
	dedupTail  *alertRecord
	dedupLen   int
	buckets    map[string]sensorAggregate
	severities map[string]int
	stats      Stats
	mark       Watermark
	marked     bool
}

func decodeSnapshot(data []byte) (*restoredState, error) {
	if len(data) < snapshotHeaderSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrCorruptSnapshot
	}
	off := len(snapshotMagic)
	version := binary.LittleEndian.Uint32(data[off : off+4])
	off += 4
	if version != snapshotVersion {
		return nil, ErrCorruptSnapshot
	}
	payloadLen := binary.LittleEndian.Uint64(data[off : off+8])
	off += 8
	checksum := binary.LittleEndian.Uint32(data[off : off+4])
	off += 4
	if payloadLen > uint64(len(data)-off) || off+int(payloadLen) != len(data) {
		return nil, ErrCorruptSnapshot
	}
	payload := data[off : off+int(payloadLen)]
	if crc32.ChecksumIEEE(payload) != checksum {
		return nil, ErrCorruptSnapshot
	}

	r := snapshotReader{data: payload}
	readInt := func() int {
		value := r.uint64()
		if r.err != nil || value > uint64(maxInt()) {
			r.err = ErrCorruptSnapshot
			return 0
		}
		return int(value)
	}

	cfg := Config{
		MaxAlerts:       readInt(),
		MaxPayloadBytes: readInt(),
		ByteBudget:      readInt(),
		BatchLimit:      readInt(),
		WindowSize:      readInt(),
	}
	if r.err != nil || !validConfig(cfg) {
		return nil, ErrCorruptSnapshot
	}
	generation := r.uint64()
	seq := r.uint64()
	if r.err != nil || generation == 0 {
		return nil, ErrCorruptSnapshot
	}
	stats := Stats{
		Alerts:       readInt(),
		Submitted:    readInt(),
		Created:      readInt(),
		Duplicates:   readInt(),
		Acknowledged: readInt(),
		Closed:       readInt(),
		Rejected:     readInt(),
		Batches:      readInt(),
		Evicted:      readInt(),
		Bytes:        readInt(),
		Sensors:      readInt(),
		Generation:   r.uint64(),
	}
	if r.err != nil {
		return nil, ErrCorruptSnapshot
	}
	markedByte := r.byte()
	if r.err != nil || markedByte > 1 {
		return nil, ErrCorruptSnapshot
	}
	mark := Watermark{
		Generation: r.uint64(),
		Alerts:     readInt(),
		Sensors:    readInt(),
		Bytes:      readInt(),
	}
	if r.err != nil {
		return nil, ErrCorruptSnapshot
	}

	alertCount := r.uint64()
	if r.err != nil || alertCount > uint64(r.remaining()/65) {
		return nil, ErrCorruptSnapshot
	}
	alerts := make(map[string]*alertRecord, int(alertCount))
	derivedAcknowledged := 0
	derivedClosed := 0
	derivedBytes := 0
	buckets := make(map[string]sensorAggregate)
	severities := make(map[string]int)
	for i := uint64(0); i < alertCount; i++ {
		id := r.string()
		signature := r.string()
		source := r.string()
		destination := r.string()
		sensor := r.string()
		severity := r.string()
		status := r.byte()
		hits := readInt()
		bytes := readInt()
		if r.err != nil || id == "" || signature == "" || source == "" || destination == "" ||
			sensor == "" || severity == "" || status < statusOpen || status > statusClosed ||
			hits < 1 || bytes < 0 {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := alerts[id]; exists {
			return nil, ErrCorruptSnapshot
		}
		rec := &alertRecord{
			id:          id,
			signature:   signature,
			source:      source,
			destination: destination,
			sensor:      sensor,
			severity:    severity,
			status:      status,
			hits:        hits,
			bytes:       bytes,
		}
		alerts[id] = rec
		derivedBytes += bytes
		switch status {
		case statusAcknowledged:
			derivedAcknowledged++
		case statusClosed:
			derivedAcknowledged++
			derivedClosed++
		}
		agg := buckets[sensor]
		agg.alerts++
		agg.bytes += bytes
		switch status {
		case statusOpen:
			agg.open++
		case statusAcknowledged:
			agg.acknowledged++
		case statusClosed:
			agg.closed++
		}
		buckets[sensor] = agg
		severities[severity]++
	}
	if r.err != nil {
		return nil, ErrCorruptSnapshot
	}

	dedupCount := r.uint64()
	if r.err != nil || dedupCount > uint64(cfg.WindowSize) ||
		dedupCount > uint64(alertCount) || dedupCount > uint64(r.remaining()/8) {
		return nil, ErrCorruptSnapshot
	}
	dedup := make(map[string]*alertRecord, int(dedupCount))
	var dedupHead, dedupTail *alertRecord
	for i := uint64(0); i < dedupCount; i++ {
		id := r.string()
		if r.err != nil {
			return nil, ErrCorruptSnapshot
		}
		rec := alerts[id]
		if rec == nil || rec.indexed {
			return nil, ErrCorruptSnapshot
		}
		rec.fingerprint = makeFingerprint(rec.signature, rec.source, rec.destination, rec.sensor)
		if _, exists := dedup[rec.fingerprint]; exists {
			return nil, ErrCorruptSnapshot
		}
		rec.indexed = true
		rec.prev = dedupTail
		rec.next = nil
		if dedupTail != nil {
			dedupTail.next = rec
		} else {
			dedupHead = rec
		}
		dedupTail = rec
		dedup[rec.fingerprint] = rec
	}
	if r.err != nil || r.remaining() != 0 {
		return nil, ErrCorruptSnapshot
	}

	if stats.Alerts != len(alerts) ||
		stats.Created != len(alerts) ||
		stats.Submitted != stats.Created+stats.Duplicates ||
		stats.Bytes != derivedBytes ||
		stats.Acknowledged != derivedAcknowledged ||
		stats.Closed != derivedClosed ||
		stats.Sensors != len(buckets) ||
		stats.Generation != generation {
		return nil, ErrCorruptSnapshot
	}
	if markedByte == 1 {
		if mark.Generation != generation || mark.Alerts < 0 || mark.Alerts > stats.Alerts ||
			mark.Sensors < 0 || mark.Sensors > stats.Sensors ||
			mark.Bytes < 0 || mark.Bytes > stats.Bytes {
			return nil, ErrCorruptSnapshot
		}
	}
	return &restoredState{
		cfg:        cfg,
		generation: generation,
		seq:        seq,
		alerts:     alerts,
		dedup:      dedup,
		dedupHead:  dedupHead,
		dedupTail:  dedupTail,
		dedupLen:   int(dedupCount),
		buckets:    buckets,
		severities: severities,
		stats:      stats,
		mark:       mark,
		marked:     markedByte == 1,
	}, nil
}
