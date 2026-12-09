package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-22"
)

var (
	parAudience = "https://as.example.test"
	parBase     = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
)

const parRedirect = "https://client.example.test/callback"

func parConfig() impl.ParConfig {
	return impl.ParConfig{
		Audience:              parAudience,
		MaxEntries:            8,
		MaxRequestObjectBytes: 4096,
		MaxScopes:             4,
	}
}

func newParGate(t *testing.T, cfg impl.ParConfig) *impl.ParRequestURIGate {
	t.Helper()
	gate := impl.NewParRequestURIGate(cfg, parBase)
	if gate == nil {
		t.Fatalf("NewParRequestURIGate returned nil")
	}
	return gate
}

func parObject(t *testing.T, clientID, audience, resource, redirect string, scopes []string, state string) []byte {
	t.Helper()
	raw, err := json.Marshal(impl.ParRequestObject{
		ClientID:    clientID,
		Audience:    audience,
		Resource:    resource,
		RedirectURI: redirect,
		Scopes:      scopes,
		State:       state,
	})
	if err != nil {
		t.Fatalf("marshal request object: %v", err)
	}
	return raw
}

func parPush(t *testing.T, clientID, audience, resource string, scopes []string, state string) impl.ParPushRequest {
	t.Helper()
	return impl.ParPushRequest{
		ClientID:      clientID,
		Audience:      audience,
		Resource:      resource,
		RequestObject: parObject(t, clientID, audience, resource, parRedirect, scopes, state),
	}
}

func parPushFor(t *testing.T, clientID, resource, state string) impl.ParPushRequest {
	t.Helper()
	return parPush(t, clientID, parAudience, resource, []string{"read"}, state)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func parConsumeReq(pushed impl.ParPushed, clientID string) impl.ParConsumeRequest {
	return impl.ParConsumeRequest{
		ClientID:     clientID,
		RequestURI:   pushed.RequestURI,
		ObjectDigest: pushed.ObjectDigest,
		Audience:     pushed.Audience,
		Resource:     pushed.Resource,
	}
}

func mustPush(t *testing.T, gate *impl.ParRequestURIGate, req impl.ParPushRequest) impl.ParPushed {
	t.Helper()
	pushed, err := gate.Push(req)
	if err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	return pushed
}

func mustConsume(t *testing.T, gate *impl.ParRequestURIGate, req impl.ParConsumeRequest) impl.ParConsumeResult {
	t.Helper()
	result, err := gate.Consume(req)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	return result
}

func requireErrorIs(t *testing.T, err, want error, label string) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: error = %v, want %v", label, err, want)
	}
}

func requireNoError(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", label, err)
	}
}

func tamperSnapshotChecksum(t *testing.T, data []byte) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	doc["checksum"] = strings.Repeat("0", 64)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode tampered snapshot: %v", err)
	}
	return out
}

func TestValidateConfigRejectsInvalidSettings(t *testing.T) {
	valid := parConfig()
	cases := []struct {
		name   string
		mutate func(*impl.ParConfig)
	}{
		{"empty audience", func(cfg *impl.ParConfig) { cfg.Audience = "" }},
		{"zero table limit", func(cfg *impl.ParConfig) { cfg.MaxEntries = 0 }},
		{"over hard table limit", func(cfg *impl.ParConfig) { cfg.MaxEntries = impl.ParMaxEntries + 1 }},
		{"zero object byte limit", func(cfg *impl.ParConfig) { cfg.MaxRequestObjectBytes = 0 }},
		{"zero scope limit", func(cfg *impl.ParConfig) { cfg.MaxScopes = 0 }},
	}
	for _, tc := range cases {
		cfg := valid
		tc.mutate(&cfg)
		requireErrorIs(t, impl.ValidateConfig(cfg), impl.ErrInvalidConfig, tc.name)
	}
	requireNoError(t, impl.ValidateConfig(valid), "valid configuration")
}

func TestConstructorStoresValidConfig(t *testing.T) {
	cfg := parConfig()
	requireNoError(t, impl.ValidateConfig(cfg), "valid configuration")
	gate := newParGate(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if gate.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 for a fresh gate", gate.Len())
	}
	if !gate.Clock().Equal(parBase) {
		t.Fatalf("Clock() = %v, want %v", gate.Clock(), parBase)
	}
}

func TestClockRejectsBackwardMove(t *testing.T) {
	gate := newParGate(t, parConfig())
	requireErrorIs(t, gate.SetClock(parBase.Add(-time.Nanosecond)), impl.ErrClockRollback, "backward SetClock")
	if !gate.Clock().Equal(parBase) {
		t.Fatalf("Clock() after rejected SetClock = %v, want %v", gate.Clock(), parBase)
	}
	requireErrorIs(t, gate.AdvanceClock(-time.Second), impl.ErrClockRollback, "negative AdvanceClock")
	if !gate.Clock().Equal(parBase) {
		t.Fatalf("Clock() after rejected AdvanceClock = %v, want %v", gate.Clock(), parBase)
	}
	requireNoError(t, gate.SetClock(parBase), "same instant SetClock")
	requireNoError(t, gate.AdvanceClock(2*time.Second), "forward AdvanceClock")
	if !gate.Clock().Equal(parBase.Add(2 * time.Second)) {
		t.Fatalf("Clock() after forward move = %v, want %v", gate.Clock(), parBase.Add(2*time.Second))
	}
	if gate.Generation() == 0 {
		t.Fatalf("Generation() = 0 after clock movement")
	}
}

