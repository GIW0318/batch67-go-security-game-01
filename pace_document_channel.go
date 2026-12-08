package task

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Errors reported while selecting the document application, running PACE and
// exchanging protected messages.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrStateViolation     = errors.New("session state does not allow this operation")
	ErrUnsupportedMapping = errors.New("unsupported mapping algorithm")
	ErrPasswordMismatch   = errors.New("password does not match")
	ErrDocumentBlocked    = errors.New("document is blocked")
	ErrSessionNotFound    = errors.New("session not found")
	ErrSessionTerminated  = errors.New("session already terminated")
	ErrTokenMismatch      = errors.New("authentication token mismatch")
	ErrCounterMismatch    = errors.New("send sequence counter mismatch")
	ErrIntegrity          = errors.New("secure messaging integrity check failed")
	ErrAPDUBudget         = errors.New("message budget exhausted")
	ErrChainTooLong       = errors.New("chained data exceeds the limit")
	ErrSessionExpired     = errors.New("session lifetime expired")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

const (
	frameMagic        = "PCM1"
	frameVersion byte = 1

	frameMagicSize       = 4
	frameVersionSize     = 1
	frameFlagsSize       = 1
	frameKeyGenSize      = 2
	frameSequenceSize    = 8
	framePlainLenSize    = 4
	frameCipherLenSize   = 4
	frameNonceSize       = 12
	frameHeaderSize      = frameMagicSize + frameVersionSize + frameFlagsSize + frameKeyGenSize + frameSequenceSize + framePlainLenSize + frameCipherLenSize + frameNonceSize
	frameMACSize         = sha256.Size
	aesGCMTagSize        = 16
	snapshotMagic        = "PACE-SNAP-01"
	snapshotNonceSize    = 12
	snapshotEnvelopeSize = len(snapshotMagic) + 1 + 4 + snapshotNonceSize
)

// PaceConfig carries the supported mapping algorithms and the hard limits of
// one read session.
type PaceConfig struct {
	MappingAlgorithms []string
	MaxAttempts       int
	MaxAPDUs          int
	MaxChainBytes     int
	SessionLifetime   int64
}

// PacePassword is the password reference and value derived from the MRZ or the
// CAN of one document.
type PacePassword struct {
	Reference string
	Value     string
}

// PaceState describes how far one PACE session has progressed.
type PaceState int

const (
	// PaceIdle means no application was selected.
	PaceIdle PaceState = iota
	// PaceAppSelected means the application is selected and PACE may start.
	PaceAppSelected
	// PaceStarted means the document chose a mapping and an ephemeral key.
	PaceStarted
	// PaceMapped means both ephemeral public values and the shared secret are
	// bound to the session.
	PaceMapped
	// PaceSecureMessaging means both tokens matched and messages may flow.
	PaceSecureMessaging
	// PaceTerminated means the session is terminal.
	PaceTerminated
)

// PaceSession is the document visible state of one PACE session.
type PaceSession struct {
	ID                string
	State             PaceState
	Mapping           string
	PasswordReference string
	DocumentPublic    string
	ReaderPublic      string
	SendCounter       int
	KeyGeneration     int
	CreatedAt         int64
}

// PaceStats reports attempt, session and message counters.
type PaceStats struct {
	Attempts   int
	Failures   int
	Sessions   int
	Terminated int
	APDUs      int
}

type sessionState struct {
	record   PaceSession
	sendSeq  uint64
	recvSeq  uint64
	apduUsed int
	encKey   []byte
	macKey   []byte
}

type snapshotRecord struct {
	ID                string    `json:"id"`
	State             PaceState `json:"state"`
	Mapping           string    `json:"mapping"`
	PasswordReference string    `json:"password_reference"`
	DocumentPublic    string    `json:"document_public"`
	ReaderPublic      string    `json:"reader_public"`
	SendCounter       int       `json:"send_counter"`
	KeyGeneration     int       `json:"key_generation"`
	CreatedAt         int64     `json:"created_at"`
	SendSequence      uint64    `json:"send_sequence"`
	ReceiveSequence   uint64    `json:"receive_sequence"`
	APDUUsed          int       `json:"apdu_used"`
	EncKey            []byte    `json:"enc_key"`
	MacKey            []byte    `json:"mac_key"`
}

