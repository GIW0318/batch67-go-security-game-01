package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Errors reported while registering roots, resolving levels and reading
// service entries from the trusted list hierarchy.
var (
	ErrInvalidList        = errors.New("invalid trusted list")
	ErrDigestMismatch     = errors.New("list body does not match pointer digest")
	ErrSignatureMismatch  = errors.New("list signature does not verify")
	ErrIssuerUnauthorized = errors.New("list issuer is not authorized by its parent")
	ErrVersionRollback    = errors.New("list version must strictly advance")
	ErrDepthExceeded      = errors.New("list level exceeds the hierarchy depth")
	ErrListTooManyEntries = errors.New("list has too many service entries")
	ErrListTooLarge       = errors.New("list body exceeds the size budget")
	ErrUnknownList        = errors.New("trusted list not accepted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Service entry status values covered by the hierarchy.
const (
	EntryStatusGranted = "granted"
	EntryStatusRevoked = "revoked"
	EntryStatusExpired = "expired"
)

// Service entry type values covered by the hierarchy.
const (
	EntryTypeIssuer  = "issuer"
	EntryTypeService = "service"
)

// ListConfig carries the depth, entry, byte and cache bounds.
type ListConfig struct {
	MaxDepth          int
	MaxEntriesPerList int
	MaxListBytes      int
	CacheTTL          time.Duration
}

// ServiceEntry is one issuer or service record inside a trusted list.
type ServiceEntry struct {
	ServiceID   string
	ServiceType string
	Status      string
	EffectiveAt time.Time
	Key         []byte
}

// TrustedList is one signed list body plus the acceptance metadata.
type TrustedList struct {
	ListID     string
	Issuer     string
	Version    int
	Level      int
	Location   string
	Digest     string
	Entries    []ServiceEntry
	IssuedAt   time.Time
	AcceptedAt time.Time
}

// ListPointer locates one list body without carrying its entries.
type ListPointer struct {
	ListID   string
	Location string
	Digest   string
}

// ListStats reports the counters kept by the hierarchy.
type ListStats struct {
	Lists    int
	Roots    int
	Services int
	Resolved int
	Rejected int
	MaxLevel int
}

type listRecord struct {
	list      TrustedList
	expiresAt time.Time
	parentID  string
	ord       uint64
}

// serviceRef is one indexed service occurrence together with the list that
// currently carries it. The index is rebuilt atomically whenever a list
// version is accepted or a snapshot is restored.
type serviceRef struct {
	entry      ServiceEntry
	listID     string
	level      int
	acceptedAt time.Time
	version    int
	ord        uint64
	pos        int
}

// TrustedListHierarchy walks from a root trusted list through each level,
// verifying signatures, digests, issuer authorization and service states.
//
// All exported operations are serialized by one mutex. Trust decisions are
// never frozen at acceptance time: every Lookup replays the bound parent
// chain against the current accepted parent versions and re-checks issuer
// status and effective moments in the same traversal that selects entries.
type TrustedListHierarchy struct {
	cfg        ListConfig
	rootIssuer string
	rootKey    []byte
	mu         sync.Mutex
	now        time.Time
	lists      map[string]*listRecord
	versions   map[string]int
	services   map[string][]serviceRef
	stats      ListStats
	acceptSeq  uint64
}

// NewTrustedListHierarchy builds an empty hierarchy anchored at one root
// issuer and root signing key.
func NewTrustedListHierarchy(cfg ListConfig, rootIssuer string, rootKey []byte) *TrustedListHierarchy {
	return &TrustedListHierarchy{
		cfg:        cfg,
		rootIssuer: rootIssuer,
		rootKey:    append([]byte(nil), rootKey...),
		lists:      map[string]*listRecord{},
		versions:   map[string]int{},
		services:   map[string][]serviceRef{},
	}
}

// Config returns the limits the hierarchy was built with.
func (c *TrustedListHierarchy) Config() ListConfig {
	return c.cfg
}

// SetNow moves the module clock used for cache expiry and effective times.
func (c *TrustedListHierarchy) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *TrustedListHierarchy) currentTimeLocked() time.Time {
	if !c.now.IsZero() {
		return c.now
	}
	return time.Now()
}

// RegisterRoot verifies and accepts the root trusted list.
func (c *TrustedListHierarchy) RegisterRoot(body []byte, signature string) (TrustedList, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	accepted, err := c.registerRootLocked(body, signature)
	if err != nil {
		c.stats.Rejected++
		return TrustedList{}, err
	}
	return accepted, nil
}

func (c *TrustedListHierarchy) registerRootLocked(body []byte, signature string) (TrustedList, error) {
	if c.cfg.MaxListBytes > 0 && len(body) > c.cfg.MaxListBytes {
		return TrustedList{}, ErrListTooLarge
	}

	list, err := unmarshalList(body)
	if err != nil {
		return TrustedList{}, ErrInvalidList
	}
	if list.ListID == "" || list.Issuer == "" || list.Issuer != c.rootIssuer {
		return TrustedList{}, ErrInvalidList
	}
	if list.Level != 0 || list.Version < 1 {
		return TrustedList{}, ErrInvalidList
	}
	if c.cfg.MaxEntriesPerList > 0 && len(list.Entries) > c.cfg.MaxEntriesPerList {
		return TrustedList{}, ErrListTooManyEntries
	}
	if previous, ok := c.lists[list.ListID]; ok && previous.list.Level != 0 {
		return TrustedList{}, ErrInvalidList
	}
	if current, ok := c.versions[list.ListID]; ok && list.Version <= current {
		return TrustedList{}, ErrVersionRollback
	}
	if !verifySignature(c.rootKey, body, signature) {
		return TrustedList{}, ErrSignatureMismatch
	}

	now := c.currentTimeLocked()
	accepted := c.storeLocked(list, DigestList(body), now, "")
	c.stats.Resolved++
	return accepted, nil
}

// Resolve verifies one list pointer and body against its parent level, then
// replaces the cached level in one atomic step.
func (c *TrustedListHierarchy) Resolve(pointer ListPointer, body []byte, signature string) (TrustedList, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	accepted, err := c.resolveLocked(pointer, body, signature)
	if err != nil {
		c.stats.Rejected++
		return TrustedList{}, err
	}
	return accepted, nil
}

func (c *TrustedListHierarchy) resolveLocked(pointer ListPointer, body []byte, signature string) (TrustedList, error) {
	if c.cfg.MaxListBytes > 0 && len(body) > c.cfg.MaxListBytes {
		return TrustedList{}, ErrListTooLarge
	}

	list, err := unmarshalList(body)
	if err != nil {
		return TrustedList{}, ErrInvalidList
	}

	if pointer.ListID == "" || pointer.ListID != list.ListID {
		return TrustedList{}, ErrInvalidList
	}
	if pointer.Location != "" && pointer.Location != list.Location {
		return TrustedList{}, ErrInvalidList
	}
	if list.ListID == "" || list.Issuer == "" || list.Version < 1 || list.Level < 1 {
		return TrustedList{}, ErrInvalidList
	}
	if c.cfg.MaxEntriesPerList > 0 && len(list.Entries) > c.cfg.MaxEntriesPerList {
		return TrustedList{}, ErrListTooManyEntries
	}
	if c.cfg.MaxDepth > 0 && list.Level > c.cfg.MaxDepth {
		return TrustedList{}, ErrDepthExceeded
	}
	if previous, ok := c.lists[list.ListID]; ok && previous.list.Level != list.Level {
		return TrustedList{}, ErrInvalidList
	}
	// The version watermark is the anti-rollback boundary: a smaller version
	// carrying any digest must never overwrite the newer cached level.
	if current, ok := c.versions[list.ListID]; ok && list.Version <= current {
		return TrustedList{}, ErrVersionRollback
	}
	if pointer.Digest != DigestList(body) {
		return TrustedList{}, ErrDigestMismatch
	}

	now := c.currentTimeLocked()
	parent, authEntry, parentCount := c.findAuthorizingParentLocked(list)
	if parentCount == 0 {
		// No list exists at the immediately preceding level: the claimed
		// level is a jump rather than a resolvable child.
		return TrustedList{}, ErrInvalidList
	}
	if parent == nil {
		return TrustedList{}, ErrIssuerUnauthorized
	}
	if !issuerEntryActive(authEntry, now) {
		return TrustedList{}, ErrIssuerUnauthorized
	}
	if !verifySignature(authEntry.Key, body, signature) {
		return TrustedList{}, ErrSignatureMismatch
	}
	// Replay the whole ancestor chain against the current parent versions
	// before accepting the new level. A revoked grand-issuer therefore
	// blocks every deeper list as well.
	if !c.chainLinksActiveLocked(parent, now) {
		return TrustedList{}, ErrIssuerUnauthorized
	}

	accepted := c.storeLocked(list, pointer.Digest, now, parent.list.ListID)
	c.stats.Resolved++
	return accepted, nil
}

// LookupService returns the most specific currently usable service entry.
func (c *TrustedListHierarchy) LookupService(serviceID string) (ServiceEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if serviceID == "" {
		return ServiceEntry{}, false
	}
	refs := c.services[serviceID]
	if len(refs) == 0 {
		return ServiceEntry{}, false
	}

	now := c.currentTimeLocked()
	var best *serviceRef
	for i := range refs {
		ref := &refs[i]
		if !entryCurrentlyActive(ref.entry, now) {
			continue
		}
		record := c.lists[ref.listID]
		if record == nil || !recordFresh(record, c.cfg.CacheTTL, now) {
			continue
		}
		if !c.chainLinksActiveLocked(record, now) {
			continue
		}
		if best == nil || refMoreSpecific(*ref, *best) {
			best = ref
		}
	}
	if best == nil {
		return ServiceEntry{}, false
	}
	return cloneEntry(best.entry), true
}

// ListPointerOf returns the pointer of an accepted list.
func (c *TrustedListHierarchy) ListPointerOf(listID string) (ListPointer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.lists[listID]
	if !ok {
		return ListPointer{}, false
	}
	return ListPointer{
		ListID:   record.list.ListID,
		Location: record.list.Location,
		Digest:   record.list.Digest,
	}, true
}

// List returns a deep copy of an accepted list.
func (c *TrustedListHierarchy) List(listID string) (TrustedList, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.lists[listID]
	if !ok {
		return TrustedList{}, false
	}
	return cloneList(record.list), true
}

// Stats reports list, root, service, resolution and rejection counters.
func (c *TrustedListHierarchy) Stats() ListStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	stats := c.stats
	stats.Lists = len(c.lists)
	serviceIDs := make(map[string]struct{})
	for _, record := range c.lists {
		if record.list.Level == 0 {
			stats.Roots++
		}
		if record.list.Level > stats.MaxLevel {
			stats.MaxLevel = record.list.Level
		}
		for i := range record.list.Entries {
			entry := record.list.Entries[i]
			if entry.ServiceType == EntryTypeService && entry.ServiceID != "" {
				serviceIDs[entry.ServiceID] = struct{}{}
			}
		}
	}
	stats.Services = len(serviceIDs)
	return stats
}

