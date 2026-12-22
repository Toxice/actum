package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/v1/ast"
)

// sx prints a node as an s-expression, so tests can compare whole trees as text.
func sx(n any) string {
	switch n := n.(type) {
	case nil:
		return "nil"
	case *ast.IntLit:
		return fmt.Sprint(n.Val)
	case *ast.FloatLit:
		return fmt.Sprint(n.Val)
	case *ast.BoolLit:
		return fmt.Sprint(n.Val)
	case *ast.NullLit:
		return "null"
	case *ast.DurationLit:
		return "dur:" + n.D.String()
	case *ast.StrText:
		return fmt.Sprintf("%q", n.Text)
	case *ast.StrLit:
		return "(str" + sxs(n.Parts) + ")"
	case *ast.Ident:
		return n.Name
	case *ast.ListLit:
		return "(list" + sxs(n.Items) + ")"
	case *ast.RecordLit:
		s := "(rec"
		for _, f := range n.Fields {
			s += " " + f.Key + ":" + sx(f.Value)
		}
		return s + ")"
	case *ast.Field:
		op := "."
		if n.NullSafe {
			op = "?."
		}
		return "(" + op + " " + sx(n.X) + " " + n.Name + ")"
	case *ast.Index:
		return "([] " + sx(n.X) + " " + sx(n.I) + ")"
	case *ast.Call:
		s := "(call " + sx(n.Fn) + sxs(n.Args)
		for _, a := range n.Named {
			s += " " + a.Name + "=" + sx(a.Value)
		}
		return s + ")"
	case *ast.Unary:
		return "(" + n.Op + " " + sx(n.X) + ")"
	case *ast.Binary:
		return "(" + n.Op + " " + sx(n.L) + " " + sx(n.R) + ")"
	case *ast.TypeArg:
		return "(type " + sx(n.T) + ")"
	case *ast.Pipe:
		return "(|> " + sx(n.L) + " " + sx(n.R) + ")"
	case *ast.As:
		return "(as " + sx(n.X) + " " + sx(n.T) + ")"
	case *ast.Lambda:
		var ps []string
		for _, p := range n.Params {
			ps = append(ps, p.Name)
		}
		body := ""
		if n.Block != nil {
			body = sx(n.Block)
		} else {
			body = sx(n.Body)
		}
		return "(fn [" + strings.Join(ps, " ") + "] " + body + ")"
	case *ast.NameType:
		return n.Name
	case *ast.ListType:
		return "list<" + sx(n.Elem) + ">"
	case *ast.MapType:
		return "map<" + sx(n.Elem) + ">"
	case *ast.OptionalType:
		return sx(n.Inner) + "?"
	case *ast.EnumType:
		return fmt.Sprintf("enum%q", n.Values)
	case *ast.RecordType:
		s := "{"
		for i, f := range n.Fields {
			if i > 0 {
				s += ", "
			}
			s += f.Name + ": " + sx(f.Type)
			if f.Optional {
				s += "(opt)"
			}
			if f.Desc != "" {
				s += fmt.Sprintf(" %q", f.Desc)
			}
		}
		return s + "}"
	}
	return sxStmt(n)
}

func sxs[T any](xs []T) string {
	s := ""
	for _, x := range xs {
		s += " " + sx(x)
	}
	return s
}

func expr(t *testing.T, src string) ast.Expr {
	t.Helper()
	x, err := ParseExpr("t.act", src)
	if err != nil {
		t.Fatalf("ParseExpr(%q): %v (fix: %s)", src, err, err.Fix)
	}
	return x
}

func checkExprs(t *testing.T, cases map[string]string) {
	t.Helper()
	for src, want := range cases {
		if got := sx(expr(t, src)); got != want {
			t.Errorf("%q\n got %s\nwant %s", src, got, want)
		}
	}
}

func TestPrecedence(t *testing.T) {
	checkExprs(t, map[string]string{
		"1 + 2 * 3":    "(+ 1 (* 2 3))",
		"1 - 2 - 3":    "(- (- 1 2) 3)",
		"(1 + 2) * 3":  "(* (+ 1 2) 3)",
		"a ?? b or c":  "(?? a (or b c))",
		"a or b and c": "(or a (and b c))",
		"not a and b":  "(and (not a) b)",
		"not a == b":   "(not (== a b))",
		"a < b + 1":    "(< a (+ b 1))",
		"a + b as int": "(+ a (as b int))",
		"-3":           "-3",
		"-x.y":         "(- (. x y))",
		"2 - -3":       "(- 2 -3)",
		"a % 2 == 0":   "(== (% a 2) 0)",
		"a ?? b ?? c":  "(?? (?? a b) c)",
	})
}