type snapshotData struct {
	Version     int              `json:"version"`
	Attempts    int              `json:"attempts"`
	Blocked     bool             `json:"blocked"`
	AppSelected bool             `json:"app_selected"`
	SelectedApp string           `json:"selected_app"`
	NextSession int              `json:"next_session"`
	Stats       PaceStats        `json:"stats"`
	Sessions    []snapshotRecord `json:"sessions"`
}

// PaceDocumentChannel owns the document password, the attempt counter and the
// PACE sessions of one document.
type PaceDocumentChannel struct {
	cfg      PaceConfig
	password PacePassword
	now      int64
	mu       sync.Mutex

	appSelected bool
	selectedApp string
	attempts    int
	blocked     bool
	nextSession int
	stats       PaceStats
	sessions    map[string]*sessionState
}

// NewPaceDocumentChannel builds a document channel bound to one password.
func NewPaceDocumentChannel(cfg PaceConfig, password PacePassword) *PaceDocumentChannel {
	d := &PaceDocumentChannel{
		cfg:      cfg,
		password: password,
		attempts: cfg.MaxAttempts,
		sessions: make(map[string]*sessionState),
	}
	if cfg.MaxAttempts <= 0 {
		d.attempts = 0
		d.blocked = true
	}
	return d
}

// Config returns the mapping algorithms and hard limits.
func (d *PaceDocumentChannel) Config() PaceConfig {
	return d.cfg
}

// PasswordReference returns the reference of the bound password.
func (d *PaceDocumentChannel) PasswordReference() string {
	return d.password.Reference
}

// SetNow moves the logical clock used for session lifetime checks.
func (d *PaceDocumentChannel) SetNow(now int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = now
}

// SelectApplication selects the travel document application. PACE cannot start
// before a non-empty application is selected.
func (d *PaceDocumentChannel) SelectApplication(appID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if appID == "" {
		return fmt.Errorf("%w: application identifier is empty", ErrInvalidRequest)
	}
	d.appSelected = true
	d.selectedApp = appID
	return nil
}

// StartPace negotiates the mapping algorithm and consumes one password attempt
// when the presented password does not match.
func (d *PaceDocumentChannel) StartPace(mapping string, presentedPassword string) (PaceSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.appSelected {
		return PaceSession{}, fmt.Errorf("%w: application was not selected", ErrStateViolation)
	}
	if d.blocked || d.attempts <= 0 {
		return PaceSession{}, fmt.Errorf("%w: retry budget is exhausted", ErrDocumentBlocked)
	}
	if !mappingSupported(d.cfg.MappingAlgorithms, mapping) {
		return PaceSession{}, fmt.Errorf("%w: %q", ErrUnsupportedMapping, mapping)
	}

	d.stats.Attempts++
	if subtle.ConstantTimeCompare([]byte(d.password.Value), []byte(presentedPassword)) != 1 {
		if d.attempts > 0 {
			d.attempts--
		}
		d.stats.Failures++
		if d.attempts <= 0 {
			d.attempts = 0
			d.blocked = true
		}
		return PaceSession{}, fmt.Errorf("%w", ErrPasswordMismatch)
	}

	d.nextSession++
	documentPublic, err := randomHex(16)
	if err != nil {
		return PaceSession{}, fmt.Errorf("generate document ephemeral public value: %w", err)
	}
	session := &sessionState{
		record: PaceSession{
			ID:                fmt.Sprintf("pace-session-%d", d.nextSession),
			State:             PaceStarted,
			Mapping:           mapping,
			PasswordReference: d.password.Reference,
			DocumentPublic:    documentPublic,
			CreatedAt:         d.now,
		},
	}
	d.sessions[session.record.ID] = session
	d.stats.Sessions++
	return session.record, nil
}

