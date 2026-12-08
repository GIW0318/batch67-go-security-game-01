package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported while loading complete lists, merging deltas and reading
// revocation conclusions.
var (
	ErrInvalidList        = errors.New("invalid revocation list")
	ErrNoBaseline         = errors.New("complete revocation list not loaded")
	ErrNumberMismatch     = errors.New("revocation list numbers are not continuous")
	ErrRemoveWithoutBase  = errors.New("removeFromCRL entry has no baseline entry")
	ErrUnknownCriticalExt = errors.New("unknown critical extension")
	ErrLimitExceeded      = errors.New("revocation list budget exceeded")
	ErrViewExpired        = errors.New("revocation view expired")
	ErrIssuerNotFound     = errors.New("issuer not loaded")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// CrlConfig carries the hard limits of one revocation store. A non-positive
// limit means that dimension is unbounded.
type CrlConfig struct {
	MaxEntries    int
	MaxDeltaChain int
	MaxIssuers    int
}

// CrlEntry is one entry of a complete or delta revocation list. An entry level
// CertificateIssuer switches the scope of that entry on indirect lists.
type CrlEntry struct {
	Serial            string
	CertificateIssuer string
	Reason            string
}

// CrlList is one complete or delta revocation list.
type CrlList struct {
	Issuer             string
	Number             int
	BaseNumber         int
	Delta              bool
	Indirect           bool
	Entries            []CrlEntry
	CriticalExtensions []string
	ThisUpdate         int64
	NextUpdate         int64
}

// RevokedEntry is one effective revocation entry of an immutable view.
type RevokedEntry struct {
	Issuer string
	Serial string
	Reason string
}

// RevocationView is one immutable snapshot of a merged revocation state.
type RevocationView struct {
	Issuer         string
	CompleteNumber int
	DeltaNumbers   []int
	Entries        []RevokedEntry
	Scopes         []string
	UpdatedAt      int64
	ExpiresAt      int64
	Generation     int
}

// CrlStats reports list and merge counters.
type CrlStats struct {
	Lists    int
	Deltas   int
	Rejected int
	Merges   int
}

const removeFromCRLReason = "removeFromCRL"

const snapshotMagic = "gsb-batch67-delta-crl-scope/v1"

// knownCriticalExtensionOIDs is the allowlist of X.509/CRL extension OIDs the
// store can interpret. Every other critical extension makes a list unusable.
var knownCriticalExtensionOIDs = map[string]struct{}{
	"1.3.6.1.5.5.7.1.1": {},
	"1.3.6.1.5.5.7.1.2": {},
	"2.5.29.14":         {},
	"2.5.29.15":         {},
	"2.5.29.16":         {},
	"2.5.29.17":         {},
	"2.5.29.18":         {},
	"2.5.29.19":         {},
	"2.5.29.20":         {},
	"2.5.29.21":         {},
	"2.5.29.23":         {},
	"2.5.29.24":         {},
	"2.5.29.27":         {},
	"2.5.29.28":         {},
	"2.5.29.29":         {},
	"2.5.29.30":         {},
	"2.5.29.31":         {},
	"2.5.29.32":         {},
	"2.5.29.33":         {},
	"2.5.29.35":         {},
	"2.5.29.36":         {},
	"2.5.29.37":         {},
	"2.5.29.46":         {},
	"2.5.29.54":         {},
}

// certIdentity is the fully qualified revocation key: the certificate
// issuer scope (entry level CertificateIssuer, defaulting to the CRL issuer)
// and the certificate serial. The owning CRL issuer is the map key of the
// issuerState, so serial numbers are never compared across issuer scopes.
type certIdentity struct {
	scope  string
	serial string
}

// issuerState is the mutable (lock-protected) state of one CRL issuer.
type issuerState struct {
	name     string
	complete CrlList
	deltas   []CrlList
	headNum  int
	gen      int

	// revoked is the effective index: fully qualified key -> entry.
	revoked map[certIdentity]RevokedEntry
	// order is the private working list used to publish snapshot copies;
	// positions maps a key to its index in order for O(1) removal.
	order     []RevokedEntry
	positions map[certIdentity]int
	// scopeRefs counts effective entries per certificate issuer scope.
	scopeRefs map[string]int

	view RevocationView
}

// DeltaCrlScope owns the complete lists, delta chains and immutable
// revocation views of every issuer.
type DeltaCrlScope struct {
	cfg CrlConfig
	now int64
	mu  sync.Mutex

	issuers map[string]*issuerState
	stats   CrlStats

	// scanOps counts logical entry examinations while validating/planning
	// lists. It backs the bounded-scan acceptance check.
	scanOps int64
}

// NewDeltaCrlScope builds an empty revocation store.
func NewDeltaCrlScope(cfg CrlConfig) *DeltaCrlScope {
	return &DeltaCrlScope{
		cfg:     cfg,
		issuers: make(map[string]*issuerState),
	}
}

// Config returns the entry, delta chain and issuer limits.
func (s *DeltaCrlScope) Config() CrlConfig { return s.cfg }

// SetNow moves the logical clock used for freshness checks.
func (s *DeltaCrlScope) SetNow(now int64) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// ScanOps returns the cumulative number of entry examinations performed by
// list loading and delta planning.
func (s *DeltaCrlScope) ScanOps() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanOps
}

