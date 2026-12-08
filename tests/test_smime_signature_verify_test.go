package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-08"
)

func newSmimeVerifier(cfg impl.VerifyConfig) *impl.SmimeSignatureVerify {
	return impl.NewSmimeSignatureVerify(cfg)
}

func mailPart(id, contentType, encoding, body string) impl.MailPart {
	return impl.MailPart{PartID: id, ContentType: contentType, TransferEncoding: encoding, Body: []byte(body)}
}

func sealMultipart(t *testing.T, id, from, signer string, signedAt int64, signed impl.MailPart, attachments []impl.MailPart, coveredIDs []string) impl.SignedMessage {
	t.Helper()
	signedCanonical, err := impl.Canonicalize("crlf", signed.Body)
	if err != nil {
		t.Fatalf("Canonicalize failed: %v", err)
	}
	var covered [][]byte
	for _, partID := range coveredIDs {
		found := false
		for _, attachment := range attachments {
			if attachment.PartID != partID {
				continue
			}
			canonical, err := impl.Canonicalize("crlf", attachment.Body)
			if err != nil {
				t.Fatalf("Canonicalize failed: %v", err)
			}
			covered = append(covered, canonical)
			found = true
		}
		if !found {
			t.Fatalf("covered part %q is missing from attachments", partID)
		}
	}
	digest := impl.SignatureDigest(signedCanonical, covered...)
	if digest == "" {
		t.Fatalf("SignatureDigest returned an empty digest")
	}
	return impl.SignedMessage{
		MessageID:   id,
		From:        from,
		Envelope:    "multipart/signed",
		Boundary:    "b1",
		Depth:       1,
		SignedPart:  signed,
		Attachments: attachments,
		Signature: impl.SignatureInfo{
			DeclaredBoundary:    "b1",
			DeclaredContentType: signed.ContentType,
			DeclaredEncoding:    signed.TransferEncoding,
			Canonicalization:    "crlf",
			SignedDigest:        digest,
			SignerCertificate:   signer,
			SignedAt:            signedAt,
			TimestampPresent:    true,
			CoveredParts:        append([]string(nil), coveredIDs...),
		},
	}
}

func sealOpaque(t *testing.T, id, from, signer string, signedAt int64, body string) impl.SignedMessage {
	t.Helper()
	canonical, err := impl.Canonicalize("crlf", []byte(body))
	if err != nil {
		t.Fatalf("Canonicalize failed: %v", err)
	}
	digest := impl.SignatureDigest(canonical)
	if digest == "" {
		t.Fatalf("SignatureDigest returned an empty digest")
	}
	return impl.SignedMessage{
		MessageID: id,
		From:      from,
		Envelope:  "application/pkcs7-mime",
		Opaque: &impl.OpaquePart{
			InnerContentType: "text/plain",
			InnerEncoding:    "7bit",
			EnclosedBody:     []byte(body),
		},
		Signature: impl.SignatureInfo{
			DeclaredContentType: "text/plain",
			DeclaredEncoding:    "7bit",
			Canonicalization:    "crlf",
			SignedDigest:        digest,
			SignerCertificate:   signer,
			SignedAt:            signedAt,
			TimestampPresent:    true,
		},
	}
}

func emailCert(digest string) impl.Certificate {
	return impl.Certificate{
		Digest:        digest,
		Subject:       "alice@example.com",
		Issuer:        "CN=Mail CA",
		Purpose:       "emailProtection",
		NotBefore:     0,
		NotAfter:      1000,
		ChainComplete: true,
		ChainLength:   2,
	}
}

func knownStatus(certDigest string, revokedAt int64) impl.CertificateStatus {
	return impl.CertificateStatus{Digest: certDigest, RevokedAt: revokedAt, Known: true}
}

func mustAddCert(t *testing.T, v *impl.SmimeSignatureVerify, cert impl.Certificate) {
	t.Helper()
	if err := v.AddCertificate(cert); err != nil {
		t.Fatalf("AddCertificate(%q) failed: %v", cert.Digest, err)
	}
}

func mustAddMessage(t *testing.T, v *impl.SmimeSignatureVerify, msg impl.SignedMessage) {
	t.Helper()
	if err := v.AddMessage(msg); err != nil {
		t.Fatalf("AddMessage(%q) failed: %v", msg.MessageID, err)
	}
}

