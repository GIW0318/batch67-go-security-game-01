package task

import (
	"fmt"
	"sort"
	"unsafe"
)

const rootUID = "root"

// gateProcess is the single mutable fact shared by lookup, lifecycle,
// credential changes, reaping and snapshots.
type gateProcess struct {
	record ProcRecord
	trace  []CredChange
	prev   *gateProcess
	next   *gateProcess
}

func validDumpConfig(cfg DumpConfig) bool {
	return cfg.MaxProcs > 0 && cfg.SuidDumpable >= 0 && cfg.SuidDumpable <= 2
}

func suidTier(rule int) string {
	switch rule {
	case 0:
		return DumpTierDenied
	case 1:
		return DumpTierRestricted
	default:
		return DumpTierRootOnly
	}
}

func validTier(tier string) bool {
	switch tier {
	case DumpTierOpen, DumpTierRestricted, DumpTierRootOnly, DumpTierDenied:
		return true
	default:
		return false
	}
}

func validSource(source string) bool {
	switch source {
	case DumpSourceRegistered, DumpSourceFlag, DumpSourceSuid:
		return true
	default:
		return false
	}
}

func (g *DumpGate) ensureLocked() {
	if g.procs == nil {
		g.procs = make(map[string]*gateProcess)
	}
}

func (g *DumpGate) rejectLocked(err error) error {
	g.stats.Rejected++
	return err
}

func (g *DumpGate) statsLocked() DumpStats {
	stats := g.stats
	stats.Generation = g.generation
	stats.Procs = g.liveCount
	stats.Exited = 0
	stats.Open = 0
	stats.Restricted = 0
	stats.Denied = 0

	for node := g.head; node != nil; node = node.next {
		record := node.record
		if record.Exited {
			stats.Exited++
			continue
		}
		switch record.Tier {
		case DumpTierOpen:
			stats.Open++
		case DumpTierRestricted, DumpTierRootOnly:
			stats.Restricted++
		case DumpTierDenied:
			stats.Denied++
		}
	}
	return stats
}

func appendLinkedLocked(g *DumpGate, node *gateProcess) {
	node.prev = g.tail
	node.next = nil
	if g.tail != nil {
		g.tail.next = node
	} else {
		g.head = node
	}
	g.tail = node
}

func removeLinkedLocked(g *DumpGate, node *gateProcess) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		g.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		g.tail = node.prev
	}
	node.prev = nil
	node.next = nil
}

func baseVerdict(record ProcRecord) DumpVerdict {
	return DumpVerdict{
		PID:    record.PID,
		Tier:   record.Tier,
		Source: record.Source,
		Epoch:  record.Epoch,
	}
}

// ownerVerdictLocked answers Dumpable using the registered owner as the
// implicit caller. The explicit RequestDump path adds requester identity.
func ownerVerdictLocked(node *gateProcess) DumpVerdict {
	record := node.record
	verdict := baseVerdict(record)
	switch record.Tier {
	case DumpTierOpen, DumpTierRestricted:
		verdict.Allowed = true
		verdict.Reason = DumpAllowed
	case DumpTierRootOnly:
		if record.UID == rootUID {
			verdict.Allowed = true
			verdict.Reason = DumpAllowed
		} else {
			verdict.Allowed = false
			verdict.Reason = DumpRootOnly
		}
	case DumpTierDenied:
		verdict.Allowed = false
		verdict.Reason = DumpDenied
	default:
		verdict.Allowed = false
		verdict.Reason = DumpDenied
	}
	return verdict
}

