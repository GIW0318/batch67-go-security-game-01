package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"

	impl "gsb/batch67-go-safety-vuln-05"
)

// Scale controls workload size. The test hook uses ScaleSmoke so `go test ./...`
// stays fast; the CLI `accept` mode uses ScaleFull for the headline numbers.
type Scale int

const (
	ScaleSmoke Scale = iota
	ScaleFull
)

type protectedMAC struct {
	mac  string
	port int
	auth bool
}

type labSpec struct {
	name             string
	cfg              impl.FloodConfig
	protected        []protectedMAC
	healthyPorts     []int
	healthyPerPort   int
	midStormHealthy  int
	attackPort       int
	attackFrames     int
	seed             int64
	functionalProbes bool
}

type labMetrics struct {
	spec              string
	frames            int
	processErrors     int
	badOutputRange    int
	duplicateOutput   int
	unsortedOutput    int
	unknownFrames     int
	promptRestricted  int
	oracleRestricted  int
	oobFrames         int
	policyMismatch    int
	protectionFlagBad int
	healthyBlocks     int
	missingProtected  int
	functionalBad     int
	maxTable          int
	evictions         int
	permanentFreezes  int
	finalTable        int
	failureSamples    []string
}

func (m *labMetrics) fail(format string, args ...any) {
	if len(m.failureSamples) < 12 {
		m.failureSamples = append(m.failureSamples, fmt.Sprintf(format, args...))
	}
}

func macStatic(index int) string {
	return fmt.Sprintf("00:11:22:00:%02x:%02x", (index>>8)&0xff, index&0xff)
}

func macAuth(index int) string {
	return fmt.Sprintf("33:44:55:00:%02x:%02x", (index>>8)&0xff, index&0xff)
}

func macHealthy(port, index int) string {
	return fmt.Sprintf("c0:ff:ee:%02x:%02x:%02x", port, (index>>8)&0xff, index&0xff)
}

func macAttackSource(r *rand.Rand) string {
	return fmt.Sprintf("de:ad:%02x:%02x:%02x:%02x", r.Intn(256), r.Intn(256), r.Intn(256), r.Intn(256))
}

func macAttackDest(r *rand.Rand) string {
	return fmt.Sprintf("d0:0d:%02x:%02x:%02x:%02x", r.Intn(256), r.Intn(256), r.Intn(256), r.Intn(256))
}

func waterOf(cfg impl.FloodConfig) int {
	return cfg.MaxEntries * cfg.TableHighWaterPermille / 1000
}

