package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
)

// dump prints an expression as an s-expression, so tests can compare whole trees as text.
func dump(x any) string {
	join := func(xs []ast.Expr) string {
		var s []string
		for _, x := range xs {
			s = append(s, dump(x))
		}
		return strings.Join(s, " ")
	}
	switch x := x.(type) {
	case *ast.Lit:
		if x.Value == nil {
			return "null"
		}
		return fmt.Sprint(x.Value)
	case *ast.Str:
		if len(x.Parts) == 1 && x.Parts[0].X == nil {
			return fmt.Sprintf("%q", x.Parts[0].Text)
		}
		s := "(str"
		for _, p := range x.Parts {
			if p.X == nil {
				s += fmt.Sprintf(" %q", p.Text)
			} else {
				s += " " + dump(p.X)
			}
		}
		return s + ")"
	case *ast.Ref:
		return strings.Join(append([]string{x.Name}, x.Path...), ".")
	case *ast.List:
		return "[" + join(x.Items) + "]"
	case *ast.Record:
		var s []string
		for i, k := range x.Keys {
			s = append(s, k+":"+dump(x.Values[i]))
		}
		return "{" + strings.Join(s, " ") + "}"
	case *ast.Binary:
		return "(" + x.Op + " " + dump(x.L) + " " + dump(x.R) + ")"
	case *ast.Not:
		return "(not " + dump(x.X) + ")"
	case *ast.Block:
		var s []string
		for _, l := range x.Lets {
			s = append(s, "(let "+l.Name+" "+dump(l.Value)+")")
		}
		s = append(s, dump(x.Body))
		return "(block " + strings.Join(s, " ") + ")"
	case *ast.Chain:
		s := "(. " + dump(x.Head)
		for _, st := range x.Steps {
			s += " " + dump(st)
		}
		return s + ")"
	case *ast.Step:
		if x.Field {
			return "." + x.Name
		}
		var args []string
		for _, a := range x.Args {
			v := ""
			if a.Type != nil {
				v = "type " + dumpType(a.Type)
			} else {
				v = dump(a.Value)
			}
			if a.Name != "" {
				v = a.Name + "=" + v
			}
			args = append(args, v)
		}
		if x.Safe {
			args = append(args, "safe!")
		}
		s := x.Name + "(" + strings.Join(args, " ") + ")"
		for _, o := range x.Opts {
			s += "<" + dump(o) + ">"
		}
		return s
	}
	return fmt.Sprintf("?%T", x)
}

func dumpType(t ast.TypeExpr) string {
	switch t := t.(type) {
	case *ast.NameType:
		return t.Name
	case *ast.ListType:
		return "list<" + dumpType(t.Elem) + ">"
	case *ast.MapType:
		return "map<" + dumpType(t.Elem) + ">"
	case *ast.OptionalType:
		return dumpType(t.Inner) + "?"
	case *ast.EnumType:
		return fmt.Sprintf("enum%q", t.Values)
	case *ast.RecordType:
		var s []string
		for _, f := range t.Fields {
			s = append(s, f.Name+": "+dumpType(f.Type))
		}
		return "{" + strings.Join(s, ", ") + "}"
	}
	return "?"
}

func parseExpr(src string) (x ast.Expr, err error) {
	p, e := newParser("t.act", src)
	if e != nil {
		return nil, e
	}
	if e = p.run(func() {
		p.skipNewlines()
		x = p.expr()
		p.skipNewlines()
		p.expectEOF()
	}); e != nil {
		return nil, e
	}
	return x, nil
}

func checkExprs(t *testing.T, cases map[string]string) {
	t.Helper()
	for src, want := range cases {
		x, err := parseExpr(src)
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		if got := dump(x); got != want {
			t.Errorf("%q\n got %s\nwant %s", src, got, want)
		}
	}
}

