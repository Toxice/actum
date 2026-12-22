package interp

import (
	"time"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/value"
)

func init() {
	effects["NOW"] = func(f *frame, _ *ast.Step) (any, *errs.Error) {
		h, err := f.host()
		if err != nil {
			return nil, err
		}
		return h.Now().UTC().Format(time.RFC3339), nil
	}
	effects["UUID"] = func(f *frame, _ *ast.Step) (any, *errs.Error) {
		h, err := f.host()
		if err != nil {
			return nil, err
		}
		return h.UUID(), nil
	}
	effects["LOG"] = logStep
}

func (f *frame) host() (host.Host, *errs.Error) {
	if f.rt.Host == nil {
		return nil, errs.New("internal_error", "this run has no host for outside calls", "run the file with the actum command, or give the Runtime a host")
	}
	return f.rt.Host, nil
}

// logStep writes a JSON line to stderr and keeps _.
func logStep(f *frame, s *ast.Step) (any, *errs.Error) {
	v, err := f.eval(s.Args[0].Value)
	if err != nil {
		return nil, err
	}
	line := value.NewObject()
	line.Set("time", time.Now().UTC().Format(time.RFC3339Nano))
	line.Set("message", toStr(v))
	b, merr := value.Marshal(line)
	if merr != nil {
		return nil, value.AsErr(merr, errs.New("type_error", "cannot log this value: "+merr.Error(), "log plain values only"))
	}
	f.rt.logLine(f.rt.scrubText(string(b)))
	return f.it, nil
}
