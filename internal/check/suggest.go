package check

import (
	"sort"
	"strings"

	"github.com/toxice/actum/internal/types"
)

// Closest returns the candidate nearest to name (edit distance 2 or less), or "". It is types.Closest, kept
// here so the checker has one place to ask.
func Closest(name string, candidates []string) string { return types.Closest(name, candidates) }

// didYouMean builds the fix of an unknown name: the closest candidate when there is one, then what exists.
func didYouMean(name string, cands []string, what string) string {
	cands = uniqSorted(cands)
	var fix string
	if c := Closest(name, cands); c != "" {
		fix = "did you mean '" + c + "'? "
	}
	switch {
	case len(cands) == 0:
		return strings.TrimSpace(fix + "declare it first")
	case len(cands) > 14:
		cands = append(cands[:14:14], "...")
	}
	return fix + what + ": " + strings.Join(cands, ", ")
}

func uniqSorted(xs []string) []string {
	m := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !m[x] {
			m[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