func TestChains(t *testing.T) {
	checkExprs(t, map[string]string{
		`GET("u").retry(2).first()`:                 `(. GET("u")<retry(2)> first())`,
		"GET(\"u\")\n  // note\n  .first()":         `(. GET("u") first())`,
		`r.items.map(_.price).sum()`:                `(. r.items map(_.price) sum())`,
		`x.or(1)`:                                   `(. x or(1))`,
		`_.items.0.name`:                            `_.items.0.name`,
		`map({path: _, n: f(p: _).len()}).limit(4)`: `(. map({path:_ n:(. f(p=_) len())})<limit(4)>)`,
		`check(list<{a: int?}>)`:                    `(. check(type list<{a: int?}>))`,
		`POST(u, b).retry(3, safe).timeout(5s)`:     `(. POST(u b)<retry(3 safe!)><timeout(5s)>)`,
		`KV("k", []).append(task).SAVE("k")`:        `(. KV("k" []) append(task) SAVE("k"))`,
		`when(_ == "a", "A", else: "o")`:            `(. when((== _ "a") "A" else="o"))`,
		"when {\n  _ == \"a\" => \"A\"\n  _ == \"b\" => \"B\"\n  else => \"o\"\n}": `(. when((== _ "a") "A" (== _ "b") "B" else="o"))`,
		`x.when { _ == 1 => "one", _ == 2 => "two" }.trim()`:                       `(. x when((== _ 1) "one" (== _ 2) "two") trim())`,
		`xs.map(when { _ > 0 => "pos", else => "neg" })`:                           `(. xs map((. when((> _ 0) "pos" else="neg"))))`,
		"f(\n a: 1,\n b: {c: 2,\n d: 3}\n)":                                        `(. f(a=1 b={c:2 d:3}))`,
		`{"Accept": "a", id: _}`:                                                   `{Accept:"a" id:_}`,
		`_.retry(2)`:                                                               `(. _ retry(2))`,
		`[1, 2,]`:                                                                  `[1 2]`,
		`"x".trim()`:                                                               `(. "x" trim())`,
		`GET("u").title`:                                                           `(. GET("u") .title)`,
		`GET("u").first().name`:                                                    `(. GET("u") first() .name)`,
		`GET("u").first`:                                                           `(. GET("u") .first)`,
		`GET("u").retry(2).items.or([])`:                                           `(. GET("u")<retry(2)> .items or([]))`,
		`GET("u").query`:                                                           `(. GET("u") .query)`,
		`GET("u").model`:                                                           `(. GET("u") .model)`,
		`GET("u").len`:                                                             `(. GET("u") .len)`,
		`list_tasks().tasks.0.title`:                                               `(. list_tasks() .tasks .0 .title)`,
		`{a: {b: 1}}.a.b`:                                                          `(. {a:{b:1}} .a .b)`,
		`(a + b).len()`:                                                            `(. (+ a b) len())`,
		`(1 + 2).text()`:                                                           `(. (+ 1 2) text())`,
		`({a: 1}).a`:                                                               `(. {a:1} .a)`,
	})
}

func TestPrecedence(t *testing.T) {
	checkExprs(t, map[string]string{
		"1 + 2 * 3":                      "(+ 1 (* 2 3))",
		"1 - 2 - 3":                      "(- (- 1 2) 3)",
		"(1 + 2) * 3":                    "(* (+ 1 2) 3)",
		"a or b and c":                   "(or a (and b c))",
		"not a and b":                    "(and (not a) b)",
		"not a == b":                     "(not (== a b))",
		"not a and b or c == 1 + 2 * 3":  "(or (and (not a) b) (== c (+ 1 (* 2 3))))",
		"a < b + 1":                      "(< a (+ b 1))",
		"-3":                             "-3",
		"gap < -0.01":                    "(< gap -0.01)",
		"2 - -3":                         "(- 2 -3)",
		"a % 2 == 0":                     "(== (% a 2) 0)",
		"r.total - r.items.map(_).sum()": "(- r.total (. r.items map(_) sum()))",
		"not not a":                      "(not (not a))",
	})
}

