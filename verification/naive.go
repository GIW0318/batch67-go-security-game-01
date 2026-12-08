package verification

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"sync"

	impl "gsb/batch67-go-safety-net-12"
)

// NaiveGate is the deliberately vulnerable reference implementation of the
// gate described by the task brief. It reproduces the three defect classes
// at runtime so the measurement harness can prove it has teeth:
//
//  1. a consumed one-time token is reprocessed with a full scalar/element
//     pass (the single handshake is counted twice);
//  2. an out-of-set group is silently rewritten to the default group and the
//     exchange continues at weaker strength;
//  3. a confirm mismatch only clears the received confirm field while the
//     temporary scalar/element commitment stays in the record and is reused
//     by the next frame to complete authentication.
//
// It implements GateAPI with the same observable surface as the production
// gate so the identical attack matrix drives both.
type NaiveGate struct {
	mu     sync.Mutex
	cfg    impl.SaeConfig
	peers  map[string]*naivePeer
	pmks   map[string]impl.PMKEntry
	stats  impl.SaeStats
	totals impl.OperationCounters
	seq    uint64
}

type naivePeer struct {
	address       string
	state         string
	generation    uint64
	token         string
	attempts      int
	group         uint16
	scalar        []byte
	element       []byte
	confirm       []byte
	authenticated bool
	computePasses int
	scalarOps     uint64
	elementOps    uint64
}

// NewNaiveGate builds the vulnerable reference with the supplied bounds.
func NewNaiveGate(cfg impl.SaeConfig) *NaiveGate {
	return &NaiveGate{
		cfg:   cfg,
		peers: make(map[string]*naivePeer),
		pmks:  make(map[string]impl.PMKEntry),
	}
}

func (n *NaiveGate) Begin(address string) (impl.AntiFloodToken, error) {
	if address == "" {
		return impl.AntiFloodToken{}, impl.ErrInvalidArgument
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	peer := n.peers[address]
	if peer == nil {
		peer = &naivePeer{address: address, state: impl.StateTokenIssued}
		n.peers[address] = peer
	}
	peer.generation++
	peer.token = fmt.Sprintf("%s:%d", address, peer.generation)
	peer.state = impl.StateTokenIssued
	peer.group = 0
	peer.scalar = nil
	peer.element = nil
	peer.confirm = nil
	peer.authenticated = false
	n.stats.TokensIssued++
	return impl.AntiFloodToken{
		Value:      peer.token,
		Address:    address,
		Epoch:      0,
		Generation: peer.generation,
	}, nil
}

func (n *NaiveGate) SubmitCommit(address string, msg impl.CommitMessage) (impl.CommitVerdict, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	peer := n.peers[address]
	if peer == nil {
		return impl.CommitVerdict{}, impl.ErrPeerNotFound
	}
	peer.attempts++
	n.stats.Attempts++

	// Defect 1: no token generation / one-time / replay check. Every frame
	// carrying any token value pays the complete scalar+element stage.
	n.chargeComputeLocked(peer)

	// Defect 2: the group whitelist is ignored for negotiation; an unknown
	// weak group is silently replaced by the default group 19.
	group := msg.Group
	if !naiveGroupAllowed(n.cfg.AllowedGroups, group) {
		group = NaiveDefaultGroup
	}

	peer.group = group
	peer.scalar = append([]byte(nil), msg.Scalar...)
	peer.element = append([]byte(nil), msg.Element...)
	peer.state = impl.StateCommitAccepted
	n.stats.Computed++

	return impl.CommitVerdict{
		Accepted: true,
		Computed: true,
		Reason:   impl.ReasonCommitOK,
		Attempts: peer.attempts,
	}, nil
}

func (n *NaiveGate) DeriveConfirm(address string) ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	peer := n.peers[address]
	if peer == nil {
		return nil, impl.ErrPeerNotFound
	}
	if peer.state != impl.StateCommitAccepted || len(peer.scalar) == 0 || len(peer.element) == 0 {
		return nil, impl.ErrStateMismatch
	}
	return naiveConfirmValue(peer), nil
}

