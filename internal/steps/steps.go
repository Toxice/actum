// Package steps is the one list of every step and option (design 5.4). The parser, checker, evaluator and
// grammar tests all read it.
package steps

import (
	"slices"
	"strings"
)

type Kind int

const (
	Effect   Kind = iota // UPPERCASE: does something outside
	Decision             // a hook decision
	Pure                 // lowercase transform
	Option               // changes the step before it
)

type Spec struct {
	Name     string
	Kind     Kind
	Min, Max int      // positional args; Max -1 = any number
	Named    []string // named args
	Options  []string // options this step accepts
	IO       bool     // slow outside call
	Plain    bool     // plain retry(n) is allowed
	HeadOnly bool     // only starts a chain
}

var table = map[string]Spec{}

// add registers the space-separated names with one shape.
func add(k Kind, names string, min, max int, options string) {
	for _, n := range strings.Fields(names) {
		table[n] = Spec{Name: n, Kind: k, Min: min, Max: max, Options: strings.Fields(options)}
	}
}

func set(names string, f func(*Spec)) {
	for _, n := range strings.Fields(names) {
		s := table[n]
		f(&s)
		table[n] = s
	}
}

func init() {
	const http = "retry timeout auth header query raw catch"
	add(Effect, "GET HEAD OPTIONS DELETE", 1, 2, http)
	add(Effect, "POST PUT PATCH", 1, 3, http)
	add(Effect, "GRPC", 2, 2, "retry timeout auth header proto catch")
	add(Effect, "ASK", 2, 2, "timeout auth raw catch")
	add(Effect, "TOOL", 2, 2, "retry timeout catch")
	add(Effect, "RUN", 1, 2, "retry timeout cwd stdin env catch")
	add(Effect, "LLM", 1, 1, "retry timeout system model max_tokens catch")
	add(Effect, "READ", 1, 1, "catch")
	add(Effect, "WRITE", 2, 2, "catch")
	add(Effect, "KV", 1, 2, "")
	add(Effect, "SAVE LOG", 1, 1, "")
	add(Effect, "NOW UUID", 0, 0, "")
	add(Effect, "FAIL", 2, 2, "")
	add(Decision, "DENY CONFIRM REWRITE NOTE", 1, 1, "")

	add(Pure, "then map", 1, 1, "catch")
	add(Pure, "tap as check filter find any all sort_by take append join range get or contains starts_with ends_with matches merge", 1, 1, "")
	add(Pure, "when", 2, -1, "")
	add(Pure, "reverse first len sum min max unique keys values json text trim lower upper", 0, 0, "")
	add(Pure, "last split", 0, 1, "")
	add(Pure, "pick omit", 1, -1, "")
	add(Pure, "replace", 2, 2, "")

	add(Option, "retry catch", 1, 2, "")
	add(Option, "header", 2, 2, "")
	add(Option, "timeout auth query proto system model max_tokens cwd stdin env limit", 1, 1, "")
	add(Option, "raw", 0, 0, "")

	set("map", func(s *Spec) { s.Options = []string{"limit", "catch"} })
	set("FAIL", func(s *Spec) { s.Named = []string{"fix"} })
	set("when", func(s *Spec) { s.Named = []string{"else"} })
	set("GET HEAD OPTIONS DELETE POST PUT PATCH GRPC ASK TOOL RUN LLM READ WRITE", func(s *Spec) { s.IO = true })
	set("GET HEAD OPTIONS LLM", func(s *Spec) { s.Plain = true })
	set("range", func(s *Spec) { s.HeadOnly = true })
}

// Lookup finds a step or option; an action or script name is not in the table.
func Lookup(name string) (Spec, bool) {
	s, ok := table[name]
	return s, ok
}

// Names lists the names of the given kinds, sorted.
func Names(k ...Kind) []string {
	var out []string
	for n, s := range table {
		if slices.Contains(k, s.Kind) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}
