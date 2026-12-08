package smimeaccept

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	task "gsb/batch67-go-safety-auth-08"
)

// BuildTraceExamples creates ten representative runs, including a cache hit.
func BuildTraceExamples() ([]TraceExample, error) {
	verifier := task.NewSmimeSignatureVerify(task.VerifyConfig{
		MaxDepth:       8,
		MaxParts:       32,
		MaxPartBytes:   4096,
		MaxChainLength: 8,
	})

	validCert := EmailCert("c-valid")
	revokedAfterCert := EmailCert("c-revoke-after")
	revokedBeforeCert := EmailCert("c-revoke")
	expiredCert := EmailCert("c-expired")
	expiredCert.NotAfter = 100
	for _, cert := range []task.Certificate{validCert, revokedAfterCert, revokedBeforeCert, expiredCert} {
		if err := verifier.AddCertificate(cert); err != nil {
			return nil, fmt.Errorf("add trace certificate %s: %w", cert.Digest, err)
		}
	}
	if err := verifier.RefreshStatus(task.StatusSnapshot{
		Generation: 1,
		ExpiresAt:  2000,
		Entries: []task.CertificateStatus{
			KnownStatus(validCert.Digest, 0),
			KnownStatus(revokedAfterCert.Digest, 300),
			KnownStatus(revokedBeforeCert.Digest, 300),
			KnownStatus(expiredCert.Digest, 0),
		},
	}); err != nil {
		return nil, err
	}
	if err := verifier.SetTick(400); err != nil {
		return nil, err
	}

	validBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: []byte("hello\nworld!")}
	traceValid := SealMultipart("trace-valid", "alice@example.com", validCert.Digest, "b1", 100, validBody, nil, nil)
	if err := verifier.AddMessage(traceValid); err != nil {
		return nil, err
	}

	coveredSigned := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: []byte("signed-body")}
	coveredAttachment := task.MailPart{PartID: "a-covered", ContentType: "application/octet-stream", TransferEncoding: "7bit", Body: []byte("covered-1")}
	traceCovered := SealMultipart("trace-covered", "alice@example.com", validCert.Digest, "b1", 100,
		coveredSigned, []task.MailPart{coveredAttachment}, []string{"a-covered"})
	if err := verifier.AddMessage(traceCovered); err != nil {
		return nil, err
	}

	traceOpaque := SealOpaque("trace-opaque", "alice@example.com", validCert.Digest, 100, "hello\nopaque!")
	if err := verifier.AddMessage(traceOpaque); err != nil {
		return nil, err
	}

	uncoveredCovered := task.MailPart{PartID: "a-covered", ContentType: "application/octet-stream", TransferEncoding: "7bit", Body: []byte("covered-1")}
	uncoveredExtra := task.MailPart{PartID: "a-extra", ContentType: "application/octet-stream", TransferEncoding: "7bit", Body: []byte("extra")}
	traceUncovered := SealMultipart("trace-uncovered", "alice@example.com", validCert.Digest, "b1", 100,
		coveredSigned, []task.MailPart{uncoveredCovered}, []string{"a-covered"})
	traceUncovered.Attachments = append(traceUncovered.Attachments, uncoveredExtra)
	if err := verifier.AddMessage(traceUncovered); err != nil {
		return nil, err
	}

	boundaryBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: []byte("boundary-000")}
	traceBoundary := SealMultipart("trace-boundary", "alice@example.com", validCert.Digest, "b1", 100, boundaryBody, nil, nil)
	traceBoundary.Boundary = "b1-x"
	if err := verifier.AddMessage(traceBoundary); err != nil {
		return nil, err
	}

	encodingBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: []byte("encoding-000")}
	traceEncoding := SealMultipart("trace-encoding", "alice@example.com", validCert.Digest, "b1", 100, encodingBody, nil, nil)
	traceEncoding.Signature.DeclaredEncoding = "8bit"
	if err := verifier.AddMessage(traceEncoding); err != nil {
		return nil, err
	}

	revokedAfterBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: []byte("revoked-after-signing-body\n")}
	traceRevokedAfter := SealMultipart("trace-revoked-after", "alice@example.com", revokedAfterCert.Digest, "b1", 100,
		revokedAfterBody, nil, nil)
	if err := verifier.AddMessage(traceRevokedAfter); err != nil {
		return nil, err
	}

	revokedBeforeBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: append(bytes.Repeat([]byte("r"), 23), '\n')}
	traceRevokedBefore := SealMultipart("trace-revoked-before", "alice@example.com", revokedBeforeCert.Digest, "b1", 350,
		revokedBeforeBody, nil, nil)
	if err := verifier.AddMessage(traceRevokedBefore); err != nil {
		return nil, err
	}

	expiredBody := task.MailPart{PartID: "s1", ContentType: "text/plain", TransferEncoding: "7bit", Body: append(bytes.Repeat([]byte("e"), 31), '\n')}
	traceExpired := SealMultipart("trace-expired", "alice@example.com", expiredCert.Digest, "b1", 200,
		expiredBody, nil, nil)
	if err := verifier.AddMessage(traceExpired); err != nil {
		return nil, err
	}

	examples := make([]TraceExample, 0, 10)
	record := func(name, group, messageID, want string) TraceExample {
		result, trace, err := verifier.VerifyWithTrace(messageID)
		example := TraceExample{
			Name:      name,
			Group:     group,
			MessageID: messageID,
			Want:      want,
			Error:     traceErrorString(err),
			Result:    traceResultValue(result, err),
			Trace:     trace,
		}
		examples = append(examples, example)
		return example
	}

	record("multipart_valid", "positive", "trace-valid", "")
	record("covered_attachment_valid", "positive", "trace-covered", "")
	record("opaque_valid", "positive", "trace-opaque", "")
	record("uncovered_extra_attachment", "coverage", "trace-uncovered", task.ErrUncoveredAttachment.Error())
	record("boundary_one_char_change", "envelope", "trace-boundary", task.ErrEnvelopeMismatch.Error())
	record("encoding_one_char_change", "envelope", "trace-encoding", task.ErrEnvelopeMismatch.Error())
	record("revoked_after_signing_historical", "time", "trace-revoked-after", "")
	record("revoked_before_signing", "time", "trace-revoked-before", task.ErrCertificateRevoked.Error())
	record("expired_at_signing", "time", "trace-expired", task.ErrCertificateInvalid.Error())
	record("same_key_second_verification_cache_hit", "cache", "trace-valid", "")
	return examples, nil
}

// WriteTraceJSONL writes one trace example per JSON line.
func WriteTraceJSONL(path string, examples []TraceExample) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false)
	for _, example := range examples {
		if err := encoder.Encode(example); err != nil {
			return err
		}
	}
	return nil
}