// MapKeys binds the reader ephemeral public value to the session transcript.
func (d *PaceDocumentChannel) MapKeys(sessionID string, readerPublic string) (PaceSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.liveSessionLocked(sessionID)
	if err != nil {
		return PaceSession{}, err
	}
	if session.record.State != PaceStarted {
		return PaceSession{}, fmt.Errorf("%w: mapping is already bound", ErrStateViolation)
	}
	if readerPublic == "" {
		return PaceSession{}, fmt.Errorf("%w: reader public value is empty", ErrInvalidRequest)
	}
	if readerPublic == session.record.DocumentPublic {
		return PaceSession{}, fmt.Errorf("%w: reader and document public values must differ", ErrInvalidRequest)
	}

	session.record.ReaderPublic = readerPublic
	session.record.State = PaceMapped
	return session.record, nil
}

// DocumentToken builds the document authentication token over the transcript.
func (d *PaceDocumentChannel) DocumentToken(sessionID string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.mappedSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	return authenticationToken(d.password.Value, session, "document-token"), nil
}

// ReaderToken builds the reader authentication token over the transcript.
func (d *PaceDocumentChannel) ReaderToken(sessionID string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.mappedSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	return authenticationToken(d.password.Value, session, "reader-token"), nil
}

// VerifyTokens checks both tokens in constant time and opens secure messaging.
func (d *PaceDocumentChannel) VerifyTokens(sessionID string, documentToken, readerToken []byte) (PaceSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.mappedSessionLocked(sessionID)
	if err != nil {
		return PaceSession{}, err
	}

	expectedDocument := authenticationToken(d.password.Value, session, "document-token")
	expectedReader := authenticationToken(d.password.Value, session, "reader-token")
	documentOK := hmac.Equal(expectedDocument, documentToken)
	readerOK := hmac.Equal(expectedReader, readerToken)
	if !documentOK || !readerOK {
		d.terminateLocked(session)
		return PaceSession{}, fmt.Errorf("%w", ErrTokenMismatch)
	}

	transcript := sessionTranscript(session)
	session.encKey = deriveKey(d.password.Value, "pace-secure-messaging-aes-256-gcm", transcript)
	session.macKey = deriveKey(d.password.Value, "pace-secure-messaging-hmac-sha256", transcript)
	session.sendSeq = 0
	session.recvSeq = 0
	session.apduUsed = 0
	session.record.SendCounter = 0
	session.record.KeyGeneration = 1
	session.record.State = PaceSecureMessaging
	return session.record, nil
}

// SealMessage protects one payload with the next send sequence counter.
func (d *PaceDocumentChannel) SealMessage(sessionID string, payload []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.secureSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	if d.expiredLocked(session) {
		d.terminateLocked(session)
		return nil, fmt.Errorf("%w", ErrSessionExpired)
	}
	if err := d.consumeAPDULocked(session); err != nil {
		return nil, err
	}
	if len(payload) > d.cfg.MaxChainBytes {
		d.terminateLocked(session)
		return nil, fmt.Errorf("%w: payload %d bytes exceeds %d", ErrChainTooLong, len(payload), d.cfg.MaxChainBytes)
	}

	sealed, err := sealFrameLocked(session, payload)
	if err != nil {
		return nil, err
	}
	session.sendSeq++
	session.record.SendCounter++
	return sealed, nil
}

