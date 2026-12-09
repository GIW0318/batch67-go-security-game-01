package task

import (
	"sort"
	"strings"
)

func validClientBinding(b ClientBinding) error {
	if err := validateDUID(b.DUID); err != nil {
		return err
	}
	if strings.TrimSpace(b.Link) == "" {
		return ErrBadLink
	}
	return nil
}

func sameDUIDAndIAID(a, b ClientBinding) bool {
	return a.DUID == b.DUID && a.IAID == b.IAID
}

func normalizeBlockSize(size int) (int, error) {
	if size == 0 {
		return 1, nil
	}
	if size < 0 || size > MaxLeaseBlockSize || !isPowerOfTwo(size) {
		return 0, ErrBadBlockSize
	}
	return size, nil
}

func validStoredBlockSize(size int) bool {
	return size > 0 && size <= MaxLeaseBlockSize && isPowerOfTwo(size)
}

func checkLeaseClockLocked(lease Lease, now int64) error {
	if now < lease.BoundAt {
		return ErrBadClock
	}
	if now >= lease.ExpiresAt {
		return ErrLeaseExpired
	}
	return nil
}

func installLeaseRangeLocked(g *Dhcpv6PdLeaseGate, start, size int, lease Lease) {
	owner := LeaseOwner{Binding: lease.Binding, Generation: lease.Generation}
	for i := 0; i < size; i++ {
		index := start + i
		g.segments[index] = segmentLeased
		g.owners[index] = owner
	}
}

func releaseLeaseRangeLocked(g *Dhcpv6PdLeaseGate, lease Lease) {
	start := segmentIndex(lease.Prefix)
	delete(g.leases, lease.Binding)
	g.clearRangeLocked(start, lease.Size)
}

func (g *Dhcpv6PdLeaseGate) findOperationLeaseLocked(binding ClientBinding, prefix Prefix) (Lease, error) {
	index := segmentIndex(prefix)

	if current, ok := g.leases[binding]; ok {
		if current.Prefix == prefix {
			return current, nil
		}
		if owner, ok := g.owners[index]; ok &&
			sameDUIDAndIAID(owner.Binding, binding) && owner.Binding.Link != binding.Link {
			return Lease{}, ErrLinkMismatch
		}
		return Lease{}, ErrLeaseMismatch
	}

	if previous, ok := g.lastClient[binding]; ok {
		if previous.Prefix != prefix {
			if owner, ok := g.owners[index]; ok &&
				sameDUIDAndIAID(owner.Binding, binding) && owner.Binding.Link != binding.Link {
				return Lease{}, ErrLinkMismatch
			}
			return Lease{}, ErrLeaseMismatch
		}
		return Lease{}, ErrLeaseNotFound
	}

	if owner, ok := g.owners[index]; ok {
		if sameDUIDAndIAID(owner.Binding, binding) {
			if owner.Binding.Link != binding.Link {
				return Lease{}, ErrLinkMismatch
			}
			return Lease{}, ErrLeaseNotFound
		}
		return Lease{}, ErrLeaseNotFound
	}

	if previous, ok := g.lastPrefix[index]; ok &&
		sameDUIDAndIAID(previous.Binding, binding) && previous.Binding.Link != binding.Link {
		return Lease{}, ErrLinkMismatch
	}

	return Lease{}, ErrLeaseNotFound
}

func (g *Dhcpv6PdLeaseGate) findRebindLeaseLocked(binding ClientBinding, prefix Prefix) (Lease, error) {
	if current, ok := g.leases[binding]; ok {
		if current.Prefix != prefix {
			return Lease{}, ErrLeaseMismatch
		}
		return current, nil
	}

	index := segmentIndex(prefix)
	if owner, ok := g.owners[index]; ok && sameDUIDAndIAID(owner.Binding, binding) {
		current, exists := g.leases[owner.Binding]
		if !exists || current.Prefix != prefix {
			return Lease{}, ErrLeaseNotFound
		}
		return current, nil
	}

	return g.findOperationLeaseLocked(binding, prefix)
}

