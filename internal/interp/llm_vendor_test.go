package interp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/host"
)

type chatFake struct {
	llmServer   // reqs and replies
	auth, paths []string
}

func chatReply(s string) [2]any {
	b, _ := json.Marshal(s)
	return [2]any{200, `{"choices":[{"message":{"content":` + string(b) + `},"finish_reason":"stop"}]}`}
}

// start serves the OpenAI format and returns the base of an llm block.
func (l *chatFake) start(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		l.mu.Lock()
		n := len(l.reqs)
		l.reqs, l.auth, l.paths = append(l.reqs, m), append(l.auth, r.Header.Get("Authorization")), append(l.paths, r.URL.Path)
		rep := l.replies[min(n, len(l.replies)-1)]
		l.mu.Unlock()
		w.WriteHeader(rep[0].(int))
		io.WriteString(w, rep[1].(string))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// vendorRT builds a runtime with every LLM key set, and a fake Anthropic API for names without a block.
func vendorRT(t *testing.T, claude *llmServer, src string) *Runtime {
	t.Helper()
	claude.start(t)
	t.Setenv("ANTHROPIC_API_KEY", "claude-test-key")
	t.Setenv("OPENAI_API_KEY", "openai-test-key")
	t.Setenv("GEMINI_API_KEY", "gemini-test-key")
	rt := newRT(t, src, host.NewReal(t.TempDir(), nil))
	rt.SetRetrySleep(func(time.Duration) {})
	return rt
}

type captureLLM struct {
	host.Host
	got host.LLMRequest
}

func (c *captureLLM) LLM(_ context.Context, q host.LLMRequest) (string, error) {
	c.got = q
	return "x", nil
}

func llmBlock(name, base, auth string) string {
	if auth != "" {
		return "secret " + auth + "\nllm \"" + name + "\" { base = \"" + base + "\", auth = " + auth + " }\n"
	}
	return "llm \"" + name + "\" { base = \"" + base + "\" }\n"
}

func TestLLMModelOrder(t *testing.T) {
	chat := &chatFake{llmServer: llmServer{replies: [][2]any{chatReply("x")}}}
	claude := &llmServer{replies: [][2]any{textReply("x")}}
	block := llmBlock("local", chat.start(t), "")
	server := `server "s" { model = "local/from-server" }` + "\n"
	for _, c := range []struct{ env, decls, chain, claude, chat string }{
		{"", block, `LLM("a")`, "claude-haiku-5-5", ""},
		{"from-env", block, `LLM("a")`, "from-env", ""},
		{"local/from-env", block, `LLM("a")`, "", "from-env"},
		{"local/from-env", server + block, `LLM("a")`, "", "from-server"},
		{"local/from-env", server + block, `LLM("a").model("claude/from-step")`, "from-step", ""},
		{"", server + block, `LLM("a").model("local/some-org/some-model")`, "", "some-org/some-model"},
	} {
		claude.reqs, chat.reqs = nil, nil
		t.Setenv("OSTIO_MODEL", c.env)
		call(t, vendorRT(t, claude, c.decls+one(c.chain)), "t", "")
		sent := func(l *llmServer) string {
			if len(l.reqs) == 0 {
				return ""
			}
			return l.reqs[0]["model"].(string)
		}
		if sent(claude) != c.claude || sent(&chat.llmServer) != c.chat {
			t.Errorf("%+v: claude %q, chat %q", c, sent(claude), sent(&chat.llmServer))
		}
	}
}

func TestLLMKeysAndLimits(t *testing.T) {
	chat := &chatFake{llmServer: llmServer{replies: [][2]any{chatReply("x")}}}
	claude := &llmServer{replies: [][2]any{textReply("x")}}
	base := chat.start(t)
	t.Setenv("OSTIO_MODEL", "")
	t.Setenv("GROQ_KEY", "groq-test-key")
	src := llmBlock("groq", base+"/", "GROQ_KEY") + llmBlock("local", base, "")
	call(t, vendorRT(t, claude, src+one(`[LLM("a").model("groq/m")]`)), "t", "")
	call(t, vendorRT(t, claude, src+one(`[LLM("b").model("local/m").max_tokens(9)]`)), "t", "")
	call(t, vendorRT(t, claude, src+one(`[LLM("c")]`)), "t", "")
	if len(chat.reqs) != 2 || chat.auth[0] != "Bearer groq-test-key" || chat.auth[1] != "" || chat.paths[0] != "/v1/chat/completions" {
		t.Fatalf("auth %q paths %q", chat.auth, chat.paths)
	}
	if chat.reqs[0]["max_completion_tokens"] != nil || chat.reqs[1]["max_completion_tokens"] != float64(9) {
		t.Errorf("limits %v", chat.reqs)
	}
	if len(claude.reqs) != 1 || claude.keys[0] != "claude-test-key" || claude.reqs[0]["max_tokens"] != float64(1024) {
		t.Errorf("claude %v %q", claude.reqs, claude.keys)
	}
}

func TestLLMBuiltInVendorRequest(t *testing.T) {
	// the real addresses are never called: only the request is built
	for model, key := range map[string]string{"openai/m": "openai-test-key", "gemini/m": "gemini-test-key", "ollama/m": ""} {
		p := vendorRT(t, &llmServer{replies: [][2]any{textReply("x")}}, one(`LLM("a").model("`+model+`")`))
		h := &captureLLM{Host: p.Host}
		p.Host = h
		call(t, p, "t", "")
		if h.got.APIKey != key || h.got.Model != "m" || h.got.Base == "" || h.got.MaxTokens != 0 || h.got.Vendor+"/m" != model {
			t.Errorf("%s: %+v", model, h.got)
		}
	}
}

func TestLLMVendorErrors(t *testing.T) {
	t.Setenv("OSTIO_MODEL", "")
	claude := &llmServer{replies: [][2]any{textReply("x")}}
	// a name built while running
	rt := vendorRT(t, claude, `action "t" { description = "d", input { v: str "v" }, output = any, do { LLM("a").model("{input.v}/m") } }`)
	_, err := rt.Call(t.Context(), "t", obj(t, `{"v":"nope"}`))
	if err == nil || err.Code != "unknown_name" || !strings.Contains(err.Fix, "openai") || len(claude.reqs) != 0 {
		t.Fatalf("%+v reqs=%d", err, len(claude.reqs))
	}
	for model, key := range map[string]string{"openai/m": "OPENAI_API_KEY", "gemini/m": "GEMINI_API_KEY", "m": "ANTHROPIC_API_KEY", "groq/m": "GROQ_KEY"} {
		rt := vendorRT(t, claude, llmBlock("groq", "http://127.0.0.1:1", "GROQ_KEY")+one(`LLM("a").model("`+model+`")`))
		t.Setenv("GROQ_KEY", "")
		os.Unsetenv("GROQ_KEY")
		delete(rt.Secrets, key)
		if err := llmErr(t, rt); err.Code != "missing_secret" || !strings.Contains(err.Fix, key) {
			t.Errorf("%s: %+v", model, err)
		}
	}
}

func TestLLMVendorTypedRetry(t *testing.T) {
	t.Setenv("OSTIO_MODEL", "")
	chat := &chatFake{llmServer: llmServer{replies: [][2]any{chatReply(`{"value":[{"name":"a","n":"x"}]}`), chatReply(`{"value":[{"name":"a","n":1}]}`)}}}
	src := llmBlock("local", chat.start(t), "") + `server "s" { model = "local/m" }` + "\n" + ask("list<Row>", `LLM("rows")`)
	rt := vendorRT(t, &llmServer{replies: [][2]any{textReply("x")}}, src)
	if got := call(t, rt, "t", ""); got != `[{"name":"a","n":1}]` || len(chat.reqs) != 2 {
		t.Fatalf("got %s reqs=%d", got, len(chat.reqs))
	}
	format := chat.reqs[0]["response_format"].(map[string]any)["json_schema"].(map[string]any)
	if format["schema"].(map[string]any)["type"] != "object" {
		t.Errorf("schema %v", format)
	}
}

func TestLLMEveryKeyScrubbed(t *testing.T) {
	t.Setenv("OSTIO_MODEL", "")
	t.Setenv("GROQ_KEY", "groq-test-key")
	keys := []string{"claude-test-key", "openai-test-key", "gemini-test-key", "groq-test-key"}
	chat := &chatFake{llmServer: llmServer{replies: [][2]any{{401, `{"error":{"message":"` + strings.Join(keys, " ") + `"}}`}}}}
	src := llmBlock("groq", chat.start(t), "GROQ_KEY") + one(`LLM("a").model("groq/m")`)
	err := llmErr(t, vendorRT(t, &llmServer{replies: [][2]any{textReply("x")}}, src))
	if err.Status != 401 {
		t.Fatalf("%+v", err)
	}
	for _, k := range keys {
		if strings.Contains(err.Message+err.Fix, k) {
			t.Errorf("leaked %s: %+v", k, err)
		}
	}
}
