package acceptance_test

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-sys-02"
)

const (
	accCamera      = "kTCCServiceCamera"
	accMicrophone  = "kTCCServiceMicrophone"
	accChatPath    = "/Applications/Chat.app/Contents/MacOS/Chat"
	accMailPath    = "/Applications/Mail.app/Contents/MacOS/Mail"
	accBrowserPath = "/Applications/Browser.app/Contents/MacOS/Browser"
	accLaunchdPath = "/bin/launchd"
	accZshPath     = "/bin/zsh"
	accFishPath    = "/usr/bin/fish"
	accSSHPath     = "/usr/bin/ssh"
)

var accRequirements = []impl.CodeRequirement{
	{TeamID: "TEAM-CHAT", SigningID: "com.example.chat", RequirementHash: "hash-chat-1"},
	{TeamID: "TEAM-CHAT", SigningID: "com.example.chat", RequirementHash: "hash-chat-2"},
	{TeamID: "TEAM-CHAT", SigningID: "com.example.chat", RequirementHash: "hash-chat-3"},
	{TeamID: "TEAM-OTHER", SigningID: "com.example.chat", RequirementHash: "hash-team-change"},
	{TeamID: "TEAM-MAIL", SigningID: "com.example.mail", RequirementHash: "hash-mail-1"},
}

var accServices = []string{accCamera, accMicrophone}
var accPaths = []string{accChatPath, accMailPath, accBrowserPath}
var accResponsiblePaths = []string{accLaunchdPath, accZshPath, accFishPath, accSSHPath}

type accOracleKey struct {
	Service     string
	Path        string
	Responsible string
	AuditToken  string
}

type accOracle struct {
	Known     map[accOracleKey]bool
	Revoked   map[accOracleKey]bool
	Bound     map[accOracleKey]impl.CodeRequirement
	Decisions map[accOracleKey]map[impl.CodeRequirement]string
}

func newAccOracle() *accOracle {
	return &accOracle{
		Known:     make(map[accOracleKey]bool),
		Revoked:   make(map[accOracleKey]bool),
		Bound:     make(map[accOracleKey]impl.CodeRequirement),
		Decisions: make(map[accOracleKey]map[impl.CodeRequirement]string),
	}
}

func accKey(service, path, responsiblePath, token string) impl.RecordKey {
	return impl.RecordKey{
		Service: service,
		Path:    path,
		Responsible: impl.ResponsibleProcess{
			Path:       responsiblePath,
			AuditToken: token,
		},
	}
}

func accRequest(service, path string, requirement impl.CodeRequirement, responsiblePath, token string) impl.AccessRequest {
	return impl.AccessRequest{
		Service: service,
		Subject: impl.SubjectIdentity{
			Path:        path,
			Requirement: requirement,
			Responsible: impl.ResponsibleProcess{
				Path:       responsiblePath,
				AuditToken: token,
			},
		},
	}
}

func accOracleKeyFromRecordKey(key impl.RecordKey) accOracleKey {
	return accOracleKey{
		Service:     key.Service,
		Path:        key.Path,
		Responsible: key.Responsible.Path,
		AuditToken:  key.Responsible.AuditToken,
	}
}

func (o *accOracle) grant(key accOracleKey, requirement impl.CodeRequirement) {
	o.Revoked[key] = false
	o.Bound[key] = requirement
	if o.Decisions[key] == nil {
		o.Decisions[key] = make(map[impl.CodeRequirement]string)
	}
	o.Decisions[key][requirement] = impl.DecisionAllowed
}

func (o *accOracle) deny(key accOracleKey, requirement impl.CodeRequirement) {
	if o.Decisions[key] == nil {
		o.Decisions[key] = make(map[impl.CodeRequirement]string)
	}
	o.Decisions[key][requirement] = impl.DecisionDenied
}

func (o *accOracle) revoke(key accOracleKey) {
	o.Revoked[key] = true
}

func (o *accOracle) allows(key accOracleKey, requirement impl.CodeRequirement) bool {
	if o.Revoked[key] || o.Bound[key] != requirement {
		return false
	}
	return o.Decisions[key][requirement] == impl.DecisionAllowed
}