// Allocate admits one strictly validated prefix block and binds it to the
// complete DUID/IAID/link identity.
func (g *Dhcpv6PdLeaseGate) Allocate(req LeaseRequest) (lease Lease, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if req.Now < 0 {
		return Lease{}, ErrBadClock
	}
	if err = validClientBinding(req.Binding); err != nil {
		return Lease{}, err
	}
	size, err := normalizeBlockSize(req.Size)
	if err != nil {
		return Lease{}, err
	}
	preferred, valid, err := normalizeLifetimes(req.Preferred, req.Valid, g.cfg)
	if err != nil {
		return Lease{}, err
	}
	if err = g.validateRelayLocked(req.HasRelay, req.Relay, req.Binding); err != nil {
		return Lease{}, err
	}
	if _, busy := g.leases[req.Binding]; busy {
		return Lease{}, ErrClientBusy
	}
	if len(g.leases) >= MaxDelegatedPrefixes {
		return Lease{}, ErrPoolExhausted
	}

	start := 0
	if req.HasHint {
		start, err = g.admitHintLocked(req, size)
		if err != nil {
			return Lease{}, err
		}
	} else {
		var found bool
		start, found = g.findFreeBlockLocked(size)
		if !found {
			return Lease{}, ErrBlockUnavailable
		}
	}

	prefix := req.Hint
	if !req.HasHint {
		prefix = childPrefixFromPool(g.cfg.Pool, g.cfg.DelegatedBits, start)
	}
	t1, t2, expiresAt := timerSet(req.Now, valid)
	lease = Lease{
		Binding:    req.Binding,
		Prefix:     prefix,
		Size:       size,
		Preferred:  preferred,
		Valid:      valid,
		T1:         t1,
		T2:         t2,
		BoundAt:    req.Now,
		ExpiresAt:  expiresAt,
		State:      LeaseBound,
		Generation: 1,
	}

	g.leases[lease.Binding] = lease
	installLeaseRangeLocked(g, start, size, lease)
	g.refreshActiveLocked()
	g.stats.Allocated++
	g.bumpSequenceLocked()
	g.consumeEnvelopeLocked(req.HasRelay, req.Relay)
	return lease, nil
}

// Renew extends an active lease from its exact current link before the
// applicable renew window closes.
func (g *Dhcpv6PdLeaseGate) Renew(req RenewRequest) (renewed Lease, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if err = validClientBinding(req.Binding); err != nil {
		return Lease{}, err
	}
	if err = g.validateRelayLocked(req.HasRelay, req.Relay, req.Binding); err != nil {
		return Lease{}, err
	}
	current, err := g.findOperationLeaseLocked(req.Binding, req.Prefix)
	if err != nil {
		return Lease{}, err
	}
	if err = checkLeaseClockLocked(current, req.Now); err != nil {
		return Lease{}, err
	}
	preferred, valid, err := normalizeLifetimes(req.Preferred, req.Valid, g.cfg)
	if err != nil {
		return Lease{}, err
	}
	if req.Now >= current.T2 {
		return Lease{}, ErrRebindRequired
	}

	start := segmentIndex(current.Prefix)
	t1, t2, expiresAt := timerSet(req.Now, valid)
	renewed = current
	renewed.Preferred = preferred
	renewed.Valid = valid
	renewed.T1 = t1
	renewed.T2 = t2
	renewed.BoundAt = req.Now
	renewed.ExpiresAt = expiresAt
	renewed.State = LeaseRenewing
	renewed.Generation = current.Generation + 1

	g.leases[renewed.Binding] = renewed
	installLeaseRangeLocked(g, start, current.Size, renewed)
	if current.State == LeaseBound && req.Now == current.T1 {
		g.rebindAfter[renewed.Binding] = minInt64(current.T2, renewed.T2)
	} else {
		g.rebindAfter[renewed.Binding] = renewed.T2
	}
	g.stats.Renewed++
	g.bumpSequenceLocked()
	g.consumeEnvelopeLocked(req.HasRelay, req.Relay)
	return renewed, nil
}