func (n *NaiveGate) Confirm(address string, value []byte) (impl.ConfirmVerdict, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	peer := n.peers[address]
	if peer == nil {
		return impl.ConfirmVerdict{}, impl.ErrPeerNotFound
	}
	if peer.state != impl.StateCommitAccepted {
		return impl.ConfirmVerdict{Reason: impl.ReasonConfirmFail}, impl.ErrStateMismatch
	}

	// The received confirm field is retained while the exchange is live.
	peer.confirm = append([]byte(nil), value...)
	expected := naiveConfirmValue(peer)
	if subtle.ConstantTimeCompare(value, expected) != 1 {
		n.stats.ConfirmFailure++
		// Defect 3: only the confirm field is cleared. The temporary
		// scalar/element commitment and the commit-accepted state survive,
		// so the next frame can reuse them.
		peer.confirm = nil
		return impl.ConfirmVerdict{Reason: impl.ReasonConfirmFail}, impl.ErrConfirmMismatch
	}

	n.stats.ConfirmSuccess++
	n.seq++
	n.pmks[address] = impl.PMKEntry{
		Address:      address,
		KeyID:        fmt.Sprintf("naive-pmk-%d", n.seq),
		Generation:   peer.generation,
		CreatedEpoch: 0,
	}
	n.stats.PMKCached++
	peer.state = impl.StateAuthenticated
	peer.authenticated = true
	return impl.ConfirmVerdict{
		Authenticated: true,
		Reason:        impl.ReasonConfirmOK,
		Generation:    peer.generation,
		PMKCached:     true,
	}, nil
}

func (n *NaiveGate) PeerState(address string) (impl.PeerSnapshot, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	peer, ok := n.peers[address]
	if !ok {
		return impl.PeerSnapshot{}, false
	}
	return impl.PeerSnapshot{
		Address:       peer.address,
		State:         peer.state,
		Generation:    peer.generation,
		Attempts:      peer.attempts,
		Group:         peer.group,
		HasCommit:     len(peer.scalar) > 0 && len(peer.element) > 0,
		Authenticated: peer.authenticated,
		ComputePasses: peer.computePasses,
		ScalarOps:     peer.scalarOps,
		ElementOps:    peer.elementOps,
	}, true
}

func (n *NaiveGate) PMK(address string) (impl.PMKEntry, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entry, ok := n.pmks[address]
	return entry, ok
}

func (n *NaiveGate) PMKCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.pmks)
}

func (n *NaiveGate) Stats() impl.SaeStats {
	n.mu.Lock()
	defer n.mu.Unlock()
	stats := n.stats
	stats.Peers = len(n.peers)
	return stats
}

func (n *NaiveGate) OperationTotals() impl.OperationCounters {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.totals
}

func (n *NaiveGate) chargeComputeLocked(peer *naivePeer) {
	for i := 0; i < n.cfg.ScalarSize; i++ {
		_ = naiveMix(uint64(peer.scalarOps+uint64(i)), byte(i+1))
		peer.scalarOps++
		n.totals.ScalarOps++
	}
	for i := 0; i < n.cfg.ElementSize; i++ {
		_ = naiveMix(uint64(peer.elementOps+uint64(i)), byte(i+1))
		peer.elementOps++
		n.totals.ElementOps++
	}
	peer.computePasses++
	n.totals.ComputePasses++
}

func naiveGroupAllowed(allowed []uint16, group uint16) bool {
	for _, candidate := range allowed {
		if candidate == group {
			return true
		}
	}
	return false
}

func naiveMix(acc uint64, word byte) uint64 {
	x := acc*0x100000001b3 ^ uint64(word)
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return x
}

func naiveConfirmValue(peer *naivePeer) []byte {
	h := sha256.New()
	var header [8]byte
	binary.BigEndian.PutUint64(header[:], peer.generation)
	h.Write(header[:])
	h.Write([]byte(peer.address))
	h.Write(peer.scalar)
	h.Write(peer.element)
	var group [2]byte
	binary.BigEndian.PutUint16(group[:], peer.group)
	h.Write(group[:])
	return h.Sum(nil)
}
