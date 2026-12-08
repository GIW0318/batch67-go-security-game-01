package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Errors reported while running secure authentication sessions against the
// station user state and key sequence tables.
var (
	ErrInvalidUser       = errors.New("invalid user identifier or key")
	ErrUserExists        = errors.New("user already registered")
	ErrUserNotFound      = errors.New("user not registered")
	ErrUserDisabled      = errors.New("user disabled")
	ErrUserFrozen        = errors.New("user frozen after authentication failures")
	ErrSessionNotFound   = errors.New("session not found")
	ErrSessionStale      = errors.New("session key generation is stale")
	ErrNotAuthenticated  = errors.New("session not authenticated")
	ErrNotAuthorized     = errors.New("user is not an authenticated administrator")
	ErrChallengeMismatch = errors.New("challenge is not the pending challenge of the session")
	ErrChallengeUnknown  = errors.New("challenge was never issued by the station")
	ErrChallengeExpired  = errors.New("challenge expired")
	ErrChallengeReused   = errors.New("challenge already consumed")
	ErrChallengeBudget   = errors.New("pending challenge budget exhausted")
	ErrFunctionMismatch  = errors.New("function code does not match the challenge")
	ErrAuthFailed        = errors.New("authentication tag invalid")
	ErrGrantNotFound     = errors.New("grant not found for session")
	ErrGrantUsed         = errors.New("grant already consumed")
	ErrGrantExpired      = errors.New("grant expired")
	ErrGrantStale        = errors.New("grant bound to stale key sequence or generation")
	ErrKeySeqExhausted   = errors.New("key sequence window exhausted")
	ErrInvalidKey        = errors.New("invalid session key")
	ErrStateViolation    = errors.New("state transition not allowed")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Dnp3Config carries the challenge lifetime, the pending challenge bound, the
// failure freeze threshold, the key sequence window and the grant lifetime.
type Dnp3Config struct {
	ChallengeTTL         int64
	MaxPendingChallenges int
	MaxFailures          int
	KeySeqWindow         int
	GrantTTL             int64
}

// Dnp3User is the station side user record: enabled flag, administrator flag,
// current key, key sequence, generation and failure bookkeeping.
type Dnp3User struct {
	ID         string
	Admin      bool
	Enabled    bool
	Key        string
	KeySeq     int
	Generation int64
	Failures   int
	Frozen     bool
}

// Dnp3Session is one secure authentication session bound to a user and to the
// key sequence and generation observed when it was opened.
type Dnp3Session struct {
	ID         string
	User       string
	Key        string
	KeySeq     int
	Generation int64
	Pending    string
	State      string
}

// Dnp3Challenge is one challenge value issued by the station.
type Dnp3Challenge struct {
	Value        string
	Session      string
	FunctionCode uint8
	ExpiresAt    int64
	Used         bool
}

// Dnp3Grant authorises one critical operation after a successful
// authentication.
type Dnp3Grant struct {
	ID           string
	Session      string
	User         string
	FunctionCode uint8
	KeySeq       int
	Generation   int64
	ExpiresAt    int64
	Used         bool
}

// Dnp3Stats reports user, session, challenge and grant counters.
type Dnp3Stats struct {
	Users      int
	Sessions   int
	Challenges int
	Grants     int
	AuthOK     int
	AuthFail   int
	Frozen     int
	Executed   int
}

// challengeRecord keeps the public challenge together with the key sequence
// and generation it was issued under. A challenge from an older key
// generation must never authorise work under a newer generation.
type challengeRecord struct {
	ch         Dnp3Challenge
	keySeq     int
	generation int64
}

// Dnp3SecureAuth hosts secure authentication sessions for a station: it issues
// challenges, verifies authentication tags, tracks failures per user and guards
// critical operations with single use grants.
type Dnp3SecureAuth struct {
	cfg Dnp3Config
	now int64
	mu  sync.Mutex

	users             map[string]*Dnp3User
	sessions          map[string]*Dnp3Session
	challenges        map[string]*challengeRecord
	sessionChallenges map[string][]string
	grants            map[string]*Dnp3Grant

	authOK   int
	authFail int
	executed int

	idPrefix     string
	sessionSeq   uint64
	challengeSeq uint64
	grantSeq     uint64
}

// NewDnp3SecureAuth builds an empty station with the given limits.
func NewDnp3SecureAuth(cfg Dnp3Config) *Dnp3SecureAuth {
	return &Dnp3SecureAuth{
		cfg:               cfg,
		users:             make(map[string]*Dnp3User),
		sessions:          make(map[string]*Dnp3Session),
		challenges:        make(map[string]*challengeRecord),
		sessionChallenges: make(map[string][]string),
		grants:            make(map[string]*Dnp3Grant),
		idPrefix:          randomPrefix(),
	}
}

var fallbackIDSeq atomic.Uint64

func randomPrefix() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return "fallback-" + strconv.FormatUint(uint64(time.Now().UnixNano()), 36) +
		"-" + strconv.FormatUint(fallbackIDSeq.Add(1), 36)
}

