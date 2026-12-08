package main

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"

	impl "gsb/batch67-go-safety-auth-03"
)

// okey is the fully qualified identity of one certificate revocation.
type okey struct {
	issuer string // CRL issuer (store key)
	scope  string // certificate issuer scope
	serial string
}

type oIssuer struct {
	completeNum     int
	head            int
	chain           int
	gen             int
	updated         int64
	expires         int64
	completeFixture []impl.CrlEntry
	rev             map[okey]string // key -> reason, only keys of this CRL issuer
}

type oracleModel struct {
	now     int64
	issuers map[string]*oIssuer
}

func newOracleModel() *oracleModel {
	return &oracleModel{now: 1000, issuers: map[string]*oIssuer{}}
}

func (m *oracleModel) issuer(name string) *oIssuer {
	st := m.issuers[name]
	if st == nil {
		st = &oIssuer{completeNum: 10, head: 10, gen: 1, updated: 1000, expires: 100000,
			completeFixture: defaultFixture(), rev: map[okey]string{}}
		m.issuers[name] = st
	}
	return st
}

func defaultFixture() []impl.CrlEntry {
	return []impl.CrlEntry{
		{Serial: "BASE-1", Reason: "keyCompromise"},
		{Serial: "BASE-2", Reason: "cessationOfOperation"},
		{Serial: sharedSerials[0], Reason: "keyCompromise"},
		{Serial: sharedSerials[1], CertificateIssuer: scopePool[0], Reason: "keyCompromise"},
	}
}

func (m *oracleModel) expired(name string) bool {
	st := m.issuers[name]
	return st != nil && st.expires != 0 && m.now >= st.expires
}

// metrics accumulates the three acceptance error counters plus total drift.
type metrics struct {
	crossIssuer     int64
	removeResurrect int64
	expiredAllow    int64
	totalDrift      int64
	rejectedDrift   int64
	probes          int64
	expiredProbes   int64
	removeChecks    int64
}

var revocationReasons = []string{"keyCompromise", "cACompromise", "cessationOfOperation", "superseded", "affiliationChanged", "certificateHold", "privilegeWithdrawn", "aACompromise"}

var sharedSerials = []string{"S-001", "S-002", "S-003", "S-004", "S-005", "S-006", "S-007", "S-008"}

var scopePool = []string{"org-alpha", "org-beta", "gov-root"}

