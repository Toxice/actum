package interp

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// A secret with characters that JSON escapes must stay hidden however often it was encoded, with or without
// HTML escaping, and after Go quoting.
func TestScrubRepeatedEscaping(t *testing.T) {
	const secret = `zz9&<>"\9qq`
	rt := &Runtime{Secrets: map[string]string{"A": secret}}
	enc := func(s string, html bool) string {
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(html)
		_ = e.Encode(s)
		return strings.TrimSpace(b.String())
	}
	forms := []string{secret, strconv.Quote(secret)}
	for level := 0; level <= 5; level++ {
		var next []string
		for _, f := range forms {
			if out := rt.ScrubText(f); strings.Contains(out, "zz9") || strings.Contains(out, "9qq") {
				t.Fatalf("level %d leaks: %s -> %s", level, f, out)
			}
			next = append(next, enc(f, true), enc(f, false))
		}
		forms = next
	}
}
