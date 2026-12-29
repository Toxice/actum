package interp

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/value"
)

func init() { effects["ASK"] = askStep }

// message is the second argument: text, or a record that goes as data.
func (f *frame) message(s *ast.Step, q *host.AskRequest) *errs.Error {
	v, err := f.eval(s.Args[1].Value)
	if err != nil {
		return err
	}
	switch x := v.(type) {
	case string:
		q.Text = x
	case *value.Object:
		b, merr := value.Marshal(x)
		if merr != nil {
			return value.AsErr(merr, errs.New("type_error", "cannot send this record: "+merr.Error(), "send plain values only"))
		}
		q.Data = b
	default:
		return errs.New("type_error", "ASK needs the message as text or a record, got "+typeOf(v), "pass a str or a record (use .text() on a list or a number)")
	}
	return nil
}

// askStep sends one message to another agent over A2A (design 5.12). It is never retried.
func askStep(f *frame, s *ast.Step) (any, *errs.Error) {
	target, err := arg[string](f, s, 0, "the agent's URL")
	if err != nil {
		return nil, err
	}
	q := host.AskRequest{WantData: f.rt.Prog.Checked(f.act, s), Allow: f.perms.Host, Named: f.allowNames}
	if err := f.message(s, &q); err != nil {
		return nil, err
	}
	if strings.Contains(target, "://") {
		u, perr := url.Parse(target)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return nil, errs.New("validation_error", "cannot use "+strconv.Quote(f.short(target, 80))+" as an agent's URL", `write the full URL, such as "https://agent.example.com"`)
		}
		if err := f.allowed(u); err != nil {
			return nil, err
		}
		q.URL = target
	} else {
		name, _, _, ok := peers.Split(target)
		if !ok {
			return nil, peers.BadTarget(f.short(target, 80))
		}
		if !f.testing && !f.perms.MayAsk(name) {
			return nil, f.denied("ask peer "+name, "peer", name)
		}
		if _, ok := f.opt(s, "auth"); ok {
			return nil, errs.New("validation_error", "a connected agent takes no auth: the hub's key is used", "remove .auth(...)")
		}
		q.Peer = target
	}
	if f.testing {
		q.Allow = func(string) bool { return true }
		q.Named = q.Allow
	}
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
		e := f.shortened(err) // the agent's own words, which may be long
		if e.Code == "permission_denied" {
			e.Fix = f.allowFix(e.Fix)
		}
		return nil, e
	}
	return out, nil
}
