package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the container policy gate.
var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrImageExists      = errors.New("image already indexed")
	ErrImageQuota       = errors.New("image quota exhausted")
	ErrImageUnknown     = errors.New("image not indexed")
	ErrPolicyExists     = errors.New("policy already defined")
	ErrPolicyConflict   = errors.New("namespace already has a policy")
	ErrPolicyQuota      = errors.New("policy quota exhausted")
	ErrPolicyUnknown    = errors.New("policy not defined")
	ErrPolicyInUse      = errors.New("policy still governs admissions")
	ErrDenied           = errors.New("admission denied by policy")
	ErrAdmissionExists  = errors.New("image already admitted in namespace")
	ErrAdmissionLimit   = errors.New("active admission limit reached")
	ErrBudget           = errors.New("admission byte budget exhausted")
	ErrAdmissionMissing = errors.New("admission not tracked")
	ErrAlreadyReleased  = errors.New("admission already released")
	ErrCorruptSnapshot  = errors.New("malformed snapshot")
)

// Lifecycle states of one admission.
const (
	StatusActive   = "active"
	StatusReleased = "released"
)

// Severity ranks understood by policies.
const (
	SeverityLow      = "low"
	SeverityMedium   = "medium"
	SeverityHigh     = "high"
	SeverityCritical = "critical"
)

// Config bounds one container policy gate instance.
type Config struct {
	MaxImages     int
	MaxPolicies   int
	MaxActive     int
	MaxReplicas   int
	MaxImageBytes int
	BatchLimit    int
	ByteBudget    int
}

// Stats counts the activity of one container policy gate instance.
type Stats struct {
	Images     int
	Policies   int
	Admitted   int
	Denied     int
	Released   int
	Rejected   int
	Batches    int
	Active     int
	Bytes      int
	Generation uint64
}

// ImageInput describes one image presented to the registry index.
type ImageInput struct {
	Digest     string
	Registry   string
	Repository string
	Severity   string
	SizeBytes  int
	Signed     bool
}

// Image is the externally visible shape of one indexed image.
type Image struct {
	Digest     string
	Registry   string
	Repository string
	Severity   string
	SizeBytes  int
	Signed     bool
	Admitted   bool
}

// ImageReceipt is the disposition of one image registration.
type ImageReceipt struct {
	Digest  string
	Indexed bool
	Images  int
	Bytes   int
}

// PolicyInput describes one namespace policy.
type PolicyInput struct {
	ID                string
	Namespace         string
	MaxSeverity       string
	AllowedRegistries []string
	RequireSignature  bool
}

// Policy is the externally visible shape of one policy.
type Policy struct {
	ID                string
	Namespace         string
	MaxSeverity       string
	AllowedRegistries []string
	RequireSignature  bool
}

// AdmissionRequest asks the gate to admit one image into a namespace.
type AdmissionRequest struct {
	Namespace string
	Digest    string
	Replicas  int
}

// Decision is the disposition of one admission request.
type Decision struct {
	AdmissionID string
	Namespace   string
	Digest      string
	Allowed     bool
	Released    bool
	PolicyID    string
	Replicas    int
	Active      int
	Bytes       int
}

// BatchResult summarises one batch of admission requests.
type BatchResult struct {
	Submitted int
	Admitted  int
	Denied    int
	Rejected  int
	Active    int
	Decisions []Decision
}

// ReleaseResult is the disposition of one release request.
type ReleaseResult struct {
	AdmissionID string
	Released    bool
	Active      int
	Bytes       int
}

// Usage reports the admission counters of one namespace.
type Usage struct {
	Namespace string
	Active    int
	Admitted  int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Images     int
	Policies   int
	Active     int
	Bytes      int
}

// imageRecord is the private state of one indexed image.
type imageRecord struct {
	digest     string
	registry   string
	repository string
	severity   string
	sizeBytes  int
	signed     bool
}

// policyRecord is the private state of one namespace policy.
type policyRecord struct {
	id               string
	namespace        string
	maxSeverity      string
	allowed          map[string]struct{}
	requireSignature bool
}

// admissionRecord is the private state of one admission.
type admissionRecord struct {
	id        string
	namespace string
	digest    string
	policyID  string
	replicas  int
	sizeBytes int
	released  bool
	seq       uint64
}