func (s *Dnp3SecureAuth) ensureInitLocked() {
	if s.users == nil {
		s.users = make(map[string]*Dnp3User)
	}
	if s.sessions == nil {
		s.sessions = make(map[string]*Dnp3Session)
	}
	if s.challenges == nil {
		s.challenges = make(map[string]*challengeRecord)
	}
	if s.sessionChallenges == nil {
		s.sessionChallenges = make(map[string][]string)
	}
	if s.grants == nil {
		s.grants = make(map[string]*Dnp3Grant)
	}
	if s.idPrefix == "" {
		s.idPrefix = randomPrefix()
	}
}

// Config returns the limits the station was built with.
func (s *Dnp3SecureAuth) Config() Dnp3Config {
	return s.cfg
}

// SetNow moves the logical clock used for challenge and grant expiry.
func (s *Dnp3SecureAuth) SetNow(now int64) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// RegisterUser adds one user with the shared session key and the administrator
// flag.
func (s *Dnp3SecureAuth) RegisterUser(userID string, admin bool, key string) error {
	if userID == "" || key == "" {
		return ErrInvalidUser
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	if _, ok := s.users[userID]; ok {
		return ErrUserExists
	}
	s.users[userID] = &Dnp3User{
		ID:         userID,
		Admin:      admin,
		Enabled:    true,
		Key:        key,
		KeySeq:     1,
		Generation: 1,
	}
	return nil
}

// OpenSession opens a session for an enabled and unfrozen user and snapshots
// the current key sequence and generation.
func (s *Dnp3SecureAuth) OpenSession(userID string) (Dnp3Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	user, ok := s.users[userID]
	if !ok {
		return Dnp3Session{}, ErrUserNotFound
	}
	if !user.Enabled {
		return Dnp3Session{}, ErrUserDisabled
	}
	if user.Frozen {
		return Dnp3Session{}, ErrUserFrozen
	}
	s.sessionSeq++
	id := s.idPrefix + "-session-" + strconv.FormatUint(s.sessionSeq, 10)
	session := &Dnp3Session{
		ID:         id,
		User:       user.ID,
		Key:        user.Key,
		KeySeq:     user.KeySeq,
		Generation: user.Generation,
		State:      "open",
	}
	s.sessions[id] = session
	return *session, nil
}

// IssueChallenge hands out a fresh challenge for the session and function code.
func (s *Dnp3SecureAuth) IssueChallenge(sessionID string, functionCode uint8) (Dnp3Challenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	session, ok := s.sessions[sessionID]
	if !ok {
		return Dnp3Challenge{}, ErrSessionNotFound
	}
	user, ok := s.users[session.User]
	if !ok {
		return Dnp3Challenge{}, ErrInvalidUser
	}
	if !user.Enabled {
		return Dnp3Challenge{}, ErrUserDisabled
	}
	if err := sessionBoundToUser(session, user); err != nil {
		return Dnp3Challenge{}, err
	}
	if s.cfg.MaxPendingChallenges <= 0 {
		return Dnp3Challenge{}, ErrChallengeBudget
	}
	if s.activeChallengesLocked(session) >= s.cfg.MaxPendingChallenges {
		return Dnp3Challenge{}, ErrChallengeBudget
	}
	s.challengeSeq++
	value := s.idPrefix + "-challenge-" + strconv.FormatUint(s.challengeSeq, 10)
	challenge := &challengeRecord{
		ch: Dnp3Challenge{
			Value:        value,
			Session:      session.ID,
			FunctionCode: functionCode,
			ExpiresAt:    s.now + s.cfg.ChallengeTTL,
		},
		keySeq:     session.KeySeq,
		generation: session.Generation,
	}
	s.challenges[value] = challenge
	s.sessionChallenges[sessionID] = append(s.sessionChallenges[sessionID], value)
	session.Pending = value
	return challenge.ch, nil
}

func sessionBoundToUser(session *Dnp3Session, user *Dnp3User) error {
	if session.Generation != user.Generation || session.KeySeq != user.KeySeq || session.Key != user.Key {
		return ErrSessionStale
	}
	return nil
}

// activeChallengesLocked counts challenges that are still usable. Consumed
// and expired challenges do not consume the pending budget, so ordinary
// challenge/authenticate pipelines never starve merely because history is
// retained for replay detection.
func (s *Dnp3SecureAuth) activeChallengesLocked(session *Dnp3Session) int {
	values := s.sessionChallenges[session.ID]
	kept := values[:0]
	active := 0
	for _, value := range values {
		record, ok := s.challenges[value]
		if !ok || record.ch.Used || s.now >= record.ch.ExpiresAt ||
			record.keySeq != session.KeySeq || record.generation != session.Generation {
			continue
		}
		kept = append(kept, value)
		active++
	}
	s.sessionChallenges[session.ID] = kept
	return active
}

// ComputeTag derives the authentication tag a master must send for one
// challenge and function code.
func (s *Dnp3SecureAuth) ComputeTag(sessionID, challenge string, functionCode uint8) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	session, ok := s.sessions[sessionID]
	if !ok {
		return "", ErrSessionNotFound
	}
	if challenge == "" {
		return "", ErrChallengeUnknown
	}
	return authenticationTag(session, challenge, functionCode), nil
}

