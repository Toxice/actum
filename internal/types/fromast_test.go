package types_test

// External: the parser imports types, so these tests cannot sit inside the package.

import (
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/parser"
	"github.com/toxice/ostio-cli/internal/types"
)

func parseType(t *testing.T, src string) ast.TypeExpr {
	t.Helper()
	f, err := parser.Parse("t.act", []byte("type X = "+src+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return f.Types[0].Type
}

func TestFromAST(t *testing.T) {
	row := &types.Record{Fields: []types.Field{{Name: "a", T: types.Int}}}
	named := map[string]types.Type{"Row": row}
	cases := []struct{ src, want string }{
		{"str", "str"}, {"duration", "duration"}, {"secret", "secret"}, {"null", "null"}, {"any", "any"},
		{"list<Row>", "list<{a: int}>"}, {"map<int?>", "map<int?>"},
		{`{title: str "Note title", n: int?}`, "{title: str, n: int?}"},
		{`"draft" | "done"`, `"draft" | "done"`}, {`("a" | "b")?`, `("a" | "b")?`},
		{"Row", "{a: int}"},
	}
	for _, c := range cases {
		got, err := types.FromAST(parseType(t, c.src), named)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		if got.String() != c.want {
			t.Errorf("%s: got %s want %s", c.src, got, c.want)
		}
	}
	got, _ := types.FromAST(parseType(t, `{title: str "Note title", n: int?}`), nil)
	r := got.(*types.Record)
	if r.Fields[0].Desc != "Note title" || r.Fields[0].Optional || !r.Fields[1].Optional {
		t.Fatalf("fields %+v", r.Fields)
	}
}

func TestFromASTUnknownName(t *testing.T) {
	row := &types.Record{Fields: []types.Field{{Name: "a", T: types.Int}}}
	named := map[string]types.Type{"Row": row}
	_, err := types.FromAST(parseType(t, "list<Rwo>"), named)
	if err == nil || err.Code != "unknown_name" || err.Where != (errs.Pos{File: "t.act", Line: 1, Col: 15}).String() {
		t.Fatalf("got %+v", err)
	}
	if want := `did you mean "Row"?`; !strings.Contains(err.Fix, want) {
		t.Fatalf("fix %q lacks %q", err.Fix, want)
	}
	_, err = types.FromAST(parseType(t, "Zzzzzz"), named)
	if err == nil || err.Fix == "" || strings.Contains(err.Fix, "did you mean") {
		t.Fatalf("far name: %+v", err)
	}
	_, err = types.FromAST(parseType(t, "Strr"), nil)
	if err == nil || !strings.Contains(err.Fix, "did you mean") {
		t.Fatalf("builtin hint: %+v", err)
	}
}