// ContainerPolicyGate couples the namespace policy table with the image
// registry index and one shared admission budget.
type ContainerPolicyGate struct {
	mu                sync.Mutex
	cfg               Config
	generation        uint64
	seq               uint64
	images            map[string]*imageRecord
	policies          map[string]*policyRecord
	policyByNS        map[string]string
	admissions        map[string]*admissionRecord
	active            map[string]string
	registryDigests   map[string][]string
	namespaceActive   map[string]int
	namespaceAdmitted map[string]int
	imageActive       map[string]int
	usedBytes         int
	stats             Stats
	mark              Watermark
	marked            bool
}

// NewContainerPolicyGate builds an empty gate with the given bounds.
func NewContainerPolicyGate(cfg Config) *ContainerPolicyGate {
	g := &ContainerPolicyGate{
		cfg:               cfg,
		generation:        1,
		images:            make(map[string]*imageRecord),
		policies:          make(map[string]*policyRecord),
		policyByNS:        make(map[string]string),
		admissions:        make(map[string]*admissionRecord),
		active:            make(map[string]string),
		registryDigests:   make(map[string][]string),
		namespaceActive:   make(map[string]int),
		namespaceAdmitted: make(map[string]int),
		imageActive:       make(map[string]int),
	}
	g.refreshStatsLocked()
	return g
}

func validConfig(cfg Config) bool {
	return cfg.MaxImages > 0 &&
		cfg.MaxPolicies > 0 &&
		cfg.MaxActive > 0 &&
		cfg.MaxReplicas > 0 &&
		cfg.MaxImageBytes > 0 &&
		cfg.BatchLimit > 0 &&
		cfg.ByteBudget > 0
}

func activeKey(namespace, digest string) string {
	return namespace + "\x00" + digest
}

var severityRanks = map[string]int{
	SeverityLow:      1,
	SeverityMedium:   2,
	SeverityHigh:     3,
	SeverityCritical: 4,
}

func severityAllowed(imageSeverity, maxSeverity string) bool {
	return severityRanks[imageSeverity] <= severityRanks[maxSeverity]
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (g *ContainerPolicyGate) refreshStatsLocked() {
	g.stats.Images = len(g.images)
	g.stats.Policies = len(g.policies)
	g.stats.Active = len(g.active)
	g.stats.Bytes = g.usedBytes
	g.stats.Generation = g.generation
}

// Config returns the bounds the instance was built with.
func (g *ContainerPolicyGate) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Configure replaces the bounds after validating them.
func (g *ContainerPolicyGate) Configure(cfg Config) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validConfig(cfg) {
		return ErrInvalidInput
	}
	g.cfg = cfg
	g.refreshStatsLocked()
	return nil
}

// RegisterImage adds one image to the registry index.
func (g *ContainerPolicyGate) RegisterImage(input ImageInput) (ImageReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if input.Digest == "" || input.Registry == "" || input.Repository == "" ||
		input.Severity == "" || input.SizeBytes <= 0 || input.SizeBytes > g.cfg.MaxImageBytes {
		return ImageReceipt{}, ErrInvalidInput
	}
	if _, exists := g.images[input.Digest]; exists {
		return ImageReceipt{}, ErrImageExists
	}
	if len(g.images) >= g.cfg.MaxImages {
		return ImageReceipt{}, ErrImageQuota
	}

	record := &imageRecord{
		digest:     input.Digest,
		registry:   input.Registry,
		repository: input.Repository,
		severity:   input.Severity,
		sizeBytes:  input.SizeBytes,
		signed:     input.Signed,
	}
	g.images[input.Digest] = record
	g.registryDigests[input.Registry] = append(g.registryDigests[input.Registry], input.Digest)
	g.refreshStatsLocked()

	return ImageReceipt{
		Digest:  input.Digest,
		Indexed: true,
		Images:  len(g.images),
		Bytes:   g.usedBytes,
	}, nil
}

// Image reports one indexed image by digest.
func (g *ContainerPolicyGate) Image(digest string) (Image, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.images[digest]
	if !ok {
		return Image{}, false
	}
	return Image{
		Digest:     record.digest,
		Registry:   record.registry,
		Repository: record.repository,
		Severity:   record.severity,
		SizeBytes:  record.sizeBytes,
		Signed:     record.signed,
		Admitted:   g.imageActive[record.digest] > 0,
	}, true
}

