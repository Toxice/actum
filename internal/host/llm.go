package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
)

// LLMRequest is one call of a model. Base "" is Anthropic's Messages API; any other Base speaks OpenAI's chat
// format, and then Vendor and KeyName name the vendor and its key in errors. Schema nil asks for text;
// otherwise the reply is JSON of that shape. The key travels in APIKey only: it never reaches an error or a log.
type LLMRequest struct {
	Vendor, Base, KeyName string
	Model, System, Prompt string
	MaxTokens             int // 0 sends no limit
	Schema                map[string]any
	APIKey                string
}

const defaultAnthropicURL = "https://api.anthropic.com"

// LLM calls the Messages API. A non-2xx reply is an llm_error with Status set; 408, 429 and every 5xx are Retryable.
func (r *Real) LLM(ctx context.Context, q LLMRequest) (string, error) {
	if q.Base != "" {
		return chat(ctx, q)
	}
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
	base, _ := r.Getenv("OSTIO_ANTHROPIC_URL")
	if base == "" {
		base = defaultAnthropicURL
	}
	header := http.Header{}
	header.Set("x-api-key", q.APIKey)
	header.Set("anthropic-version", "2023-06-01")
	status, raw, serr := post(ctx, strings.TrimRight(base, "/")+"/v1/messages", b, header, "check OSTIO_ANTHROPIC_URL", "check the network, then try again")
	if serr != nil {
		return "", serr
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
	if status/100 != 2 {
		return "", statusError("the LLM", status, out.Error.Message, jerr, raw, llmFix(status))
	}
	if jerr != nil {
		return "", errs.New("llm_error", "the LLM reply is not JSON: "+strings.ToValidUTF8(string(raw), "?"), "try again; if it keeps happening check OSTIO_ANTHROPIC_URL")
	}
	if out.StopReason == "max_tokens" {
		return "", cutOff()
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

// post sends a JSON body and reads the whole reply. badURL and offline are the fixes for an address that is
// not one, and for a call that got no answer.
func post(ctx context.Context, url string, body []byte, header http.Header, badURL, offline string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errs.New("llm_error", "cannot build the request: "+urlText(err), badURL)
	}
	req.Header = header
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		e := errs.New("llm_error", "the LLM call failed: "+urlText(err), offline)
		e.Retryable = true
		return 0, nil, e
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		e := errs.New("llm_error", "reading the LLM reply failed: "+urlText(err), "try again")
		e.Retryable = true
		return 0, nil, e
	}
	if len(raw) > MaxBody {
		return 0, nil, tooLarge("the LLM reply")
	}
	return resp.StatusCode, raw, nil
}

// statusError is a non-2xx reply: the vendor's message, or the whole body when there is none.
func statusError(who string, status int, msg string, jerr error, raw []byte, fix string) *errs.Error {
	if jerr != nil || msg == "" {
		msg = strings.ToValidUTF8(string(raw), "?") // the runtime scrubs it, then cuts it
	}
	e := errs.New("llm_error", fmt.Sprintf("%s answered %d: %s", who, status, msg), fix)
	e.Status = status
	e.Retryable = busy(status)
	return e
}

func cutOff() *errs.Error {
	return errs.New("llm_error", "the reply was cut off at max_tokens", "raise it with .max_tokens(n), or ask for a shorter answer")
}

// chat calls a vendor in OpenAI's format. The limit goes as max_completion_tokens, which newer models require.
func chat(ctx context.Context, q LLMRequest) (string, error) {
	msgs := []any{map[string]any{"role": "user", "content": q.Prompt}}
	if q.System != "" {
		msgs = append([]any{map[string]any{"role": "system", "content": q.System}}, msgs...)
	}
	body := map[string]any{"model": q.Model, "messages": msgs}
	if q.MaxTokens > 0 {
		body["max_completion_tokens"] = q.MaxTokens
	}
	if q.Schema != nil {
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "respond", "schema": q.Schema}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", errs.New("llm_error", "cannot encode the request: "+err.Error(), "check the schema and the prompt")
	}
	header := http.Header{}
	if q.APIKey != "" {
		header.Set("authorization", "Bearer "+q.APIKey)
	}
	offline := "check the network and the address of " + q.Vendor + ", then try again"
	if q.Vendor == "ollama" {
		offline = "start Ollama on this computer (ollama serve), then try again"
	}
	status, raw, serr := post(ctx, q.Base+"/chat/completions", b, header, "check the base of the llm block "+q.Vendor, offline)
	if serr != nil {
		return "", serr
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage
				Refusal string
			}
			FinishReason string `json:"finish_reason"`
		}
		Error struct{ Message string }
	}
	jerr := json.Unmarshal(raw, &out) // a part of another shape stays empty; the rest is still read
	if status/100 != 2 {
		var list []struct{ Error struct{ Message string } } // Gemini sends its errors in an array
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 && list[0].Error.Message != "" {
			out.Error, jerr = list[0].Error, nil
		}
		return "", statusError(q.Vendor, status, out.Error.Message, jerr, raw, chatFix(status, q))
	}
	if !json.Valid(raw) {
		return "", errs.New("llm_error", "the reply of "+q.Vendor+" is not JSON: "+strings.ToValidUTF8(string(raw), "?"), "try again; if it keeps happening check the address of "+q.Vendor)
	}
	if len(out.Choices) > 0 {
		c := out.Choices[0]
		switch {
		case c.FinishReason == "length":
			return "", cutOff()
		case c.FinishReason == "content_filter":
			return "", errs.New("llm_error", "the content filter of "+q.Vendor+" stopped the answer", "change the prompt, or use another model with .model(name)")
		case c.Message.Refusal != "":
			return "", errs.New("llm_error", "the model refused: "+c.Message.Refusal, "change the prompt, or use another model with .model(name)")
		}
		if text := contentText(c.Message.Content); text != "" {
			if m := fence.FindStringSubmatch(text); m != nil && q.Schema != nil {
				return m[1], nil
			}
			return text, nil
		}
	}
	if out.Error.Message != "" {
		return "", errs.New("llm_error", q.Vendor+" answered with an error: "+out.Error.Message, "read the message above and fix the request")
	}
	return "", errs.New("llm_error", q.Vendor+" answered with no text", "try again, or use another model with .model(name)")
}

// fence is the Markdown code fence some models put around JSON although a schema was sent.
var fence = regexp.MustCompile("(?s)^\\s*```(?:json)?\\s*([{\\[].*[}\\]])\\s*```\\s*$")

// contentText is a reply's content: a string, or a list of parts of which the text ones count.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s // null gives ""
	}
	var parts []struct{ Type, Text string }
	_ = json.Unmarshal(raw, &parts) // any other shape has no text
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func chatFix(status int, q LLMRequest) string {
	switch {
	case (status == 401 || status == 403) && q.KeyName == "":
		return "the request was sent without a key; check the auth of the llm block " + q.Vendor
	case status == 401 || status == 403:
		return "check that " + q.KeyName + " is a valid key"
	case status == 404:
		return "check that " + q.Vendor + " has a model named " + q.Model + "; it is set by .model(name), the server block's model or OSTIO_MODEL"
	}
	return llmFix(status) // the rest is the same for every vendor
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
		return "check the model name in .model(name) or OSTIO_MODEL"
	}
	return "read the message above and fix the request"
}
