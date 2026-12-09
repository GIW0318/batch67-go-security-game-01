package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

const snapshotVersion = 1

type snapshotEnvelope struct {
	V    int    `json:"v"`
	Data string `json:"d"`
	Sum  string `json:"s"`
}

type snapshotBody struct {
	Gen       uint64            `json:"gen"`
	KeyGen    uint64            `json:"key_gen"`
	FP        string            `json:"fp"`
	ActiveKey string            `json:"active_key"`
	MaxGen    uint64            `json:"max_gen"`
	Keys      []snapKey         `json:"keys"`
	MintJTIs  map[string]string `json:"mint_jtis,omitempty"`
	Replay    []snapReplay      `json:"replay"`
	Budgets   map[string]int    `json:"budgets"`
	Tokens    []snapToken       `json:"tokens"`
	Counters  gateCounters      `json:"counters"`
}

type snapKey struct {
	KeyID      string `json:"kid"`
	Generation uint64 `json:"gen"`
	Secret     []byte `json:"secret"`
	NotBefore  int64  `json:"nb"`
	NotAfter   int64  `json:"na"`
}

type snapReplay struct {
	JTI        string `json:"jti"`
	Subject    string `json:"sub"`
	ClientID   string `json:"cli"`
	ConsumedAt int64  `json:"ca"`
	ExpiresAt  int64  `json:"ea"`
	IssuedJTI  string `json:"ij"`
}

type snapToken struct {
	Record tokenRecordDTO `json:"rec"`
}

type tokenRecordDTO struct {
	JTI              string        `json:"jti"`
	Subject          string        `json:"sub"`
	Tenant           string        `json:"ten"`
	Audience         []string      `json:"aud"`
	Resource         []string      `json:"res"`
	Scopes           []string      `json:"scp"`
	ActorChain       []actorHopDTO `json:"chn"`
	KeyID            string        `json:"kid"`
	KeyGeneration    uint64        `json:"gen"`
	IssuedAt         int64         `json:"iat"`
	ExpiresAt        int64         `json:"exp"`
	Revoked          bool          `json:"rev"`
	RevokedAt        int64         `json:"rat"`
	RevocationReason string        `json:"rr"`
}

// Snapshot serializes keys, replay records, per-client budgets, issued-token
// records, revocations and counters behind an integrity checksum.
func (g *OauthTokenExchangeGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.SnapshotSaves.Add(1)
	g.snapGen++
	body := g.buildSnapshotBodyLocked(g.snapGen)
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: encode body: %v", ErrSnapshotMalformed, err)
	}
	dataSegment := tokenB64.EncodeToString(bodyBytes)
	sum := sha256.Sum256([]byte(dataSegment))
	envelope := snapshotEnvelope{
		V:    snapshotVersion,
		Data: dataSegment,
		Sum:  hex.EncodeToString(sum[:]),
	}
	out, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("%w: encode envelope: %v", ErrSnapshotMalformed, err)
	}
	return out, nil
}

func (g *OauthTokenExchangeGate) buildSnapshotBodyLocked(gen uint64) snapshotBody {
	keys := make([]snapKey, 0, len(g.keyOrder))
	maxGen := uint64(0)
	for _, id := range g.keyOrder {
		entry := g.keys[id]
		key := entry.key
		if key.Generation > maxGen {
			maxGen = key.Generation
		}
		keys = append(keys, snapKey{
			KeyID:      key.KeyID,
			Generation: key.Generation,
			Secret:     append([]byte(nil), key.Secret...),
			NotBefore:  key.NotBefore.UnixNano(),
			NotAfter:   key.NotAfter.UnixNano(),
		})
	}

	replay := make([]snapReplay, 0, len(g.replay))
	for _, record := range g.replay {
		replay = append(replay, snapReplay{
			JTI:        record.JTI,
			Subject:    record.Subject,
			ClientID:   record.ClientID,
			ConsumedAt: record.ConsumedAt.UnixNano(),
			ExpiresAt:  record.ExpiresAt.UnixNano(),
			IssuedJTI:  record.IssuedJTI,
		})
	}

	budgets := make(map[string]int, len(g.budgets))
	for clientID, state := range g.budgets {
		budgets[clientID] = state.used
	}

	tokens := make([]snapToken, 0, len(g.tokens))
	for _, record := range g.tokens {
		tokens = append(tokens, snapToken{Record: tokenRecordToDTO(record)})
	}

	mintJTIs := make(map[string]string, len(g.mintJTIs))
	for jti, kind := range g.mintJTIs {
		mintJTIs[jti] = kind
	}

	return snapshotBody{
		Gen:       gen,
		KeyGen:    maxGen,
		FP:        g.configFP,
		ActiveKey: g.activeID,
		MaxGen:    g.maxGen,
		Keys:      keys,
		MintJTIs:  mintJTIs,
		Replay:    replay,
		Budgets:   budgets,
		Tokens:    tokens,
		Counters:  g.stats.load(),
	}
}