// OpenMessage verifies and unwraps one protected payload.
func (d *PaceDocumentChannel) OpenMessage(sessionID string, sealed []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, err := d.secureSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	if d.expiredLocked(session) {
		d.terminateLocked(session)
		return nil, fmt.Errorf("%w", ErrSessionExpired)
	}
	if err := d.consumeAPDULocked(session); err != nil {
		return nil, err
	}

	payload, err := openFrameLocked(d.cfg.MaxChainBytes, session, sealed)
	if err != nil {
		if errors.Is(err, ErrCounterMismatch) || errors.Is(err, ErrIntegrity) || errors.Is(err, ErrChainTooLong) {
			d.terminateLocked(session)
		}
		return nil, err
	}

	session.recvSeq++
	session.record.SendCounter++
	return payload, nil
}

// Session returns a copy of one session record.
func (d *PaceDocumentChannel) Session(sessionID string) (PaceSession, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, ok := d.sessions[sessionID]
	if !ok {
		return PaceSession{}, false
	}
	return session.record, true
}

// Attempts reports the remaining password attempts of the document.
func (d *PaceDocumentChannel) Attempts() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.attempts
}

// Blocked reports whether the document is blocked after exhausted attempts.
func (d *PaceDocumentChannel) Blocked() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.blocked
}