// ImageDigests reports the indexed digests in lexical order.
func (g *ContainerPolicyGate) ImageDigests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return sortedKeys(g.images)
}

// ImagesByRegistry reports the indexed digests of one registry in lexical
// order.
func (g *ContainerPolicyGate) ImagesByRegistry(registry string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	digests := append([]string(nil), g.registryDigests[registry]...)
	sort.Strings(digests)
	return digests
}

// AddPolicy installs one namespace policy.
func (g *ContainerPolicyGate) AddPolicy(input PolicyInput) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if input.ID == "" || input.Namespace == "" || input.MaxSeverity == "" ||
		len(input.AllowedRegistries) == 0 {
		return ErrInvalidInput
	}
	if _, exists := g.policies[input.ID]; exists {
		return ErrPolicyExists
	}
	if _, exists := g.policyByNS[input.Namespace]; exists {
		return ErrPolicyConflict
	}
	if len(g.policies) >= g.cfg.MaxPolicies {
		return ErrPolicyQuota
	}

	allowed := make(map[string]struct{}, len(input.AllowedRegistries))
	for _, registry := range input.AllowedRegistries {
		allowed[registry] = struct{}{}
	}
	policy := &policyRecord{
		id:               input.ID,
		namespace:        input.Namespace,
		maxSeverity:      input.MaxSeverity,
		allowed:          allowed,
		requireSignature: input.RequireSignature,
	}
	g.policies[input.ID] = policy
	g.policyByNS[input.Namespace] = input.ID
	g.refreshStatsLocked()
	return nil
}

// RemovePolicy retires one policy that governs no active admission.
func (g *ContainerPolicyGate) RemovePolicy(policyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	policy, ok := g.policies[policyID]
	if !ok {
		return ErrPolicyUnknown
	}
	for _, admissionID := range g.active {
		record := g.admissions[admissionID]
		if record != nil && record.policyID == policyID {
			return ErrPolicyInUse
		}
	}

	delete(g.policies, policyID)
	delete(g.policyByNS, policy.namespace)
	g.refreshStatsLocked()
	return nil
}

// Policy reports one policy by identifier.
func (g *ContainerPolicyGate) Policy(policyID string) (Policy, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.policies[policyID]
	if !ok {
		return Policy{}, false
	}
	registries := make([]string, 0, len(record.allowed))
	for registry := range record.allowed {
		registries = append(registries, registry)
	}
	sort.Strings(registries)
	return Policy{
		ID:                record.id,
		Namespace:         record.namespace,
		MaxSeverity:       record.maxSeverity,
		AllowedRegistries: registries,
		RequireSignature:  record.requireSignature,
	}, true
}

// PolicyIDs reports the installed policy identifiers in lexical order.
func (g *ContainerPolicyGate) PolicyIDs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return sortedKeys(g.policies)
}

func (g *ContainerPolicyGate) failedDecisionLocked(request AdmissionRequest) Decision {
	return Decision{
		Namespace: request.Namespace,
		Digest:    request.Digest,
		Replicas:  request.Replicas,
		Active:    len(g.active),
		Bytes:     g.usedBytes,
	}
}

func (g *ContainerPolicyGate) decisionFromRecordLocked(record *admissionRecord) Decision {
	return Decision{
		AdmissionID: record.id,
		Namespace:   record.namespace,
		Digest:      record.digest,
		Allowed:     true,
		Released:    record.released,
		PolicyID:    record.policyID,
		Replicas:    record.replicas,
		Active:      len(g.active),
		Bytes:       g.usedBytes,
	}
}

