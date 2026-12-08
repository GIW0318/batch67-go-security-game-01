package smimeaccept

import (
	"fmt"

	task "gsb/batch67-go-safety-auth-08"
)

// SealMultipart signs the canonical signed body and declared attachment bodies
// using the same public digest rule as the repository's visible test helpers.
func SealMultipart(messageID, from, signer, boundary string, signedAt int64, signed task.MailPart, attachments []task.MailPart, coveredIDs []string) task.SignedMessage {
	signedCanonical, err := task.Canonicalize(task.CanonicalizationCRLF, signed.Body)
	if err != nil {
		panic(err)
	}

	coveredBodies := make([][]byte, 0, len(coveredIDs))
	for _, partID := range coveredIDs {
		found := false
		for _, attachment := range attachments {
			if attachment.PartID != partID {
				continue
			}
			canonical, err := task.Canonicalize(task.CanonicalizationCRLF, attachment.Body)
			if err != nil {
				panic(err)
			}
			coveredBodies = append(coveredBodies, canonical)
			found = true
			break
		}
		if !found {
			panic(fmt.Sprintf("covered part %q is missing", partID))
		}
	}

	digest := task.SignatureDigest(signedCanonical, coveredBodies...)
	return task.SignedMessage{
		MessageID:   messageID,
		From:        from,
		Envelope:    task.EnvelopeMultipartSigned,
		Boundary:    boundary,
		Depth:       1,
		SignedPart:  signed,
		Attachments: attachments,
		Signature: task.SignatureInfo{
			DeclaredBoundary:    boundary,
			DeclaredContentType: signed.ContentType,
			DeclaredEncoding:    signed.TransferEncoding,
			Canonicalization:    task.CanonicalizationCRLF,
			SignedDigest:        digest,
			SignerCertificate:   signer,
			SignedAt:            signedAt,
			TimestampPresent:    true,
			CoveredParts:        append([]string(nil), coveredIDs...),
		},
	}
}

// SealOpaque signs the canonical enclosed content of an opaque PKCS7 envelope.
func SealOpaque(messageID, from, signer string, signedAt int64, body string) task.SignedMessage {
	canonical, err := task.Canonicalize(task.CanonicalizationCRLF, []byte(body))
	if err != nil {
		panic(err)
	}
	digest := task.SignatureDigest(canonical)
	return task.SignedMessage{
		MessageID: messageID,
		From:      from,
		Envelope:  task.EnvelopePkcs7Mime,
		Opaque: &task.OpaquePart{
			InnerContentType: "text/plain",
			InnerEncoding:    "7bit",
			EnclosedBody:     []byte(body),
		},
		Signature: task.SignatureInfo{
			DeclaredContentType: "text/plain",
			DeclaredEncoding:    "7bit",
			Canonicalization:    task.CanonicalizationCRLF,
			SignedDigest:        digest,
			SignerCertificate:   signer,
			SignedAt:            signedAt,
			TimestampPresent:    true,
		},
	}
}

func EmailCert(digest string) task.Certificate {
	return task.Certificate{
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

func KnownStatus(digest string, revokedAt int64) task.CertificateStatus {
	return task.CertificateStatus{Digest: digest, RevokedAt: revokedAt, Known: true}
}

func acceptanceConfig() task.VerifyConfig {
	return task.VerifyConfig{
		MaxDepth:       64,
		MaxParts:       256,
		MaxPartBytes:   1 << 20,
		MaxChainLength: 16,
	}
}
