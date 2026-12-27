package look

import "testing"

func TestClean(t *testing.T) {
	const rtl = "(contains right-to-left text; open the web UI to read it)"
	for in, want := range map[string]string{
		"plain text, 42 + 3 € ok":         "plain text, 42 + 3 € ok",
		"café Łódź 🎉 👨\u200d👩\u200d👧 ❤️":  "café Łódź 🎉 👨\u200d👩\u200d👧 ❤️",
		"latency 42 μs, α=0.05":           "latency 42 μs, α=0.05",
		"привет":                          "привет",
		"你好":                              "你好",
		"\x1b[2J\x1b[31mred\x1b[0m":       "red",
		"\u009b31mred":                    "red",
		"\x1b]0;title\x07a":               "a",
		"\x1b]8;;http://x\x1b\\link":      "link",
		"\u009d0;title\u009ca":            "a",
		"\x1bPdata\x1b\\a":                "a",
		"a\x1b":                           "a",
		"\x1b(Ba\x1bcb":                   "ab",
		"a\x00\x07\b\x7f\u0090b":          "ab",
		"a\u202eb\u2066c\u2069\u200ed":    "abcd",
		"a\u200bb\u200dc\ufeffd\u00ade":   "abcde",
		"one\r\ntwo\n\n\tthree\u2028four": "one two three four",
		"bad\xff\xfeutf8":                 "badutf8",
		"hello שלום":                      rtl,
		"דנה":                             rtl,
		"a \u05be b":                      rtl,
		"مرحبا":                           rtl,
		"123 - !?":                        "123 - !?",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}
