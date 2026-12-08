package task

import (
	"container/list"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const snapshotFormat = "gsb-idn-homograph-snapshot/v1"

type brandRecord struct {
	entry    BrandEntry
	skeleton string
}

type brandSnapshot struct {
	generation string
	records    []brandRecord
	byTLD      map[string][]brandRecord
}

type cacheEntry struct {
	key     string
	verdict Verdict
}

type labelAnalysis struct {
	raw        string
	canonical  string
	normalized string
	skeleton   string
	scripts    []string
	mixedLatin bool
	tldKey     string
}

type matchResult struct {
	brand          string
	distance       int
	candidateIndex int
	approx         bool
	mixedScript    bool
	scripts        []string
}

type editBudget struct {
	limit int
	used  int
}

type snapshotEnvelope struct {
	Format     string       `json:"format"`
	Version    int          `json:"version"`
	Generation string       `json:"generation"`
	Brands     []BrandEntry `json:"brands"`
	Stats      IdnStats     `json:"stats"`
}

// NewIdnHomographGate builds an empty gate with the given bounds.
func NewIdnHomographGate(cfg IdnConfig) *IdnHomographGate {
	return &IdnHomographGate{
		cfg:   cfg,
		cache: make(map[string]*list.Element),
		lru:   list.New(),
	}
}

// Config returns the bounds the gate was built with.
func (g *IdnHomographGate) Config() IdnConfig {
	return g.cfg
}

// Generation returns the active brand snapshot generation.
func (g *IdnHomographGate) Generation() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats reports evaluation and budget counters.
func (g *IdnHomographGate) Stats() IdnStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Normalize strips invisible format characters and folds compatibility
// forms of one segment.
func (g *IdnHomographGate) Normalize(segment string) (string, error) {
	return normalizeSegment(segment, g.cfg.MaxSegmentRunes)
}

// Skeleton maps confusable characters of one segment to their Latin skeleton.
func (g *IdnHomographGate) Skeleton(segment string) (string, error) {
	normalized, err := g.Normalize(segment)
	if err != nil {
		return "", err
	}
	return skeletonOf(normalized), nil
}

// Scripts reports the writing systems used by one segment in a fixed order.
func (g *IdnHomographGate) Scripts(segment string) ([]string, error) {
	if utf8.RuneCountInString(segment) > g.cfg.MaxSegmentRunes {
		return nil, segmentBudgetError(segment, g.cfg.MaxSegmentRunes)
	}
	return scriptsOf(segment), nil
}

// RoundTrip verifies an ACE label by decoding and canonical re-encoding.
// Ordinary labels are normalized and checked through the same codec path.
func (g *IdnHomographGate) RoundTrip(segment string) (string, error) {
	if utf8.RuneCountInString(segment) > g.cfg.MaxSegmentRunes {
		return "", segmentBudgetError(segment, g.cfg.MaxSegmentRunes)
	}
	if isACEPrefix(segment) {
		_, canonical, err := verifyPunycodeLabel(segment)
		return canonical, err
	}

	normalized, err := normalizeSegment(segment, g.cfg.MaxSegmentRunes)
	if err != nil {
		return "", err
	}
	return normalized, verifyUnicodeRoundTrip(normalized)
}

// PublishBrands validates a brand list and publishes it as a new snapshot
// generation.
func (g *IdnHomographGate) PublishBrands(entries []BrandEntry) (string, error) {
	if len(entries) == 0 {
		return "", fmt.Errorf("%w: brand list is empty", ErrInvalidRequest)
	}

	canonicalEntries := make([]BrandEntry, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for index, entry := range entries {
		brand, err := normalizeSegment(entry.Brand, unlimitedSegmentRunes)
		if err != nil {
			return "", fmt.Errorf("%w: brand %d: %v", ErrInvalidBrand, index, err)
		}
		tld, err := canonicalTLDText(entry.Tld)
		if err != nil {
			return "", fmt.Errorf("%w: tld %d: %v", ErrInvalidBrand, index, err)
		}
		if brand == "" || tld == "" {
			return "", fmt.Errorf("%w: entry %d has an empty brand or TLD", ErrInvalidBrand, index)
		}

		key := tld + "\x00" + brand
		if _, exists := seen[key]; exists {
			return "", fmt.Errorf("%w: %s/%s", ErrDuplicateBrand, brand, tld)
		}
		seen[key] = struct{}{}
		canonicalEntries = append(canonicalEntries, BrandEntry{Brand: brand, Tld: tld})
	}

	generation, err := newGeneration()
	if err != nil {
		return "", fmt.Errorf("create snapshot generation: %w", err)
	}
	snapshot := buildBrandSnapshot(generation, canonicalEntries)

	g.mu.Lock()
	defer g.mu.Unlock()
	g.generation = generation
	g.snapshot = snapshot
	g.stats.SnapshotGeneration = generation
	g.clearCacheLocked()
	return generation, nil
}

// BrandDistance compares one segment against the protected brands of one
// top level domain.
func (g *IdnHomographGate) BrandDistance(segment, tld string) (string, int, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.snapshot == nil {
		return "", 0, false, nil
	}
	tldKey, err := canonicalTLDText(tld)
	if err != nil {
		return "", 0, false, err
	}
	records := g.snapshot.byTLD[tldKey]
	if len(records) > g.cfg.MaxCandidates {
		return "", 0, false, fmt.Errorf("%w: %d candidates exceed limit %d", ErrCandidateBudget, len(records), g.cfg.MaxCandidates)
	}

	analysis, err := analyzeLabel(segment, g.cfg.MaxSegmentRunes)
	if err != nil {
		return "", 0, false, err
	}

	budget := &editBudget{limit: g.cfg.MaxEdits}
	var best *matchResult
	for index := range records {
		g.stats.CandidateChecks++
		match, compareErr := compareLabelToBrand(analysis, records[index], index, budget, g)
		if compareErr != nil {
			g.stats.BudgetRejections++
			return "", 0, false, compareErr
		}
		if match.approx && (best == nil || matchBetter(match, *best)) {
			candidate := match
			best = &candidate
		}
	}

	if best == nil {
		return "", 0, false, nil
	}
	return best.brand, best.distance, true, nil
}

// Evaluate classifies one domain against the active brand snapshot.
func (g *IdnHomographGate) Evaluate(domain string) (Verdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if element, ok := g.cache[domain]; ok {
		entry := element.Value.(cacheEntry)
		g.lru.MoveToFront(element)
		g.stats.Evaluations++
		g.stats.VerdictCacheHits++
		return cloneVerdict(entry.verdict), nil
	}

	g.stats.Evaluations++
	g.stats.VerdictCacheMisses++
	verdict, err := g.evaluateLocked(domain)
	if err != nil {
		return verdict, err
	}
	g.storeVerdictCacheLocked(domain, verdict)
	return cloneVerdict(verdict), nil
}

// VerdictOf returns the cached verdict of one domain.
func (g *IdnHomographGate) VerdictOf(domain string) (Verdict, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	element, ok := g.cache[domain]
	if !ok {
		return Verdict{}, false
	}
	entry := element.Value.(cacheEntry)
	g.lru.MoveToFront(element)
	return cloneVerdict(entry.verdict), true
}

// Snapshot exports the brand snapshot and counters.
func (g *IdnHomographGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.snapshot == nil {
		return nil, fmt.Errorf("%w: no active brand snapshot", ErrBadSnapshot)
	}
	brands := make([]BrandEntry, len(g.snapshot.records))
	for index, record := range g.snapshot.records {
		brands[index] = record.entry
	}
	envelope := snapshotEnvelope{
		Format:     snapshotFormat,
		Version:    1,
		Generation: g.generation,
		Brands:     brands,
		Stats:      g.stats,
	}
	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the brand snapshot and counter state from a snapshot.
func (g *IdnHomographGate) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", ErrBadSnapshot, err)
	}
	if envelope.Format != snapshotFormat || envelope.Version != 1 ||
		envelope.Generation == "" || len(envelope.Brands) == 0 {
		return fmt.Errorf("%w: unsupported snapshot envelope", ErrBadSnapshot)
	}
	records, byTLD, err := canonicalizeSnapshotBrands(envelope.Brands)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	stats := envelope.Stats
	stats.SnapshotGeneration = envelope.Generation
	snapshot := &brandSnapshot{
		generation: envelope.Generation,
		records:    records,
		byTLD:      byTLD,
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.snapshot = snapshot
	g.generation = envelope.Generation
	g.stats = stats
	g.clearCacheLocked()
	return nil
}

func (g *IdnHomographGate) evaluateLocked(domain string) (Verdict, error) {
	labels, err := parseDomainLabels(domain)
	if err != nil {
		g.stats.Rejected++
		return Verdict{Domain: domain, Result: ResultRejected}, err
	}
	rawSegments := cloneStrings(labels)

	analyses := make([]labelAnalysis, 0, len(labels))
	skeletonSegments := make([]string, 0, len(labels))
	for _, label := range labels {
		analysis, analyzeErr := analyzeLabel(label, g.cfg.MaxSegmentRunes)
		if analyzeErr != nil {
			verdict := Verdict{
				Domain:           domain,
				RawSegments:      rawSegments,
				SkeletonSegments: skeletonSegments,
				RoundTrip:        false,
				Result:           ResultRejected,
			}
			if errors.Is(analyzeErr, ErrSegmentBudget) {
				g.stats.BudgetRejections++
				return verdict, analyzeErr
			}
			g.stats.Rejected++
			return verdict, analyzeErr
		}
		analyses = append(analyses, analysis)
		skeletonSegments = append(skeletonSegments, analysis.skeleton)
	}

	// The label immediately before the TLD is the protected brand label in
	// the supported <brand>.<tld> shape. All labels still undergo the same
	// length, normalization and round-trip checks above.
	target := analyses[len(analyses)-2]
	tldKey := analyses[len(analyses)-1].tldKey

	var records []brandRecord
	if g.snapshot != nil {
		records = g.snapshot.byTLD[tldKey]
	}
	if len(records) > g.cfg.MaxCandidates {
		g.stats.BudgetRejections++
		return Verdict{
				Domain:           domain,
				RawSegments:      rawSegments,
				SkeletonSegments: skeletonSegments,
				Scripts:          cloneStrings(target.scripts),
				RoundTrip:        true,
				Result:           ResultRejected,
			}, fmt.Errorf("%w: %d candidate brands for TLD %q exceed limit %d",
				ErrCandidateBudget, len(records), tldKey, g.cfg.MaxCandidates)
	}

	budget := &editBudget{limit: g.cfg.MaxEdits}
	var best *matchResult
	for index := range records {
		g.stats.CandidateChecks++
		match, compareErr := compareLabelToBrand(target, records[index], index, budget, g)
		if compareErr != nil {
			g.stats.BudgetRejections++
			return Verdict{
				Domain:           domain,
				RawSegments:      rawSegments,
				SkeletonSegments: skeletonSegments,
				Scripts:          cloneStrings(target.scripts),
				MixedScript:      target.mixedLatin,
				RoundTrip:        true,
				Result:           ResultRejected,
			}, compareErr
		}
		if match.approx && (best == nil || matchBetter(match, *best)) {
			candidate := match
			best = &candidate
		}
	}

	verdict := Verdict{
		Domain:           domain,
		RawSegments:      rawSegments,
		SkeletonSegments: skeletonSegments,
		Scripts:          cloneStrings(target.scripts),
		MixedScript:      target.mixedLatin,
		RoundTrip:        true,
		Result:           ResultNormal,
	}
	if best != nil {
		verdict.Brand = best.brand
		verdict.Distance = best.distance
		verdict.BrandApprox = true
		g.stats.BrandMatches++

		// The script gate is required: a skeleton match in an entirely
		// foreign script is a legitimate foreign brand, not a Latin
		// homograph attack.
		if target.mixedLatin {
			verdict.Result = ResultHomograph
			verdict.MixedScript = true
			g.stats.Homographs++
			g.stats.MixedScriptHits++
		}
	}
	return verdict, nil
}

func (g *IdnHomographGate) clearCacheLocked() {
	g.cache = make(map[string]*list.Element)
	g.lru = list.New()
}

func (g *IdnHomographGate) storeVerdictCacheLocked(domain string, verdict Verdict) {
	if g.cache == nil || g.lru == nil {
		g.clearCacheLocked()
	}
	entry := cacheEntry{key: domain, verdict: cloneVerdict(verdict)}
	element := g.lru.PushFront(entry)
	g.cache[domain] = element

	for g.lru.Len() > maxVerdictCacheEntries {
		oldest := g.lru.Back()
		if oldest == nil {
			return
		}
		oldEntry := oldest.Value.(cacheEntry)
		g.lru.Remove(oldest)
		delete(g.cache, oldEntry.key)
	}
}

func cloneVerdict(verdict Verdict) Verdict {
	verdict.RawSegments = cloneStrings(verdict.RawSegments)
	verdict.SkeletonSegments = cloneStrings(verdict.SkeletonSegments)
	verdict.Scripts = cloneStrings(verdict.Scripts)
	return verdict
}

func newGeneration() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return "gen-" + hex.EncodeToString(random[:]), nil
}

func buildBrandSnapshot(generation string, entries []BrandEntry) *brandSnapshot {
	records := make([]brandRecord, 0, len(entries))
	byTLD := make(map[string][]brandRecord)
	for _, entry := range entries {
		records = append(records, brandRecord{
			entry:    entry,
			skeleton: skeletonOf(entry.Brand),
		})
		byTLD[entry.Tld] = append(byTLD[entry.Tld], records[len(records)-1])
	}
	return &brandSnapshot{generation: generation, records: records, byTLD: byTLD}
}

func canonicalizeSnapshotBrands(entries []BrandEntry) ([]brandRecord, map[string][]brandRecord, error) {
	records := make([]brandRecord, 0, len(entries))
	byTLD := make(map[string][]brandRecord)
	seen := make(map[string]struct{})

	for _, entry := range entries {
		brand, err := normalizeSegment(entry.Brand, unlimitedSegmentRunes)
		if err != nil {
			return nil, nil, err
		}
		tld, err := canonicalTLDText(entry.Tld)
		if err != nil {
			return nil, nil, err
		}
		if brand == "" || tld == "" {
			return nil, nil, errors.New("snapshot entry has an empty brand or TLD")
		}
		key := tld + "\x00" + brand
		if _, exists := seen[key]; exists {
			return nil, nil, fmt.Errorf("duplicate snapshot brand %s/%s", brand, tld)
		}
		seen[key] = struct{}{}

		record := brandRecord{
			entry:    BrandEntry{Brand: brand, Tld: tld},
			skeleton: skeletonOf(brand),
		}
		records = append(records, record)
		byTLD[tld] = append(byTLD[tld], record)
	}
	return records, byTLD, nil
}

func canonicalTLDText(value string) (string, error) {
	normalized, err := normalizeSegment(value, unlimitedSegmentRunes)
	if err != nil {
		return "", err
	}
	if isACEPrefix(normalized) {
		decoded, _, err := verifyPunycodeLabel(normalized)
		if err != nil {
			return "", fmt.Errorf("%w: invalid TLD punycode", ErrInvalidBrand)
		}
		normalized, err = normalizeSegment(decoded, unlimitedSegmentRunes)
		if err != nil {
			return "", err
		}
	}
	return normalized, nil
}

func analyzeLabel(raw string, maxRunes int) (labelAnalysis, error) {
	if utf8.RuneCountInString(raw) > maxRunes {
		return labelAnalysis{raw: raw}, segmentBudgetError(raw, maxRunes)
	}

	analysis := labelAnalysis{raw: raw}
	if isACEPrefix(raw) {
		decoded, canonical, err := verifyPunycodeLabel(raw)
		if err != nil {
			return analysis, err
		}
		normalized, err := normalizeSegment(decoded, maxRunes)
		if err != nil {
			return analysis, err
		}
		analysis.canonical = canonical
		analysis.normalized = normalized
		analysis.tldKey = normalized
	} else {
		normalized, err := normalizeSegment(raw, maxRunes)
		if err != nil {
			return analysis, err
		}
		if err := verifyUnicodeRoundTrip(normalized); err != nil {
			return analysis, err
		}
		analysis.canonical = normalized
		analysis.normalized = normalized
		analysis.tldKey = normalized
	}

	analysis.skeleton = skeletonOf(analysis.normalized)
	analysis.scripts = scriptsOf(analysis.normalized)
	analysis.mixedLatin = hasLatinAndForeignScript(analysis.scripts)
	return analysis, nil
}

func verifyUnicodeRoundTrip(normalized string) error {
	if !containsNonASCII(normalized) {
		return nil
	}
	encoded := encodePunycodePayload(normalized)
	decoded, err := decodePunycode(encoded)
	if err != nil || decoded != normalized {
		return fmt.Errorf("%w: Unicode label did not survive codec round trip", ErrPunycodeRoundTrip)
	}
	return nil
}

func parseDomainLabels(domain string) ([]string, error) {
	if domain == "" {
		return nil, fmt.Errorf("%w: empty domain", ErrInvalidDomain)
	}
	for _, r := range domain {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return nil, fmt.Errorf("%w: whitespace or control character", ErrInvalidDomain)
		}
	}

	labels := strings.Split(domain, ".")
	if len(labels) == 1 {
		return nil, fmt.Errorf("%w: missing TLD label", ErrInvalidDomain)
	}
	if labels[len(labels)-1] == "" {
		labels = labels[:len(labels)-1]
	}
	if len(labels) < 2 {
		return nil, fmt.Errorf("%w: missing TLD label after root dot", ErrInvalidDomain)
	}
	for _, label := range labels {
		if label == "" {
			return nil, fmt.Errorf("%w: empty label", ErrInvalidDomain)
		}
	}
	return labels, nil
}

