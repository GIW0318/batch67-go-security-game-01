package task

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig   = errors.New("invalid script gate config")
	ErrInvalidManifest = errors.New("invalid script manifest")
	ErrBadSignature    = errors.New("manifest signature does not verify")
	ErrScriptBudget    = errors.New("script budget exceeded")
	ErrUnknownPage     = errors.New("unknown payment page")
	ErrReadOnlyPage    = errors.New("page is in read-only mode")
	ErrBadSnapshot     = errors.New("bad snapshot payload")
)

const (
	// HardMaxScriptsPerPage is the absolute ceiling on pinned scripts per page.
	HardMaxScriptsPerPage = 32
	// HardMaxDigestBytes is the absolute ceiling on script content bytes digested per check.
	HardMaxDigestBytes = 65536

	defaultMaxReports = 256

	signaturePrefix = "hmac-sha256:"

	snapshotMagic   = "gsb-payment-script-gate/snapshot"
	snapshotVersion = 1

	decisionAllow = "allow"
	decisionBlock = "block"

	reasonAllowed             = "allowed"
	reasonReadOnly            = "read_only"
	reasonDigestMismatch      = "digest_mismatch"
	reasonHostNotAllowed      = "host_not_allowed"
	reasonAlgorithmNotAllowed = "algorithm_not_allowed"
	reasonNotInManifest       = "not_in_manifest"
	reasonDigestBudget        = "digest_budget"
	reasonScriptBudget        = "script_budget"
	reasonUnknownPage         = "unknown_page"
	reasonBadSignature        = "bad_signature"
)

// ScriptConfig pins payment hosts, digest algorithms and page budgets.
type ScriptConfig struct {
	PaymentHosts      []string
	AllowedAlgorithms []string
	MaxScripts        int
	MaxDigestBytes    int
	MaxReports        int
	ManifestKey       []byte
}

// ScriptEntry is one script declaration inside a signed manifest.
type ScriptEntry struct {
	ID        string
	URL       string
	Host      string
	Algorithm string
	Digest    string
	SizeBytes int
}

// ScriptManifest is a signed list of scripts for one payment page.
type ScriptManifest struct {
	PageID    string
	Scripts   []ScriptEntry
	Signature string
}

// ManifestState is a detached view of a page's frozen manifest state.
type ManifestState struct {
	PageID      string
	Generation  int64
	Frozen      bool
	ReadOnly    bool
	Verified    bool
	Reason      string
	ScriptCount int
}

// LoadResult reports what happened while loading a manifest.
type LoadResult struct {
	PageID      string
	Frozen      bool
	ReadOnly    bool
	ScriptCount int
	Reason      string
}

// ScriptCheck is the execution verdict for one script.
type ScriptCheck struct {
	PageID   string
	ScriptID string
	Host     string
	Decision string
	Reason   string
	Dynamic  bool
	Digest   string
}

// Report is one blocked execution record.
type Report struct {
	Sequence int
	PageID   string
	ScriptID string
	Host     string
	Reason   string
	Dynamic  bool
}

// ScriptStats is a cumulative counter view.
type ScriptStats struct {
	PagesLoaded    int
	ReadOnlyPages  int
	ScriptsPinned  int
	Allowed        int
	Blocked        int
	Reports        int
	ReportsDropped int
	BudgetBlocks   int
	DynamicChecked int
	PagesRemoved   int
	Restored       int
}

type frozenPage struct {
	pageID     string
	generation int64
	frozen     bool
	readOnly   bool
	verified   bool
	reason     string
	manifest   ScriptManifest
	scripts    []ScriptEntry
	byID       map[string]ScriptEntry
}

type canonicalManifest struct {
	PageID  string           `json:"page_id"`
	Scripts []canonicalEntry `json:"scripts"`
}

type canonicalEntry struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Host      string `json:"host"`
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
	SizeBytes int    `json:"size_bytes"`
}

type snapshotEnvelope struct {
	Magic     string         `json:"magic"`
	Version   int            `json:"version"`
	Counters  ScriptStats    `json:"counters"`
	ReportSeq int            `json:"report_seq"`
	Reports   []Report       `json:"reports"`
	Pages     []snapshotPage `json:"pages"`
}

