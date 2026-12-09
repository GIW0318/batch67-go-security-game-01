package task

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// exchangePlan is the fully validated, side-effect-free result of the first
// exchange phase. It also carries the pre-signed issued artifact so the
// commit critical section only performs the atomic state transition.
type exchangePlan struct {
	requestedType TokenType
	now           time.Time
	subject       TokenClaims
	hasActor      bool
	alignedChain  []ActorRef
	audience      []string
	resources     []string
	scopes        []string
	expiresAt     time.Time
	subjectJTI    string
	clientID      string

	issued       IssuedToken
	record       *TokenRecord
	replayRecord *ReplayRecord
}

func (g *OauthTokenExchangeGate) Exchange(req ExchangeRequest) (IssuedToken, error) {
	view := g.view.Load()
	now := view.nowTime()
	plan, err := buildExchangePlan(req, view, now)
	if err != nil {
		g.accountRejection(err)
		return IssuedToken{}, err
	}

	issued, err := g.commitExchange(plan)
	if err != nil {
		g.accountRejection(err)
		return IssuedToken{}, err
	}
	return issued, nil
}

func checkTimeWindow(claims TokenClaims, now time.Time, skew time.Duration) error {
	if !now.Before(claims.ExpiresAt) {
		return ErrTokenExpired
	}
	if !claims.NotBefore.IsZero() && now.Add(skew).Before(claims.NotBefore) {
		return ErrTokenNotYetValid
	}
	return nil
}

func hopsAligned(want, got ActorRef) bool {
	if want.Subject != got.Subject ||
		want.Issuer != got.Issuer ||
		want.Tenant != got.Tenant ||
		want.JTI != got.JTI ||
		want.KeyID != got.KeyID ||
		want.KeyGeneration != got.KeyGeneration ||
		want.Signature != got.Signature {
		return false
	}
	if !want.ExpiresAt.Equal(got.ExpiresAt) {
		return false
	}
	return equalOrderedStrings(want.Audience, got.Audience) &&
		equalOrderedStrings(want.Scopes, got.Scopes)
}

func equalOrderedStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func chainHasRepeatedSubject(chain []ActorRef) bool {
	seen := make(map[string]struct{}, len(chain))
	for _, hop := range chain {
		if _, dup := seen[hop.Subject]; dup {
			return true
		}
		seen[hop.Subject] = struct{}{}
	}
	return false
}

func chainContainsSubject(chain []ActorRef, subject string) bool {
	for _, hop := range chain {
		if hop.Subject == subject {
			return true
		}
	}
	return false
}

func buildPolicyIndex(cfg GateConfig) map[string]ResourcePolicy {
	index := make(map[string]ResourcePolicy, len(cfg.ResourcePolicies))
	for _, policy := range cfg.ResourcePolicies {
		index[policy.Resource] = policy
	}
	return index
}

func sortedSetMap(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sortStrings(out)
	return out
}

func sortStrings(values []string) {
	sorted := append([]string(nil), values...)
	sort.Strings(sorted)
	copy(values, sorted)
}