func authenticationTag(session *Dnp3Session, challenge string, functionCode uint8) string {
	mac := hmac.New(sha256.New, []byte(session.Key))
	mac.Write([]byte(session.ID))
	mac.Write([]byte{0})
	mac.Write([]byte(challenge))
	mac.Write([]byte{0})
	mac.Write([]byte{functionCode})
	var sequence [8]byte
	binary.BigEndian.PutUint64(sequence[:], uint64(session.KeySeq))
	mac.Write(sequence[:])
	binary.BigEndian.PutUint64(sequence[:], uint64(session.Generation))
	mac.Write(sequence[:])
	return hex.EncodeToString(mac.Sum(nil))
}

// Authenticate verifies the tag of the pending challenge and returns a single
// use grant for the critical operation.
func (s *Dnp3SecureAuth) Authenticate(sessionID, challenge string, functionCode uint8, tag string) (Dnp3Grant, error) {
	return s.authenticate(sessionID, challenge, functionCode, tag, false)
}

// AuthenticateAggressive verifies a challenge the station issued earlier but
// did not necessarily designate as the pending challenge.
func (s *Dnp3SecureAuth) AuthenticateAggressive(sessionID, challenge string, functionCode uint8, tag string) (Dnp3Grant, error) {
	return s.authenticate(sessionID, challenge, functionCode, tag, true)
}