func accMixedConfig() impl.ConsentConfig {
	return impl.ConsentConfig{
		MaxPending:       1024,
		MaxRecords:       4096,
		SuppressTicks:    24,
		MaxSuppressTicks: 240,
	}
}

func newAccDefaultGate() *impl.MacosTccConsentGate {
	return impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending:       4,
		MaxRecords:       8,
		SuppressTicks:    100,
		MaxSuppressTicks: 1000,
	})
}

func TestAcceptanceMixed100kZeroFalseAllow(t *testing.T) {
	const totalRequests = 100_000

	gate := impl.NewMacosTccConsentGate(accMixedConfig())
	oracle := newAccOracle()
	rng := rand.New(rand.NewSource(7430202))

	var tick int64
	var falseAllows, missedAllows int64
	var allowedCount, pendingCount, deniedCount, promptedCount int64
	var changedCount, responsibleCount, revokedCount, suppressedCount, rematchedCount int64
	var firstViolation string

	for iteration := 0; iteration < totalRequests; iteration++ {
		tick += int64(rng.Intn(7))
		if err := gate.AdvanceTo(tick); err != nil {
			t.Fatalf("AdvanceTo(%d) failed: %v", tick, err)
		}

		service := accServices[rng.Intn(len(accServices))]
		path := accPaths[rng.Intn(len(accPaths))]
		responsiblePath := accResponsiblePaths[rng.Intn(len(accResponsiblePaths))]
		token := fmt.Sprintf("token-%04d", rng.Intn(24))
		requirement := accRequirements[rng.Intn(len(accRequirements))]

		recordKey := accKey(service, path, responsiblePath, token)
		oracleKey := accOracleKeyFromRecordKey(recordKey)

		if oracle.Known[oracleKey] && rng.Intn(100) < 42 {
			switch rng.Intn(4) {
			case 0:
				if _, err := gate.Grant(recordKey, requirement); err != nil {
					t.Fatalf("Grant iteration %d failed: %v", iteration, err)
				}
				oracle.grant(oracleKey, requirement)
			case 1:
				if _, err := gate.Deny(recordKey, requirement); err != nil {
					t.Fatalf("Deny iteration %d failed: %v", iteration, err)
				}
				oracle.deny(oracleKey, requirement)
			case 2:
				if _, err := gate.Revoke(recordKey); err != nil {
					t.Fatalf("Revoke iteration %d failed: %v", iteration, err)
				}
				oracle.revoke(oracleKey)
			}
		}

		wantAllow := oracle.allows(oracleKey, requirement)
		verdict, err := gate.Request(accRequest(service, path, requirement, responsiblePath, token))
		if err != nil {
			t.Fatalf("Request iteration %d failed: %v verdict=%+v", iteration, err, verdict)
		}
		if verdict.Tick != tick {
			t.Fatalf("verdict tick=%d, want %d", verdict.Tick, tick)
		}

		switch verdict.Decision {
		case impl.DecisionAllowed:
			allowedCount++
			if !wantAllow {
				falseAllows++
				if firstViolation == "" {
					firstViolation = fmt.Sprintf("iteration=%d key=%+v requirement=%+v verdict=%+v", iteration, recordKey, requirement, verdict)
				}
			}
		case impl.DecisionPending:
			pendingCount++
			if wantAllow {
				missedAllows++
			}
		case impl.DecisionDenied:
			deniedCount++
			if wantAllow {
				missedAllows++
			}
		}
		if verdict.Prompted {
			promptedCount++
		}

		switch verdict.Reason {
		case impl.ReasonRequirementChanged:
			changedCount++
		case impl.ReasonResponsibleChanged:
			responsibleCount++
		case impl.ReasonRevoked:
			revokedCount++
		case impl.ReasonSuppressed:
			suppressedCount++
		case impl.ReasonAllowed:
			if verdict.Reason == impl.ReasonAllowed && verdict.Decision == impl.DecisionAllowed {
				if record, ok := gate.Record(recordKey); ok && record.RematchTick == tick {
					rematchedCount++
				}
			}
		}

		oracle.Known[oracleKey] = true

		if iteration == totalRequests/2-1 {
			snapshot, err := gate.Snapshot()
			if err != nil {
				t.Fatalf("Snapshot at midpoint failed: %v", err)
			}
			if err := gate.Restore(snapshot); err != nil {
				t.Fatalf("Restore at midpoint failed: %v", err)
			}
		}
	}

	t.Logf("mixed100k requests=%d allowed=%d pending=%d denied=%d prompted=%d changed=%d responsible=%d revoked=%d suppressed=%d rematchTicks=%d falseAllow=%d missedAllow=%d",
		totalRequests, allowedCount, pendingCount, deniedCount, promptedCount,
		changedCount, responsibleCount, revokedCount, suppressedCount, rematchedCount,
		falseAllows, missedAllows)

	if falseAllows != 0 {
		t.Fatalf("false allow count=%d first=%s", falseAllows, firstViolation)
	}
	if missedAllows != 0 {
		t.Fatalf("oracle expected allow but gate did not allow %d times", missedAllows)
	}
	if allowedCount < 1_000 || changedCount < 100 || responsibleCount < 100 ||
		revokedCount < 100 || suppressedCount < 100 || rematchedCount < 10 {
		t.Fatalf("workload did not exercise all required paths: allowed=%d changed=%d responsible=%d revoked=%d suppressed=%d rematched=%d",
			allowedCount, changedCount, responsibleCount, revokedCount, suppressedCount, rematchedCount)
	}
}

