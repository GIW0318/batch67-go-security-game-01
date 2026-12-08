package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidConfig   = errors.New("invalid script gate config")
	ErrInvalidManifest = errors.New("invalid script manifest")
	ErrBadSignature    = errors.New("manifest signature does not verify")
	ErrScriptBudget    = errors.New("script budget exceeded")
	ErrUnknownPage     = errors.New("unknown payment page")
	ErrReadOnlyPage    = errors.New("page is in read-only mode")
	ErrBadSnapshot     = errors.New("bad snapshot payload")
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

// PaymentScriptIntegrityGate freezes a signed script list per payment page and
// re-checks digest, algorithm and source host before every execution.
type PaymentScriptIntegrityGate struct{}

// NewPaymentScriptIntegrityGate validates the configuration.
func NewPaymentScriptIntegrityGate(cfg ScriptConfig) (*PaymentScriptIntegrityGate, error) {
	return nil, errNotImplemented
}

// SignManifest produces the page signature over the canonical fields.
func (g *PaymentScriptIntegrityGate) SignManifest(manifest ScriptManifest) (string, error) {
	return "", errNotImplemented
}

// VerifyManifest checks the signature carried by the manifest.
func (g *PaymentScriptIntegrityGate) VerifyManifest(manifest ScriptManifest) error {
	return errNotImplemented
}

// LoadManifest verifies, freezes and pins one page's script manifest.
func (g *PaymentScriptIntegrityGate) LoadManifest(manifest ScriptManifest) (LoadResult, error) {
	return LoadResult{}, errNotImplemented
}

// EvaluateScript runs the digest and source checks before a static script executes.
func (g *PaymentScriptIntegrityGate) EvaluateScript(pageID string, scriptID string, sourceHost string, content []byte) (ScriptCheck, error) {
	return ScriptCheck{}, errNotImplemented
}

// CheckInsert re-checks a script inserted at run time; it inherits no trust.
func (g *PaymentScriptIntegrityGate) CheckInsert(pageID string, inserter string, script ScriptEntry, content []byte) (ScriptCheck, error) {
	return ScriptCheck{}, errNotImplemented
}

// PageState returns a detached state for one page.
func (g *PaymentScriptIntegrityGate) PageState(pageID string) (ManifestState, bool) {
	return ManifestState{}, false
}

// PinnedScripts returns the frozen scripts of one page ordered by identifier.
func (g *PaymentScriptIntegrityGate) PinnedScripts(pageID string) []ScriptEntry {
	return nil
}

// Reports returns the blocked execution records in creation order.
func (g *PaymentScriptIntegrityGate) Reports() []Report {
	return nil
}

// RemovePage drops one page's frozen manifest.
func (g *PaymentScriptIntegrityGate) RemovePage(pageID string) error {
	return errNotImplemented
}

// Stats returns cumulative counters.
func (g *PaymentScriptIntegrityGate) Stats() ScriptStats {
	return ScriptStats{}
}

// Snapshot serializes page manifests, states and counters.
func (g *PaymentScriptIntegrityGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads page manifests; scripts outside the snapshot stay unknown.
func (g *PaymentScriptIntegrityGate) Restore(data []byte) error {
	return errNotImplemented
}