func TestNamedArgs(t *testing.T) {
	checkExprs(t, map[string]string{
		"f(a, b,)":           "(. f(a b))",
		"f(\n a,\n b: 2,\n)": "(. f(a b=2))",
		"f(u, timeout: 5s)":  "(. f(u timeout=5s))",
		"f()":                "(. f())",
	})
}

func TestLiterals(t *testing.T) {
	checkExprs(t, map[string]string{
		"42":                     "42",
		"1_000":                  "1000",
		"3.14":                   "3.14",
		"true":                   "true",
		"null":                   "null",
		"500ms":                  "500ms",
		"5m":                     "5m0s",
		"1d":                     "24h0m0s",
		"[1, 2,\n 3]":            "[1 2 3]",
		"[]":                     "[]",
		"{}":                     "{}",
		`""`:                     "(str)",
		`"a\nb\t\"q\" \\ \{"`:    `"a\nb\t\"q\" \\ {"`,
		`r""`:                    "(str)",
		`r""""""`:                "(str)",
		`r"^\d{4}-\d{2}-\d{2}$"`: `^\d{4}-\d{2}-\d{2}$`[:0] + `"^\\d{4}-\\d{2}-\\d{2}$"`,
		`r"C:\Users\docs\"`:      `"C:\\Users\\docs\\"`,
		`r"""{"ok": true}"""`:    `"{\"ok\": true}"`,
		"r\"\"\"multi\\nline \"quoted\" {raw}\"\"\"": `"multi\\nline \"quoted\" {raw}"`,
		`r"{MY_SECRET}"`:   `"{MY_SECRET}"`,
		`{r"k\n": r"v\t"}`: `{k\n:"v\\t"}`,
	})
}

