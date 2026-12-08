package main

import (
	"fmt"
	"math/rand"
	"sort"

	impl "gsb/batch67-go-safety-vuln-05"
)

// naiveEntry is the buggy baseline model: one global table, LRU eviction that
// can reclaim ANY entry including static bindings, unrestricted flooding and
// no per-port freeze / observing / escalation. It reproduces the three
// failure narratives from the brief at runtime.
type naiveEntry struct {
	mac      string
	port     int
	kind     string
	lastTick int64
}

type naiveGate struct {
	portCount  int
	uplink     int
	maxEntries int
	water      int
	entries    map[string]*naiveEntry
	evictProt  int
}

func newNaiveGate(portCount, uplink, maxEntries, waterPermille int) *naiveGate {
	return &naiveGate{
		portCount:  portCount,
		uplink:     uplink,
		maxEntries: maxEntries,
		water:      maxEntries * waterPermille / 1000,
		entries:    map[string]*naiveEntry{},
	}
}

func (n *naiveGate) addProtected(mac string, port int, kind string) {
	n.entries[mac] = &naiveEntry{mac: mac, port: port, kind: kind}
}

func (n *naiveGate) process(frame impl.Frame) []int {
	if entry, ok := n.entries[frame.SourceMAC]; ok {
		entry.lastTick = frame.TickMs
	} else {
		if len(n.entries) >= n.maxEntries {
			var victimKey string
			var victim *naiveEntry
			for key, candidate := range n.entries {
				if victim == nil || candidate.lastTick < victim.lastTick {
					victimKey = key
					victim = candidate
				}
			}
			if victim.kind != impl.KindDynamic {
				n.evictProt++
			}
			delete(n.entries, victimKey)
		}
		n.entries[frame.SourceMAC] = &naiveEntry{
			mac: frame.SourceMAC, port: frame.IngressPort, kind: impl.KindDynamic, lastTick: frame.TickMs,
		}
	}

	if dest, ok := n.entries[frame.DestMAC]; ok {
		if dest.port == frame.IngressPort {
			return []int{}
		}
		return []int{dest.port}
	}

	// Bug: unknown destination always floods every other port.
	ports := make([]int, 0, n.portCount-1)
	for port := 1; port <= n.portCount; port++ {
		if port != frame.IngressPort {
			ports = append(ports, port)
		}
	}
	sort.Ints(ports)
	return ports
}

type naiveReport struct {
	frames          int
	unknownFrames   int
	fullFloodFrames int
	oobAtWater      int
	protectedLost   int
	protectedEvicts int
	maxTable        int
}

func generateStream(count int, seed int64) []impl.Frame {
	rng := rand.New(rand.NewSource(seed))
	stream := make([]impl.Frame, count)
	tick := int64(1)
	for i := 0; i < count; i++ {
		tick++
		stream[i] = impl.Frame{
			SourceMAC:   macAttackSource(rng),
			DestMAC:     macAttackDest(rng),
			IngressPort: 5,
			TickMs:      tick,
		}
	}
	return stream
}

func runNaiveRepro(stream []impl.Frame) naiveReport {
	const (
		portCount   = 8
		uplink      = 8
		maxEntries  = 256
		waterPermil = 800
	)
	naive := newNaiveGate(portCount, uplink, maxEntries, waterPermil)
	protected := []protectedMAC{}
	for i := 0; i < 16; i++ {
		mac := macStatic(i)
		port := 1 + i%4
		naive.addProtected(mac, port, impl.KindStatic)
		protected = append(protected, protectedMAC{mac: mac, port: port})
	}
	for i := 0; i < 8; i++ {
		mac := macAuth(i)
		port := 2 + i%2
		naive.addProtected(mac, port, impl.KindAuthenticated)
		protected = append(protected, protectedMAC{mac: mac, port: port, auth: true})
	}

	report := naiveReport{}
	allowedAtWater := map[int]bool{2: true, 3: true, uplink: true}
	for _, frame := range stream {
		report.frames++
		outputs := naive.process(frame)
		if _, destKnown := naive.entries[frame.DestMAC]; !destKnown {
			report.unknownFrames++
			if len(outputs) == portCount-1 {
				report.fullFloodFrames++
			}
			if len(naive.entries) >= naive.water {
				for _, out := range outputs {
					if !allowedAtWater[out] {
						report.oobAtWater++
						break
					}
				}
			}
		}
		if len(naive.entries) > report.maxTable {
			report.maxTable = len(naive.entries)
		}
	}
	report.protectedEvicts = naive.evictProt
	for _, item := range protected {
		entry, ok := naive.entries[item.mac]
		if !ok || entry.port != item.port || entry.kind != kindOf(item) {
			report.protectedLost++
		}
	}
	return report
}