func (s *Dnp3SecureAuth) authenticate(sessionID, challenge string, functionCode uint8, tag string, aggressive bool) (Dnp3Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	session, ok := s.sessions[sessionID]
	if !ok {
		return Dnp3Grant{}, ErrSessionNotFound
	}
	user, ok := s.users[session.User]
	if !ok {
		return Dnp3Grant{}, ErrInvalidUser
	}
	if !user.Enabled {
		return Dnp3Grant{}, ErrUserDisabled
	}
	if user.Frozen {
		return Dnp3Grant{}, ErrUserFrozen
	}
	if err := sessionBoundToUser(session, user); err != nil {
		return Dnp3Grant{}, err
	}
	record, ok := s.challenges[challenge]
	if !ok {
		return Dnp3Grant{}, ErrChallengeUnknown
	}
	if record.ch.Session != sessionID {
		return Dnp3Grant{}, ErrChallengeMismatch
	}
	if record.ch.Used {
		return Dnp3Grant{}, ErrChallengeReused
	}
	if s.now >= record.ch.ExpiresAt {
		return Dnp3Grant{}, ErrChallengeExpired
	}
	if record.ch.FunctionCode != functionCode {
		return Dnp3Grant{}, ErrFunctionMismatch
	}
	if record.keySeq != session.KeySeq || record.generation != session.Generation {
		return Dnp3Grant{}, ErrSessionStale
	}
	if !aggressive && session.Pending != challenge {
		return Dnp3Grant{}, ErrChallengeMismatch
	}

	expected := authenticationTag(session, challenge, functionCode)
	if !hmac.Equal([]byte(expected), []byte(tag)) {
		s.authFail++
		user.Failures++
		s.consumeChallengeLocked(session, &record.ch)
		if s.cfg.MaxFailures <= 0 || user.Failures >= s.cfg.MaxFailures {
			user.Frozen = true
			return Dnp3Grant{}, ErrUserFrozen
		}
		return Dnp3Grant{}, ErrAuthFailed
	}

	s.consumeChallengeLocked(session, &record.ch)
	session.State = "authenticated"
	s.authOK++
	s.grantSeq++
	grantID := s.idPrefix + "-grant-" + strconv.FormatUint(s.grantSeq, 10)
	grant := &Dnp3Grant{
		ID:           grantID,
		Session:      session.ID,
		User:         session.User,
		FunctionCode: functionCode,
		KeySeq:       session.KeySeq,
		Generation:   session.Generation,
		ExpiresAt:    s.now + s.cfg.GrantTTL,
	}
	s.grants[grantID] = grant
	return *grant, nil
}

func (s *Dnp3SecureAuth) consumeChallengeLocked(session *Dnp3Session, challenge *Dnp3Challenge) {
	challenge.Used = true
	if session.Pending == challenge.Value {
		session.Pending = ""
	}
}

// ChangeUserState enables or disables a user; only an authenticated
// administrator may call it and the change advances the user generation.
func (s *Dnp3SecureAuth) ChangeUserState(adminSessionID, targetUserID string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	adminSession, ok := s.sessions[adminSessionID]
	if !ok {
		return ErrSessionNotFound
	}
	admin, ok := s.users[adminSession.User]
	if !ok {
		return ErrInvalidUser
	}
	if !admin.Enabled {
		return ErrUserDisabled
	}
	if admin.Frozen {
		return ErrUserFrozen
	}
	if err := sessionBoundToUser(adminSession, admin); err != nil {
		return err
	}
	if adminSession.State != "authenticated" {
		return ErrNotAuthenticated
	}
	if !admin.Admin {
		return ErrNotAuthorized
	}
	target, ok := s.users[targetUserID]
	if !ok {
		return ErrUserNotFound
	}
	target.Enabled = enabled
	target.Generation++
	return nil
}

// RotateKey installs a new key for the session user and advances the key
// sequence within the configured window.
func (s *Dnp3SecureAuth) RotateKey(sessionID, newKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	session, ok := s.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	user, ok := s.users[session.User]
	if !ok {
		return ErrInvalidUser
	}
	if !user.Enabled {
		return ErrUserDisabled
	}
	if user.Frozen {
		return ErrUserFrozen
	}
	if err := sessionBoundToUser(session, user); err != nil {
		return err
	}
	if session.State != "authenticated" {
		return ErrNotAuthenticated
	}
	if newKey == "" {
		return ErrInvalidKey
	}
	if s.cfg.KeySeqWindow <= 0 || user.KeySeq >= s.cfg.KeySeqWindow {
		return ErrKeySeqExhausted
	}
	user.Key = newKey
	user.KeySeq++
	session.Key = newKey
	session.KeySeq = user.KeySeq
	return nil
}

// Execute performs one critical operation guarded by the grant.
func (s *Dnp3SecureAuth) Execute(sessionID, grantID string, functionCode uint8) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	session, ok := s.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	grant, ok := s.grants[grantID]
	if !ok || grant.Session != sessionID || grant.User != session.User {
		return ErrGrantNotFound
	}
	user, ok := s.users[session.User]
	if !ok {
		return ErrInvalidUser
	}
	if !user.Enabled {
		return ErrUserDisabled
	}
	if user.Frozen {
		return ErrUserFrozen
	}
	if err := sessionBoundToUser(session, user); err != nil {
		return ErrGrantStale
	}
	if session.State != "authenticated" {
		return ErrNotAuthenticated
	}
	if grant.Used {
		return ErrGrantUsed
	}
	if grant.FunctionCode != functionCode {
		return ErrFunctionMismatch
	}
	if s.now >= grant.ExpiresAt {
		return ErrGrantExpired
	}
	if grant.KeySeq != user.KeySeq || grant.Generation != user.Generation {
		return ErrGrantStale
	}
	grant.Used = true
	s.executed++
	return nil
}

