package interp

import (
	"slices"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/value"
)

// refuse is why a Code Mode chain may not run at all. It is checked before anything runs, so a step that only
// sometimes runs cannot slip in, and catch cannot swallow the refusal.
func (rt *Runtime) refuse(c *ast.Chain) *errs.Error {
	var denied, misplaced *errs.Error
	const only = "a script can only call this server's actions and use lowercase steps; pass what it needs as action arguments"
	deny := func(pos errs.Pos, what string) {
		if denied == nil {
			denied = errs.At(pos, "permission_denied", "a Code Mode script "+what, only)
		}
	}
	env := func(x ast.Expr) { // env is an option, so as a step it has its own message
		if s, ok := x.(*ast.Step); ok && !s.Field && s.Name == "env" {
			deny(s.Pos, "cannot read the environment")
		}
	}
	ast.Walk(c, func(x ast.Expr) {
		switch x := x.(type) {
		case *ast.Chain:
			env(x.Head)
			for _, s := range x.Steps {
				env(s)
			}
		case *ast.Ref:
			if (rt.Prog.Secrets[x.Name] || rt.Prog.Settings[x.Name] != nil) && denied == nil {
				denied = errs.At(x.Pos, "unknown_name", "a Code Mode script has no secrets or settings, so no name "+x.Name, only)
			}
		case *ast.Step:
			if x.Field {
				return
			}
			spec, builtin := steps.Lookup(x.Name)
			allowed := spec.Options
			switch a := rt.Prog.Actions[x.Name]; {
			case builtin && (spec.Kind == steps.Effect || spec.Kind == steps.Decision):
				deny(x.Pos, "may not use "+x.Name)
			case !builtin && a != nil && a.Kind != "action":
				deny(x.Pos, "may not call the "+a.Kind+" "+a.Name)
			case !builtin:
				allowed = []string{"retry", "timeout", "catch"}
			}
			for _, o := range x.Opts {
				if !slices.Contains(allowed, o.Name) && misplaced == nil {
					misplaced = errs.At(o.Pos, "bad_option", x.Name+" takes no "+o.Name, "remove "+o.Name)
				}
			}
		}
	})
	if denied != nil {
		return denied
	}
	return misplaced
}

// seen is an action's result as a Code Mode script gets it: what an MCP client would get, secrets hidden. Else
// a script could split a secret up and carry it past the scrubber.
func (rt *Runtime) seen(v any) (any, *errs.Error) {
	b, err := value.Marshal(v)
	if err != nil {
		return nil, value.AsErr(err, errs.New("internal_error", "cannot encode the result: "+err.Error(), "return plain values (str, int, list, record)"))
	}
	s := rt.scrubText(string(b))
	if s == string(b) {
		return v, nil
	}
	if clean, err := value.Unmarshal([]byte(s)); err == nil {
		return clean, nil
	}
	return s, nil // hiding a numeric secret broke the JSON
}
