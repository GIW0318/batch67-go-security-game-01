package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

// Errors reported while authorizing card transactions.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrCardExists           = errors.New("card already registered")
	ErrCardNotFound         = errors.New("card not found")
	ErrKeyGenerationUnknown = errors.New("key generation unknown")
	ErrKeyGenerationRetired = errors.New("key generation retired")
	ErrKeyGenerationExpired = errors.New("key generation expired")
	ErrKeyGenerationOrder   = errors.New("key generation order violated")
	ErrCurrencyMismatch     = errors.New("currency mismatch")
	ErrAtcReplay            = errors.New("application transaction counter did not advance")
	ErrAtcJump              = errors.New("application transaction counter jumped beyond the window")
	ErrCryptogramMismatch   = errors.New("transaction cryptogram mismatch")
	ErrOnlineBudgetExceeded = errors.New("daily online budget exceeded")
	ErrOfflineLimitExceeded = errors.New("offline spend limit exceeded")
	ErrResponseMismatch     = errors.New("response cryptogram mismatch")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// EmvConfig bounds the ATC window, daily online attempts and key lifetime.
type EmvConfig struct {
	MaxAtcWindow     int64
	MaxDailyOnline   int
	KeyGenerationTTL int64
}

// CardProfile is the registration form of one payment card.
type CardProfile struct {
	CardID        string
	MasterKey     string
	KeyGeneration string
	Currency      string
	OfflineLimit  int64
}

// CardAuthRecord is the issuer side state of one card.
type CardAuthRecord struct {
	CardID         string
	KeyGeneration  string
	AtcHighWater   int64
	Currency       string
	DailyOnline    int
	OfflineSpent   int64
	CloneSuspected bool
}

// CryptogramRequest is one transaction submitted by an acquirer terminal.
type CryptogramRequest struct {
	CardID               string
	KeyGeneration        string
	ATC                  int64
	UnpredictableNumber  string
	Amount               int64
	Currency             string
	TerminalCapabilities string
	TerminalData         string
	Cryptogram           string
}

// IssuerResponse is the issuer decision for one transaction.
type IssuerResponse struct {
	CardID             string
	Approved           bool
	OnlineRequired     bool
	ATC                int64
	ResponseCryptogram string
}

// EmvStats reports card, approval and rotation counters.
type EmvStats struct {
	Cards          int
	Approved       int
	Declined       int
	CloneSuspected int
	Rotations      int
}

type keyGenerationState struct {
	name        string
	masterKey   string
	createdTick int64
	retired     bool
}

type cardState struct {
	record      CardAuthRecord
	offlineCap  int64
	generations map[string]*keyGenerationState
}

// EmvCryptogramIssuer owns card key generations, ATC high watermarks and
// offline risk counters.
type EmvCryptogramIssuer struct {
	mu        sync.RWMutex
	cfg       EmvConfig
	tick      int64
	cards     map[string]*cardState
	approved  int
	declined  int
	rotations int
}

// NewEmvCryptogramIssuer builds an empty issuer.
func NewEmvCryptogramIssuer(cfg EmvConfig) *EmvCryptogramIssuer {
	return &EmvCryptogramIssuer{
		cfg:   cfg,
		cards: make(map[string]*cardState),
	}
}

