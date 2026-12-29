package program

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
)

func TestLLMType(t *testing.T) {
	const contact, row = "{name: str}", "{n: int}"
	for _, c := range []struct{ output, chain, want string }{
		{"Contact", `LLM("x")`, contact},
		{"Contact", `LLM("x").system("s").retry(2)`, contact},
		{"Contact", `LLM("x").as(a).tap(LOG("y"))`, contact},
		{"Contact", `input.LLM("x")`, contact},
		{"Contact", `LLM("x").check(Row).then(1)`, row},
		{"Contact", `LLM("x").retry(1).as(a).check(Row)`, row},
		{"Contact", `then(LLM("x").check(Row))`, row},
		{"Contact", `LLM("x").trim()`, ""},
		{"Contact", `then(LLM("x"))`, ""},
		{"str", `LLM("x")`, ""},
		{"str?", `LLM("x")`, ""},
		{"any", `LLM("x")`, ""},
		{"int", `LLM("x")`, "int"},
		{"Contact", "let p = \"x\"\nLLM(p)", contact},
		{"Contact", "let r = LLM(\"x\")\nr", contact},
		{"Contact", "let r = LLM(\"x\").check(Row)\n{name: \"a\"}", row},
		{"Contact", "let r = LLM(\"x\")\n{name: r}", ""},
	} {
		src := "type Contact = {name: str}\ntype Row = {n: int}\naction \"a\" { description = \"d\", output = " + c.output + ", do { " + c.chain + " } }\n"
		path := filepath.Join(t.TempDir(), "t.act")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		p, errList := Load(path)
		if len(errList) > 0 {
			t.Fatalf("%s: %v", c.chain, errList)
		}
		a := p.Actions["a"]
		var step *ast.Step
		ast.Walk(a.Body, func(x ast.Expr) {
			if s, ok := x.(*ast.Step); ok && s.Name == "LLM" {
				step = s
			}
		})
		got := ""
		if typ, ok := p.LLMType(a, step); ok {
			got = typ.String()
		}
		if got != c.want {
			t.Errorf("output %s, %s: got %q, want %q", c.output, c.chain, got, c.want)
		}
	}
}