// State returns the session state, or an empty string when the session is not
// tracked.
func (s *Dnp3SecureAuth) State(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		return ""
	}
	return session.State
}

// Session returns a copy of one session record.
func (s *Dnp3SecureAuth) Session(sessionID string) (Dnp3Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		return Dnp3Session{}, false
	}
	return *session, true
}

// User returns a copy of one user record.
func (s *Dnp3SecureAuth) User(userID string) (Dnp3User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.users[userID]
	if !ok {
		return Dnp3User{}, false
	}
	return *user, true
}

// UnfreezeUser clears the frozen flag and failure counter by local maintenance.
func (s *Dnp3SecureAuth) UnfreezeUser(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureInitLocked()
	user, ok := s.users[userID]
	if !ok {
		return ErrUserNotFound
	}
	user.Frozen = false
	user.Failures = 0
	return nil
}

// Stats returns user, session, challenge and grant counters.
func (s *Dnp3SecureAuth) Stats() Dnp3Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	frozen := 0
	for _, user := range s.users {
		if user.Frozen {
			frozen++
		}
	}
	return Dnp3Stats{
		Users:      len(s.users),
		Sessions:   len(s.sessions),
		Challenges: len(s.challenges),
		Grants:     len(s.grants),
		AuthOK:     s.authOK,
		AuthFail:   s.authFail,
		Frozen:     frozen,
		Executed:   s.executed,
	}
}

type dnp3SnapshotChallenge struct {
	Value        string
	Session      string
	FunctionCode uint8
	ExpiresAt    int64
	Used         bool
	KeySeq       int
	Generation   int64
}

type dnp3Snapshot struct {
	Version    int                     `json:"version"`
	Now        int64                   `json:"now"`
	Users      []Dnp3User              `json:"users"`
	Sessions   []Dnp3Session           `json:"sessions"`
	Challenges []dnp3SnapshotChallenge `json:"challenges"`
	Grants     []Dnp3Grant             `json:"grants"`
	AuthOK     int                     `json:"auth_ok"`
	AuthFail   int                     `json:"auth_fail"`
	Executed   int                     `json:"executed"`
}

// Snapshot serialises users, sessions, challenges, grants and the logical
// clock.
func (s *Dnp3SecureAuth) Snapshot() ([]byte, error) {
	s.mu.Lock()
	s.ensureInitLocked()
	snapshot := dnp3Snapshot{
		Version:    1,
		Now:        s.now,
		Users:      make([]Dnp3User, 0, len(s.users)),
		Sessions:   make([]Dnp3Session, 0, len(s.sessions)),
		Challenges: make([]dnp3SnapshotChallenge, 0, len(s.challenges)),
		Grants:     make([]Dnp3Grant, 0, len(s.grants)),
		AuthOK:     s.authOK,
		AuthFail:   s.authFail,
		Executed:   s.executed,
	}
	for _, user := range s.users {
		snapshot.Users = append(snapshot.Users, *user)
	}
	for _, session := range s.sessions {
		snapshot.Sessions = append(snapshot.Sessions, *session)
	}
	for _, record := range s.challenges {
		snapshot.Challenges = append(snapshot.Challenges, dnp3SnapshotChallenge{
			Value:        record.ch.Value,
			Session:      record.ch.Session,
			FunctionCode: record.ch.FunctionCode,
			ExpiresAt:    record.ch.ExpiresAt,
			Used:         record.ch.Used,
			KeySeq:       record.keySeq,
			Generation:   record.generation,
		})
	}
	for _, grant := range s.grants {
		snapshot.Grants = append(snapshot.Grants, *grant)
	}
	s.mu.Unlock()

	sort.Slice(snapshot.Users, func(i, j int) bool { return snapshot.Users[i].ID < snapshot.Users[j].ID })
	sort.Slice(snapshot.Sessions, func(i, j int) bool { return snapshot.Sessions[i].ID < snapshot.Sessions[j].ID })
	sort.Slice(snapshot.Challenges, func(i, j int) bool { return snapshot.Challenges[i].Value < snapshot.Challenges[j].Value })
	sort.Slice(snapshot.Grants, func(i, j int) bool { return snapshot.Grants[i].ID < snapshot.Grants[j].ID })
	return json.Marshal(snapshot)
}

