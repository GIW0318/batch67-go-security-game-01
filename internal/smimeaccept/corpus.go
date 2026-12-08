package smimeaccept

import (
	"fmt"

	task "gsb/batch67-go-safety-auth-08"
)

// Case is one deterministic sampled mail and its expected verification result.
type Case struct {
	Message    task.SignedMessage
	Cert       task.Certificate
	ExtraCerts []task.Certificate
	Entries    []task.CertificateStatus
	Tick       int64
	Want       error
	WantText   string
	TraceName  string
	TraceGroup string
}

type categorySpec struct {
	name  string
	count int
	build func(int) Case
}

// CountsForTotal allocates the required 4:4:4:2:2 family weights.
func CountsForTotal(total int) [5]int {
	if total <= 0 {
		total = 20000
	}
	weights := [5]int{4, 4, 4, 2, 2}
	counts := [5]int{}
	allocated := 0
	for index, weight := range weights {
		counts[index] = total * weight / 16
		allocated += counts[index]
	}
	for index := 0; allocated < total; index = (index + 1) % len(counts) {
		counts[index]++
		allocated++
	}
	return counts
}

func categorySpecs(counts [5]int) []categorySpec {
	return []categorySpec{
		{name: "coverage_outside_attachment", count: counts[0], build: coverageCase},
		{name: "boundary_mismatch", count: counts[1], build: boundaryCase},
		{name: "encoding_mismatch", count: counts[2], build: encodingCase},
		{name: "revoked_before_signing", count: counts[3], build: revokedBeforeCase},
		{name: "expired_at_signing_current_reissue", count: counts[4], build: expiredAtSigningCase},
	}
}

func changeFirstByte(input string, replacement byte) string {
	if len(input) == 0 {
		return input
	}
	result := []byte(input)
	if result[0] == replacement {
		replacement = 'A'
		if result[0] == replacement {
			replacement = 'Z'
		}
	}
	result[0] = replacement
	return string(result)
}

func coverageCase(index int) Case {
	messageID := fmt.Sprintf("coverage-%05d", index)
	signed := task.MailPart{
		PartID:           "signed",
		ContentType:      "text/plain",
		TransferEncoding: "7bit",
		Body:             []byte(fmt.Sprintf("coverage signed body %05d\n", index)),
	}
	covered := task.MailPart{
		PartID:           "a-covered",
		ContentType:      "application/octet-stream",
		TransferEncoding: "base64",
		Body:             []byte(fmt.Sprintf("covered attachment %05d", index)),
	}
	extra := task.MailPart{
		PartID:           "a-extra",
		ContentType:      "application/octet-stream",
		TransferEncoding: "base64",
		Body:             []byte(fmt.Sprintf("extra attachment %05d", index)),
	}
	message := SealMultipart(messageID, "alice@example.com", "cert-coverage", "coverage-boundary", 100,
		signed, []task.MailPart{covered}, []string{"a-covered"})
	message.Attachments = append(message.Attachments, extra)
	cert := EmailCert("cert-coverage")
	return Case{
		Message:    message,
		Cert:       cert,
		Entries:    []task.CertificateStatus{KnownStatus(cert.Digest, 0)},
		Tick:       400,
		Want:       task.ErrUncoveredAttachment,
		WantText:   task.ErrUncoveredAttachment.Error(),
		TraceName:  "coverage_outside_attachment",
		TraceGroup: "coverage",
	}
}

func boundaryCase(index int) Case {
	messageID := fmt.Sprintf("boundary-%05d", index)
	boundary := fmt.Sprintf("boundary-%05d", index)
	signed := task.MailPart{
		PartID:           "s1",
		ContentType:      "text/plain",
		TransferEncoding: "7bit",
		Body:             []byte(fmt.Sprintf("boundary body %05d", index)),
	}
	message := SealMultipart(messageID, "alice@example.com", "cert-boundary", boundary, 100,
		signed, nil, nil)
	if index%2 == 0 {
		message.Signature.DeclaredBoundary = changeFirstByte(boundary, 'B')
	} else {
		message.Boundary = changeFirstByte(boundary, 'B')
	}
	cert := EmailCert("cert-boundary")
	return Case{
		Message:    message,
		Cert:       cert,
		Entries:    []task.CertificateStatus{KnownStatus(cert.Digest, 0)},
		Tick:       400,
		Want:       task.ErrEnvelopeMismatch,
		WantText:   task.ErrEnvelopeMismatch.Error(),
		TraceName:  "boundary_one_char_change",
		TraceGroup: "envelope",
	}
}