func mustStatus(t *testing.T, v *impl.SmimeSignatureVerify, snapshot impl.StatusSnapshot) {
	t.Helper()
	if err := v.RefreshStatus(snapshot); err != nil {
		t.Fatalf("RefreshStatus(%d) failed: %v", snapshot.Generation, err)
	}
}

func mustTick(t *testing.T, v *impl.SmimeSignatureVerify, tick int64) {
	t.Helper()
	if err := v.SetTick(tick); err != nil {
		t.Fatalf("SetTick(%d) failed: %v", tick, err)
	}
}

func TestRegistrationValidatesCertificatesAndMessages(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	if err := v.AddCertificate(impl.Certificate{Subject: "alice@example.com"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank certificate digest error = %v, want ErrInvalidRequest", err)
	}
	mustAddCert(t, v, emailCert("c1"))
	if err := v.AddCertificate(emailCert("c1")); !errors.Is(err, impl.ErrCertificateExists) {
		t.Fatalf("duplicate certificate error = %v, want ErrCertificateExists", err)
	}
	if err := v.AddMessage(impl.SignedMessage{From: "alice@example.com"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank message id error = %v, want ErrInvalidRequest", err)
	}
	plain := sealMultipart(t, "m0", "alice@example.com", "c1", 100, mailPart("s0", "text/plain", "7bit", "hello"), nil, nil)
	plain.Envelope = "text/plain"
	if err := v.AddMessage(plain); !errors.Is(err, impl.ErrUnsupportedEnvelope) {
		t.Fatalf("unsupported envelope error = %v, want ErrUnsupportedEnvelope", err)
	}
	valid := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	mustAddMessage(t, v, valid)
	if err := v.AddMessage(valid); !errors.Is(err, impl.ErrMessageExists) {
		t.Fatalf("duplicate message error = %v, want ErrMessageExists", err)
	}
	duplicateParts := sealMultipart(t, "m2", "alice@example.com", "c1", 100,
		mailPart("s2", "text/plain", "7bit", "hello"),
		[]impl.MailPart{mailPart("a1", "text/plain", "7bit", "one"), mailPart("a1", "text/plain", "7bit", "two")},
		[]string{"a1"})
	if err := v.AddMessage(duplicateParts); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("duplicate part id error = %v, want ErrInvalidRequest", err)
	}
}

func TestVerificationRequiresFreshStatusSnapshot(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	mustAddMessage(t, v, msg)
	mustTick(t, v, 150)
	if _, err := v.Verify("m1"); !errors.Is(err, impl.ErrStatusStale) {
		t.Fatalf("verify without status error = %v, want ErrStatusStale", err)
	}
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	if _, err := v.Verify("m1"); err != nil {
		t.Fatalf("verify with fresh status failed: %v", err)
	}
	if err := v.RefreshStatus(impl.StatusSnapshot{Generation: 1, ExpiresAt: 600}); !errors.Is(err, impl.ErrStatusOrder) {
		t.Fatalf("repeated status generation error = %v, want ErrStatusOrder", err)
	}
	if v.StatusGeneration() != 1 {
		t.Fatalf("status generation = %d, want 1", v.StatusGeneration())
	}
}

func TestMultipartSignedMessageVerifies(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello\nworld"), nil, nil)
	mustAddMessage(t, v, msg)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	result, err := v.Verify("m1")
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if result.Status != impl.StatusVerified || result.Signer != "alice@example.com" || result.SignedAt != 100 || result.Depth != 1 {
		t.Fatalf("result = %+v, want a verified message signed at 100", result)
	}
	if result.CertificateStatus != "validAtSigning" || result.Cached {
		t.Fatalf("certificate status/cached = %q/%v, want validAtSigning and false", result.CertificateStatus, result.Cached)
	}
	if stats := v.Stats(); stats.Verified != 1 || stats.Rejected != 0 || stats.Cached != 1 {
		t.Fatalf("stats = %+v, want one verified and one cached", stats)
	}
}

func TestTamperedSignedBodyFailsVerification(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	tampered := msg
	tampered.MessageID = "m2"
	tampered.SignedPart.Body = []byte("hello!")
	mustAddMessage(t, v, tampered)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("m2"); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("tampered body error = %v, want ErrSignatureMismatch", err)
	}
	if stats := v.Stats(); stats.Rejected != 1 || stats.Verified != 0 {
		t.Fatalf("stats = %+v, want one rejection", stats)
	}
}

