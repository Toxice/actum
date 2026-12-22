package parser

import (
	"strings"
	"testing"

	"github.com/toxice/actum/internal/v1/ast"
)

func sxStmt(n any) string {
	switch n := n.(type) {
	case *ast.Block:
		return "(block" + sxs(n.Stmts) + ")"
	case *ast.Let:
		return "(let " + n.Name + " " + sx(n.Value) + ")"
	case *ast.Assign:
		return "(= " + sx(n.Target) + " " + sx(n.Value) + ")"
	case *ast.ExprStmt:
		return sx(n.X)
	case *ast.If:
		els := "nil"
		if n.Else != nil {
			els = sx(n.Else)
		}
		return "(if " + sx(n.Cond) + " " + sx(n.Then) + " " + els + ")"
	case *ast.For:
		return "(for [" + n.Key + "|" + n.Val + "] " + sx(n.Iter) + " " + sx(n.Body) + ")"
	case *ast.While:
		return "(while " + sx(n.Cond) + " " + sx(n.Body) + ")"
	case *ast.Return:
		if n.Value == nil {
			return "(return)"
		}
		return "(return " + sx(n.Value) + ")"
	case *ast.Fail:
		return "(fail " + sx(n.Code) + " " + sx(n.Msg) + " " + sx(n.Fix) + ")"
	case *ast.Try:
		return "(try " + sx(n.Body) + " " + n.ErrName + " " + sx(n.Catch) + ")"
	case *ast.Expect:
		return "(expect " + sx(n.Cond) + ")"
	}
	return "?"
}

func body(t *testing.T, src string) *ast.Block {
	t.Helper()
	b, err := ParseBlockBody("t.act", src)
	if err != nil {
		t.Fatalf("ParseBlockBody: %v (fix: %s)\n%s", err, err.Fix, src)
	}
	return b
}

func TestStatements(t *testing.T) {
	src := strings.Join([]string{
		`let x = 1`,                     // 1
		`x = x + 1`,                     // 2
		`x.a[0] = 5`,                    // 3
		`if x > 1 {`,                    // 4
		`  return`,                      // 5
		`} else if x == 1 {`,            // 6
		`  f(x)`,                        // 7
		`} else {`,                      // 8
		`  return {a: x}`,               // 9
		`}`,                             // 10
		`for item in items {`,           // 11
		`  g(item)`,                     // 12
		`}`,                             // 13
		`for i, item in items { g(i) }`, // 14
		`for k, v in {a: 1} { g(k) }`,   // 15
		`while x < 10 {`,                // 16
		`  x = x + 1`,                   // 17
		`}`,                             // 18
		`try {`,                         // 19
		`  fail("bad", "it broke", fix: "try again")`, // 20
		`} catch e {`,    // 21
		`  g(e.message)`, // 22
		`}`,              // 23
		`fail("c", "m")`, // 24
		`expect x == 2`,  // 25
		`return x ?? 0`,  // 26
	}, "\n")
	b := body(t, src)
	want := []struct {
		line int
		sx   string
	}{
		{1, "(let x 1)"},
		{2, "(= x (+ x 1))"},
		{3, "(= ([] (. x a) 0) 5)"},
		{4, "(if (> x 1) (block (return)) (if (== x 1) (block (call f x)) (block (return (rec a:x)))))"},
		{11, "(for [|item] items (block (call g item)))"},
		{14, "(for [i|item] items (block (call g i)))"},
		{15, "(for [k|v] (rec a:1) (block (call g k)))"},
		{16, "(while (< x 10) (block (= x (+ x 1))))"},
		{19, `(try (block (fail (str "bad") (str "it broke") (str "try again"))) e (block (call g (. e message))))`},
		{24, `(fail (str "c") (str "m") nil)`},
		{25, "(expect (== x 2))"},
		{26, "(return (?? x 0))"},
	}
	if len(b.Stmts) != len(want) {
		t.Fatalf("got %d statements, want %d: %s", len(b.Stmts), len(want), sx(b))
	}
	for i, w := range want {
		s := b.Stmts[i]
		if got := sx(s); got != w.sx {
			t.Errorf("stmt %d\n got %s\nwant %s", i, got, w.sx)
		}
		if s.P().Line != w.line || s.P().File != "t.act" {
			t.Errorf("stmt %d: pos %v, want line %d", i, s.P(), w.line)
		}
	}
	// nested statement positions
	ifs := b.Stmts[3].(*ast.If)
	if ifs.Then.Stmts[0].P().Line != 5 || ifs.Else.(*ast.If).Then.Stmts[0].P().Line != 7 {
		t.Errorf("nested positions: %v %v", ifs.Then.Stmts[0].P(), ifs.Else.(*ast.If).Then.Stmts[0].P())
	}
	tr := b.Stmts[8].(*ast.Try)
	if tr.Body.Stmts[0].P().Line != 20 || tr.Catch.Stmts[0].P().Line != 22 {
		t.Errorf("try positions: %v %v", tr.Body.Stmts[0].P(), tr.Catch.Stmts[0].P())
	}
}

