package acceptance_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gate "gsb/batch67-go-safety-vuln-07"
)

const (
	acceptHost = "pay.example.test"
	acceptKey  = "acceptance-key"
)

func digestSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func acceptConfig() gate.ScriptConfig {
	return gate.ScriptConfig{
		PaymentHosts:      []string{acceptHost},
		AllowedAlgorithms: []string{"sha256"},
		MaxScripts:        gate.HardMaxScriptsPerPage,
		MaxDigestBytes:    gate.HardMaxDigestBytes,
		MaxReports:        4096,
		ManifestKey:       []byte(acceptKey),
	}
}

func mustGate(t *testing.T, cfg gate.ScriptConfig) *gate.PaymentScriptIntegrityGate {
	t.Helper()
	g, err := gate.NewPaymentScriptIntegrityGate(cfg)
	if err != nil {
		t.Fatalf("NewPaymentScriptIntegrityGate: %v", err)
	}
	return g
}

func signedEntry(id, host, algorithm, body string) gate.ScriptEntry {
	return gate.ScriptEntry{
		ID:        id,
		URL:       "https://" + host + "/" + id + ".js",
		Host:      host,
		Algorithm: algorithm,
		Digest:    digestSHA256([]byte(body)),
		SizeBytes: len(body),
	}
}

func signAndLoad(t *testing.T, g *gate.PaymentScriptIntegrityGate, pageID string, entries ...gate.ScriptEntry) gate.ScriptManifest {
	t.Helper()
	manifest := gate.ScriptManifest{PageID: pageID, Scripts: entries}
	signature, err := g.SignManifest(manifest)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	manifest.Signature = signature
	result, err := g.LoadManifest(manifest)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if !result.Frozen || result.ScriptCount != len(entries) {
		t.Fatalf("load result = %+v, want frozen count %d", result, len(entries))
	}
	return manifest
}

func assertBlock(t *testing.T, check gate.ScriptCheck, err error, wantReason string) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if check.Decision != "block" {
		t.Fatalf("decision = %q, want block (check=%+v)", check.Decision, check)
	}
	if wantReason != "" && check.Reason != wantReason {
		t.Fatalf("reason = %q, want %q (check=%+v)", check.Reason, wantReason, check)
	}
}

func TestAcceptanceHardCapsBoundary(t *testing.T) {
	g := mustGate(t, acceptConfig())

	bigBody := make([]byte, gate.HardMaxDigestBytes)
	for i := range bigBody {
		bigBody[i] = 'z'
	}
	entries := make([]gate.ScriptEntry, 0, gate.HardMaxScriptsPerPage)
	entries = append(entries, gate.ScriptEntry{
		ID: "big", URL: "https://" + acceptHost + "/big.js", Host: acceptHost,
		Algorithm: "sha256", Digest: digestSHA256(bigBody), SizeBytes: len(bigBody),
	})
	for i := 1; i < gate.HardMaxScriptsPerPage; i++ {
		id := fmt.Sprintf("s%02d", i)
		entries = append(entries, signedEntry(id, acceptHost, "sha256", id+"-body"))
	}
	signAndLoad(t, g, "caps", entries...)

	check, err := g.EvaluateScript("caps", "big", acceptHost, bigBody)
	if err != nil || check.Decision != "allow" {
		t.Fatalf("exactly %d bytes must pass: check=%+v err=%v", gate.HardMaxDigestBytes, check, err)
	}
	overflow := append(append([]byte(nil), bigBody...), 'x')
	check, err = g.EvaluateScript("caps", "big", acceptHost, overflow)
	assertBlock(t, check, err, "digest_budget")

	var fullPage time.Duration
	start := time.Now()
	for _, entry := range g.PinnedScripts("caps") {
		body := []byte(entry.ID + "-body")
		if entry.ID == "big" {
			body = bigBody
		}
		check, err := g.EvaluateScript("caps", entry.ID, acceptHost, body)
		if err != nil || check.Decision != "allow" {
			t.Fatalf("pinned %s not allowed: check=%+v err=%v", entry.ID, check, err)
		}
	}
	fullPage = time.Since(start)
	t.Logf("full page (%d scripts, one %d-byte payload) verify = %s", len(entries), gate.HardMaxDigestBytes, fullPage)
	if fullPage > 50*time.Millisecond {
		t.Fatalf("full page verify %s exceeds 50ms", fullPage)
	}

	tooMany := make([]gate.ScriptEntry, gate.HardMaxScriptsPerPage+1)
	for i := range tooMany {
		tooMany[i] = signedEntry(fmt.Sprintf("x%02d", i), acceptHost, "sha256", "x")
	}
	manifest := gate.ScriptManifest{PageID: "too-many", Scripts: tooMany}
	sig, _ := g.SignManifest(manifest)
	manifest.Signature = sig
	if _, err := g.LoadManifest(manifest); !errors.Is(err, gate.ErrScriptBudget) {
		t.Fatalf("33 scripts load error = %v, want ErrScriptBudget", err)
	}
	if _, ok := g.PageState("too-many"); ok {
		t.Fatal("over-budget page must not be published")
	}

	relaxed := acceptConfig()
	relaxed.MaxScripts = 1000
	relaxed.MaxDigestBytes = 1 << 20
	g2 := mustGate(t, relaxed)
	signAndLoad(t, g2, "clamped", signedEntry("a", acceptHost, "sha256", "a"))
	check, err = g2.EvaluateScript("clamped", "a", acceptHost, make([]byte, gate.HardMaxDigestBytes+1))
	assertBlock(t, check, err, "digest_budget")
}

