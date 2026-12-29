package interp

import (
	"context"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/parser"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/value"
)

// pending are the steps of design 5.4 with no evaluator yet: none.
var pending = map[string]bool{}

// TestEveryStepImplemented: a step the parser and checker accept must not fail as "not built" when it runs.
func TestEveryStepImplemented(t *testing.T) {
	for _, name := range steps.Names(steps.Effect, steps.Decision) {
		if built := effects[name] != nil; built == pending[name] {
			t.Errorf("%s: built = %v, listed as pending = %v", name, built, pending[name])
		}
	}
	// one working chain per pure step
	chains := map[string]string{
		"then": `1.then(2)`, "map": `[1].map(_)`, "tap": `1.tap(2)`, "as": `1.as(x)`, "check": `1.check(int)`,
		"filter": `[1].filter(true)`, "find": `[1].find(true)`, "any": `[1].any(true)`, "all": `[1].all(true)`,
		"sort_by": `[1].sort_by(_)`, "take": `[1].take(1)`, "append": `[1].append(2)`, "join": `["a"].join(",")`,
		"range": `range(2)`, "get": `{a: 1}.get("a")`, "or": `null.or(1)`, "contains": `"a".contains("a")`,
		"starts_with": `"a".starts_with("a")`, "ends_with": `"a".ends_with("a")`, "matches": `"a".matches("a")`,
		"merge": `{a: 1}.merge({b: 2})`, "when": `1.when(true, 2)`, "reverse": `[1].reverse()`, "first": `[1].first()`,
		"len": `[1].len()`, "sum": `[1].sum()`, "min": `[1].min()`, "max": `[1].max()`, "unique": `[1].unique()`,
		"keys": `{a: 1}.keys()`, "values": `{a: 1}.values()`, "json": `"1".json()`, "text": `1.text()`,
		"trim": `"a".trim()`, "lower": `"a".lower()`, "upper": `"a".upper()`, "last": `[1].last()`,
		"split": `"a".split()`, "pick": `{a: 1}.pick("a")`, "omit": `{a: 1}.omit("a")`, "replace": `"a".replace("a", "b")`,
	}
	rt := New(&program.Program{Actions: nil}, nil)
	for _, name := range steps.Names(steps.Pure) {
		src, ok := chains[name]
		if !ok {
			t.Errorf("no chain here runs the step %s", name)
			continue
		}
		c, perr := parser.ParseChain("steps", []byte(src))
		if perr != nil {
			t.Errorf("%s: %v", name, perr)
			continue
		}
		var err *errs.Error
		if _, err = rt.RunCodeMode(context.Background(), c); err != nil {
			t.Errorf("%s: %s failed: %v", name, src, err)
		}
	}
}