// Rebind keeps the prefix block and moves the complete binding to a new link
// once the rebind window is open.
func (g *Dhcpv6PdLeaseGate) Rebind(req RebindRequest) (rebound Lease, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if err = validClientBinding(req.Binding); err != nil {
		return Lease{}, err
	}
	if err = g.validateRelayLocked(req.HasRelay, req.Relay, req.Binding); err != nil {
		return Lease{}, err
	}
	current, err := g.findRebindLeaseLocked(req.Binding, req.Prefix)
	if err != nil {
		return Lease{}, err
	}
	if err = checkLeaseClockLocked(current, req.Now); err != nil {
		return Lease{}, err
	}
	preferred, valid, err := normalizeLifetimes(req.Preferred, req.Valid, g.cfg)
	if err != nil {
		return Lease{}, err
	}
	windowStart := current.T2
	if edge, ok := g.rebindAfter[current.Binding]; ok {
		windowStart = edge
	}
	if req.Now < windowStart {
		return Lease{}, ErrRebindTooEarly
	}

	start := segmentIndex(current.Prefix)
	oldBinding := current.Binding
	t1, t2, expiresAt := timerSet(req.Now, valid)
	rebound = current
	rebound.Binding = req.Binding
	rebound.Preferred = preferred
	rebound.Valid = valid
	rebound.T1 = t1
	rebound.T2 = t2
	rebound.BoundAt = req.Now
	rebound.ExpiresAt = expiresAt
	rebound.State = LeaseRebinding
	rebound.Generation = current.Generation + 1

	delete(g.leases, oldBinding)
	g.leases[rebound.Binding] = rebound
	installLeaseRangeLocked(g, start, current.Size, rebound)
	g.rebindAfter[rebound.Binding] = rebound.T2
	delete(g.rebindAfter, oldBinding)
	g.stats.Rebound++
	g.bumpSequenceLocked()
	g.consumeEnvelopeLocked(req.HasRelay, req.Relay)
	return rebound, nil
}

// Release returns one active block to the free pool. Replaying an old release
// after identity replacement has no effect on the new lease.
func (g *Dhcpv6PdLeaseGate) Release(req ReleaseRequest) (err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if err = validClientBinding(req.Binding); err != nil {
		return err
	}
	if err = g.validateRelayLocked(req.HasRelay, req.Relay, req.Binding); err != nil {
		return err
	}
	current, err := g.findOperationLeaseLocked(req.Binding, req.Prefix)
	if err != nil {
		return err
	}
	if err = checkLeaseClockLocked(current, req.Now); err != nil {
		return err
	}

	start := segmentIndex(current.Prefix)
	releaseLeaseRangeLocked(g, current)
	removed := current
	removed.State = LeaseReleased
	g.lastClient[current.Binding] = removed
	g.lastPrefix[start] = removed
	delete(g.rebindAfter, current.Binding)
	g.stats.Released++
	g.refreshActiveLocked()
	g.bumpSequenceLocked()
	g.consumeEnvelopeLocked(req.HasRelay, req.Relay)
	return nil
}

// Decline revokes an active block and places its full range in quarantine.
func (g *Dhcpv6PdLeaseGate) Decline(req DeclineRequest) (record ConflictRecord, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if err = validClientBinding(req.Binding); err != nil {
		return ConflictRecord{}, err
	}
	if err = g.validateRelayLocked(req.HasRelay, req.Relay, req.Binding); err != nil {
		return ConflictRecord{}, err
	}
	current, err := g.findOperationLeaseLocked(req.Binding, req.Prefix)
	if err != nil {
		return ConflictRecord{}, err
	}
	if err = checkLeaseClockLocked(current, req.Now); err != nil {
		return ConflictRecord{}, err
	}

	start := segmentIndex(current.Prefix)
	record = ConflictRecord{
		Prefix:          current.Prefix,
		Size:            current.Size,
		Binding:         current.Binding,
		Reason:          req.Reason,
		DeclinedAt:      req.Now,
		QuarantineUntil: req.Now + g.cfg.Quarantine,
	}

	releaseLeaseRangeLocked(g, current)
	for i := 0; i < current.Size; i++ {
		index := start + i
		g.segments[index] = segmentQuarantined
		g.quarantineIndex[index] = start
	}
	g.quarantines[start] = record

	removed := current
	removed.State = LeaseDeclined
	g.lastClient[current.Binding] = removed
	g.lastPrefix[start] = removed
	delete(g.rebindAfter, current.Binding)
	g.stats.Declined++
	g.stats.Conflicts = len(g.quarantines)
	g.refreshActiveLocked()
	g.bumpSequenceLocked()
	g.consumeEnvelopeLocked(req.HasRelay, req.Relay)
	return record, nil
}