func TestEnvelopeDeclarationsMustMatch(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	base := sealMultipart(t, "e0", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	boundary := base
	boundary.MessageID = "e1"
	boundary.Signature.DeclaredBoundary = "other"
	contentType := base
	contentType.MessageID = "e2"
	contentType.Signature.DeclaredContentType = "text/html"
	encoding := base
	encoding.MessageID = "e3"
	encoding.Signature.DeclaredEncoding = "base64"
	for _, msg := range []impl.SignedMessage{boundary, contentType, encoding} {
		mustAddMessage(t, v, msg)
	}
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	for _, id := range []string{"e1", "e2", "e3"} {
		if _, err := v.Verify(id); !errors.Is(err, impl.ErrEnvelopeMismatch) {
			t.Fatalf("Verify(%s) error = %v, want ErrEnvelopeMismatch", id, err)
		}
	}
}

func TestAttachmentScopeMustBeFullyCovered(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 5, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	signed := mailPart("s1", "text/plain", "7bit", "body")
	first := mailPart("a1", "application/octet-stream", "base64", "attachment-one")
	second := mailPart("a2", "application/octet-stream", "base64", "attachment-two")
	covered := sealMultipart(t, "m1", "alice@example.com", "c1", 100, signed, []impl.MailPart{first}, []string{"a1"})
	mustAddMessage(t, v, covered)
	uncovered := sealMultipart(t, "m2", "alice@example.com", "c1", 100, signed, []impl.MailPart{first, second}, []string{"a1"})
	mustAddMessage(t, v, uncovered)
	tamperedAttachment := first
	tamperedAttachment.Body = []byte("attachment-changed")
	changed := sealMultipart(t, "m3", "alice@example.com", "c1", 100, signed, []impl.MailPart{first}, []string{"a1"})
	changed.MessageID = "m3"
	changed.Attachments = []impl.MailPart{tamperedAttachment}
	mustAddMessage(t, v, changed)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("m1"); err != nil {
		t.Fatalf("fully covered attachment failed: %v", err)
	}
	if _, err := v.Verify("m2"); !errors.Is(err, impl.ErrUncoveredAttachment) {
		t.Fatalf("uncovered attachment error = %v, want ErrUncoveredAttachment", err)
	}
	if _, err := v.Verify("m3"); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("changed covered attachment error = %v, want ErrSignatureMismatch", err)
	}
}

func TestOpaqueEnvelopeVerification(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	good := sealOpaque(t, "o1", "alice@example.com", "c1", 100, "opaque\ncontent")
	mustAddMessage(t, v, good)
	withBoundary := good
	withBoundary.MessageID = "o2"
	withBoundary.Signature.DeclaredBoundary = "b1"
	mustAddMessage(t, v, withBoundary)
	wrongInner := good
	wrongInner.MessageID = "o3"
	wrongInner.Opaque = &impl.OpaquePart{InnerContentType: "text/html", InnerEncoding: "7bit", EnclosedBody: []byte("opaque\ncontent")}
	mustAddMessage(t, v, wrongInner)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("o1"); err != nil {
		t.Fatalf("opaque envelope failed: %v", err)
	}
	if _, err := v.Verify("o2"); !errors.Is(err, impl.ErrEnvelopeMismatch) {
		t.Fatalf("opaque boundary error = %v, want ErrEnvelopeMismatch", err)
	}
	if _, err := v.Verify("o3"); !errors.Is(err, impl.ErrEnvelopeMismatch) {
		t.Fatalf("opaque inner content type error = %v, want ErrEnvelopeMismatch", err)
	}
}

func TestUnknownCanonicalizationRejected(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	msg.Signature.Canonicalization = "bogus"
	mustAddMessage(t, v, msg)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("m1"); !errors.Is(err, impl.ErrUnsupportedCanonicalization) {
		t.Fatalf("unknown canonicalization error = %v, want ErrUnsupportedCanonicalization", err)
	}
}

