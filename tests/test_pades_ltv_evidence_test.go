package task

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-auth-14"
)

var (
	ltvSigning = time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	ltvNow     = ltvSigning.Add(10 * time.Minute)
	ltvKey     = []byte("ltv-signing-key")
)

func newLtv(maxUpdates, maxEvidence, maxChain, maxBytes int) *impl.PadesLtvEvidence {
	store := impl.NewPadesLtvEvidence(impl.LtvConfig{
		MaxIncrementalUpdates: maxUpdates,
		MaxEvidenceEntries:    maxEvidence,
		MaxChainLength:        maxChain,
		MaxEvidenceBytes:      maxBytes,
	})
	store.SetNow(ltvNow)
	return store
}

func certChain() []impl.CertRef {
	return []impl.CertRef{
		{
			CertID:    "cert-leaf",
			Issuer:    "cert-root",
			NotBefore: ltvSigning.Add(-24 * time.Hour),
			NotAfter:  ltvSigning.Add(24 * time.Hour),
		},
		{
			CertID:    "cert-root",
			Issuer:    "cert-root",
			NotBefore: ltvSigning.Add(-48 * time.Hour),
			NotAfter:  ltvSigning.Add(48 * time.Hour),
		},
	}
}

func newDocument(t *testing.T, id, permissions string) impl.DocumentInput {
	t.Helper()
	prefix := []byte("%PDF-1.7 signed body")
	suffix := []byte("\n%%EOF\n")
	signature := impl.SignContent(ltvKey, prefix, suffix)
	if len(signature) == 0 {
		t.Fatal("SignContent returned an empty signature")
	}
	return impl.DocumentInput{
		DocumentID:     id,
		Prefix:         prefix,
		Suffix:         suffix,
		SignatureValue: signature,
		SigningKey:     ltvKey,
		SigningTime:    ltvSigning,
		SignerCertID:   "cert-leaf",
		CertChain:      certChain(),
		Permissions:    permissions,
		SecurityStore:  map[string]string{},
	}
}

func payloadDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func withStoredDigest(doc impl.DocumentInput, certID string, payload []byte) impl.DocumentInput {
	if doc.SecurityStore == nil {
		doc.SecurityStore = map[string]string{}
	}
	doc.SecurityStore[certID] = payloadDigest(payload)
	return doc
}

func goodEvidence(certID string, payload []byte) impl.Evidence {
	return impl.Evidence{
		CertID:     certID,
		Status:     impl.EvidenceGood,
		ProducedAt: ltvSigning.Add(time.Minute),
		Digest:     payloadDigest(payload),
		Payload:    payload,
	}
}

func registerDoc(t *testing.T, store *impl.PadesLtvEvidence, doc impl.DocumentInput) impl.DocState {
	t.Helper()
	state, err := store.RegisterDocument(doc)
	if err != nil {
		t.Fatalf("RegisterDocument(%q) failed: %v", doc.DocumentID, err)
	}
	return state
}

func TestRegisterRejectsInvalidDocument(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	blank := newDocument(t, "", impl.PermissionAnnotate)
	if _, err := store.RegisterDocument(blank); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("blank document id error = %v, want ErrInvalidDocument", err)
	}
	badPermission := newDocument(t, "doc-bad", "admin")
	if _, err := store.RegisterDocument(badPermission); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("bad permission error = %v, want ErrInvalidDocument", err)
	}
	noPrefix := newDocument(t, "doc-noprefix", impl.PermissionAnnotate)
	noPrefix.Prefix = nil
	if _, err := store.RegisterDocument(noPrefix); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("missing prefix error = %v, want ErrInvalidDocument", err)
	}
	state := registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	if state.DocumentID != "doc-1" || state.Updates != 0 || state.Updated {
		t.Fatalf("registered state = %+v, want doc-1 with no updates", state)
	}
	if _, err := store.RegisterDocument(newDocument(t, "doc-1", impl.PermissionAnnotate)); !errors.Is(err, impl.ErrDocumentExists) {
		t.Fatalf("duplicate document error = %v, want ErrDocumentExists", err)
	}
}

func TestRegisterVerifiesSignature(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	state := registerDoc(t, store, doc)
	wantLength := len(doc.Prefix) + len(doc.SignatureValue) + len(doc.Suffix)
	if state.SignedLength != wantLength {
		t.Fatalf("signed length = %d, want %d", state.SignedLength, wantLength)
	}
	if state.SignatureDigest == "" {
		t.Fatal("signature digest is empty")
	}
	stored, ok := store.Document("doc-1")
	if !ok || stored.Permissions != impl.PermissionAnnotate {
		t.Fatalf("stored document = %+v/%v, want annotate permission", stored, ok)
	}
	verification, err := store.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !verification.SignatureValid {
		t.Fatalf("verification = %+v, want a valid signature", verification)
	}
	if verification.LongTermValid {
		t.Fatalf("verification = %+v, want long-term invalid without evidence", verification)
	}
	if verification.DocumentDigest == "" {
		t.Fatal("document digest is empty")
	}
}