// Snapshot exports accepted lists, version watermarks and counters as one
// batch.
func (c *TrustedListHierarchy) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := snapshotData{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Now:     c.now,
		Seq:     c.acceptSeq,
		Stats:   c.stats,
	}
	for _, record := range c.lists {
		snapshot.Records = append(snapshot.Records, snapshotRecord{
			List:      cloneList(record.list),
			ExpiresAt: record.expiresAt,
			ParentID:  record.parentID,
			Ord:       record.ord,
		})
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("encode trusted list snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole hierarchy state from a snapshot. All decoding
// and validation happens before the live state is touched, so a malformed
// snapshot leaves the current hierarchy intact.
func (c *TrustedListHierarchy) Restore(data []byte) error {
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	records := make(map[string]*listRecord, len(snapshot.Records))
	versions := make(map[string]int, len(snapshot.Records))
	for _, item := range snapshot.Records {
		list := item.List
		if list.ListID == "" || list.Issuer == "" || list.Version < 1 || list.Level < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := records[list.ListID]; duplicate {
			return ErrBadSnapshot
		}
		records[list.ListID] = &listRecord{
			list:      cloneList(list),
			expiresAt: item.ExpiresAt,
			parentID:  item.ParentID,
			ord:       item.Ord,
		}
		versions[list.ListID] = list.Version
	}
	for _, record := range records {
		if record.list.Level == 0 {
			if record.parentID != "" {
				return ErrBadSnapshot
			}
			continue
		}
		if record.parentID == "" {
			return ErrBadSnapshot
		}
		parent, ok := records[record.parentID]
		if !ok || parent.list.Level != record.list.Level-1 {
			return ErrBadSnapshot
		}
	}

	c.mu.Lock()
	c.lists = records
	c.versions = versions
	c.acceptSeq = snapshot.Seq
	if !snapshot.Now.IsZero() {
		c.now = snapshot.Now
	}
	c.stats = snapshot.Stats
	c.rebuildServicesLocked()
	c.mu.Unlock()
	return nil
}

// storeLocked stores the accepted list as the current version of its ListID
// and rebuilds the service index in one step. The decoded list is exclusively
// owned by this acceptance call (codec copies every string/key), so it can be
// stored directly; the returned value is a deep copy for the caller. The
// caller holds c.mu.
func (c *TrustedListHierarchy) storeLocked(list TrustedList, digest string, now time.Time, parentID string) TrustedList {
	list.Digest = digest
	list.AcceptedAt = now
	record := &listRecord{
		list:      list,
		expiresAt: now.Add(c.cfg.CacheTTL),
		parentID:  parentID,
		ord:       c.acceptSeq,
	}
	c.acceptSeq++
	c.lists[list.ListID] = record
	c.versions[list.ListID] = list.Version
	c.rebuildServicesLocked()
	return cloneList(list)
}

// rebuildServicesLocked reindexes every service occurrence. Acceptance and
// restore are the only mutation points, so the index always matches maps.
func (c *TrustedListHierarchy) rebuildServicesLocked() {
	index := make(map[string][]serviceRef)
	for listID, record := range c.lists {
		for pos := range record.list.Entries {
			entry := record.list.Entries[pos]
			if entry.ServiceType != EntryTypeService || entry.ServiceID == "" {
				continue
			}
			index[entry.ServiceID] = append(index[entry.ServiceID], serviceRef{
				entry:      cloneEntry(entry),
				listID:     listID,
				level:      record.list.Level,
				acceptedAt: record.list.AcceptedAt,
				version:    record.list.Version,
				ord:        record.ord,
				pos:        pos,
			})
		}
	}
	c.services = index
}

// findAuthorizingParentLocked locates the immediately preceding-level list
// that carries an issuer authorization for list.Issuer. It returns the
// deterministic newest matching authorization and the number of lists at
// the required parent level. The caller holds c.mu.
func (c *TrustedListHierarchy) findAuthorizingParentLocked(list TrustedList) (*listRecord, ServiceEntry, int) {
	parentLevel := list.Level - 1
	parentCount := 0
	var chosen *listRecord
	var chosenEntry ServiceEntry
	for _, record := range c.lists {
		if record.list.Level != parentLevel {
			continue
		}
		parentCount++
		entry, ok := findIssuerEntry(record, list.Issuer)
		if !ok {
			continue
		}
		if chosen == nil || record.ord > chosen.ord {
			chosen = record
			chosenEntry = entry
		}
	}
	return chosen, chosenEntry, parentCount
}

// chainLinksActiveLocked replays every issuer link from record up to the
// anchor against the current parent versions and their current status and
// effective moments. TTL is intentionally not part of this walk: cache
// freshness gates reads of the queried list, while an explicit Resolve is
// the refresh path and must keep working against stored parent authorizations.
// The caller holds c.mu.
func (c *TrustedListHierarchy) chainLinksActiveLocked(record *listRecord, now time.Time) bool {
	current := record
	for {
		if current.list.Level == 0 {
			return true
		}
		parent, ok := c.lists[current.parentID]
		if !ok {
			return false
		}
		authorization, ok := findIssuerEntry(parent, current.list.Issuer)
		if !ok || !issuerEntryActive(authorization, now) {
			return false
		}
		current = parent
	}
}

func findIssuerEntry(record *listRecord, issuer string) (ServiceEntry, bool) {
	var matched ServiceEntry
	found := false
	for i := range record.list.Entries {
		entry := record.list.Entries[i]
		if entry.ServiceType == EntryTypeIssuer && entry.ServiceID == issuer {
			matched = entry
			found = true
		}
	}
	return matched, found
}

func issuerEntryActive(entry ServiceEntry, now time.Time) bool {
	return entry.Status == EntryStatusGranted && entryEffectiveNow(entry.EffectiveAt, now)
}

func entryCurrentlyActive(entry ServiceEntry, now time.Time) bool {
	return entry.Status == EntryStatusGranted && entryEffectiveNow(entry.EffectiveAt, now)
}

func entryEffectiveNow(effectiveAt time.Time, now time.Time) bool {
	if effectiveAt.IsZero() {
		return true
	}
	return !now.Before(effectiveAt)
}

func recordFresh(record *listRecord, ttl time.Duration, now time.Time) bool {
	if ttl <= 0 {
		return true
	}
	return now.Before(record.expiresAt)
}

func refMoreSpecific(candidate, current serviceRef) bool {
	if candidate.level != current.level {
		return candidate.level > current.level
	}
	if !candidate.acceptedAt.Equal(current.acceptedAt) {
		return candidate.acceptedAt.After(current.acceptedAt)
	}
	if candidate.version != current.version {
		return candidate.version > current.version
	}
	if candidate.ord != current.ord {
		return candidate.ord > current.ord
	}
	return candidate.pos > current.pos
}

func cloneList(list TrustedList) TrustedList {
	copied := list
	if list.Entries != nil {
		copied.Entries = make([]ServiceEntry, len(list.Entries))
		for i := range list.Entries {
			copied.Entries[i] = cloneEntry(list.Entries[i])
		}
	}
	return copied
}

func cloneEntry(entry ServiceEntry) ServiceEntry {
	if entry.Key != nil {
		entry.Key = append([]byte(nil), entry.Key...)
	}
	return entry
}

// DigestList returns the canonical SHA-256 digest of a list body using
// unpadded base64url, matching the 43-character pointer digests.
func DigestList(body []byte) string {
	sum := sha256.Sum256(body)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// SignList produces a keyed HMAC-SHA256 signature over a list body.
func SignList(key []byte, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifySignature(key []byte, body []byte, signature string) bool {
	expected, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(body)
	actual := mac.Sum(nil)
	return hmac.Equal(actual, expected)
}

// Canonical codec: deterministic length-prefixed fields with a fixed magic
// header. It is deliberately allocation-conscious so parsing a 5000-entry
// list stays far below the 5 ms P99 budget.

const codecMagic = "TLH1"

func MarshalList(list TrustedList) []byte {
	body := make([]byte, 0, 64+len(list.Entries)*48)
	body = append(body, codecMagic...)
	body = appendCodecString(body, list.ListID)
	body = appendCodecString(body, list.Issuer)
	body = appendCodecInt64(body, int64(list.Version))
	body = appendCodecInt64(body, int64(list.Level))
	body = appendCodecString(body, list.Location)
	body = appendCodecTime(body, list.IssuedAt)
	body = appendCodecUvarint(body, uint64(len(list.Entries)))
	for i := range list.Entries {
		entry := &list.Entries[i]
		body = appendCodecString(body, entry.ServiceID)
		body = appendCodecString(body, entry.ServiceType)
		body = appendCodecString(body, entry.Status)
		body = appendCodecTime(body, entry.EffectiveAt)
		body = appendCodecString(body, string(entry.Key))
	}
	return body
}

func appendCodecString(dst []byte, value string) []byte {
	var lengthBuffer [binary.MaxVarintLen64]byte
	lengthSize := binary.PutUvarint(lengthBuffer[:], uint64(len(value)))
	dst = append(dst, lengthBuffer[:lengthSize]...)
	dst = append(dst, value...)
	return dst
}

func appendCodecUvarint(dst []byte, value uint64) []byte {
	var buffer [binary.MaxVarintLen64]byte
	size := binary.PutUvarint(buffer[:], value)
	return append(dst, buffer[:size]...)
}

func appendCodecInt64(dst []byte, value int64) []byte {
	var buffer [8]byte
	binary.BigEndian.PutUint64(buffer[:], uint64(value))
	return append(dst, buffer[:]...)
}

func appendCodecTime(dst []byte, value time.Time) []byte {
	dst = appendCodecInt64(dst, value.Unix())
	var nanos [4]byte
	binary.BigEndian.PutUint32(nanos[:], uint32(value.Nanosecond()))
	return append(dst, nanos[:]...)
}

type codecReader struct {
	body []byte
	off  int
}

func unmarshalList(body []byte) (TrustedList, error) {
	if len(body) < len(codecMagic) || string(body[:len(codecMagic)]) != codecMagic {
		return TrustedList{}, ErrInvalidList
	}
	reader := &codecReader{body: body, off: len(codecMagic)}

	var list TrustedList
	var err error
	if list.ListID, err = reader.readString(); err != nil {
		return TrustedList{}, ErrInvalidList
	}
	if list.Issuer, err = reader.readString(); err != nil {
		return TrustedList{}, ErrInvalidList
	}
	version, err := reader.readInt64()
	if err != nil {
		return TrustedList{}, ErrInvalidList
	}
	list.Version = int(version)
	level, err := reader.readInt64()
	if err != nil {
		return TrustedList{}, ErrInvalidList
	}
	list.Level = int(level)
	if list.Location, err = reader.readString(); err != nil {
		return TrustedList{}, ErrInvalidList
	}
	if list.IssuedAt, err = reader.readTime(); err != nil {
		return TrustedList{}, ErrInvalidList
	}
	entryCount, err := reader.readUvarint()
	if err != nil || entryCount > uint64(len(body)) {
		return TrustedList{}, ErrInvalidList
	}

	list.Entries = make([]ServiceEntry, 0, int(entryCount))
	for i := uint64(0); i < entryCount; i++ {
		var entry ServiceEntry
		if entry.ServiceID, err = reader.readString(); err != nil {
			return TrustedList{}, ErrInvalidList
		}
		if entry.ServiceType, err = reader.readString(); err != nil {
			return TrustedList{}, ErrInvalidList
		}
		if entry.Status, err = reader.readString(); err != nil {
			return TrustedList{}, ErrInvalidList
		}
		if entry.EffectiveAt, err = reader.readTime(); err != nil {
			return TrustedList{}, ErrInvalidList
		}
		keyText, keyErr := reader.readString()
		if keyErr != nil {
			return TrustedList{}, ErrInvalidList
		}
		if keyText != "" {
			entry.Key = []byte(keyText)
		}
		list.Entries = append(list.Entries, entry)
	}
	if reader.off != len(body) {
		return TrustedList{}, ErrInvalidList
	}
	return list, nil
}

func (r *codecReader) readUvarint() (uint64, error) {
	value, size := binary.Uvarint(r.body[r.off:])
	if size <= 0 {
		return 0, ErrInvalidList
	}
	r.off += size
	return value, nil
}

func (r *codecReader) readBytes(count int) ([]byte, error) {
	if count < 0 || r.off+count > len(r.body) {
		return nil, ErrInvalidList
	}
	result := make([]byte, count)
	copy(result, r.body[r.off:r.off+count])
	r.off += count
	return result, nil
}

func (r *codecReader) readString() (string, error) {
	length, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if length > uint64(len(r.body)-r.off) {
		return "", ErrInvalidList
	}
	raw, err := r.readBytes(int(length))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (r *codecReader) readInt64() (int64, error) {
	raw, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return int64(binary.BigEndian.Uint64(raw)), nil
}

func (r *codecReader) readUint32() (uint32, error) {
	raw, err := r.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(raw), nil
}

func (r *codecReader) readTime() (time.Time, error) {
	seconds, err := r.readInt64()
	if err != nil {
		return time.Time{}, err
	}
	nanos, err := r.readUint32()
	if err != nil {
		return time.Time{}, err
	}
	if nanos > 1_000_000_000 {
		return time.Time{}, ErrInvalidList
	}
	return time.Unix(seconds, int64(nanos)).UTC(), nil
}

// Snapshot wire format.
const (
	snapshotMagic   = "gsb-batch67-go-safety-auth-13/trusted-list-snapshot/v1"
	snapshotVersion = 1
)

type snapshotData struct {
	Magic   string           `json:"magic"`
	Version int              `json:"version"`
	Now     time.Time        `json:"now"`
	Seq     uint64           `json:"seq"`
	Stats   ListStats        `json:"stats"`
	Records []snapshotRecord `json:"records"`
}

type snapshotRecord struct {
	List      TrustedList `json:"list"`
	ExpiresAt time.Time   `json:"expires_at"`
	ParentID  string      `json:"parent_id"`
	Ord       uint64      `json:"ord"`
}