// admitLocked performs one complete check-and-commit under the gate lock.
func (g *ContainerPolicyGate) admitLocked(request AdmissionRequest) (Decision, error) {
	if request.Namespace == "" || request.Digest == "" ||
		request.Replicas < 1 || request.Replicas > g.cfg.MaxReplicas {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrInvalidInput
	}

	image, ok := g.images[request.Digest]
	if !ok {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrImageUnknown
	}

	policyID, ok := g.policyByNS[request.Namespace]
	if !ok {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrPolicyUnknown
	}
	policy := g.policies[policyID]
	if policy == nil {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrPolicyUnknown
	}

	if _, registryAllowed := policy.allowed[image.registry]; !registryAllowed ||
		(policy.requireSignature && !image.signed) ||
		!severityAllowed(image.severity, policy.maxSeverity) {
		decision := g.failedDecisionLocked(request)
		decision.PolicyID = policyID
		g.stats.Denied++
		return decision, ErrDenied
	}

	key := activeKey(request.Namespace, request.Digest)
	if existingID, exists := g.active[key]; exists {
		g.stats.Rejected++
		decision := g.failedDecisionLocked(request)
		if existing := g.admissions[existingID]; existing != nil {
			decision.PolicyID = existing.policyID
		}
		return decision, ErrAdmissionExists
	}

	if len(g.active) >= g.cfg.MaxActive {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrAdmissionLimit
	}

	cost := image.sizeBytes
	if g.usedBytes+cost > g.cfg.ByteBudget {
		g.stats.Rejected++
		return g.failedDecisionLocked(request), ErrBudget
	}

	g.seq++
	admissionID := "adm-" + strconv.FormatUint(g.seq, 10)
	record := &admissionRecord{
		id:        admissionID,
		namespace: request.Namespace,
		digest:    request.Digest,
		policyID:  policyID,
		replicas:  request.Replicas,
		sizeBytes: cost,
		seq:       g.seq,
	}
	g.admissions[admissionID] = record
	g.active[key] = admissionID
	g.namespaceActive[request.Namespace]++
	g.namespaceAdmitted[request.Namespace]++
	g.imageActive[request.Digest]++
	g.usedBytes += cost
	g.stats.Admitted++
	g.refreshStatsLocked()

	return Decision{
		AdmissionID: admissionID,
		Namespace:   request.Namespace,
		Digest:      request.Digest,
		Allowed:     true,
		PolicyID:    policyID,
		Replicas:    request.Replicas,
		Active:      len(g.active),
		Bytes:       g.usedBytes,
	}, nil
}

// Admit evaluates one image against the policy of a namespace and places it
// under the shared admission budget.
func (g *ContainerPolicyGate) Admit(request AdmissionRequest) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.admitLocked(request)
}

// AdmitBatch evaluates a run of admission requests in one call.
func (g *ContainerPolicyGate) AdmitBatch(requests []AdmissionRequest) (BatchResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(requests) > g.cfg.BatchLimit {
		return BatchResult{}, ErrInvalidInput
	}

	result := BatchResult{
		Submitted: len(requests),
		Decisions: make([]Decision, 0, len(requests)),
	}
	for _, request := range requests {
		decision, err := g.admitLocked(request)
		result.Decisions = append(result.Decisions, decision)
		if err == nil {
			result.Admitted++
			continue
		}
		if errors.Is(err, ErrDenied) {
			result.Denied++
		} else {
			result.Rejected++
		}
	}

	result.Active = len(g.active)
	g.stats.Batches++
	g.refreshStatsLocked()
	return result, nil
}

// Release returns one admission and its bytes to the shared budget.
func (g *ContainerPolicyGate) Release(admissionID string) (ReleaseResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.admissions[admissionID]
	if !ok {
		return ReleaseResult{}, ErrAdmissionMissing
	}
	if record.released {
		return ReleaseResult{
			AdmissionID: admissionID,
			Released:    false,
			Active:      len(g.active),
			Bytes:       g.usedBytes,
		}, ErrAlreadyReleased
	}

	record.released = true
	delete(g.active, activeKey(record.namespace, record.digest))

	g.namespaceActive[record.namespace]--
	if g.namespaceActive[record.namespace] <= 0 {
		delete(g.namespaceActive, record.namespace)
	}
	g.imageActive[record.digest]--
	if g.imageActive[record.digest] <= 0 {
		delete(g.imageActive, record.digest)
	}
	g.usedBytes -= record.sizeBytes
	g.stats.Released++
	g.refreshStatsLocked()

	return ReleaseResult{
		AdmissionID: admissionID,
		Released:    true,
		Active:      len(g.active),
		Bytes:       g.usedBytes,
	}, nil
}

// Decision reports one admission by identifier.
func (g *ContainerPolicyGate) Decision(admissionID string) (Decision, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.admissions[admissionID]
	if !ok {
		return Decision{}, false
	}
	return g.decisionFromRecordLocked(record), true
}

// AdmissionIDs reports the admission identifiers in lexical order.
func (g *ContainerPolicyGate) AdmissionIDs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return sortedKeys(g.admissions)
}