// ReclaimExpired clears due quarantine windows and reclaims leases at their
// inclusive expiry boundary.
func (g *Dhcpv6PdLeaseGate) ReclaimExpired(now int64) (reclaimed int, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		if err != nil {
			g.stats.Rejected++
		}
	}()

	if now < 0 {
		return 0, ErrBadClock
	}

	quarantineStarts := make([]int, 0, len(g.quarantines))
	for start := range g.quarantines {
		quarantineStarts = append(quarantineStarts, start)
	}
	sort.Ints(quarantineStarts)
	for _, start := range quarantineStarts {
		record := g.quarantines[start]
		if now < record.QuarantineUntil {
			continue
		}
		delete(g.quarantines, start)
		for i := 0; i < record.Size; i++ {
			index := start + i
			if g.quarantineIndex[index] == start {
				delete(g.quarantineIndex, index)
			}
			g.segments[index] = segmentFree
		}
	}
	g.stats.Conflicts = len(g.quarantines)

	leases := make([]Lease, 0, len(g.leases))
	for _, current := range g.leases {
		leases = append(leases, current)
	}
	sort.Slice(leases, func(i, j int) bool {
		return segmentIndex(leases[i].Prefix) < segmentIndex(leases[j].Prefix)
	})
	for _, current := range leases {
		if now < current.ExpiresAt {
			continue
		}
		start := segmentIndex(current.Prefix)
		releaseLeaseRangeLocked(g, current)
		expired := current
		expired.State = LeaseExpired
		g.lastClient[current.Binding] = expired
		g.lastPrefix[start] = expired
		delete(g.rebindAfter, current.Binding)
		reclaimed++
		g.stats.Expired++
	}

	g.refreshActiveLocked()
	g.bumpSequenceLocked()
	return reclaimed, nil
}

// LeaseByClient returns the active lease for one complete binding key.
func (g *Dhcpv6PdLeaseGate) LeaseByClient(binding ClientBinding) (Lease, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	lease, ok := g.leases[binding]
	return lease, ok
}

// PrefixOwner returns the owner of any segment inside a delegated block.
func (g *Dhcpv6PdLeaseGate) PrefixOwner(prefix Prefix) (LeaseOwner, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	owner, ok := g.owners[segmentIndex(prefix)]
	return owner, ok
}

// QuarantineFor returns the conflict record covering a quarantined segment.
func (g *Dhcpv6PdLeaseGate) QuarantineFor(prefix Prefix) (ConflictRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	index := segmentIndex(prefix)
	if start, ok := g.quarantineIndex[index]; ok {
		record, exists := g.quarantines[start]
		return record, exists
	}
	record, ok := g.quarantines[index]
	return record, ok
}

// Stats returns a point-in-time statistics copy.
func (g *Dhcpv6PdLeaseGate) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats.Active = len(g.leases)
	g.stats.Conflicts = len(g.quarantines)
	return g.stats
}

// PoolUsage returns occupied segment count and configured pool segment count.
func (g *Dhcpv6PdLeaseGate) PoolUsage() (used, total int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, kind := range g.segments {
		if kind != segmentFree {
			used++
		}
	}
	return used, g.total
}

// LargestFreeBlock returns the longest contiguous run of free segments.
func (g *Dhcpv6PdLeaseGate) LargestFreeBlock() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	largest := 0
	current := 0
	for _, kind := range g.segments {
		if kind == segmentFree {
			current++
			if current > largest {
				largest = current
			}
		} else {
			current = 0
		}
	}
	return largest
}

// Leases returns active leases ordered by prefix coordinate.
func (g *Dhcpv6PdLeaseGate) Leases() []Lease {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]Lease, 0, len(g.leases))
	for _, lease := range g.leases {
		out = append(out, lease)
	}
	sort.Slice(out, func(i, j int) bool {
		left := segmentIndex(out[i].Prefix)
		right := segmentIndex(out[j].Prefix)
		if left != right {
			return left < right
		}
		return leaseBindingKey(out[i].Binding) < leaseBindingKey(out[j].Binding)
	})
	return out
}

