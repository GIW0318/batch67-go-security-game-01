package task

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-16"
)

var gssNow = time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)

func newGSSRegistry(t *testing.T, cfg impl.GssConfig) *impl.GssapiMessageContext {
	t.Helper()
	g := impl.NewGssapiMessageContext(cfg)
	g.SetNow(gssNow)
	return g
}

func defaultGSSConfig() impl.GssConfig {
	return impl.GssConfig{
		Mechanism:           "krb5",
		MinQuality:          1,
		MaxMessageBytes:     64,
		WindowSpan:          8,
		MaxPendingRotations: 2,
		MaxLifetime:         10 * time.Minute,
	}
}

func gssEstablished(t *testing.T, g *impl.GssapiMessageContext) string {
	t.Helper()
	token, err := g.Initiate("krb5", 2, true)
	if err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}
	contextID, reply, err := g.Accept(token)
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if err := g.Activate(contextID, reply); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	return contextID
}

func gssSeal(t *testing.T, g *impl.GssapiMessageContext, contextID string, payload string) impl.GssMessage {
	t.Helper()
	msg, err := g.Seal(contextID, "initiator", []byte(payload))
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	return msg
}

func TestInitiateValidatesMechanismAndQuality(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	if _, err := g.Initiate("", 1, true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank mechanism error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Initiate("krb5", -1, true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative quality error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Initiate("krb5", 4, true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("quality above range error = %v, want ErrInvalidRequest", err)
	}
	token, err := g.Initiate("krb5", 2, true)
	if err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}
	if token.Mechanism != "krb5" || token.Quality != 2 || !token.Mutual {
		t.Fatalf("token = %+v, want mechanism krb5, quality 2 and mutual", token)
	}
	if len(token.Body) == 0 {
		t.Fatal("Initiate returned an empty token body")
	}
}

func TestAcceptRejectsMechanismMismatch(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	token, err := g.Initiate("ntlm", 2, true)
	if err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}
	if _, _, err := g.Accept(token); !errors.Is(err, impl.ErrMechanismMismatch) {
		t.Fatalf("mismatched mechanism error = %v, want ErrMechanismMismatch", err)
	}
	if stats := g.Stats(); stats.Contexts != 0 {
		t.Fatalf("contexts after rejected token = %d, want 0", stats.Contexts)
	}
}

func TestAcceptRejectsWeakProtection(t *testing.T) {
	cfg := defaultGSSConfig()
	cfg.MinQuality = 2
	g := newGSSRegistry(t, cfg)
	token, err := g.Initiate("krb5", 1, true)
	if err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}
	if _, _, err := g.Accept(token); !errors.Is(err, impl.ErrProtectionTooWeak) {
		t.Fatalf("weak protection error = %v, want ErrProtectionTooWeak", err)
	}
	if stats := g.Stats(); stats.Contexts != 0 {
		t.Fatalf("contexts after weak token = %d, want 0", stats.Contexts)
	}
}

func TestActivateCompletesHandshake(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	token, err := g.Initiate("krb5", 2, true)
	if err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}
	contextID, reply, err := g.Accept(token)
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	pending, ok := g.Context(contextID)
	if !ok || pending.State != impl.GssTokenExchange {
		t.Fatalf("context after accept = %+v/%v, want token exchange", pending, ok)
	}
	if err := g.Activate(contextID, reply); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	established, ok := g.Context(contextID)
	if !ok {
		t.Fatal("Context lost the established context")
	}
	if established.State != impl.GssEstablished && established.State != impl.GssProtecting {
		t.Fatalf("state after activate = %v, want established", established.State)
	}
	if !established.Mutual || established.Quality != 2 || established.Generation != 1 {
		t.Fatalf("established context = %+v, want mutual quality 2 generation 1", established)
	}
	if !established.ExpiresAt.Equal(gssNow.Add(10 * time.Minute)) {
		t.Fatalf("expires at = %v, want %v", established.ExpiresAt, gssNow.Add(10*time.Minute))
	}
	if stats := g.Stats(); stats.Established != 1 || stats.Contexts != 1 {
		t.Fatalf("stats = %+v, want one established context", stats)
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	payload := []byte("protected payload")
	msg, err := g.Seal(contextID, "initiator", payload)
	if err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if msg.Sequence != 1 || msg.Generation != 1 || msg.Direction != "initiator" {
		t.Fatalf("message = %+v, want sequence 1 generation 1 initiator", msg)
	}
	if bytes.Equal(msg.Sealed, payload) {
		t.Fatal("Seal returned the plaintext unchanged")
	}
	opened, err := g.Open(contextID, msg)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if !bytes.Equal(opened, payload) {
		t.Fatalf("opened payload = %q, want %q", opened, payload)
	}
	if stats := g.Stats(); stats.Accepted != 1 {
		t.Fatalf("accepted messages = %d, want 1", stats.Accepted)
	}
}

