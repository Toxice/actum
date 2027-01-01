package a2a

// A request must read one way only. A gateway that checks what is sent to an agent may take the first of two
// equal keys, or see no "message" in "Message", where Go takes the last and ignores case.

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
)

// words are the names of the protocol's own fields, each under its folded form.
var words = func() map[string]string {
	m := map[string]string{}
	for _, w := range []string{"jsonrpc", "id", "method", "params", "message", "messageId", "role", "kind", "contextId", "taskId",
		"parts", "content", "text", "raw", "url", "data", "file", "mediaType", "metadata", "filename"} {
		m[fold(w)] = w
	}
	return m
}()

// fold gives two keys the same form exactly when strings.EqualFold does, so that a map can find them.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, s)
}

// OneReading reports that no object of the valid JSON b has a key twice, and that no protocol field is written
// in another case. Under data and metadata the keys are the caller's own, so there only a true repeat counts.
func OneReading(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func(own bool, depth int) bool
	value = func(own bool, depth int) bool {
		t, err := dec.Token()
		if err != nil || depth > 1000 {
			return false
		}
		switch t {
		case json.Delim('['):
			for dec.More() {
				if !value(own, depth+1) {
					return false
				}
			}
		case json.Delim('{'):
			seen := map[string]bool{}
			envelope := map[string]bool{} // the folded keys
			for dec.More() {
				k, err := dec.Token()
				key, ok := k.(string)
				if err != nil || !ok || seen[key] {
					return false
				}
				seen[key] = true
				if !own {
					folded := fold(key)
					if w, ok := words[folded]; envelope[folded] || ok && w != key {
						return false
					}
					envelope[folded] = true
				}
				if !value(own || key == "data" || key == "metadata", depth+1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = dec.Token() // the closing bracket
		return err == nil
	}
	return value(false, 0)
}
