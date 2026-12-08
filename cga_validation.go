package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// AuthorizeRouter records the link layer address and authorization proof of a
// router allowed to send router advertisements on the interface.
func (s *CgaSendValidation) AuthorizeRouter(iface, lladdr, proof string) error {
	if strings.TrimSpace(iface) == "" || strings.TrimSpace(lladdr) == "" || strings.TrimSpace(proof) == "" {
		return ErrInvalidRouter
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	state, exists := s.interfaces[iface]
	if !exists {
		return ErrUnknownInterface
	}

	llKey := normalizeLLAddr(lladdr)
	state.routers[cgaRouterKey(llKey, proof)] = cgaRouterAuthorization{
		LLAddr: lladdr,
		LLKey:  llKey,
		Proof:  proof,
	}
	return nil
}

// VerifyAdvertisement checks the address hash, the signature, the timestamp
// window, the replay watermark and the router authorization before updating
// the neighbor cache.
func (s *CgaSendValidation) VerifyAdvertisement(iface string, adv Advertisement) (NeighborEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, exists := s.interfaces[iface]
	if !exists {
		s.stats.Dropped++
		return NeighborEntry{}, ErrUnknownInterface
	}

	s.expireLocked(state)

	if s.cfg.MaxUnverified > 0 && state.unverified >= s.cfg.MaxUnverified {
		s.stats.Dropped++
		return NeighborEntry{}, ErrUnverifiedBudget
	}

	cacheKey := cgaCryptoCacheKey(iface, state.prefix, state.sec, adv)
	if _, verified := s.digestCache[cacheKey]; !verified {
		if err := verifyCryptographic(state, adv); err != nil {
			return s.rejectLocked(state, err)
		}
		s.rememberDigestCacheLocked(cacheKey)
	}

	if strings.TrimSpace(adv.LLAddr) == "" {
		return s.rejectLocked(state, ErrInvalidAdvertisement)
	}

	if !timestampWithinWindow(s.now, adv.Timestamp, s.cfg.TimestampWindow) {
		return s.rejectLocked(state, ErrTimestampWindow)
	}

	addressKey := cgaAddressKey(adv.Address)
	if watermark, seen := state.watermarks[addressKey]; seen && adv.Timestamp <= watermark {
		return s.rejectLocked(state, ErrTimestampReplay)
	}

	if adv.Router && !state.authorizedRouter(adv.LLAddr, adv.RouterProof) {
		return s.rejectLocked(state, ErrRouterUnauthorized)
	}

	if _, existing := state.entries[addressKey]; !existing && len(state.entries) >= s.cfg.MaxCacheEntries {
		return s.rejectLocked(state, ErrCacheBudget)
	}

	if binding, exists := state.bindings[addressKey]; exists && !sameAddressBinding(binding, adv.Address) {
		return s.rejectLocked(state, ErrInvalidKey)
	}

	entry := NeighborEntry{
		Address:   addressKey,
		LLAddr:    adv.LLAddr,
		Timestamp: adv.Timestamp,
		Router:    adv.Router,
		Verified:  true,
	}
	state.entries[addressKey] = entry
	state.watermarks[addressKey] = adv.Timestamp
	state.bindings[addressKey] = bindingFromAddress(adv.Address)

	s.stats.Verified++
	if adv.Router {
		s.stats.RouterOK++
	}
	return entry, nil
}

// Lookup returns the cached neighbor entry of one address on one interface.
func (s *CgaSendValidation) Lookup(iface, address string) (NeighborEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, exists := s.interfaces[iface]
	if !exists {
		return NeighborEntry{}, false
	}
	entry, ok := state.entries[address]
	return entry, ok
}

// Expire drops cache entries older than the cache lifetime and reports how
// many entries were removed.
func (s *CgaSendValidation) Expire(iface string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, exists := s.interfaces[iface]
	if !exists {
		return 0
	}
	return s.expireLocked(state)
}

// ResetUnverified clears the unverified rejection budget counter of one
// interface without touching its cache or watermarks.
func (s *CgaSendValidation) ResetUnverified(iface string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, exists := s.interfaces[iface]
	if !exists {
		return ErrUnknownInterface
	}
	state.unverified = 0
	s.stats.Unverified = s.sumUnverifiedLocked()
	return nil
}

func verifyCryptographic(state *cgaInterfaceState, adv Advertisement) error {
	if err := validateCgaAddress(adv.Address); err != nil {
		return err
	}
	if adv.Address.Prefix != state.prefix || adv.Address.Sec != state.sec {
		return ErrInvalidInterface
	}
	if !verifyAdvertisementSignature(adv) {
		return ErrBadSignature
	}
	return nil
}

func (s *CgaSendValidation) rejectLocked(state *cgaInterfaceState, err error) (NeighborEntry, error) {
	s.stats.Dropped++
	state.unverified++
	s.stats.Unverified = s.sumUnverifiedLocked()
	return NeighborEntry{}, err
}

func (s *CgaSendValidation) expireLocked(state *cgaInterfaceState) int {
	removed := 0
	for address, entry := range state.entries {
		if cacheEntryExpired(entry.Timestamp, s.now, s.cfg.CacheLifetime) {
			delete(state.entries, address)
			removed++
			s.stats.Expired++
		}
	}
	return removed
}

func (s *CgaSendValidation) sumUnverifiedLocked() int {
	total := 0
	for _, state := range s.interfaces {
		total += state.unverified
	}
	return total
}

func (s *CgaSendValidation) rememberDigestCacheLocked(key string) {
	s.digestCache[key] = struct{}{}
	if len(s.digestCache) <= maxDigestCacheEntries {
		return
	}
	for cachedKey := range s.digestCache {
		delete(s.digestCache, cachedKey)
		break
	}
}

func cgaCryptoCacheKey(iface, prefix string, sec int, adv Advertisement) string {
	raw, _ := json.Marshal(adv)
	digest := sha256.New()
	_, _ = digest.Write([]byte("cga-crypto-verified-v1\x00"))
	_, _ = digest.Write([]byte(iface))
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write([]byte(prefix))
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write([]byte(hex.EncodeToString([]byte{byte(sec >> 8), byte(sec)})))
	_, _ = digest.Write(raw)
	return hex.EncodeToString(digest.Sum(nil))
}
