package interp

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
)

func init() { effects["ASK"] = askStep }

// askStep sends one message to another agent over A2A (design 5.12). It is never retried.
func askStep(f *frame, s *ast.Step) (any, *errs.Error) {
	target, err := arg[string](f, s, 0, "the agent's URL")
	if err != nil {
		return nil, err
	}
	text, err := arg[string](f, s, 1, "the message as text (use .text() on a value)")
	if err != nil {
		return nil, err
	}
	u, perr := url.Parse(target)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errs.New("validation_error", "cannot use "+strconv.Quote(f.short(target, 80))+" as an agent's URL", `write the full URL, such as "https://agent.example.com"`)
	}
	if err := f.allowed(u); err != nil {
		return nil, err
	}
	q := host.AskRequest{URL: target, Text: text, WantData: f.rt.Prog.Checked(f.act, s), Allow: f.perms.Host}
	_, q.Raw = f.opt(s, "raw")
	if o, ok := f.opt(s, "auth"); ok {
		a, err := f.authorization(o.Args[0].Value)
		if err != nil {
			return nil, err
		}
		scheme, rest, _ := strings.Cut(a, " ")
		if scheme == "Bearer" {
			q.Token = rest
		} else {
			q.Basic = rest
		}
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	var out any
	err = f.attempt(s, askCall, func(ctx context.Context, _ int) error {
		v, e := h.Ask(ctx, q)
		out = v
		return e
	})
	if err != nil {
		if err.Code == "a2a_error" {
			c := *err
			c.Message = f.short(c.Message, snippetMax) // the agent's own words, which may be long
			return nil, &c
		}
		return nil, err
	}
	return out, nil
}