// Config returns the issuer configuration.
func (i *EmvCryptogramIssuer) Config() EmvConfig {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.cfg
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (i *EmvCryptogramIssuer) SetTick(tick int64) error {
	if tick < 0 {
		return ErrInvalidRequest
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if tick < i.tick {
		return ErrInvalidRequest
	}
	i.tick = tick
	return nil
}

// Tick returns the current logical clock.
func (i *EmvCryptogramIssuer) Tick() int64 {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.tick
}

// RegisterCard registers one card together with its first key generation.
func (i *EmvCryptogramIssuer) RegisterCard(profile CardProfile) error {
	if profile.CardID == "" || profile.MasterKey == "" ||
		profile.KeyGeneration == "" || profile.Currency == "" ||
		profile.OfflineLimit < 0 {
		return ErrInvalidRequest
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	if _, exists := i.cards[profile.CardID]; exists {
		return ErrCardExists
	}
	i.cards[profile.CardID] = &cardState{
		record: CardAuthRecord{
			CardID:        profile.CardID,
			KeyGeneration: profile.KeyGeneration,
			Currency:      profile.Currency,
		},
		offlineCap: profile.OfflineLimit,
		generations: map[string]*keyGenerationState{
			profile.KeyGeneration: {
				name:        profile.KeyGeneration,
				masterKey:   profile.MasterKey,
				createdTick: i.tick,
			},
		},
	}
	return nil
}

// RotateKey adds a new key generation and retires the current one.
func (i *EmvCryptogramIssuer) RotateKey(cardID, generation, masterKey string) error {
	if cardID == "" || generation == "" || masterKey == "" {
		return ErrInvalidRequest
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	card, ok := i.cards[cardID]
	if !ok {
		return ErrCardNotFound
	}
	if _, exists := card.generations[generation]; exists {
		return ErrKeyGenerationOrder
	}
	current, ok := card.generations[card.record.KeyGeneration]
	if !ok {
		return ErrKeyGenerationOrder
	}
	current.retired = true
	card.generations[generation] = &keyGenerationState{
		name:        generation,
		masterKey:   masterKey,
		createdTick: i.tick,
	}
	card.record.KeyGeneration = generation
	i.rotations++
	return nil
}

// DeriveApplicationKey derives the application cryptogram key for one card
// and key generation.
func (i *EmvCryptogramIssuer) DeriveApplicationKey(masterKey, cardID, generation string) string {
	if masterKey == "" || cardID == "" || generation == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(masterKey))
	mac.Write([]byte("emv-application-key-v1\x00"))
	writeLengthPrefixed(mac, cardID)
	writeLengthPrefixed(mac, generation)
	return hex.EncodeToString(mac.Sum(nil))
}

// CryptogramDigest computes the transaction cryptogram over the transaction
// fields.
func (i *EmvCryptogramIssuer) CryptogramDigest(key string, atc int64, unpredictableNumber string, amount int64, currency, terminalCapabilities, terminalData string) string {
	if key == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("emv-transaction-cryptogram-v1\x00"))
	writeInt64(mac, atc)
	writeLengthPrefixed(mac, unpredictableNumber)
	writeInt64(mac, amount)
	writeLengthPrefixed(mac, currency)
	writeLengthPrefixed(mac, terminalCapabilities)
	writeLengthPrefixed(mac, terminalData)
	return hex.EncodeToString(mac.Sum(nil))
}

// Authorize verifies one transaction cryptogram and advances the ATC high
// watermark.
func (i *EmvCryptogramIssuer) Authorize(req CryptogramRequest) (IssuerResponse, error) {
	if req.CardID == "" || req.KeyGeneration == "" || req.ATC <= 0 ||
		req.UnpredictableNumber == "" || req.Amount < 0 || req.Currency == "" ||
		req.Cryptogram == "" {
		i.recordDeclined()
		return IssuerResponse{}, ErrInvalidRequest
	}

	i.mu.Lock()
	defer i.mu.Unlock()

	card, ok := i.cards[req.CardID]
	if !ok {
		i.declined++
		return IssuerResponse{}, ErrCardNotFound
	}
	generation, ok := card.generations[req.KeyGeneration]
	if !ok {
		i.declined++
		return IssuerResponse{}, ErrKeyGenerationUnknown
	}
	if generation.retired {
		i.declined++
		return IssuerResponse{}, ErrKeyGenerationRetired
	}
	if i.cfg.KeyGenerationTTL > 0 && i.tick-generation.createdTick >= i.cfg.KeyGenerationTTL {
		i.declined++
		return IssuerResponse{}, ErrKeyGenerationExpired
	}
	if req.Currency != card.record.Currency {
		i.declined++
		return IssuerResponse{}, ErrCurrencyMismatch
	}

	key := i.DeriveApplicationKey(generation.masterKey, req.CardID, req.KeyGeneration)
	expected := i.CryptogramDigest(key, req.ATC, req.UnpredictableNumber, req.Amount, req.Currency, req.TerminalCapabilities, req.TerminalData)
	if !constantTimeEqual(expected, req.Cryptogram) {
		i.declined++
		return IssuerResponse{}, ErrCryptogramMismatch
	}

	if req.ATC <= card.record.AtcHighWater {
		i.declined++
		return IssuerResponse{}, ErrAtcReplay
	}
	if req.ATC-card.record.AtcHighWater > i.cfg.MaxAtcWindow {
		card.record.CloneSuspected = true
		i.declined++
		return IssuerResponse{}, ErrAtcJump
	}
	if card.record.DailyOnline >= i.cfg.MaxDailyOnline {
		i.declined++
		return IssuerResponse{}, ErrOnlineBudgetExceeded
	}

	card.record.AtcHighWater = req.ATC
	card.record.DailyOnline++
	i.approved++
	return IssuerResponse{
		CardID:             req.CardID,
		Approved:           true,
		OnlineRequired:     true,
		ATC:                req.ATC,
		ResponseCryptogram: i.responseCryptogram(key, req.CardID, req.KeyGeneration, req.ATC, req.Cryptogram),
	}, nil
}

// VerifyResponse checks that a response cryptogram was produced for the same
// card, key generation and ATC as the request.
func (i *EmvCryptogramIssuer) VerifyResponse(req CryptogramRequest, resp IssuerResponse) error {
	if req.CardID == "" || req.KeyGeneration == "" || req.ATC <= 0 ||
		req.UnpredictableNumber == "" || req.Amount < 0 || req.Currency == "" ||
		req.Cryptogram == "" {
		return ErrInvalidRequest
	}

	i.mu.RLock()
	defer i.mu.RUnlock()
	card, ok := i.cards[req.CardID]
	if !ok {
		return ErrCardNotFound
	}
	generation, ok := card.generations[req.KeyGeneration]
	if !ok {
		return ErrResponseMismatch
	}
	if resp.CardID != req.CardID || resp.ATC != req.ATC || !resp.Approved ||
		resp.ResponseCryptogram == "" {
		return ErrResponseMismatch
	}

	key := i.DeriveApplicationKey(generation.masterKey, req.CardID, req.KeyGeneration)
	expectedCryptogram := i.CryptogramDigest(key, req.ATC, req.UnpredictableNumber, req.Amount, req.Currency, req.TerminalCapabilities, req.TerminalData)
	if !constantTimeEqual(expectedCryptogram, req.Cryptogram) {
		return ErrResponseMismatch
	}
	expectedResponse := i.responseCryptogram(key, req.CardID, req.KeyGeneration, req.ATC, req.Cryptogram)
	if !constantTimeEqual(expectedResponse, resp.ResponseCryptogram) {
		return ErrResponseMismatch
	}
	return nil
}

// OfflineVerdict reports whether the remaining offline budget covers the
// amount.
func (i *EmvCryptogramIssuer) OfflineVerdict(cardID string, amount int64) (bool, error) {
	if cardID == "" || amount < 0 {
		return false, ErrInvalidRequest
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	card, ok := i.cards[cardID]
	if !ok {
		return false, ErrCardNotFound
	}
	return amount <= card.offlineCap-card.record.OfflineSpent, nil
}

// RecordOffline adds one completed offline transaction to the card.
func (i *EmvCryptogramIssuer) RecordOffline(cardID string, amount int64) error {
	if cardID == "" || amount < 0 {
		return ErrInvalidRequest
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	card, ok := i.cards[cardID]
	if !ok {
		return ErrCardNotFound
	}
	if amount > card.offlineCap-card.record.OfflineSpent {
		return ErrOfflineLimitExceeded
	}
	card.record.OfflineSpent += amount
	return nil
}

// Card returns the issuer side state of one card.
func (i *EmvCryptogramIssuer) Card(cardID string) (CardAuthRecord, error) {
	if cardID == "" {
		return CardAuthRecord{}, ErrInvalidRequest
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	card, ok := i.cards[cardID]
	if !ok {
		return CardAuthRecord{}, ErrCardNotFound
	}
	return card.record, nil
}

// ResetDaily clears the daily online counter of one card.
func (i *EmvCryptogramIssuer) ResetDaily(cardID string) error {
	if cardID == "" {
		return ErrInvalidRequest
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	card, ok := i.cards[cardID]
	if !ok {
		return ErrCardNotFound
	}
	card.record.DailyOnline = 0
	return nil
}

// Stats reports card, approval and rotation counters.
func (i *EmvCryptogramIssuer) Stats() EmvStats {
	i.mu.RLock()
	defer i.mu.RUnlock()
	cloneSuspected := 0
	for _, card := range i.cards {
		if card.record.CloneSuspected {
			cloneSuspected++
		}
	}
	return EmvStats{
		Cards:          len(i.cards),
		Approved:       i.approved,
		Declined:       i.declined,
		CloneSuspected: cloneSuspected,
		Rotations:      i.rotations,
	}
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version   int            `json:"version"`
	Tick      int64          `json:"tick"`
	Cards     []snapshotCard `json:"cards"`
	Approved  int            `json:"approved"`
	Declined  int            `json:"declined"`
	Rotations int            `json:"rotations"`
}

type snapshotCard struct {
	CardID         string               `json:"card_id"`
	KeyGeneration  string               `json:"key_generation"`
	AtcHighWater   int64                `json:"atc_high_water"`
	Currency       string               `json:"currency"`
	DailyOnline    int                  `json:"daily_online"`
	OfflineSpent   int64                `json:"offline_spent"`
	CloneSuspected bool                 `json:"clone_suspected"`
	OfflineLimit   int64                `json:"offline_limit"`
	Generations    []snapshotGeneration `json:"generations"`
}

type snapshotGeneration struct {
	Name        string `json:"name"`
	MasterKey   string `json:"master_key"`
	CreatedTick int64  `json:"created_tick"`
	Retired     bool   `json:"retired"`
}

// Snapshot exports cards, key generations, watermarks and counters.
func (i *EmvCryptogramIssuer) Snapshot() ([]byte, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()

	cardIDs := make([]string, 0, len(i.cards))
	for cardID := range i.cards {
		cardIDs = append(cardIDs, cardID)
	}
	sort.Strings(cardIDs)

	payload := snapshotPayload{
		Version:   snapshotVersion,
		Tick:      i.tick,
		Cards:     make([]snapshotCard, 0, len(cardIDs)),
		Approved:  i.approved,
		Declined:  i.declined,
		Rotations: i.rotations,
	}
	for _, cardID := range cardIDs {
		card := i.cards[cardID]
		generationNames := make([]string, 0, len(card.generations))
		for name := range card.generations {
			generationNames = append(generationNames, name)
		}
		sort.Strings(generationNames)
		generations := make([]snapshotGeneration, 0, len(generationNames))
		for _, name := range generationNames {
			generation := card.generations[name]
			generations = append(generations, snapshotGeneration{
				Name:        generation.name,
				MasterKey:   generation.masterKey,
				CreatedTick: generation.createdTick,
				Retired:     generation.retired,
			})
		}
		record := card.record
		payload.Cards = append(payload.Cards, snapshotCard{
			CardID:         record.CardID,
			KeyGeneration:  record.KeyGeneration,
			AtcHighWater:   record.AtcHighWater,
			Currency:       record.Currency,
			DailyOnline:    record.DailyOnline,
			OfflineSpent:   record.OfflineSpent,
			CloneSuspected: record.CloneSuspected,
			OfflineLimit:   card.offlineCap,
			Generations:    generations,
		})
	}
	return json.Marshal(payload)
}

// Restore replaces the whole issuer state from a snapshot.
func (i *EmvCryptogramIssuer) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(payload); err != nil {
		return ErrBadSnapshot
	}

	cards := make(map[string]*cardState, len(payload.Cards))
	for _, wireCard := range payload.Cards {
		generations := make(map[string]*keyGenerationState, len(wireCard.Generations))
		for _, wireGeneration := range wireCard.Generations {
			generations[wireGeneration.Name] = &keyGenerationState{
				name:        wireGeneration.Name,
				masterKey:   wireGeneration.MasterKey,
				createdTick: wireGeneration.CreatedTick,
				retired:     wireGeneration.Retired,
			}
		}
		cards[wireCard.CardID] = &cardState{
			record: CardAuthRecord{
				CardID:         wireCard.CardID,
				KeyGeneration:  wireCard.KeyGeneration,
				AtcHighWater:   wireCard.AtcHighWater,
				Currency:       wireCard.Currency,
				DailyOnline:    wireCard.DailyOnline,
				OfflineSpent:   wireCard.OfflineSpent,
				CloneSuspected: wireCard.CloneSuspected,
			},
			offlineCap:  wireCard.OfflineLimit,
			generations: generations,
		}
	}

	i.mu.Lock()
	i.tick = payload.Tick
	i.cards = cards
	i.approved = payload.Approved
	i.declined = payload.Declined
	i.rotations = payload.Rotations
	i.mu.Unlock()
	return nil
}

func (i *EmvCryptogramIssuer) recordDeclined() {
	i.mu.Lock()
	i.declined++
	i.mu.Unlock()
}

func (i *EmvCryptogramIssuer) responseCryptogram(key, cardID, generation string, atc int64, requestCryptogram string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("emv-response-cryptogram-v1\x00"))
	writeLengthPrefixed(mac, cardID)
	writeLengthPrefixed(mac, generation)
	writeInt64(mac, atc)
	writeLengthPrefixed(mac, requestCryptogram)
	return hex.EncodeToString(mac.Sum(nil))
}

func writeLengthPrefixed(w io.Writer, value string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = w.Write(length[:])
	_, _ = w.Write([]byte(value))
}

func writeInt64(w io.Writer, value int64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], uint64(value))
	_, _ = w.Write(encoded[:])
}

func constantTimeEqual(left, right string) bool {
	leftBytes := []byte(left)
	rightBytes := []byte(right)
	return hmac.Equal(leftBytes, rightBytes)
}

func validateSnapshot(payload snapshotPayload) error {
	if payload.Version != snapshotVersion || payload.Tick < 0 || payload.Cards == nil ||
		payload.Approved < 0 || payload.Declined < 0 || payload.Rotations < 0 {
		return ErrBadSnapshot
	}
	seenCards := make(map[string]struct{}, len(payload.Cards))
	for _, card := range payload.Cards {
		if card.CardID == "" || card.KeyGeneration == "" || card.Currency == "" ||
			card.AtcHighWater < 0 || card.DailyOnline < 0 ||
			card.OfflineSpent < 0 || card.OfflineLimit < 0 ||
			card.OfflineSpent > card.OfflineLimit || len(card.Generations) == 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := seenCards[card.CardID]; duplicate {
			return ErrBadSnapshot
		}
		seenCards[card.CardID] = struct{}{}

		seenGenerations := make(map[string]struct{}, len(card.Generations))
		currentFound := false
		for _, generation := range card.Generations {
			if generation.Name == "" || generation.MasterKey == "" ||
				generation.CreatedTick < 0 || generation.CreatedTick > payload.Tick {
				return ErrBadSnapshot
			}
			if _, duplicate := seenGenerations[generation.Name]; duplicate {
				return ErrBadSnapshot
			}
			seenGenerations[generation.Name] = struct{}{}
			if generation.Name == card.KeyGeneration {
				if generation.Retired {
					return ErrBadSnapshot
				}
				currentFound = true
			} else if !generation.Retired {
				return ErrBadSnapshot
			}
		}
		if !currentFound {
			return ErrBadSnapshot
		}
	}
	return nil
}
