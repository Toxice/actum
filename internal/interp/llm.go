package interp

import (
	"context"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

const (
	llmDefault   = "claude-haiku-5-5"
	llmMaxTokens = 1024
)

func init() { effects["LLM"] = llmStep }

// llmRequest reads the prompt and the options of an LLM step.
func (f *frame) llmRequest(s *ast.Step) (host.LLMRequest, *errs.Error) {
	var q host.LLMRequest
	var err *errs.Error
	if q.Prompt, err = arg[string](f, s, 0, "the prompt as text (use .text() on a value)"); err != nil {
		return q, err
	}
	h, err := f.host()
	if err != nil {
		return q, err
	}
	// the model: .model() on the step, else the server block, else OSTIO_MODEL, else the default
	model := llmDefault
	if m, ok := h.Getenv("OSTIO_MODEL"); ok && m != "" {
		model = m
	}
	if s := f.rt.Prog.Server; s != nil && s.ModelPos.Line > 0 {
		model = s.Model
	}
	for name, dst := range map[string]*string{"model": &model, "system": &q.System} {
		if o, ok := f.opt(s, name); ok {
			if *dst, err = arg[string](f, o, 0, "text"); err != nil {
				return q, err
			}
		}
	}
	if o, ok := f.opt(s, "max_tokens"); ok {
		n, err := arg[int64](f, o, 0, "a whole number of at least 1")
		if err == nil && n < 1 {
			err = errs.New("type_error", "max_tokens must be at least 1", "write max_tokens(500)")
		}
		if err != nil {
			return q, err
		}
		q.MaxTokens = int(n)
	}
	v, name, err := f.rt.Prog.Vendor(model)
	if err != nil {
		return q, err
	}
	q.Vendor, q.Base, q.KeyName, q.Model = v.Name, v.Base, v.Key, name
	if v.Base == "" && q.MaxTokens == 0 {
		q.MaxTokens = llmMaxTokens // the Messages API requires a limit; the others have their own
	}
	if v.Key != "" {
		if q.APIKey, err = f.rt.secret(v.Key); err != nil {
			return q, err
		}
	}
	return q, nil
}

// llmStep asks the model for text, or for a value of the shape the chain says it needs.
func llmStep(f *frame, s *ast.Step) (any, *errs.Error) {
	q, err := f.llmRequest(s)
	if err != nil {
		return nil, err
	}
	t, shaped := f.rt.Prog.LLMType(f.act, s)
	wrap := false // a Messages tool takes an object, so any other shape travels as {"value": ...}
	if shaped {
		q.Schema = types.JSONSchema(t)
		if q.Schema["type"] != "object" {
			wrap = true
			q.Schema = map[string]any{"type": "object", "properties": map[string]any{"value": q.Schema}, "required": []string{"value"}}
		}
	}
	o, err := f.sending(s, 0) // once: asking again after a bad answer is the same step
	if err != nil {
		return nil, err
	}
	prompt := q.Prompt
	for try := 0; ; try++ {
		var raw string
		if err := f.send(s, o, llmCall, func(ctx context.Context, _ int) error {
			out, e := f.rt.Host.LLM(ctx, q)
			raw = out
			return e
		}); err != nil {
			return nil, f.shortened(err)
		}
		if !shaped {
			return raw, nil
		}
		v, verr := decodeAs(t, raw, wrap)
		if verr == nil {
			return v, nil
		}
		if try == 1 { // the one automatic retry is used up
			return nil, errs.New("llm_error", "the model's answer does not match "+t.String()+" after one retry: "+verr.Message,
				"ask for something simpler, loosen the type, or use a stronger model with .model(name)")
		}
		q.Prompt = prompt + "\n\nYour previous answer was:\n" + raw + "\n\nIt was rejected: " + verr.Message + "\nAnswer again and fix that."
	}
}

func decodeAs(t types.Type, raw string, wrap bool) (any, *errs.Error) {
	v, err := value.Unmarshal([]byte(raw))
	if err != nil {
		return nil, errs.New("validation_error", "the answer is not JSON: "+err.Error(), "answer with JSON only")
	}
	if o, ok := v.(*value.Object); wrap && ok {
		if inner, there := o.Get("value"); there {
			v = inner
		}
	}
	return types.Validate(t, v, "$")
}
