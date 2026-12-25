package look

import (
	"regexp"
	"strings"
	"unicode"
)

const notEnglish = "(not in English, read it on the page)"

// escapes is every whole escape sequence: CSI, OSC and the other strings, then what is left of ESC with its byte.
var escapes = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]` +
	`|(?:\x1b\]|\x{9d})[^\x07\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c})` +
	`|(?:\x1b[PX^_]|[\x{90}\x{98}\x{9e}\x{9f}])[^\x1b\x{9c}]*(?:\x1b\\|\x{9c})` +
	`|\x1b[ #()*+][0-~]|\x1b[0-~]?`)

var breaks = regexp.MustCompile(`[\t\n\v\f\r\x{85}\x{2028}\x{2029}]+`)

// Clean makes a text of someone else safe to draw: no escape sequence, control or invisible character, and one
// line. A text with letters of another script is replaced as a whole, as terminals draw Hebrew backwards.
func Clean(s string) string {
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	in := []rune(breaks.ReplaceAllString(s, " "))
	out := make([]rune, 0, len(in))
	for i, r := range in {
		switch {
		case unicode.Is(unicode.Hebrew, r), unicode.IsLetter(r) && !unicode.In(r, unicode.Latin, unicode.Common):
			return notEnglish
		case r == '\u200d' && i > 0 && i+1 < len(in) && emoji(in[i-1]) && emoji(in[i+1]):
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

// emoji says whether r can stand beside the joiner of an emoji: a picture, a skin tone or U+FE0F.
func emoji(r rune) bool { return unicode.IsSymbol(r) || r == '\ufe0f' }