type snapshotPage struct {
	PageID     string         `json:"page_id"`
	Generation int64          `json:"generation"`
	Frozen     bool           `json:"frozen"`
	ReadOnly   bool           `json:"read_only"`
	Verified   bool           `json:"verified"`
	Reason     string         `json:"reason"`
	Manifest   ScriptManifest `json:"manifest"`
}

// PaymentScriptIntegrityGate freezes a signed script list per payment page and
// re-checks digest, algorithm and source host before every execution.
type PaymentScriptIntegrityGate struct {
	mu             sync.RWMutex
	key            []byte
	allowedHosts   map[string]struct{}
	allowedAlgos   map[string]struct{}
	maxScripts     int
	maxDigestBytes int
	maxReports     int

	pages     map[string]*frozenPage
	reports   []Report
	reportSeq int
	stats     ScriptStats
}

// NewPaymentScriptIntegrityGate validates the configuration and applies the
// hard acceptance ceilings on top of the requested budgets.
func NewPaymentScriptIntegrityGate(cfg ScriptConfig) (*PaymentScriptIntegrityGate, error) {
	if len(cfg.PaymentHosts) == 0 {
		return nil, fmt.Errorf("%w: at least one payment host is required", ErrInvalidConfig)
	}
	allowedHosts := make(map[string]struct{}, len(cfg.PaymentHosts))
	for _, rawHost := range cfg.PaymentHosts {
		host := normalizeHost(rawHost)
		if host == "" {
			return nil, fmt.Errorf("%w: payment host must not be empty", ErrInvalidConfig)
		}
		allowedHosts[host] = struct{}{}
	}

	allowedAlgos := make(map[string]struct{}, len(cfg.AllowedAlgorithms))
	if len(cfg.AllowedAlgorithms) == 0 {
		allowedAlgos["sha256"] = struct{}{}
	} else {
		for _, rawAlgo := range cfg.AllowedAlgorithms {
			algo := normalizeAlgorithm(rawAlgo)
			if algo == "" {
				return nil, fmt.Errorf("%w: allowed algorithm must not be empty", ErrInvalidConfig)
			}
			allowedAlgos[algo] = struct{}{}
		}
	}

	maxScripts := cfg.MaxScripts
	switch {
	case maxScripts <= 0:
		maxScripts = HardMaxScriptsPerPage
	case maxScripts > HardMaxScriptsPerPage:
		maxScripts = HardMaxScriptsPerPage
	}

	maxDigestBytes := cfg.MaxDigestBytes
	switch {
	case maxDigestBytes <= 0:
		maxDigestBytes = HardMaxDigestBytes
	case maxDigestBytes > HardMaxDigestBytes:
		maxDigestBytes = HardMaxDigestBytes
	}

	maxReports := cfg.MaxReports
	if maxReports <= 0 {
		maxReports = defaultMaxReports
	}

	return &PaymentScriptIntegrityGate{
		key:            append([]byte(nil), cfg.ManifestKey...),
		allowedHosts:   allowedHosts,
		allowedAlgos:   allowedAlgos,
		maxScripts:     maxScripts,
		maxDigestBytes: maxDigestBytes,
		maxReports:     maxReports,
		pages:          make(map[string]*frozenPage),
	}, nil
}

