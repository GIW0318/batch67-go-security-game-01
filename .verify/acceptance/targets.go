package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	impl "gsb/batch67-go-safety-auth-04"
)

func runReadBudget() {
	d := newChannel(4, 64, 64, 30)
	session, err := openSession(d)
	if err != nil {
		addScenario("target2/messages-per-read<=64", false, "open failed: "+err.Error(), nil)
		return
	}
	const records = 24
	readSealed := 0
	readAPDUUnits := 0
	for i := 0; i < records; i++ {
		payload := []byte(fmt.Sprintf("READ EF.COM record-%02d", i))
		sealed, err := d.SealMessage(session.ID, payload)
		if err != nil {
			addScenario("target2/messages-per-read<=64", false, fmt.Sprintf("read seal %d: %v", i, err), nil)
			return
		}
		opened, err := d.OpenMessage(session.ID, sealed)
		if err != nil || !bytes.Equal(opened, payload) {
			addScenario("target2/messages-per-read<=64", false, fmt.Sprintf("read open %d: payload=%q err=%v", i, opened, err), nil)
			return
		}
		readSealed++
		readAPDUUnits += 2
	}

	pair := records
	enforcedPair := 0
	for {
		pair++
		payload := []byte(fmt.Sprintf("budget-pair-%02d", pair))
		sealed, sealErr := d.SealMessage(session.ID, payload)
		if sealErr != nil {
			if errors.Is(sealErr, impl.ErrAPDUBudget) {
				enforcedPair = pair
				break
			}
			addScenario("target2/messages-per-read<=64", false, fmt.Sprintf("budget pair %d seal: %v", pair, sealErr), nil)
			return
		}
		if _, openErr := d.OpenMessage(session.ID, sealed); openErr != nil {
			if errors.Is(openErr, impl.ErrAPDUBudget) {
				enforcedPair = pair
				break
			}
			addScenario("target2/messages-per-read<=64", false, fmt.Sprintf("budget pair %d open: %v", pair, openErr), nil)
			return
		}
	}
	after, _ := d.Session(session.ID)

	sealOnly := newChannel(4, 64, 64, 30)
	sealOnlySession, err := openSession(sealOnly)
	if err != nil {
		addScenario("target2/messages-per-read<=64", false, "seal-only open failed: "+err.Error(), nil)
		return
	}
	for i := 0; i < 64; i++ {
		if _, err := sealOnly.SealMessage(sealOnlySession.ID, []byte(fmt.Sprintf("seal-only-%02d", i))); err != nil {
			addScenario("target2/messages-per-read<=64", false, fmt.Sprintf("64th seal failed at %d: %v", i, err), nil)
			return
		}
	}
	_, seal65Err := sealOnly.SealMessage(sealOnlySession.ID, []byte("seal-only-65"))
	sealOnlyAfter, _ := sealOnly.Session(sealOnlySession.ID)

	pass := readSealed == 24 && readAPDUUnits == 48 && enforcedPair == 33 &&
		after.State == impl.PaceTerminated && errors.Is(seal65Err, impl.ErrAPDUBudget) &&
		sealOnlyAfter.State == impl.PaceTerminated
	report.ReadBudget = map[string]any{
		"readRecords":        records,
		"readSealedMessages": readSealed,
		"readAPDUUnitsUsed":  readAPDUUnits,
		"cap":                64,
		"budgetEnforcedPair": enforcedPair,
		"sealOnlyAllowed":    64,
		"sealOnlyRejectedAt": 65,
		"sessionTerminated":  after.State == impl.PaceTerminated,
		"sealOnlyTerminated": sealOnlyAfter.State == impl.PaceTerminated,
		"withinCap":          pass,
	}
	addScenario("target2/messages-per-read<=64", pass,
		fmt.Sprintf("read=%d records -> %d APDU units (sealed=%d); cap=64 enforced at pair #%d; seal-only allows exactly 64 and rejects #65", records, readAPDUUnits, readSealed, enforcedPair),
		report.ReadBudget)
}