func TestAcceptanceScanAtMostOneRecordUnder64Workers(t *testing.T) {
	const workers = 64
	const records = 4096
	const iterationsPerWorker = 1_000

	gate := impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending:       records + 16,
		MaxRecords:       records + 16,
		SuppressTicks:    10,
		MaxSuppressTicks: 100,
	})
	baseRequirement := accRequirements[0]

	for index := 0; index < records; index++ {
		key := accKey(accCamera, accChatPath, accLaunchdPath, fmt.Sprintf("scan-record-%04d", index))
		request := accRequest(accCamera, accChatPath, baseRequirement, accLaunchdPath, key.Responsible.AuditToken)
		if _, err := gate.Request(request); err != nil {
			t.Fatalf("seed request %d failed: %v", index, err)
		}
		if _, err := gate.Grant(key, baseRequirement); err != nil {
			t.Fatalf("seed grant %d failed: %v", index, err)
		}
	}

	gate.ResetScanMetrics()

	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			index := worker
			token := fmt.Sprintf("scan-record-%04d", index)
			request := accRequest(accCamera, accChatPath, baseRequirement, accLaunchdPath, token)
			for iteration := 0; iteration < iterationsPerWorker; iteration++ {
				verdict, err := gate.Request(request)
				if err != nil {
					errCh <- err
					return
				}
				if verdict.Decision != impl.DecisionAllowed || verdict.Prompted {
					errCh <- fmt.Errorf("worker %d iteration %d verdict=%+v", worker, iteration, verdict)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}

	if maxScans := gate.MaxRequestScanProbes(); maxScans > 1 {
		t.Fatalf("max records scanned by one Request = %d, want <= 1", maxScans)
	}
	if probes := gate.ScanProbeCount(); probes != int64(workers*iterationsPerWorker) {
		t.Fatalf("scan probes=%d, want %d direct record examinations", probes, workers*iterationsPerWorker)
	}
	stats := gate.Stats()
	if stats.Records != records || stats.Allowed != records || stats.Pending != 0 {
		t.Fatalf("seed stats=%+v, want %d allowed records", stats, records)
	}
}

