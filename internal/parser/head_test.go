package parser

import "testing"

// or(...) and a negative number may start a chain, as design 5.3 allows (L10).
func TestOrAndNegativeNumbersStartAChain(t *testing.T) {
	for _, src := range []string{
		`input.xs.map(or("none"))`, `or(1)`, `-1`, `-1.5`, `then(-5.text())`, `-5.text()`, `a or (b)`, `x.filter(_ > -1).or([])`,
	} {
		if _, err := parseExpr(src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
		file := "script \"s\" { do { " + src + " } }"
		if src != `a or (b)` {
			if _, err := Parse("t.act", []byte(file)); err != nil {
				t.Errorf("%s: %v", file, err)
			}
		}
	}
}