func TestPipe(t *testing.T) {
	checkExprs(t, map[string]string{
		"rows |> clean() |> summarize(2)": "(|> (|> rows (call clean)) (call summarize 2))",
		"a ?? b |> f()":                   "(|> (?? a b) (call f))",
		"x |> m.f(1, k: 2)":               "(|> x (call (. m f) 1 k=2))",
		"rows |>\n clean()":               "(|> rows (call clean))",
	})
}

func TestLambda(t *testing.T) {
	checkExprs(t, map[string]string{
		"(x) => x.age > 18":           "(fn [x] (> (. x age) 18))",
		"(x) => { return x * 2 }":     "(fn [x] (block (return (* x 2))))",
		"(x) => ({name: x})":          "(fn [x] (rec name:x))",
		"() => 1":                     "(fn [] 1)",
		"(a, b) => a + b":             "(fn [a b] (+ a b))",
		"xs.map((x) => x + 1).len()":  "(call (. (call (. xs map) (fn [x] (+ x 1))) len))",
		"(1 + 2)":                     "(+ 1 2)",
		"((x) => x)(3)":               "(call (fn [x] x) 3)",
		"xs.each((x) => {\n f(x)\n})": "(call (. xs each) (fn [x] (block (call f x))))",
	})
}

func TestRecordShorthandMultiline(t *testing.T) {
	checkExprs(t, map[string]string{
		"{title,\n body: b\n}":        "(rec title:title body:b)",
		"{title, body}":               "(rec title:title body:body)",
		"{}":                          "(rec)",
		"{a: 1\n b: 2}":               "(rec a:1 b:2)",
		"{\n a: 1,\n b: [1,\n 2],\n}": "(rec a:1 b:(list 1 2))",
		`{"a-b": 1}`:                  "(rec a-b:1)",
		`{type: "x", in: 1}`:          `(rec type:(str "x") in:1)`,
		"f({a: 1})":                   "(call f (rec a:1))",
		"{a:\n 1}":                    "(rec a:1)",
		"{a\n : 1}":                   "(rec a:1)",
		"{a: {b: c}}":                 "(rec a:(rec b:c))",
	})
	x := expr(t, "{title,\n body: b\n}").(*ast.RecordLit)
	if len(x.Fields) != 2 {
		t.Fatalf("want 2 fields, got %d", len(x.Fields))
	}
}

func TestNullSafe(t *testing.T) {
	checkExprs(t, map[string]string{
		`a?.b ?? "x"`: `(?? (?. a b) (str "x"))`,
		"a?.b.c":      "(. (?. a b) c)",
		"a?.f(1)":     "(call (?. a f) 1)",
		"r.type":      "(. r type)",
		"xs[0].name":  "(. ([] xs 0) name)",
	})
}

func TestNamedArgs(t *testing.T) {
	x := expr(t, "http.post(u, b, auth: K)").(*ast.Call)
	if len(x.Args) != 2 || len(x.Named) != 1 || x.Named[0].Name != "auth" {
		t.Fatalf("got %s", sx(x))
	}
	checkExprs(t, map[string]string{
		"f(a, b,)":                 "(call f a b)",
		"f(\n a,\n b: 2,\n)":       "(call f a b=2)",
		"http.get(u, timeout: 5s)": "(call (. http get) u timeout=dur:5s)",
		"f()":                      "(call f)",
	})
}

func TestLiterals(t *testing.T) {
	checkExprs(t, map[string]string{
		"42":                  "42",
		"1_000":               "1000",
		"3.14":                "3.14",
		"true":                "true",
		"null":                "null",
		"500ms":               "dur:500ms",
		"30s":                 "dur:30s",
		"5m":                  "dur:5m0s",
		"2h":                  "dur:2h0m0s",
		"1d":                  "dur:24h0m0s",
		"[1, 2,\n 3]":         "(list 1 2 3)",
		"[]":                  "(list)",
		`""`:                  "(str)",
		`"a\nb\t\"q\" \\ \{"`: `(str "a\nb\t\"q\" \\ {")`,
	})
}

