package task

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxVerdictCacheEntries = 4096

var canonicalScriptOrder = []string{
	"Latin", "Cyrillic", "Greek", "Han", "Arabic", "Hebrew", "Armenian",
	"Georgian", "Hangul", "Hiragana", "Katakana", "Thai", "Devanagari",
	"Bengali", "Tamil", "Telugu", "Kannada", "Malayalam", "Gujarati",
	"Gurmukhi", "Oriya", "Sinhala", "Myanmar", "Khmer", "Lao", "Tibetan",
	"Syriac", "Thaana", "Ethiopic", "Cherokee", "Canadian_Aboriginal",
	"Ojibwa", "Inuktitut", "Yi", "Bopomofo",
}

var scriptTables = []struct {
	name  string
	table *unicode.RangeTable
}{
	{"Latin", unicode.Latin},
	{"Cyrillic", unicode.Cyrillic},
	{"Greek", unicode.Greek},
	{"Han", unicode.Han},
	{"Arabic", unicode.Arabic},
	{"Hebrew", unicode.Hebrew},
	{"Armenian", unicode.Armenian},
	{"Georgian", unicode.Georgian},
	{"Hangul", unicode.Hangul},
	{"Hiragana", unicode.Hiragana},
	{"Katakana", unicode.Katakana},
	{"Thai", unicode.Thai},
	{"Devanagari", unicode.Devanagari},
	{"Bengali", unicode.Bengali},
	{"Tamil", unicode.Tamil},
	{"Telugu", unicode.Telugu},
	{"Kannada", unicode.Kannada},
	{"Malayalam", unicode.Malayalam},
	{"Gujarati", unicode.Gujarati},
	{"Gurmukhi", unicode.Gurmukhi},
	{"Oriya", unicode.Oriya},
	{"Sinhala", unicode.Sinhala},
	{"Myanmar", unicode.Myanmar},
	{"Khmer", unicode.Khmer},
	{"Lao", unicode.Lao},
	{"Tibetan", unicode.Tibetan},
	{"Syriac", unicode.Syriac},
	{"Thaana", unicode.Thaana},
	{"Ethiopic", unicode.Ethiopic},
	{"Cherokee", unicode.Cherokee},
	{"Canadian_Aboriginal", unicode.Canadian_Aboriginal},
	{"Yi", unicode.Yi},
	{"Bopomofo", unicode.Bopomofo},
}

// latinSkeleton maps visually confusable non-Latin and compatibility
// characters to their Latin skeleton. The mapping is deliberately shape based:
// it is used for approximation, while the script gate decides whether a
// Latin/non-Latin mix is an IDN homograph attack.
var latinSkeleton = map[rune]string{
	// Cyrillic lookalikes.
	'а': "a", 'в': "b", 'е': "e", 'ё': "e", 'к': "k", 'м': "m",
	'н': "h", 'о': "o", 'р': "p", 'с': "c", 'т': "t", 'у': "y",
	'х': "x", 'і': "i", 'ї': "i", 'ј': "j", 'ӏ': "l", 'Ӏ': "l",
	'ԁ': "d", 'ԑ': "e", 'ԛ': "q", 'ԝ': "w", 'ҡ': "q", 'қ': "q",
	'ҟ': "k", 'ҫ': "c", 'һ': "h", 'ә': "a", 'ө': "o", 'ү': "y",
	'ҷ': "j", 'ґ': "g", 'ѓ': "g", 'ҙ': "z", 'ҹ': "ch",
	'ԥ': "p", 'ԣ': "g", 'ԧ': "h", 'ԩ': "h", 'Ա': "a", 'В': "b",
	'Е': "e", 'К': "k", 'М': "m", 'Н': "h", 'О': "o", 'Р': "p",
	'С': "c", 'Т': "t", 'У': "y", 'Х': "x", 'І': "i", 'Ј': "j",
	// Greek lookalikes.
	'α': "a", 'β': "b", 'γ': "y", 'δ': "d", 'ε': "e", 'ζ': "z",
	'η': "n", 'θ': "0", 'ι': "i", 'κ': "k", 'λ': "l", 'μ': "m",
	'ν': "v", 'ξ': "e", 'ο': "o", 'π': "p", 'ρ': "p", 'σ': "o",
	'ς': "s", 'τ': "t", 'υ': "u", 'φ': "f", 'χ': "x", 'ψ': "y",
	'ω': "w", 'Α': "a", 'Β': "b", 'Ε': "e", 'Ζ': "z", 'Η': "n",
	'Ι': "i", 'Κ': "k", 'Λ': "l", 'Μ': "m", 'Ν': "v", 'Ο': "o",
	'Ρ': "p", 'Τ': "t", 'Υ': "u", 'Φ': "f", 'Χ': "x", 'Ψ': "y",
	'Ω': "w",
	// Common compatibility letters and symbols after lowercasing.
	'å': "a", 'ǆ': "d", 'ǉ': "l", 'ǌ': "n",
	'ℎ': "h", 'ℓ': "l", '№': "no",
}