// Terminate closes one session and removes its keys. Repeated terminates are
// accepted.
func (d *PaceDocumentChannel) Terminate(sessionID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	session, ok := d.sessions[sessionID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	d.terminateLocked(session)
	return nil
}

// Stats reports attempt, session and message counters.
func (d *PaceDocumentChannel) Stats() PaceStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// Snapshot exports the attempt counter, blocking state and live sessions.
func (d *PaceDocumentChannel) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	data := snapshotData{
		Version:     1,
		Attempts:    d.attempts,
		Blocked:     d.blocked,
		AppSelected: d.appSelected,
		SelectedApp: d.selectedApp,
		NextSession: d.nextSession,
		Stats:       d.stats,
		Sessions:    make([]snapshotRecord, 0, len(d.sessions)),
	}
	for _, session := range d.sessions {
		if session.record.State == PaceTerminated {
			continue
		}
		data.Sessions = append(data.Sessions, snapshotRecord{
			ID:                session.record.ID,
			State:             session.record.State,
			Mapping:           session.record.Mapping,
			PasswordReference: session.record.PasswordReference,
			DocumentPublic:    session.record.DocumentPublic,
			ReaderPublic:      session.record.ReaderPublic,
			SendCounter:       session.record.SendCounter,
			KeyGeneration:     session.record.KeyGeneration,
			CreatedAt:         session.record.CreatedAt,
			SendSequence:      session.sendSeq,
			ReceiveSequence:   session.recvSeq,
			APDUUsed:          session.apduUsed,
			EncKey:            append([]byte(nil), session.encKey...),
			MacKey:            append([]byte(nil), session.macKey...),
		})
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	envelope, err := sealSnapshot(d.password.Value, payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return envelope, nil
}

// Restore replaces the document state from a snapshot.
func (d *PaceDocumentChannel) Restore(data []byte) error {
	payload, err := openSnapshot(d.password.Value, data)
	if err != nil {
		return err
	}
	var snapshot snapshotData
	if err := json.Unmarshal(payload, &snapshot); err != nil || snapshot.Version != 1 {
		return fmt.Errorf("%w: unsupported snapshot payload", ErrBadSnapshot)
	}
	if snapshot.Attempts < 0 || snapshot.Stats.Failures < 0 || len(snapshot.Sessions) > d.cfg.MaxAPDUs+1024 {
		return fmt.Errorf("%w: invalid counters", ErrBadSnapshot)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.attempts = snapshot.Attempts
	d.blocked = snapshot.Blocked
	d.appSelected = snapshot.AppSelected
	d.selectedApp = snapshot.SelectedApp
	d.nextSession = snapshot.NextSession
	d.stats = snapshot.Stats
	d.sessions = make(map[string]*sessionState, len(snapshot.Sessions))
	for _, record := range snapshot.Sessions {
		if record.ID == "" || record.State < PaceIdle || record.State > PaceTerminated {
			return fmt.Errorf("%w: invalid session record", ErrBadSnapshot)
		}
		session := &sessionState{
			record: PaceSession{
				ID:                record.ID,
				State:             record.State,
				Mapping:           record.Mapping,
				PasswordReference: record.PasswordReference,
				DocumentPublic:    record.DocumentPublic,
				ReaderPublic:      record.ReaderPublic,
				SendCounter:       record.SendCounter,
				KeyGeneration:     record.KeyGeneration,
				CreatedAt:         record.CreatedAt,
			},
			sendSeq:  record.SendSequence,
			recvSeq:  record.ReceiveSequence,
			apduUsed: record.APDUUsed,
			encKey:   append([]byte(nil), record.EncKey...),
			macKey:   append([]byte(nil), record.MacKey...),
		}
		d.sessions[record.ID] = session
	}
	return nil
}

func (d *PaceDocumentChannel) liveSessionLocked(sessionID string) (*sessionState, error) {
	session, ok := d.sessions[sessionID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if session.record.State == PaceTerminated {
		return nil, fmt.Errorf("%w: %s", ErrSessionTerminated, sessionID)
	}
	return session, nil
}

func (d *PaceDocumentChannel) mappedSessionLocked(sessionID string) (*sessionState, error) {
	session, err := d.liveSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	if session.record.State != PaceMapped && session.record.State != PaceSecureMessaging {
		return nil, fmt.Errorf("%w: PACE mapping is not complete", ErrStateViolation)
	}
	return session, nil
}

func (d *PaceDocumentChannel) secureSessionLocked(sessionID string) (*sessionState, error) {
	session, err := d.liveSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	if session.record.State != PaceSecureMessaging {
		return nil, fmt.Errorf("%w: secure messaging is not established", ErrStateViolation)
	}
	if len(session.encKey) != sha256.Size || len(session.macKey) != sha256.Size {
		d.terminateLocked(session)
		return nil, fmt.Errorf("%w: session keys are missing", ErrSessionTerminated)
	}
	return session, nil
}

func (d *PaceDocumentChannel) expiredLocked(session *sessionState) bool {
	return d.now-session.record.CreatedAt > d.cfg.SessionLifetime
}

func (d *PaceDocumentChannel) consumeAPDULocked(session *sessionState) error {
	if session.apduUsed >= d.cfg.MaxAPDUs {
		d.terminateLocked(session)
		return fmt.Errorf("%w: session %s used %d of %d", ErrAPDUBudget, session.record.ID, session.apduUsed, d.cfg.MaxAPDUs)
	}
	session.apduUsed++
	d.stats.APDUs++
	return nil
}

func (d *PaceDocumentChannel) terminateLocked(session *sessionState) {
	if session.record.State == PaceTerminated {
		return
	}
	session.record.State = PaceTerminated
	session.encKey = nil
	session.macKey = nil
	d.stats.Terminated++
}

func mappingSupported(algorithms []string, mapping string) bool {
	for _, algorithm := range algorithms {
		if algorithm == mapping {
			return true
		}
	}
	return false
}

func randomHex(byteCount int) (string, error) {
	buffer := make([]byte, byteCount)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func sessionTranscript(session *sessionState) []byte {
	var transcript bytes.Buffer
	writeTranscriptField(&transcript, "domain", "pace-document-channel/v1")
	writeTranscriptField(&transcript, "session-id", session.record.ID)
	writeTranscriptField(&transcript, "mapping", session.record.Mapping)
	writeTranscriptField(&transcript, "password-reference", session.record.PasswordReference)
	writeTranscriptField(&transcript, "document-public", session.record.DocumentPublic)
	writeTranscriptField(&transcript, "reader-public", session.record.ReaderPublic)
	return transcript.Bytes()
}

func writeTranscriptField(buffer *bytes.Buffer, name, value string) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(name)))
	buffer.Write(length[:])
	buffer.WriteString(name)
	binary.BigEndian.PutUint32(length[:], uint32(len(value)))
	buffer.Write(length[:])
	buffer.WriteString(value)
}

func deriveKey(password, domain string, transcript []byte) []byte {
	hash := sha256.New()
	_, _ = hash.Write([]byte("pace-key-derivation/v1"))
	writeLengthPrefixed(hash, domain)
	writeLengthPrefixed(hash, password)
	writeLengthPrefixed(hash, string(transcript))
	return hash.Sum(nil)
}

func writeLengthPrefixed(writer interface{ Write([]byte) (int, error) }, value string) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(value)))
	_, _ = writer.Write(length[:])
	_, _ = writer.Write([]byte(value))
}