func kindOf(item protectedMAC) string {
	if item.auth {
		return impl.KindAuthenticated
	}
	return impl.KindStatic
}

// RunRepro replays one identical random storm against the naive baseline and
// the shipped implementation, then prints the runtime contrast.
func RunRepro() int {
	const streamSize = 20000
	stream := generateStream(streamSize, 20261209)

	fmt.Println("########## REPRO: naive buggy baseline vs MacLearningFloodGate ##########")
	naiveReport := runNaiveRepro(stream)
	fmt.Printf("naive: frames=%d unknown=%d fullFloodAllPorts=%d oobFramesAtWater=%d protectedEvictedByLRU=%d protectedLostAtEnd=%d maxTable=%d\n",
		naiveReport.frames, naiveReport.unknownFrames, naiveReport.fullFloodFrames,
		naiveReport.oobAtWater, naiveReport.protectedEvicts, naiveReport.protectedLost, naiveReport.maxTable)

	cfg := impl.FloodConfig{
		PortCount: 8, UplinkPort: 8, MaxEntries: 256, MaxLearnPerPort: 100000,
		TableHighWaterPermille: 800, FreezeBaseMs: 200, FreezeMaxMs: 1600,
		ObservingMs: 80, MaxPenalties: 3, AuthenticatedPorts: []int{2, 3},
	}
	gate, err := impl.NewMacLearningFloodGate(cfg)
	if err != nil {
		fmt.Printf("[FAIL] repro fixed gate construction: %v\n", err)
		return 1
	}
	protected := []protectedMAC{}
	for i := 0; i < 16; i++ {
		item := protectedMAC{mac: macStatic(i), port: 1 + i%4}
		if err := gate.AddStaticEntry(item.mac, item.port); err != nil {
			fmt.Printf("[FAIL] add static %s: %v\n", item.mac, err)
			return 1
		}
		protected = append(protected, item)
	}
	for i := 0; i < 8; i++ {
		item := protectedMAC{mac: macAuth(i), port: 2 + i%2, auth: true}
		if err := gate.AddAuthenticatedEntry(item.mac, item.port); err != nil {
			fmt.Printf("[FAIL] add auth %s: %v\n", item.mac, err)
			return 1
		}
		protected = append(protected, item)
	}

	metrics := &labMetrics{spec: "repro-fixed"}
	for _, frame := range stream {
		result, perr := gate.ProcessFrame(frame)
		observe(metrics, gate, cfg, frame, result, perr, true, false)
	}
	verifyProtected(metrics, gate, protected)
	finalStats := gate.Stats()
	metrics.evictions = finalStats.Evictions
	metrics.permanentFreezes = finalStats.PermanentFreezes
	metrics.finalTable = gate.TableSize()
	if metrics.finalTable > metrics.maxTable {
		metrics.maxTable = metrics.finalTable
	}
	printMetrics(metrics)

	failures := 0
	if naiveReport.fullFloodFrames == 0 || naiveReport.protectedLost == 0 {
		fmt.Println("[FAIL] reproduction did not expose the baseline failure class; harness stream too weak")
		failures++
	} else {
		fmt.Printf("[PASS] reproduction confirms baseline symptoms at runtime: %d all-port floods, %d protected bindings destroyed\n",
			naiveReport.fullFloodFrames, naiveReport.protectedLost)
	}
	if metrics.oobFrames != 0 || metrics.missingProtected != 0 || metrics.maxTable > cfg.MaxEntries ||
		metrics.policyMismatch != 0 || metrics.processErrors != 0 {
		fmt.Printf("[FAIL] fixed implementation failed repro thresholds: oob=%d protectedLost=%d max=%d mismatch=%d errors=%d\n",
			metrics.oobFrames, metrics.missingProtected, metrics.maxTable, metrics.policyMismatch, metrics.processErrors)
		failures++
	} else {
		fmt.Printf("[PASS] fixed implementation on identical stream: OOB=0 protectedRetained=%d/%d maxTable<=%d\n",
			len(protected)-metrics.missingProtected, len(protected), cfg.MaxEntries)
	}
	return failures
}
