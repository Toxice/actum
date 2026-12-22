package types

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/v1/parser"
)

func js(t *testing.T, ty Type) string {
	t.Helper()
	b, err := json.Marshal(JSONSchema(ty))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSchemaRecord(t *testing.T) {
	rec := &Record{Fields: []Field{
		{Name: "title", T: Str, Desc: "Note title"},
		{Name: "n", T: &Optional{Int}, Optional: true},
	}}
	want := `{"properties":{"n":{"type":["integer","null"]},"title":{"description":"Note title","type":"string"}},"required":["title"],"type":"object"}`
	if got := js(t, rec); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestSchemaShapes(t *testing.T) {
	cases := []struct {
		t    Type
		want string
	}{
		{Any, `{}`},
		{Str, `{"type":"string"}`},
		{Int, `{"type":"integer"}`},
		{Float, `{"type":"number"}`},
		{Bool, `{"type":"boolean"}`},
		{Null, `{"type":"null"}`},
		{Duration, `{"type":"string"}`},
		{&List{Elem: Int}, `{"items":{"type":"integer"},"type":"array"}`},
		{&Map{Elem: Str}, `{"additionalProperties":{"type":"string"},"type":"object"}`},
		{&Enum{Values: []string{"a", "b"}}, `{"enum":["a","b"],"type":"string"}`},
		{&Optional{&Enum{Values: []string{"a"}}}, `{"enum":["a",null],"type":["string","null"]}`},
		{&Optional{Any}, `{}`},
		{&Optional{&Optional{Int}}, `{"type":["integer","null"]}`},
		{&Optional{&List{Elem: Int}}, `{"items":{"type":"integer"},"type":["array","null"]}`},
		{&Record{}, `{"properties":{},"type":"object"}`},
	}
	for _, c := range cases {
		if got := js(t, c.t); got != c.want {
			t.Errorf("%s: got %s want %s", c.t, got, c.want)
		}
	}
}

func TestSchemaDoesNotShareMaps(t *testing.T) {
	// the optional wrapper must not mutate a schema it was given
	r := &Record{Fields: []Field{{Name: "a", T: Int}}}
	_ = JSONSchema(&Optional{r})
	if got := js(t, r); got != `{"properties":{"a":{"type":"integer"}},"required":["a"],"type":"object"}` {
		t.Fatalf("got %s", got)
	}
}

func parseType(t *testing.T, src string) ast.TypeExpr {
	t.Helper()
	f, err := parser.Parse("t.act", []byte("type X = "+src+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return f.Types[0].Type
}

func TestFromAST(t *testing.T) {
	row := &Record{Fields: []Field{{Name: "a", T: Int}}}
	named := map[string]Type{"Row": row}
	cases := []struct{ src, want string }{
		{"str", "str"}, {"duration", "duration"}, {"secret", "secret"}, {"null", "null"}, {"any", "any"},
		{"list<Row>", "list<{a: int}>"}, {"map<int?>", "map<int?>"},
		{`{title: str "Note title", n: int?}`, "{title: str, n: int?}"},
		{`"draft" | "done"`, `"draft" | "done"`}, {`("a" | "b")?`, `("a" | "b")?`},
		{"Row", "{a: int}"},
	}
	for _, c := range cases {
		got, err := FromAST(parseType(t, c.src), named)
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		if got.String() != c.want {
			t.Errorf("%s: got %s want %s", c.src, got, c.want)
		}
	}
	got, _ := FromAST(parseType(t, `{title: str "Note title", n: int?}`), nil)
	r := got.(*Record)
	if r.Fields[0].Desc != "Note title" || r.Fields[0].Optional || !r.Fields[1].Optional {
		t.Fatalf("fields %+v", r.Fields)
	}
}

func TestFromASTUnknownName(t *testing.T) {
	named := map[string]Type{"Row": row}
	_, err := FromAST(parseType(t, "list<Rwo>"), named)
	if err == nil || err.Code != "unknown_name" || err.Where != (errs.Pos{File: "t.act", Line: 1, Col: 15}).String() {
		t.Fatalf("got %+v", err)
	}
	if want := `did you mean "Row"?`; !strings.Contains(err.Fix, want) {
		t.Fatalf("fix %q lacks %q", err.Fix, want)
	}
	_, err = FromAST(parseType(t, "Zzzzzz"), named)
	if err == nil || err.Fix == "" || strings.Contains(err.Fix, "did you mean") {
		t.Fatalf("far name: %+v", err)
	}
	_, err = FromAST(parseType(t, "Strr"), nil)
	if err == nil || !strings.Contains(err.Fix, "did you mean") {
		t.Fatalf("builtin hint: %+v", err)
	}
}

func TestClosest(t *testing.T) {
	if got := Closest("titel", []string{"body", "title"}); got != "title" {
		t.Fatal(got)
	}
	if got := Closest("abcdef", []string{"title"}); got != "" {
		t.Fatal(got)
	}
	if got := Closest("é", []string{"e"}); got != "e" { // distance counts runes
		t.Fatal(got)
	}
}