func tokenRecordToDTO(record *TokenRecord) tokenRecordDTO {
	dto := tokenRecordDTO{
		JTI:              record.JTI,
		Subject:          record.Subject,
		Tenant:           record.Tenant,
		Audience:         cloneStrings(record.Audience),
		Resource:         cloneStrings(record.Resource),
		Scopes:           cloneStrings(record.Scopes),
		ActorChain:       chainToDTO(record.ActorChain),
		KeyID:            record.KeyID,
		KeyGeneration:    record.KeyGeneration,
		IssuedAt:         record.IssuedAt.UnixNano(),
		ExpiresAt:        record.ExpiresAt.UnixNano(),
		Revoked:          record.Revoked,
		RevokedAt:        record.RevokedAt.UnixNano(),
		RevocationReason: record.RevocationReason,
	}
	return dto
}

func tokenRecordFromDTO(dto tokenRecordDTO) *TokenRecord {
	return &TokenRecord{
		JTI:              dto.JTI,
		Subject:          dto.Subject,
		Tenant:           dto.Tenant,
		Audience:         cloneStrings(dto.Audience),
		Resource:         cloneStrings(dto.Resource),
		Scopes:           cloneStrings(dto.Scopes),
		ActorChain:       chainFromDTO(dto.ActorChain),
		KeyID:            dto.KeyID,
		KeyGeneration:    dto.KeyGeneration,
		IssuedAt:         time.Unix(0, dto.IssuedAt).UTC(),
		ExpiresAt:        time.Unix(0, dto.ExpiresAt).UTC(),
		Revoked:          dto.Revoked,
		RevokedAt:        time.Unix(0, dto.RevokedAt).UTC(),
		RevocationReason: dto.RevocationReason,
	}
}

// Restore validates a snapshot in full and then atomically replaces the gate
// state. A failed restore leaves the previous state untouched; the failure
// meter is the only observable mutation on the rejected path.
func (g *OauthTokenExchangeGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.restoreSnapshotLocked(data); err != nil {
		g.stats.SnapshotFailures.Add(1)
		return err
	}
	g.stats.SnapshotRestores.Add(1)
	return nil
}

