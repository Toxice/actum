package types

import (
	"encoding/json"
	"testing"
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