func authenticationToken(password string, session *sessionState, label string) []byte {
	transcript := sessionTranscript(session)
	key := deriveKey(password, "pace-authentication-token/v1", transcript)
	mac := hmac.New(sha256.New, key)
	writeLengthPrefixed(mac, label)
	_, _ = mac.Write(transcript)
	return mac.Sum(nil)
}

func sealFrameLocked(session *sessionState, payload []byte) ([]byte, error) {
	block, err := aes.NewCipher(session.encKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	header := make([]byte, frameHeaderSize)
	copy(header[0:frameMagicSize], frameMagic)
	header[frameMagicSize] = frameVersion
	binary.BigEndian.PutUint16(header[frameMagicSize+frameVersionSize+frameFlagsSize:], uint16(session.record.KeyGeneration))
	sequenceOffset := frameMagicSize + frameVersionSize + frameFlagsSize + frameKeyGenSize
	binary.BigEndian.PutUint64(header[sequenceOffset:], session.sendSeq)
	plainLengthOffset := sequenceOffset + frameSequenceSize
	binary.BigEndian.PutUint32(header[plainLengthOffset:], uint32(len(payload)))
	cipherLengthOffset := plainLengthOffset + framePlainLenSize
	cipherLength := len(payload) + gcm.Overhead()
	binary.BigEndian.PutUint32(header[cipherLengthOffset:], uint32(cipherLength))
	nonceOffset := cipherLengthOffset + frameCipherLenSize
	copy(header[nonceOffset:nonceOffset+frameNonceSize], nonce)

	ciphertext := gcm.Seal(nil, nonce, payload, header)
	frame := make([]byte, 0, frameHeaderSize+len(ciphertext)+frameMACSize)
	frame = append(frame, header...)
	frame = append(frame, ciphertext...)

	mac := hmac.New(sha256.New, session.macKey)
	_, _ = mac.Write(frame)
	frame = mac.Sum(frame)
	return frame, nil
}

func openFrameLocked(maxChainBytes int, session *sessionState, sealed []byte) ([]byte, error) {
	if len(sealed) < frameHeaderSize+frameMACSize {
		return nil, fmt.Errorf("%w: frame is too short", ErrIntegrity)
	}
	macOffset := len(sealed) - frameMACSize
	providedMAC := sealed[macOffset:]
	protectedFrame := sealed[:macOffset]

	mac := hmac.New(sha256.New, session.macKey)
	_, _ = mac.Write(protectedFrame)
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(expectedMAC, providedMAC) {
		return nil, fmt.Errorf("%w: outer MAC mismatch", ErrIntegrity)
	}
	if !bytes.Equal(sealed[:frameMagicSize], []byte(frameMagic)) || sealed[frameMagicSize] != frameVersion {
		return nil, fmt.Errorf("%w: bad frame magic or version", ErrIntegrity)
	}

	keyGeneration := int(binary.BigEndian.Uint16(sealed[frameMagicSize+frameVersionSize+frameFlagsSize:]))
	sequenceOffset := frameMagicSize + frameVersionSize + frameFlagsSize + frameKeyGenSize
	sequence := binary.BigEndian.Uint64(sealed[sequenceOffset:])
	plainLengthOffset := sequenceOffset + frameSequenceSize
	plainLength := int(binary.BigEndian.Uint32(sealed[plainLengthOffset:]))
	cipherLengthOffset := plainLengthOffset + framePlainLenSize
	cipherLength := int(binary.BigEndian.Uint32(sealed[cipherLengthOffset:]))
	nonceOffset := cipherLengthOffset + frameCipherLenSize

	if keyGeneration != session.record.KeyGeneration {
		return nil, fmt.Errorf("%w: key generation mismatch", ErrIntegrity)
	}
	if sequence != session.recvSeq {
		return nil, fmt.Errorf("%w: expected %d, got %d", ErrCounterMismatch, session.recvSeq, sequence)
	}
	if cipherLength != macOffset-frameHeaderSize || cipherLength < aesGCMTagSize {
		return nil, fmt.Errorf("%w: invalid ciphertext length", ErrIntegrity)
	}
	if plainLength > maxChainBytes || cipherLength != plainLength+aesGCMTagSize {
		return nil, fmt.Errorf("%w: payload length %d exceeds chain limit %d", ErrChainTooLong, plainLength, maxChainBytes)
	}
	if nonceOffset+frameNonceSize > frameHeaderSize {
		return nil, fmt.Errorf("%w: invalid nonce offset", ErrIntegrity)
	}

	block, err := aes.NewCipher(session.encKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := sealed[nonceOffset : nonceOffset+frameNonceSize]
	ciphertext := sealed[frameHeaderSize:macOffset]
	payload, err := gcm.Open(nil, nonce, ciphertext, sealed[:frameHeaderSize])
	if err != nil {
		return nil, fmt.Errorf("%w: AES-GCM decryption failed: %v", ErrIntegrity, err)
	}
	if len(payload) != plainLength {
		return nil, fmt.Errorf("%w: plaintext length mismatch", ErrIntegrity)
	}
	return payload, nil
}

func sealSnapshot(password string, payload []byte) ([]byte, error) {
	key := deriveKey(password, "pace-snapshot-envelope/v1", nil)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealedPayload := gcm.Seal(nil, nonce, payload, []byte(snapshotMagic))
	envelope := make([]byte, 0, snapshotEnvelopeSize+len(sealedPayload))
	envelope = append(envelope, []byte(snapshotMagic)...)
	envelope = append(envelope, snapshotVersion)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(sealedPayload)))
	envelope = append(envelope, length[:]...)
	envelope = append(envelope, nonce...)
	envelope = append(envelope, sealedPayload...)
	return envelope, nil
}