// SignManifest produces the page signature over the canonical fields.
func (g *PaymentScriptIntegrityGate) SignManifest(manifest ScriptManifest) (string, error) {
	mac := hmac.New(sha256.New, g.key)
	_, _ = mac.Write(canonicalManifestBytes(manifest))
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyManifest checks the signature carried by the manifest.
func (g *PaymentScriptIntegrityGate) VerifyManifest(manifest ScriptManifest) error {
	expected, err := g.SignManifest(manifest)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	provided := strings.TrimSpace(manifest.Signature)
	if provided == "" {
		return fmt.Errorf("%w: missing signature for page %q", ErrBadSignature, manifest.PageID)
	}
	if !hmac.Equal([]byte(expected), []byte(provided)) {
		return fmt.Errorf("%w: signature mismatch for page %q", ErrBadSignature, manifest.PageID)
	}
	return nil
}

// LoadManifest verifies, freezes and pins one page's script manifest. A failed
// signature quarantines the page in read-only mode instead of failing open.
func (g *PaymentScriptIntegrityGate) LoadManifest(manifest ScriptManifest) (LoadResult, error) {
	if err := g.VerifyManifest(manifest); err != nil {
		g.quarantinePage(manifest)
		return LoadResult{PageID: manifest.PageID, ReadOnly: true, Reason: reasonBadSignature}, err
	}

	if strings.TrimSpace(manifest.PageID) == "" {
		return LoadResult{}, fmt.Errorf("%w: page id is empty", ErrInvalidManifest)
	}
	if len(manifest.Scripts) > g.maxScripts {
		g.addBudgetBlock()
		return LoadResult{
				PageID:      manifest.PageID,
				ScriptCount: len(manifest.Scripts),
				Reason:      reasonScriptBudget,
			}, fmt.Errorf("%w: page %q declares %d scripts, limit is %d",
				ErrScriptBudget, manifest.PageID, len(manifest.Scripts), g.maxScripts)
	}

	entries := append([]ScriptEntry(nil), manifest.Scripts...)
	seenIDs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.ID) == "" {
			return LoadResult{PageID: manifest.PageID}, fmt.Errorf("%w: script id is empty", ErrInvalidManifest)
		}
		if _, duplicate := seenIDs[entry.ID]; duplicate {
			return LoadResult{PageID: manifest.PageID},
				fmt.Errorf("%w: duplicate script id %q", ErrInvalidManifest, entry.ID)
		}
		seenIDs[entry.ID] = struct{}{}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].ID < entries[j].ID
	})
	byID := make(map[string]ScriptEntry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}

	g.mu.Lock()
	generation := int64(1)
	if previous := g.pages[manifest.PageID]; previous != nil {
		generation = previous.generation + 1
	}
	g.pages[manifest.PageID] = &frozenPage{
		pageID:     manifest.PageID,
		generation: generation,
		frozen:     true,
		verified:   true,
		manifest:   cloneManifest(manifest),
		scripts:    entries,
		byID:       byID,
	}
	g.stats.PagesLoaded++
	g.stats.ScriptsPinned += len(entries)
	g.mu.Unlock()

	return LoadResult{
		PageID:      manifest.PageID,
		Frozen:      true,
		ScriptCount: len(entries),
	}, nil
}

// EvaluateScript runs the digest and source checks before a static script executes.
func (g *PaymentScriptIntegrityGate) EvaluateScript(pageID string, scriptID string, sourceHost string, content []byte) (ScriptCheck, error) {
	return g.evaluate(pageID, scriptID, sourceHost, content, nil, false)
}

// CheckInsert re-checks a script inserted at run time; it inherits no trust.
func (g *PaymentScriptIntegrityGate) CheckInsert(pageID string, inserter string, script ScriptEntry, content []byte) (ScriptCheck, error) {
	_ = inserter
	return g.evaluate(pageID, script.ID, script.Host, content, &script, true)
}

// PageState returns a detached state for one page.
func (g *PaymentScriptIntegrityGate) PageState(pageID string) (ManifestState, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	page, ok := g.pages[pageID]
	if !ok {
		return ManifestState{}, false
	}
	return ManifestState{
		PageID:      page.pageID,
		Generation:  page.generation,
		Frozen:      page.frozen,
		ReadOnly:    page.readOnly,
		Verified:    page.verified,
		Reason:      page.reason,
		ScriptCount: len(page.scripts),
	}, true
}

// PinnedScripts returns the frozen scripts of one page ordered by identifier.
func (g *PaymentScriptIntegrityGate) PinnedScripts(pageID string) []ScriptEntry {
	g.mu.RLock()
	defer g.mu.RUnlock()
	page, ok := g.pages[pageID]
	if !ok || len(page.scripts) == 0 {
		return nil
	}
	pinned := make([]ScriptEntry, len(page.scripts))
	copy(pinned, page.scripts)
	return pinned
}

