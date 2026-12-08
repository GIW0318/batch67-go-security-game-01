package task

import "strings"

const (
	cgaHashSize           = 32
	cgaInterfaceIDBytes   = 8
	minCgaSec             = 1
	maxCgaSec             = 64
	maxDigestCacheEntries = 4096
)

type cgaRouterAuthorization struct {
	LLAddr string
	LLKey  string
	Proof  string
}

type cgaAddressBinding struct {
	Prefix      string `json:"prefix"`
	PublicKey   string `json:"public_key"`
	Ext         string `json:"ext"`
	Collision   int    `json:"collision"`
	Sec         int    `json:"sec"`
	InterfaceID string `json:"interface_id"`
}

type cgaInterfaceState struct {
	name       string
	prefix     string
	sec        int
	routers    map[string]cgaRouterAuthorization
	entries    map[string]NeighborEntry
	watermarks map[string]int64
	bindings   map[string]cgaAddressBinding
	unverified int
}

func newCgaInterfaceState(name, prefix string, sec int) *cgaInterfaceState {
	return &cgaInterfaceState{
		name:       name,
		prefix:     prefix,
		sec:        sec,
		routers:    make(map[string]cgaRouterAuthorization),
		entries:    make(map[string]NeighborEntry),
		watermarks: make(map[string]int64),
		bindings:   make(map[string]cgaAddressBinding),
	}
}

func cgaAddressKey(addr CgaAddress) string {
	return addr.AddressString()
}

func cgaRouterKey(llKey, proof string) string {
	return llKey + "\x00" + proof
}

func normalizeLLAddr(lladdr string) string {
	trimmed := strings.ToLower(strings.TrimSpace(lladdr))
	return strings.NewReplacer(":", "", "-", "", " ", "", "\t", "").Replace(trimmed)
}

func isHexString(value string) bool {
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func bindingFromAddress(addr CgaAddress) cgaAddressBinding {
	return cgaAddressBinding{
		Prefix:      addr.Prefix,
		PublicKey:   addr.PublicKey,
		Ext:         addr.Ext,
		Collision:   addr.Collision,
		Sec:         addr.Sec,
		InterfaceID: addr.InterfaceID,
	}
}

func sameAddressBinding(binding cgaAddressBinding, addr CgaAddress) bool {
	return binding.Prefix == addr.Prefix &&
		binding.PublicKey == addr.PublicKey &&
		binding.Ext == addr.Ext &&
		binding.Collision == addr.Collision &&
		binding.Sec == addr.Sec &&
		binding.InterfaceID == addr.InterfaceID
}

func (st *cgaInterfaceState) authorizedRouter(lladdr, proof string) bool {
	if strings.TrimSpace(proof) == "" {
		return false
	}
	_, ok := st.routers[cgaRouterKey(normalizeLLAddr(lladdr), proof)]
	return ok
}

func timestampWithinWindow(now, timestamp, window int64) bool {
	if window < 0 {
		return false
	}
	var distance uint64
	if timestamp >= now {
		distance = uint64(timestamp) - uint64(now)
	} else {
		distance = uint64(now) - uint64(timestamp)
	}
	return distance <= uint64(window)
}

func cacheEntryExpired(timestamp, now, lifetime int64) bool {
	if lifetime < 0 {
		return true
	}
	age := now - timestamp
	return age >= 0 && age > lifetime
}
