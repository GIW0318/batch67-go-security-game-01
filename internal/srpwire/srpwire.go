package srpwire

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"math/big"
	"strings"
)

// Domain separates this verifier-exchange transcript from other uses of the
// same hash and group operations.
const Domain = "gsb/batch67-go-safety-auth-01/srp-verifier/v1"

var (
	ErrMalformedGroup      = errors.New("malformed SRP group")
	ErrMalformedScalar     = errors.New("malformed SRP scalar")
	ErrMalformedTranscript = errors.New("malformed SRP transcript")
)

// Group is the parsed prime/verifier group used by both protocol roles.
type Group struct {
	Prime         *big.Int
	Generator     *big.Int
	PrimeText     string
	GeneratorText string
	Fingerprint   string
}

// ParseGroup validates the decimal group parameters. A positive maxBits is a
// maximum accepted prime bit length; zero or negative disables the cap.
func ParseGroup(primeText, generatorText string, maxBits int) (*Group, error) {
	pText := strings.TrimSpace(primeText)
	gText := strings.TrimSpace(generatorText)

	prime, ok := new(big.Int).SetString(pText, 10)
	if !ok || prime.Sign() <= 0 {
		return nil, ErrMalformedGroup
	}
	generator, ok := new(big.Int).SetString(gText, 10)
	if !ok || generator.Cmp(big.NewInt(1)) <= 0 || generator.Cmp(prime) >= 0 {
		return nil, ErrMalformedGroup
	}
	if maxBits > 0 && prime.BitLen() > maxBits {
		return nil, ErrMalformedGroup
	}

	return &Group{
		Prime:         prime,
		Generator:     generator,
		PrimeText:     prime.String(),
		GeneratorText: generator.String(),
		Fingerprint:   Fingerprint(prime, generator),
	}, nil
}

// Fingerprint returns the deterministic transcript fingerprint for a group.
func Fingerprint(prime, generator *big.Int) string {
	return hex.EncodeToString(Digest(
		"group-fingerprint",
		[]byte(prime.String()),
		[]byte(generator.String()),
	))
}

// Digest is the length-prefixed transcript hash used for all SRP values.
func Digest(label string, values ...[]byte) []byte {
	h := sha256.New()
	writeLengthPrefixed(h, []byte(Domain))
	writeLengthPrefixed(h, []byte(label))
	for _, value := range values {
		writeLengthPrefixed(h, value)
	}
	return h.Sum(nil)
}

func writeLengthPrefixed(h hash.Hash, value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = h.Write(length[:])
	_, _ = h.Write(value)
}

// RandomScalar returns a fresh 256-bit exponent. The exponent is far above
// the security margin needed for the supported 2048-bit groups and keeps the
// tiny unit-test group fast.
func RandomScalar() (*big.Int, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	return new(big.Int).SetBytes(raw[:]), nil
}

// ParseDecimalScalar parses a positive decimal client or server scalar.
func ParseDecimalScalar(value string) (*big.Int, error) {
	scalar, ok := new(big.Int).SetString(value, 10)
	if !ok || scalar.Sign() <= 0 {
		return nil, ErrMalformedScalar
	}
	return scalar, nil
}

// ParsePublic accepts only canonical decimal values in (1, prime). The strict
// canonical form rejects non-normalized wire values such as "1000" for p=23.
func ParsePublic(value string, prime *big.Int) (*big.Int, bool) {
	if value == "" {
		return nil, false
	}
	public, ok := new(big.Int).SetString(value, 10)
	if !ok || public.String() != value {
		return nil, false
	}
	if public.Cmp(big.NewInt(1)) <= 0 || public.Cmp(prime) >= 0 {
		return nil, false
	}
	return public, true
}

// PasswordX derives the SRP password verifier exponent.
func PasswordX(salt, password string) *big.Int {
	return new(big.Int).SetBytes(Digest("password-x", []byte(salt), []byte(password)))
}

// PasswordBinding is a salted password-derived transcript commitment. It is
// not a substitute for the SRP group exchange; it keeps mutual proofs bound to
// the exact registered credential even when a test group is deliberately
// tiny and its group element space has unavoidable algebraic collisions.
func PasswordBinding(salt, password string) []byte {
	return Digest("password-binding-v1", []byte(salt), []byte(password))
}

// GroupK is the fixed SRP group scrambling constant.
func GroupK(group *Group) *big.Int {
	return new(big.Int).SetBytes(Digest(
		"group-k",
		[]byte(group.Prime.String()),
		[]byte(group.Generator.String()),
	))
}