func TestPushRejectsInvalidEnvelope(t *testing.T) {
	cfg := parConfig()
	cfg.MaxScopes = 2
	cfg.MaxRequestObjectBytes = 256
	gate := newParGate(t, cfg)
	goodObject := parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read", "write"}, "ok")
	cases := []struct {
		name string
		req  impl.ParPushRequest
		want error
	}{
		{
			"empty client",
			impl.ParPushRequest{ClientID: "", Audience: parAudience, Resource: "resource-a", RequestObject: goodObject},
			impl.ErrInvalidRequest,
		},
		{
			"empty request object",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a", RequestObject: nil},
			impl.ErrInvalidRequest,
		},
		{
			"invalid json",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a", RequestObject: []byte("{")},
			impl.ErrInvalidRequest,
		},
		{
			"missing redirect",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", "", []string{"read"}, "x")},
			impl.ErrInvalidRequest,
		},
		{
			"no scopes",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", parRedirect, nil, "x")},
			impl.ErrInvalidRequest,
		},
		{
			"duplicate scopes",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read", "read"}, "x")},
			impl.ErrInvalidRequest,
		},
		{
			"too many scopes",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read", "write", "admin"}, "x")},
			impl.ErrTooManyScopes,
		},
		{
			"oversized object",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read"}, strings.Repeat("x", 300))},
			impl.ErrObjectTooLarge,
		},
		{
			"envelope audience mismatch",
			impl.ParPushRequest{ClientID: "client-a", Audience: "https://other.example.test", Resource: "resource-a",
				RequestObject: parObject(t, "client-a", "https://other.example.test", "resource-a", parRedirect, []string{"read"}, "x")},
			impl.ErrAudienceMismatch,
		},
	}
	for _, tc := range cases {
		_, err := gate.Push(tc.req)
		requireErrorIs(t, err, tc.want, tc.name)
	}
	if gate.Len() != 0 {
		t.Fatalf("Len() = %d after rejected pushes, want 0", gate.Len())
	}
}

func TestPushBindsDigestAndClaims(t *testing.T) {
	gate := newParGate(t, parConfig())
	req := parPush(t, "client-a", parAudience, "resource-a", []string{"read", "write"}, "state-1")
	pushed := mustPush(t, gate, req)
	if pushed.RequestURI == "" {
		t.Fatalf("Push returned an empty request URI")
	}
	if !pushed.Created {
		t.Fatalf("Created = false for the first push")
	}
	if pushed.ExpiresIn != 60 {
		t.Fatalf("ExpiresIn = %d, want 60", pushed.ExpiresIn)
	}
	if !pushed.ExpiresAt.Equal(parBase.Add(impl.ParRequestURILifetime)) {
		t.Fatalf("ExpiresAt = %v, want %v", pushed.ExpiresAt, parBase.Add(impl.ParRequestURILifetime))
	}
	if pushed.ObjectDigest != sha256Hex(req.RequestObject) {
		t.Fatalf("ObjectDigest = %q, want the SHA-256 of the exact object bytes", pushed.ObjectDigest)
	}
	if pushed.Audience != parAudience || pushed.Resource != "resource-a" {
		t.Fatalf("pushed binding = %+v, want audience and resource from the request", pushed)
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok {
		t.Fatalf("Entry(%q) not found after push", pushed.RequestURI)
	}
	if entry.ClientID != "client-a" || entry.ObjectDigest != pushed.ObjectDigest {
		t.Fatalf("entry binding = %+v, want client and digest from the push", entry)
	}
	if entry.RedirectURI != parRedirect || len(entry.Scopes) != 2 || entry.Scopes[0] != "read" || entry.Scopes[1] != "write" {
		t.Fatalf("entry claims = %+v, want redirect and two scopes", entry)
	}
	if !entry.IssuedAt.Equal(parBase) || !entry.ExpiresAt.Equal(parBase.Add(impl.ParRequestURILifetime)) {
		t.Fatalf("entry times = %+v, want the fixed sixty second window", entry)
	}
	if entry.Consumed || !entry.ConsumedAt.IsZero() {
		t.Fatalf("entry starts consumed: %+v", entry)
	}
	if gate.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", gate.Len())
	}
	if gate.Generation() == 0 {
		t.Fatalf("Generation() = 0 after push")
	}
	stats := gate.Stats()
	if stats.Pushes != 1 || stats.EntriesCreated != 1 || stats.PushRejected != 0 {
		t.Fatalf("stats after push = %+v, want one accepted and created entry", stats)
	}
}

func TestPushRejectsObjectClaimMismatch(t *testing.T) {
	gate := newParGate(t, parConfig())
	cases := []struct {
		name string
		req  impl.ParPushRequest
		want error
	}{
		{
			"object client differs",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-b", parAudience, "resource-a", parRedirect, []string{"read"}, "x")},
			impl.ErrClaimMismatch,
		},
		{
			"object audience differs",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", "https://other.example.test", "resource-a", parRedirect, []string{"read"}, "x")},
			impl.ErrClaimMismatch,
		},
		{
			"object resource differs",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-b", parRedirect, []string{"read"}, "x")},
			impl.ErrClaimMismatch,
		},
		{
			"object redirect missing",
			impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a",
				RequestObject: parObject(t, "client-a", parAudience, "resource-a", "", []string{"read"}, "x")},
			impl.ErrInvalidRequest,
		},
	}
	for _, tc := range cases {
		_, err := gate.Push(tc.req)
		requireErrorIs(t, err, tc.want, tc.name)
	}
	if gate.Len() != 0 {
		t.Fatalf("Len() = %d after claim mismatch rejects, want 0", gate.Len())
	}
}

