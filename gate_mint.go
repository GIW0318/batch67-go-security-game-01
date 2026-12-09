package task

import ()

func validateStringList(values []string, maxCount, maxBytes int, scopeMode bool) error {
	if len(values) > maxCount {
		if scopeMode {
			return ErrScopeInvalid
		}
		return ErrInvalidRequest
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value == "" {
			if scopeMode {
				return ErrScopeInvalid
			}
			return ErrInvalidRequest
		}
		if scopeMode && len(value) > maxBytes {
			return ErrScopeInvalid
		}
		if _, duplicate := seen[value]; duplicate {
			if scopeMode {
				return ErrScopeInvalid
			}
			return ErrInvalidRequest
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validateHopSpec(hop ActorRef) error {
	if hop.Subject == "" || hop.Issuer == "" || hop.Tenant == "" || hop.JTI == "" {
		return ErrInvalidRequest
	}
	if hop.ExpiresAt.IsZero() {
		return ErrInvalidRequest
	}
	return nil
}

func validateSubjectSpec(spec SubjectTokenSpec, cfg GateConfig) error {
	if spec.Subject == "" {
		return ErrInvalidRequest
	}
	if spec.Tenant != cfg.Tenant {
		return ErrTenantMismatch
	}
	if spec.TTL <= 0 || spec.TTL < cfg.MinTokenLifetime || spec.TTL > cfg.MaxTokenLifetime {
		return ErrTokenLifetime
	}
	if err := validateStringList(spec.Scopes, cfg.MaxScopes, cfg.MaxScopeBytes, true); err != nil {
		return err
	}
	if err := validateStringList(spec.Audience, cfg.MaxAudienceCount, 0, false); err != nil {
		return err
	}
	if len(spec.Resource) == 0 {
		return ErrResourceMismatch
	}
	if err := validateStringList(spec.Resource, cfg.MaxResourceCount, 0, false); err != nil {
		return err
	}
	allowedResources := stringSet(cfg.AllowedResources)
	for _, resource := range spec.Resource {
		if !setContains(allowedResources, resource) {
			return ErrResourceMismatch
		}
	}
	if len(spec.ActorChain) > cfg.MaxActorDepth {
		return ErrActorChainTooDeep
	}
	for _, hop := range spec.ActorChain {
		if err := validateHopSpec(hop); err != nil {
			return err
		}
	}
	if spec.JTI != "" {
		if err := validateProvidedJTI(spec.JTI); err != nil {
			return err
		}
	}
	return nil
}

func validateActorSpec(spec ActorTokenSpec, cfg GateConfig) error {
	if spec.Subject == "" {
		return ErrInvalidRequest
	}
	if spec.Issuer != cfg.Issuer {
		return ErrIssuerMismatch
	}
	if spec.Tenant != cfg.Tenant {
		return ErrTenantMismatch
	}
	endpointAudienceOK := false
	for _, audience := range spec.Audience {
		if audience == cfg.TokenEndpointAudience {
			endpointAudienceOK = true
			break
		}
	}
	if !endpointAudienceOK {
		return ErrAudienceMismatch
	}
	if err := validateStringList(spec.Scopes, cfg.MaxScopes, cfg.MaxScopeBytes, true); err != nil {
		return err
	}
	if spec.TTL <= 0 || spec.TTL < cfg.MinTokenLifetime || spec.TTL > cfg.MaxTokenLifetime {
		return ErrTokenLifetime
	}
	if len(spec.ActorChain) > cfg.MaxActorDepth {
		return ErrActorChainTooDeep
	}
	for _, hop := range spec.ActorChain {
		if err := validateHopSpec(hop); err != nil {
			return err
		}
	}
	if spec.JTI != "" {
		if err := validateProvidedJTI(spec.JTI); err != nil {
			return err
		}
	}
	return nil
}

func generateUniqueMintJTI(used map[string]string) (string, error) {
	for range 16 {
		jti, err := generateJTI("mint_")
		if err != nil {
			return "", err
		}
		if _, exists := used[jti]; !exists {
			return jti, nil
		}
	}
	return generateJTI("mint_")
}

// signChainLocked re-binds every supplied hop to the active generation. The
// gate is the signer of record for each hop: it stamps the active key id and
// generation and computes the canonical hop signature. Re-signing an embedded
// chain at actor-mint time is what makes a chain carried under a rotated
// generation diverge hop-by-hop from the subject chain.
func (g *OauthTokenExchangeGate) signChainLocked(chain []ActorRef, key SigningKey) ([]ActorRef, error) {
	if chain == nil {
		return nil, nil
	}
	out := make([]ActorRef, len(chain))
	for i, hop := range chain {
		if err := validateHopSpec(hop); err != nil {
			return nil, err
		}
		hop.KeyID = key.KeyID
		hop.KeyGeneration = key.Generation
		hop.Signature = signHop(hop, key.Secret)
		out[i] = hop
	}
	return out, nil
}

// MintSubjectToken validates and signs one subject token.
func (g *OauthTokenExchangeGate) MintSubjectToken(spec SubjectTokenSpec) (MintedToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := validateSubjectSpec(spec, g.cfg); err != nil {
		return MintedToken{}, err
	}
	jti := spec.JTI
	if jti == "" {
		generated, err := generateUniqueMintJTI(g.mintJTIs)
		if err != nil {
			return MintedToken{}, err
		}
		jti = generated
	} else if _, exists := g.mintJTIs[jti]; exists {
		return MintedToken{}, ErrDuplicateJTI
	}

	key, err := g.activeKeyLocked()
	if err != nil {
		return MintedToken{}, err
	}
	now := g.clockNowLocked()
	chain, err := g.signChainLocked(spec.ActorChain, key)
	if err != nil {
		return MintedToken{}, err
	}

	issuedAt := now
	notBefore := spec.NotBefore
	if notBefore.IsZero() {
		notBefore = now
	}
	expiresAt := issuedAt.Add(spec.TTL)

	claims := TokenClaims{
		Issuer:        g.cfg.Issuer,
		Subject:       spec.Subject,
		Tenant:        spec.Tenant,
		Audience:      cloneStrings(spec.Audience),
		Resource:      cloneStrings(spec.Resource),
		Scopes:        cloneStrings(spec.Scopes),
		JTI:           jti,
		TokenType:     TokenTypeAccessToken,
		KeyID:         key.KeyID,
		KeyGeneration: key.Generation,
		IssuedAt:      issuedAt,
		NotBefore:     notBefore,
		ExpiresAt:     expiresAt,
		ActorChain:    chain,
	}
	raw, err := encodeToken(envelopeFromClaims(claims), key.Secret)
	if err != nil {
		return MintedToken{}, err
	}
	g.mintJTIs[jti] = "subject"
	return MintedToken{Raw: raw, Claims: claims}, nil
}

// MintActorToken validates and signs one actor token.
func (g *OauthTokenExchangeGate) MintActorToken(spec ActorTokenSpec) (MintedToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := validateActorSpec(spec, g.cfg); err != nil {
		return MintedToken{}, err
	}
	jti := spec.JTI
	if jti == "" {
		generated, err := generateUniqueMintJTI(g.mintJTIs)
		if err != nil {
			return MintedToken{}, err
		}
		jti = generated
	} else if _, exists := g.mintJTIs[jti]; exists {
		return MintedToken{}, ErrDuplicateJTI
	}

	key, err := g.activeKeyLocked()
	if err != nil {
		return MintedToken{}, err
	}
	now := g.clockNowLocked()
	chain, err := g.signChainLocked(spec.ActorChain, key)
	if err != nil {
		return MintedToken{}, err
	}

	issuedAt := now
	notBefore := spec.NotBefore
	if notBefore.IsZero() {
		notBefore = now
	}
	expiresAt := issuedAt.Add(spec.TTL)

	claims := TokenClaims{
		Issuer:        spec.Issuer,
		Subject:       spec.Subject,
		Tenant:        spec.Tenant,
		Audience:      cloneStrings(spec.Audience),
		Scopes:        cloneStrings(spec.Scopes),
		JTI:           jti,
		TokenType:     TokenTypeJWT,
		KeyID:         key.KeyID,
		KeyGeneration: key.Generation,
		IssuedAt:      issuedAt,
		NotBefore:     notBefore,
		ExpiresAt:     expiresAt,
		ActorChain:    chain,
	}
	raw, err := encodeToken(envelopeFromClaims(claims), key.Secret)
	if err != nil {
		return MintedToken{}, err
	}
	g.mintJTIs[jti] = "actor"
	return MintedToken{Raw: raw, Claims: claims}, nil
}