func requestVerdictLocked(record ProcRecord, requester string) (DumpVerdict, error) {
	verdict := baseVerdict(record)
	owner := requester == record.UID
	privileged := requester == rootUID

	if !owner && !privileged {
		verdict.Allowed = false
		verdict.Reason = DumpDenied
		return verdict, ErrDumpDenied
	}

	switch record.Tier {
	case DumpTierOpen:
		verdict.Allowed = true
		verdict.Reason = DumpAllowed
	case DumpTierRestricted:
		if owner {
			verdict.Allowed = true
			verdict.Reason = DumpAllowed
		} else {
			verdict.Allowed = false
			verdict.Reason = DumpDenied
		}
	case DumpTierRootOnly:
		if privileged {
			verdict.Allowed = true
			verdict.Reason = DumpAllowed
		} else {
			verdict.Allowed = false
			verdict.Reason = DumpRootOnly
		}
	case DumpTierDenied:
		verdict.Allowed = false
		verdict.Reason = DumpDenied
	default:
		verdict.Allowed = false
		verdict.Reason = DumpDenied
	}

	if !verdict.Allowed {
		return verdict, ErrDumpDenied
	}
	return verdict, nil
}

func (g *DumpGate) ProcCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.liveCount
}

func (g *DumpGate) Proc(pid string) (ProcRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	node, ok := g.procs[pid]
	if !ok {
		return ProcRecord{}, false
	}
	return node.record, true
}

func (g *DumpGate) Procs() []ProcRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	records := make([]ProcRecord, 0, len(g.procs))
	for node := g.head; node != nil; node = node.next {
		records = append(records, node.record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].PID < records[j].PID })
	return records
}

func (g *DumpGate) ExitedProcs() []ProcRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	records := make([]ProcRecord, 0)
	for node := g.head; node != nil; node = node.next {
		if node.record.Exited {
			records = append(records, node.record)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].PID < records[j].PID })
	return records
}

func (g *DumpGate) ProcEpoch(pid string) (uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	node, ok := g.procs[pid]
	if !ok {
		return 0, false
	}
	return node.record.Epoch, true
}

func (g *DumpGate) Trace(pid string) []CredChange {
	g.mu.Lock()
	defer g.mu.Unlock()
	node, ok := g.procs[pid]
	if !ok || len(node.trace) == 0 {
		return nil
	}
	return append([]CredChange(nil), node.trace...)
}

func (g *DumpGate) Register(pid, uid string) (ProcRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" || uid == "" {
		return ProcRecord{}, g.rejectLocked(ErrInvalidArgument)
	}
	g.ensureLocked()

	if _, exists := g.procs[pid]; exists {
		return ProcRecord{}, g.rejectLocked(ErrProcExists)
	}
	if g.liveCount >= g.cfg.MaxProcs {
		return ProcRecord{}, g.rejectLocked(ErrProcLimit)
	}

	record := ProcRecord{
		PID:    pid,
		UID:    uid,
		Tier:   DumpTierOpen,
		Source: DumpSourceRegistered,
		Epoch:  1,
	}
	node := &gateProcess{record: record}
	g.procs[pid] = node
	appendLinkedLocked(g, node)
	g.liveCount++
	g.stats.Registered++
	return node.record, nil
}

func (g *DumpGate) SetDumpable(pid string, dumpable bool, epoch uint64) (ProcRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" {
		return ProcRecord{}, g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return ProcRecord{}, g.rejectLocked(ErrProcUnknown)
	}
	if node.record.Exited {
		return node.record, g.rejectLocked(ErrProcGone)
	}
	if epoch != node.record.Epoch {
		return ProcRecord{}, g.rejectLocked(ErrStaleEpoch)
	}

	node.record.Epoch++
	if dumpable {
		node.record.Tier = DumpTierOpen
	} else {
		node.record.Tier = DumpTierDenied
	}
	node.record.Source = DumpSourceFlag
	return node.record, nil
}

func (g *DumpGate) Dumpable(pid string, epoch uint64) (DumpVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" {
		return DumpVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return DumpVerdict{}, g.rejectLocked(ErrProcUnknown)
	}
	if node.record.Exited {
		verdict := ownerVerdictLocked(node)
		verdict.Reason = DumpGone
		return verdict, g.rejectLocked(ErrProcGone)
	}
	if epoch != node.record.Epoch {
		return DumpVerdict{}, g.rejectLocked(ErrStaleEpoch)
	}

	node.record.Checks++
	g.stats.Checks++
	return ownerVerdictLocked(node), nil
}

