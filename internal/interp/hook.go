package interp

import (
	"regexp"
	"strings"
	"sync"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/value"
)

func init() {
	for _, name := range []string{"DENY", "CONFIRM", "REWRITE", "NOTE"} {
		effects[name] = decide
	}
}

// decisions collects what one hook decided. Every decision is kept, so a later step cannot undo a DENY.
type decisions struct {
	mu        sync.Mutex // map runs items at once
	deny, ask *string
	rewrite   *value.Object // input.args with the hook's fields over it
	notes     []string
}

// decide records DENY, CONFIRM, REWRITE or NOTE and passes _ on.
func decide(f *frame, s *ast.Step) (any, *errs.Error) {
	if f.dec == nil {
		return nil, errs.New("bad_hook", s.Name+" is a hook decision", "use it in a hook block; in an action raise an error with FAIL(code, message)")
	}
	v, err := f.eval(s.Args[0].Value)
	if err != nil {
		return nil, err
	}
	d := f.dec
	d.mu.Lock()
	defer d.mu.Unlock()
	text := toStr(v)
	switch s.Name {
	case "DENY":
		if d.deny == nil {
			d.deny = &text
		}
	case "CONFIRM":
		if d.ask == nil {
			d.ask = &text
		}
	case "NOTE":
		if err := f.bytes(len(text)); err != nil {
			return nil, err
		}
		d.notes = append(d.notes, text)
	case "REWRITE":
		changes, ok := v.(*value.Object)
		if !ok {
			return nil, errs.New("type_error", "REWRITE needs a record of the arguments to change, got "+typeOf(v), `write REWRITE({command: "..."})`)
		}
		base := d.rewrite
		if base == nil {
			in, _ := f.input.(*value.Object)
			var args any
			if in != nil {
				args, _ = in.Get("args")
			}
			if base, ok = args.(*value.Object); !ok && args != nil {
				return nil, errs.New("type_error", "REWRITE can only change arguments that are a record, got "+typeOf(args), "use DENY for this tool")
			}
		}
		merged := value.NewObject()
		for _, o := range []*value.Object{base, changes} {
			if o == nil {
				continue
			}
			keys, vals := o.Entries()
			for i, k := range keys {
				merged.Set(k, vals[i])
			}
		}
		d.rewrite = merged
	}
	return f.it, nil
}

// record is {decision, reason?, args?, note?}, or nil for no opinion. The strictest decision names it.
func (d *decisions) record() any {
	o := value.NewObject()
	switch {
	case d.deny != nil:
		o.Set("decision", "deny")
		o.Set("reason", *d.deny)
	case d.ask != nil:
		o.Set("decision", "ask")
		o.Set("reason", *d.ask)
	case d.rewrite != nil:
		o.Set("decision", "rewrite")
	case d.notes != nil:
		o.Set("decision", "note")
	default:
		return nil
	}
	if d.deny == nil && d.rewrite != nil {
		o.Set("args", d.rewrite)
	}
	if d.notes != nil {
		o.Set("note", strings.Join(d.notes, "\n"))
	}
	return o
}

// guardTool runs the hooks of one event whose match names target, "server/tool", and gives the arguments to
// send. There is no user to ask here, so CONFIRM refuses like DENY (design 5.13).
func (f *frame) guardTool(on, target string, args, result any) (any, *errs.Error) {
	if f.inHook || f.rt.Prog.Entry == nil {
		return args, nil
	}
	for _, a := range f.rt.Prog.Entry.Actions { // file order, so the answer does not change between runs
		if a.Kind != "hook" || a.On != on {
			continue
		}
		re, rerr := regexp.Compile("^(?:" + a.Match + ")$")
		if rerr == nil && !re.MatchString(target) {
			continue
		}
		denied := func(why string) *errs.Error {
			return errs.New("hook_denied", "the hook "+a.Name+" refused TOOL "+target+": "+why, "change the call so the hook allows it, or change the hook")
		}
		if rerr != nil {
			return nil, denied("its match is not a regex")
		}
		in := value.NewObject()
		in.Set("tool", target)
		in.Set("args", args)
		if on == "after_tool" {
			in.Set("result", result)
		}
		in.Set("cwd", f.rt.Prog.Dir)
		v, err := f.call(a, in)
		if err != nil {
			if e := f.check(); e != nil { // the caller's own time ran out, not the hook's fault
				return nil, e
			}
			if a.Fail == "open" {
				f.rt.logLine(f.rt.scrubText("warning: hook " + a.Name + " failed and was skipped: " + err.Message))
				continue
			}
			return nil, denied(err.Message)
		}
		rec, ok := v.(*value.Object)
		if !ok {
			continue
		}
		if note, ok := rec.Get("note"); ok {
			f.rt.logLine(f.rt.scrubText("note from hook " + a.Name + ": " + toStr(note)))
		}
		switch d, _ := rec.Get("decision"); d {
		case "deny", "ask":
			reason, _ := rec.Get("reason")
			return nil, denied(toStr(reason))
		}
		if changed, ok := rec.Get("args"); ok {
			args = changed
		}
	}
	return args, nil
}
