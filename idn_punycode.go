package task

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	punyBase        int32 = 36
	punyDamp        int32 = 700
	punyInitialBias int32 = 72
	punyInitialN    int32 = 128
	punySkew        int32 = 38
	punyTMax        int32 = 26
	punyTMin        int32 = 1
)

var errPunycodeInvalid = errors.New("invalid punycode label")

func decodePunyDigit(value byte) (int32, bool) {
	switch {
	case value >= '0' && value <= '9':
		return int32(value-'0') + 26, true
	case value >= 'A' && value <= 'Z':
		return int32(value - 'A'), true
	case value >= 'a' && value <= 'z':
		return int32(value - 'a'), true
	default:
		return 0, false
	}
}

func encodePunyDigit(digit int32) byte {
	switch {
	case digit >= 0 && digit < 26:
		return byte(digit + 'a')
	case digit >= 26 && digit < 36:
		return byte(digit - 26 + '0')
	default:
		panic("invalid punycode digit")
	}
}

func adaptPunyBias(delta, numPoints int32, firstTime bool) int32 {
	if firstTime {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints

	k := int32(0)
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + (punyBase-punyTMin+1)*delta/(delta+punySkew)
}

// decodePunycode decodes the payload following the "xn--" ACE prefix.
func decodePunycode(encoded string) (string, error) {
	if encoded == "" {
		return "", errPunycodeInvalid
	}

	pos := 1 + strings.LastIndexByte(encoded, '-')
	if pos == 1 {
		return "", errPunycodeInvalid
	}
	if pos == len(encoded) {
		return encoded[:len(encoded)-1], nil
	}

	output := make([]rune, 0, len(encoded))
	if pos != 0 {
		for _, r := range encoded[:pos-1] {
			if r > utf8.MaxRune {
				return "", errPunycodeInvalid
			}
			output = append(output, r)
		}
	}

	n, i, bias := punyInitialN, int32(0), punyInitialBias
	for pos < len(encoded) {
		oldI := i
		weight := int32(1)

		for k := punyBase; ; k += punyBase {
			if pos == len(encoded) {
				return "", errPunycodeInvalid
			}
			digit, ok := decodePunyDigit(encoded[pos])
			if !ok {
				return "", errPunycodeInvalid
			}
			pos++

			i += digit * weight
			if i < 0 {
				return "", errPunycodeInvalid
			}

			threshold := k - bias
			if threshold < punyTMin {
				threshold = punyTMin
			} else if threshold > punyTMax {
				threshold = punyTMax
			}
			if digit < threshold {
				break
			}

			weight *= punyBase - threshold
			if weight >= math.MaxInt32/punyBase {
				return "", errPunycodeInvalid
			}
		}

		pointCount := int32(len(output) + 1)
		bias = adaptPunyBias(i-oldI, pointCount, oldI == 0)
		n += i / pointCount
		i %= pointCount
		if n < 0 || n > utf8.MaxRune || len(output) >= 1024 {
			return "", errPunycodeInvalid
		}

		output = append(output, 0)
		copy(output[i+1:], output[i:])
		output[i] = rune(n)
		i++
	}

	return string(output), nil
}

// encodePunycodePayload encodes a Unicode label without the ACE prefix.
func encodePunycodePayload(input string) string {
	output := make([]byte, 0, 2*len(input))
	delta, n, bias := int32(0), punyInitialN, punyInitialBias
	basicCount, remaining := int32(0), int32(0)

	for _, r := range input {
		if r < 0x80 {
			basicCount++
			output = append(output, byte(r))
		} else {
			remaining++
		}
	}

	h := basicCount
	if basicCount > 0 {
		output = append(output, '-')
	}

	for remaining != 0 {
		minimum := int32(math.MaxInt32)
		for _, r := range input {
			if r >= n && r < minimum {
				minimum = r
			}
		}

		delta += (minimum - n) * (h + 1)
		n = minimum

		for _, r := range input {
			if r < n {
				delta++
				continue
			}
			if r > n {
				continue
			}

			q := delta
			for k := punyBase; ; k += punyBase {
				threshold := k - bias
				if threshold < punyTMin {
					threshold = punyTMin
				} else if threshold > punyTMax {
					threshold = punyTMax
				}
				if q < threshold {
					break
				}
				output = append(output, encodePunyDigit(threshold+(q-threshold)%(punyBase-threshold)))
				q = (q - threshold) / (punyBase - threshold)
			}
			output = append(output, encodePunyDigit(q))

			bias = adaptPunyBias(delta, h+1, h == basicCount)
			delta = 0
			h++
			remaining--
		}
		delta++
		n++
	}

	return string(output)
}

func isACEPrefix(label string) bool {
	return len(label) >= 4 && strings.EqualFold(label[:4], "xn--")
}

func verifyPunycodeLabel(raw string) (decoded string, canonical string, err error) {
	if !isACEPrefix(raw) {
		return "", "", fmt.Errorf("%w: missing xn-- prefix", ErrPunycodeRoundTrip)
	}

	canonical = strings.ToLower(raw)
	payload := canonical[4:]
	if payload == "" {
		return "", "", fmt.Errorf("%w: empty punycode payload", ErrPunycodeRoundTrip)
	}

	decoded, decodeErr := decodePunycode(payload)
	if decodeErr != nil {
		return "", "", fmt.Errorf("%w: decode failed: %v", ErrPunycodeRoundTrip, decodeErr)
	}

	reencoded := encodePunycodePayload(decoded)
	if reencoded != payload {
		return "", "", fmt.Errorf("%w: canonical encoding %q does not match label %q", ErrPunycodeRoundTrip, reencoded, payload)
	}
	return decoded, canonical, nil
}
