package task

import (
	"encoding/json"
	"fmt"
	"sort"
)

const cgaSnapshotVersion = 1

type cgaSnapshot struct {
	Version    int                    `json:"version"`
	Now        int64                  `json:"now"`
	Stats      CgaStats               `json:"stats"`
	Interfaces []cgaInterfaceSnapshot `json:"interfaces"`
}

type cgaInterfaceSnapshot struct {
	Name       string              `json:"name"`
	Prefix     string              `json:"prefix"`
	Sec        int                 `json:"sec"`
	Routers    []cgaRouterSnapshot `json:"routers"`
	Entries    []NeighborEntry     `json:"entries"`
	Watermarks map[string]int64    `json:"watermarks"`
	Bindings   []cgaAddressBinding `json:"bindings"`
	Unverified int                 `json:"unverified"`
}

type cgaRouterSnapshot struct {
	LLAddr string `json:"ll_addr"`
	LLKey  string `json:"ll_key"`
	Proof  string `json:"proof"`
}

// Snapshot serialises interfaces, router authorizations, the neighbor cache,
// the timestamp watermarks and the counters.
func (s *CgaSendValidation) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot := cgaSnapshot{
		Version: cgaSnapshotVersion,
		Now:     s.now,
		Stats:   s.stats,
	}

	names := make([]string, 0, len(s.interfaces))
	for name := range s.interfaces {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		state := s.interfaces[name]
		item := cgaInterfaceSnapshot{
			Name:       state.name,
			Prefix:     state.prefix,
			Sec:        state.sec,
			Watermarks: make(map[string]int64, len(state.watermarks)),
			Unverified: state.unverified,
		}

		for _, router := range state.routers {
			item.Routers = append(item.Routers, cgaRouterSnapshot{
				LLAddr: router.LLAddr,
				LLKey:  router.LLKey,
				Proof:  router.Proof,
			})
		}

		addresses := make([]string, 0, len(state.entries))
		for address := range state.entries {
			addresses = append(addresses, address)
		}
		sort.Strings(addresses)
		for _, address := range addresses {
			item.Entries = append(item.Entries, state.entries[address])
		}

		for address, watermark := range state.watermarks {
			item.Watermarks[address] = watermark
		}

		bindingKeys := make([]string, 0, len(state.bindings))
		for address := range state.bindings {
			bindingKeys = append(bindingKeys, address)
		}
		sort.Strings(bindingKeys)
		for _, address := range bindingKeys {
			item.Bindings = append(item.Bindings, state.bindings[address])
		}

		snapshot.Interfaces = append(snapshot.Interfaces, item)
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the state from a snapshot and rejects unrecognised loads.
// Validation and construction happen before the live state is touched, so a
// rejected restore leaves the current node intact.
func (s *CgaSendValidation) Restore(data []byte) error {
	var snapshot cgaSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != cgaSnapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, snapshot.Version)
	}

	restoredInterfaces := make(map[string]*cgaInterfaceState, len(snapshot.Interfaces))
	for _, item := range snapshot.Interfaces {
		if item.Name == "" || item.Prefix == "" || item.Sec < minCgaSec || item.Sec > maxCgaSec {
			return fmt.Errorf("%w: invalid interface record", ErrBadSnapshot)
		}
		if _, duplicate := restoredInterfaces[item.Name]; duplicate {
			return fmt.Errorf("%w: duplicate interface %q", ErrBadSnapshot, item.Name)
		}
		if item.Unverified < 0 {
			return fmt.Errorf("%w: negative unverified counter", ErrBadSnapshot)
		}

		state := newCgaInterfaceState(item.Name, item.Prefix, item.Sec)
		state.unverified = item.Unverified

		for _, router := range item.Routers {
			if router.LLAddr == "" || router.Proof == "" {
				return fmt.Errorf("%w: invalid router authorization", ErrBadSnapshot)
			}
			llKey := router.LLKey
			if llKey == "" {
				llKey = normalizeLLAddr(router.LLAddr)
			}
			key := cgaRouterKey(llKey, router.Proof)
			state.routers[key] = cgaRouterAuthorization{
				LLAddr: router.LLAddr,
				LLKey:  llKey,
				Proof:  router.Proof,
			}
		}

		for _, entry := range item.Entries {
			if entry.Address == "" {
				return fmt.Errorf("%w: empty neighbor address", ErrBadSnapshot)
			}
			entry.Verified = true
			state.entries[entry.Address] = entry
		}

		for address, watermark := range item.Watermarks {
			if address == "" {
				return fmt.Errorf("%w: empty watermark key", ErrBadSnapshot)
			}
			state.watermarks[address] = watermark
		}

		for _, binding := range item.Bindings {
			address := binding.Prefix + ":" + binding.InterfaceID
			if binding.Prefix == "" || binding.InterfaceID == "" || !isHexString(binding.InterfaceID) || len(binding.InterfaceID) != 2*cgaInterfaceIDBytes {
				return fmt.Errorf("%w: invalid address binding", ErrBadSnapshot)
			}
			state.bindings[address] = binding
		}

		restoredInterfaces[item.Name] = state
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = snapshot.Now
	s.stats = snapshot.Stats
	s.interfaces = restoredInterfaces
	s.digestCache = make(map[string]struct{})
	return nil
}