func TestAsLowercaseNames(t *testing.T) {
	rt := New(&program.Program{Actions: nil}, nil)
	cases := []struct {
		name string
		src  string
		want any
	}{
		{"head", `" hi ".as(text).then(text.trim())`, "hi"},
		{"bare ref", `"ok".as(query).then({body: query}).get("body")`, "ok"},
		{"interpolation", `"hi".as(text).then("{text}:{text.len()}")`, "hi:2"},
		{"same name as step", `42.as(text).then(text.text())`, "42"},
		{"option names", `1.as(model).then(2).as(limit).then(3).as(first).then(model + limit + first)`, int64(6)},
		{"shadow in map", `"out".as(text).then(["a", "b"].map(_.as(text).then(text)).append(text)).join(",")`, "a,b,out"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, perr := parser.ParseChain("as", []byte(tc.src))
			if perr != nil {
				t.Fatalf("parse: %v", perr)
			}
			got, err := rt.RunCodeMode(context.Background(), c)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestRawStrings(t *testing.T) {
	rt := New(&program.Program{Actions: nil}, nil)
	cases := []struct {
		name string
		src  string
		want any
	}{
		{"regex match", `"2026-12-27".matches(r"^\d{4}-\d{2}-\d{2}$")`, true},
		{"regex nomatch", `"2026-1-7".matches(r"^\d{4}-\d{2}-\d{2}$")`, false},
		{"windows path", `r"C:\Users\docs\"`, `C:\Users\docs\`},
		{"raw json", `r"""{"ok": true}""".json().get("ok")`, true},
		{"raw triple", "r\"\"\"multi\\nline \"quoted\" {raw}\"\"\"", "multi\\nline \"quoted\" {raw}"},
		{"raw braces literal", `r"{MY_SECRET}"`, "{MY_SECRET}"},
		{"empty raw", `r""`, ""},
		{"empty raw triple", `r""""""`, ""},
		{"r as ident", `{total: 5}.as(r).then(r.total)`, int64(5)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, perr := parser.ParseChain("raw", []byte(tc.src))
			if perr != nil {
				t.Fatalf("parse: %v", perr)
			}
			got, err := rt.RunCodeMode(context.Background(), c)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestWhenBlock(t *testing.T) {
	rt := New(&program.Program{Actions: nil}, nil)
	cases := []struct {
		name string
		src  string
		want any
	}{
		{"first arm", "1.when {\n  _ == 1 => \"one\"\n  _ == 2 => \"two\"\n  else => \"other\"\n}", "one"},
		{"second arm", "2.when {\n  _ == 1 => \"one\"\n  _ == 2 => \"two\"\n  else => \"other\"\n}", "two"},
		{"else arm", "3.when {\n  _ == 1 => \"one\"\n  _ == 2 => \"two\"\n  else => \"other\"\n}", "other"},
		{"no else passthrough", `9.when { _ == 1 => 10, _ == 2 => 20 }`, int64(9)},
		{"chained after block", `1.when { _ == 1 => "  hi  ", else => "no" }.trim()`, "hi"},
		{"head inside map", `[0, 1, 2].map(when { _ == 0 => "z", _ == 1 => "o", else => "m" }).join(",")`, "z,o,m"},
		{"top-level head", `when { true => "yes", else => "no" }`, "yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, perr := parser.ParseChain("when", []byte(tc.src))
			if perr != nil {
				t.Fatalf("parse: %v", perr)
			}
			got, err := rt.RunCodeMode(context.Background(), c)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
	// Effect step inside when block is still refused in Code Mode.
	c, perr := parser.ParseChain("when", []byte(`1.when { _ == 1 => GET("https://x.com/"), else => "ok" }`))
	if perr != nil {
		t.Fatalf("parse codemode refuse: %v", perr)
	}
	if _, err := rt.RunCodeMode(context.Background(), c); err == nil || err.Code != "permission_denied" {
		t.Fatalf("want permission_denied in Code Mode, got %v", err)
	}
}

func TestUniformFieldAndParenStep(t *testing.T) {
	rt := New(&program.Program{Actions: nil}, nil)
	cases := []struct {
		name string
		src  string
		want any
	}{
		{"record field after literal", `{a: {b: 42}}.a.b`, int64(42)},
		{"list index after step", `{tasks: [{title: "first"}, {title: "second"}]}.tasks.0.title`, "first"},
		{"field after json", `r"""{"items": [{"name": "ok"}]}""".json().items.0.name`, "ok"},
		{"field named like option/step", `{query: 1, model: 2, len: 3}.as(r).then(r.merge({}).query + r.merge({}).model + r.merge({}).len)`, int64(6)},
		{"missing field returns null", `{a: 1}.merge({}).missing`, nil},
		{"interp field after step", `[{title: "hello"}].as(items).then("{items.first().title}")`, "hello"},
		{"paren expr step", `(1 + 2).text()`, "3"},
		{"paren expr when", `(6 + 7).when(_ > 10, 10)`, int64(10)},
		{"paren record field", `({a: 9}).a`, int64(9)},
		{"get remains null-safe", `[].first().get("id")`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, perr := parser.ParseChain("field", []byte(tc.src))
			if perr != nil {
				t.Fatalf("parse: %v", perr)
			}
			got, err := rt.RunCodeMode(context.Background(), c)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
	// Null receiver raises null_access suggesting .get("id").
	c, perr := parser.ParseChain("field", []byte(`[].first().id`))
	if perr != nil {
		t.Fatalf("parse null_access: %v", perr)
	}
	if _, err := rt.RunCodeMode(context.Background(), c); err == nil || err.Code != "null_access" || !strings.Contains(err.Fix, `.get("id")`) {
		t.Fatalf("want null_access suggesting .get(\"id\"), got %v", err)
	}
	// Primitive receiver raises type_error.
	c, perr = parser.ParseChain("field", []byte(`(1 + 2).foo`))
	if perr != nil {
		t.Fatalf("parse prim field: %v", perr)
	}
	if _, err := rt.RunCodeMode(context.Background(), c); err == nil || err.Code != "type_error" {
		t.Fatalf("want type_error on primitive field, got %v", err)
	}
}

func TestLetBindings(t *testing.T) {
	src := `action "calc" {
  description = "Compute using let bindings."
  input { a: int "a", b: int "b" }
  output { sum: int, label: str }
  do {
    let total = input.a + input.b
    let doubled = total * 2
    let label = when {
      doubled > 10 => "big"
      else => "small"
    }
    {sum: total, label: label}
  }
}
`
	f, perr := parser.Parse("let.act", []byte(src))
	if perr != nil {
		t.Fatalf("parse: %v", perr)
	}
	prog := &program.Program{Actions: map[string]*ast.Action{"calc": f.Actions[0]}}
	rt := New(prog, nil)
	in := value.NewObject()
	in.Set("a", int64(3))
	in.Set("b", int64(4))
	got, err := rt.Call(context.Background(), "calc", in)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	obj, ok := got.(*value.Object)
	if !ok {
		t.Fatalf("want object, got %#v", got)
	}
	sum, _ := obj.Get("sum")
	label, _ := obj.Get("label")
	if sum != int64(7) || label != "big" {
		t.Fatalf("got sum=%v label=%v, want 7 big", sum, label)
	}
}

func TestInterpPureExprs(t *testing.T) {
	rt := New(&program.Program{Actions: nil}, nil)
	cases := []struct {
		name string
		src  string
		want any
	}{
		{"arithmetic", `5.as(n).then("next={n + 1}, dbl={n * 2}")`, "next=6, dbl=10"},
		{"pure step with arg", `[10, 20, 30].as(xs).then("first2={xs.take(2).len()}")`, "first2=2"},
		{"null fallback", `null.as(x).then("v={x.or(42)}")`, "v=42"},
		{"bool comparison", `3.as(n).then("ok={n > 2}")`, "ok=true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, perr := parser.ParseChain("interp", []byte(tc.src))
			if perr != nil {
				t.Fatalf("parse: %v", perr)
			}
			got, err := rt.RunCodeMode(context.Background(), c)
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}
