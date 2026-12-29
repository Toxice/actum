package check

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/types"
)

// takes is what one argument of a built-in step or option may be at run time (L6).
type takes struct {
	kinds string // of kindOf, space separated
	min   int64  // the smallest literal int
}

var (
	text    = takes{kinds: "str"}
	record  = takes{kinds: "record"}
	list    = takes{kinds: "list"}
	whole   = takes{kinds: "int"}
	atLeast = takes{kinds: "int", min: 1}
	body    = takes{kinds: "str record list null"}
	message = takes{kinds: "str record"}
)

// argTypes lists, by step or option name, what each argument takes; -1 stands for every argument.
var argTypes = map[string]map[int]takes{
	"GET": {0: text}, "HEAD": {0: text}, "OPTIONS": {0: text}, "DELETE": {0: text},
	"POST": {0: text, 1: body}, "PUT": {0: text, 1: body}, "PATCH": {0: text, 1: body},
	"ASK": {0: text, 1: message}, "GRPC": {0: text}, "TOOL": {0: text, 1: record}, "RUN": {0: text, 1: list},
	"LLM": {0: text}, "READ": {0: text}, "WRITE": {0: text, 1: text}, "KV": {0: text}, "SAVE": {0: text},
	"REWRITE": {0: record}, "merge": {0: record}, "range": {0: whole}, "take": {0: whole}, "last": {0: whole},
	"join": {0: text}, "split": {0: text}, "starts_with": {0: text}, "ends_with": {0: text}, "matches": {0: text},
	"replace": {0: text, 1: text}, "get": {0: text}, "pick": {-1: text}, "omit": {-1: text},
	// options
	"retry": {0: whole}, "timeout": {0: {kinds: "duration"}}, "limit": {0: atLeast}, "max_tokens": {0: atLeast},
	"query": {0: record}, "env": {0: record}, "model": {0: text}, "system": {0: text}, "cwd": {0: text}, "stdin": {0: text},
}

var kindNames = map[string]string{"str": "a str", "int": "an int", "record": "a record", "list": "a list", "duration": "a duration such as 30s", "str record list null": "a record, a list or a str", "str record": "a str or a record"}

// kindOf is the run-time kind of a type, "" when the checker cannot be sure of it.
func kindOf(t types.Type) string {
	switch t.(type) {
	case *types.Enum:
		return "str"
	case *types.Record, *types.Map:
		return "record"
	case *types.List:
		return "list"
	}
	switch t {
	case types.Str, types.Int, types.Float, types.Bool, types.Null, types.Duration, types.Secret:
		return t.String()
	}
	return ""
}

// fits reports whether a value of type t could be one of kinds. Only a sure mismatch says no.
func fits(t types.Type, kinds []string) bool {
	switch x := t.(type) {
	case *types.Optional:
		return fits(x.Inner, kinds)
	case *types.Union:
		return slices.ContainsFunc(x.Alts, func(a types.Type) bool { return fits(a, kinds) })
	}
	k := kindOf(t)
	return k == "" || slices.Contains(kinds, k)
}

// argument checks argument i of the step or option called name, whose type is t.
func (c *checker) argument(name string, i int, x ast.Expr, t types.Type) {
	want, ok := argTypes[name][i]
	if !ok {
		want, ok = argTypes[name][-1]
	}
	if !ok || c.lenient {
		return
	}
	if !fits(t, strings.Fields(want.kinds)) {
		c.add(x.P(), "type_error", name+" needs "+kindNames[want.kinds]+", got "+t.String(), "pass "+kindNames[want.kinds])
		return
	}
	if str, ok := bare(x).(*ast.Str); ok && name == "model" {
		if model, whole := literal(str); whole {
			c.model(str.Pos, model)
		}
	}
	if str, ok := bare(x).(*ast.Str); ok && name == "ASK" && i == 0 {
		if target, whole := literal(str); whole && !strings.Contains(target, "://") {
			if _, _, _, three := peers.Split(target); !three {
				e := peers.BadTarget(target)
				c.add(str.Pos, e.Code, e.Message, e.Fix)
			}
		}
	}
	lit, ok := bare(x).(*ast.Lit)
	if !ok {
		return
	}
	switch v := lit.Value.(type) {
	case int64:
		if want.kinds == "int" && v < want.min {
			c.add(x.P(), "type_error", name+" needs a number that is "+strconv.FormatInt(want.min, 10)+" or more", "pass "+strconv.FormatInt(want.min, 10)+" or more")
		}
	case time.Duration:
		if name == "timeout" && v <= 0 {
			c.add(x.P(), "type_error", "timeout needs a duration longer than zero", "write timeout(30s)")
		}
	}
}

// headerValue checks a header value written out in place: a str, a number or a secret.
func (c *checker) headerValue(x ast.Expr) {
	bad := false
	switch v := bare(x).(type) {
	case *ast.Record, *ast.List:
		bad = true
	case *ast.Lit:
		_, duration := v.Value.(time.Duration)
		bad = duration || v.Value == nil
	}
	if bad && !c.lenient {
		c.add(x.P(), "type_error", "a header value must be a str or a secret", "pass text")
	}
}

// apiPath checks what is written of the path after an api name: one leading "/" and no scheme.
func (c *checker) apiPath(x ast.Expr) {
	str, ok := bare(x).(*ast.Str)
	if !ok || c.lenient {
		return
	}
	var lead, all strings.Builder
	first := true
	for _, part := range str.Parts {
		first = first && part.X == nil
		if first {
			lead.WriteString(part.Text)
		}
		all.WriteString(part.Text)
		all.WriteString(" ")
	}
	p := lead.String()
	if p == "" && !first {
		return // it starts with a {...}
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.Contains(all.String(), "://") {
		c.add(str.Pos, "validation_error", "the path of an api must start with one / and hold no scheme", `write a path such as "/items"; send a URL as a value with .query({...})`)
	}
}

// apiBase checks the base of an api block.
func (c *checker) apiBase(pos errs.Pos, name, base string) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		c.add(pos, "validation_error", "api "+name+": base is not an http or https URL", `write it whole, as in base = "https://api.example.com"`)
	}
}
