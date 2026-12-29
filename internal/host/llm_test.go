package host

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
)

// fakeAnthropic answers each POST with the next canned (status, body) and records the requests.
func fakeAnthropic(t *testing.T, replies ...[2]any) (*httptest.Server, *[]map[string]any, *[]http.Header) {
	t.Helper()
	var bodies []map[string]any
	var hdrs []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		bodies, hdrs = append(bodies, m), append(hdrs, r.Header.Clone())
		rep := replies[min(len(bodies)-1, len(replies)-1)]
		w.WriteHeader(rep[0].(int))
		io.WriteString(w, rep[1].(string))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OSTIO_ANTHROPIC_URL", srv.URL)
	return srv, &bodies, &hdrs
}

func TestLLMText(t *testing.T) {
	_, bodies, hdrs := fakeAnthropic(t, [2]any{200, `{"content":[{"type":"text","text":"Hel"},{"type":"text","text":"lo"}]}`})
	got, err := NewReal(t.TempDir(), nil).LLM(context.Background(), LLMRequest{Model: "claude-haiku-5-5", System: "be brief", Prompt: "hi", MaxTokens: 50, APIKey: "sk-test-key"})
	if err != nil || got != "Hello" {
		t.Fatalf("got %q, %v", got, err)
	}
	b, h := (*bodies)[0], (*hdrs)[0]
	if b["model"] != "claude-haiku-5-5" || b["system"] != "be brief" || b["max_tokens"] != float64(50) || b["tools"] != nil {
		t.Errorf("body = %v", b)
	}
	if h.Get("x-api-key") != "sk-test-key" || h.Get("anthropic-version") != "2023-06-01" {
		t.Errorf("headers = %v", h)
	}
}

func TestLLMSchema(t *testing.T) {
	_, bodies, _ := fakeAnthropic(t, [2]any{200, `{"content":[{"type":"text","text":"ok"},{"type":"tool_use","name":"respond","input":{"n":3}}]}`})
	schema := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}
	got, err := NewReal(t.TempDir(), nil).LLM(context.Background(), LLMRequest{Model: "claude-haiku-5-5", Prompt: "p", MaxTokens: 50, Schema: schema, APIKey: "k"})
	if err != nil || got != `{"n":3}` {
		t.Fatalf("got %q, %v", got, err)
	}
	b := (*bodies)[0]
	tc, _ := b["tool_choice"].(map[string]any)
	tools, _ := b["tools"].([]any)
	if tc["type"] != "tool" || tc["name"] != "respond" || len(tools) != 1 || tools[0].(map[string]any)["name"] != "respond" || tools[0].(map[string]any)["input_schema"] == nil {
		t.Errorf("body = %v", b)
	}
}

func TestLLMErrors(t *testing.T) {
	for _, c := range []struct {
		status int
		retry  bool
	}{{408, true}, {429, true}, {500, true}, {502, true}, {503, true}, {504, true}, {529, true}, {400, false}, {401, false}, {404, false}} {
		fakeAnthropic(t, [2]any{c.status, `{"type":"error","error":{"type":"x","message":"slow down sk-test-key?"}}`})
		_, err := NewReal(t.TempDir(), nil).LLM(context.Background(), LLMRequest{Prompt: "p", APIKey: "k"})
		e, ok := err.(*errs.Error)
		if !ok || e.Code != "llm_error" || e.Status != c.status || e.Retryable != c.retry || e.Fix == "" || !strings.Contains(e.Message, "slow down") {
			t.Errorf("status %d: err = %+v", c.status, err)
		}
	}
}

func TestLLMTruncated(t *testing.T) {
	for _, schema := range []map[string]any{nil, {"type": "object"}} {
		fakeAnthropic(t, [2]any{200, `{"stop_reason":"max_tokens","content":[{"type":"text","text":"cut of"}]}`})
		_, err := NewReal(t.TempDir(), nil).LLM(context.Background(), LLMRequest{Prompt: "p", Schema: schema, APIKey: "k"})
		if e, ok := err.(*errs.Error); !ok || e.Code != "llm_error" || !strings.Contains(e.Fix, "max_tokens") {
			t.Errorf("schema %v: err = %+v", schema, err)
		}
	}
}

func TestLLMNoToolReply(t *testing.T) {
	fakeAnthropic(t, [2]any{200, `{"content":[{"type":"text","text":"no"}]}`})
	_, err := NewReal(t.TempDir(), nil).LLM(context.Background(), LLMRequest{Prompt: "p", Schema: map[string]any{"type": "object"}, APIKey: "k"})
	if e, ok := err.(*errs.Error); !ok || e.Code != "llm_error" || e.Fix == "" {
		t.Fatalf("err = %+v", err)
	}
}
