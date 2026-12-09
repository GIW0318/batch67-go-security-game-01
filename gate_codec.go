package task

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const tokenCodecVersion = 1

var tokenB64 = base64.RawURLEncoding

// tokenEnvelope is the compact signed wire representation of a subject, actor
// or issued access token. The outer signature covers the exact base64 payload
// segment (JWT style); nested actor hops carry their own canonical signatures.
type tokenEnvelope struct {
	V   int           `json:"v"`
	Typ string        `json:"typ"`
	Iss string        `json:"iss"`
	Ten string        `json:"ten"`
	Sub string        `json:"sub"`
	Aud []string      `json:"aud,omitempty"`
	Res []string      `json:"res,omitempty"`
	Scp []string      `json:"scp,omitempty"`
	JTI string        `json:"jti"`
	KID string        `json:"kid"`
	Gen uint64        `json:"gen"`
	IAT int64         `json:"iat"`
	NBF int64         `json:"nbf"`
	EXP int64         `json:"exp"`
	Chn []actorHopDTO `json:"chn,omitempty"`
}

type actorHopDTO struct {
	Sub string   `json:"sub"`
	Iss string   `json:"iss"`
	Ten string   `json:"ten"`
	JTI string   `json:"jti"`
	KID string   `json:"kid"`
	Gen uint64   `json:"gen"`
	Aud []string `json:"aud"`
	Scp []string `json:"scp"`
	EXP int64    `json:"exp"`
	Sig string   `json:"sig"`
}

type hopCanonical struct {
	Subject       string   `json:"subject"`
	Issuer        string   `json:"issuer"`
	Tenant        string   `json:"tenant"`
	JTI           string   `json:"jti"`
	KeyID         string   `json:"key_id"`
	KeyGeneration uint64   `json:"key_generation"`
	Audience      []string `json:"audience"`
	Scopes        []string `json:"scopes"`
	ExpiresAtNano int64    `json:"expires_at_nano"`
}

func encodeToken(env tokenEnvelope, secret []byte) (string, error) {
	body, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	payloadSegment := tokenB64.EncodeToString(body)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payloadSegment))
	signatureSegment := tokenB64.EncodeToString(mac.Sum(nil))
	return payloadSegment + "." + signatureSegment, nil
}

// decodeTokenSegments parses the compact two-segment token without verifying
// its signature. It rejects whitespace, wrong segment counts and bad encodings.
func decodeTokenSegments(raw string) (payloadSegment, signatureSegment string, body []byte, env *tokenEnvelope, err error) {
	if raw == "" {
		return "", "", nil, nil, ErrInvalidToken
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", "", nil, nil, ErrInvalidToken
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", nil, nil, ErrInvalidToken
	}
	body, decodeErr := tokenB64.DecodeString(parts[0])
	if decodeErr != nil {
		return "", "", nil, nil, ErrInvalidToken
	}
	if _, decodeErr := tokenB64.DecodeString(parts[1]); decodeErr != nil {
		return "", "", nil, nil, ErrInvalidToken
	}
	parsed := &tokenEnvelope{}
	if json.Unmarshal(body, parsed) != nil {
		return "", "", nil, nil, ErrInvalidToken
	}
	if parsed.V != tokenCodecVersion || parsed.JTI == "" || parsed.KID == "" {
		return "", "", nil, nil, ErrInvalidToken
	}
	return parts[0], parts[1], body, parsed, nil
}

