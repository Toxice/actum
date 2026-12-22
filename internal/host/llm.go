package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/toxice/actum/internal/errs"
)

// LLMRequest is one Anthropic Messages call. Schema nil asks for text; otherwise the reply is the JSON input
// of the one tool `respond`. The key travels in this field only: it never reaches an error or a log.
type LLMRequest struct {
	Model, System, Prompt string
	MaxTokens             int
	Schema                map[string]any
	APIKey                string
}

const defaultAnthropicURL = "https://api.anthropic.com"

// LLM calls the Messages API. A non-2xx reply is an llm_error with Status set; 408, 429 and every 5xx are Retryable.
func (r *Real) LLM(ctx context.Context, q LLMRequest) (string, error) {
	body := map[string]any{"model": q.Model, "max_tokens": q.MaxTokens, "messages": []any{map[string]any{"role": "user", "content": q.Prompt}}}
	if q.System != "" {
		body["system"] = q.System
	}
	if q.Schema != nil {
		body["tools"] = []any{map[string]any{"name": "respond", "description": "Give the answer in this shape.", "input_schema": q.Schema}}
		body["tool_choice"] = map[string]any{"type": "tool", "name": "respond"}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", errs.New("llm_error", "cannot encode the request: "+err.Error(), "check the schema and the prompt")
	}
	base, _ := r.Getenv("ACTUM_ANTHROPIC_URL")
	if base == "" {
		base = defaultAnthropicURL
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/v1/messages", bytes.NewReader(b))
	if err != nil {
		return "", errs.New("llm_error", "cannot build the request: "+urlText(err), "check ACTUM_ANTHROPIC_URL")
	}
	req.Header.Set("x-api-key", q.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		e := errs.New("llm_error", "the LLM call failed: "+urlText(err), "check the network, then try again")
		e.Retryable = true
		return "", e
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		e := errs.New("llm_error", "reading the LLM reply failed: "+urlText(err), "try again")
		e.Retryable = true
		return "", e
	}
	if len(raw) > MaxBody {
		return "", tooLarge("the LLM reply")
	}
	if len(raw) > MaxBody {
		return "", tooLarge("the LLM reply")
	}
	var out struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type, Text, Name string
			Input            json.RawMessage
		}
		Error struct{ Message string }
	}
	jerr := json.Unmarshal(raw, &out)
	if resp.StatusCode/100 != 2 {
		msg := out.Error.Message
		if jerr != nil || msg == "" {
			msg = strings.ToValidUTF8(string(raw), "?") // the runtime scrubs it, then cuts it
		}
		e := errs.New("llm_error", fmt.Sprintf("the LLM answered %d: %s", resp.StatusCode, msg), llmFix(resp.StatusCode))
		e.Status = resp.StatusCode
		e.Retryable = busy(resp.StatusCode)
		return "", e
	}
	if jerr != nil {
		return "", errs.New("llm_error", "the LLM reply is not JSON: "+strings.ToValidUTF8(string(raw), "?"), "try again; if it keeps happening check ACTUM_ANTHROPIC_URL")
	}
	if out.StopReason == "max_tokens" {
		return "", errs.New("llm_error", "the reply was cut off at max_tokens", "raise it with .max_tokens(n), or ask for a shorter answer")
	}
	var text strings.Builder
	for _, c := range out.Content {
		switch {
		case c.Type == "tool_use" && c.Name == "respond" && q.Schema != nil:
			return string(c.Input), nil
		case c.Type == "text":
			text.WriteString(c.Text)
		}
	}
	if q.Schema != nil {
		return "", errs.New("llm_error", "the model did not answer in the requested shape", "ask again, make the type simpler, or raise .max_tokens(n)")
	}
	return text.String(), nil
}

// busy is a status that may pass by itself; 529 is Anthropic's "overloaded".
func busy(status int) bool { return status == 408 || status == 429 || status >= 500 }

func llmFix(status int) string {
	switch {
	case status == 401 || status == 403:
		return "check that ANTHROPIC_API_KEY is a valid key"
	case busy(status):
		return "the service is busy; add .retry(3) to the step, or try again later"
	case status == 404:
		return "check the model name in .model(name) or ACTUM_MODEL"
	}
	return "read the message above and fix the request"
}