// Reports returns the blocked execution records in creation order.
func (g *PaymentScriptIntegrityGate) Reports() []Report {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if len(g.reports) == 0 {
		return nil
	}
	reports := make([]Report, len(g.reports))
	copy(reports, g.reports)
	return reports
}

// Stats returns cumulative counters.
func (g *PaymentScriptIntegrityGate) Stats() ScriptStats {
	g.mu.RLock()
	defer g.mu.RUnlock()
	stats := g.stats
	stats.Reports = len(g.reports)
	return stats
}

// RemovePage drops one page's frozen manifest.
func (g *PaymentScriptIntegrityGate) RemovePage(pageID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.pages[pageID]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknownPage, pageID)
	}
	delete(g.pages, pageID)
	g.stats.PagesRemoved++
	return nil
}

// Snapshot serializes page manifests, states and counters.
func (g *PaymentScriptIntegrityGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	envelope := snapshotEnvelope{
		Magic:     snapshotMagic,
		Version:   snapshotVersion,
		ReportSeq: g.reportSeq,
		Reports:   append([]Report(nil), g.reports...),
		Pages:     make([]snapshotPage, 0, len(g.pages)),
	}
	envelope.Counters = g.stats
	envelope.Counters.Reports = len(g.reports)
	for _, page := range g.pages {
		envelope.Pages = append(envelope.Pages, snapshotPage{
			PageID:     page.pageID,
			Generation: page.generation,
			Frozen:     page.frozen,
			ReadOnly:   page.readOnly,
			Verified:   page.verified,
			Reason:     page.reason,
			Manifest:   cloneManifest(page.manifest),
		})
	}
	g.mu.RUnlock()

	sort.Slice(envelope.Pages, func(i, j int) bool {
		return envelope.Pages[i].PageID < envelope.Pages[j].PageID
	})
	return json.Marshal(envelope)
}

// Restore reloads page manifests; scripts outside the snapshot stay unknown.
func (g *PaymentScriptIntegrityGate) Restore(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return fmt.Errorf("%w: unknown snapshot format", ErrBadSnapshot)
	}

	restoredPages := make(map[string]*frozenPage, len(envelope.Pages))
	maxReportSeq := envelope.ReportSeq
	for _, snapshotPage := range envelope.Pages {
		if strings.TrimSpace(snapshotPage.PageID) == "" {
			return fmt.Errorf("%w: page id is missing", ErrBadSnapshot)
		}
		if _, exists := restoredPages[snapshotPage.PageID]; exists {
			return fmt.Errorf("%w: duplicate page %q", ErrBadSnapshot, snapshotPage.PageID)
		}
		page := &frozenPage{
			pageID:     snapshotPage.PageID,
			generation: snapshotPage.Generation,
			reason:     snapshotPage.Reason,
			manifest:   cloneManifest(snapshotPage.Manifest),
			byID:       make(map[string]ScriptEntry),
		}
		if snapshotPage.Verified {
			if err := g.VerifyManifest(snapshotPage.Manifest); err != nil {
				return fmt.Errorf("%w: page %q: %v", ErrBadSnapshot, snapshotPage.PageID, err)
			}
			entries := append([]ScriptEntry(nil), snapshotPage.Manifest.Scripts...)
			sort.SliceStable(entries, func(i, j int) bool {
				return entries[i].ID < entries[j].ID
			})
			page.frozen = true
			page.verified = true
			page.scripts = entries
			for _, entry := range entries {
				page.byID[entry.ID] = entry
			}
		} else {
			page.readOnly = true
			page.frozen = false
			page.verified = false
			if page.reason == "" {
				page.reason = reasonBadSignature
			}
		}
		restoredPages[snapshotPage.PageID] = page
	}

	restoredReports := append([]Report(nil), envelope.Reports...)
	for _, report := range restoredReports {
		if report.Sequence > maxReportSeq {
			maxReportSeq = report.Sequence
		}
	}
	counters := envelope.Counters
	counters.Reports = len(restoredReports)
	counters.Restored++

	g.mu.Lock()
	g.pages = restoredPages
	g.reports = restoredReports
	g.reportSeq = maxReportSeq
	g.stats = counters
	g.mu.Unlock()
	return nil
}

