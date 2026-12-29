package interp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
)

// A child process gets no secret it was not handed: not a declared one, a webhook token, OSTIO_TOKEN or the
// LLM key (design 5.6).
func TestRunChildGetsNoSecrets(t *testing.T) {
	for _, n := range []string{"STRIPE_KEY", "FORM_TOKEN", "OSTIO_TOKEN", "OSTIO_A2A_TOKEN", "ANTHROPIC_API_KEY", "TOK"} {
		t.Setenv(n, "value-of-"+n)
	}
	t.Setenv("PLAIN_VAR", "kept")
	if runtime.GOOS == "windows" {
		t.Setenv("Mixed_Case_Key", "value-of-mixed")
	}
	bare := `RUN(` + strconv.Quote(filepath.ToSlash(os.Args[0])) + `, ["-test.run=^TestLocalHelper$"])`
	rt, _ := folder(t, `secret STRIPE_KEY
secret FORM_TOKEN
secret TOK
secret MIXED_CASE_KEY
webhook "/form" { token = FORM_TOKEN, action = t }
`+one(`[`+bare+`.env({OSTIO_HELPER: "env"}), `+bare+`.env({OSTIO_HELPER: "env", STRIPE_KEY: TOK})]`), nil)
	rt.Log = io.Discard
	got := call(t, rt, "t", "")
	if want := `["set: PLAIN_VAR","set: STRIPE_KEY PLAIN_VAR"]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// with no env(...) at all
	rt, _ = folder(t, "secret STRIPE_KEY\n"+one(bare), nil)
	t.Setenv("OSTIO_HELPER", "env")
	v, err := rt.Call(context.Background(), "t", nil)
	if s, _ := v.(string); err != nil || strings.Contains(s, "STRIPE_KEY") || strings.Contains(s, "OSTIO_TOKEN") {
		t.Errorf("bare RUN: %v %v", v, err)
	}
}

// A RUN program gets no LLM key. A stdio MCP server keeps the OpenAI and Gemini keys unless the file names them.
func TestLLMKeysOfChildren(t *testing.T) {
	names := []string{"OSTIO_TOKEN", "OSTIO_A2A_TOKEN", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"}
	for _, n := range names {
		t.Setenv(n, "value-of-"+n)
	}
	const mcp = `mcp "gh" { stdio = "some-server" }` + "\n"
	for _, c := range []struct{ decls, mcpSees string }{
		{"", "OPENAI_API_KEY GEMINI_API_KEY"},
		{"secret OPENAI_API_KEY\n", "GEMINI_API_KEY"},
		{"secret GEMINI_API_KEY\nwebhook \"/f\" { token = GEMINI_API_KEY, action = t }\n", "OPENAI_API_KEY"},
		{"webhook \"/f\" { token = OPENAI_API_KEY, action = t }\n", "GEMINI_API_KEY"},
	} {
		h := &mcpHost{call: func(string, string, any) (any, error) { return "x", nil }}
		rt := newRT(t, c.decls+mcp+one(`TOOL("gh/x", {})`), h)
		call(t, rt, "t", "")
		if h.calls != 1 {
			t.Fatalf("%q: no MCP call", c.decls)
		}
		if got := seen(host.ChildEnv(h.srv.Hide), names); got != c.mcpSees {
			t.Errorf("%q: MCP server sees %q, want %q", c.decls, got, c.mcpSees)
		}
		if got := seen(host.ChildEnv(rt.Prog.SecretEnv()), names); got != "" {
			t.Errorf("%q: RUN program sees %q", c.decls, got)
		}
	}
}

// seen is which of names are set in env.
func seen(env, names []string) string {
	var out []string
	for _, n := range names {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, n+"=") }) {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}