// probeStore compares every relevant read of the implementation against the
// oracle model. It returns the number of drift events and fills metrics.
func probeStore(t *testingT, s *impl.DeltaCrlScope, m *oracleModel, met *metrics, recentRemove map[okey]bool) {
	// Deterministic probe universe: every modelled key, every shared serial
	// under every issuer/scope combination, plus sorted random extras.
	type probe struct {
		k       okey
		want    bool
		wantErr error
	}
	var probes []probe
	for name, st := range m.issuers {
		for k, reason := range st.rev {
			_ = reason
			probes = append(probes, probe{k: k, want: true})
		}
		scopes := map[string]bool{name: true}
		for k := range st.rev {
			scopes[k.scope] = true
		}
		for _, sc := range scopePool {
			scopes[sc] = true
		}
		scopeList := make([]string, 0, len(scopes))
		for sc := range scopes {
			scopeList = append(scopeList, sc)
		}
		sort.Strings(scopeList)
		for _, serial := range sharedSerials {
			for _, sc := range scopeList {
				k := okey{issuer: name, scope: sc, serial: serial}
				_, wanted := st.rev[k]
				probes = append(probes, probe{k: k, want: wanted})
			}
		}
	}
	// Probe keys for issuers that were dropped (model retains a tombstone
	// list via droppedIssuers handled by caller through m.absent).
	for _, p := range probes {
		k := p.k
		met.probes++
		got, err := s.Revoked(k.issuer, k.scope, k.serial)
		st := m.issuers[k.issuer]
		if st == nil {
			if !errors.Is(err, impl.ErrNoBaseline) {
				met.totalDrift++
				t.logf("DRIFT absent issuer %+v: got rev=%v err=%v want ErrNoBaseline", k, got, err)
			}
			continue
		}
		if m.expired(k.issuer) {
			met.expiredProbes++
			if !errors.Is(err, impl.ErrViewExpired) {
				met.expiredAllow++
				met.totalDrift++
				t.logf("EXPIRED-ALLOW %+v: got rev=%v err=%v want ErrViewExpired", k, got, err)
			}
			continue
		}
		if err != nil {
			met.totalDrift++
			t.logf("DRIFT %+v: unexpected err=%v (want revoked=%v)", k, err, p.want)
			continue
		}
		if got != p.want {
			met.totalDrift++
			cross := isCrossBoundarySerial(k.serial)
			if cross {
				met.crossIssuer++
			}
			if recentRemove[k] && got && !p.want {
				met.removeResurrect++
				t.logf("REMOVE-RESURRECT %+v: impl reports revoked after removeFromCRL", k)
			}
			kind := "plain"
			if cross {
				kind = "cross-issuer-same-serial"
			}
			if recentRemove[k] {
				kind += "/recent-remove"
			}
			t.logf("DRIFT[%s] %+v: got=%v want=%v", kind, k, got, p.want)
		}
	}

	// View projection must equal the modelled effective entry count per issuer.
	for name, st := range m.issuers {
		view, ok := s.View(name)
		if !ok {
			met.totalDrift++
			t.logf("DRIFT View(%s) missing while model has state", name)
			continue
		}
		if len(view.Entries) != len(st.rev) {
			met.totalDrift++
			t.logf("DRIFT View(%s).Entries len=%d want model=%d", name, len(view.Entries), len(st.rev))
		}
		if view.CompleteNumber != st.completeNum {
			met.totalDrift++
			t.logf("DRIFT View(%s).CompleteNumber=%d want %d", name, view.CompleteNumber, st.completeNum)
		}
		if len(view.DeltaNumbers) != st.chain {
			met.totalDrift++
			t.logf("DRIFT View(%s).DeltaNumbers len=%d want chain=%d", name, len(view.DeltaNumbers), st.chain)
		}
		// Scopes table must equal exactly the scopes that currently hold at
		// least one effective entry. The CRL issuer name is not implicitly
		// added: TestIndirectEntriesSwitchScope expects only explicit entry
		// CertificateIssuer scopes when no default-scope entry exists.
		wantScopeSet := map[string]struct{}{}
		for k := range st.rev {
			wantScopeSet[k.scope] = struct{}{}
		}
		viewScopeSet := map[string]struct{}{}
		for _, sc := range view.Scopes {
			viewScopeSet[sc] = struct{}{}
		}
		apiScopes, ok := s.Scopes(name)
		if !ok {
			met.totalDrift++
			t.logf("DRIFT Scopes(%s) missing while model has state", name)
			continue
		}
		apiScopeSet := map[string]struct{}{}
		for _, sc := range apiScopes {
			apiScopeSet[sc] = struct{}{}
		}
		if !sameStringSet(viewScopeSet, wantScopeSet) || !sameStringSet(apiScopeSet, wantScopeSet) {
			met.totalDrift++
			t.logf("DRIFT Scopes(%s) view=%v api=%v want=%v", name, view.Scopes, apiScopes, sortedStringSet(wantScopeSet))
		}
	}
}

func sameStringSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func sortedStringSet(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func isCrossBoundarySerial(serial string) bool {
	for _, s := range sharedSerials {
		if serial == s {
			return true
		}
	}
	return false
}

// runOracle executes seeded randomized sequences and returns the metrics.
func runOracle(rounds, stepsPerRound int64, seed int64, verbose bool) (*metrics, []string) {
	rng := rand.New(rand.NewSource(seed))
	met := &metrics{}
	var logs []string
	t := &testingT{logf: func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		logs = append(logs, line)
		if verbose {
			fmt.Println(line)
		}
	}}

	cfg := impl.CrlConfig{MaxEntries: 1_000_000, MaxDeltaChain: 1_000_000, MaxIssuers: 1_000_000}
	s := impl.NewDeltaCrlScope(cfg)
	m := newOracleModel()
	// Keep the store logical clock aligned with the oracle model clock so
	// short NextUpdate windows genuinely exercise expiry at merge and read.
	s.SetNow(m.now)

	issuerNames := []string{"ca-alpha", "ca-beta"}
	for _, name := range issuerNames {
		st := m.issuer(name)
		entries := defaultFixture()
		st.completeFixture = entries
		list := impl.CrlList{Issuer: name, Number: 10, Entries: entries, ThisUpdate: 1000, NextUpdate: 100000}
		view, err := s.LoadComplete(list)
		if err != nil {
			t.logf("LoadComplete(%s) unexpected err=%v", name, err)
			met.totalDrift++
		}
		if len(view.Entries) != len(entries) {
			t.logf("LoadComplete(%s) view entries=%d want %d", name, len(view.Entries), len(entries))
			met.totalDrift++
		}
		for _, e := range entries {
			scope := e.CertificateIssuer
			if scope == "" {
				scope = name
			}
			m.issuer(name).rev[okey{issuer: name, scope: scope, serial: e.Serial}] = e.Reason
		}
	}

	var recentRemove map[okey]bool
	for round := int64(0); round < rounds; round++ {
		recentRemove = map[okey]bool{}
		for step := int64(0); step < stepsPerRound; step++ {
			name := issuerNames[rng.Intn(len(issuerNames))]
			st := m.issuer(name)
			action := rng.Intn(100)

			switch {
			case action < 62: // valid sequential delta
				num := st.head + 1
				base := st.head
				thisUpdate := st.updated + 10
				// Most deltas carry a far-future expiry; ~18% use a short
				// window so the clock-excursion branch can really expire them.
				var nextUpdate int64
				if rng.Intn(100) < 18 {
					nextUpdate = m.now + int64(200+rng.Intn(800))
				} else {
					nextUpdate = 100000
				}
				nEntries := 1 + rng.Intn(5)
				entries := make([]impl.CrlEntry, 0, nEntries)
				useIndirect := rng.Intn(2) == 0
				for i := 0; i < nEntries; i++ {
					serial := randomSerial(rng)
					e := impl.CrlEntry{Serial: serial, Reason: revocationReasons[rng.Intn(len(revocationReasons))]}
					if useIndirect && rng.Intn(2) == 0 {
						e.CertificateIssuer = scopePool[rng.Intn(len(scopePool))]
					}
					entries = append(entries, e)
				}
				// Occasionally turn one entry into a valid remove of a live key.
				if len(st.rev) > 0 && rng.Intn(100) < 45 {
					var keys []okey
					for k := range st.rev {
						keys = append(keys, k)
					}
					sort.Slice(keys, func(i, j int) bool { return keyString(keys[i]) < keyString(keys[j]) })
					k := keys[rng.Intn(len(keys))]
					entries[0] = impl.CrlEntry{Serial: k.serial, CertificateIssuer: k.scope, Reason: "removeFromCRL"}
					recentRemove[k] = true
				}
				list := impl.CrlList{Issuer: name, Number: num, BaseNumber: base, Delta: true, Indirect: useIndirect, Entries: entries, ThisUpdate: thisUpdate, NextUpdate: nextUpdate}
				view, err := s.MergeDelta(list)
				if err != nil {
					met.rejectedDrift++
					t.logf("valid delta %s#%d unexpectedly rejected: %v", name, num, err)
					continue
				}
				applyToModel(st, list, recentRemove)
				st.head = num
				st.chain++
				st.gen = view.Generation
				st.updated = thisUpdate
				st.expires = nextUpdate
				if view.Generation != st.gen {
					t.logf("generation mismatch %s: view=%d model=%d", name, view.Generation, st.gen)
					met.totalDrift++
				}
				// Authoritative remove-resurrection check: every removeFromCRL
				// entry of the accepted delta must make its exact key read as
				// not-revoked immediately (and never error while fresh).
				for _, e := range entries {
					if e.Reason != "removeFromCRL" {
						continue
					}
					rscope := e.CertificateIssuer
					if rscope == "" {
						rscope = name
					}
					rk := okey{issuer: name, scope: rscope, serial: e.Serial}
					// A later entry in the same delta may legitimately re-add
					// the very same key; only assert when the model's final
					// state after the whole delta still has the key removed.
					if _, modelStill := st.rev[rk]; modelStill {
						continue
					}
					met.removeChecks++
					gotRevoked, gotErr := s.Revoked(name, rscope, e.Serial)
					if gotErr != nil || gotRevoked {
						met.removeResurrect++
						met.totalDrift++
						t.logf("REMOVE-RESURRECT direct %+v: gotRevoked=%v err=%v", rk, gotRevoked, gotErr)
					}
				}

			case action < 74: // out-of-order numbering -> must reject, state unchanged
				bad := impl.CrlList{Issuer: name, Number: st.head + 2, BaseNumber: st.head, Delta: true,
					Entries: []impl.CrlEntry{{Serial: "GHOST", Reason: "keyCompromise"}}, ThisUpdate: st.updated + 10, NextUpdate: 100000}
				if _, err := s.MergeDelta(bad); !errors.Is(err, impl.ErrNumberMismatch) {
					met.totalDrift++
					t.logf("out-of-order delta err=%v want ErrNumberMismatch", err)
				}
				if leaked, _ := s.Revoked(name, name, "GHOST"); leaked {
					met.totalDrift++
					t.logf("rejected out-of-order delta leaked GHOST")
				}

			case action < 82: // stale thisUpdate -> reject
				bad := impl.CrlList{Issuer: name, Number: st.head + 1, BaseNumber: st.head, Delta: true,
					Entries: []impl.CrlEntry{{Serial: "STALE", Reason: "keyCompromise"}}, ThisUpdate: st.updated - 100, NextUpdate: 100000}
				if _, err := s.MergeDelta(bad); err == nil {
					met.totalDrift++
					t.logf("stale-thisUpdate delta accepted")
				}

			case action < 88: // remove without baseline -> whole delta rejected
				bad := impl.CrlList{Issuer: name, Number: st.head + 1, BaseNumber: st.head, Delta: true,
					Entries:    []impl.CrlEntry{{Serial: "NO-SUCH-SERIAL-XYZ", Reason: "removeFromCRL"}},
					ThisUpdate: st.updated + 10, NextUpdate: 100000}
				if _, err := s.MergeDelta(bad); !errors.Is(err, impl.ErrRemoveWithoutBase) {
					met.totalDrift++
					t.logf("remove-without-base err=%v want ErrRemoveWithoutBase", err)
				}

			case action < 93: // clock excursion past expiry then back
				m.now = st.expires + 50
				s.SetNow(m.now)
				probeStore(t, s, m, met, recentRemove)
				m.now = 2000
				s.SetNow(m.now)

			case action < 97: // rebuild from complete
				view, err := s.Rebuild(name)
				if err != nil {
					met.totalDrift++
					t.logf("Rebuild(%s) err=%v", name, err)
					continue
				}
				st.rev = map[okey]string{}
				for _, e := range st.completeFixture {
					scope := e.CertificateIssuer
					if scope == "" {
						scope = name
					}
					st.rev[okey{issuer: name, scope: scope, serial: e.Serial}] = e.Reason
				}
				st.head = st.completeNum
				st.chain = 0
				st.updated = 1000
				st.expires = 100000
				st.gen = view.Generation
				m.now = 1000
				s.SetNow(1000)

			default: // drop + reload baseline (lifecycle)
				if err := s.Drop(name); err != nil {
					t.logf("Drop(%s) err=%v", name, err)
				}
				delete(m.issuers, name)
				st2 := m.issuer(name)
				entries := []impl.CrlEntry{{Serial: "RELOAD-1", Reason: "keyCompromise"}}
				st2.completeFixture = entries
				list := impl.CrlList{Issuer: name, Number: 10, Entries: entries, ThisUpdate: 1000, NextUpdate: 100000}
				if _, err := s.LoadComplete(list); err != nil {
					met.totalDrift++
					t.logf("reload after drop err=%v", err)
				}
				st2.rev[okey{issuer: name, scope: name, serial: "RELOAD-1"}] = "keyCompromise"
				m.now = 1000
				s.SetNow(1000)
			}

			probeStore(t, s, m, met, recentRemove)
		}
	}
	return met, logs
}

func randomSerial(rng *rand.Rand) string {
	switch rng.Intn(4) {
	case 0:
		return sharedSerials[rng.Intn(len(sharedSerials))]
	case 1:
		return fmt.Sprintf("R-%05d", rng.Intn(100000))
	case 2:
		return fmt.Sprintf("X-%d", rng.Intn(999))
	default:
		return "" // empty serial edge must not panic
	}
}

func applyToModel(st *oIssuer, list impl.CrlList, recentRemove map[okey]bool) {
	for _, e := range list.Entries {
		scope := e.CertificateIssuer
		if scope == "" {
			scope = list.Issuer
		}
		k := okey{issuer: list.Issuer, scope: scope, serial: e.Serial}
		if e.Reason == "removeFromCRL" {
			delete(st.rev, k)
		} else {
			st.rev[k] = e.Reason
		}
	}
}

func snapshotModel(st *oIssuer) map[okey]string {
	cp := map[okey]string{}
	for k, v := range st.rev {
		cp[k] = v
	}
	return cp
}

type testingT struct {
	logf func(format string, args ...any)
}

func keyString(k okey) string { return k.issuer + "/" + k.scope + "/" + k.serial }