func (g *PaymentScriptIntegrityGate) evaluate(pageID string, scriptID string, sourceHost string, content []byte, inserted *ScriptEntry, dynamic bool) (ScriptCheck, error) {
	check := ScriptCheck{
		PageID:   pageID,
		ScriptID: scriptID,
		Host:     sourceHost,
		Dynamic:  dynamic,
	}

	if dynamic {
		g.mu.Lock()
		g.stats.DynamicChecked++
		g.mu.Unlock()
	}

	page := g.lookupPage(pageID)
	if page == nil {
		check.Decision = decisionBlock
		check.Reason = reasonUnknownPage
		return check, ErrUnknownPage
	}

	if page.readOnly || !page.verified || !page.frozen {
		check.Decision = decisionBlock
		check.Reason = reasonReadOnly
		g.recordBlock(check)
		return check, ErrReadOnlyPage
	}

	pinned, found := page.byID[scriptID]
	if !found {
		check.Decision = decisionBlock
		check.Reason = reasonNotInManifest
		g.recordBlock(check)
		return check, nil
	}

	if len(content) > g.maxDigestBytes {
		check.Decision = decisionBlock
		check.Reason = reasonDigestBudget
		check.Digest = pinned.Digest
		g.recordBlock(check)
		return check, nil
	}

	effectiveHost := sourceHost
	if inserted != nil {
		if !algorithmsEqual(inserted.Algorithm, pinned.Algorithm) {
			check.Decision = decisionBlock
			check.Reason = reasonAlgorithmNotAllowed
			check.Digest = pinned.Digest
			g.recordBlock(check)
			return check, nil
		}
		if !digestsEqual(inserted.Digest, pinned.Digest) {
			check.Decision = decisionBlock
			check.Reason = reasonDigestMismatch
			check.Digest = pinned.Digest
			g.recordBlock(check)
			return check, nil
		}
		effectiveHost = inserted.Host
		check.Host = effectiveHost
	}

	normalizedAlgorithm := normalizeAlgorithm(pinned.Algorithm)
	if _, allowed := g.allowedAlgos[normalizedAlgorithm]; !allowed {
		check.Decision = decisionBlock
		check.Reason = reasonAlgorithmNotAllowed
		check.Digest = pinned.Digest
		g.recordBlock(check)
		return check, nil
	}
	hasher, err := newDigestHasher(normalizedAlgorithm)
	if err != nil {
		check.Decision = decisionBlock
		check.Reason = reasonAlgorithmNotAllowed
		check.Digest = pinned.Digest
		g.recordBlock(check)
		return check, nil
	}
	_, _ = hasher.Write(content)
	actualDigest := hex.EncodeToString(hasher.Sum(nil))
	check.Digest = actualDigest

	if !digestsEqual(actualDigest, pinned.Digest) {
		check.Decision = decisionBlock
		check.Reason = reasonDigestMismatch
		g.recordBlock(check)
		return check, nil
	}

	if !g.hostAllowed(effectiveHost) {
		check.Decision = decisionBlock
		check.Reason = reasonHostNotAllowed
		g.recordBlock(check)
		return check, nil
	}
	if pinned.Host != "" && !hostsEqual(effectiveHost, pinned.Host) {
		check.Decision = decisionBlock
		check.Reason = reasonHostNotAllowed
		g.recordBlock(check)
		return check, nil
	}

	check.Decision = decisionAllow
	check.Reason = reasonAllowed
	g.recordAllow()
	return check, nil
}

func (g *PaymentScriptIntegrityGate) lookupPage(pageID string) *frozenPage {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.pages[pageID]
}