// buildExchangePlan performs every cryptographic, chain and policy decision and
// pre-signs the issued artifact without touching mutable gate state. Any error
// here is a pure rejection and therefore must not consume a jti, budget or
// issuance record.
func buildExchangePlan(req ExchangeRequest, view *gateView, now time.Time) (*exchangePlan, error) {
	cfg := view.cfg
	keys := view.keys
	activeKey := view.activeKey
	policyIndex := view.policyIndex
	switch req.RequestedTokenType {
	case TokenTypeAccessToken, TokenTypeJWT:
	default:
		return nil, ErrTokenTypeUnsupported
	}

	if len(req.Audience) == 0 {
		return nil, ErrInvalidRequest
	}
	if len(req.Audience) > cfg.MaxAudienceCount {
		return nil, ErrInvalidRequest
	}
	requestedAudience := make([]string, 0, len(req.Audience))
	for _, audience := range req.Audience {
		if audience == "" {
			return nil, ErrInvalidRequest
		}
		if containsString(requestedAudience, audience) {
			return nil, ErrInvalidRequest
		}
		requestedAudience = append(requestedAudience, audience)
	}

	if req.Scopes != nil {
		if len(req.Scopes) > cfg.MaxScopes {
			return nil, ErrScopeInvalid
		}
		seenScopes := make([]string, 0, len(req.Scopes))
		for _, scope := range req.Scopes {
			if scope == "" || len(scope) > cfg.MaxScopeBytes {
				return nil, ErrScopeInvalid
			}
			if containsString(seenScopes, scope) {
				return nil, ErrScopeInvalid
			}
			seenScopes = append(seenScopes, scope)
		}
	}

	// ---- subject token -------------------------------------------------
	if req.SubjectToken == "" {
		return nil, ErrInvalidToken
	}
	if len(req.SubjectToken) > cfg.MaxSubjectTokenBytes {
		return nil, ErrLimitExceeded
	}
	subjectEnv, _, err := verifyOuterToken(req.SubjectToken, keys)
	if err != nil {
		return nil, err
	}
	subject := envelopeClaims(subjectEnv)

	if req.SubjectTokenType == "" {
		return nil, ErrTokenTypeUnsupported
	}
	if subject.TokenType != req.SubjectTokenType {
		return nil, ErrTokenTypeMismatch
	}
	subjectTypeAllowed := false
	for _, allowed := range cfg.AllowedSubjectTypes {
		if allowed == subject.TokenType {
			subjectTypeAllowed = true
			break
		}
	}
	if !subjectTypeAllowed {
		return nil, ErrTokenTypeUnsupported
	}
	if subject.Issuer != cfg.Issuer {
		return nil, ErrIssuerMismatch
	}
	if subject.Tenant != cfg.Tenant {
		return nil, ErrTenantMismatch
	}
	if err := checkTimeWindow(subject, now, cfg.MaxClockSkew); err != nil {
		return nil, err
	}

	// ---- actor token (optional) ----------------------------------------
	hasActor := strings.TrimSpace(req.ActorToken) != ""
	var actor *TokenClaims
	if hasActor {
		if len(req.ActorToken) > cfg.MaxActorTokenBytes {
			return nil, ErrLimitExceeded
		}
		actorEnv, _, err := verifyOuterToken(req.ActorToken, keys)
		if err != nil {
			return nil, err
		}
		actorClaims := envelopeClaims(actorEnv)
		if req.ActorTokenType == "" {
			return nil, ErrTokenTypeUnsupported
		}
		if actorClaims.TokenType != req.ActorTokenType {
			return nil, ErrTokenTypeMismatch
		}
		if actorClaims.Issuer != cfg.Issuer {
			return nil, ErrIssuerMismatch
		}
		if actorClaims.Tenant != cfg.Tenant {
			return nil, ErrTenantMismatch
		}
		if err := checkTimeWindow(actorClaims, now, cfg.MaxClockSkew); err != nil {
			return nil, err
		}
		actor = &actorClaims
	}

	// ---- nested actor chain alignment ----------------------------------
	subjectChain := subject.ActorChain
	if hasActor {
		actorChain := actor.ActorChain
		if len(actorChain) != len(subjectChain) {
			return nil, ErrActorChainMismatch
		}
		for i := range subjectChain {
			if !hopsAligned(subjectChain[i], actorChain[i]) {
				return nil, ErrActorChainMismatch
			}
		}
		// The current actor is appended after the aligned chain; the total
		// delegation depth including that appended hop is capped at six.
		if len(subjectChain)+1 > cfg.MaxActorDepth {
			return nil, ErrActorChainTooDeep
		}
	} else if len(subjectChain) > cfg.MaxActorDepth {
		return nil, ErrActorChainTooDeep
	}

	if chainHasRepeatedSubject(subjectChain) {
		return nil, ErrActorChainCycle
	}
	for _, hop := range subjectChain {
		if !now.Before(hop.ExpiresAt) {
			return nil, ErrTokenExpired
		}
		if hop.Tenant != cfg.Tenant {
			return nil, ErrTenantMismatch
		}
		if hop.Issuer != cfg.Issuer {
			return nil, ErrIssuerMismatch
		}
		if err := verifyHopAgainstKeys(hop, keys); err != nil {
			return nil, err
		}
	}
	if hasActor && chainContainsSubject(subjectChain, actor.Subject) {
		return nil, ErrActorChainCycle
	}

	// ---- effective resources -------------------------------------------
	effectiveResources := req.Resource
	if len(effectiveResources) == 0 {
		effectiveResources = subject.Resource
	}
	if len(req.Resource) > 0 {
		if len(req.Resource) > cfg.MaxResourceCount {
			return nil, ErrInvalidRequest
		}
		seenResources := make([]string, 0, len(req.Resource))
		for _, resource := range req.Resource {
			if resource == "" {
				return nil, ErrInvalidRequest
			}
			if containsString(seenResources, resource) {
				return nil, ErrInvalidRequest
			}
			seenResources = append(seenResources, resource)
		}
	}
	for _, resource := range effectiveResources {
		if !containsString(cfg.AllowedResources, resource) {
			return nil, ErrResourceMismatch
		}
		if !containsString(subject.Resource, resource) {
			return nil, ErrResourceMismatch
		}
		if _, ok := policyIndex[resource]; !ok {
			return nil, ErrResourceMismatch
		}
	}

	// ---- audience intersection (token-side grants + gate allowlist) -----
	audienceGrant := intersectStringSlices(cfg.AllowedAudiences, subject.Audience)
	for _, hop := range subjectChain {
		audienceGrant = intersectStringSlices(audienceGrant, hop.Audience)
	}
	for _, audience := range requestedAudience {
		if !containsString(audienceGrant, audience) {
			return nil, ErrAudienceMismatch
		}
	}

	// ---- resource-policy audience binding (strictest across resources) -
	var policyAudience []string
	for _, resource := range effectiveResources {
		policy := policyIndex[resource]
		if policyAudience == nil {
			policyAudience = append([]string(nil), policy.Audiences...)
			continue
		}
		policyAudience = intersectStringSlices(policyAudience, policy.Audiences)
	}
	for _, audience := range requestedAudience {
		if !containsString(policyAudience, audience) {
			return nil, ErrResourceMismatch
		}
	}

	// ---- scope intersection (subject + actor + every hop + policies) ---
	scopeGrant := intersectStringSlices(subject.Scopes)
	if hasActor {
		scopeGrant = intersectStringSlices(scopeGrant, actor.Scopes)
	}
	for _, hop := range subjectChain {
		scopeGrant = intersectStringSlices(scopeGrant, hop.Scopes)
	}
	for _, resource := range effectiveResources {
		policy := policyIndex[resource]
		scopeGrant = intersectStringSlices(scopeGrant, policy.Scopes)
	}

	var issuedScopes []string
	if req.Scopes != nil {
		for _, scope := range req.Scopes {
			if !containsString(scopeGrant, scope) {
				return nil, ErrScopeEscalation
			}
		}
		issuedScopes = sortedUniqueSlice(req.Scopes)
	} else {
		sort.Strings(scopeGrant)
		issuedScopes = scopeGrant
		if len(issuedScopes) == 0 {
			return nil, ErrScopeEscalation
		}
	}

	// ---- narrowed lifetime ---------------------------------------------
	expiresAt := subject.ExpiresAt
	if hasActor && actor.ExpiresAt.Before(expiresAt) {
		expiresAt = actor.ExpiresAt
	}
	for _, hop := range subjectChain {
		if hop.ExpiresAt.Before(expiresAt) {
			expiresAt = hop.ExpiresAt
		}
	}
	if !now.Before(expiresAt) {
		return nil, ErrTokenExpired
	}

	plan := &exchangePlan{
		requestedType: req.RequestedTokenType,
		now:           now,
		subject:       subject,
		hasActor:      hasActor,
		alignedChain:  subjectChain,
		audience:      sortedUniqueSlice(requestedAudience),
		resources:     sortedUniqueSlice(effectiveResources),
		scopes:        issuedScopes,
		expiresAt:     expiresAt,
		subjectJTI:    subject.JTI,
		clientID:      req.ClientID,
	}

	// ---- pre-sign the bound issued token (lock-free) --------------------
	if activeKey.KeyID == "" {
		return nil, ErrKeyUnknown
	}
	issuedJTI, err := generateJTI("tok_")
	if err != nil {
		return nil, err
	}

	finalChain := make([]ActorRef, len(subjectChain))
	copy(finalChain, subjectChain)
	if hasActor {
		appended := ActorRef{
			Subject:       actor.Subject,
			Issuer:        actor.Issuer,
			Tenant:        actor.Tenant,
			JTI:           actor.JTI,
			Audience:      plan.audience,
			Scopes:        plan.scopes,
			ExpiresAt:     actor.ExpiresAt,
			KeyID:         activeKey.KeyID,
			KeyGeneration: activeKey.Generation,
		}
		appended.Signature = signHop(appended, activeKey.Secret)
		finalChain = append(finalChain, appended)
	}

	claims := TokenClaims{
		Issuer:        cfg.Issuer,
		Subject:       subject.Subject,
		Tenant:        subject.Tenant,
		Audience:      plan.audience,
		Resource:      plan.resources,
		Scopes:        plan.scopes,
		JTI:           issuedJTI,
		TokenType:     TokenTypeAccessToken,
		KeyID:         activeKey.KeyID,
		KeyGeneration: activeKey.Generation,
		IssuedAt:      now,
		NotBefore:     now,
		ExpiresAt:     expiresAt,
		ActorChain:    finalChain,
	}
	raw, err := encodeToken(envelopeFromClaims(claims), activeKey.Secret)
	if err != nil {
		return nil, err
	}

	expiresIn := int64((expiresAt.Sub(now) + time.Second - 1) / time.Second)
	if expiresIn < 1 {
		expiresIn = 1
	}

	plan.issued = IssuedToken{
		AccessToken:     raw,
		TokenType:       TokenTypeAccessToken,
		IssuedTokenType: plan.requestedType,
		ExpiresIn:       expiresIn,
		Scope:           strings.Join(plan.scopes, " "),
		Audience:        plan.audience,
		Resource:        plan.resources,
		JTI:             issuedJTI,
		Subject:         subject.Subject,
		Tenant:          subject.Tenant,
		ActorChain:      finalChain,
		KeyID:           activeKey.KeyID,
		KeyGeneration:   activeKey.Generation,
		IssuedAt:        now,
		ExpiresAt:       expiresAt,
	}
	plan.record = &TokenRecord{
		JTI:           issuedJTI,
		Subject:       subject.Subject,
		Tenant:        subject.Tenant,
		Audience:      plan.audience,
		Resource:      plan.resources,
		Scopes:        plan.scopes,
		ActorChain:    finalChain,
		KeyID:         activeKey.KeyID,
		KeyGeneration: activeKey.Generation,
		IssuedAt:      now,
		ExpiresAt:     expiresAt,
	}
	plan.replayRecord = &ReplayRecord{
		JTI:        plan.subjectJTI,
		Subject:    subject.Subject,
		ClientID:   plan.clientID,
		ConsumedAt: now,
		ExpiresAt:  subject.ExpiresAt,
		IssuedJTI:  issuedJTI,
	}
	return plan, nil
}