func TestStatementsCRLF(t *testing.T) {
	b := body(t, "let x = 1\r\nif x == 1 {\r\n  return x\r\n}\r\nlet y = \"a {x}\"\r\n")
	if len(b.Stmts) != 3 || b.Stmts[2].P().Line != 5 {
		t.Fatalf("got %s", sx(b))
	}
}

func TestBlockEdges(t *testing.T) {
	for src, want := range map[string]string{
		"":                                "(block)",
		"\n\n// only a comment\n":         "(block)",
		"if a { b() }":                    "(if a (block (call b)) nil)",
		"if a {\n}":                       "(if a (block) nil)",
		"let f = (x) => {\n  return x\n}": "(block (let f (fn [x] (block (return x)))))",
		"return\nlet a = 1":               "(block (return) (let a 1))",
		`let r = {a: [1,
2]}`: "(block (let r (rec a:(list 1 2))))",
		"let v = a +\n b":       "(block (let v (+ a b)))",
		"rows |> f()\n  |> g()": "", // leading |> on a new line is not a continuation
	} {
		if want == "" {
			if _, err := ParseBlockBody("t.act", src); err == nil {
				t.Errorf("%q: want error", src)
			}
			continue
		}
		b := body(t, src)
		got := sx(b)
		if strings.HasPrefix(want, "(block") {
			if got != want {
				t.Errorf("%q\n got %s\nwant %s", src, got, want)
			}
		} else if got != "(block "+want+")" {
			t.Errorf("%q\n got %s\nwant %s", src, got, want)
		}
	}
}

func TestParseErrorFix(t *testing.T) {
	_, err := ParseBlockBody("t.act", "let = 3")
	if err == nil {
		t.Fatal("want error")
	}
	if err.Code != "parse_error" || !strings.Contains(err.Fix, "name") || err.Where != "t.act:1:5" {
		t.Fatalf("got %+v", err)
	}
}

func TestStatementErrors(t *testing.T) {
	for _, src := range []string{
		"let", "let x", "let x =", "let 1 = 2", "1 = 2", "f() = 2", "x +=",
		"if x = 1 { }", "if x", "if x {", "if x { } else", "if x { } else y",
		"if x { }\nelse { }",
		"for in xs { }", "for x xs { }", "for x in xs", "for x, in xs { }", "for 1 in xs { }",
		"while", "while x", "try { }", "try { } catch { }", "try { } catch e", "try",
		"fail", "fail()", `fail("c")`, `fail("a", "b", "c")`, `fail("a", "b", note: "c")`,
		`fail("a", "b", fix: "c", fix: "d")`,
		"expect", "x y", "f() g()", "}", "{ let x = 1 }", "mock x", "return return",
		"a\n}", "if x { y z }",
	} {
		_, err := ParseBlockBody("t.act", src)
		if err == nil {
			t.Errorf("%q: want error", src)
			continue
		}
		if err.Code != "parse_error" || err.Fix == "" || err.Where == "" {
			t.Errorf("%q: bad error record %+v", src, err)
		}
	}
}

func TestElseCatchOnNewLine(t *testing.T) {
	for _, tc := range []struct{ src, word string }{
		{"if a {\n}\nelse {\n}", "else"},
		{"try {\n}\ncatch e {\n}", "catch"},
	} {
		_, err := ParseBlockBody("t.act", tc.src)
		if err == nil || err.Code != "parse_error" {
			t.Fatalf("%q: want parse_error, got %v", tc.src, err)
		}
		want := "put '" + tc.word + "' on the same line as the closing }"
		if !strings.Contains(err.Fix, want) || err.Where != "t.act:3:1" {
			t.Errorf("%q: fix %q where %q, want fix containing %q", tc.src, err.Fix, err.Where, want)
		}
	}
}

// Every prefix of a program must give a clean result or a parse error, never a crash.
func TestTruncatedInputNeverPanics(t *testing.T) {
	src := "let x = {a: [1, 2], \"b\": f(\"s {y.z}\", k: 5s)}\nif x?.a > 1 and not y {\n  for i, v in xs |> g(1) {\n    return (q) => q as list<Row>\n  }\n} else { fail(\"c\", \"\"\"m\n{x}\"\"\") }\ntry { z = 1 } catch e { expect e.code == \"x\" }\n"
	for i := 0; i <= len(src); i++ {
		if _, err := ParseBlockBody("t.act", src[:i]); err != nil && (err.Code == "" || err.Fix == "") {
			t.Errorf("prefix %q: bad error %+v", src[:i], err)
		}
	}
}
