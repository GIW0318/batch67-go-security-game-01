package task

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	otpCodecVersion     byte = 1
	otpNonceSize             = 12
	otpGCMTagSize            = 16
	maxIdentifierLength      = 4096
	maxOTPStringLength       = 128 << 10
)

var ErrInvalidOtpEncoding = errors.New("invalid OTP encoding")

func newOTPAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRegistration, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRegistration, err)
	}
	return aead, nil
}

func appendUint16(buffer []byte, value int) ([]byte, error) {
	if value < 0 || value > 0xffff {
		return nil, ErrInvalidOtpEncoding
	}
	return binary.BigEndian.AppendUint16(buffer, uint16(value)), nil
}

func encodeOTPPayload(payload OtpPayload) ([]byte, error) {
	if payload.PublicID == "" || payload.PrivateID == "" {
		return nil, ErrInvalidRegistration
	}
	if len(payload.PublicID) > maxIdentifierLength || len(payload.PrivateID) > maxIdentifierLength {
		return nil, ErrInvalidOtpEncoding
	}

	buffer := make([]byte, 0, 1+2+len(payload.PublicID)+2+len(payload.PrivateID)+24)
	buffer = append(buffer, otpCodecVersion)

	var err error
	if buffer, err = appendUint16(buffer, len(payload.PublicID)); err != nil {
		return nil, err
	}
	buffer = append(buffer, payload.PublicID...)
	if buffer, err = appendUint16(buffer, len(payload.PrivateID)); err != nil {
		return nil, err
	}
	buffer = append(buffer, payload.PrivateID...)
	buffer = binary.BigEndian.AppendUint64(buffer, uint64(payload.Counter))
	buffer = binary.BigEndian.AppendUint64(buffer, uint64(payload.Timestamp))
	buffer = binary.BigEndian.AppendUint64(buffer, uint64(payload.SessionCounter))
	return buffer, nil
}

func decodeOTPPayload(data []byte) (OtpPayload, error) {
	minimumLength := 1 + 2 + 2 + 24
	if len(data) < minimumLength || data[0] != otpCodecVersion {
		return OtpPayload{}, ErrInvalidOtpEncoding
	}

	position := 1
	readUint16 := func() (int, error) {
		if position+2 > len(data) {
			return 0, ErrInvalidOtpEncoding
		}
		value := int(binary.BigEndian.Uint16(data[position : position+2]))
		position += 2
		return value, nil
	}
	readString := func() (string, error) {
		length, err := readUint16()
		if err != nil || length > maxIdentifierLength || position+length > len(data) {
			return "", ErrInvalidOtpEncoding
		}
		value := string(data[position : position+length])
		position += length
		return value, nil
	}
	readInt64 := func() (int, error) {
		if position+8 > len(data) {
			return 0, ErrInvalidOtpEncoding
		}
		value := int(int64(binary.BigEndian.Uint64(data[position : position+8])))
		position += 8
		return value, nil
	}

	publicID, err := readString()
	if err != nil {
		return OtpPayload{}, err
	}
	privateID, err := readString()
	if err != nil {
		return OtpPayload{}, err
	}
	counter, err := readInt64()
	if err != nil {
		return OtpPayload{}, err
	}
	timestamp, err := readInt64()
	if err != nil {
		return OtpPayload{}, err
	}
	sessionCounter, err := readInt64()
	if err != nil || position != len(data) {
		return OtpPayload{}, ErrInvalidOtpEncoding
	}

	return OtpPayload{
		PublicID:       publicID,
		PrivateID:      privateID,
		Counter:        counter,
		Timestamp:      timestamp,
		SessionCounter: sessionCounter,
	}, nil
}

// SealOtp builds one authenticated OTP envelope from a token key and payload.
// The supplied nonce is the AES-GCM nonce and is carried in the envelope.
func SealOtp(key []byte, payload OtpPayload, nonce []byte) (string, error) {
	aead, err := newOTPAEAD(key)
	if err != nil {
		return "", err
	}
	if len(nonce) != aead.NonceSize() {
		return "", fmt.Errorf("%w: nonce length = %d, want %d", ErrInvalidOtpEncoding, len(nonce), aead.NonceSize())
	}
	plaintext, err := encodeOTPPayload(payload)
	if err != nil {
		return "", err
	}
	sealed := aead.Seal(nil, nonce, plaintext, nil)
	envelope := make([]byte, 0, len(nonce)+len(sealed))
	envelope = append(envelope, nonce...)
	envelope = append(envelope, sealed...)
	return payload.PublicID + "." + base64.RawURLEncoding.EncodeToString(envelope), nil
}

func parseOTPEnvelope(otp string) (string, []byte, []byte, error) {
	if otp == "" || len(otp) > maxOTPStringLength {
		return "", nil, nil, ErrInvalidOtpEncoding
	}
	dot := strings.IndexByte(otp, '.')
	if dot <= 0 || dot == len(otp)-1 {
		publicID := ""
		if dot > 0 {
			publicID = otp[:dot]
		}
		return publicID, nil, nil, ErrInvalidOtpEncoding
	}

	publicID := otp[:dot]
	encoded := otp[dot+1:]
	envelope, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(envelope) < otpNonceSize+otpGCMTagSize {
		return publicID, nil, nil, ErrInvalidOtpEncoding
	}

	nonce := envelope[:otpNonceSize]
	sealed := envelope[otpNonceSize:]
	return publicID, nonce, sealed, nil
}

func openOTPEnvelope(aead cipher.AEAD, nonce, sealed []byte) (OtpPayload, error) {
	plaintext, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return OtpPayload{}, err
	}
	return decodeOTPPayload(plaintext)
}