func TestInterpolation(t *testing.T) {
	checkExprs(t, map[string]string{
		`"Hi {user.name}!"`:     `(str "Hi " (. user name) "!")`,
		`"{a}{b}"`:              "(str a b)",
		`"a {f("x")} b"`:        `(str "a " (call f (str "x")) " b")`,
		`"{ {k: 1}.k }"`:        "(str (. (rec k:1) k))",
		`"x {a + 1} y"`:         `(str "x " (+ a 1) " y")`,
		"\"\"\"a\n{n}\nb\"\"\"": `(str "a\n" n "\nb")`,
		`"a \{b}"`:              `(str "a {b}")`,
		`"שלום {name}"`:         `(str "שלום " name)`,
		`"{"a {b} c"}"`:         `(str (str "a " b " c"))`,
	})
	// the position of an inner expression is its place in the file, in characters
	x := expr(t, `"שלום {name}"`).(*ast.StrLit)
	if id := x.Parts[1].(*ast.Ident); id.Pos.Line != 1 || id.Pos.Col != 8 {
		t.Fatalf("inner pos %v", id.Pos)
	}
	x = expr(t, "\"\"\"a\n  {n}\"\"\"").(*ast.StrLit)
	if id := x.Parts[1].(*ast.Ident); id.Pos.Line != 2 || id.Pos.Col != 4 {
		t.Fatalf("inner pos on line 2: %v", id.Pos)
	}
}

func TestAs(t *testing.T) {
	checkExprs(t, map[string]string{
		"x as list<Row>":                      "(as x list<Row>)",
		"x as int?":                           "(as x int?)",
		"x as map<list<int>>":                 "(as x map<list<int>>)",
		`x as "draft" | "done"`:               `(as x enum["draft" "done"])`,
		"x as {a: str, b: int?}":              "(as x {a: str, b: int?(opt)})",
		"x as secret":                         "(as x secret)",
		"x as null":                           "(as x null)",
		"http.get(u) as list<Row>":            "(as (call (. http get) u) list<Row>)",
		"x as int ?? 0":                       "(?? (as x int) 0)",
		`x as {a: str "the a", b: "x" | "y"}`: `(as x {a: str "the a", b: enum["x" "y"]})`,
		"x as {\n a: int,\n b: str\n}":        "(as x {a: int, b: str})",
		"x as {a:\n int}":                     "(as x {a: int})",
		"x as {a\n : int}":                    "(as x {a: int})",
		"x as (int)?":                         "(as x int?)",
	})
}

func TestTypeArg(t *testing.T) {
	checkExprs(t, map[string]string{
		"llm.ask(p, as: list<Row>)": "(call (. llm ask) p as=(type list<Row>))",
		"llm.ask(p, as: Row?)":      "(call (. llm ask) p as=(type Row?))",
		"llm.ask(p, as: {a: int})":  "(call (. llm ask) p as=(type {a: int}))",
	})
	if _, err := ParseExpr("t.act", "f(as: )"); err == nil || err.Fix == "" {
		t.Fatalf("want error with fix, got %v", err)
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{
		"1 +", "f(", "(1", "[1, 2", "{a: 1", "{a 1}", "x |> y", "x |> f() ?? 1", "a.", "a?.1",
		`"a {}"`, `"a { b"`, `"a {1 +}"`, "f(a: 1, 2)", "x as", "x as list<", "x as {a}", "not",
		"a == not b", "{1: 2}", "(a, b)", "(1) => 2", "x as 3", "99999999999999999999",
		"99999999999d", `{"a {b}": 1}`, "1 2",
	} {
		_, err := ParseExpr("t.act", src)
		if err == nil {
			t.Errorf("ParseExpr(%q): want error", src)
			continue
		}
		if err.Code != "parse_error" || err.Fix == "" || err.Where == "" {
			t.Errorf("ParseExpr(%q): bad error record %+v", src, err)
		}
	}
}

func TestNestingIsCapped(t *testing.T) {
	n := 200000
	rep := func(open, close, mid string) string { return strings.Repeat(open, n) + mid + strings.Repeat(close, n) }
	for name, src := range map[string]string{
		"lists":  "let x = " + rep("[", "]", "1") + "\n",
		"parens": "let x = " + rep("(", ")", "1") + "\n",
		"minus":  "let x = " + strings.Repeat("-", n) + "1\n",
		"not":    "let x = " + strings.Repeat("not ", n) + "true\n",
		"record": "let x = " + rep("{a: ", "}", "1") + "\n",
		"block":  "action a() -> int \"d\" " + rep("{ if true ", "}", "{ }") + "\n",
		"type":   "type T = " + rep("list<", ">", "int") + "\n",
	} {
		_, err := Parse("t.act", []byte(src))
		if err == nil || err.Code != "parse_error" || !strings.Contains(err.Message, "nested more than") || err.Fix == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse("t.act", []byte("let x = "+strings.Repeat("[", 100)+"1"+strings.Repeat("]", 100)+"\n")); err != nil {
		t.Errorf("100 levels must parse: %v", err)
	}
}
