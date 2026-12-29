package check

import (
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/types"
)

// Closest returns the candidate nearest to name (edit distance 2 or less), or "". It is types.Closest, kept
// here so the checker has one place to ask.
func Closest(name string, candidates []string) string { return types.Closest(name, candidates) }

// didYouMean builds the fix of an unknown name: the closest candidate when there is one, then rest.
func didYouMean(name string, cands []string, rest string) string {
	slices.Sort(cands)
	if c := Closest(name, cands); c != "" {
		return "did you mean " + c + "? " + rest
	}
	return rest
}

func snakeize(s string) string {
	var out strings.Builder
	last := '_'
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			if last != '_' {
				out.WriteByte('_')
			}
			r += 32
		case r == '-' || r == ' ' || r == '_':
			if last == '_' {
				continue
			}
			r = '_'
		}
		out.WriteRune(r)
		last = r
	}
	return strings.TrimSuffix(out.String(), "_")
}

func pascalize(s string) string {
	up, out := true, []rune{}
	for _, r := range s {
		if r == '_' || r == '-' {
			up = true
			continue
		}
		if up && r >= 'a' && r <= 'z' {
			r -= 32
		}
		up = false
		out = append(out, r)
	}
	return string(out)
}

func upperize(s string) string { return strings.ToUpper(snakeize(s)) }
