package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	impl "gsb/batch67-go-safety-auth-04"
)

type traceLogger struct {
	lines []string
}

func (l *traceLogger) log(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	l.lines = append(l.lines, line)
	fmt.Println(line)
}

func stateName(state impl.PaceState) string {
	switch state {
	case impl.PaceIdle:
		return "Idle"
	case impl.PaceAppSelected:
		return "AppSelected"
	case impl.PaceStarted:
		return "Started"
	case impl.PaceMapped:
		return "Mapped"
	case impl.PaceSecureMessaging:
		return "SecureMessaging"
	case impl.PaceTerminated:
		return "Terminated"
	default:
		return fmt.Sprintf("Unknown(%d)", int(state))
	}
}

func wireSequence(frame []byte) uint64 {
	if len(frame) < 16 {
		return 0
	}
	return binary.BigEndian.Uint64(frame[8:16])
}

func macPrefix(frame []byte) string {
	if len(frame) < 32 {
		return ""
	}
	return hex.EncodeToString(frame[len(frame)-32 : len(frame)-24])
}

func runTrace(artifactDir string) {
	trace := &traceLogger{}
	trace.log("[trace] channel created: maxAttempts=4 maxAPDUs=64 maxChainBytes=64 lifetime=30s clock=500")

	d := newChannel(4, 64, 64, 30)
	if err := d.SelectApplication("eMRTD"); err != nil {
		trace.log("[trace] FATAL select: %v", err)
		os.Exit(1)
	}
	session, err := d.StartPace("generic", documentPassword)
	if err != nil {
		trace.log("[trace] FATAL start: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] PACE start ok id=%s state=%s mapping=%s docPublic=%s...",
		session.ID, stateName(session.State), session.Mapping, session.DocumentPublic[:16])

	if _, err := d.MapKeys(session.ID, "reader-public-trace-1"); err != nil {
		trace.log("[trace] FATAL map: %v", err)
		os.Exit(1)
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		trace.log("[trace] FATAL document token: %v", err)
		os.Exit(1)
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		trace.log("[trace] FATAL reader token: %v", err)
		os.Exit(1)
	}
	established, err := d.VerifyTokens(session.ID, documentToken, readerToken)
	if err != nil {
		trace.log("[trace] FATAL verify: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] tokens verified constant-time: state=%s keyGeneration=%d sendCounter=%d tokenLen=%d/%d",
		stateName(established.State), established.KeyGeneration, established.SendCounter, len(documentToken), len(readerToken))

	command := []byte("READ EF.COM ")
	firstFrame, err := d.SealMessage(session.ID, command)
	if err != nil {
		trace.log("[trace] FATAL first seal: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] first protected command sealed: seq=%d frameLen=%d magic=%q mac=%s",
		wireSequence(firstFrame), len(firstFrame), string(firstFrame[:4]), macPrefix(firstFrame))
	firstPayload, err := d.OpenMessage(session.ID, firstFrame)
	if err != nil {
		trace.log("[trace] FATAL first open: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] first protected command accepted: payload=%q (auth->first-command path healthy)", string(firstPayload))

	_, replayErr := d.OpenMessage(session.ID, firstFrame)
	trace.log("[trace] verbatim replay of previous record -> %v; session state=%s",
		replayErr, stateName(mustSessionState(d, session.ID)))
	if !errors.Is(replayErr, impl.ErrCounterMismatch) {
		trace.log("[trace] FATAL replay was not counter rejected")
		os.Exit(1)
	}
	_, replayAgainErr := d.OpenMessage(session.ID, firstFrame)
	trace.log("[trace] replay after termination -> %v (terminal state enforced)", replayAgainErr)
	if !errors.Is(replayAgainErr, impl.ErrSessionTerminated) {
		trace.log("[trace] FATAL replay-after-termination wrong error")
		os.Exit(1)
	}

	orderChannel := newChannel(4, 64, 64, 30)
	orderSession, err := openSession(orderChannel)
	if err != nil {
		trace.log("[trace] FATAL order session: %v", err)
		os.Exit(1)
	}
	frames := make([][]byte, 3)
	for i := 0; i < 3; i++ {
		frames[i], err = orderChannel.SealMessage(orderSession.ID, []byte(fmt.Sprintf("TRACE-ORDER-%d", i)))
		if err != nil {
			trace.log("[trace] FATAL order seal %d: %v", i, err)
			os.Exit(1)
		}
		trace.log("[trace] ordered seal #%d wireSeq=%d", i, wireSequence(frames[i]))
	}
	_, orderErr := orderChannel.OpenMessage(orderSession.ID, frames[2])
	trace.log("[trace] out-of-order open of wireSeq=2 before 0/1 -> %v; session state=%s",
		orderErr, stateName(mustSessionState(orderChannel, orderSession.ID)))
	if !errors.Is(orderErr, impl.ErrCounterMismatch) {
		trace.log("[trace] FATAL out-of-order accepted or wrong error")
		os.Exit(1)
	}

	power := newChannel(4, 64, 64, 30)
	if err := power.SelectApplication("eMRTD"); err != nil {
		trace.log("[trace] FATAL power select: %v", err)
		os.Exit(1)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		_, wrongErr := power.StartPace("generic", "wrong-password")
		stats := power.Stats()
		trace.log("[trace] wrong password #%d rejected: %v remainingAttempts=%d failures=%d",
			attempt, wrongErr, power.Attempts(), stats.Failures)
	}
	powerSnapshot, err := power.Snapshot()
	if err != nil {
		trace.log("[trace] FATAL power snapshot: %v", err)
		os.Exit(1)
	}
	powerCycle1 := newChannel(4, 64, 64, 30)
	if err := powerCycle1.Restore(powerSnapshot); err != nil {
		trace.log("[trace] FATAL power restore #1: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] power cycle #1 via Snapshot/Restore: remainingAttempts=%d blocked=%v (counter NOT reset)",
		powerCycle1.Attempts(), powerCycle1.Blocked())
	for attempt := 3; attempt <= 4; attempt++ {
		_, wrongErr := powerCycle1.StartPace("generic", "wrong-password")
		trace.log("[trace] wrong password #%d rejected after cycle: %v remainingAttempts=%d",
			attempt, wrongErr, powerCycle1.Attempts())
	}
	powerSnapshot2, err := powerCycle1.Snapshot()
	if err != nil {
		trace.log("[trace] FATAL second power snapshot: %v", err)
		os.Exit(1)
	}
	powerCycle2 := newChannel(4, 64, 64, 30)
	if err := powerCycle2.Restore(powerSnapshot2); err != nil {
		trace.log("[trace] FATAL power restore #2: %v", err)
		os.Exit(1)
	}
	trace.log("[trace] budget exhausted after cycle: remainingAttempts=%d blocked=%v",
		powerCycle2.Attempts(), powerCycle2.Blocked())
	trace.log("[trace] power cycle #2: blocked=%v attempts=%d", powerCycle2.Blocked(), powerCycle2.Attempts())
	_, correctErr := powerCycle2.StartPace("generic", documentPassword)
	trace.log("[trace] correct password after exhaustion+power cycle -> %v (no release)", correctErr)
	if !errors.Is(correctErr, impl.ErrDocumentBlocked) {
		trace.log("[trace] FATAL exhausted document released after power cycle")
		os.Exit(1)
	}

	trace.log("[trace] TRACE-OK: all narrative phenomena reproduced as attacks and all rejected by the fixed channel; log=" + artifactDir + "/uid74270-trace.log")
	path := artifactDir + "/uid74270-trace.log"
	if err := os.WriteFile(path, []byte(strings.Join(trace.lines, "\n")+"\n"), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write trace: %v\n", err)
		os.Exit(1)
	}
}

func mustSessionState(d *impl.PaceDocumentChannel, id string) impl.PaceState {
	session, ok := d.Session(id)
	if !ok {
		return impl.PaceTerminated
	}
	return session.State
}