// Restore replaces the state from a snapshot and rejects unrecognised loads.
func (s *Dnp3SecureAuth) Restore(data []byte) error {
	var snapshot dnp3Snapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != 1 || snapshot.AuthOK < 0 || snapshot.AuthFail < 0 || snapshot.Executed < 0 {
		return ErrBadSnapshot
	}

	users := make(map[string]*Dnp3User, len(snapshot.Users))
	for i := range snapshot.Users {
		user := snapshot.Users[i]
		if user.ID == "" || user.Key == "" || user.KeySeq < 0 || user.Generation < 0 || user.Failures < 0 {
			return ErrBadSnapshot
		}
		if _, exists := users[user.ID]; exists {
			return ErrBadSnapshot
		}
		userCopy := user
		users[user.ID] = &userCopy
	}
	sessions := make(map[string]*Dnp3Session, len(snapshot.Sessions))
	for i := range snapshot.Sessions {
		session := snapshot.Sessions[i]
		if session.ID == "" || session.Key == "" || session.KeySeq < 0 || session.Generation < 0 {
			return ErrBadSnapshot
		}
		if _, exists := sessions[session.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := users[session.User]; !exists {
			return ErrBadSnapshot
		}
		if session.State != "open" && session.State != "authenticated" {
			return ErrBadSnapshot
		}
		sessionCopy := session
		sessions[session.ID] = &sessionCopy
	}
	challenges := make(map[string]*challengeRecord, len(snapshot.Challenges))
	for i := range snapshot.Challenges {
		challenge := snapshot.Challenges[i]
		if challenge.Value == "" || challenge.KeySeq < 0 || challenge.Generation < 0 {
			return ErrBadSnapshot
		}
		if _, exists := challenges[challenge.Value]; exists {
			return ErrBadSnapshot
		}
		if _, exists := sessions[challenge.Session]; !exists {
			return ErrBadSnapshot
		}
		challenges[challenge.Value] = &challengeRecord{
			ch: Dnp3Challenge{
				Value:        challenge.Value,
				Session:      challenge.Session,
				FunctionCode: challenge.FunctionCode,
				ExpiresAt:    challenge.ExpiresAt,
				Used:         challenge.Used,
			},
			keySeq:     challenge.KeySeq,
			generation: challenge.Generation,
		}
	}
	grants := make(map[string]*Dnp3Grant, len(snapshot.Grants))
	for i := range snapshot.Grants {
		grant := snapshot.Grants[i]
		if grant.ID == "" || grant.KeySeq < 0 || grant.Generation < 0 {
			return ErrBadSnapshot
		}
		if _, exists := grants[grant.ID]; exists {
			return ErrBadSnapshot
		}
		session, exists := sessions[grant.Session]
		if !exists || session.User != grant.User || session.State != "authenticated" {
			return ErrBadSnapshot
		}
		grantCopy := grant
		grants[grant.ID] = &grantCopy
	}
	sessionChallenges := make(map[string][]string)
	for i := range snapshot.Challenges {
		challenge := snapshot.Challenges[i]
		sessionChallenges[challenge.Session] = append(sessionChallenges[challenge.Session], challenge.Value)
	}
	for _, session := range sessions {
		if session.Pending == "" {
			continue
		}
		record, exists := challenges[session.Pending]
		if !exists || record.ch.Session != session.ID || record.ch.Used {
			return ErrBadSnapshot
		}
	}

	s.mu.Lock()
	s.users = users
	s.sessions = sessions
	s.challenges = challenges
	s.sessionChallenges = sessionChallenges
	s.grants = grants
	s.authOK = snapshot.AuthOK
	s.authFail = snapshot.AuthFail
	s.executed = snapshot.Executed
	s.now = snapshot.Now
	s.idPrefix = randomPrefix()
	s.sessionSeq = 0
	s.challengeSeq = 0
	s.grantSeq = 0
	s.mu.Unlock()
	return nil
}