func segmentBudgetError(segment string, maxRunes int) error {
	return fmt.Errorf("%w: segment has %d runes, limit %d",
		ErrSegmentBudget, utf8.RuneCountInString(segment), maxRunes)
}

const unlimitedSegmentRunes = int(^uint(0) >> 1)

func containsNonASCII(value string) bool {
	for _, r := range value {
		if r >= 0x80 {
			return true
		}
	}
	return false
}

func compareLabelToBrand(target labelAnalysis, record brandRecord, candidateIndex int, budget *editBudget, gate *IdnHomographGate) (matchResult, error) {
	match := matchResult{
		brand:          record.entry.Brand,
		distance:       -1,
		candidateIndex: candidateIndex,
		mixedScript:    target.mixedLatin,
		scripts:        cloneStrings(target.scripts),
	}

	if target.skeleton == record.skeleton {
		match.distance = 0
		match.approx = true
		return match, nil
	}

	targetLength := utf8.RuneCountInString(target.skeleton)
	brandLength := utf8.RuneCountInString(record.skeleton)
	lengthDifference := targetLength - brandLength
	if lengthDifference < 0 {
		lengthDifference = -lengthDifference
	}
	if lengthDifference > gate.cfg.MaxDistance {
		match.distance = lengthDifference
		match.approx = false
		return match, nil
	}

	if budget.used >= budget.limit {
		return match, fmt.Errorf("%w: allowed %d edit-distance calculations", ErrEditBudget, budget.limit)
	}
	budget.used++
	gate.stats.EditDistanceCalls++

	match.distance = levenshteinRunes(target.skeleton, record.skeleton)
	match.approx = match.distance <= gate.cfg.MaxDistance
	return match, nil
}