func TestRegisterRejectsWrongSignature(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	doc.SignatureValue[0] ^= 0xff
	if _, err := store.RegisterDocument(doc); !errors.Is(err, impl.ErrSignatureInvalid) {
		t.Fatalf("wrong signature error = %v, want ErrSignatureInvalid", err)
	}
	if _, ok := store.Document("doc-1"); ok {
		t.Fatal("document registered despite a bad signature")
	}
}

func TestVerifyValidDocumentWithEvidence(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	leafPayload := []byte("leaf-revocation-record")
	rootPayload := []byte("root-revocation-record")
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	doc = withStoredDigest(doc, "cert-leaf", leafPayload)
	doc = withStoredDigest(doc, "cert-root", rootPayload)
	registerDoc(t, store, doc)
	if err := store.AddEvidence("doc-1", goodEvidence("cert-leaf", leafPayload)); err != nil {
		t.Fatalf("AddEvidence(leaf) failed: %v", err)
	}
	if err := store.AddEvidence("doc-1", goodEvidence("cert-root", rootPayload)); err != nil {
		t.Fatalf("AddEvidence(root) failed: %v", err)
	}
	verification, err := store.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !verification.SignatureValid || !verification.LongTermValid {
		t.Fatalf("verification = %+v, want valid signature and long-term validity", verification)
	}
	if !verification.SigningTime.Equal(ltvSigning) {
		t.Fatalf("verification signing time = %v, want %v", verification.SigningTime, ltvSigning)
	}
	if stats := store.Stats(); stats.Documents != 1 || stats.EvidenceEntries != 2 {
		t.Fatalf("stats = %+v, want one document and two evidence entries", stats)
	}
}

func TestVerifyWithoutEvidenceIsNotLongTerm(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	verification, err := store.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !verification.SignatureValid {
		t.Fatalf("verification = %+v, want a valid signature", verification)
	}
	if verification.LongTermValid {
		t.Fatalf("verification = %+v, want long-term invalid without evidence", verification)
	}
	if verification.Reason == "" {
		t.Fatal("verification reason is empty without evidence")
	}
}

func TestAddEvidenceRejectsUnknownCert(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	payload := []byte("unknown-cert-record")
	if err := store.AddEvidence("doc-1", goodEvidence("cert-unknown", payload)); !errors.Is(err, impl.ErrEvidenceMismatch) {
		t.Fatalf("unknown cert evidence error = %v, want ErrEvidenceMismatch", err)
	}
}

func TestAddEvidenceRejectsDigestMismatch(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	stored := []byte("stored-record")
	doc := withStoredDigest(newDocument(t, "doc-1", impl.PermissionAnnotate), "cert-leaf", stored)
	registerDoc(t, store, doc)
	other := []byte("other-record")
	if err := store.AddEvidence("doc-1", goodEvidence("cert-leaf", other)); !errors.Is(err, impl.ErrEvidenceMismatch) {
		t.Fatalf("digest mismatch evidence error = %v, want ErrEvidenceMismatch", err)
	}
}

func TestAddEvidenceRejectsOversizedPayload(t *testing.T) {
	store := newLtv(5, 5, 4, 4)
	payload := []byte("payload-larger-than-four-bytes")
	doc := withStoredDigest(newDocument(t, "doc-1", impl.PermissionAnnotate), "cert-leaf", payload)
	registerDoc(t, store, doc)
	if err := store.AddEvidence("doc-1", goodEvidence("cert-leaf", payload)); !errors.Is(err, impl.ErrEvidenceTooLarge) {
		t.Fatalf("oversized evidence error = %v, want ErrEvidenceTooLarge", err)
	}
}

func TestAppendUpdateKeepsSignatureValid(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	state := registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	updated, err := store.AppendUpdate("doc-1", state.SignedLength, []byte("visible change"), impl.ChangeAnnotate)
	if err != nil {
		t.Fatalf("AppendUpdate failed: %v", err)
	}
	if updated.Updates != 1 || !updated.Updated {
		t.Fatalf("state after update = %+v, want one update and the updated mark", updated)
	}
	if updated.Restricted {
		t.Fatalf("state after allowed update = %+v, want not restricted", updated)
	}
	verification, err := store.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !verification.SignatureValid || !verification.Updated {
		t.Fatalf("verification = %+v, want a valid signature and the updated mark", verification)
	}
	if verification.Restricted {
		t.Fatalf("verification = %+v, want not restricted", verification)
	}
}

func TestUnauthorizedUpdateRestrictsSignature(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	state := registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionFill))
	updated, err := store.AppendUpdate("doc-1", state.SignedLength, []byte("comment"), impl.ChangeAnnotate)
	if err != nil {
		t.Fatalf("AppendUpdate failed: %v", err)
	}
	if !updated.Restricted {
		t.Fatalf("state after unauthorized update = %+v, want restricted", updated)
	}
	verification, err := store.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !verification.SignatureValid {
		t.Fatalf("verification = %+v, want the signature to stay valid", verification)
	}
	if !verification.Restricted {
		t.Fatalf("verification = %+v, want the restricted mark", verification)
	}
}