// NamespaceUsage reports the admission counters of one namespace.
func (g *ContainerPolicyGate) NamespaceUsage(namespace string) (Usage, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	_, hasPolicy := g.policyByNS[namespace]
	admitted := g.namespaceAdmitted[namespace]
	active := g.namespaceActive[namespace]
	if !hasPolicy && admitted == 0 && active == 0 {
		return Usage{}, false
	}
	return Usage{
		Namespace: namespace,
		Active:    active,
		Admitted:  admitted,
	}, true
}

// AdmissionLimit reports the current active admission limit.
func (g *ContainerPolicyGate) AdmissionLimit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.MaxActive
}

// SetAdmissionLimit replaces the active admission limit after validating it.
func (g *ContainerPolicyGate) SetAdmissionLimit(limit int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if limit <= 0 {
		return ErrInvalidInput
	}
	g.cfg.MaxActive = limit
	return nil
}

// ActiveCount reports how many admissions are currently active.
func (g *ContainerPolicyGate) ActiveCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.active)
}

// IndexedCount reports how many images are indexed.
func (g *ContainerPolicyGate) IndexedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.images)
}

// Bytes reports the bytes held by active admissions.
func (g *ContainerPolicyGate) Bytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.usedBytes
}

// Budget reports the current admission byte budget.
func (g *ContainerPolicyGate) Budget() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.ByteBudget
}

// SetBudget replaces the admission byte budget after validating it.
func (g *ContainerPolicyGate) SetBudget(bytes int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if bytes <= 0 {
		return ErrInvalidInput
	}
	g.cfg.ByteBudget = bytes
	return nil
}

// Generation reports the current checkpoint generation.
func (g *ContainerPolicyGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Checkpoint advances the instance generation and returns the new marker.
func (g *ContainerPolicyGate) Checkpoint() (Watermark, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.generation++
	g.mark = Watermark{
		Generation: g.generation,
		Images:     len(g.images),
		Policies:   len(g.policies),
		Active:     len(g.active),
		Bytes:      g.usedBytes,
	}
	g.marked = true
	g.refreshStatsLocked()
	return g.mark, nil
}

// Watermark reports the current checkpoint marker.
func (g *ContainerPolicyGate) Watermark() (Watermark, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mark, g.marked
}

// Stats reports the counters of the instance.
func (g *ContainerPolicyGate) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

const snapshotMagic = "CPGATE1!"
const snapshotVersion uint64 = 1

type snapshotWriter struct {
	buffer *bytes.Buffer
}

func (w *snapshotWriter) writeUvarint(value uint64) {
	var encoded [binary.MaxVarintLen64]byte
	size := binary.PutUvarint(encoded[:], value)
	w.buffer.Write(encoded[:size])
}

func (w *snapshotWriter) writeInt(value int) {
	w.writeUvarint(uint64(value))
}

func (w *snapshotWriter) writeUint64(value uint64) {
	w.writeUvarint(value)
}

func (w *snapshotWriter) writeString(value string) {
	w.writeUvarint(uint64(len(value)))
	w.buffer.WriteString(value)
}

func (w *snapshotWriter) writeBool(value bool) {
	if value {
		w.buffer.WriteByte(1)
	} else {
		w.buffer.WriteByte(0)
	}
}

type snapshotReader struct {
	data []byte
	pos  int
}

func (r *snapshotReader) readUvarint() (uint64, error) {
	if r.pos >= len(r.data) {
		return 0, ErrCorruptSnapshot
	}
	value, size := binary.Uvarint(r.data[r.pos:])
	if size <= 0 {
		return 0, ErrCorruptSnapshot
	}
	r.pos += size
	return value, nil
}

func (r *snapshotReader) readInt() (int, error) {
	value, err := r.readUvarint()
	if err != nil {
		return 0, err
	}
	return int(value), nil
}

func (r *snapshotReader) readUint64() (uint64, error) {
	return r.readUvarint()
}

func (r *snapshotReader) readString() (string, error) {
	length, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.data)-r.pos) {
		return "", ErrCorruptSnapshot
	}
	value := string(r.data[r.pos : r.pos+int(length)])
	r.pos += int(length)
	return value, nil
}

func (r *snapshotReader) readBool() (bool, error) {
	if r.pos >= len(r.data) {
		return false, ErrCorruptSnapshot
	}
	value := r.data[r.pos]
	r.pos++
	if value != 0 && value != 1 {
		return false, ErrCorruptSnapshot
	}
	return value == 1, nil
}