func TestCertificateStateIsEvaluatedAtSigningTime(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	early := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "early"), nil, nil)
	late := sealMultipart(t, "m2", "alice@example.com", "c1", 350, mailPart("s2", "text/plain", "7bit", "late"), nil, nil)
	mustAddMessage(t, v, early)
	mustAddMessage(t, v, late)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: []impl.CertificateStatus{knownStatus("c1", 300)}})
	mustTick(t, v, 400)
	result, err := v.Verify("m1")
	if err != nil {
		t.Fatalf("historically valid signature failed: %v", err)
	}
	if result.CertificateStatus != "revokedAfterSigning" {
		t.Fatalf("certificate status = %q, want revokedAfterSigning", result.CertificateStatus)
	}
	if _, err := v.Verify("m2"); !errors.Is(err, impl.ErrCertificateRevoked) {
		t.Fatalf("signature after revocation error = %v, want ErrCertificateRevoked", err)
	}
}

func TestCertificateChainPurposeAndSignerChecks(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	purpose := emailCert("c2")
	purpose.Purpose = "serverAuth"
	incomplete := emailCert("c3")
	incomplete.ChainComplete = false
	longChain := emailCert("c4")
	longChain.ChainLength = 5
	wrongSigner := emailCert("c5")
	wrongSigner.Subject = "bob@example.com"
	notYetValid := emailCert("c6")
	notYetValid.NotBefore = 200
	for _, cert := range []impl.Certificate{purpose, incomplete, longChain, wrongSigner, notYetValid} {
		mustAddCert(t, v, cert)
	}
	messages := []impl.SignedMessage{
		sealMultipart(t, "p1", "alice@example.com", "c2", 100, mailPart("s1", "text/plain", "7bit", "a"), nil, nil),
		sealMultipart(t, "p2", "alice@example.com", "c3", 100, mailPart("s2", "text/plain", "7bit", "b"), nil, nil),
		sealMultipart(t, "p3", "alice@example.com", "c4", 100, mailPart("s3", "text/plain", "7bit", "c"), nil, nil),
		sealMultipart(t, "p4", "alice@example.com", "c5", 100, mailPart("s4", "text/plain", "7bit", "d"), nil, nil),
		sealMultipart(t, "p5", "alice@example.com", "c6", 100, mailPart("s5", "text/plain", "7bit", "e"), nil, nil),
		sealMultipart(t, "p6", "alice@example.com", "c1", 500, mailPart("s6", "text/plain", "7bit", "f"), nil, nil),
	}
	for _, msg := range messages {
		mustAddMessage(t, v, msg)
	}
	mustAddCert(t, v, emailCert("c1"))
	entries := []impl.CertificateStatus{
		knownStatus("c1", 0), knownStatus("c2", 0), knownStatus("c3", 0),
		knownStatus("c4", 0), knownStatus("c5", 0), knownStatus("c6", 0),
	}
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: entries})
	mustTick(t, v, 400)
	if _, err := v.Verify("p1"); !errors.Is(err, impl.ErrPurposeMismatch) {
		t.Fatalf("purpose error = %v, want ErrPurposeMismatch", err)
	}
	if _, err := v.Verify("p2"); !errors.Is(err, impl.ErrChainIncomplete) {
		t.Fatalf("chain completeness error = %v, want ErrChainIncomplete", err)
	}
	if _, err := v.Verify("p3"); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("chain length budget error = %v, want ErrBudgetExceeded", err)
	}
	if _, err := v.Verify("p4"); !errors.Is(err, impl.ErrSignerMismatch) {
		t.Fatalf("signer subject error = %v, want ErrSignerMismatch", err)
	}
	if _, err := v.Verify("p5"); !errors.Is(err, impl.ErrCertificateInvalid) {
		t.Fatalf("certificate validity error = %v, want ErrCertificateInvalid", err)
	}
	if _, err := v.Verify("p6"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("future signature error = %v, want ErrInvalidRequest", err)
	}
}