// scopeOf resolves the certificate issuer scope of one entry. An explicit
// entry level CertificateIssuer switches scope (indirect CRLs); otherwise
// the entry belongs to the CRL issuer itself.
func scopeOf(list CrlList, entry CrlEntry) string {
	if entry.CertificateIssuer != "" {
		return entry.CertificateIssuer
	}
	return list.Issuer
}

func extensionKnown(oid string) bool {
	_, ok := knownCriticalExtensionOIDs[oid]
	return ok
}

// upsert inserts or replaces one effective revocation entry.
func (st *issuerState) upsert(entry RevokedEntry) {
	key := certIdentity{scope: entry.Issuer, serial: entry.Serial}
	if pos, ok := st.positions[key]; ok {
		st.order[pos] = entry
		st.revoked[key] = entry
		return
	}
	st.positions[key] = len(st.order)
	st.order = append(st.order, entry)
	st.revoked[key] = entry
	st.scopeRefs[entry.Issuer]++
}

// remove deletes one effective entry using swap-remove on the working list.
// It reports whether the key existed.
func (st *issuerState) remove(key certIdentity) bool {
	if _, ok := st.revoked[key]; !ok {
		return false
	}
	pos := st.positions[key]
	last := len(st.order) - 1
	if pos != last {
		moved := st.order[last]
		st.order[pos] = moved
		st.positions[certIdentity{scope: moved.Issuer, serial: moved.Serial}] = pos
	}
	st.order = st.order[:last]
	delete(st.positions, key)
	delete(st.revoked, key)
	if n := st.scopeRefs[key.scope]; n <= 1 {
		delete(st.scopeRefs, key.scope)
	} else {
		st.scopeRefs[key.scope] = n - 1
	}
	return true
}