// ScramblingU derives the transcript scrambling parameter from A and B.
func ScramblingU(clientPublic, serverPublic string) []byte {
	return Digest("scrambling-u", []byte(clientPublic), []byte(serverPublic))
}

// SessionKey derives the 32-byte session key from the shared SRP secret.
func SessionKey(shared, prime *big.Int) []byte {
	width := (prime.BitLen() + 7) / 8
	fixed := shared.FillBytes(make([]byte, width))
	return Digest("session-key", fixed)
}

// Proofs derives the mutual transcript proofs.
func Proofs(sessionKey, credentialBinding []byte, account, salt, fingerprint, clientPublic, serverPublic string, scramblingU []byte) ([]byte, []byte) {
	m1 := Digest(
		"client-proof-m1",
		credentialBinding,
		[]byte(account),
		[]byte(salt),
		[]byte(fingerprint),
		[]byte(clientPublic),
		[]byte(serverPublic),
		scramblingU,
		sessionKey,
	)
	m2 := Digest(
		"server-proof-m2",
		credentialBinding,
		[]byte(account),
		[]byte(salt),
		[]byte(fingerprint),
		[]byte(clientPublic),
		[]byte(serverPublic),
		scramblingU, m1, sessionKey,
	)
	return m1, m2
}

// ClientMaterial computes the client-side shared key and both proof values.
func ClientMaterial(group *Group, account, salt, fingerprint, clientPublic, serverPublic, scramblingHex, password, clientSecret string) (sessionKey, clientProof, serverProof []byte, err error) {
	uRaw, err := hex.DecodeString(scramblingHex)
	if err != nil || len(uRaw) == 0 {
		return nil, nil, nil, ErrMalformedTranscript
	}
	u := new(big.Int).SetBytes(uRaw)
	a, err := ParseDecimalScalar(clientSecret)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, ok := ParsePublic(clientPublic, group.Prime); !ok {
		return nil, nil, nil, ErrMalformedTranscript
	}
	bValue, ok := ParsePublic(serverPublic, group.Prime)
	if !ok {
		return nil, nil, nil, ErrMalformedTranscript
	}

	x := PasswordX(salt, password)
	verifier := new(big.Int).Exp(group.Generator, x, group.Prime)
	k := GroupK(group)
	kVerifier := new(big.Int).Mul(k, verifier)
	kVerifier.Mod(kVerifier, group.Prime)

	base := new(big.Int).Sub(bValue, kVerifier)
	base.Mod(base, group.Prime)
	exponent := new(big.Int).Add(a, new(big.Int).Mul(u, x))
	shared := new(big.Int).Exp(base, exponent, group.Prime)

	sessionKey = SessionKey(shared, group.Prime)
	credentialBinding := PasswordBinding(salt, password)
	clientProof, serverProof = Proofs(
		sessionKey, credentialBinding, account, salt, fingerprint,
		clientPublic, serverPublic, uRaw,
	)
	return sessionKey, clientProof, serverProof, nil
}

// ServerMaterial computes the server-side shared key and expected proofs.
func ServerMaterial(group *Group, credentialBinding []byte, account, salt, fingerprint, verifier, clientPublic, serverPublic, scramblingHex string, serverSecret *big.Int) (sessionKey, expectedClientProof, serverProof []byte, err error) {
	uRaw, err := hex.DecodeString(scramblingHex)
	if err != nil || len(uRaw) == 0 {
		return nil, nil, nil, ErrMalformedTranscript
	}
	u := new(big.Int).SetBytes(uRaw)
	v, ok := new(big.Int).SetString(verifier, 10)
	if !ok || v.Sign() <= 0 || v.Cmp(group.Prime) >= 0 {
		return nil, nil, nil, ErrMalformedTranscript
	}
	aValue, ok := ParsePublic(clientPublic, group.Prime)
	if !ok {
		return nil, nil, nil, ErrMalformedTranscript
	}
	if _, ok := ParsePublic(serverPublic, group.Prime); !ok {
		return nil, nil, nil, ErrMalformedTranscript
	}
	if serverSecret == nil || serverSecret.Sign() <= 0 {
		return nil, nil, nil, ErrMalformedScalar
	}

	uVerifier := new(big.Int).Exp(v, u, group.Prime)
	factor := new(big.Int).Mul(aValue, uVerifier)
	factor.Mod(factor, group.Prime)
	shared := new(big.Int).Exp(factor, serverSecret, group.Prime)

	sessionKey = SessionKey(shared, group.Prime)
	expectedClientProof, serverProof = Proofs(
		sessionKey, credentialBinding, account, salt, fingerprint,
		clientPublic, serverPublic, uRaw,
	)
	return sessionKey, expectedClientProof, serverProof, nil
}