func TestSealRejectsOversizedMessage(t *testing.T) {
	cfg := defaultGSSConfig()
	cfg.MaxMessageBytes = 8
	g := newGSSRegistry(t, cfg)
	contextID := gssEstablished(t, g)
	if _, err := g.Seal(contextID, "initiator", []byte("this payload is far too long")); !errors.Is(err, impl.ErrMessageTooLarge) {
		t.Fatalf("oversized seal error = %v, want ErrMessageTooLarge", err)
	}
	msg, err := g.Seal(contextID, "initiator", []byte("fits"))
	if err != nil {
		t.Fatalf("Seal of small payload failed: %v", err)
	}
	if msg.Sequence != 1 {
		t.Fatalf("sequence after rejected oversize = %d, want 1", msg.Sequence)
	}
}

func TestOpenRejectsTamperedMessage(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	msg := gssSeal(t, g, contextID, "payload")
	tampered := msg
	tampered.Sealed = append([]byte(nil), msg.Sealed...)
	tampered.Sealed[len(tampered.Sealed)-1] ^= 0xff
	opened, err := g.Open(contextID, tampered)
	if !errors.Is(err, impl.ErrIntegrity) {
		t.Fatalf("tampered open error = %v, want ErrIntegrity", err)
	}
	if len(opened) != 0 {
		t.Fatalf("tampered open returned %q, want no plaintext", opened)
	}
	if _, err := g.Open(contextID, msg); err != nil {
		t.Fatalf("original message failed after tamper attempt: %v", err)
	}
}

func TestOpenRejectsDirectionMismatch(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	if _, err := g.Seal(contextID, "relay", []byte("payload")); !errors.Is(err, impl.ErrDirectionMismatch) {
		t.Fatalf("unknown seal direction error = %v, want ErrDirectionMismatch", err)
	}
	msg := gssSeal(t, g, contextID, "payload")
	msg.Direction = "relay"
	if _, err := g.Open(contextID, msg); !errors.Is(err, impl.ErrDirectionMismatch) {
		t.Fatalf("unknown open direction error = %v, want ErrDirectionMismatch", err)
	}
}

func TestReplayAcceptedOnceUnderConcurrency(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	msg := gssSeal(t, g, contextID, "payload")

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Open(contextID, msg)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success := 0
	replays := 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrSequenceReplay):
			replays++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 || replays != workers-1 {
		t.Fatalf("success/replay = %d/%d, want 1/%d", success, replays, workers-1)
	}
	if stats := g.Stats(); stats.Accepted != 1 {
		t.Fatalf("accepted = %d, want 1", stats.Accepted)
	}
}

func TestSequenceOutsideWindowRejected(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	messages := make([]impl.GssMessage, 0, 9)
	for i := 0; i < 9; i++ {
		messages = append(messages, gssSeal(t, g, contextID, "payload"))
	}
	if messages[8].Sequence != 9 {
		t.Fatalf("ninth sequence = %d, want 9", messages[8].Sequence)
	}
	if _, err := g.Open(contextID, messages[8]); err != nil {
		t.Fatalf("Open of newest message failed: %v", err)
	}
	if _, err := g.Open(contextID, messages[0]); !errors.Is(err, impl.ErrSequenceOutOfWindow) {
		t.Fatalf("stale sequence error = %v, want ErrSequenceOutOfWindow", err)
	}
	if _, err := g.Open(contextID, messages[1]); !errors.Is(err, impl.ErrSequenceOutOfWindow) {
		t.Fatalf("second stale sequence error = %v, want ErrSequenceOutOfWindow", err)
	}
}

func TestRotationWaitsForConfirmation(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	oldMessage := gssSeal(t, g, contextID, "old generation payload")
	proposed, err := g.ProposeRotation(contextID)
	if err != nil {
		t.Fatalf("ProposeRotation failed: %v", err)
	}
	if proposed != 2 {
		t.Fatalf("proposed generation = %d, want 2", proposed)
	}
	rotating, _ := g.Context(contextID)
	if rotating.State != impl.GssRotating || rotating.Generation != 1 {
		t.Fatalf("context while rotating = %+v, want rotating at generation 1", rotating)
	}
	during := gssSeal(t, g, contextID, "still old generation")
	if during.Generation != 1 {
		t.Fatalf("message during rotation = generation %d, want 1", during.Generation)
	}
	if err := g.ConfirmRotation(contextID, 2); err != nil {
		t.Fatalf("ConfirmRotation failed: %v", err)
	}
	after, _ := g.Context(contextID)
	if after.Generation != 2 {
		t.Fatalf("generation after confirmation = %d, want 2", after.Generation)
	}
	fresh := gssSeal(t, g, contextID, "new generation payload")
	if fresh.Generation != 2 {
		t.Fatalf("message after confirmation = generation %d, want 2", fresh.Generation)
	}
	if _, err := g.Open(contextID, oldMessage); err != nil {
		t.Fatalf("outstanding old generation message failed: %v", err)
	}
	if _, err := g.Open(contextID, oldMessage); !errors.Is(err, impl.ErrSequenceReplay) {
		t.Fatalf("replayed old generation error = %v, want ErrSequenceReplay", err)
	}
	if err := g.ConfirmRotation(contextID, 7); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unproposed generation error = %v, want ErrInvalidRequest", err)
	}
}