func TestAcceptancePendingBudgetHoldsUnder64Concurrent(t *testing.T) {
	const workers = 64
	const iterationsPerWorker = 500
	const maxPending = 64
	const maxRecords = 4096

	gate := impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending:       maxPending,
		MaxRecords:       maxRecords,
		SuppressTicks:    12,
		MaxSuppressTicks: 120,
	})

	var violations atomic.Int64
	var maxObservedPending atomic.Int64
	var uniqueFloodIDs atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterationsPerWorker+workers*8)

	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(10_000 + worker)))
			privateKeys := make([]impl.RecordKey, 8)
			for slot := range privateKeys {
				token := fmt.Sprintf("budget-w%d-p%d", worker, slot)
				privateKeys[slot] = accKey(accCamera, accChatPath, accZshPath, token)
				request := accRequest(accCamera, accChatPath, accRequirements[slot%len(accRequirements)], accZshPath, token)
				if _, err := gate.Request(request); err != nil &&
					!errors.Is(err, impl.ErrPendingBudget) && !errors.Is(err, impl.ErrRecordBudget) {
					errCh <- err
					return
				}
			}

			for iteration := 0; iteration < iterationsPerWorker; iteration++ {
				choice := rng.Intn(100)
				slot := rng.Intn(len(privateKeys))
				key := privateKeys[slot]
				requirement := accRequirements[rng.Intn(len(accRequirements))]

				switch {
				case choice < 60:
					request := accRequest(accCamera, accChatPath, requirement, accZshPath, key.Responsible.AuditToken)
					_, err := gate.Request(request)
					if err != nil && !errors.Is(err, impl.ErrPendingBudget) && !errors.Is(err, impl.ErrRecordBudget) {
						errCh <- err
						return
					}
				case choice < 75:
					if _, err := gate.Grant(key, requirement); err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
						errCh <- err
						return
					}
				case choice < 88:
					if _, err := gate.Deny(key, requirement); err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
						errCh <- err
						return
					}
				case choice < 96:
					if _, err := gate.Revoke(key); err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
						errCh <- err
						return
					}
				default:
					id := uniqueFloodIDs.Add(1)
					token := fmt.Sprintf("flood-%d", id)
					request := accRequest(accMicrophone, accMailPath, accRequirements[0], accTerminalPathForFlood(), token)
					if _, err := gate.Request(request); err != nil &&
						!errors.Is(err, impl.ErrPendingBudget) && !errors.Is(err, impl.ErrRecordBudget) {
						errCh <- err
						return
					}
				}

				stats := gate.Stats()
				if stats.Pending < 0 || stats.Pending > maxPending {
					violations.Add(1)
				}
				if stats.Records > maxRecords {
					violations.Add(1)
				}
				for {
					old := maxObservedPending.Load()
					if int64(stats.Pending) <= old || maxObservedPending.CompareAndSwap(old, int64(stats.Pending)) {
						break
					}
				}
			}
		}(worker)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}

	if violations.Load() != 0 {
		t.Fatalf("budget invariant violations=%d", violations.Load())
	}
	stats := gate.Stats()
	if stats.Pending > maxPending {
		t.Fatalf("final pending=%d exceeds MaxPending=%d", stats.Pending, maxPending)
	}
	if stats.Records > maxRecords {
		t.Fatalf("final records=%d exceeds MaxRecords=%d", stats.Records, maxRecords)
	}
	if observed := maxObservedPending.Load(); observed > maxPending {
		t.Fatalf("sampled pending high-water=%d exceeds MaxPending=%d", observed, maxPending)
	}
	if maxScans := gate.MaxRequestScanProbes(); maxScans > 1 {
		t.Fatalf("concurrent budget Request scanned %d records in one call, want <= 1", maxScans)
	}
	t.Logf("budget concurrency complete stats=%+v pendingHighWater=%d floodIDs=%d maxScans=%d",
		stats, maxObservedPending.Load(), uniqueFloodIDs.Load(), gate.MaxRequestScanProbes())
}

func accTerminalPathForFlood() string { return accZshPath }