func (g *OauthTokenExchangeGate) purgeExpiredReplayLocked(now time.Time) {
	for jti, record := range g.replay {
		if !record.ExpiresAt.After(now) {
			delete(g.replay, jti)
		}
	}
}

// commitExchange applies the pre-validated plan atomically. The lock is held
// only for the linearizable check-and-mutate of the replay ledger, client
// budget, issued-token cap and their records; all signing already happened.
func (g *OauthTokenExchangeGate) commitExchange(plan *exchangePlan) (IssuedToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := plan.now

	if _, exists := g.replay[plan.subjectJTI]; exists {
		return IssuedToken{}, ErrReplay
	}

	if len(g.replay) >= g.cfg.MaxReplayEntries {
		g.purgeExpiredReplayLocked(now)
		if len(g.replay) >= g.cfg.MaxReplayEntries {
			return IssuedToken{}, ErrReplayTableFull
		}
	}

	budget := g.cfg.PerClientExchangeBudget
	clientBudget := g.budgets[plan.clientID]
	used := 0
	if clientBudget != nil {
		used = clientBudget.used
	}
	if used >= budget {
		return IssuedToken{}, ErrClientBudgetExceeded
	}

	if len(g.tokens) >= g.cfg.MaxIssuedTokens {
		return IssuedToken{}, ErrLimitExceeded
	}
	if _, collision := g.tokens[plan.issued.JTI]; collision {
		return IssuedToken{}, ErrDuplicateJTI
	}

	g.replay[plan.subjectJTI] = plan.replayRecord
	if clientBudget == nil {
		g.budgets[plan.clientID] = &budgetState{used: 1}
	} else {
		clientBudget.used++
	}
	g.tokens[plan.issued.JTI] = plan.record

	g.stats.IssuedTokens.Add(1)
	g.stats.Exchanges.Add(1)
	g.stats.Accepted.Add(1)
	return plan.issued, nil
}