func TestIncrementalLayerLimit(t *testing.T) {
	store := newLtv(2, 5, 4, 1024)
	state := registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	offset := state.SignedLength
	first, err := store.AppendUpdate("doc-1", offset, []byte("one"), impl.ChangeAnnotate)
	if err != nil {
		t.Fatalf("first update failed: %v", err)
	}
	offset += len("one")
	second, err := store.AppendUpdate("doc-1", offset, []byte("two"), impl.ChangeAnnotate)
	if err != nil {
		t.Fatalf("second update failed: %v", err)
	}
	if second.Updates != 2 {
		t.Fatalf("updates after second append = %d, want 2", second.Updates)
	}
	offset += len("two")
	if _, err := store.AppendUpdate("doc-1", offset, []byte("three"), impl.ChangeAnnotate); !errors.Is(err, impl.ErrIncrementalLimit) {
		t.Fatalf("third update error = %v, want ErrIncrementalLimit", err)
	}
	if first.SignedLength != state.SignedLength {
		t.Fatalf("signed length changed from %d to %d", state.SignedLength, first.SignedLength)
	}
}

func TestChainLimitRejectsLongChain(t *testing.T) {
	store := newLtv(5, 5, 2, 1024)
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	doc.CertChain = append(doc.CertChain, impl.CertRef{
		CertID:    "cert-intermediate",
		Issuer:    "cert-root",
		NotBefore: ltvSigning.Add(-36 * time.Hour),
		NotAfter:  ltvSigning.Add(36 * time.Hour),
	})
	if _, err := store.RegisterDocument(doc); !errors.Is(err, impl.ErrChainTooLong) {
		t.Fatalf("long chain error = %v, want ErrChainTooLong", err)
	}
}

func TestEvidenceBudget(t *testing.T) {
	store := newLtv(5, 1, 4, 1024)
	leafPayload := []byte("leaf-record")
	rootPayload := []byte("root-record")
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	doc = withStoredDigest(doc, "cert-leaf", leafPayload)
	doc = withStoredDigest(doc, "cert-root", rootPayload)
	registerDoc(t, store, doc)
	if err := store.AddEvidence("doc-1", goodEvidence("cert-leaf", leafPayload)); err != nil {
		t.Fatalf("first evidence failed: %v", err)
	}
	if err := store.AddEvidence("doc-1", goodEvidence("cert-root", rootPayload)); !errors.Is(err, impl.ErrEvidenceBudget) {
		t.Fatalf("second evidence error = %v, want ErrEvidenceBudget", err)
	}
}

func TestSnapshotRestorePreservesVerification(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	leafPayload := []byte("leaf-record")
	rootPayload := []byte("root-record")
	doc := newDocument(t, "doc-1", impl.PermissionAnnotate)
	doc = withStoredDigest(doc, "cert-leaf", leafPayload)
	doc = withStoredDigest(doc, "cert-root", rootPayload)
	state := registerDoc(t, store, doc)
	if err := store.AddEvidence("doc-1", goodEvidence("cert-leaf", leafPayload)); err != nil {
		t.Fatalf("AddEvidence(leaf) failed: %v", err)
	}
	if err := store.AddEvidence("doc-1", goodEvidence("cert-root", rootPayload)); err != nil {
		t.Fatalf("AddEvidence(root) failed: %v", err)
	}
	if _, err := store.AppendUpdate("doc-1", state.SignedLength, []byte("visible change"), impl.ChangeAnnotate); err != nil {
		t.Fatalf("AppendUpdate failed: %v", err)
	}
	data, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newLtv(5, 5, 4, 1024)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	verification, err := restored.Verify("doc-1")
	if err != nil {
		t.Fatalf("Verify after restore failed: %v", err)
	}
	if !verification.SignatureValid || !verification.LongTermValid || !verification.Updated {
		t.Fatalf("verification after restore = %+v, want valid, long-term valid and updated", verification)
	}
	restoredState, ok := restored.Document("doc-1")
	if !ok || restoredState.Updates != 1 {
		t.Fatalf("restored state = %+v/%v, want one update", restoredState, ok)
	}
	if _, ok := restored.EvidenceOf("cert-leaf"); !ok {
		t.Fatal("leaf evidence missing after restore")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	store := newLtv(5, 5, 4, 1024)
	registerDoc(t, store, newDocument(t, "doc-1", impl.PermissionAnnotate))
	if err := store.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := store.Document("doc-1"); !ok {
		t.Fatal("document lost after malformed restore")
	}
	if stats := store.Stats(); stats.Documents != 1 {
		t.Fatalf("document counter after malformed restore = %d, want 1", stats.Documents)
	}
}
