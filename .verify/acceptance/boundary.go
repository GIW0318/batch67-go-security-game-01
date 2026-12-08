package main

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"

	impl "gsb/batch67-go-safety-auth-04"
)

func safeOpen(d *impl.PaceDocumentChannel, sessionID string, frame []byte) (payload []byte, err error, panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	payload, err = d.OpenMessage(sessionID, frame)
	return payload, err, panicked
}

func runBoundary() {
	var probes, rejected, accepted, panics int64
	var problems []string

	check := func(condition bool, message string) {
		if !condition {
			problems = append(problems, message)
		}
	}

	malformedInputs := [][]byte{nil, {}, []byte("x"), []byte("not-a-paced-frame"), bytes.Repeat([]byte{0xff}, 128)}
	rng := rand.New(rand.NewSource(74270))
	for i := 0; i < 24; i++ {
		raw := make([]byte, rng.Intn(120)+1)
		_, _ = rng.Read(raw)
		malformedInputs = append(malformedInputs, raw)
	}
	for _, input := range malformedInputs {
		d := newChannel(4, 64, 64, 30)
		session, err := openSession(d)
		if err != nil {
			problems = append(problems, "boundary setup failed: "+err.Error())
			continue
		}
		probes++
		_, err, panicked := safeOpen(d, session.ID, input)
		if panicked {
			panics++
		}
		if err == nil {
			accepted++
		} else {
			rejected++
		}
	}

	mutationKinds := []string{
		"magic-first-byte", "version-byte", "sequence-byte", "plain-length-byte",
		"cipher-length-byte", "nonce-byte", "mac-first-byte", "mac-last-byte",
		"truncate-one", "truncate-mac", "truncate-header", "truncate-short", "append-byte",
	}
	for _, kind := range mutationKinds {
		d := newChannel(4, 64, 64, 30)
		session, err := openSession(d)
		if err != nil {
			problems = append(problems, "mutation setup failed: "+err.Error())
			continue
		}
		base, err := d.SealMessage(session.ID, []byte("boundary-mutation-payload"))
		if err != nil {
			problems = append(problems, "mutation seal failed: "+err.Error())
			continue
		}
		mutated := append([]byte(nil), base...)
		switch kind {
		case "magic-first-byte":
			mutated[0] ^= 0xff
		case "version-byte":
			mutated[4] ^= 0xff
		case "sequence-byte":
			mutated[8] ^= 0xff
		case "plain-length-byte":
			mutated[16] ^= 0xff
		case "cipher-length-byte":
			mutated[20] ^= 0xff
		case "nonce-byte":
			mutated[24] ^= 0xff
		case "mac-first-byte":
			mutated[len(mutated)-32] ^= 0xff
		case "mac-last-byte":
			mutated[len(mutated)-1] ^= 0xff
		case "truncate-one":
			mutated = mutated[:len(mutated)-1]
		case "truncate-mac":
			mutated = mutated[:len(mutated)-32]
		case "truncate-header":
			mutated = mutated[:36]
		case "truncate-short":
			mutated = mutated[:10]
		case "append-byte":
			mutated = append(mutated, 0x00)
		}
		probes++
		var panicked bool
		_, err, panicked = safeOpen(d, session.ID, mutated)
		if panicked {
			panics++
		}
		if err == nil {
			accepted++
			problems = append(problems, kind+" was accepted")
		} else {
			rejected++
		}
		after, ok := d.Session(session.ID)
		check(ok && after.State == impl.PaceTerminated, kind+" did not terminate session")
	}

	d := newChannel(4, 8, 8, 100)
	check(errors.Is(d.SelectApplication(""), impl.ErrInvalidRequest), "blank application was accepted")
	beforeSelection := newChannel(4, 8, 8, 100)
	_, beforeSelectErr := beforeSelection.StartPace("generic", documentPassword)
	check(errors.Is(beforeSelectErr, impl.ErrStateViolation), "start before selection wrong error")
	check(d.SelectApplication("eMRTD") == nil, "valid application selection after blank probe failed")
	if _, err := d.StartPace("vision", documentPassword); !errors.Is(err, impl.ErrUnsupportedMapping) {
		problems = append(problems, fmt.Sprintf("unsupported mapping error=%v", err))
	}
	selected := newChannel(4, 8, 8, 100)
	check(selected.SelectApplication("eMRTD") == nil, "select failed")
	start, err := selected.StartPace("generic", documentPassword)
	check(err == nil, "start failed")
	if _, err := selected.MapKeys("missing-session", "reader"); !errors.Is(err, impl.ErrSessionNotFound) {
		problems = append(problems, "MapKeys unknown wrong error")
	}
	if _, err := selected.MapKeys(start.ID, ""); !errors.Is(err, impl.ErrInvalidRequest) {
		problems = append(problems, "empty reader public accepted")
	}
	if _, err := selected.MapKeys(start.ID, start.DocumentPublic); !errors.Is(err, impl.ErrInvalidRequest) {
		problems = append(problems, "document public reuse accepted")
	}
	if _, err := selected.DocumentToken("missing-session"); !errors.Is(err, impl.ErrSessionNotFound) {
		problems = append(problems, "DocumentToken unknown wrong error")
	}
	mapped, err := selected.MapKeys(start.ID, "reader-public-boundary")
	check(err == nil, "MapKeys valid failed")
	readerToken, _ := selected.ReaderToken(mapped.ID)
	if _, err := selected.VerifyTokens(mapped.ID, nil, readerToken); !errors.Is(err, impl.ErrTokenMismatch) {
		problems = append(problems, "nil document token did not fail token mismatch")
	}
	if _, err := selected.SealMessage("missing-session", []byte("x")); !errors.Is(err, impl.ErrSessionNotFound) {
		problems = append(problems, "Seal unknown wrong error")
	}
	if _, err := selected.OpenMessage("missing-session", []byte("x")); !errors.Is(err, impl.ErrSessionNotFound) {
		problems = append(problems, "Open unknown wrong error")
	}
	if err := selected.Terminate("missing-session"); !errors.Is(err, impl.ErrSessionNotFound) {
		problems = append(problems, "Terminate unknown should return SessionNotFound")
	}
	if err := selected.Terminate(mapped.ID); err != nil {
		problems = append(problems, "first Terminate failed")
	}
	if err := selected.Terminate(mapped.ID); err != nil {
		problems = append(problems, "repeated Terminate failed")
	}
	if err := selected.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		problems = append(problems, "nil snapshot wrong error")
	}
	if err := selected.Restore([]byte("not-a-paced-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		problems = append(problems, "garbage snapshot wrong error")
	}

	snapshotChannel := newChannel(4, 16, 64, 100)
	_, err = openSession(snapshotChannel)
	check(err == nil, "snapshot boundary open failed")
	snapshot, err := snapshotChannel.Snapshot()
	check(err == nil && len(snapshot) > 0, "snapshot failed")
	tamperedSnapshot := append([]byte(nil), snapshot...)
	tamperedSnapshot[len(tamperedSnapshot)/2] ^= 0xff
	restored := newChannel(4, 16, 64, 100)
	if err := restored.Restore(tamperedSnapshot); !errors.Is(err, impl.ErrBadSnapshot) {
		problems = append(problems, "tampered snapshot was accepted")
	}

	pass := accepted == 0 && panics == 0 && len(problems) == 0
	detail := fmt.Sprintf("malformed probes=%d rejected=%d accepted=%d panics=%d; API/state/snapshot boundaries checked; problems=%d", probes, rejected, accepted, panics, len(problems))
	if len(problems) > 0 {
		detail += ": " + fmt.Sprint(problems[:min(5, len(problems))])
	}
	addScenario("boundary/no-panic-rejections", pass, detail, map[string]any{
		"probes": probes, "rejected": rejected, "accepted": accepted, "panics": panics, "problems": problems,
	})
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