// verifyOuterToken parses a token and verifies its HMAC against the key set
// snapshot supplied by the caller.
func verifyOuterToken(raw string, keys map[string]SigningKey) (*tokenEnvelope, SigningKey, error) {
	payloadSegment, signatureSegment, _, env, err := decodeTokenSegments(raw)
	if err != nil {
		return nil, SigningKey{}, err
	}
	key, ok := keys[env.KID]
	if !ok {
		return nil, SigningKey{}, fmt.Errorf("%w: key %q", ErrKeyUnknown, env.KID)
	}
	signatureBytes, _ := tokenB64.DecodeString(signatureSegment)
	mac := hmac.New(sha256.New, key.Secret)
	mac.Write([]byte(payloadSegment))
	expected := mac.Sum(nil)
	if !hmac.Equal(signatureBytes, expected) {
		return nil, SigningKey{}, ErrSignatureInvalid
	}
	if env.Gen != key.Generation {
		return nil, SigningKey{}, fmt.Errorf("%w: token gen %d key gen %d", ErrKeyGeneration, env.Gen, key.Generation)
	}
	return env, key, nil
}

func hopToDTO(h ActorRef) actorHopDTO {
	return actorHopDTO{
		Sub: h.Subject, Iss: h.Issuer, Ten: h.Tenant, JTI: h.JTI,
		KID: h.KeyID, Gen: h.KeyGeneration,
		Aud: h.Audience, Scp: h.Scopes,
		EXP: h.ExpiresAt.UnixNano(), Sig: h.Signature,
	}
}

func hopFromDTO(d actorHopDTO) ActorRef {
	return ActorRef{
		Subject:       d.Sub,
		Issuer:        d.Iss,
		Tenant:        d.Ten,
		JTI:           d.JTI,
		KeyID:         d.KID,
		KeyGeneration: d.Gen,
		Audience:      cloneStrings(d.Aud),
		Scopes:        cloneStrings(d.Scp),
		ExpiresAt:     time.Unix(0, d.EXP).UTC(),
		Signature:     d.Sig,
	}
}

func chainToDTO(chain []ActorRef) []actorHopDTO {
	if chain == nil {
		return nil
	}
	out := make([]actorHopDTO, len(chain))
	for i, hop := range chain {
		out[i] = hopToDTO(hop)
	}
	return out
}

func chainFromDTO(chain []actorHopDTO) []ActorRef {
	if chain == nil {
		return nil
	}
	out := make([]ActorRef, len(chain))
	for i, hop := range chain {
		out[i] = hopFromDTO(hop)
	}
	return out
}

func envelopeClaims(env *tokenEnvelope) TokenClaims {
	return TokenClaims{
		Issuer:        env.Iss,
		Subject:       env.Sub,
		Tenant:        env.Ten,
		Audience:      env.Aud,
		Resource:      env.Res,
		Scopes:        env.Scp,
		JTI:           env.JTI,
		TokenType:     TokenType(env.Typ),
		KeyID:         env.KID,
		KeyGeneration: env.Gen,
		IssuedAt:      time.Unix(0, env.IAT).UTC(),
		NotBefore:     time.Unix(0, env.NBF).UTC(),
		ExpiresAt:     time.Unix(0, env.EXP).UTC(),
		ActorChain:    actorChainFromDTOShared(env.Chn),
	}
}

// actorChainFromDTOShared converts decoded hop DTOs into ActorRef values
// while sharing the decoded audience/scope backing arrays. Verified tokens
// are treated as immutable after decoding, so copying those small slices on
// every exchange only adds GC pressure to the hot path.
func actorChainFromDTOShared(chain []actorHopDTO) []ActorRef {
	if chain == nil {
		return nil
	}
	out := make([]ActorRef, len(chain))
	for i, dto := range chain {
		out[i] = ActorRef{
			Subject:       dto.Sub,
			Issuer:        dto.Iss,
			Tenant:        dto.Ten,
			JTI:           dto.JTI,
			KeyID:         dto.KID,
			KeyGeneration: dto.Gen,
			Audience:      dto.Aud,
			Scopes:        dto.Scp,
			ExpiresAt:     time.Unix(0, dto.EXP).UTC(),
			Signature:     dto.Sig,
		}
	}
	return out
}

