package task

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-15"
)

type securityChain struct {
	tgt   impl.Credential
	final impl.Credential
}

func securityBuildChain8(t *testing.T, c *impl.CasProxyGrant, subject, prefix string) securityChain {
	t.Helper()
	tgt := issueTGT(t, c, subject)
	currentPGC := issuePGC(t, c, tgt.ID, prefix+"-pgc-0")

	var final impl.Credential
	for hop := 1; hop <= 8; hop++ {
		target := fmt.Sprintf("%s-service-%d", prefix, hop)
		proxy := issueProxy(t, c, currentPGC.ID, target)
		if hop == 8 {
			final = proxy
			break
		}
		currentPGC = issuePGC(t, c, proxy.ID, target)
	}
	return securityChain{tgt: tgt, final: final}
}

func securityErrorCategory(err error) string {
	switch {
	case errors.Is(err, impl.ErrCredentialRedeemed):
		return "redeemed"
	case errors.Is(err, impl.ErrServiceMismatch):
		return "service-mismatch"
	case errors.Is(err, impl.ErrCredentialRevoked):
		return "revoked"
	case errors.Is(err, impl.ErrCredentialExpired):
		return "expired"
	case errors.Is(err, impl.ErrCredentialUnknown):
		return "unknown"
	case errors.Is(err, impl.ErrInvalidRequest):
		return "invalid-request"
	case errors.Is(err, impl.ErrProxyDepthExceeded):
		return "depth-exceeded"
	case errors.Is(err, impl.ErrCredentialBudget):
		return "budget"
	default:
		return "unexpected"
	}
}

