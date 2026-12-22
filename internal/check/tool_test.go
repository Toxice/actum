package check

import "testing"

func TestToolAndLLMChecks(t *testing.T) {
	const top = `mcp "files" { stdio = "x" }
`
	for _, c := range []struct{ chain, want string }{
		{`TOOL("files/read", {})`, ""},
		{`TOOL("files/{input.x}", {})`, ""},
		{`TOOL(input.x, {})`, ""},
		{`TOOL("other/read", {})`, "unknown_name"},
		{`TOOL("other/{input.x}", {})`, "unknown_name"},
		{`TOOL("files", {})`, "type_error"},
		{`LLM("x").trim()`, ""},
		{`LLM("x").keys()`, "type_error"}, // without a schema the answer is text
		{`LLM("x").check({a: str}).keys()`, ""},
	} {
		es := hard(checkSrc(t, top+`script "t" { input { x: str }, allow { mcp = ["files"] }, do { `+c.chain+` } }`))
		got := ""
		if len(es) > 0 {
			got = es[0].Code
		}
		if got != c.want || len(es) > 1 {
			t.Errorf("%s: got %v, want %q", c.chain, es, c.want)
		}
	}
}