func (g *DumpGate) DumpableAll() []DumpVerdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	verdicts := make([]DumpVerdict, 0, g.liveCount)
	for node := g.head; node != nil; node = node.next {
		if node.record.Exited {
			continue
		}
		node.record.Checks++
		g.stats.Checks++
		verdicts = append(verdicts, ownerVerdictLocked(node))
	}
	sort.Slice(verdicts, func(i, j int) bool { return verdicts[i].PID < verdicts[j].PID })
	return verdicts
}

func (g *DumpGate) ExecSetuid(pid, uid string, epoch uint64) (CredChange, error) {
	return g.changeCredentials(pid, uid, epoch, true)
}

func (g *DumpGate) Setuid(pid, uid string, epoch uint64) (CredChange, error) {
	return g.changeCredentials(pid, uid, epoch, false)
}

func (g *DumpGate) changeCredentials(pid, uid string, epoch uint64, exec bool) (CredChange, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" || uid == "" {
		return CredChange{}, g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return CredChange{}, g.rejectLocked(ErrProcUnknown)
	}
	if node.record.Exited {
		return CredChange{}, g.rejectLocked(ErrProcGone)
	}
	if epoch != node.record.Epoch {
		return CredChange{}, g.rejectLocked(ErrStaleEpoch)
	}
	if uid == node.record.UID {
		return CredChange{}, g.rejectLocked(ErrInvalidArgument)
	}

	oldEpoch := node.record.Epoch
	newEpoch := oldEpoch + 1
	newTier := suidTier(g.cfg.SuidDumpable)
	change := CredChange{
		PID:      pid,
		OldUID:   node.record.UID,
		NewUID:   uid,
		OldEpoch: oldEpoch,
		NewEpoch: newEpoch,
		Tier:     newTier,
		Source:   DumpSourceSuid,
	}

	node.record.UID = uid
	node.record.Epoch = newEpoch
	node.record.Tier = newTier
	node.record.Source = DumpSourceSuid
	node.trace = append(node.trace, change)
	if exec {
		g.stats.Execs++
	}
	return change, nil
}

func (g *DumpGate) Exit(pid string, epoch uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" {
		return g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return g.rejectLocked(ErrProcUnknown)
	}
	if epoch != node.record.Epoch {
		return g.rejectLocked(ErrStaleEpoch)
	}
	if node.record.Exited {
		return g.rejectLocked(ErrProcGone)
	}

	node.record.Exited = true
	g.liveCount--
	return nil
}

func (g *DumpGate) Reap() (ReapReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	budget := g.cfg.MaxProcs
	if budget <= 0 {
		return ReapReport{}, g.rejectLocked(ErrInvalidArgument)
	}
	g.stats.Reaps++

	report := ReapReport{Generation: g.generation}
	current := g.reapCursor
	if current == nil {
		current = g.head
	}

	for current != nil && report.Examined < budget {
		next := current.next
		report.Examined++
		if current.record.Exited {
			delete(g.procs, current.record.PID)
			removeLinkedLocked(g, current)
			report.Reclaimed++
		}
		current = next
	}

	if current == nil {
		g.reapCursor = g.head
	} else {
		g.reapCursor = current
	}
	report.BudgetLeft = budget - report.Examined
	return report, nil
}