func encodingCase(index int) Case {
	messageID := fmt.Sprintf("encoding-%05d", index)
	actualEncoding := "7bit"
	declaredEncoding := "8bit"
	if index%2 == 1 {
		actualEncoding = "base64"
		declaredEncoding = "base65"
	}
	signed := task.MailPart{
		PartID:           "s1",
		ContentType:      "text/plain",
		TransferEncoding: actualEncoding,
		Body:             []byte(fmt.Sprintf("encoding body %05d", index)),
	}
	message := SealMultipart(messageID, "alice@example.com", "cert-encoding", "encoding-boundary", 100,
		signed, nil, nil)
	message.Signature.DeclaredEncoding = declaredEncoding
	cert := EmailCert("cert-encoding")
	return Case{
		Message:    message,
		Cert:       cert,
		Entries:    []task.CertificateStatus{KnownStatus(cert.Digest, 0)},
		Tick:       400,
		Want:       task.ErrEnvelopeMismatch,
		WantText:   task.ErrEnvelopeMismatch.Error(),
		TraceName:  "encoding_one_char_change",
		TraceGroup: "envelope",
	}
}

func revokedBeforeCase(index int) Case {
	messageID := fmt.Sprintf("revoked-before-%05d", index)
	certDigest := fmt.Sprintf("c-revoke-%05d", index)
	signedAt := int64(350 + index%40)
	revokedAt := int64(300 + index%30)
	signed := task.MailPart{
		PartID:           "s1",
		ContentType:      "text/plain",
		TransferEncoding: "7bit",
		Body:             []byte(fmt.Sprintf("revoked before signing %05d\n", index)),
	}
	message := SealMultipart(messageID, "alice@example.com", certDigest, "revoked-boundary", signedAt,
		signed, nil, nil)
	cert := EmailCert(certDigest)
	return Case{
		Message:    message,
		Cert:       cert,
		Entries:    []task.CertificateStatus{KnownStatus(certDigest, revokedAt)},
		Tick:       400,
		Want:       task.ErrCertificateRevoked,
		WantText:   task.ErrCertificateRevoked.Error(),
		TraceName:  "revoked_before_signing",
		TraceGroup: "time",
	}
}

func expiredAtSigningCase(index int) Case {
	messageID := fmt.Sprintf("expired-signing-%05d", index)
	oldDigest := fmt.Sprintf("c-expired-old-%05d", index)
	renewedDigest := fmt.Sprintf("c-renewed-current-%05d", index)
	oldCert := EmailCert(oldDigest)
	oldCert.NotAfter = 100
	renewedCert := EmailCert(renewedDigest)
	renewedCert.NotAfter = 2000
	signedAt := int64(200 + index%50)
	signed := task.MailPart{
		PartID:           "s1",
		ContentType:      "text/plain",
		TransferEncoding: "7bit",
		Body:             []byte(fmt.Sprintf("expired at signing %05d\n", index)),
	}
	message := SealMultipart(messageID, "alice@example.com", oldDigest, "expired-boundary", signedAt,
		signed, nil, nil)
	return Case{
		Message:    message,
		Cert:       oldCert,
		ExtraCerts: []task.Certificate{renewedCert},
		Entries: []task.CertificateStatus{
			KnownStatus(oldDigest, 0),
			KnownStatus(renewedDigest, 0),
		},
		Tick:       400,
		Want:       task.ErrCertificateInvalid,
		WantText:   task.ErrCertificateInvalid.Error(),
		TraceName:  "expired_at_signing_current_reissue",
		TraceGroup: "time",
	}
}