func TestAcceptanceAttackMatrixZeroAllow(t *testing.T) {
	g := mustGate(t, acceptConfig())
	validBody := []byte("payment-runtime-body")
	signAndLoad(t, g, "pay", signedEntry("app", acceptHost, "sha256", string(validBody)))

	attackHosts := []string{
		"cdn.evil.test",
		"evil.com",
		"pay.example.test.evil.com",
		"pay.example.test.evil",
		"evilpay.example.test",
		"pay.example.test@cdn.evil.test",
		"https://cdn.evil.test/app.js",
		"cdn.evil.test:8443",
		"",
		"   ",
	}
	for _, host := range attackHosts {
		check, err := g.EvaluateScript("pay", "app", host, validBody)
		if err != nil {
			t.Fatalf("host %q: unexpected error %v", host, err)
		}
		if check.Decision != "block" || check.Reason != "host_not_allowed" {
			t.Fatalf("host %q: check=%+v, want host_not_allowed block", host, check)
		}
	}

	check, err := g.EvaluateScript("pay", "app", acceptHost, []byte("tampered body"))
	assertBlock(t, check, err, "digest_mismatch")

	sha1Manifest := gate.ScriptManifest{PageID: "sha1-page", Scripts: []gate.ScriptEntry{
		signedEntry("old", acceptHost, "sha1", string(validBody)),
	}}
	sig, _ := g.SignManifest(sha1Manifest)
	sha1Manifest.Signature = sig
	if _, err := g.LoadManifest(sha1Manifest); err != nil {
		t.Fatalf("sha1 manifest should load frozen: %v", err)
	}
	check, err = g.EvaluateScript("sha1-page", "old", acceptHost, validBody)
	assertBlock(t, check, err, "algorithm_not_allowed")

	check, err = g.EvaluateScript("pay", "ghost", acceptHost, validBody)
	assertBlock(t, check, err, "not_in_manifest")

	bad := gate.ScriptManifest{PageID: "quarantined", Scripts: []gate.ScriptEntry{
		signedEntry("app", acceptHost, "sha256", "x"),
	}}
	sig, _ = g.SignManifest(bad)
	bad.Signature = "forged-signature"
	if _, err := g.LoadManifest(bad); !errors.Is(err, gate.ErrBadSignature) {
		t.Fatalf("bad sig load = %v, want ErrBadSignature", err)
	}
	check, err = g.EvaluateScript("quarantined", "app", acceptHost, []byte("x"))
	if !errors.Is(err, gate.ErrReadOnlyPage) {
		t.Fatalf("read-only eval err = %v, want ErrReadOnlyPage", err)
	}
	if check.Decision != "block" || check.Reason != "read_only" {
		t.Fatalf("read-only check = %+v", check)
	}
	check, err = g.CheckInsert("quarantined", "attacker", signedEntry("app", acceptHost, "sha256", "x"), []byte("x"))
	if !errors.Is(err, gate.ErrReadOnlyPage) || check.Decision != "block" {
		t.Fatalf("insert on quarantined page check=%+v err=%v", check, err)
	}

	evilInsert := signedEntry("app", "cdn.evil.test", "sha256", string(validBody))
	check, err = g.CheckInsert("pay", "inline-widget", evilInsert, validBody)
	assertBlock(t, check, err, "host_not_allowed")
	if !check.Dynamic {
		t.Fatalf("check must be marked dynamic: %+v", check)
	}

	matching := signedEntry("app", acceptHost, "sha256", string(validBody))
	check, err = g.CheckInsert("pay", "inline-widget", matching, []byte("tampered"))
	assertBlock(t, check, err, "digest_mismatch")

	swapped := matching
	swapped.Digest = digestSHA256([]byte("attacker-body"))
	check, err = g.CheckInsert("pay", "inline-widget", swapped, []byte("attacker-body"))
	assertBlock(t, check, err, "digest_mismatch")

	downgraded := matching
	downgraded.Algorithm = "sha1"
	check, err = g.CheckInsert("pay", "inline-widget", downgraded, validBody)
	assertBlock(t, check, err, "algorithm_not_allowed")

	big := make([]byte, gate.HardMaxDigestBytes+1)
	check, err = g.CheckInsert("pay", "inline-widget", matching, big)
	assertBlock(t, check, err, "digest_budget")

	stats := g.Stats()
	if stats.Allowed != 0 {
		t.Fatalf("attack matrix produced %d allows, want 0", stats.Allowed)
	}
}