func TestAcceptanceBoundaryAndDuplicateEdges(t *testing.T) {
	gate := newAccDefaultGate()

	invalidRequests := []impl.AccessRequest{
		{},
		{Service: accCamera},
		{Service: accCamera, Subject: impl.SubjectIdentity{Path: accChatPath}},
		{Service: accCamera, Subject: impl.SubjectIdentity{Path: accChatPath, Requirement: accRequirements[0]}},
		{Service: accCamera, Subject: impl.SubjectIdentity{
			Path:        accChatPath,
			Requirement: accRequirements[0],
			Responsible: impl.ResponsibleProcess{Path: accZshPath},
		}},
	}
	for index, request := range invalidRequests {
		if verdict, err := gate.Request(request); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("invalid request %d error=%v verdict=%+v", index, err, verdict)
		}
	}

	validKey := accKey(accCamera, accChatPath, accLaunchdPath, "boundary-token")
	if _, err := gate.Grant(impl.RecordKey{}, accRequirements[0]); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("Grant empty key error=%v", err)
	}
	if _, err := gate.Deny(validKey, impl.CodeRequirement{}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("Deny empty requirement error=%v", err)
	}
	if _, err := gate.Revoke(impl.RecordKey{}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("Revoke empty key error=%v", err)
	}
	if _, err := gate.Grant(validKey, accRequirements[0]); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("Grant unknown key error=%v", err)
	}
	if _, err := gate.Deny(validKey, accRequirements[0]); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("Deny unknown key error=%v", err)
	}
	if _, err := gate.Revoke(validKey); !errors.Is(err, impl.ErrRecordNotFound) {
		t.Fatalf("Revoke unknown key error=%v", err)
	}

	if err := gate.AdvanceTo(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative clock error=%v", err)
	}
	if err := gate.AdvanceTo(7); err != nil {
		t.Fatalf("AdvanceTo(7): %v", err)
	}
	if err := gate.AdvanceTo(6); !errors.Is(err, impl.ErrTickRegression) {
		t.Fatalf("regression error=%v", err)
	}

	request := accRequest(accCamera, accChatPath, accRequirements[0], accLaunchdPath, "boundary-token")
	if _, err := gate.Request(request); err != nil {
		t.Fatalf("boundary setup Request: %v", err)
	}
	firstGrant, err := gate.Grant(validKey, accRequirements[0])
	if err != nil {
		t.Fatalf("first Grant: %v", err)
	}
	secondGrant, err := gate.Grant(validKey, accRequirements[0])
	if err != nil {
		t.Fatalf("duplicate Grant: %v", err)
	}
	if secondGrant.DecisionTick != firstGrant.DecisionTick || gate.Stats().Allowed != 1 {
		t.Fatalf("duplicate Grant changed decision tick or count: first=%+v second=%+v stats=%+v", firstGrant, secondGrant, gate.Stats())
	}
	if _, err := gate.Revoke(validKey); err != nil {
		t.Fatalf("first Revoke: %v", err)
	}
	if _, err := gate.Revoke(validKey); err != nil {
		t.Fatalf("duplicate Revoke: %v", err)
	}
	if stats := gate.Stats(); stats.Revoked != 1 {
		t.Fatalf("duplicate Revoke stats=%+v, want Revoked=1", stats)
	}

	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := newAccDefaultGate()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	before := restored.Stats()
	for index, corrupted := range [][]byte{nil, {}, []byte("not a snapshot"), []byte(`{"format":"wrong"}`)} {
		if err := restored.Restore(corrupted); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("corrupt restore %d error=%v, want ErrBadSnapshot", index, err)
		}
	}
	if after := restored.Stats(); after != before {
		t.Fatalf("failed restore changed stats before=%+v after=%+v", before, after)
	}

	zeroPending := impl.NewMacosTccConsentGate(impl.ConsentConfig{MaxPending: 0, MaxRecords: 16})
	verdict, err := zeroPending.Request(accRequest(accCamera, accChatPath, accRequirements[0], accLaunchdPath, "zero-pending"))
	if !errors.Is(err, impl.ErrPendingBudget) || verdict.Decision != impl.DecisionDenied || verdict.Reason != impl.ReasonPendingBudget {
		t.Fatalf("MaxPending=0 result verdict=%+v err=%v", verdict, err)
	}
	zeroRecords := impl.NewMacosTccConsentGate(impl.ConsentConfig{MaxPending: 16, MaxRecords: 0})
	verdict, err = zeroRecords.Request(accRequest(accCamera, accChatPath, accRequirements[0], accLaunchdPath, "zero-records"))
	if !errors.Is(err, impl.ErrRecordBudget) || verdict.Reason != impl.ReasonRecordBudget {
		t.Fatalf("MaxRecords=0 result verdict=%+v err=%v", verdict, err)
	}
}