func (g *OauthTokenExchangeGate) accountRejection(err error) {
	g.stats.Exchanges.Add(1)
	g.stats.Rejected.Add(1)
	switch {
	case errors.Is(err, ErrActorChainTooDeep), errors.Is(err, ErrActorChainMismatch),
		errors.Is(err, ErrActorChainCycle), errors.Is(err, ErrActorTokenInvalid):
		g.stats.ChainRejected.Add(1)
	case errors.Is(err, ErrTenantMismatch):
		g.stats.TenantRejected.Add(1)
	case errors.Is(err, ErrAudienceMismatch):
		g.stats.AudienceRejected.Add(1)
	case errors.Is(err, ErrResourceMismatch):
		g.stats.ResourceRejected.Add(1)
	case errors.Is(err, ErrScopeEscalation), errors.Is(err, ErrScopeInvalid):
		g.stats.ScopeRejected.Add(1)
	case errors.Is(err, ErrTokenExpired), errors.Is(err, ErrTokenNotYetValid), errors.Is(err, ErrTokenLifetime):
		g.stats.ExpiredRejected.Add(1)
	case errors.Is(err, ErrTokenTypeUnsupported), errors.Is(err, ErrTokenTypeMismatch):
		g.stats.TokenTypeRejected.Add(1)
	case errors.Is(err, ErrReplay), errors.Is(err, ErrReplayTableFull):
		g.stats.ReplayRejected.Add(1)
	case errors.Is(err, ErrClientBudgetExceeded):
		g.stats.BudgetRejected.Add(1)
	case errors.Is(err, ErrKeyUnknown), errors.Is(err, ErrKeyGeneration),
		errors.Is(err, ErrKeyGenerationRollback), errors.Is(err, ErrKeyRetired),
		errors.Is(err, ErrSignatureInvalid):
		g.stats.KeyRejected.Add(1)
	}
}