func TestPushIsIdempotentForRepeatedRequest(t *testing.T) {
	gate := newParGate(t, parConfig())
	req := parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-1")
	first := mustPush(t, gate, req)
	second := mustPush(t, gate, req)
	if !first.Created {
		t.Fatalf("first push Created = false")
	}
	if second.Created {
		t.Fatalf("second push Created = true, want an idempotent hit")
	}
	if second.RequestURI != first.RequestURI {
		t.Fatalf("request URI changed on repeat: %q then %q", first.RequestURI, second.RequestURI)
	}
	if !second.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("expiry moved on idempotent repeat: %v then %v", first.ExpiresAt, second.ExpiresAt)
	}
	if gate.Len() != 1 {
		t.Fatalf("Len() = %d after repeat, want 1", gate.Len())
	}
	stats := gate.Stats()
	if stats.Pushes != 2 || stats.IdempotentHits != 1 || stats.EntriesCreated != 1 {
		t.Fatalf("stats after repeated push = %+v, want two pushes and one creation", stats)
	}
}

func TestPushDifferentClientsGetDistinctRequestURIs(t *testing.T) {
	gate := newParGate(t, parConfig())
	reqA := parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-a")
	reqB := parPush(t, "client-b", parAudience, "resource-a", []string{"read"}, "state-a")
	pushedA := mustPush(t, gate, reqA)
	pushedB := mustPush(t, gate, reqB)
	if pushedA.RequestURI == pushedB.RequestURI {
		t.Fatalf("two clients received the same request URI %q", pushedA.RequestURI)
	}
	entryA, ok := gate.Entry(pushedA.RequestURI)
	if !ok || entryA.ClientID != "client-a" {
		t.Fatalf("entry A = %+v/%v, want client-a", entryA, ok)
	}
	entryB, ok := gate.Entry(pushedB.RequestURI)
	if !ok || entryB.ClientID != "client-b" {
		t.Fatalf("entry B = %+v/%v, want client-b", entryB, ok)
	}
	if gate.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", gate.Len())
	}
}

func TestPushTableLimitAt4096(t *testing.T) {
	cfg := parConfig()
	cfg.MaxEntries = impl.ParMaxEntries
	gate := newParGate(t, cfg)
	firstURI := ""
	for index := 0; index < impl.ParMaxEntries; index++ {
		req := parPushFor(t, "client-a", "resource-a", "state-"+strconv.Itoa(index))
		pushed := mustPush(t, gate, req)
		if index == 0 {
			firstURI = pushed.RequestURI
		}
	}
	if gate.Len() != impl.ParMaxEntries {
		t.Fatalf("Len() = %d, want %d", gate.Len(), impl.ParMaxEntries)
	}
	_, err := gate.Push(parPushFor(t, "client-a", "resource-a", "state-overflow"))
	requireErrorIs(t, err, impl.ErrTableFull, "push over the hard table limit")
	repeated := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-0"))
	if repeated.RequestURI != firstURI {
		t.Fatalf("idempotent repeat after full table returned %q, want %q", repeated.RequestURI, firstURI)
	}
	stats := gate.Stats()
	if stats.Pushes != impl.ParMaxEntries+1 || stats.EntriesCreated != impl.ParMaxEntries {
		t.Fatalf("stats = %+v, want %d created entries and one idempotent hit", stats, impl.ParMaxEntries)
	}
	if stats.TableFull != 1 || stats.IdempotentHits != 1 {
		t.Fatalf("stats = %+v, want one table-full reject and one idempotent hit", stats)
	}
}

func TestPurgeExpiredFreesTableCapacity(t *testing.T) {
	cfg := parConfig()
	cfg.MaxEntries = 3
	gate := newParGate(t, cfg)
	mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-b"))
	mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-c"))
	_, err := gate.Push(parPushFor(t, "client-a", "resource-a", "state-d"))
	requireErrorIs(t, err, impl.ErrTableFull, "push into a full table")
	requireNoError(t, gate.AdvanceClock(impl.ParRequestURILifetime), "advance to expiry")
	purged, err := gate.PurgeExpired()
	requireNoError(t, err, "PurgeExpired")
	if purged != 3 {
		t.Fatalf("PurgeExpired() = %d, want 3", purged)
	}
	if gate.Len() != 0 {
		t.Fatalf("Len() = %d after purge, want 0", gate.Len())
	}
	mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-e"))
	if gate.Len() != 1 {
		t.Fatalf("Len() = %d after refill, want 1", gate.Len())
	}
	stats := gate.Stats()
	if stats.Purged != 3 || stats.TableFull != 1 || stats.EntriesCreated != 4 {
		t.Fatalf("stats = %+v, want three purged, one table-full and four created", stats)
	}
}