const snapshotVersion byte = 1

func openSnapshot(password string, envelope []byte) ([]byte, error) {
	if len(envelope) < snapshotEnvelopeSize {
		return nil, fmt.Errorf("%w: envelope is too short", ErrBadSnapshot)
	}
	if !bytes.Equal(envelope[:len(snapshotMagic)], []byte(snapshotMagic)) {
		return nil, fmt.Errorf("%w: bad magic", ErrBadSnapshot)
	}
	if envelope[len(snapshotMagic)] != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported envelope version", ErrBadSnapshot)
	}
	lengthOffset := len(snapshotMagic) + 1
	payloadLength := int(binary.BigEndian.Uint32(envelope[lengthOffset : lengthOffset+4]))
	nonceOffset := lengthOffset + 4
	nonceEnd := nonceOffset + snapshotNonceSize
	if nonceEnd > len(envelope) || payloadLength != len(envelope)-nonceEnd {
		return nil, fmt.Errorf("%w: invalid envelope length", ErrBadSnapshot)
	}
	nonce := envelope[nonceOffset:nonceEnd]
	sealedPayload := envelope[nonceEnd:]
	key := deriveKey(password, "pace-snapshot-envelope/v1", nil)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	payload, err := gcm.Open(nil, nonce, sealedPayload, []byte(snapshotMagic))
	if err != nil {
		return nil, fmt.Errorf("%w: envelope authentication failed", ErrBadSnapshot)
	}
	return payload, nil
}