func (g *DumpGate) RequestDump(pid, requester string, epoch uint64) (DumpVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" || requester == "" {
		return DumpVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return DumpVerdict{}, g.rejectLocked(ErrProcUnknown)
	}
	if node.record.Exited {
		verdict := baseVerdict(node.record)
		verdict.Allowed = false
		verdict.Reason = DumpGone
		return verdict, g.rejectLocked(ErrProcGone)
	}
	if epoch != node.record.Epoch {
		return DumpVerdict{}, g.rejectLocked(ErrStaleEpoch)
	}

	node.record.Checks++
	node.record.Requests++
	g.stats.Checks++
	g.stats.Requests++

	verdict, err := requestVerdictLocked(node.record, requester)
	if err != nil {
		g.stats.DeniedTotal++
		g.stats.Rejected++
		return verdict, err
	}
	return verdict, nil
}

func (g *DumpGate) Configure(cfg DumpConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validDumpConfig(cfg) {
		return g.rejectLocked(ErrInvalidArgument)
	}
	if g.liveCount > cfg.MaxProcs {
		return g.rejectLocked(fmt.Errorf("%w: capacity cannot hold live processes", ErrInvalidArgument))
	}

	g.cfg = cfg
	g.generation++
	g.stats.Generation = g.generation
	return nil
}

func (g *DumpGate) Recompute(pid string, epoch uint64) (ProcRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pid == "" {
		return ProcRecord{}, g.rejectLocked(ErrInvalidArgument)
	}
	node, ok := g.procs[pid]
	if !ok {
		return ProcRecord{}, g.rejectLocked(ErrProcUnknown)
	}
	if node.record.Exited {
		return node.record, g.rejectLocked(ErrProcGone)
	}
	if epoch != node.record.Epoch {
		return ProcRecord{}, g.rejectLocked(ErrStaleEpoch)
	}

	node.record.Epoch++
	node.record.Tier = suidTier(g.cfg.SuidDumpable)
	node.record.Source = DumpSourceSuid
	return node.record, nil
}

func (g *DumpGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	total := 0
	for _, node := range g.procs {
		total += int(unsafe.Sizeof(*node)) + 96
		record := node.record
		total += len(record.PID) + len(record.UID) + len(record.Tier) + len(record.Source)
		for _, change := range node.trace {
			total += int(unsafe.Sizeof(change))
			total += len(change.PID) + len(change.OldUID) + len(change.NewUID)
			total += len(change.Tier) + len(change.Source)
		}
	}
	return total
}

func (g *DumpGate) Audit() (DumpAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	audit := DumpAudit{Generation: g.generation}
	seen := make(map[string]struct{}, len(g.procs))
	linkedCount := 0
	exited := 0
	inconsistent := 0

	for node := g.head; node != nil; node = node.next {
		linkedCount++
		record := node.record
		if g.procs[record.PID] != node {
			inconsistent++
		}
		if _, duplicate := seen[record.PID]; duplicate {
			inconsistent++
		}
		seen[record.PID] = struct{}{}
		if node.prev != nil && node.prev.next != node {
			inconsistent++
		}
		if node.next != nil && node.next.prev != node {
			inconsistent++
		}
		if record.PID == "" || record.UID == "" || record.Epoch == 0 ||
			!validTier(record.Tier) || !validSource(record.Source) {
			inconsistent++
		}
		if record.Exited {
			exited++
			audit.Exited++
			continue
		}
		switch record.Tier {
		case DumpTierOpen:
			audit.Open++
		case DumpTierRestricted, DumpTierRootOnly:
			audit.Restricted++
		case DumpTierDenied:
			audit.Denied++
		}
	}

	if (g.head == nil) != (g.tail == nil) {
		inconsistent++
	}
	if g.head != nil && g.head.prev != nil {
		inconsistent++
	}
	if g.tail != nil && g.tail.next != nil {
		inconsistent++
	}
	if g.reapCursor != nil && g.procs[g.reapCursor.record.PID] != g.reapCursor {
		inconsistent++
	}
	if len(g.procs) != linkedCount || len(seen) != linkedCount {
		inconsistent++
	}
	if g.liveCount != linkedCount-exited {
		inconsistent++
	}
	audit.Procs = g.liveCount
	audit.Inconsistent = inconsistent
	return audit, nil
}
