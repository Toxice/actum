package host

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
)

type chatCall struct {
	method, path string
	header       http.Header
	body         map[string]any
}

// chatServer answers every request with status and reply, and records what it got.
func chatServer(t *testing.T, status int, reply string) (string, *chatCall) {
	t.Helper()
	got := &chatCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.header = r.Method, r.URL.Path, r.Header.Clone()
		got.body = nil
		json.Unmarshal(b, &got.body)
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", got
}

func callChat(t *testing.T, q LLMRequest) (string, *errs.Error) {
	t.Helper()
	out, err := NewReal(t.TempDir(), nil).LLM(context.Background(), q)
	if err == nil {
		return out, nil
	}
	e, ok := err.(*errs.Error)
	if !ok {
		t.Fatalf("not an errs.Error: %v", err)
	}
	return out, e
}

const chatOK = `{"choices":[{"message":{"role":"assistant","content":"Hello"},"finish_reason":"stop"}]}`

func TestChatRequest(t *testing.T) {
	base, got := chatServer(t, 200, chatOK)
	out, err := callChat(t, LLMRequest{Vendor: "openai", Base: base, KeyName: "OPENAI_API_KEY", APIKey: "test-key", Model: "m", System: "be brief", Prompt: "hi"})
	if err != nil || out != "Hello" {
		t.Fatalf("%q %v", out, err)
	}
	if got.method != "POST" || got.path != "/v1/chat/completions" || got.header.Get("Authorization") != "Bearer test-key" || got.header.Get("x-api-key") != "" {
		t.Errorf("%s %s %v", got.method, got.path, got.header)
	}
	want := map[string]any{"model": "m", "messages": []any{
		map[string]any{"role": "system", "content": "be brief"}, map[string]any{"role": "user", "content": "hi"}}}
	if !reflect.DeepEqual(got.body, want) {
		t.Errorf("body %v", got.body)
	}
	// no key, a limit and a shape
	schema := map[string]any{"type": "object"}
	if _, err := callChat(t, LLMRequest{Vendor: "ollama", Base: base, Model: "m", Prompt: "hi", MaxTokens: 7, Schema: schema}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.header["Authorization"]; ok || got.body["max_completion_tokens"] != float64(7) || got.body["max_tokens"] != nil ||
		got.body["tools"] != nil || len(got.body["messages"].([]any)) != 1 {
		t.Errorf("%v %v", got.header, got.body)
	}
	wantFormat := map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "respond", "schema": schema}}
	if !reflect.DeepEqual(got.body["response_format"], wantFormat) {
		t.Errorf("response_format %v", got.body["response_format"])
	}
}

func TestChatReplies(t *testing.T) {
	for _, c := range []struct {
		name, key, reply string
		status           int
		msg, fix         string
		retry            bool
	}{
		{"cut off", "K", `{"choices":[{"message":{"content":"Hel"},"finish_reason":"length"}]}`, 200, "cut off at max_tokens", "max_tokens(n)", false},
		{"refusal", "K", `{"choices":[{"message":{"content":null,"refusal":"no way"},"finish_reason":"stop"}]}`, 200, "the model refused: no way", "", false},
		{"no choices", "K", `{"choices":[]}`, 200, "no text", "", false},
		{"empty object", "K", `{}`, 200, "no text", "", false},
		{"null content", "K", `{"choices":[{"message":{"content":null}}]}`, 200, "no text", "", false},
		{"empty content", "K", `{"choices":[{"message":{"content":""}}]}`, 200, "no text", "", false},
		{"not JSON", "K", `<html>`, 200, "not JSON", "", false},
		{"401", "GROQ_KEY", `{"error":{"message":"bad key"}}`, 401, "groq answered 401: bad key", "GROQ_KEY", false},
		{"403 without a key", "", `{"error":{"message":"denied"}}`, 403, "403: denied", "auth of the llm block", false},
		{"404", "K", `{"error":{"message":"no such model"}}`, 404, "no such model", "some-model", false},
		{"429", "K", `slow down`, 429, "429: slow down", "retry", true},
		{"500", "K", `{}`, 500, "500", "retry", true},
		{"400", "K", `{"error":{"message":"bad"}}`, 400, "400: bad", "read the message", false},
	} {
		base, _ := chatServer(t, c.status, c.reply)
		out, err := callChat(t, LLMRequest{Vendor: "groq", Base: base, KeyName: c.key, Model: "some-model", Prompt: "p"})
		if out != "" || err == nil || err.Code != "llm_error" {
			t.Fatalf("%s: %q %v", c.name, out, err)
		}
		status := c.status
		if status == 200 {
			status = 0
		}
		if !strings.Contains(err.Message, c.msg) || !strings.Contains(err.Fix, c.fix) || err.Status != status || err.Retryable != c.retry {
			t.Errorf("%s: %+v", c.name, err)
		}
	}
}

func TestChatUnreachable(t *testing.T) {
	_, err := callChat(t, LLMRequest{Vendor: "ollama", Base: "http://127.0.0.1:1/v1", Model: "m", Prompt: "p"})
	if err == nil || err.Code != "llm_error" || !err.Retryable || !strings.Contains(err.Fix, "start Ollama") {
		t.Fatalf("%+v", err)
	}
}