// Snapshot exports an opaque, checksummed copy of the whole instance.
func (g *ContainerPolicyGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := &bytes.Buffer{}
	writer := &snapshotWriter{buffer: payload}
	payload.WriteString(snapshotMagic)
	writer.writeUint64(snapshotVersion)
	writer.writeUint64(g.generation)
	writer.writeUint64(g.seq)

	writer.writeInt(g.cfg.MaxImages)
	writer.writeInt(g.cfg.MaxPolicies)
	writer.writeInt(g.cfg.MaxActive)
	writer.writeInt(g.cfg.MaxReplicas)
	writer.writeInt(g.cfg.MaxImageBytes)
	writer.writeInt(g.cfg.BatchLimit)
	writer.writeInt(g.cfg.ByteBudget)
	writer.writeInt(g.usedBytes)

	writer.writeInt(g.stats.Admitted)
	writer.writeInt(g.stats.Denied)
	writer.writeInt(g.stats.Released)
	writer.writeInt(g.stats.Rejected)
	writer.writeInt(g.stats.Batches)

	writer.writeBool(g.marked)
	if g.marked {
		writer.writeUint64(g.mark.Generation)
		writer.writeInt(g.mark.Images)
		writer.writeInt(g.mark.Policies)
		writer.writeInt(g.mark.Active)
		writer.writeInt(g.mark.Bytes)
	}

	imageDigests := sortedKeys(g.images)
	writer.writeUint64(uint64(len(imageDigests)))
	for _, digest := range imageDigests {
		image := g.images[digest]
		writer.writeString(image.digest)
		writer.writeString(image.registry)
		writer.writeString(image.repository)
		writer.writeString(image.severity)
		writer.writeInt(image.sizeBytes)
		writer.writeBool(image.signed)
	}

	policyIDs := sortedKeys(g.policies)
	writer.writeUint64(uint64(len(policyIDs)))
	for _, policyID := range policyIDs {
		policy := g.policies[policyID]
		writer.writeString(policy.id)
		writer.writeString(policy.namespace)
		writer.writeString(policy.maxSeverity)
		writer.writeBool(policy.requireSignature)
		registries := sortedKeys(policy.allowed)
		writer.writeUint64(uint64(len(registries)))
		for _, registry := range registries {
			writer.writeString(registry)
		}
	}

	admissions := make([]*admissionRecord, 0, len(g.admissions))
	for _, admission := range g.admissions {
		admissions = append(admissions, admission)
	}
	sort.Slice(admissions, func(i, j int) bool {
		return admissions[i].seq < admissions[j].seq
	})
	writer.writeUint64(uint64(len(admissions)))
	for _, admission := range admissions {
		writer.writeString(admission.id)
		writer.writeString(admission.namespace)
		writer.writeString(admission.digest)
		writer.writeString(admission.policyID)
		writer.writeInt(admission.replicas)
		writer.writeInt(admission.sizeBytes)
		writer.writeBool(admission.released)
		writer.writeUint64(admission.seq)
	}

	checksum := crc32.ChecksumIEEE(payload.Bytes())
	var trailer [4]byte
	binary.BigEndian.PutUint32(trailer[:], checksum)
	payload.Write(trailer[:])
	return payload.Bytes(), nil
}