// snapshotView materializes an immutable view. The Entries slice is a private
// copy so later incremental edits to the working list never mutate a view
// already handed to readers.
func (st *issuerState) snapshotView(updatedAt, expiresAt int64, generation int, deltaNumbers []int) RevocationView {
	entries := make([]RevokedEntry, len(st.order))
	copy(entries, st.order)
	scopes := make([]string, 0, len(st.scopeRefs))
	for scope := range st.scopeRefs {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	numbers := make([]int, len(deltaNumbers))
	copy(numbers, deltaNumbers)
	return RevocationView{
		Issuer:         st.name,
		CompleteNumber: st.complete.Number,
		DeltaNumbers:   numbers,
		Entries:        entries,
		Scopes:         scopes,
		UpdatedAt:      updatedAt,
		ExpiresAt:      expiresAt,
		Generation:     generation,
	}
}

func newIssuerState(name string, complete CrlList) *issuerState {
	return &issuerState{
		name:      name,
		complete:  complete,
		headNum:   complete.Number,
		gen:       1,
		revoked:   make(map[certIdentity]RevokedEntry),
		positions: make(map[certIdentity]int),
		scopeRefs: make(map[string]int),
	}
}

// LoadComplete validates a complete list and installs the first immutable
// view of its issuer. A later complete list re-baselines that issuer.
func (s *DeltaCrlScope) LoadComplete(list CrlList) (RevocationView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if list.Issuer == "" || list.Delta {
		s.stats.Rejected++
		return RevocationView{}, ErrInvalidList
	}
	for _, oid := range list.CriticalExtensions {
		if !extensionKnown(oid) {
			s.stats.Rejected++
			return RevocationView{}, ErrUnknownCriticalExt
		}
	}
	if s.cfg.MaxEntries > 0 && len(list.Entries) > s.cfg.MaxEntries {
		s.stats.Rejected++
		return RevocationView{}, ErrLimitExceeded
	}

	st := newIssuerState(list.Issuer, list)
	for _, entry := range list.Entries {
		s.scanOps++
		scope := scopeOf(list, entry)
		st.upsert(RevokedEntry{Issuer: scope, Serial: entry.Serial, Reason: entry.Reason})
	}
	if s.cfg.MaxIssuers > 0 && len(st.scopeRefs) > s.cfg.MaxIssuers {
		s.stats.Rejected++
		return RevocationView{}, ErrLimitExceeded
	}

	view := st.snapshotView(list.ThisUpdate, list.NextUpdate, st.gen, nil)
	st.view = view
	s.issuers[list.Issuer] = st
	s.stats.Lists++
	return view, nil
}

type plannedOp struct {
	remove bool
	key    certIdentity
	entry  RevokedEntry
}

// MergeDelta validates one delta against the current chain head and merges it
// into a new immutable view. All validation happens before any mutation, so a
// rejected delta leaves the previous view untouched.
func (s *DeltaCrlScope) MergeDelta(list CrlList) (RevocationView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, ok := s.issuers[list.Issuer]
	if !ok {
		s.stats.Rejected++
		return RevocationView{}, ErrNoBaseline
	}
	for _, oid := range list.CriticalExtensions {
		if !extensionKnown(oid) {
			s.stats.Rejected++
			return RevocationView{}, ErrUnknownCriticalExt
		}
	}
	if s.cfg.MaxEntries > 0 && len(list.Entries) > s.cfg.MaxEntries {
		s.stats.Rejected++
		return RevocationView{}, ErrLimitExceeded
	}
	if s.cfg.MaxDeltaChain > 0 && len(st.deltas)+1 > s.cfg.MaxDeltaChain {
		s.stats.Rejected++
		return RevocationView{}, ErrLimitExceeded
	}
	if list.Number != st.headNum+1 || list.BaseNumber != st.headNum {
		s.stats.Rejected++
		return RevocationView{}, ErrNumberMismatch
	}
	headList := st.complete
	if len(st.deltas) > 0 {
		headList = st.deltas[len(st.deltas)-1]
	}
	if list.ThisUpdate != 0 && headList.ThisUpdate != 0 && list.ThisUpdate < headList.ThisUpdate {
		s.stats.Rejected++
		return RevocationView{}, ErrInvalidList
	}
	if list.NextUpdate != 0 && list.NextUpdate <= s.now {
		s.stats.Rejected++
		return RevocationView{}, ErrViewExpired
	}

	ops := make([]plannedOp, 0, len(list.Entries))
	newScopes := make(map[string]struct{})
	for _, entry := range list.Entries {
		s.scanOps++
		scope := scopeOf(list, entry)
		newScopes[scope] = struct{}{}
		key := certIdentity{scope: scope, serial: entry.Serial}
		if entry.Reason == removeFromCRLReason {
			if _, exists := st.revoked[key]; !exists {
				s.stats.Rejected++
				return RevocationView{}, ErrRemoveWithoutBase
			}
			ops = append(ops, plannedOp{remove: true, key: key})
			continue
		}
		ops = append(ops, plannedOp{
			entry: RevokedEntry{Issuer: scope, Serial: entry.Serial, Reason: entry.Reason},
			key:   key,
		})
	}
	if s.cfg.MaxIssuers > 0 {
		projectedScopes := len(st.scopeRefs)
		for scope := range newScopes {
			if _, tracked := st.scopeRefs[scope]; !tracked {
				projectedScopes++
			}
		}
		if projectedScopes > s.cfg.MaxIssuers {
			s.stats.Rejected++
			return RevocationView{}, ErrLimitExceeded
		}
	}

	for _, op := range ops {
		if op.remove {
			st.remove(op.key)
		} else {
			st.upsert(op.entry)
		}
	}
	st.deltas = append(st.deltas, list)
	st.headNum = list.Number
	st.gen++
	numbers := make([]int, 0, len(st.deltas))
	for _, delta := range st.deltas {
		numbers = append(numbers, delta.Number)
	}
	view := st.snapshotView(list.ThisUpdate, list.NextUpdate, st.gen, numbers)
	st.view = view
	s.stats.Deltas++
	s.stats.Merges++
	return view, nil
}

// View returns the current immutable view of one issuer. The returned slices
// are read-only snapshots.
func (s *DeltaCrlScope) View(issuer string) (RevocationView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.issuers[issuer]
	if !ok {
		return RevocationView{}, false
	}
	return st.view, true
}

// Revoked reports whether one certificate is revoked in the scope of the
// given certificate issuer. A known but expired view fails closed with
// ErrViewExpired; an unknown CRL issuer reports ErrNoBaseline.
func (s *DeltaCrlScope) Revoked(issuer, certificateIssuer, serial string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.issuers[issuer]
	if !ok {
		return false, ErrNoBaseline
	}
	if st.view.ExpiresAt != 0 && s.now >= st.view.ExpiresAt {
		return false, ErrViewExpired
	}
	scope := certificateIssuer
	if scope == "" {
		scope = issuer
	}
	_, revoked := st.revoked[certIdentity{scope: scope, serial: serial}]
	return revoked, nil
}

// Entry returns the effective revocation entry of one certificate.
func (s *DeltaCrlScope) Entry(issuer, certificateIssuer, serial string) (RevokedEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.issuers[issuer]
	if !ok {
		return RevokedEntry{}, false
	}
	scope := certificateIssuer
	if scope == "" {
		scope = issuer
	}
	entry, ok := st.revoked[certIdentity{scope: scope, serial: serial}]
	return entry, ok
}

// Scopes returns the certificate issuer scopes present in one view, sorted.
func (s *DeltaCrlScope) Scopes(issuer string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.issuers[issuer]
	if !ok {
		return nil, false
	}
	scopes := append([]string(nil), st.view.Scopes...)
	return scopes, true
}

// Rebuild drops every delta and rebuilds the view from the complete list.
func (s *DeltaCrlScope) Rebuild(issuer string) (RevocationView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.issuers[issuer]
	if !ok {
		s.stats.Rejected++
		return RevocationView{}, ErrIssuerNotFound
	}

	st.deltas = nil
	st.headNum = st.complete.Number
	st.revoked = make(map[certIdentity]RevokedEntry)
	st.positions = make(map[certIdentity]int)
	st.scopeRefs = make(map[string]int)
	st.order = nil
	for _, entry := range st.complete.Entries {
		s.scanOps++
		scope := scopeOf(st.complete, entry)
		st.upsert(RevokedEntry{Issuer: scope, Serial: entry.Serial, Reason: entry.Reason})
	}
	st.gen++
	view := st.snapshotView(st.complete.ThisUpdate, st.complete.NextUpdate, st.gen, nil)
	st.view = view
	return view, nil
}

// Stats reports complete lists, deltas, rejected lists and merges.
func (s *DeltaCrlScope) Stats() CrlStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Drop removes one issuer view and its baseline.
func (s *DeltaCrlScope) Drop(issuer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.issuers[issuer]; !ok {
		return ErrIssuerNotFound
	}
	delete(s.issuers, issuer)
	return nil
}

type snapshotIssuer struct {
	Name       string    `json:"name"`
	Complete   CrlList   `json:"complete"`
	Deltas     []CrlList `json:"deltas"`
	Generation int       `json:"generation"`
}

type snapshotEnvelope struct {
	Magic   string           `json:"magic"`
	Version int              `json:"version"`
	Stats   CrlStats         `json:"stats"`
	Issuers []snapshotIssuer `json:"issuers"`
}

// Snapshot exports the complete lists, delta chains and views.
func (s *DeltaCrlScope) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	env := snapshotEnvelope{Magic: snapshotMagic, Version: 1, Stats: s.stats}
	names := make([]string, 0, len(s.issuers))
	for name := range s.issuers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		st := s.issuers[name]
		deltas := make([]CrlList, len(st.deltas))
		copy(deltas, st.deltas)
		env.Issuers = append(env.Issuers, snapshotIssuer{
			Name:       st.name,
			Complete:   st.complete,
			Deltas:     deltas,
			Generation: st.gen,
		})
	}
	data, err := json.Marshal(&env)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the store from a snapshot. Any malformed snapshot is
