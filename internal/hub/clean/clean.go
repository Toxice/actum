// Package clean makes a text of someone else safe to print in a terminal.
package clean

import (
	"regexp"
	"strings"
	"unicode"
)

const rtlNotice = "(contains right-to-left text; open Ostio to read it)"

// escapes is every whole escape sequence: CSI, OSC and the other strings, then what is left of ESC with its byte.
var escapes = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]` +
	`|(?:\x1b\]|\x{9d})[^\x07\x1b\x{9c}]*(?:\x07|\x1b\\|\x{9c})` +
	`|(?:\x1b[PX^_]|[\x{90}\x{98}\x{9e}\x{9f}])[^\x1b\x{9c}]*(?:\x1b\\|\x{9c})` +
	`|\x1b[ #()*+][0-~]|\x1b[0-~]?`)

var breaks = regexp.MustCompile(`[\t\n\v\f\r\x{85}\x{2028}\x{2029}]+`)

// Text makes a text of someone else safe to draw: no escape sequence, control or invisible character, and one
// line. Text containing right-to-left scripts is replaced as a whole because terminals misorder bidi runs.
func Text(s string) string {
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	in := []rune(breaks.ReplaceAllString(s, " "))
	out := make([]rune, 0, len(in))
	for i, r := range in {
		switch {
		case isRTL(r):
			return rtlNotice
		case r == '\u200d' && i > 0 && i+1 < len(in) && emoji(in[i-1]) && emoji(in[i+1]):
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

// isRTL reports whether r belongs to a right-to-left script that terminals do not reliably shape or reorder.
func isRTL(r rune) bool {
	return unicode.In(r,
		unicode.Hebrew,
		unicode.Arabic,
		unicode.Syriac,
		unicode.Thaana,
		unicode.Nko,
		unicode.Mandaic,
		unicode.Samaritan,
		unicode.Adlam,
	)
}

// emoji says whether r can stand beside the joiner of an emoji: a picture, a skin tone or U+FE0F.
func emoji(r rune) bool { return unicode.IsSymbol(r) || r == '\ufe0f' }