func matchBetter(candidate, current matchResult) bool {
	if candidate.distance != current.distance {
		return candidate.distance < current.distance
	}
	if candidate.candidateIndex != current.candidateIndex {
		return candidate.candidateIndex < current.candidateIndex
	}
	return false
}

func levenshteinRunes(left, right string) int {
	leftRunes := []rune(left)
	rightRunes := []rune(right)
	if len(leftRunes) == 0 {
		return len(rightRunes)
	}
	if len(rightRunes) == 0 {
		return len(leftRunes)
	}

	previous := make([]int, len(rightRunes)+1)
	current := make([]int, len(rightRunes)+1)
	for index := range previous {
		previous[index] = index
	}

	for leftIndex := 1; leftIndex <= len(leftRunes); leftIndex++ {
		current[0] = leftIndex
		for rightIndex := 1; rightIndex <= len(rightRunes); rightIndex++ {
			substitutionCost := 1
			if leftRunes[leftIndex-1] == rightRunes[rightIndex-1] {
				substitutionCost = 0
			}
			current[rightIndex] = min(
				previous[rightIndex]+1,
				current[rightIndex-1]+1,
				previous[rightIndex-1]+substitutionCost,
			)
		}
		previous, current = current, previous
	}
	return previous[len(rightRunes)]
}