func (g *OauthTokenExchangeGate) restoreSnapshotLocked(data []byte) error {
	if len(data) == 0 {
		return ErrSnapshotMalformed
	}
	envelope := &snapshotEnvelope{}
	if err := json.Unmarshal(data, envelope); err != nil {
		return fmt.Errorf("%w: %v", ErrSnapshotMalformed, err)
	}
	if envelope.V != snapshotVersion || envelope.Data == "" || envelope.Sum == "" {
		return ErrSnapshotMalformed
	}
	sum := sha256.Sum256([]byte(envelope.Data))
	if hex.EncodeToString(sum[:]) != envelope.Sum {
		return ErrSnapshotChecksum
	}
	bodyBytes, err := tokenB64.DecodeString(envelope.Data)
	if err != nil {
		return fmt.Errorf("%w: payload encoding", ErrSnapshotMalformed)
	}
	body := &snapshotBody{}
	if err := json.Unmarshal(bodyBytes, body); err != nil {
		return fmt.Errorf("%w: body: %v", ErrSnapshotMalformed, err)
	}

	// Configuration fingerprint binds the snapshot to this gate identity.
	if body.FP != g.configFP {
		return fmt.Errorf("%w: snapshot configuration does not match this gate", ErrInvalidConfig)
	}

	// Snapshot generations are monotonic per gate; an older blob is stale.
	if body.Gen < g.snapGen {
		return fmt.Errorf("%w: snapshot gen %d < current %d", ErrSnapshotStale, body.Gen, g.snapGen)
	}

	// Key generations can never move backwards on restore.
	computedMaxGen := uint64(0)
	seenKeyGen := make(map[uint64]struct{}, len(body.Keys))
	seenKeyID := make(map[string]struct{}, len(body.Keys))
	for _, key := range body.Keys {
		if key.KeyID == "" || len(key.Secret) == 0 {
			return ErrSnapshotMalformed
		}
		if _, dup := seenKeyID[key.KeyID]; dup {
			return ErrSnapshotMalformed
		}
		seenKeyID[key.KeyID] = struct{}{}
		if key.Generation == 0 {
			return ErrSnapshotMalformed
		}
		if _, dup := seenKeyGen[key.Generation]; dup {
			return ErrSnapshotMalformed
		}
		seenKeyGen[key.Generation] = struct{}{}
		if key.Generation > computedMaxGen {
			computedMaxGen = key.Generation
		}
	}
	if body.KeyGen != computedMaxGen || body.MaxGen != computedMaxGen {
		return ErrSnapshotMalformed
	}
	if computedMaxGen < g.maxGen {
		return fmt.Errorf("%w: snapshot key gen %d < gate %d", ErrKeyGenerationRollback, computedMaxGen, g.maxGen)
	}
	if body.ActiveKey != "" {
		if _, ok := seenKeyID[body.ActiveKey]; !ok {
			return ErrSnapshotMalformed
		}
	}

	// Validate the remaining state shapes before building replacements.
	for _, record := range body.Replay {
		if record.JTI == "" || record.ExpiresAt == 0 {
			return ErrSnapshotMalformed
		}
	}
	for clientID, used := range body.Budgets {
		if clientID == "" || used < 0 || used > g.cfg.PerClientExchangeBudget {
			return ErrSnapshotMalformed
		}
	}
	for _, item := range body.Tokens {
		record := item.Record
		if record.JTI == "" || record.ExpiresAt == 0 {
			return ErrSnapshotMalformed
		}
	}

	// Build the complete replacement state locally; only swap after every
	// validation and conversion has succeeded.
	newKeys := make(map[string]*keyEntry, len(body.Keys))
	newOrder := make([]string, 0, len(body.Keys))
	for _, key := range body.Keys {
		newKeys[key.KeyID] = &keyEntry{key: SigningKey{
			KeyID:      key.KeyID,
			Generation: key.Generation,
			Secret:     append([]byte(nil), key.Secret...),
			NotBefore:  time.Unix(0, key.NotBefore).UTC(),
			NotAfter:   time.Unix(0, key.NotAfter).UTC(),
		}}
		newOrder = append(newOrder, key.KeyID)
	}

	newReplay := make(map[string]*ReplayRecord, len(body.Replay))
	for _, record := range body.Replay {
		newReplay[record.JTI] = &ReplayRecord{
			JTI:        record.JTI,
			Subject:    record.Subject,
			ClientID:   record.ClientID,
			ConsumedAt: time.Unix(0, record.ConsumedAt).UTC(),
			ExpiresAt:  time.Unix(0, record.ExpiresAt).UTC(),
			IssuedJTI:  record.IssuedJTI,
		}
	}

	newBudgets := make(map[string]*budgetState, len(body.Budgets))
	for clientID, used := range body.Budgets {
		newBudgets[clientID] = &budgetState{used: used}
	}

	newTokens := make(map[string]*TokenRecord, len(body.Tokens))
	for _, item := range body.Tokens {
		record := tokenRecordFromDTO(item.Record)
		newTokens[record.JTI] = record
	}

	newMintJTIs := make(map[string]string, len(body.MintJTIs))
	for jti, kind := range body.MintJTIs {
		newMintJTIs[jti] = kind
	}

	g.keys = newKeys
	g.keyOrder = newOrder
	g.activeID = body.ActiveKey
	g.maxGen = body.MaxGen
	g.replay = newReplay
	g.budgets = newBudgets
	g.tokens = newTokens
	g.mintJTIs = newMintJTIs
	g.stats.store(body.Counters)
	g.snapGen = body.Gen
	g.publishViewLocked()
	return nil
}