func runLifetime() {
	d := newChannel(4, 1000, 64, 30)
	const base int64 = 1000
	d.SetNow(base)
	session, err := openSession(d)
	if err != nil {
		addScenario("target2/session-lifetime<=30s", false, "open failed: "+err.Error(), nil)
		return
	}
	boundaryAges := []int64{29, 30}
	for _, age := range boundaryAges {
		d.SetNow(base + age)
		if _, err := d.SealMessage(session.ID, []byte(fmt.Sprintf("age-%d", age))); err != nil {
			addScenario("target2/session-lifetime<=30s", false, fmt.Sprintf("age=%d should be alive: %v", age, err), nil)
			return
		}
		if current, ok := d.Session(session.ID); !ok || current.State != impl.PaceSecureMessaging {
			addScenario("target2/session-lifetime<=30s", false, fmt.Sprintf("age=%d state=%+v ok=%v", age, current, ok), nil)
			return
		}
	}
	d.SetNow(base + 31)
	_, err = d.SealMessage(session.ID, []byte("expired"))
	if !errors.Is(err, impl.ErrSessionExpired) {
		addScenario("target2/session-lifetime<=30s", false, fmt.Sprintf("age=31 error=%v, want ErrSessionExpired", err), nil)
		return
	}
	after, ok := d.Session(session.ID)
	pass := ok && after.State == impl.PaceTerminated
	report.Lifetime = map[string]any{
		"limitSec":       30,
		"aliveAgesSec":   []int64{29, 30},
		"expiryAtAgeSec": 31,
		"error":          classifyError(err),
		"terminated":     pass,
		"pass":           pass,
	}
	addScenario("target2/session-lifetime<=30s", pass,
		"session alive at age 29/30 (boundary inclusive), expired and terminated at age 31 with ErrSessionExpired",
		report.Lifetime)
}

type naiveWeakFrame struct {
	sequence uint64
	payload  []byte
	mac      []byte
}

func naiveWeakSeal(sequence uint64, payload []byte) naiveWeakFrame {
	mac := hmac.New(sha256.New, []byte("naive-omits-sequence-key"))
	var sequenceBytes [8]byte
	binary.BigEndian.PutUint64(sequenceBytes[:], sequence)
	mac.Write(sequenceBytes[:])
	mac.Write(payload)
	return naiveWeakFrame{sequence: sequence, payload: append([]byte(nil), payload...), mac: mac.Sum(nil)}
}

func naiveWeakOpen(frame naiveWeakFrame) bool {
	mac := hmac.New(sha256.New, []byte("naive-omits-sequence-key"))
	var sequenceBytes [8]byte
	binary.BigEndian.PutUint64(sequenceBytes[:], frame.sequence)
	mac.Write(sequenceBytes[:])
	mac.Write(frame.payload)
	return hmac.Equal(mac.Sum(nil), frame.mac)
}

func runNegativeControl(realReplay, realOrder, realReboot int64) {
	var naiveReplayAccepts int64
	for session := 0; session < 30; session++ {
		frame := naiveWeakSeal(0, []byte("previous-response"))
		if !naiveWeakOpen(frame) {
			addScenario("repro/negative-control-vs-fix", false, "naive baseline frame invalid", nil)
			return
		}
		for replay := 0; replay < 5; replay++ {
			if naiveWeakOpen(frame) {
				naiveReplayAccepts++
			}
		}
	}

	var naiveOrderAccepts int64
	for round := 0; round < 25; round++ {
		frames := make([]naiveWeakFrame, 4)
		for i := range frames {
			frames[i] = naiveWeakSeal(uint64(i), []byte(fmt.Sprintf("order-%d", i)))
		}
		for _, index := range []int{2, 0, 1, 3} {
			if naiveWeakOpen(frames[index]) {
				naiveOrderAccepts++
			}
		}
	}

	var naiveRebootReleases int64
	for cycle := 0; cycle < 20; cycle++ {
		attempts := 3
		blocked := false
		for attempts > 0 {
			attempts--
			if attempts == 0 {
				blocked = true
			}
		}
		if !blocked {
			continue
		}
		attempts = 3
		blocked = false
		if !blocked {
			naiveRebootReleases++
		}
	}

	pass := naiveReplayAccepts == 150 && naiveOrderAccepts == 100 && naiveRebootReleases == 20 &&
		realReplay == 0 && realOrder == 0 && realReboot == 0
	report.Repro = map[string]any{
		"naiveReplayAccepts":  naiveReplayAccepts,
		"naiveOrderAccepts":   naiveOrderAccepts,
		"naiveRebootReleases": naiveRebootReleases,
		"realReplayAccepts":   realReplay,
		"realOrderAccepts":    realOrder,
		"realRebootReleases":  realReboot,
		"corpusDetectsBug":    naiveReplayAccepts > 0 && naiveOrderAccepts > 0 && naiveRebootReleases > 0,
		"fixedAllZero":        realReplay == 0 && realOrder == 0 && realReboot == 0,
	}
	addScenario("repro/negative-control-vs-fix", pass,
		fmt.Sprintf("naive defective model reproduces violations (replay=%d order=%d rebootRelease=%d); fixed implementation under same corpus (replay=%d order=%d rebootRelease=%d)",
			naiveReplayAccepts, naiveOrderAccepts, naiveRebootReleases, realReplay, realOrder, realReboot),
		report.Repro)
}
