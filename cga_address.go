package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"math/bits"
	"strings"
)

type cgaAddressMaterial struct {
	Prefix    string `json:"prefix"`
	PublicKey string `json:"public_key"`
	Ext       string `json:"ext"`
	Collision int    `json:"collision"`
	Sec       int    `json:"sec"`
}

type cgaAddressWire struct {
	Prefix      string `json:"prefix"`
	PublicKey   string `json:"public_key"`
	Ext         string `json:"ext"`
	Collision   int    `json:"collision"`
	Sec         int    `json:"sec"`
	InterfaceID string `json:"interface_id"`
}

type cgaSignedPayload struct {
	Address     cgaAddressWire `json:"address"`
	Timestamp   int64          `json:"timestamp"`
	LLAddr      string         `json:"ll_addr"`
	Router      bool           `json:"router"`
	RouterProof string         `json:"router_proof"`
}

// ConfigureInterface binds one interface name to a prefix and a security
// parameter, i.e. the number of leading zero bits an address hash must show.
func (s *CgaSendValidation) ConfigureInterface(iface, prefix string, sec int) error {
	if strings.TrimSpace(iface) == "" || strings.TrimSpace(prefix) == "" {
		return ErrInvalidInterface
	}
	if sec < minCgaSec || sec > maxCgaSec {
		return ErrInvalidSec
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.interfaces[iface]; exists {
		return ErrInterfaceExists
	}
	s.interfaces[iface] = newCgaInterfaceState(iface, prefix, sec)
	return nil
}

// GenerateAddress searches the collision counter for the first hash that meets
// the security parameter of the interface.
func (s *CgaSendValidation) GenerateAddress(iface, publicKey, ext string) (CgaAddress, error) {
	if strings.TrimSpace(publicKey) == "" {
		return CgaAddress{}, ErrInvalidKey
	}

	s.mu.Lock()
	state, exists := s.interfaces[iface]
	maxCollision := s.cfg.MaxCollision
	s.mu.Unlock()
	if !exists {
		return CgaAddress{}, ErrUnknownInterface
	}

	address := CgaAddress{
		Prefix:    state.prefix,
		PublicKey: publicKey,
		Ext:       ext,
		Sec:       state.sec,
	}

	for collision := 0; collision <= maxCollision; collision++ {
		address.Collision = collision
		digest := addressDigest(address)
		if leadingZeroBits(digest[:]) < address.Sec {
			continue
		}
		address.InterfaceID = hex.EncodeToString(digest[:cgaInterfaceIDBytes])

		s.mu.Lock()
		s.stats.Addresses++
		s.mu.Unlock()
		return address, nil
	}

	return CgaAddress{}, ErrCollisionBudget
}

// AddressHash recomputes the full hash of one address from its parameters.
func (s *CgaSendValidation) AddressHash(addr CgaAddress) string {
	digest := addressDigest(addr)
	return hex.EncodeToString(digest[:])
}

// AddressString returns the prefix and interface identifier as one cache key.
func (addr CgaAddress) AddressString() string {
	if addr.Prefix == "" {
		return addr.InterfaceID
	}
	if addr.InterfaceID == "" {
		return addr.Prefix
	}
	return addr.Prefix + ":" + addr.InterfaceID
}

// LeadingZeros counts the leading zero bits of the address interface
// identifier.
func (s *CgaSendValidation) LeadingZeros(addr CgaAddress) int {
	identifier, err := hex.DecodeString(addr.InterfaceID)
	if err != nil || len(identifier) != cgaInterfaceIDBytes {
		return 0
	}
	return leadingZeroBits(identifier)
}

// VerifyAddress recomputes the interface identifier and checks the leading
// zero requirement without looking at any advertisement.
func (s *CgaSendValidation) VerifyAddress(addr CgaAddress) error {
	return validateCgaAddress(addr)
}

// SignAdvertisement signs the advertisement fields with the address public key.
func (s *CgaSendValidation) SignAdvertisement(adv Advertisement) (Advertisement, error) {
	signed := adv
	signed.Signature = cgaSignature(adv.Address.PublicKey, adv)
	return signed, nil
}

func addressDigest(addr CgaAddress) [cgaHashSize]byte {
	material := cgaAddressMaterial{
		Prefix:    addr.Prefix,
		PublicKey: addr.PublicKey,
		Ext:       addr.Ext,
		Collision: addr.Collision,
		Sec:       addr.Sec,
	}
	payload, _ := json.Marshal(material)
	payload = append([]byte("gsb/batch67-go-safety-net-02:cga-address:v1\x00"), payload...)
	return sha256.Sum256(payload)
}

func validateCgaAddress(addr CgaAddress) error {
	if strings.TrimSpace(addr.Prefix) == "" || strings.TrimSpace(addr.PublicKey) == "" {
		return ErrInvalidKey
	}
	if addr.Sec < minCgaSec || addr.Sec > maxCgaSec {
		return ErrInvalidSec
	}

	identifier, err := hex.DecodeString(addr.InterfaceID)
	if err != nil || len(identifier) != cgaInterfaceIDBytes {
		return ErrLeadingZeros
	}
	if leadingZeroBits(identifier) < addr.Sec {
		return ErrLeadingZeros
	}

	digest := addressDigest(addr)
	if leadingZeroBits(digest[:]) < addr.Sec {
		return ErrLeadingZeros
	}
	expectedID := hex.EncodeToString(digest[:cgaInterfaceIDBytes])
	claimedID := strings.ToLower(strings.TrimSpace(addr.InterfaceID))
	if subtle.ConstantTimeCompare([]byte(claimedID), []byte(expectedID)) != 1 {
		return ErrLeadingZeros
	}
	return nil
}

func leadingZeroBits(data []byte) int {
	zeros := 0
	for _, value := range data {
		if value == 0 {
			zeros += 8
			continue
		}
		return zeros + bits.LeadingZeros8(value)
	}
	return zeros
}

func cgaSignature(publicKey string, adv Advertisement) string {
	payload := cgaSignedPayload{
		Address: cgaAddressWire{
			Prefix:      adv.Address.Prefix,
			PublicKey:   adv.Address.PublicKey,
			Ext:         adv.Address.Ext,
			Collision:   adv.Address.Collision,
			Sec:         adv.Address.Sec,
			InterfaceID: adv.Address.InterfaceID,
		},
		Timestamp:   adv.Timestamp,
		LLAddr:      adv.LLAddr,
		Router:      adv.Router,
		RouterProof: adv.RouterProof,
	}
	raw, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte("gsb/batch67-go-safety-net-02:cga-signature-key:v1:"+publicKey))
	mac.Write([]byte("gsb/batch67-go-safety-net-02:cga-advertisement:v1\x00"))
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyAdvertisementSignature(adv Advertisement) bool {
	expected := cgaSignature(adv.Address.PublicKey, adv)
	provided := strings.ToLower(strings.TrimSpace(adv.Signature))
	return hmac.Equal([]byte(provided), []byte(expected))
}
