package task

import (
	"fmt"
)

// VerifyAccessToken validates an issued access token against one audience,
// resource and required-scope set, including revocation and resource policy.
func (g *OauthTokenExchangeGate) VerifyAccessToken(raw string, check AccessCheck) (TokenClaims, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.clockNowLocked()
	keys := make(map[string]SigningKey, len(g.keys))
	for id, entry := range g.keys {
		keys[id] = entry.key
	}

	env, _, err := verifyOuterToken(raw, keys)
	if err != nil {
		return TokenClaims{}, err
	}
	claims := envelopeClaims(env)

	if !now.Before(claims.ExpiresAt) {
		return TokenClaims{}, ErrTokenExpired
	}

	record, exists := g.tokens[claims.JTI]
	if !exists {
		return TokenClaims{}, fmt.Errorf("%w: %s", ErrTokenUnknown, claims.JTI)
	}
	if record.Revoked {
		g.stats.RevokedRejected.Add(1)
		return TokenClaims{}, ErrTokenRevoked
	}

	if check.Audience != "" && !containsString(claims.Audience, check.Audience) {
		return TokenClaims{}, ErrAudienceMismatch
	}
	if check.Resource != "" && !containsString(claims.Resource, check.Resource) {
		return TokenClaims{}, ErrResourceMismatch
	}
	for _, required := range check.RequiredScopes {
		if !containsString(claims.Scopes, required) {
			return TokenClaims{}, ErrScopeEscalation
		}
	}

	if policy, ok := buildPolicyIndex(g.cfg)[check.Resource]; ok {
		if check.Audience != "" && !containsString(policy.Audiences, check.Audience) {
			return TokenClaims{}, ErrAudienceMismatch
		}
		for _, required := range check.RequiredScopes {
			if !containsString(policy.Scopes, required) {
				return TokenClaims{}, ErrScopeEscalation
			}
		}
	}

	return claims, nil
}

// RevokeAccessToken revokes one issued token by jti. Repeating the same
// revocation is idempotent and preserves the original revocation metadata.
func (g *OauthTokenExchangeGate) RevokeAccessToken(jti, reason string) error {
	if jti == "" {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	record, ok := g.tokens[jti]
	if !ok {
		return fmt.Errorf("%w: %s", ErrTokenUnknown, jti)
	}
	if record.Revoked {
		return nil
	}
	record.Revoked = true
	record.RevokedAt = g.clockNowLocked()
	record.RevocationReason = reason
	return nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