func TestRotationBudgetLimitsPendingProposals(t *testing.T) {
	cfg := defaultGSSConfig()
	cfg.MaxPendingRotations = 1
	g := newGSSRegistry(t, cfg)
	contextID := gssEstablished(t, g)
	if _, err := g.ProposeRotation(contextID); err != nil {
		t.Fatalf("first ProposeRotation failed: %v", err)
	}
	if _, err := g.ProposeRotation(contextID); !errors.Is(err, impl.ErrRotationBudget) {
		t.Fatalf("second ProposeRotation error = %v, want ErrRotationBudget", err)
	}
	if err := g.ConfirmRotation(contextID, 2); err != nil {
		t.Fatalf("ConfirmRotation failed: %v", err)
	}
	if proposed, err := g.ProposeRotation(contextID); err != nil || proposed != 3 {
		t.Fatalf("ProposeRotation after confirmation = %d/%v, want 3", proposed, err)
	}
}

func TestExpiryFailsClosed(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	pending := gssSeal(t, g, contextID, "before expiry")
	g.SetNow(gssNow.Add(11 * time.Minute))
	if _, err := g.Seal(contextID, "initiator", []byte("late")); !errors.Is(err, impl.ErrContextExpired) {
		t.Fatalf("seal after expiry error = %v, want ErrContextExpired", err)
	}
	if _, err := g.Open(contextID, pending); !errors.Is(err, impl.ErrContextExpired) {
		t.Fatalf("open after expiry error = %v, want ErrContextExpired", err)
	}
	expired, _ := g.Context(contextID)
	if expired.State != impl.GssTerminated {
		t.Fatalf("state after expiry = %v, want terminated", expired.State)
	}
	if stats := g.Stats(); stats.Expired != 1 {
		t.Fatalf("expired count = %d, want 1", stats.Expired)
	}
}

func TestRevocationFailsClosed(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	msg := gssSeal(t, g, contextID, "pending")
	if err := g.Revoke(contextID); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if err := g.Revoke(contextID); err != nil {
		t.Fatalf("repeated Revoke failed: %v", err)
	}
	if _, err := g.Seal(contextID, "initiator", []byte("after revoke")); !errors.Is(err, impl.ErrContextRevoked) {
		t.Fatalf("seal after revoke error = %v, want ErrContextRevoked", err)
	}
	if _, err := g.Open(contextID, msg); !errors.Is(err, impl.ErrContextRevoked) {
		t.Fatalf("open after revoke error = %v, want ErrContextRevoked", err)
	}
	if _, err := g.ProposeRotation(contextID); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("rotation after revoke error = %v, want ErrStateViolation", err)
	}
}

func TestSnapshotRestoreKeepsWindowAndGeneration(t *testing.T) {
	g := newGSSRegistry(t, defaultGSSConfig())
	contextID := gssEstablished(t, g)
	first := gssSeal(t, g, contextID, "first")
	second := gssSeal(t, g, contextID, "second")
	if _, err := g.Open(contextID, first); err != nil {
		t.Fatalf("Open of first message failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newGSSRegistry(t, impl.GssConfig{Mechanism: "other"})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() {
		t.Fatalf("restored config = %+v, want %+v", restored.Config(), g.Config())
	}
	replay, ok := restored.Context(contextID)
	if !ok || replay.Generation != 1 {
		t.Fatalf("restored context = %+v/%v, want generation 1", replay, ok)
	}
	if _, err := restored.Open(contextID, first); !errors.Is(err, impl.ErrSequenceReplay) {
		t.Fatalf("replay after restore error = %v, want ErrSequenceReplay", err)
	}
	if _, err := restored.Open(contextID, second); err != nil {
		t.Fatalf("outstanding message after restore failed: %v", err)
	}
	third := gssSeal(t, restored, contextID, "third")
	if third.Sequence != 3 {
		t.Fatalf("sequence after restore = %d, want 3", third.Sequence)
	}
	if _, err := restored.Open(contextID, third); err != nil {
		t.Fatalf("open after restore failed: %v", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Seal(contextID, "initiator", []byte("still usable")); err != nil {
		t.Fatalf("seal after rejected restore failed: %v", err)
	}
}