func TestAcceptanceHostNormalizationEquivalence(t *testing.T) {
	g := mustGate(t, acceptConfig())
	body := []byte("host-body")
	signAndLoad(t, g, "hosts", signedEntry("app", acceptHost, "sha256", "host-body"))

	equivalent := []string{
		"pay.example.test",
		"PAY.EXAMPLE.TEST",
		"Pay.Example.Test",
		"pay.example.test.",
		"pay.example.test:443",
		"pay.example.test:8443",
		"https://pay.example.test/app.js",
		"https://pay.example.test:443/app.js?x=1#frag",
	}
	for _, host := range equivalent {
		check, err := g.EvaluateScript("hosts", "app", host, body)
		if err != nil || check.Decision != "allow" {
			t.Fatalf("equivalent host %q rejected: check=%+v err=%v", host, check, err)
		}
	}

	confusable := []string{
		"pay.example.test.evil.test",
		"pay.example.test%2f.evil.test",
		"pay.example.test\\@evil.test",
		"pay.example.test@evil.test",
		"notpay.example.test",
		"pay-example.test",
	}
	for _, host := range confusable {
		check, err := g.EvaluateScript("hosts", "app", host, body)
		if err != nil || check.Decision != "block" || check.Reason != "host_not_allowed" {
			t.Fatalf("confusable host %q not blocked: check=%+v err=%v", host, check, err)
		}
	}
}

