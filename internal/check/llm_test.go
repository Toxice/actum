package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLLMVendorRules(t *testing.T) {
	llm := func(base string) string { return block(`llm "x" { base = "` + base + `" }`) }
	runRules(t, []rule{
		{"base without host", llm("https://"), "validation_error", "https://"},
		{"base without scheme", llm("api.example.com/v1"), "validation_error", "https://"},
		{"plain http elsewhere", llm("http://api.example.com/v1"), "validation_error", "https://"},
		{"http to a name like localhost", llm("http://localhost.example.com/v1"), "validation_error", "https://"},
		{"other scheme", llm("ftp://h"), "validation_error", "https://"},
		{"user in base", llm("https://u:p@h/v1"), "validation_error", "https://"},
		{"query in base", llm("https://h/v1?key=1"), "validation_error", "https://"},
		{"fragment in base", llm("https://h/v1#a"), "validation_error", "https://"},
		{"undeclared auth", block(`llm "x" { base = "https://h", auth = NOPE }`), "unknown_secret", "secret NOPE"},
		{"server model", block(`server "s" { model = "nope/m" }`), "unknown_name", `llm "nope"`},
		{"empty server model", block(`server "s" { model = "" }`), "validation_error", ""},
		{"step model", act(`LLM("x").model("nope/m")`), "unknown_name", "openai"},
		{"step model without a name", act(`LLM("x").model("openai/")`), "validation_error", ""},
	})
	for _, base := range []string{"https://h/v1", "http://localhost:1234/v1", "http://127.0.0.1/v1", "http://[::1]:8/v1"} {
		if es := hard(checkSrc(t, llm(base))); len(es) != 0 {
			t.Errorf("%s: %v", base, es)
		}
	}
	// the error is where the name is written
	for src, where := range map[string]string{
		"server \"s\" {\n  model = \"nope/m\"\n}":                          ":2:11",
		"script \"s\" {\n  do {\n    LLM(\"x\").model(\"nope/m\")\n  }\n}": ":3:20",
	} {
		if es := hard(checkSrc(t, src)); len(es) != 1 || !strings.HasSuffix(es[0].Where, where) {
			t.Errorf("want %s: %+v", where, es)
		}
	}
}

func TestMissingLLMKeyWarning(t *testing.T) {
	for _, n := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
	warnings := func(src string) string {
		var out []string
		for _, e := range checkSrc(t, src) {
			if e.Code == "missing_secret" && e.Warning {
				out = append(out, e.Message)
			}
		}
		return strings.Join(out, "; ")
	}
	const two = `script "s" { do { [LLM("a").model("openai/m"), LLM("b").model("openai/n")] } }`
	if got := warnings(two); got != "the secret OPENAI_API_KEY is not set" {
		t.Errorf("once per key: %q", got)
	}
	if got := warnings(`server "s" { model = "gemini/m" }`); !strings.Contains(got, "GEMINI_API_KEY") {
		t.Errorf("server model: %q", got)
	}
	if got := warnings("secret OPENAI_API_KEY\n" + two); strings.Count(got, "OPENAI_API_KEY") != 1 {
		t.Errorf("declared too: %q", got)
	}
	// nothing written, or a vendor without a key: no warning
	for _, src := range []string{`script "s" { do { LLM("a") } }`, `server "s" { model = "ollama/m" }`, `llm "x" { base = "https://h" }` + "\n" + `server "s" { model = "x/m" }`} {
		if got := warnings(src); got != "" {
			t.Errorf("%s: %q", src, got)
		}
	}
	t.Setenv("OPENAI_API_KEY", "v")
	if got := warnings(two); got != "" {
		t.Errorf("set: %q", got)
	}
	// .env next to the file counts
	os.Unsetenv("OPENAI_API_KEY")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.act"), []byte(two), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("OPENAI_API_KEY=v\n"), 0o644)
	if es := checkFile(t, filepath.Join(dir, "a.act")); len(es) != 0 {
		t.Errorf(".env: %v", es)
	}
}

func TestLLMBlockNameRule(t *testing.T) {
	llm := func(name string) string { return block(`llm "` + name + `" { base = "https://h" }`) }
	var rules []rule
	for _, n := range []string{"", "a/b", " x", "OpenAI"} {
		rules = append(rules, rule{"name " + n, llm(n), "bad_name", `llm "my-llm"`})
	}
	runRules(t, rules)
	for _, n := range []string{"groq", "my-llm_2", "4o"} {
		if es := hard(checkSrc(t, llm(n))); len(es) != 0 {
			t.Errorf("%s: %v", n, es)
		}
	}
}