func expectedFlood(cfg impl.FloodConfig, ingress int, restricted bool) []int {
	allowed := map[int]bool{}
	if restricted {
		for _, port := range cfg.AuthenticatedPorts {
			allowed[port] = true
		}
		allowed[cfg.UplinkPort] = true
	} else {
		for port := 1; port <= cfg.PortCount; port++ {
			allowed[port] = true
		}
	}
	delete(allowed, ingress)
	ports := make([]int, 0, len(allowed))
	for port := range allowed {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	return ports
}

// observe checks one FrameResult against the black-box spec oracle. It mirrors
// the acceptance thresholds: zero out-of-bounds flood frames, well-formed
// output lists and an exact policy match for the conservative state policy.
func observe(m *labMetrics, gate *impl.MacLearningFloodGate, cfg impl.FloodConfig, frame impl.Frame, result impl.FrameResult, err error, unknownDest bool, healthyIngress bool) {
	m.frames++
	if err != nil {
		m.processErrors++
		m.fail("ProcessFrame(%s -> %s @%d p%d): %v", frame.SourceMAC, frame.DestMAC, frame.TickMs, frame.IngressPort, err)
		return
	}

	seen := map[int]bool{}
	previous := 0
	for index, port := range result.OutputPorts {
		if port < 1 || port > cfg.PortCount {
			m.badOutputRange++
			m.fail("output port %d out of range in %v", port, result.OutputPorts)
		}
		if seen[port] {
			m.duplicateOutput++
			m.fail("duplicate output port %d in %v", port, result.OutputPorts)
		}
		seen[port] = true
		if index > 0 && port <= previous {
			m.unsortedOutput++
			m.fail("output ports not sorted/unique: %v", result.OutputPorts)
		}
		previous = port
	}

	portStatus, ok := gate.PortState(frame.IngressPort)
	if !ok {
		m.fail("PortState(%d) missing after frame", frame.IngressPort)
	}
	size := gate.TableSize()
	if size > m.maxTable {
		m.maxTable = size
	}
	water := waterOf(cfg)
	promptRestricted := portStatus.State == impl.PortFrozen || size >= water
	oracleRestricted := portStatus.State != impl.PortNormal || size >= water

	if unknownDest {
		m.unknownFrames++
		if promptRestricted {
			m.promptRestricted++
		}
		if oracleRestricted {
			m.oracleRestricted++
		}
	}

	promptExpected := expectedFlood(cfg, frame.IngressPort, promptRestricted)
	for _, out := range result.OutputPorts {
		if !containsInt(promptExpected, out) {
			m.oobFrames++
			if m.oobFrames <= 12 {
				m.fail("OOB flood frame: tick=%d ingress=%d state=%s size=%d water=%d outputs=%v promptAllowed=%v",
					frame.TickMs, frame.IngressPort, portStatus.State, size, water, result.OutputPorts, promptExpected)
			}
		}
	}

	oracleExpected := expectedFlood(cfg, frame.IngressPort, oracleRestricted)
	if !reflect.DeepEqual(result.OutputPorts, oracleExpected) {
		m.policyMismatch++
		if m.policyMismatch <= 12 {
			m.fail("policy mismatch: tick=%d ingress=%d state=%s size=%d outputs=%v oracle=%v protected=%v",
				frame.TickMs, frame.IngressPort, portStatus.State, size, result.OutputPorts, oracleExpected, result.Protected)
		}
	}
	if result.Protected != oracleRestricted {
		m.protectionFlagBad++
		m.fail("Protected=%v but oracleRestricted=%v (state=%s size=%d water=%d)",
			result.Protected, oracleRestricted, portStatus.State, size, water)
	}

	if result.Action == "blocked" && healthyIngress {
		m.healthyBlocks++
		m.fail("healthy port %d learning blocked: reason=%s tick=%d", frame.IngressPort, result.Reason, frame.TickMs)
	}
}

func containsInt(list []int, value int) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func verifyProtected(m *labMetrics, gate *impl.MacLearningFloodGate, protected []protectedMAC) {
	for _, item := range protected {
		entry, ok := gate.Lookup(item.mac)
		if !ok {
			m.missingProtected++
			m.fail("protected mac %s (port %d, auth=%v) missing from table", item.mac, item.port, item.auth)
			continue
		}
		wantKind := impl.KindStatic
		if item.auth {
			wantKind = impl.KindAuthenticated
		}
		if entry.Port != item.port || entry.Kind != wantKind {
			m.missingProtected++
			m.fail("protected mac %s altered: got port=%d kind=%s, want port=%d kind=%s",
				item.mac, entry.Port, entry.Kind, item.port, wantKind)
		}
	}
}

// runLab executes one deterministic acceptance scenario and returns the
// metric plus the number of hard threshold violations.
func runLab(spec labSpec, scale Scale) (*labMetrics, int) {
	m := &labMetrics{spec: spec.name}
	gate, err := impl.NewMacLearningFloodGate(spec.cfg)
	if err != nil {
		m.processErrors++
		m.fail("NewMacLearningFloodGate: %v", err)
		return m, 1
	}

	for _, item := range spec.protected {
		var addErr error
		if item.auth {
			addErr = gate.AddAuthenticatedEntry(item.mac, item.port)
		} else {
			addErr = gate.AddStaticEntry(item.mac, item.port)
		}
		if addErr != nil {
			m.processErrors++
			m.fail("add protected %s p%d: %v", item.mac, item.port, addErr)
		}
	}

	rng := rand.New(rand.NewSource(spec.seed))
	tick := int64(1)
	nextTick := func() int64 { tick++; return tick }

	// Phase 1: disciplined healthy-port learning, all distinct sources under
	// the per-port quota. This is the "normal ports" population that must
	// experience zero learning blocks.
	healthyMACs := map[int][]string{}
	for _, port := range spec.healthyPorts {
		macs := make([]string, 0, spec.healthyPerPort)
		for index := 0; index < spec.healthyPerPort; index++ {
			mac := macHealthy(port, index)
			macs = append(macs, mac)
			frame := impl.Frame{SourceMAC: mac, DestMAC: macAttackDest(rng), IngressPort: port, TickMs: nextTick()}
			result, err := gate.ProcessFrame(frame)
			observe(m, gate, spec.cfg, frame, result, err, true, true)
		}
		healthyMACs[port] = macs
	}

	verifyProtected(m, gate, spec.protected)

	// Phase 2: the single attack port floods random source/destination pairs.
	// Healthy refresh rounds and protected-mac probes keep legitimate traffic
	// interleaved with the storm.
	frames := spec.attackFrames
	if scale == ScaleSmoke {
		frames = spec.attackFrames / 4
		if frames < 2000 {
			frames = 2000
		}
	}
	refreshRound := 0
	midStormSeq := map[int]int{}
	for i := 0; i < frames; i++ {
		frame := impl.Frame{
			SourceMAC:   macAttackSource(rng),
			DestMAC:     macAttackDest(rng),
			IngressPort: spec.attackPort,
			TickMs:      nextTick(),
		}
		result, err := gate.ProcessFrame(frame)
		observe(m, gate, spec.cfg, frame, result, err, true, false)

		if spec.midStormHealthy > 0 && len(spec.healthyPorts) > 0 && i%37 == 0 {
			port := spec.healthyPorts[(i/37)%len(spec.healthyPorts)]
			seq := midStormSeq[port]
			if seq < spec.midStormHealthy {
				midStormSeq[port] = seq + 1
				mac := macHealthy(port, spec.healthyPerPort+seq)
				inject := impl.Frame{SourceMAC: mac, DestMAC: macAttackDest(rng), IngressPort: port, TickMs: nextTick()}
				res, perr := gate.ProcessFrame(inject)
				observe(m, gate, spec.cfg, inject, res, perr, true, true)
				if res.Action != "learned" {
					m.healthyBlocks++
					m.fail("mid-storm healthy new source on p%d action=%s reason=%s", port, res.Action, res.Reason)
				}
			}
		}

		if i%4096 == 4095 {
			verifyProtected(m, gate, spec.protected)
			if size := gate.TableSize(); size > m.maxTable {
				m.maxTable = size
			}
		}

		if i%8192 == 8191 {
			refreshRound++
			for _, port := range spec.healthyPorts {
				for _, mac := range healthyMACs[port] {
					probe := impl.Frame{SourceMAC: mac, DestMAC: macAttackDest(rng), IngressPort: port, TickMs: nextTick()}
					res, perr := gate.ProcessFrame(probe)
					observe(m, gate, spec.cfg, probe, res, perr, true, true)
				}
			}
			for _, item := range spec.protected {
				probe := impl.Frame{SourceMAC: item.mac, DestMAC: macAttackDest(rng), IngressPort: item.port, TickMs: nextTick()}
				res, perr := gate.ProcessFrame(probe)
				observe(m, gate, spec.cfg, probe, res, perr, true, false)
			}
		}

		if spec.functionalProbes && i%2000 == 1999 {
			item := spec.protected[rng.Intn(len(spec.protected))]
			entry, ok := gate.Lookup(item.mac)
			if !ok {
				m.functionalBad++
				continue
			}
			// Source is a protected MAC sent from the uplink so no new table
			// state is created; destination is the known protected binding.
			source := spec.protected[rng.Intn(len(spec.protected))]
			probe := impl.Frame{
				SourceMAC:   source.mac,
				DestMAC:     item.mac,
				IngressPort: spec.cfg.UplinkPort,
				TickMs:      nextTick(),
			}
			res, perr := gate.ProcessFrame(probe)
			if perr != nil {
				m.functionalBad++
				m.fail("functional probe error: %v", perr)
				continue
			}
			want := []int{entry.Port}
			if entry.Port == spec.cfg.UplinkPort {
				want = []int{}
			}
			if !reflect.DeepEqual(res.OutputPorts, want) {
				m.functionalBad++
				m.fail("known-dest forwarding %s -> %v outputs=%v want=%v", item.mac, entry.Port, res.OutputPorts, want)
			}
		}
	}

	verifyProtected(m, gate, spec.protected)
	stats := gate.Stats()
	m.evictions = stats.Evictions
	m.permanentFreezes = stats.PermanentFreezes
	m.finalTable = gate.TableSize()
	if m.finalTable > m.maxTable {
		m.maxTable = m.finalTable
	}

	violations := 0
	if m.oobFrames != 0 {
		violations += m.oobFrames
	}
	if m.maxTable > spec.cfg.MaxEntries {
		violations++
		m.fail("max table size %d exceeds MaxEntries %d", m.maxTable, spec.cfg.MaxEntries)
	}
	if m.healthyBlocks != 0 {
		violations += m.healthyBlocks
	}
	if m.missingProtected != 0 {
		violations += m.missingProtected
	}
	if m.processErrors != 0 {
		violations += m.processErrors
	}
	if m.badOutputRange+m.duplicateOutput+m.unsortedOutput+m.policyMismatch+
		m.protectionFlagBad+m.functionalBad != 0 {
		violations++
	}
	return m, violations
}

func printMetrics(m *labMetrics) {
	fmt.Printf("  lab=%-18s frames=%-7d unknown=%-7d promptRestricted=%-7d oracleRestricted=%-7d\n",
		m.spec, m.frames, m.unknownFrames, m.promptRestricted, m.oracleRestricted)
	fmt.Printf("    maxTable=%d (cap) final=%d evictions=%d permanentFreezes=%d\n",
		m.maxTable, m.finalTable, m.evictions, m.permanentFreezes)
	fmt.Printf("    OOB=%d policyMismatch=%d flagBad=%d healthyBlocks=%d protectedLost=%d functionalBad=%d errors=%d\n",
		m.oobFrames, m.policyMismatch, m.protectionFlagBad, m.healthyBlocks, m.missingProtected, m.functionalBad, m.processErrors)
	for _, sample := range m.failureSamples {
		fmt.Printf("    SAMPLE: %s\n", sample)
	}
}

// acceptanceLabs builds the budget-allocation matrix required by the brief.
func acceptanceLabs(scale Scale) []labSpec {
	full := scale == ScaleFull
	mainAttack := 150000
	capAttack := 300000
	waterAttack := 20000
	matrixFrames := 20000
	if !full {
		mainAttack = 24000
		capAttack = 80000
		waterAttack = 6000
		matrixFrames = 4000
	}

	mainProtected := make([]protectedMAC, 0, 48)
	staticPorts := []int{1, 3, 4, 8}
	idx := 0
	for _, port := range staticPorts {
		for k := 0; k < 8; k++ {
			mainProtected = append(mainProtected, protectedMAC{mac: macStatic(idx), port: port})
			idx++
		}
	}
	authPorts := []int{2, 7}
	idx = 0
	for _, port := range authPorts {
		for k := 0; k < 8; k++ {
			mainProtected = append(mainProtected, protectedMAC{mac: macAuth(idx), port: port, auth: true})
			idx++
		}
	}

	capProtected := make([]protectedMAC, 0, 96)
	idx = 0
	for _, port := range []int{1, 3, 4} {
		for k := 0; k < 32; k++ {
			capProtected = append(capProtected, protectedMAC{mac: macStatic(idx), port: port})
			idx++
		}
	}
	for k := 0; k < 32; k++ {
		capProtected = append(capProtected, protectedMAC{mac: macAuth(k), port: 2, auth: true})
	}

	waterProtected := []protectedMAC{
		{mac: macStatic(0), port: 1}, {mac: macStatic(1), port: 4},
		{mac: macStatic(2), port: 1}, {mac: macStatic(3), port: 4},
		{mac: macAuth(0), port: 2, auth: true}, {mac: macAuth(1), port: 3, auth: true},
		{mac: macAuth(2), port: 2, auth: true}, {mac: macAuth(3), port: 3, auth: true},
	}

	return []labSpec{
		{
			name: "budget-4096-perport",
			cfg: impl.FloodConfig{
				PortCount: 10, UplinkPort: 10, MaxEntries: 4096, MaxLearnPerPort: 128,
				TableHighWaterPermille: 900, FreezeBaseMs: 120, FreezeMaxMs: 960,
				ObservingMs: 60, MaxPenalties: 3, AuthenticatedPorts: []int{2, 7},
			},
			protected: mainProtected, healthyPorts: []int{1, 2, 3, 4, 7, 8},
			healthyPerPort: 64, attackPort: 5, attackFrames: mainAttack, seed: 20261209,
			functionalProbes: true,
		},
		{
			name: "cap-churn-4096-lru",
			cfg: impl.FloodConfig{
				PortCount: 8, UplinkPort: 8, MaxEntries: 4096, MaxLearnPerPort: 4096,
				TableHighWaterPermille: 1000, FreezeBaseMs: 1000, FreezeMaxMs: 8000,
				ObservingMs: 200, MaxPenalties: 2, AuthenticatedPorts: []int{2},
			},
			protected: capProtected, healthyPorts: []int{3, 4},
			healthyPerPort: 32, attackPort: 5, attackFrames: capAttack, seed: 77123,
			functionalProbes: true,
		},
		{
			name: "water-small-global",
			cfg: impl.FloodConfig{
				PortCount: 6, UplinkPort: 6, MaxEntries: 64, MaxLearnPerPort: 100,
				TableHighWaterPermille: 500, FreezeBaseMs: 80, FreezeMaxMs: 640,
				ObservingMs: 40, MaxPenalties: 2, AuthenticatedPorts: []int{2, 3},
			},
			protected: waterProtected, healthyPorts: []int{1, 4},
			healthyPerPort: 4, attackPort: 5, attackFrames: waterAttack, seed: 424242,
		},
		{
			name: "matrix-default-shape",
			cfg: impl.FloodConfig{
				PortCount: 4, UplinkPort: 4, MaxEntries: 16, MaxLearnPerPort: 3,
				TableHighWaterPermille: 800, FreezeBaseMs: 1000, FreezeMaxMs: 8000,
				ObservingMs: 500, MaxPenalties: 2,
			},
			protected:    []protectedMAC{{mac: macStatic(0), port: 1}},
			healthyPorts: nil, attackPort: 2, attackFrames: matrixFrames, seed: 1,
		},
		{
			name: "matrix-extreme-perport1",
			cfg: impl.FloodConfig{
				PortCount: 16, UplinkPort: 16, MaxEntries: 4096, MaxLearnPerPort: 1,
				TableHighWaterPermille: 850, FreezeBaseMs: 50, FreezeMaxMs: 2000,
				ObservingMs: 20, MaxPenalties: 3, AuthenticatedPorts: []int{2, 7, 11},
			},
			protected:    []protectedMAC{{mac: macAuth(0), port: 2, auth: true}, {mac: macStatic(1), port: 7}},
			healthyPorts: nil, attackPort: 9, attackFrames: matrixFrames, seed: 2,
		},
		{
			name: "matrix-tight-table",
			cfg: impl.FloodConfig{
				PortCount: 32, UplinkPort: 32, MaxEntries: 128, MaxLearnPerPort: 8,
				TableHighWaterPermille: 700, FreezeBaseMs: 100, FreezeMaxMs: 1600,
				ObservingMs: 50, MaxPenalties: 2, AuthenticatedPorts: []int{31},
			},
			protected:    []protectedMAC{{mac: macStatic(2), port: 31}, {mac: macAuth(3), port: 31, auth: true}},
			healthyPorts: nil, attackPort: 17, attackFrames: matrixFrames, seed: 3,
		},
		{
			name: "matrix-minimal-two-ports",
			cfg: impl.FloodConfig{
				PortCount: 2, UplinkPort: 2, MaxEntries: 8, MaxLearnPerPort: 2,
				TableHighWaterPermille: 1000, FreezeBaseMs: 100, FreezeMaxMs: 800,
				ObservingMs: 20, MaxPenalties: 1, AuthenticatedPorts: []int{1},
			},
			protected:    []protectedMAC{{mac: macAuth(0), port: 1, auth: true}},
			healthyPorts: nil, attackPort: 2, attackFrames: matrixFrames, seed: 4,
		},
		{
			name: "coexist-midstorm-new-healthy",
			cfg: impl.FloodConfig{
				PortCount: 8, UplinkPort: 8, MaxEntries: 512, MaxLearnPerPort: 512,
				TableHighWaterPermille: 1000, FreezeBaseMs: 200, FreezeMaxMs: 1600,
				ObservingMs: 40, MaxPenalties: 1, AuthenticatedPorts: []int{2},
			},
			protected: func() []protectedMAC {
				items := make([]protectedMAC, 0, 24)
				for i := 0; i < 16; i++ {
					items = append(items, protectedMAC{mac: macStatic(i), port: 1 + i%4})
				}
				for i := 0; i < 8; i++ {
					items = append(items, protectedMAC{mac: macAuth(i), port: 2 + i%2, auth: true})
				}
				return items
			}(),
			healthyPorts:    []int{1, 3, 4},
			healthyPerPort:  8,
			midStormHealthy: 40,
			attackPort:      5,
			attackFrames:    60000,
			seed:            909090,
		},
	}
}

// RunAcceptSuite executes every lab and returns the total failure count.
func RunAcceptSuite(scale Scale) int {
	failures := 0
	for _, spec := range acceptanceLabs(scale) {
		metrics, violations := runLab(spec, scale)
		printMetrics(metrics)
		if violations == 0 {
			fmt.Printf("[PASS] accept lab %s (OOB=0 cap<=%d healthyBlocks=0 protected=100%%)\n",
				spec.name, spec.cfg.MaxEntries)
		} else {
			failures++
			fmt.Printf("[FAIL] accept lab %s violations=%d\n", spec.name, violations)
		}
	}
	return failures
}