// Conflicts returns quarantine records ordered by prefix coordinate.
func (g *Dhcpv6PdLeaseGate) Conflicts() []ConflictRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ConflictRecord, 0, len(g.quarantines))
	for _, record := range g.quarantines {
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool {
		return segmentIndex(out[i].Prefix) < segmentIndex(out[j].Prefix)
	})
	return out
}

func leaseBindingKey(binding ClientBinding) string {
	return binding.DUID.String() + "/" + itoaUint32(binding.IAID) + "/" + binding.Link
}

func itoaUint32(value uint32) string {
	if value == 0 {
		return "0"
	}
	var buffer [16]byte
	pos := len(buffer)
	for value > 0 {
		pos--
		buffer[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buffer[pos:])
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// Snapshot returns a deep value copy of the authoritative gate state.
func (g *Dhcpv6PdLeaseGate) Snapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats.Active = len(g.leases)
	g.stats.Conflicts = len(g.quarantines)
	leases := make([]Lease, 0, len(g.leases))
	for _, lease := range g.leases {
		leases = append(leases, lease)
	}
	sort.Slice(leases, func(i, j int) bool {
		left := segmentIndex(leases[i].Prefix)
		right := segmentIndex(leases[j].Prefix)
		if left != right {
			return left < right
		}
		return leaseBindingKey(leases[i].Binding) < leaseBindingKey(leases[j].Binding)
	})
	conflicts := make([]ConflictRecord, 0, len(g.quarantines))
	for _, record := range g.quarantines {
		conflicts = append(conflicts, record)
	}
	sort.Slice(conflicts, func(i, j int) bool {
		return segmentIndex(conflicts[i].Prefix) < segmentIndex(conflicts[j].Prefix)
	})
	return GateSnapshot{
		Version:       SnapshotVersion,
		Pool:          g.cfg.Pool,
		DelegatedBits: g.cfg.DelegatedBits,
		Leases:        leases,
		Conflicts:     conflicts,
		Stats:         g.stats,
		Sequence:      g.sequence,
	}, nil
}

type snapshotConflictKey struct {
	binding ClientBinding
	start   int
	size    int
}

func (g *Dhcpv6PdLeaseGate) validateSnapshotLocked(snapshot GateSnapshot) error {
	if snapshot.Version != SnapshotVersion {
		return ErrSnapshotVersion
	}
	if snapshot.Pool != g.cfg.Pool || snapshot.DelegatedBits != g.cfg.DelegatedBits {
		return ErrBadSnapshot
	}
	if snapshot.Sequence == 0 || snapshot.Sequence != snapshot.Stats.Sequence {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Active != len(snapshot.Leases) || snapshot.Stats.Conflicts != len(snapshot.Conflicts) {
		return ErrBadSnapshot
	}

	seenBindings := make(map[ClientBinding]struct{}, len(snapshot.Leases))
	occupiedSegments := make(map[int]ClientBinding)
	for _, lease := range snapshot.Leases {
		if err := validateDUID(lease.Binding.DUID); err != nil {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(lease.Binding.Link) == "" {
			return ErrBadSnapshot
		}
		if lease.Prefix.Bits != uint8(snapshot.DelegatedBits) {
			return ErrBadSnapshot
		}
		if !prefixInsidePool(lease.Prefix, snapshot.Pool) {
			return ErrBadSnapshot
		}
		if !validStoredBlockSize(lease.Size) {
			return ErrBadSnapshot
		}
		size := lease.Size
		start := segmentIndex(lease.Prefix)
		if start < 0 || start+size > g.total {
			return ErrBadSnapshot
		}
		if size > 1 && start%size != 0 {
			return ErrBadSnapshot
		}
		if lease.Preferred <= 0 || lease.Valid <= 0 || lease.Preferred > lease.Valid {
			return ErrBadSnapshot
		}
		wantT1, wantT2, wantExpires := timerSet(lease.BoundAt, lease.Valid)
		if lease.BoundAt < 0 || lease.T1 != wantT1 || lease.T2 != wantT2 || lease.ExpiresAt != wantExpires {
			return ErrBadSnapshot
		}
		if lease.Generation == 0 {
			return ErrBadSnapshot
		}
		if lease.State != LeaseBound && lease.State != LeaseRenewing && lease.State != LeaseRebinding {
			return ErrBadSnapshot
		}
		if _, duplicate := seenBindings[lease.Binding]; duplicate {
			return ErrBadSnapshot
		}
		seenBindings[lease.Binding] = struct{}{}
		for i := 0; i < size; i++ {
			index := start + i
			if owner, overlap := occupiedSegments[index]; overlap && owner != lease.Binding {
				return ErrBadSnapshot
			}
			occupiedSegments[index] = lease.Binding
		}
	}

	seenConflicts := make(map[snapshotConflictKey]struct{}, len(snapshot.Conflicts))
	conflictSegments := make(map[int]struct{})
	for _, conflict := range snapshot.Conflicts {
		if err := validateDUID(conflict.Binding.DUID); err != nil {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(conflict.Binding.Link) == "" {
			return ErrBadSnapshot
		}
		if conflict.Prefix.Bits != uint8(snapshot.DelegatedBits) {
			return ErrBadSnapshot
		}
		if !prefixInsidePool(conflict.Prefix, snapshot.Pool) {
			return ErrBadSnapshot
		}
		if !validStoredBlockSize(conflict.Size) {
			return ErrBadSnapshot
		}
		size := conflict.Size
		start := segmentIndex(conflict.Prefix)
		if start < 0 || start+size > g.total {
			return ErrBadSnapshot
		}
		if size > 1 && start%size != 0 {
			return ErrBadSnapshot
		}
		if conflict.DeclinedAt < 0 || conflict.QuarantineUntil < conflict.DeclinedAt {
			return ErrBadSnapshot
		}
		key := snapshotConflictKey{binding: conflict.Binding, start: start, size: size}
		if _, duplicate := seenConflicts[key]; duplicate {
			return ErrBadSnapshot
		}
		seenConflicts[key] = struct{}{}
		for i := 0; i < size; i++ {
			index := start + i
			if _, leased := occupiedSegments[index]; leased {
				return ErrBadSnapshot
			}
			if _, overlaps := conflictSegments[index]; overlaps {
				return ErrBadSnapshot
			}
			conflictSegments[index] = struct{}{}
		}
	}

	return nil
}

// RestoreSnapshot validates the complete snapshot before replacing any live
// state, so a rejected snapshot leaves the gate unchanged.
func (g *Dhcpv6PdLeaseGate) RestoreSnapshot(snapshot GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.validateSnapshotLocked(snapshot); err != nil {
		return err
	}

	segments := make([]segmentKind, g.total)
	owners := make(map[int]LeaseOwner, len(snapshot.Leases))
	leases := make(map[ClientBinding]Lease, len(snapshot.Leases))
	rebindAfter := make(map[ClientBinding]int64, len(snapshot.Leases))
	for _, lease := range snapshot.Leases {
		start := segmentIndex(lease.Prefix)
		leases[lease.Binding] = lease
		rebindAfter[lease.Binding] = lease.T2
		owner := LeaseOwner{Binding: lease.Binding, Generation: lease.Generation}
		for i := 0; i < lease.Size; i++ {
			index := start + i
			segments[index] = segmentLeased
			owners[index] = owner
		}
	}

	quarantines := make(map[int]ConflictRecord, len(snapshot.Conflicts))
	quarantineIndex := make(map[int]int)
	for _, conflict := range snapshot.Conflicts {
		start := segmentIndex(conflict.Prefix)
		quarantines[start] = conflict
		for i := 0; i < conflict.Size; i++ {
			index := start + i
			segments[index] = segmentQuarantined
			quarantineIndex[index] = start
		}
	}

	g.segments = segments
	g.owners = owners
	g.leases = leases
	g.quarantines = quarantines
	g.quarantineIndex = quarantineIndex
	g.rebindAfter = rebindAfter
	g.lastClient = make(map[ClientBinding]Lease)
	g.lastPrefix = make(map[int]Lease)
	g.stats = snapshot.Stats
	g.stats.Active = len(leases)
	g.stats.Conflicts = len(quarantines)
	g.sequence = snapshot.Sequence
	g.stats.Sequence = snapshot.Sequence
	return nil
}