func envelopeFromClaims(claims TokenClaims) tokenEnvelope {
	return tokenEnvelope{
		V:   tokenCodecVersion,
		Typ: string(claims.TokenType),
		Iss: claims.Issuer,
		Ten: claims.Tenant,
		Sub: claims.Subject,
		Aud: claims.Audience,
		Res: claims.Resource,
		Scp: claims.Scopes,
		JTI: claims.JTI,
		KID: claims.KeyID,
		Gen: claims.KeyGeneration,
		IAT: claims.IssuedAt.UnixNano(),
		NBF: claims.NotBefore.UnixNano(),
		EXP: claims.ExpiresAt.UnixNano(),
		Chn: chainToDTO(claims.ActorChain),
	}
}

// appendCanonicalUvarint appends an unsigned varint.
func appendCanonicalUvarint(buf []byte, value uint64) []byte {
	var encoded [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(encoded[:], value)
	return append(buf, encoded[:n]...)
}

// appendCanonicalString appends a length-prefixed UTF-8 string so the
// canonical encoding is unambiguous for every possible field value.
func appendCanonicalString(buf []byte, value string) []byte {
	buf = appendCanonicalUvarint(buf, uint64(len(value)))
	return append(buf, value...)
}

func appendCanonicalStrings(buf []byte, values []string) []byte {
	buf = appendCanonicalUvarint(buf, uint64(len(values)))
	for _, value := range values {
		buf = appendCanonicalString(buf, value)
	}
	return buf
}

// canonicalHopBytes is the deterministic signed representation of one actor
// hop excluding its Signature. Length prefixes make splicing or reordering
// fields impossible without breaking the signature.
func canonicalHopBytes(h ActorRef) []byte {
	buf := make([]byte, 0, 256)
	buf = appendCanonicalString(buf, h.Subject)
	buf = appendCanonicalString(buf, h.Issuer)
	buf = appendCanonicalString(buf, h.Tenant)
	buf = appendCanonicalString(buf, h.JTI)
	buf = appendCanonicalString(buf, h.KeyID)
	buf = appendCanonicalUvarint(buf, h.KeyGeneration)
	buf = appendCanonicalStrings(buf, h.Audience)
	buf = appendCanonicalStrings(buf, h.Scopes)
	buf = appendCanonicalUvarint(buf, uint64(h.ExpiresAt.UnixNano()))
	return buf
}

func signHop(h ActorRef, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(canonicalHopBytes(h))
	return tokenB64.EncodeToString(mac.Sum(nil))
}

func verifyHopSignature(h ActorRef, secret []byte) bool {
	expected := signHop(h, secret)
	return hmac.Equal([]byte(expected), []byte(h.Signature))
}

// verifyHopAgainstKeys checks the hop's declared generation and signature.
func verifyHopAgainstKeys(h ActorRef, keys map[string]SigningKey) error {
	key, ok := keys[h.KeyID]
	if !ok {
		return fmt.Errorf("%w: hop key %q", ErrKeyUnknown, h.KeyID)
	}
	if h.KeyGeneration != key.Generation {
		return fmt.Errorf("%w: hop gen %d key gen %d", ErrKeyGeneration, h.KeyGeneration, key.Generation)
	}
	if h.Signature == "" || !verifyHopSignature(h, key.Secret) {
		return ErrSignatureInvalid
	}
	return nil
}

// generateJTI returns an unpredicted unique identifier.
func generateJTI(prefix string) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(raw), nil
}

var jtiCharsetOK = func(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z':
		return true
	case r >= 'A' && r <= 'Z':
		return true
	case r >= '0' && r <= '9':
		return true
	case r == '_' || r == '-' || r == '.' || r == ':':
		return true
	default:
		return false
	}
}

// validateProvidedJTI enforces a conservative, bounded identifier alphabet.
func validateProvidedJTI(jti string) error {
	if jti == "" {
		return ErrInvalidRequest
	}
	if len(jti) > 128 {
		return ErrInvalidRequest
	}
	for _, r := range jti {
		if !jtiCharsetOK(r) {
			return ErrInvalidRequest
		}
	}
	return nil
}

func errorsIs(err error, target error) bool {
	return errors.Is(err, target)
}