func TestInterpolation(t *testing.T) {
	checkExprs(t, map[string]string{
		`"Hi {user.name}!"`:                  `(str "Hi " user.name "!")`,
		`"{a}{b}"`:                           `(str a b)`,
		`"{tasks.len()} of {input.n}"`:       `(str (. tasks len()) " of " input.n)`,
		`"{name.trim().upper()}"`:            `(str (. name trim() upper()))`,
		`"{items.first().title}"`:            `(str (. items first() .title))`,
		`"{input.n + 1}"`:                    `(str (+ input.n 1))`,
		`"{a.take(1).len() * 2}"`:            `(str (* (. a take(1) len()) 2))`,
		`"{x.or(0)}"`:                        `(str (. x or(0)))`,
		"\"\"\"a\n{n}\nb\"\"\"":              `(str "a\n" n "\nb")`,
		`"a \{b}"`:                           `"a {b}"`,
		`"שלום {name}"`:                      `(str "שלום " name)`,
		`"https://x.io/item/{_}.json?q={K}"`: `(str "https://x.io/item/" _ ".json?q=" K)`,
	})
	// the position of an inner reference is its place in the file, in characters
	for src, want := range map[string]string{`"שלום {name}"`: "t.act:1:8", "\"\"\"a\n  {n}\"\"\"": "t.act:2:4"} {
		x, err := parseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		parts := x.(*ast.Str).Parts
		if got := parts[len(parts)-1].X.P().String(); got != want {
			t.Errorf("%q: inner pos %s want %s", src, got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct{ src, fix string }{
		{`"{f(x: 1)}"`, `.as(`},
		{`"{GET(u)}"`, `.as(`},
		{`"{NOW()}"`, `.as(`},
		{`"{DENY(x)}"`, `.as(`},
		{`"\\d{2}"`, `\{`},
		{`"a {}"`, `\{`},
		{`(x) => x`, "there are no lambdas"},
		{`xs.map(x => x.id)`, "there are no lambdas"},
		{`[x => x]`, "there are no lambdas"},
		{`{f: x => x}`, "there are no lambdas"},
		{`=> 1`, "there are no lambdas"},
		{`when { }`, "condition => value"},
		{`when { else => 1 }`, "before else"},
		{`when { _ == 1 => 1, else: 2 }`, "use =>"},
		{`when { _ == 1 => 1, else => 2, else => 3 }`, "one else"},
		{`when { _ == 1 => 1, else => 2, _ == 2 => 3 }`, "last arm"},
		{`a | b`, "or"},
		{`a ?? b`, ".or("},
		{`f(a: 1, 2)`, "first"},
		{`a < b < c`, "and"},
		{`-x`, "0 - "},
		{`{a}`, "a:"},
		{`check(3)`, "type"},
	}
	for _, src := range []string{"1 +", "f(", "(1", "[1, 2", "{a: 1", "{a 1}", "a.", `"a { b"`, `"{a.}"`, "not",
		"a == not b", "{1: 2}", "(a, b)", "99999999999999999999", "99999999999d", `{"a {b}": 1}`, "1 2", "a.0()"} {
		cases = append(cases, struct{ src, fix string }{src, ""})
	}
	for _, c := range cases {
		_, err := parseExpr(c.src)
		if err == nil {
			t.Errorf("%q: want error", c.src)
			continue
		}
		rec := err.(*errs.Error)
		if rec.Code != "parse_error" || rec.Fix == "" || rec.Where == "" || !strings.Contains(rec.Fix, c.fix) {
			t.Errorf("%q: bad error record %v, fix %q (want %q)", c.src, rec, rec.Fix, c.fix)
		}
	}
}

func TestParseChain(t *testing.T) {
	for src, want := range map[string]string{
		"list_files(dir: \"src\")\n  .filter(_.ends_with(\".go\"))\n  .take(5)\n": `(. list_files(dir="src") filter((. _ ends_with(".go"))) take(5))`,
		"input": "(. input)",
	} {
		c, err := ParseChain("t.act", []byte(src))
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		if got := dump(c); got != want {
			t.Errorf("%q\n got %s\nwant %s", src, got, want)
		}
	}
	for _, src := range []string{"", "a == b", "a()\nb()", "do { a() }", "let x = 1"} {
		if _, err := ParseChain("t.act", []byte(src)); err == nil || err.Fix == "" {
			t.Errorf("%q: want error with fix, got %v", src, err)
		}
	}
}

func TestNestingIsCapped(t *testing.T) {
	n := 10000
	rep := func(open, close, mid string) string { return strings.Repeat(open, n) + mid + strings.Repeat(close, n) }
	for name, src := range map[string]string{
		"lists":  rep("[", "]", "1"),
		"parens": rep("(", ")", "1"),
		"not":    "then(" + strings.Repeat("not ", n) + "true)",
		"record": rep("{a: ", "}", "1"),
		"chains": rep("then(", ")", "1"),
		"type":   "check(" + rep("list<", ">", "int") + ")",
	} {
		_, err := ParseChain("t.act", []byte(src))
		if err == nil || err.Code != "parse_error" || !strings.Contains(err.Message, "nested more than") || err.Fix == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParseChain("t.act", []byte(rep2("[", "]", 100))); err != nil {
		t.Errorf("100 levels must parse: %v", err)
	}
}

func rep2(open, close string, n int) string {
	return strings.Repeat(open, n) + "1" + strings.Repeat(close, n)
}

func TestTruncatedInputNeverPanics(t *testing.T) {
	src := "GET(gh, \"/x/{a.len()}\").query({s: [1, 2], \"b\": 5s}).retry(2, safe)\n  .when(_.a > -1 and not _.b, check(list<{c: int?}>), else: f(x: \"\"\"m\n{y}\"\"\"))"
	for i := 0; i <= len(src); i++ {
		if _, err := ParseChain("t.act", []byte(src[:i])); err != nil && (err.Code == "" || err.Fix == "") {
			t.Errorf("prefix %q: bad error %+v", src[:i], err)
		}
	}
}