func TestAcceptanceLegitStaticAndDynamicZeroFalseReject(t *testing.T) {
	g := mustGate(t, acceptConfig())
	entries := make([]gate.ScriptEntry, 0, gate.HardMaxScriptsPerPage)
	bodies := make([][]byte, gate.HardMaxScriptsPerPage)
	for i := 0; i < gate.HardMaxScriptsPerPage; i++ {
		body := []byte(fmt.Sprintf("legit-script-%02d-body-%s", i, "\xe4\xb8\xad\xe6\x96\x87"))
		if i == 0 {
			body = nil
		}
		bodies[i] = body
		id := fmt.Sprintf("legit-%02d", i)
		entries = append(entries, gate.ScriptEntry{
			ID: id, URL: "https://" + acceptHost + "/" + id + ".js", Host: acceptHost,
			Algorithm: "sha256", Digest: digestSHA256(body), SizeBytes: len(body),
		})
	}
	signAndLoad(t, g, "legit-page", entries...)

	for round := 0; round < 5; round++ {
		for i, entry := range entries {
			check, err := g.EvaluateScript("legit-page", entry.ID, acceptHost, bodies[i])
			if err != nil {
				t.Fatalf("round %d script %s: %v", round, entry.ID, err)
			}
			if check.Decision != "allow" || check.Reason != "allowed" {
				t.Fatalf("legit script %s false rejected: %+v", entry.ID, check)
			}
			dynamic := entry
			check, err = g.CheckInsert("legit-page", "page-runtime", dynamic, bodies[i])
			if err != nil || check.Decision != "allow" || !check.Dynamic {
				t.Fatalf("dynamic legit %s check=%+v err=%v", entry.ID, check, err)
			}
		}
	}
	stats := g.Stats()
	if stats.Allowed != gate.HardMaxScriptsPerPage*5*2 {
		t.Fatalf("Allowed = %d, want %d", stats.Allowed, gate.HardMaxScriptsPerPage*5*2)
	}
	if stats.Blocked != 0 {
		t.Fatalf("Blocked = %d, want 0 false rejects", stats.Blocked)
	}
}

func TestAcceptanceConcurrentMixedOperations(t *testing.T) {
	g := mustGate(t, acceptConfig())
	const pageCount = 8
	const scriptsPerPage = 4
	for p := 0; p < pageCount; p++ {
		pageID := fmt.Sprintf("concurrent-page-%d", p)
		entries := make([]gate.ScriptEntry, 0, scriptsPerPage)
		for s := 0; s < scriptsPerPage; s++ {
			id := fmt.Sprintf("p%d-s%d", p, s)
			entries = append(entries, signedEntry(id, acceptHost, "sha256", id))
		}
		signAndLoad(t, g, pageID, entries...)
	}

	const workers = 32
	const iterations = 200
	var wg sync.WaitGroup
	var panicCount atomic.Int64
	var unexpectedErrors atomic.Int64
	var allowCount atomic.Int64
	var blockCount atomic.Int64

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Errorf("worker %d panic: %v", worker, recovered)
					panicCount.Add(1)
				}
			}()
			for i := 0; i < iterations; i++ {
				p := (worker + i) % pageCount
				pageID := fmt.Sprintf("concurrent-page-%d", p)
				s := i % scriptsPerPage
				scriptID := fmt.Sprintf("p%d-s%d", p, s)
				switch i % 10 {
				case 0, 1, 2, 3, 4, 5:
					check, err := g.EvaluateScript(pageID, scriptID, acceptHost, []byte(scriptID))
					if err != nil || check.Decision != "allow" {
						unexpectedErrors.Add(1)
						t.Errorf("valid eval failed: check=%+v err=%v", check, err)
						return
					}
					allowCount.Add(1)
				case 6:
					check, err := g.EvaluateScript(pageID, scriptID, "cdn.evil.test", []byte(scriptID))
					if err != nil || check.Decision != "block" || check.Reason != "host_not_allowed" {
						unexpectedErrors.Add(1)
						t.Errorf("attack eval wrong: check=%+v err=%v", check, err)
						return
					}
					blockCount.Add(1)
				case 7:
					entry := signedEntry(scriptID, acceptHost, "sha256", scriptID)
					check, err := g.CheckInsert(pageID, "inserter", entry, []byte(scriptID))
					if err != nil || check.Decision != "allow" {
						unexpectedErrors.Add(1)
						t.Errorf("valid insert failed: check=%+v err=%v", check, err)
						return
					}
					allowCount.Add(1)
				case 8:
					_, _ = g.PageState(pageID)
					_ = g.PinnedScripts(pageID)
					_ = g.Reports()
					_ = g.Stats()
				case 9:
					check, err := g.EvaluateScript(pageID, "missing-id", acceptHost, []byte("x"))
					if err != nil || check.Reason != "not_in_manifest" {
						unexpectedErrors.Add(1)
						t.Errorf("missing script wrong: check=%+v err=%v", check, err)
						return
					}
					blockCount.Add(1)
				}
			}
		}(w)
	}
	wg.Wait()

	if panicCount.Load() != 0 || unexpectedErrors.Load() != 0 {
		t.Fatalf("concurrency faults: panics=%d unexpectedErrors=%d", panicCount.Load(), unexpectedErrors.Load())
	}
	t.Logf("concurrent ops done: allows=%d blocks=%d", allowCount.Load(), blockCount.Load())
}