func TestTimestampPolicyIsEnforced(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3, RequireTimestamp: true})
	mustAddCert(t, v, emailCert("c1"))
	missing := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "x"), nil, nil)
	missing.Signature.TimestampPresent = false
	present := sealMultipart(t, "m2", "alice@example.com", "c1", 100, mailPart("s2", "text/plain", "7bit", "y"), nil, nil)
	mustAddMessage(t, v, missing)
	mustAddMessage(t, v, present)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("m1"); !errors.Is(err, impl.ErrTimestampRequired) {
		t.Fatalf("missing timestamp error = %v, want ErrTimestampRequired", err)
	}
	if _, err := v.Verify("m2"); err != nil {
		t.Fatalf("timestamped message failed: %v", err)
	}
}

func TestStatusExpiryRefreshAndCache(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	mustAddMessage(t, v, msg)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 200, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 100)
	if _, err := v.Verify("m1"); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	cached, ok := v.CachedResult("m1")
	if !ok || !cached.Cached {
		t.Fatalf("cached result = %+v/%v, want a cache hit", cached, ok)
	}
	mustTick(t, v, 201)
	if _, err := v.Verify("m1"); !errors.Is(err, impl.ErrStatusStale) {
		t.Fatalf("expired status error = %v, want ErrStatusStale", err)
	}
	mustStatus(t, v, impl.StatusSnapshot{Generation: 2, ExpiresAt: 400, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	if _, ok := v.CachedResult("m1"); ok {
		t.Fatalf("cache survived a status generation change")
	}
	if _, err := v.Verify("m1"); err != nil {
		t.Fatalf("Verify after refresh failed: %v", err)
	}
	if dropped := v.InvalidateCache(); dropped != 1 {
		t.Fatalf("dropped cache entries = %d, want 1", dropped)
	}
	if _, ok := v.CachedResult("m1"); ok {
		t.Fatalf("cache hit after invalidation")
	}
	if dropped := v.InvalidateCache(); dropped != 0 {
		t.Fatalf("second invalidation dropped = %d, want 0", dropped)
	}
}

func TestBudgetCapsRejectMessages(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 2, MaxPartBytes: 64, MaxChainLength: 3})
	deep := sealMultipart(t, "deep", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "x"), nil, nil)
	deep.Depth = 5
	if err := v.AddMessage(deep); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("deep mime error = %v, want ErrBudgetExceeded", err)
	}
	manyParts := sealMultipart(t, "many", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "x"),
		[]impl.MailPart{mailPart("a1", "text/plain", "7bit", "1"), mailPart("a2", "text/plain", "7bit", "2")},
		[]string{"a1", "a2"})
	if err := v.AddMessage(manyParts); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("part count error = %v, want ErrBudgetExceeded", err)
	}
	large := sealMultipart(t, "large", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", string(make([]byte, 100))), nil, nil)
	if err := v.AddMessage(large); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("part size error = %v, want ErrBudgetExceeded", err)
	}
}

func TestSnapshotRestorePreservesVerificationState(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	mustAddMessage(t, v, msg)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	if _, err := v.Verify("m1"); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, err := restored.Message("m1"); err != nil {
		t.Fatalf("restored message lookup failed: %v", err)
	}
	if _, ok := restored.CachedResult("m1"); !ok {
		t.Fatalf("restored cache miss")
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if stats := restored.Stats(); stats.Cached != 1 {
		t.Fatalf("cache after malformed restore = %d, want 1", stats.Cached)
	}
}

func TestConcurrentVerificationCachesOneResult(t *testing.T) {
	v := newSmimeVerifier(impl.VerifyConfig{MaxDepth: 3, MaxParts: 4, MaxPartBytes: 4096, MaxChainLength: 3})
	mustAddCert(t, v, emailCert("c1"))
	msg := sealMultipart(t, "m1", "alice@example.com", "c1", 100, mailPart("s1", "text/plain", "7bit", "hello"), nil, nil)
	mustAddMessage(t, v, msg)
	mustStatus(t, v, impl.StatusSnapshot{Generation: 1, ExpiresAt: 500, Entries: []impl.CertificateStatus{knownStatus("c1", 0)}})
	mustTick(t, v, 150)
	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	failures := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := v.Verify("m1"); err != nil {
				mu.Lock()
				failures++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent verification failures = %d, want 0", failures)
	}
	stats := v.Stats()
	if stats.Verified != workers || stats.Rejected != 0 || stats.Cached != 1 {
		t.Fatalf("stats = %+v, want %d verified and one cache entry", stats, workers)
	}
}