// rejected with ErrBadSnapshot and leaves the live store untouched.
func (s *DeltaCrlScope) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil || env.Magic != snapshotMagic || env.Version != 1 {
		return ErrBadSnapshot
	}

	next := make(map[string]*issuerState, len(env.Issuers))
	for _, si := range env.Issuers {
		if si.Name == "" || si.Complete.Issuer != si.Name {
			return ErrBadSnapshot
		}
		st := newIssuerState(si.Name, si.Complete)
		for _, entry := range si.Complete.Entries {
			scope := scopeOf(si.Complete, entry)
			st.upsert(RevokedEntry{Issuer: scope, Serial: entry.Serial, Reason: entry.Reason})
		}
		head := si.Complete.Number
		for i := range si.Deltas {
			delta := si.Deltas[i]
			if delta.Issuer != si.Name || delta.Number != head+1 || delta.BaseNumber != head {
				return ErrBadSnapshot
			}
			for _, entry := range delta.Entries {
				scope := scopeOf(delta, entry)
				if entry.Reason == removeFromCRLReason {
					st.remove(certIdentity{scope: scope, serial: entry.Serial})
				} else {
					st.upsert(RevokedEntry{Issuer: scope, Serial: entry.Serial, Reason: entry.Reason})
				}
			}
			st.deltas = append(st.deltas, delta)
			head = delta.Number
		}
		st.headNum = head
		if si.Generation > 0 {
			st.gen = si.Generation
		}
		latest := si.Complete
		numbers := make([]int, 0, len(st.deltas))
		for _, delta := range st.deltas {
			numbers = append(numbers, delta.Number)
			latest = delta
		}
		st.view = st.snapshotView(latest.ThisUpdate, latest.NextUpdate, st.gen, numbers)
		next[si.Name] = st
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.issuers = next
	s.stats = env.Stats
	return nil
}
