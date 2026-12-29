package ast_test

import (
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/parser"
)

func TestWalkReachesEverything(t *testing.T) {
	c, err := parser.ParseChain("t", []byte(`a.f(p: b).header("h", c).when(not d, {k: [e]}, else: g + "{h.len()}").check(int)`))
	if err != nil {
		t.Fatal(err)
	}
	var refs, steps []string
	ast.Walk(c, func(x ast.Expr) {
		switch x := x.(type) {
		case *ast.Ref:
			refs = append(refs, x.Name)
		case *ast.Step:
			steps = append(steps, x.Name)
		}
	})
	if got := strings.Join(refs, " "); got != "a b c d e g h" {
		t.Errorf("refs %q", got)
	}
	if got := strings.Join(steps, " "); got != "f header when len check" {
		t.Errorf("steps %q", got)
	}
}