func TestAcceptanceLoadRemoveRestoreInterleave(t *testing.T) {
	g := mustGate(t, acceptConfig())
	base := signAndLoad(t, g, "stable", signedEntry("keep", acceptHost, "sha256", "keep-body"))
	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	_ = base

	done := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-done:
				return
			default:
			}
			pageID := fmt.Sprintf("ephemeral-%d", i%16)
			manifest := gate.ScriptManifest{PageID: pageID, Scripts: []gate.ScriptEntry{
				signedEntry("tmp", acceptHost, "sha256", "tmp"),
			}}
			sig, _ := g.SignManifest(manifest)
			manifest.Signature = sig
			if _, err := g.LoadManifest(manifest); err != nil {
				t.Errorf("load ephemeral: %v", err)
				return
			}
			if i%3 == 0 {
				_ = g.RemovePage(pageID)
			}
			i++
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			if err := g.Restore(snapshot); err != nil {
				t.Errorf("restore: %v", err)
				return
			}
			_, _ = g.PageState("stable")
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			check, err := g.EvaluateScript("stable", "keep", acceptHost, []byte("keep-body"))
			if err != nil || check.Decision != "allow" {
				t.Errorf("stable eval during interleaving: check=%+v err=%v", check, err)
				return
			}
			_ = g.Stats()
			_ = g.Reports()
		}
	}()

	time.Sleep(300 * time.Millisecond)
	close(done)
	wg.Wait()

	if _, ok := g.PageState("stable"); !ok {
		t.Fatal("stable page missing after interleave")
	}
	check, err := g.EvaluateScript("stable", "keep", acceptHost, []byte("keep-body"))
	if err != nil || check.Decision != "allow" {
		t.Fatalf("stable page broken after interleave: %+v %v", check, err)
	}
}

func TestAcceptanceSnapshotRestoresReadOnlyAndReports(t *testing.T) {
	g := mustGate(t, acceptConfig())
	signAndLoad(t, g, "good", signedEntry("a", acceptHost, "sha256", "a-body"))
	if _, err := g.EvaluateScript("good", "a", acceptHost, []byte("evil")); err != nil {
		t.Fatal(err)
	}
	bad := gate.ScriptManifest{PageID: "broken", Scripts: []gate.ScriptEntry{
		signedEntry("b", acceptHost, "sha256", "b"),
	}}
	bad.Signature = "nope"
	_, _ = g.LoadManifest(bad)

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := g.RemovePage("good"); err != nil {
		t.Fatal(err)
	}
	if err := g.Restore(snapshot); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, ok := g.PageState("good"); !ok {
		t.Fatal("good page not restored")
	}
	state, ok := g.PageState("broken")
	if !ok || !state.ReadOnly || state.Frozen || state.Verified {
		t.Fatalf("read-only state not restored: %+v ok=%v", state, ok)
	}
	if _, err := g.EvaluateScript("broken", "b", acceptHost, []byte("b")); !errors.Is(err, gate.ErrReadOnlyPage) {
		t.Fatalf("restored broken page err = %v, want ErrReadOnlyPage", err)
	}
	if len(g.Reports()) == 0 {
		t.Fatal("reports not restored")
	}
}