func TestAcceptanceLongMixedStress64(t *testing.T) {
	iterationsPerWorker := 250
	if os.Getenv("GSB_TCC_STRESS_LONG") == "1" {
		iterationsPerWorker = 2_000
	}
	const workers = 64

	gate := impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending:       512,
		MaxRecords:       8_192,
		SuppressTicks:    37,
		MaxSuppressTicks: 370,
	})

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterationsPerWorker)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(20_000 + worker)))
			for iteration := 0; iteration < iterationsPerWorker; iteration++ {
				service := accServices[rng.Intn(len(accServices))]
				path := accPaths[rng.Intn(len(accPaths))]
				responsiblePath := accResponsiblePaths[rng.Intn(len(accResponsiblePaths))]
				token := fmt.Sprintf("stress-%d-%d", worker, rng.Intn(128))
				requirement := accRequirements[rng.Intn(len(accRequirements))]
				key := accKey(service, path, responsiblePath, token)

				if rng.Intn(100) < 25 {
					switch rng.Intn(3) {
					case 0:
						_, err := gate.Grant(key, requirement)
						if err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
							errCh <- err
							return
						}
					case 1:
						_, err := gate.Deny(key, requirement)
						if err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
							errCh <- err
							return
						}
					case 2:
						_, err := gate.Revoke(key)
						if err != nil && !errors.Is(err, impl.ErrRecordNotFound) {
							errCh <- err
							return
						}
					}
				}

				_, err := gate.Request(accRequest(service, path, requirement, responsiblePath, token))
				if err != nil && !errors.Is(err, impl.ErrPendingBudget) && !errors.Is(err, impl.ErrRecordBudget) {
					errCh <- err
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}

	stats := gate.Stats()
	if stats.Pending < 0 || stats.Pending > 512 || stats.Records > 8_192 {
		t.Fatalf("stress bounds violated stats=%+v", stats)
	}
	t.Logf("long mixed stress completed workers=%d iterationsPerWorker=%d operations>=%d stats=%+v maxScans=%d",
		workers, iterationsPerWorker, workers*iterationsPerWorker, stats, gate.MaxRequestScanProbes())
}

func BenchmarkAcceptanceDirectKeyLookup4096(b *testing.B) {
	const records = 4096
	gate := impl.NewMacosTccConsentGate(impl.ConsentConfig{
		MaxPending: records + 16,
		MaxRecords: records + 16,
	})
	requirement := accRequirements[0]
	lastToken := fmt.Sprintf("bench-record-%04d", records-1)
	lastKey := accKey(accCamera, accChatPath, accLaunchdPath, lastToken)

	for index := 0; index < records; index++ {
		token := fmt.Sprintf("bench-record-%04d", index)
		key := accKey(accCamera, accChatPath, accLaunchdPath, token)
		request := accRequest(accCamera, accChatPath, requirement, accLaunchdPath, token)
		if _, err := gate.Request(request); err != nil {
			b.Fatal(err)
		}
		if _, err := gate.Grant(key, requirement); err != nil {
			b.Fatal(err)
		}
	}

	request := accRequest(accCamera, accChatPath, requirement, accLaunchdPath, lastToken)
	gate.ResetScanMetrics()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		verdict, err := gate.Request(request)
		if err != nil || verdict.Decision != impl.DecisionAllowed {
			b.Fatalf("request failed verdict=%+v err=%v", verdict, err)
		}
	}
	b.StopTimer()
	if maxScans := gate.MaxRequestScanProbes(); maxScans > 1 {
		b.Fatalf("max scans=%d", maxScans)
	}
	_ = lastKey
}
