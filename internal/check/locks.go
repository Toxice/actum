package check

import (
	"slices"
	"strconv"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/steps"
)

// locks warns about the key locks of a that are slow or can deadlock (design 5.9). It reads the steps in the
// order they run, taking every branch.
func (c *checker) locks(a *ast.Action) {
	locked := c.p.Locks(a)
	var held []program.Key
	ast.WalkAfter(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok || s.Field {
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

// earlyRelease warns about a SAVE of a key that was last read in a called block or a map item. Each of those is a
// scope of its own, so the lock it took is gone before the save and another call's update can be lost.
func (c *checker) earlyRelease(a *ast.Action) {
	// in is the map step whose item each node runs in; nil is the block itself
	in := map[ast.Expr]*ast.Step{}
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok && !s.Field && s.Name == "map" {
			for _, arg := range s.Args {
				ast.Walk(arg.Value, func(y ast.Expr) { in[y] = s })
			}
		}
	})
	covers := func(read, save *ast.Step) bool { // is the lock taken in read still held in save?
		for ; save != read; save = in[save] {
			if save == nil {
				return false
			}
		}
		return true
	}
	gone := &ast.Step{}              // the scope of a called block, which has ended
	read := map[string][]*ast.Step{} // literal key -> the scopes that read it since it was last saved
	save := func(k string, s *ast.Step) {
		if len(read[k]) > 0 && !slices.ContainsFunc(read[k], func(r *ast.Step) bool { return covers(r, in[s]) }) {
			c.warn(s.Pos, "lock_released_early", "the key "+strconv.Quote(k)+" was read in a called block or a map item, so its lock is gone before this save and another update can be lost",
				"read and save in one chain: KV(key)...SAVE(key)")
		}
		read[k] = slices.DeleteFunc(read[k], func(r *ast.Step) bool { return r == gone || covers(in[s], r) })
	}
	ast.WalkAfter(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok || s.Field {
			return
		}
		switch callee := c.p.Actions[s.Name]; {
		case s.Name == "KV" || s.Name == "SAVE":
			if k := program.KeyOf(s); !k.Dynamic && s.Name == "KV" {
				read[k.Text] = append(read[k.Text], in[s])
			} else if !k.Dynamic {
				save(k.Text, s)
			}
		case callee != nil && callee.Kind != "hook":
			reads := c.p.Keys(callee, "KV")
			for _, k := range c.p.Keys(callee, "SAVE") {
				if !k.Dynamic && !slices.Contains(reads, k) { // else the callee reads and saves it itself
					save(k.Text, s)
				}
			}
			for _, k := range reads {
				if !k.Dynamic {
					read[k.Text] = append(read[k.Text], gone)
				}
			}
		}
	})
}

// doesIO reports that a, or something it calls, makes a slow outside call.
func (c *checker) doesIO(a *ast.Action, seen map[string]bool) bool {
	seen[a.Name] = true
	found := false
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok && !s.Field {
			spec, _ := steps.Lookup(s.Name)
			found = found || spec.IO
		}
	})
	for _, name := range c.p.Calls(a) {
		found = found || !seen[name] && c.doesIO(c.p.Actions[name], seen)
	}
	return found
}