func BenchmarkFullPage32Scripts64KiB(b *testing.B) {
	g, err := gate.NewPaymentScriptIntegrityGate(acceptConfig())
	if err != nil {
		b.Fatal(err)
	}
	entries := make([]gate.ScriptEntry, 0, gate.HardMaxScriptsPerPage)
	bodies := make([][]byte, gate.HardMaxScriptsPerPage)
	for i := 0; i < gate.HardMaxScriptsPerPage; i++ {
		body := bytesRepeat(byte('a'+i%26), gate.HardMaxDigestBytes)
		bodies[i] = body
		id := fmt.Sprintf("big-%02d", i)
		entries = append(entries, gate.ScriptEntry{
			ID: id, Host: acceptHost, Algorithm: "sha256",
			Digest: digestSHA256(body), SizeBytes: len(body),
		})
	}
	manifest := gate.ScriptManifest{PageID: "bench", Scripts: entries}
	signature, _ := g.SignManifest(manifest)
	manifest.Signature = signature
	if _, err := g.LoadManifest(manifest); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for i, entry := range entries {
			check, err := g.EvaluateScript("bench", entry.ID, acceptHost, bodies[i])
			if err != nil || check.Decision != "allow" {
				b.Fatalf("bench check failed: %+v err=%v", check, err)
			}
		}
	}
}

func BenchmarkSingleEvaluateSmall(b *testing.B) {
	g, err := gate.NewPaymentScriptIntegrityGate(acceptConfig())
	if err != nil {
		b.Fatal(err)
	}
	manifest := gate.ScriptManifest{PageID: "bench-small", Scripts: []gate.ScriptEntry{
		signedEntry("app", acceptHost, "sha256", "app-body"),
	}}
	signature, err := g.SignManifest(manifest)
	if err != nil {
		b.Fatal(err)
	}
	manifest.Signature = signature
	if _, err := g.LoadManifest(manifest); err != nil {
		b.Fatal(err)
	}
	body := []byte("app-body")
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		check, err := g.EvaluateScript("bench-small", "app", acceptHost, body)
		if err != nil || check.Decision != "allow" {
			b.Fatalf("bench check failed: %+v err=%v", check, err)
		}
	}
}

func bytesRepeat(value byte, count int) []byte {
	out := make([]byte, count)
	for i := range out {
		out[i] = value
	}
	return out
}

func TestAcceptanceSamePageRotationUnderTraffic(t *testing.T) {
	g := mustGate(t, acceptConfig())
	entries := []gate.ScriptEntry{
		signedEntry("r0", acceptHost, "sha256", "rot-0"),
		signedEntry("r1", acceptHost, "sha256", "rot-1"),
	}
	manifest := signAndLoad(t, g, "rot-page", entries...)

	done := make(chan struct{})
	var rotationWg sync.WaitGroup
	rotationWg.Add(1)
	go func() {
		defer rotationWg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			next := manifest
			next.Signature = manifest.Signature
			if _, err := g.LoadManifest(next); err != nil {
				t.Errorf("rotation load %d: %v", i, err)
				return
			}
		}
	}()

	var wg sync.WaitGroup
	var faults atomic.Int64
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				id := fmt.Sprintf("r%d", i%2)
				body := []byte(fmt.Sprintf("rot-%d", i%2))
				check, err := g.EvaluateScript("rot-page", id, acceptHost, body)
				if err != nil || check.Decision != "allow" {
					faults.Add(1)
					t.Errorf("valid rotation eval worker=%d i=%d check=%+v err=%v", worker, i, check, err)
					return
				}
				if i%7 == 0 {
					attack, aerr := g.EvaluateScript("rot-page", id, "cdn.evil.test", body)
					if aerr != nil || attack.Reason != "host_not_allowed" {
						faults.Add(1)
						t.Errorf("rotation attack check=%+v err=%v", attack, aerr)
						return
					}
				}
			}
		}(worker)
	}
	wg.Wait()
	close(done)
	rotationWg.Wait()

	state, ok := g.PageState("rot-page")
	if !ok || !state.Frozen || state.ReadOnly || state.Generation < 2 {
		t.Fatalf("rotated state = %+v ok=%v, want frozen generation>=2", state, ok)
	}
	if faults.Load() != 0 {
		t.Fatalf("rotation traffic faults=%d", faults.Load())
	}
}
