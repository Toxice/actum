package program

import (
	"slices"
	"strings"
	"testing"
)

func TestVendor(t *testing.T) {
	p, errs := load(t, map[string]string{"a.act": `use "./b.act"
secret GROQ_KEY
llm "groq" { base = "https://api.groq.com/openai/v1/", auth = GROQ_KEY }
`, "b.act": `llm "local" { base = "http://127.0.0.1:9000/v1" }`})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, c := range []struct{ model, vendor, base, key, name string }{
		{"claude-haiku-5-5", "claude", "", "ANTHROPIC_API_KEY", "claude-haiku-5-5"},
		{"claude/m", "claude", "", "ANTHROPIC_API_KEY", "m"},
		{"openai/m", "openai", "https://api.openai.com/v1", "OPENAI_API_KEY", "m"},
		{"gemini/m", "gemini", "https://generativelanguage.googleapis.com/v1beta/openai", "GEMINI_API_KEY", "m"},
		{"ollama/m:7b", "ollama", "http://localhost:11434/v1", "", "m:7b"},
		{"groq/some-org/some-model", "groq", "https://api.groq.com/openai/v1", "GROQ_KEY", "some-org/some-model"},
		{"local/m", "local", "http://127.0.0.1:9000/v1", "", "m"},
	} {
		v, name, err := p.Vendor(c.model)
		if err != nil || v != (Vendor{c.vendor, c.base, c.key}) || name != c.name {
			t.Errorf("%s: %+v %q %v", c.model, v, name, err)
		}
	}
	_, _, err := p.Vendor("nope/x")
	if err == nil || err.Code != "unknown_name" {
		t.Fatalf("nope/x: %v", err)
	}
	for _, want := range []string{"claude", "openai", "gemini", "ollama", "groq", "local", `llm "nope"`} {
		if !strings.Contains(err.Fix, want) {
			t.Errorf("fix %q does not say %s", err.Fix, want)
		}
	}
	for _, model := range []string{"openai/", "", "groq/"} {
		if _, _, err := p.Vendor(model); err == nil || err.Code != "validation_error" || !strings.Contains(err.Message, "no model after") {
			t.Errorf("%q: %v", model, err)
		}
	}
}

func TestLLMBlockNames(t *testing.T) {
	const x = `llm "x" { base = "https://h" }` + "\n"
	for name, files := range map[string]map[string]string{
		"already declared": {"a.act": x + x},
		"already":          {"a.act": `use "./b.act"` + "\n" + x, "b.act": x},
		"is built in":      {"a.act": `llm "openai" { base = "https://h" }`},
	} {
		if _, errs := load(t, files); len(errs) != 1 || errs[0].Code != "duplicate_name" || !strings.Contains(errs[0].Message, name) {
			t.Errorf("%s: %v", name, errs)
		}
	}
	for _, n := range []string{"claude", "gemini", "ollama"} {
		if _, errs := load(t, map[string]string{"a.act": `llm "` + n + `" { base = "https://h" }`}); codes(errs) != "duplicate_name" {
			t.Errorf("%s: %v", n, errs)
		}
	}
}

func TestSecretEnvHidesEveryLLMKey(t *testing.T) {
	p, _ := load(t, map[string]string{"a.act": "secret K\n"})
	got := p.SecretEnv()
	for _, n := range []string{"ACTUM_TOKEN", "ACTUM_A2A_TOKEN", "K", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"} {
		if !slices.Contains(got, n) {
			t.Errorf("%s missing from %v", n, got)
		}
	}
}