func decodeSnapshot(data []byte) (*ContainerPolicyGate, error) {
	if len(data) < len(snapshotMagic)+4 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrCorruptSnapshot
	}

	payloadEnd := len(data) - 4
	expectedChecksum := binary.BigEndian.Uint32(data[payloadEnd:])
	if crc32.ChecksumIEEE(data[:payloadEnd]) != expectedChecksum {
		return nil, ErrCorruptSnapshot
	}

	reader := &snapshotReader{data: data[len(snapshotMagic):payloadEnd]}
	version, err := reader.readUint64()
	if err != nil || version != snapshotVersion {
		return nil, ErrCorruptSnapshot
	}
	generation, err := reader.readUint64()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}
	globalSequence, err := reader.readUint64()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}

	cfg := Config{}
	if cfg.MaxImages, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.MaxPolicies, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.MaxActive, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.MaxReplicas, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.MaxImageBytes, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.BatchLimit, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if cfg.ByteBudget, err = reader.readInt(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if !validConfig(cfg) {
		return nil, ErrCorruptSnapshot
	}
	encodedBytes, err := reader.readInt()
	if err != nil || encodedBytes < 0 {
		return nil, ErrCorruptSnapshot
	}

	admittedTotal, err := reader.readInt()
	if err != nil || admittedTotal < 0 {
		return nil, ErrCorruptSnapshot
	}
	deniedTotal, err := reader.readInt()
	if err != nil || deniedTotal < 0 {
		return nil, ErrCorruptSnapshot
	}
	releasedTotal, err := reader.readInt()
	if err != nil || releasedTotal < 0 {
		return nil, ErrCorruptSnapshot
	}
	rejectedTotal, err := reader.readInt()
	if err != nil || rejectedTotal < 0 {
		return nil, ErrCorruptSnapshot
	}
	batchTotal, err := reader.readInt()
	if err != nil || batchTotal < 0 {
		return nil, ErrCorruptSnapshot
	}

	marked, err := reader.readBool()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}
	mark := Watermark{}
	if marked {
		if mark.Generation, err = reader.readUint64(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if mark.Images, err = reader.readInt(); err != nil || mark.Images < 0 {
			return nil, ErrCorruptSnapshot
		}
		if mark.Policies, err = reader.readInt(); err != nil || mark.Policies < 0 {
			return nil, ErrCorruptSnapshot
		}
		if mark.Active, err = reader.readInt(); err != nil || mark.Active < 0 {
			return nil, ErrCorruptSnapshot
		}
		if mark.Bytes, err = reader.readInt(); err != nil || mark.Bytes < 0 {
			return nil, ErrCorruptSnapshot
		}
	}

	restored := NewContainerPolicyGate(cfg)
	restored.generation = generation

	imageCount, err := reader.readUint64()
	if err != nil || imageCount > uint64(cfg.MaxImages) {
		return nil, ErrCorruptSnapshot
	}
	for i := uint64(0); i < imageCount; i++ {
		digest, err := reader.readString()
		if err != nil || digest == "" {
			return nil, ErrCorruptSnapshot
		}
		registry, err := reader.readString()
		if err != nil || registry == "" {
			return nil, ErrCorruptSnapshot
		}
		repository, err := reader.readString()
		if err != nil || repository == "" {
			return nil, ErrCorruptSnapshot
		}
		severity, err := reader.readString()
		if err != nil || severity == "" {
			return nil, ErrCorruptSnapshot
		}
		size, err := reader.readInt()
		if err != nil || size <= 0 || size > cfg.MaxImageBytes {
			return nil, ErrCorruptSnapshot
		}
		signed, err := reader.readBool()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := restored.images[digest]; exists {
			return nil, ErrCorruptSnapshot
		}
		restored.images[digest] = &imageRecord{
			digest:     digest,
			registry:   registry,
			repository: repository,
			severity:   severity,
			sizeBytes:  size,
			signed:     signed,
		}
		restored.registryDigests[registry] = append(restored.registryDigests[registry], digest)
	}

	policyCount, err := reader.readUint64()
	if err != nil || policyCount > uint64(cfg.MaxPolicies) {
		return nil, ErrCorruptSnapshot
	}
	for i := uint64(0); i < policyCount; i++ {
		id, err := reader.readString()
		if err != nil || id == "" {
			return nil, ErrCorruptSnapshot
		}
		namespace, err := reader.readString()
		if err != nil || namespace == "" {
			return nil, ErrCorruptSnapshot
		}
		maxSeverity, err := reader.readString()
		if err != nil || maxSeverity == "" {
			return nil, ErrCorruptSnapshot
		}
		requireSignature, err := reader.readBool()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		registryCount, err := reader.readUint64()
		if err != nil || registryCount == 0 {
			return nil, ErrCorruptSnapshot
		}
		allowed := make(map[string]struct{}, registryCount)
		for j := uint64(0); j < registryCount; j++ {
			registry, err := reader.readString()
			if err != nil || registry == "" {
				return nil, ErrCorruptSnapshot
			}
			allowed[registry] = struct{}{}
		}
		if _, exists := restored.policies[id]; exists {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := restored.policyByNS[namespace]; exists {
			return nil, ErrCorruptSnapshot
		}
		restored.policies[id] = &policyRecord{
			id:               id,
			namespace:        namespace,
			maxSeverity:      maxSeverity,
			allowed:          allowed,
			requireSignature: requireSignature,
		}
		restored.policyByNS[namespace] = id
	}

	admissionCount, err := reader.readUint64()
	if err != nil {
		return nil, ErrCorruptSnapshot
	}
	var maxSequence uint64
	releasedCount := 0
	for i := uint64(0); i < admissionCount; i++ {
		id, err := reader.readString()
		if err != nil || id == "" {
			return nil, ErrCorruptSnapshot
		}
		namespace, err := reader.readString()
		if err != nil || namespace == "" {
			return nil, ErrCorruptSnapshot
		}
		digest, err := reader.readString()
		if err != nil || digest == "" {
			return nil, ErrCorruptSnapshot
		}
		policyID, err := reader.readString()
		if err != nil || policyID == "" {
			return nil, ErrCorruptSnapshot
		}
		replicas, err := reader.readInt()
		if err != nil || replicas < 1 || replicas > cfg.MaxReplicas {
			return nil, ErrCorruptSnapshot
		}
		size, err := reader.readInt()
		if err != nil || size <= 0 || size > cfg.MaxImageBytes {
			return nil, ErrCorruptSnapshot
		}
		released, err := reader.readBool()
		if err != nil {
			return nil, ErrCorruptSnapshot
		}
		recordSequence, err := reader.readUint64()
		if err != nil || recordSequence == 0 || recordSequence <= maxSequence {
			return nil, ErrCorruptSnapshot
		}
		maxSequence = recordSequence

		image, imageOK := restored.images[digest]
		policy, policyOK := restored.policies[policyID]
		if !imageOK || image.sizeBytes != size || !policyOK || policy.namespace != namespace {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := restored.admissions[id]; exists {
			return nil, ErrCorruptSnapshot
		}

		record := &admissionRecord{
			id:        id,
			namespace: namespace,
			digest:    digest,
			policyID:  policyID,
			replicas:  replicas,
			sizeBytes: size,
			released:  released,
			seq:       recordSequence,
		}
		restored.admissions[id] = record
		restored.namespaceAdmitted[namespace]++
		if released {
			releasedCount++
			continue
		}

		key := activeKey(namespace, digest)
		if _, exists := restored.active[key]; exists {
			return nil, ErrCorruptSnapshot
		}
		if len(restored.active) >= cfg.MaxActive {
			return nil, ErrCorruptSnapshot
		}
		if restored.usedBytes+size > cfg.ByteBudget {
			return nil, ErrCorruptSnapshot
		}
		restored.active[key] = id
		restored.namespaceActive[namespace]++
		restored.imageActive[digest]++
		restored.usedBytes += size
	}

	if reader.pos != len(reader.data) {
		return nil, ErrCorruptSnapshot
	}
	if globalSequence != maxSequence {
		return nil, ErrCorruptSnapshot
	}
	if uint64(admittedTotal) != admissionCount || releasedTotal != releasedCount {
		return nil, ErrCorruptSnapshot
	}
	if encodedBytes != restored.usedBytes {
		return nil, ErrCorruptSnapshot
	}

	restored.seq = globalSequence
	restored.marked = marked
	restored.mark = mark
	restored.stats = Stats{
		Images:     len(restored.images),
		Policies:   len(restored.policies),
		Admitted:   admittedTotal,
		Denied:     deniedTotal,
		Released:   releasedTotal,
		Rejected:   rejectedTotal,
		Batches:    batchTotal,
		Active:     len(restored.active),
		Bytes:      restored.usedBytes,
		Generation: generation,
	}
	return restored, nil
}

// Restore replaces the instance state with a valid snapshot.
func (g *ContainerPolicyGate) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrCorruptSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.cfg = restored.cfg
	g.generation = restored.generation
	g.seq = restored.seq
	g.usedBytes = restored.usedBytes
	g.images = restored.images
	g.policies = restored.policies
	g.policyByNS = restored.policyByNS
	g.admissions = restored.admissions
	g.active = restored.active
	g.registryDigests = restored.registryDigests
	g.namespaceActive = restored.namespaceActive
	g.namespaceAdmitted = restored.namespaceAdmitted
	g.imageActive = restored.imageActive
	g.stats = restored.stats
	g.mark = restored.mark
	g.marked = restored.marked
	return nil
}