func isInvisibleRune(r rune) bool {
	if unicode.Is(unicode.Cf, r) {
		return true
	}
	// Variation selectors are marked as Mn rather than Cf in some Unicode
	// versions, but are never visible domain content.
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
}

func compatibilityFold(r rune) (string, bool) {
	switch {
	case r >= 0xFF01 && r <= 0xFF5E:
		return string(r - 0xFEE0), true
	case r >= 0x24B6 && r <= 0x24CF:
		return string('A' + (r - 0x24B6)), true
	case r >= 0x24D0 && r <= 0x24E9:
		return string('a' + (r - 0x24D0)), true
	case r == 0xFB00:
		return "ff", true
	case r == 0xFB01:
		return "fi", true
	case r == 0xFB02:
		return "fl", true
	case r == 0xFB03:
		return "ffi", true
	case r == 0xFB04:
		return "ffl", true
	case r == 0xFB05 || r == 0xFB06:
		return "st", true
	case r == 0x212A:
		return "k", true
	case r == 0x2126:
		return "w", true
	default:
		return "", false
	}
}

func normalizeSegment(segment string, maxRunes int) (string, error) {
	if utf8.RuneCountInString(segment) > maxRunes {
		return "", segmentBudgetError(segment, maxRunes)
	}

	var builder strings.Builder
	builder.Grow(len(segment))
	for _, r := range segment {
		if isInvisibleRune(r) {
			continue
		}
		if folded, ok := compatibilityFold(r); ok {
			builder.WriteString(folded)
			continue
		}
		builder.WriteRune(r)
	}
	return strings.ToLower(builder.String()), nil
}

func skeletonOf(normalized string) string {
	var builder strings.Builder
	builder.Grow(len(normalized))
	for _, r := range normalized {
		if skeleton, ok := latinSkeleton[r]; ok {
			builder.WriteString(skeleton)
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func scriptName(r rune) string {
	for _, candidate := range scriptTables {
		if unicode.Is(candidate.table, r) {
			return candidate.name
		}
	}
	return ""
}

func scriptsOf(segment string) []string {
	seen := make(map[string]bool)
	for _, r := range segment {
		if isInvisibleRune(r) {
			continue
		}
		if name := scriptName(r); name != "" {
			seen[name] = true
		}
	}

	scripts := make([]string, 0, len(seen))
	listed := make(map[string]bool)
	unknownScripts := make([]string, 0)
	for _, name := range canonicalScriptOrder {
		if seen[name] {
			scripts = append(scripts, name)
			listed[name] = true
		}
	}
	for name := range seen {
		if !listed[name] {
			unknownScripts = append(unknownScripts, name)
		}
	}
	sort.Strings(unknownScripts)
	scripts = append(scripts, unknownScripts...)
	return scripts
}

func hasLatinAndForeignScript(scripts []string) bool {
	hasLatin := false
	hasForeign := false
	for _, script := range scripts {
		if script == "Latin" {
			hasLatin = true
			continue
		}
		if script != "Common" {
			hasForeign = true
		}
	}
	return hasLatin && hasForeign
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}