func (g *PaymentScriptIntegrityGate) quarantinePage(manifest ScriptManifest) {
	g.mu.Lock()
	defer g.mu.Unlock()
	generation := int64(1)
	if previous := g.pages[manifest.PageID]; previous != nil {
		generation = previous.generation + 1
	}
	g.pages[manifest.PageID] = &frozenPage{
		pageID:     manifest.PageID,
		generation: generation,
		readOnly:   true,
		verified:   false,
		frozen:     false,
		reason:     reasonBadSignature,
		manifest:   cloneManifest(manifest),
		byID:       make(map[string]ScriptEntry),
	}
	g.stats.ReadOnlyPages++
}

func (g *PaymentScriptIntegrityGate) recordAllow() {
	g.mu.Lock()
	g.stats.Allowed++
	g.mu.Unlock()
}

func (g *PaymentScriptIntegrityGate) recordBlock(check ScriptCheck) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats.Blocked++
	if check.Reason == reasonDigestBudget {
		g.stats.BudgetBlocks++
	}
	g.reportSeq++
	record := Report{
		Sequence: g.reportSeq,
		PageID:   check.PageID,
		ScriptID: check.ScriptID,
		Host:     check.Host,
		Reason:   check.Reason,
		Dynamic:  check.Dynamic,
	}
	if g.maxReports > 0 && len(g.reports) >= g.maxReports {
		g.stats.ReportsDropped++
		return
	}
	g.reports = append(g.reports, record)
}

func (g *PaymentScriptIntegrityGate) addBudgetBlock() {
	g.mu.Lock()
	g.stats.BudgetBlocks++
	g.mu.Unlock()
}

func cloneManifest(manifest ScriptManifest) ScriptManifest {
	clone := manifest
	if manifest.Scripts != nil {
		clone.Scripts = append([]ScriptEntry(nil), manifest.Scripts...)
	}
	return clone
}

func canonicalManifestBytes(manifest ScriptManifest) []byte {
	canonical := canonicalManifest{
		PageID:  manifest.PageID,
		Scripts: make([]canonicalEntry, 0, len(manifest.Scripts)),
	}
	for _, entry := range manifest.Scripts {
		canonical.Scripts = append(canonical.Scripts, canonicalEntry{
			ID:        entry.ID,
			URL:       entry.URL,
			Host:      entry.Host,
			Algorithm: entry.Algorithm,
			Digest:    entry.Digest,
			SizeBytes: entry.SizeBytes,
		})
	}
	data, _ := json.Marshal(canonical)
	return data
}

func normalizeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if host == "" {
		return ""
	}
	if index := strings.Index(host, "://"); index >= 0 {
		host = host[index+3:]
	}
	if index := strings.IndexAny(host, "/?#"); index >= 0 {
		host = host[:index]
	}
	if index := strings.LastIndex(host, "@"); index >= 0 {
		host = host[index+1:]
	}
	if strings.HasPrefix(host, "[") {
		if index := strings.Index(host, "]"); index >= 0 {
			host = host[1:index]
		}
	} else if index := strings.LastIndex(host, ":"); index >= 0 {
		port := host[index+1:]
		if port != "" && allDigits(port) {
			host = host[:index]
		}
	}
	host = strings.ToLower(host)
	return strings.TrimSuffix(host, ".")
}

func allDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (g *PaymentScriptIntegrityGate) hostAllowed(host string) bool {
	_, ok := g.allowedHosts[normalizeHost(host)]
	return ok
}

func hostsEqual(first, second string) bool {
	return normalizeHost(first) == normalizeHost(second)
}

func normalizeAlgorithm(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func algorithmsEqual(first, second string) bool {
	return normalizeAlgorithm(first) == normalizeAlgorithm(second)
}

func digestsEqual(first, second string) bool {
	return strings.EqualFold(strings.TrimSpace(first), strings.TrimSpace(second))
}

func newDigestHasher(algorithm string) (hash.Hash, error) {
	switch algorithm {
	case "sha256", "sha-256":
		return sha256.New(), nil
	case "sha1", "sha-1":
		return sha1.New(), nil
	case "sha384", "sha-384":
		return sha512.New384(), nil
	case "sha512", "sha-512":
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("unsupported digest algorithm %q", algorithm)
	}
}
