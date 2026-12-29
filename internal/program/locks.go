package program

import (
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
)

// Key is the key argument of a KV or SAVE step as written. Dynamic: it is built at run time, so Text is only
// its spelling.
type Key struct {
	Text    string
	Dynamic bool
}

func KeyOf(s *ast.Step) Key {
	if len(s.Args) == 0 {
		return Key{}
	}
	x := s.Args[0].Value
	str, ok := x.(*ast.Str)
	if !ok {
		return Key{Text: spelled(x), Dynamic: true}
	}
	var k Key
	var b strings.Builder
	for _, p := range str.Parts {
		if p.X != nil {
			k.Dynamic = true
			b.WriteString("{" + spelled(p.X) + "}")
		}
		b.WriteString(p.Text)
	}
	k.Text = b.String()
	return k
}

// spelled is x as text, enough to tell that two keys are written the same way. Other forms never match.
func spelled(x ast.Expr) string {
	switch x := x.(type) {
	case *ast.Ref:
		return strings.Join(append([]string{x.Name}, x.Path...), ".")
	case *ast.Chain:
		out := spelled(x.Head)
		for _, s := range x.Steps {
			if s.Field {
				out += "." + s.Name
				continue
			}
			if len(s.Args) > 0 {
				return x.Pos.String()
			}
			out += "." + s.Name + "()"
		}
		return out
	}
	return x.P().String()
}

// Keys lists the keys that a, and everything it calls, may KV or SAVE; step is the one asked for.
func (p *Program) Keys(a *ast.Action, step string) []Key { return p.keys(a, step, map[string]bool{}) }

func (p *Program) keys(a *ast.Action, step string, seen map[string]bool) []Key {
	if seen[a.Name] {
		return nil
	}
	seen[a.Name] = true
	var out []Key
	ast.Walk(a.Body, func(x ast.Expr) {
		if s, ok := x.(*ast.Step); ok && !s.Field && s.Name == step {
			out = append(out, KeyOf(s))
		}
	})
	for _, name := range p.Calls(a) {
		out = append(out, p.keys(p.Actions[name], step, seen)...)
	}
	return out
}

// Locks lists the KV steps of a that take their key's lock (design 5.9): those with a SAVE of the key later
// in a, written there or in something a calls. A key built at run time may be any key, so it always matches.
func (p *Program) Locks(a *ast.Action) map[*ast.Step]bool {
	out := map[*ast.Step]bool{}
	var open []*ast.Step // the KV steps no SAVE has matched yet
	ast.WalkAfter(a.Body, func(x ast.Expr) {
		s, ok := x.(*ast.Step)
		if !ok || s.Field {
			return
		}
		var saved []Key
		switch callee := p.Actions[s.Name]; {
		case s.Name == "KV":
			open = append(open, s)
		case s.Name == "SAVE":
			saved = []Key{KeyOf(s)}
		case callee != nil && callee.Kind != "hook":
			saved = p.Keys(callee, "SAVE")
		}
		for _, k := range saved {
			for _, kv := range open {
				if mine := KeyOf(kv); k.Dynamic || mine.Dynamic || k.Text == mine.Text {
					out[kv] = true
				}
			}
		}
	})
	return out
}