func TestSecurityProxyChainAttackMatrix(t *testing.T) {
	c := newCas(30*time.Minute, 30*time.Minute, time.Hour, 8, 1000)
	chain := securityBuildChain8(t, c, "alice", "chain")
	if chain.final.Depth != 8 {
		t.Fatalf("final depth = %d, want 8", chain.final.Depth)
	}

	if _, err := c.RedeemProxyCredential(chain.final.ID, "any-downstream"); !errors.Is(err, impl.ErrServiceMismatch) {
		t.Fatalf("cross-service redemption error = %v, want ErrServiceMismatch", err)
	}
	if stored, _ := c.Credential(chain.final.ID); stored.Redeemed {
		t.Fatal("proxy ticket redeemed after a cross-service attempt")
	}

	redemption, err := c.RedeemProxyCredential(chain.final.ID, "chain-service-8")
	if err != nil {
		t.Fatalf("valid eight-hop redemption failed: %v", err)
	}
	if redemption.Depth != 8 || redemption.Service != "chain-service-8" || redemption.Subject != "alice" {
		t.Fatalf("redemption = %+v, want depth 8 at chain-service-8 for alice", redemption)
	}
	if _, err := c.RedeemProxyCredential(chain.final.ID, "chain-service-8"); !errors.Is(err, impl.ErrCredentialRedeemed) {
		t.Fatalf("repeat redemption error = %v, want ErrCredentialRedeemed", err)
	}

	revokedChain := securityBuildChain8(t, c, "bob", "revoke")
	revokedCount, err := c.Logout(revokedChain.tgt.ID)
	if err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if revokedCount != 17 {
		t.Fatalf("logout revoked %d credentials, want 17 for an eight-hop chain", revokedCount)
	}
	if _, err := c.RedeemProxyCredential(revokedChain.final.ID, "revoke-service-8"); !errors.Is(err, impl.ErrCredentialRevoked) {
		t.Fatalf("post-logout redemption error = %v, want ErrCredentialRevoked", err)
	}
	if stored, _ := c.Credential(revokedChain.final.ID); stored.Redeemed {
		t.Fatal("post-logout proxy ticket was redeemed")
	}
	if repeatedCount, err := c.Logout(revokedChain.tgt.ID); err != nil || repeatedCount != 0 {
		t.Fatalf("repeat Logout = (%d, %v), want (0, nil)", repeatedCount, err)
	}

	if _, err := c.Logout(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank Logout error = %v, want ErrInvalidRequest", err)
	}
	if _, err := c.Logout("missing-tgt"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown Logout error = %v, want ErrCredentialUnknown", err)
	}

	carolTGT := issueTGT(t, c, "carol")
	carolPGC := issuePGC(t, c, carolTGT.ID, "carol-pgc")
	if _, err := c.IssueProxyCredential(carolPGC.ID, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank proxy target error = %v, want ErrInvalidRequest", err)
	}
	if _, err := c.IssueProxyCredential("missing-pgc", "svc"); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("unknown PGC error = %v, want ErrCredentialUnknown", err)
	}

	ninthPGC := issuePGC(t, c, chain.final.ID, chain.final.Service)
	if ninthPGC.Depth != 8 {
		t.Fatalf("chained PGC depth = %d, want 8", ninthPGC.Depth)
	}
	if _, err := c.IssueProxyCredential(ninthPGC.ID, "ninth-service"); !errors.Is(err, impl.ErrProxyDepthExceeded) {
		t.Fatalf("ninth hop error = %v, want ErrProxyDepthExceeded", err)
	}

	snapshot, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCas(30*time.Minute, 30*time.Minute, time.Hour, 8, 1000)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.RedeemProxyCredential(chain.final.ID, "chain-service-8"); !errors.Is(err, impl.ErrCredentialRedeemed) {
		t.Fatalf("restored repeated redemption error = %v, want ErrCredentialRedeemed", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{}")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty object Restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestSecurityMixedConcurrentAcceptance100k(t *testing.T) {
	const totalCalls = int64(100000)
	const workers = 500

	c := newCas(30*time.Minute, 30*time.Minute, time.Hour, 8, 100000)
	type stressTicket struct {
		id      string
		service string
		kind    string
	}
	tickets := make([]stressTicket, 0, 700)

	mainTGT := issueTGT(t, c, "mixed-main")
	for i := 0; i < 500; i++ {
		credential := issueService(t, c, mainTGT.ID, fmt.Sprintf("mixed-service-%04d", i))
		tickets = append(tickets, stressTicket{id: credential.ID, service: credential.Service, kind: credential.Kind})
	}

	logoutRoots := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		prefix := fmt.Sprintf("stable-%03d", i)
		chain := securityBuildChain8(t, c, prefix, prefix)
		tickets = append(tickets, stressTicket{id: chain.final.ID, service: chain.final.Service, kind: chain.final.Kind})
	}
	for i := 0; i < 100; i++ {
		prefix := fmt.Sprintf("revoke-%03d", i)
		chain := securityBuildChain8(t, c, fmt.Sprintf("revocable-%03d", i), prefix)
		tickets = append(tickets, stressTicket{id: chain.final.ID, service: chain.final.Service, kind: chain.final.Kind})
		logoutRoots = append(logoutRoots, chain.tgt.ID)
	}

	var nextCall atomic.Int64
	var successfulCalls atomic.Int64
	var unexpectedErrors atomic.Int64
	var successMu sync.Mutex
	successByID := make(map[string]int)
	var errorMu sync.Mutex
	errorCategories := make(map[string]int64)

	start := make(chan struct{})
	var workersWG sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		workersWG.Add(1)
		go func(workerID int) {
			defer workersWG.Done()
			<-start

			for {
				callNumber := nextCall.Add(1)
				if callNumber > totalCalls {
					return
				}
				index := int(callNumber - 1)
				ticket := tickets[index%len(tickets)]
				service := ticket.service
				if index%10 >= 7 {
					service = fmt.Sprintf("cross-service-%d-%d", index, workerID)
				}

				var err error
				if ticket.kind == impl.KindService {
					_, err = c.RedeemServiceCredential(ticket.id, service)
				} else {
					_, err = c.RedeemProxyCredential(ticket.id, service)
				}

				if err == nil {
					successfulCalls.Add(1)
					successMu.Lock()
					successByID[ticket.id]++
					successMu.Unlock()
					continue
				}

				category := securityErrorCategory(err)
				errorMu.Lock()
				errorCategories[category]++
				errorMu.Unlock()
				if category == "unexpected" {
					unexpectedErrors.Add(1)
				}
			}
		}(worker)
	}

	stopLogout := make(chan struct{})
	var logoutWG sync.WaitGroup
	logoutWG.Add(1)
	go func() {
		defer logoutWG.Done()
		time.Sleep(2 * time.Millisecond)
		for {
			for _, rootID := range logoutRoots {
				_, _ = c.Logout(rootID)
			}
			select {
			case <-stopLogout:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()

	close(start)
	workersWG.Wait()
	close(stopLogout)
	logoutWG.Wait()

	if unexpected := unexpectedErrors.Load(); unexpected != 0 {
		t.Fatalf("unexpected redemption errors: %d", unexpected)
	}

	duplicateSuccesses := 0
	mappedSuccesses := 0
	for credentialID, count := range successByID {
		mappedSuccesses += count
		if count != 1 {
			duplicateSuccesses++
			t.Errorf("credential %s succeeded %d times", credentialID, count)
		}
		stored, ok := c.Credential(credentialID)
		if !ok || !stored.Redeemed {
			t.Errorf("successful credential %s is not marked redeemed", credentialID)
		}
	}
	if duplicateSuccesses != 0 {
		t.Fatalf("duplicate successful redemptions: %d", duplicateSuccesses)
	}
	if successfulCalls.Load() != int64(mappedSuccesses) {
		t.Fatalf("success counter = %d, mapped successes = %d", successfulCalls.Load(), mappedSuccesses)
	}

	stats := c.Stats()
	if stats.Redeemed != int(successfulCalls.Load()) {
		t.Fatalf("stats.Redeemed = %d, want %d", stats.Redeemed, successfulCalls.Load())
	}
	if stats.Rejected != int(totalCalls-successfulCalls.Load()) {
		t.Fatalf("stats.Rejected = %d, want %d", stats.Rejected, totalCalls-successfulCalls.Load())
	}
	t.Logf("100k mixed calls: successes=%d categories=%v stats=%+v", successfulCalls.Load(), errorCategories, stats)
}

func TestSecurityProxyChain8P99Latency(t *testing.T) {
	const samples = 2000
	c := newCas(30*time.Minute, 30*time.Minute, time.Hour, 8, 100000)
	chains := make([]securityChain, samples)
	for i := 0; i < samples; i++ {
		chains[i] = securityBuildChain8(t, c, fmt.Sprintf("latency-%04d", i), fmt.Sprintf("lat-%04d", i))
	}

	durations := make([]time.Duration, 0, samples)
	for _, chain := range chains {
		started := time.Now()
		if _, err := c.RedeemProxyCredential(chain.final.ID, chain.final.Service); err != nil {
			t.Fatalf("latency redemption failed: %v", err)
		}
		durations = append(durations, time.Since(started))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })

	p50 := durations[len(durations)/2]
	p95 := durations[int(float64(len(durations))*0.95)]
	p99 := durations[int(float64(len(durations))*0.99)]
	maximum := durations[len(durations)-1]
	t.Logf("eight-hop redemption latency: samples=%d p50=%s p95=%s p99=%s max=%s", samples, p50, p95, p99, maximum)
	if p99 > 15*time.Millisecond {
		t.Fatalf("P99 latency %s exceeds 15ms", p99)
	}
}