func TestConsumeSucceedsExactlyOnce(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-1"))
	req := parConsumeReq(pushed, "client-a")
	result := mustConsume(t, gate, req)
	if result.Entry.RequestURI != pushed.RequestURI || result.Entry.ClientID != "client-a" {
		t.Fatalf("result entry = %+v, want the consumed request URI", result.Entry)
	}
	if !result.Entry.Consumed {
		t.Fatalf("result entry is not marked consumed")
	}
	if !result.Entry.ConsumedAt.Equal(parBase) {
		t.Fatalf("ConsumedAt = %v, want %v", result.Entry.ConsumedAt, parBase)
	}
	if result.Remaining != impl.ParRequestURILifetime {
		t.Fatalf("Remaining = %v, want %v at the issue instant", result.Remaining, impl.ParRequestURILifetime)
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || !entry.Consumed {
		t.Fatalf("stored entry = %+v/%v, want consumed", entry, ok)
	}
	_, err := gate.Consume(req)
	requireErrorIs(t, err, impl.ErrAlreadyConsumed, "replay of a consumed request URI")
	stats := gate.Stats()
	if stats.Consumes != 2 || stats.Consumed != 1 || stats.ConsumeRejected != 1 || stats.ReplayRejected != 1 {
		t.Fatalf("stats after one success and one replay = %+v", stats)
	}
}

func TestConsumeRejectsNonOwningClient(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-1"))
	_, err := gate.Consume(parConsumeReq(pushed, "client-b"))
	requireErrorIs(t, err, impl.ErrClientMismatch, "consume by a non-owning client")
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after client mismatch = %+v/%v, want unconsumed", entry, ok)
	}
	if stats := gate.Stats(); stats.ClientMismatch != 1 || stats.Consumed != 0 {
		t.Fatalf("stats after client mismatch = %+v", stats)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
	if stats := gate.Stats(); stats.Consumed != 1 || stats.ClientMismatch != 1 {
		t.Fatalf("stats after owner consume = %+v", stats)
	}
}

func TestConsumeRejectsTamperedDigest(t *testing.T) {
	gate := newParGate(t, parConfig())
	req := parPush(t, "client-a", parAudience, "resource-a", []string{"read", "write"}, "state-1")
	pushed := mustPush(t, gate, req)
	tampered := parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read", "write"}, "state-2")
	consume := parConsumeReq(pushed, "client-a")
	consume.ObjectDigest = sha256Hex(tampered)
	_, err := gate.Consume(consume)
	requireErrorIs(t, err, impl.ErrDigestMismatch, "consume with a digest of different object bytes")
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after digest mismatch = %+v/%v, want unconsumed", entry, ok)
	}
	if stats := gate.Stats(); stats.DigestMismatch != 1 || stats.Consumed != 0 {
		t.Fatalf("stats after digest mismatch = %+v", stats)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestConsumeRejectsAudienceMismatch(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-1"))
	const attempts = 1000
	for index := 0; index < attempts; index++ {
		req := parConsumeReq(pushed, "client-a")
		req.Audience = "https://evil.example.test"
		_, err := gate.Consume(req)
		requireErrorIs(t, err, impl.ErrAudienceMismatch, "audience mismatch attempt")
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after audience mismatches = %+v/%v, want unconsumed", entry, ok)
	}
	stats := gate.Stats()
	if stats.AudienceMismatch != attempts || stats.ConsumeRejected != attempts || stats.Consumed != 0 {
		t.Fatalf("stats after %d audience mismatches = %+v", attempts, stats)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestConsumeRejectsResourceMismatch(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPush(t, "client-a", parAudience, "resource-a", []string{"read"}, "state-1"))
	const attempts = 1000
	for index := 0; index < attempts; index++ {
		req := parConsumeReq(pushed, "client-a")
		req.Resource = "resource-b"
		_, err := gate.Consume(req)
		requireErrorIs(t, err, impl.ErrResourceMismatch, "resource mismatch attempt")
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after resource mismatches = %+v/%v, want unconsumed", entry, ok)
	}
	stats := gate.Stats()
	if stats.ResourceMismatch != attempts || stats.ConsumeRejected != attempts || stats.Consumed != 0 {
		t.Fatalf("stats after %d resource mismatches = %+v", attempts, stats)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestConsumeRejectsUnknownRequestURI(t *testing.T) {
	gate := newParGate(t, parConfig())
	digest := sha256Hex(parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read"}, "state-1"))
	req := impl.ParConsumeRequest{
		ClientID:     "client-a",
		RequestURI:   "par-unknown",
		ObjectDigest: digest,
		Audience:     parAudience,
		Resource:     "resource-a",
	}
	_, err := gate.Consume(req)
	requireErrorIs(t, err, impl.ErrUnknownRequestURI, "unknown request URI")
	req.RequestURI = ""
	_, err = gate.Consume(req)
	requireErrorIs(t, err, impl.ErrInvalidRequest, "empty request URI")
	stats := gate.Stats()
	if stats.Consumes != 2 || stats.ConsumeRejected != 2 || stats.UnknownRequestURI != 1 {
		t.Fatalf("stats after unknown URI attempts = %+v", stats)
	}
}

func TestConsumeExpiryBoundaryAtSixtySeconds(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushedA := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	pushedB := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-b"))
	pushedC := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-c"))
	requireNoError(t, gate.AdvanceClock(59*time.Second+999*time.Millisecond), "advance to just before expiry")
	resultA := mustConsume(t, gate, parConsumeReq(pushedA, "client-a"))
	if resultA.Remaining != time.Millisecond {
		t.Fatalf("Remaining just before expiry = %v, want 1ms", resultA.Remaining)
	}
	mustConsume(t, gate, parConsumeReq(pushedC, "client-a"))
	requireNoError(t, gate.AdvanceClock(time.Millisecond), "advance to the exact expiry instant")
	_, err := gate.Consume(parConsumeReq(pushedB, "client-a"))
	requireErrorIs(t, err, impl.ErrExpired, "consume at the exact expiry instant")
	pushedD := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-d"))
	pushedE := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-e"))
	requireNoError(t, gate.AdvanceClock(59*time.Second+999*time.Millisecond), "advance the second window")
	resultD := mustConsume(t, gate, parConsumeReq(pushedD, "client-a"))
	if resultD.Remaining != time.Millisecond {
		t.Fatalf("second window remaining = %v, want 1ms", resultD.Remaining)
	}
	requireNoError(t, gate.AdvanceClock(time.Millisecond), "advance to the second expiry instant")
	_, err = gate.Consume(parConsumeReq(pushedE, "client-a"))
	requireErrorIs(t, err, impl.ErrExpired, "consume after the second expiry instant")
	stats := gate.Stats()
	if stats.Expired != 2 || stats.Consumed != 3 || stats.ConsumeRejected != 2 {
		t.Fatalf("stats at the expiry boundaries = %+v, want two expired and three consumed", stats)
	}
}

func TestClockRollbackCannotResurrectExpired(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	requireNoError(t, gate.AdvanceClock(impl.ParRequestURILifetime), "advance to expiry")
	_, err := gate.Consume(parConsumeReq(pushed, "client-a"))
	requireErrorIs(t, err, impl.ErrExpired, "consume after expiry")
	before := gate.Clock()
	requireErrorIs(t, gate.AdvanceClock(-30*time.Second), impl.ErrClockRollback, "rollback after expiry")
	if !gate.Clock().Equal(before) {
		t.Fatalf("Clock() after rejected rollback = %v, want %v", gate.Clock(), before)
	}
	_, err = gate.Consume(parConsumeReq(pushed, "client-a"))
	requireErrorIs(t, err, impl.ErrExpired, "consume after rejected rollback")
	stats := gate.Stats()
	if stats.Expired != 2 || stats.ClockRollback != 1 || stats.Consumed != 0 {
		t.Fatalf("stats after rollback = %+v", stats)
	}
}

func TestConcurrentConsume128HasSingleWinner(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	req := parConsumeReq(pushed, "client-a")
	const workers = 128
	start := make(chan struct{})
	var wg sync.WaitGroup
	var success, replay, other atomic.Int64
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := gate.Consume(req)
			switch {
			case err == nil:
				success.Add(1)
			case errors.Is(err, impl.ErrAlreadyConsumed):
				replay.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if other.Load() != 0 {
		t.Fatalf("unexpected concurrent consume errors = %d", other.Load())
	}
	if success.Load() != 1 || replay.Load() != workers-1 {
		t.Fatalf("success/replay = %d/%d, want 1/%d", success.Load(), replay.Load(), workers-1)
	}
	stats := gate.Stats()
	if stats.Consumed != 1 || stats.ReplayRejected != workers-1 {
		t.Fatalf("stats after concurrent consume = %+v", stats)
	}
}

func TestConcurrentPush64IsIdempotent(t *testing.T) {
	gate := newParGate(t, parConfig())
	req := parPushFor(t, "client-a", "resource-a", "state-a")
	const workers = 64
	results := make([]impl.ParPushed, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			results[slot], errs[slot] = gate.Push(req)
		}(index)
	}
	close(start)
	wg.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("concurrent push %d failed: %v", index, err)
		}
	}
	created := 0
	firstURI := results[0].RequestURI
	for index, result := range results {
		if result.RequestURI != firstURI {
			t.Fatalf("push %d returned %q, want %q", index, result.RequestURI, firstURI)
		}
		if result.Created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("created count = %d, want 1", created)
	}
	if gate.Len() != 1 {
		t.Fatalf("Len() = %d after concurrent push, want 1", gate.Len())
	}
	stats := gate.Stats()
	if stats.Pushes != workers || stats.IdempotentHits != workers-1 || stats.EntriesCreated != 1 {
		t.Fatalf("stats after concurrent push = %+v", stats)
	}
}

func TestConsumeLatencyP99WithinBudget(t *testing.T) {
	const warmup = 128
	const samples = 1024
	cfg := parConfig()
	cfg.MaxEntries = warmup + samples
	gate := newParGate(t, cfg)
	requests := make([]impl.ParConsumeRequest, 0, warmup+samples)
	for index := 0; index < warmup+samples; index++ {
		pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-"+strconv.Itoa(index)))
		requests = append(requests, parConsumeReq(pushed, "client-a"))
	}
	for index := 0; index < warmup; index++ {
		mustConsume(t, gate, requests[index])
	}
	durations := make([]time.Duration, 0, samples)
	for index := warmup; index < len(requests); index++ {
		start := time.Now()
		result, err := gate.Consume(requests[index])
		elapsed := time.Since(start)
		requireNoError(t, err, "measured consume")
		if !result.Entry.Consumed {
			t.Fatalf("measured consume at %d did not mark the entry consumed", index)
		}
		durations = append(durations, elapsed)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99Index := (len(durations)*99+99)/100 - 1
	p99 := durations[p99Index]
	if p99 > 5*time.Millisecond {
		t.Fatalf("external consume p99 = %v, want at most 5ms", p99)
	}
	latency := gate.Latency()
	if latency.Samples < samples {
		t.Fatalf("Latency().Samples = %d, want at least %d", latency.Samples, samples)
	}
	if latency.P99 > 5*time.Millisecond {
		t.Fatalf("Latency().P99 = %v, want at most 5ms", latency.P99)
	}
}

func TestReplayRejectionRateHundredPercent(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	req := parConsumeReq(pushed, "client-a")
	mustConsume(t, gate, req)
	const attempts = 5000
	replays := 0
	for index := 0; index < attempts; index++ {
		_, err := gate.Consume(req)
		switch {
		case err == nil:
			t.Fatalf("replay %d was accepted", index)
		case errors.Is(err, impl.ErrAlreadyConsumed):
			replays++
		default:
			t.Fatalf("replay %d error = %v, want ErrAlreadyConsumed", index, err)
		}
	}
	if replays != attempts {
		t.Fatalf("replays rejected = %d, want %d", replays, attempts)
	}
	stats := gate.Stats()
	if stats.Consumed != 1 || stats.ReplayRejected != attempts || stats.ConsumeRejected != attempts {
		t.Fatalf("stats after %d replays = %+v", attempts, stats)
	}
}

func TestWrongClientAndDigestRates(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	const attempts = 2000
	for index := 0; index < attempts; index++ {
		req := parConsumeReq(pushed, "client-b")
		_, err := gate.Consume(req)
		requireErrorIs(t, err, impl.ErrClientMismatch, "wrong client attempt")
	}
	tamperedDigest := sha256Hex(parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read"}, "state-tampered"))
	for index := 0; index < attempts; index++ {
		req := parConsumeReq(pushed, "client-a")
		req.ObjectDigest = tamperedDigest
		_, err := gate.Consume(req)
		requireErrorIs(t, err, impl.ErrDigestMismatch, "wrong digest attempt")
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after wrong client and digest attempts = %+v/%v, want unconsumed", entry, ok)
	}
	stats := gate.Stats()
	if stats.ClientMismatch != attempts || stats.DigestMismatch != attempts || stats.Consumed != 0 {
		t.Fatalf("stats after wrong client and digest attempts = %+v", stats)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestEntryLookupReturnsIsolatedCopy(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPush(t, "client-a", parAudience, "resource-a", []string{"read", "write"}, "state-a"))
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok {
		t.Fatalf("Entry(%q) not found", pushed.RequestURI)
	}
	entry.ClientID = "mallory"
	entry.Audience = "https://evil.example.test"
	entry.Consumed = true
	entry.Scopes[0] = "admin"
	again, ok := gate.Entry(pushed.RequestURI)
	if !ok {
		t.Fatalf("Entry(%q) disappeared after caller mutation", pushed.RequestURI)
	}
	if again.ClientID != "client-a" || again.Audience != parAudience || again.Consumed {
		t.Fatalf("stored entry was mutated through the returned copy: %+v", again)
	}
	if len(again.Scopes) != 2 || again.Scopes[0] != "read" || again.Scopes[1] != "write" {
		t.Fatalf("stored scopes = %v, want the original slice", again.Scopes)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestPurgeExpiredLeavesLiveEntriesUsable(t *testing.T) {
	cfg := parConfig()
	cfg.MaxEntries = 4
	gate := newParGate(t, cfg)
	pushedA := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	requireNoError(t, gate.AdvanceClock(impl.ParRequestURILifetime), "advance past the first expiry")
	pushedB := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-b"))
	purged, err := gate.PurgeExpired()
	requireNoError(t, err, "PurgeExpired")
	if purged != 1 {
		t.Fatalf("PurgeExpired() = %d, want 1", purged)
	}
	if gate.Len() != 1 {
		t.Fatalf("Len() = %d after purge, want 1", gate.Len())
	}
	if _, ok := gate.Entry(pushedA.RequestURI); ok {
		t.Fatalf("expired entry %q survived the purge", pushedA.RequestURI)
	}
	_, err = gate.Consume(parConsumeReq(pushedA, "client-a"))
	requireErrorIs(t, err, impl.ErrUnknownRequestURI, "consume of a purged entry")
	entryB, ok := gate.Entry(pushedB.RequestURI)
	if !ok || entryB.Consumed {
		t.Fatalf("live entry = %+v/%v, want unconsumed", entryB, ok)
	}
	mustConsume(t, gate, parConsumeReq(pushedB, "client-a"))
	stats := gate.Stats()
	if stats.Purged != 1 || stats.Consumed != 1 || stats.UnknownRequestURI != 1 {
		t.Fatalf("stats after partial purge = %+v", stats)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushedA := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	pushedB := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-b"))
	mustConsume(t, gate, parConsumeReq(pushedA, "client-a"))
	beforeClock := gate.Clock()
	beforeStats := gate.Stats()
	data, err := gate.Snapshot()
	requireNoError(t, err, "Snapshot")
	if len(data) == 0 {
		t.Fatalf("Snapshot returned no data")
	}
	restored := newParGate(t, parConfig())
	requireNoError(t, restored.Restore(data), "Restore")
	if !restored.Clock().Equal(beforeClock) {
		t.Fatalf("restored clock = %v, want %v", restored.Clock(), beforeClock)
	}
	if restored.Len() != 2 {
		t.Fatalf("restored Len() = %d, want 2", restored.Len())
	}
	entryA, ok := restored.Entry(pushedA.RequestURI)
	if !ok || !entryA.Consumed || entryA.ConsumedAt.IsZero() {
		t.Fatalf("restored consumed entry = %+v/%v", entryA, ok)
	}
	entryB, ok := restored.Entry(pushedB.RequestURI)
	if !ok || entryB.Consumed {
		t.Fatalf("restored live entry = %+v/%v", entryB, ok)
	}
	if stats := restored.Stats(); stats.SnapshotRestored != 1 {
		t.Fatalf("restored stats = %+v, want one snapshot restore", stats)
	}
	if stats := restored.Stats(); stats.Pushes != beforeStats.Pushes || stats.Consumed != beforeStats.Consumed {
		t.Fatalf("restored counters = %+v, want the snapshot counters %+v", stats, beforeStats)
	}
	mustConsume(t, restored, parConsumeReq(pushedB, "client-a"))
}

func TestRestoreMalformedSnapshotRollsBackAtomically(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushed := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	valid, err := gate.Snapshot()
	requireNoError(t, err, "Snapshot")
	beforeLen := gate.Len()
	beforeStats := gate.Stats()
	beforeClock := gate.Clock()
	cases := []struct {
		name string
		data []byte
	}{
		{"nil", nil},
		{"empty", []byte{}},
		{"truncated json", []byte("{")},
		{"missing body", []byte(`{"version":1}`)},
		{"truncated snapshot", valid[:len(valid)/2]},
		{"tampered checksum", tamperSnapshotChecksum(t, valid)},
	}
	for _, tc := range cases {
		err := gate.Restore(tc.data)
		requireErrorIs(t, err, impl.ErrBadSnapshot, tc.name)
		if gate.Len() != beforeLen {
			t.Fatalf("%s: Len() = %d, want %d", tc.name, gate.Len(), beforeLen)
		}
		if gate.Stats() != beforeStats {
			t.Fatalf("%s: stats changed after failed restore: %+v", tc.name, gate.Stats())
		}
		if !gate.Clock().Equal(beforeClock) {
			t.Fatalf("%s: clock changed after failed restore: %v", tc.name, gate.Clock())
		}
	}
	entry, ok := gate.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("entry after failed restores = %+v/%v, want unconsumed", entry, ok)
	}
	mustConsume(t, gate, parConsumeReq(pushed, "client-a"))
}

func TestRestoreOverLimitSnapshotRollsBackAtomically(t *testing.T) {
	sourceCfg := parConfig()
	sourceCfg.MaxEntries = 4
	source := newParGate(t, sourceCfg)
	mustPush(t, source, parPushFor(t, "client-a", "resource-a", "state-a"))
	mustPush(t, source, parPushFor(t, "client-a", "resource-a", "state-b"))
	mustPush(t, source, parPushFor(t, "client-a", "resource-a", "state-c"))
	data, err := source.Snapshot()
	requireNoError(t, err, "Snapshot of the larger table")
	targetCfg := parConfig()
	targetCfg.MaxEntries = 2
	target := newParGate(t, targetCfg)
	pushed := mustPush(t, target, parPushFor(t, "client-a", "resource-a", "state-target"))
	beforeLen := target.Len()
	beforeStats := target.Stats()
	err = target.Restore(data)
	requireErrorIs(t, err, impl.ErrBadSnapshot, "restore of an over-limit snapshot")
	if target.Len() != beforeLen {
		t.Fatalf("Len() = %d after rejected restore, want %d", target.Len(), beforeLen)
	}
	if target.Stats() != beforeStats {
		t.Fatalf("stats changed after rejected restore: %+v", target.Stats())
	}
	entry, ok := target.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("target entry = %+v/%v, want unconsumed", entry, ok)
	}
	mustConsume(t, target, parConsumeReq(pushed, "client-a"))
}

func TestRestoreWrongAudienceSnapshotRollsBackAtomically(t *testing.T) {
	sourceCfg := parConfig()
	sourceCfg.Audience = "https://as-a.example.test"
	source := newParGate(t, sourceCfg)
	sourcePush := parPush(t, "client-a", "https://as-a.example.test", "resource-a", []string{"read"}, "state-a")
	mustPush(t, source, sourcePush)
	data, err := source.Snapshot()
	requireNoError(t, err, "Snapshot of the other audience")
	targetCfg := parConfig()
	targetCfg.Audience = "https://as-b.example.test"
	target := newParGate(t, targetCfg)
	pushed := mustPush(t, target, parPush(t, "client-a", "https://as-b.example.test", "resource-a", []string{"read"}, "state-target"))
	beforeLen := target.Len()
	beforeStats := target.Stats()
	err = target.Restore(data)
	requireErrorIs(t, err, impl.ErrBadSnapshot, "restore of a snapshot for another audience")
	if target.Len() != beforeLen {
		t.Fatalf("Len() = %d after rejected restore, want %d", target.Len(), beforeLen)
	}
	if target.Stats() != beforeStats {
		t.Fatalf("stats changed after rejected restore: %+v", target.Stats())
	}
	entry, ok := target.Entry(pushed.RequestURI)
	if !ok || entry.Consumed {
		t.Fatalf("target entry = %+v/%v, want unconsumed", entry, ok)
	}
	mustConsume(t, target, parConsumeReq(pushed, "client-a"))
}

func TestStatsTrackPushConsumeAndRejections(t *testing.T) {
	gate := newParGate(t, parConfig())
	pushedA := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-a"))
	pushedB := mustPush(t, gate, parPushFor(t, "client-a", "resource-a", "state-b"))
	_, err := gate.Push(impl.ParPushRequest{ClientID: "client-a", Audience: parAudience, Resource: "resource-a", RequestObject: []byte("{")})
	requireErrorIs(t, err, impl.ErrInvalidRequest, "invalid json push")
	_, err = gate.Push(parPush(t, "client-a", "https://other.example.test", "resource-a", []string{"read"}, "state-bad"))
	requireErrorIs(t, err, impl.ErrAudienceMismatch, "wrong envelope audience push")
	mustConsume(t, gate, parConsumeReq(pushedA, "client-a"))
	_, err = gate.Consume(parConsumeReq(pushedA, "client-a"))
	requireErrorIs(t, err, impl.ErrAlreadyConsumed, "replay")
	_, err = gate.Consume(parConsumeReq(pushedB, "client-b"))
	requireErrorIs(t, err, impl.ErrClientMismatch, "wrong client")
	tamperedDigest := sha256Hex(parObject(t, "client-a", parAudience, "resource-a", parRedirect, []string{"read"}, "state-tampered"))
	wrongDigest := parConsumeReq(pushedB, "client-a")
	wrongDigest.ObjectDigest = tamperedDigest
	_, err = gate.Consume(wrongDigest)
	requireErrorIs(t, err, impl.ErrDigestMismatch, "wrong digest")
	wrongAudience := parConsumeReq(pushedB, "client-a")
	wrongAudience.Audience = "https://other.example.test"
	_, err = gate.Consume(wrongAudience)
	requireErrorIs(t, err, impl.ErrAudienceMismatch, "wrong audience")
	wrongResource := parConsumeReq(pushedB, "client-a")
	wrongResource.Resource = "resource-b"
	_, err = gate.Consume(wrongResource)
	requireErrorIs(t, err, impl.ErrResourceMismatch, "wrong resource")
	unknown := parConsumeReq(pushedB, "client-a")
	unknown.RequestURI = "par-missing"
	_, err = gate.Consume(unknown)
	requireErrorIs(t, err, impl.ErrUnknownRequestURI, "unknown request URI")
	requireNoError(t, gate.AdvanceClock(impl.ParRequestURILifetime), "advance to expiry")
	_, err = gate.Consume(parConsumeReq(pushedB, "client-a"))
	requireErrorIs(t, err, impl.ErrExpired, "expired request URI")
	purged, err := gate.PurgeExpired()
	requireNoError(t, err, "PurgeExpired")
	if purged != 2 {
		t.Fatalf("PurgeExpired() = %d, want 2", purged)
	}
	want := impl.ParStats{
		Pushes:            3,
		PushRejected:      2,
		IdempotentHits:    1,
		EntriesCreated:    2,
		Consumes:          8,
		Consumed:          1,
		ConsumeRejected:   7,
		ReplayRejected:    1,
		Expired:           1,
		ClientMismatch:    1,
		DigestMismatch:    1,
		AudienceMismatch:  1,
		ResourceMismatch:  1,
		UnknownRequestURI: 1,
		Purged:            2,
	}
	if got := gate.Stats(); got != want {
		t.Fatalf("Stats() = %+v, want %+v", got, want)
	}
}
