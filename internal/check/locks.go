package check

import (
	"slices"
	"strconv"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/program"
	"github.com/toxice/actum/internal/steps"
)

// locks warns about the key locks of a that are slow or can deadlock (design 5.9). It reads the steps in the
// order they run, taking every branch.
func (c *checker) locks(a *ast.Action) {
	locked := c.p.Locks(a)
	var held []program.Key
	ast.WalkAfter(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok {
			return
		}
		switch spec, _ := steps.Lookup(s.Name); {
		case s.Name == "KV" && locked[s]:
			k := program.KeyOf(s)
			if !slices.Contains(held, k) {
				held = append(held, k)
			}
			if len(held) > 1 && slices.ContainsFunc(held, func(k program.Key) bool { return k.Dynamic }) {
				c.warn(s.Pos, "dynamic_key_lock", a.Name+" holds more than one key at once, and a key is built at run time",
					"SAVE one key before you KV the next, or two calls that take them in opposite order stop each other")
			}
		case s.Name == "SAVE":
			held = slices.DeleteFunc(held, func(k program.Key) bool { return k.Text == program.KeyOf(s).Text })
		case len(held) > 0 && (spec.IO || c.p.Actions[s.Name] != nil && c.doesIO(c.p.Actions[s.Name], map[string]bool{})):
			c.warn(s.Pos, "lock_held_across_effect", "the key "+strconv.Quote(held[0].Text)+" stays locked while "+s.Name+" runs",
				"fetch first, then KV(key)...SAVE(key)")
		}
	})
}

// doesIO reports that a, or something it calls, makes a slow outside call.
func (c *checker) doesIO(a *ast.Action, seen map[string]bool) bool {
	seen[a.Name] = true
	found := false
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok {
			spec, _ := steps.Lookup(s.Name)
			found = found || spec.IO
		}
	})
	for _, name := range c.p.Calls(a) {
		found = found || !seen[name] && c.doesIO(c.p.Actions[name], seen)
	}
	return found
}
