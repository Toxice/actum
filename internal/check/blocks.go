package check

import (
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/steps"
	"github.com/toxice/ostio-cli/internal/types"
)

var (
	pascalRe = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	upperRe  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	// an llm name is what stands before the "/" of a model
	llmNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// hookInput names the fields a harness gives every hook (design 5.13).
var hookInput = []string{"tool", "args", "result", "session", "cwd"}

// blocks checks every loaded block, and the chains inside them.
func (c *checker) blocks() {
	p := c.p
	for _, f := range p.Files {
		for _, t := range f.Types {
			if !pascalRe.MatchString(t.Name) {
				c.add(t.Pos, "bad_name", "type name "+t.Name+" is not PascalCase", "use PascalCase, for example "+pascalize(t.Name))
			}
			c.fieldNames(t.Type)
		}
		for _, s := range f.Secrets {
			c.upperName(s.Pos, "secret", s.Name)
		}
		for _, s := range f.Settings {
			c.upperName(s.Pos, "setting", s.Name)
		}
		for _, m := range f.MCPs {
			if m.Auth != "" && !p.Secrets[m.Auth] {
				c.unknownSecret(m.Pos, m.Auth)
			}
		}
		for _, a := range f.APIs {
			c.api(a)
		}
		for _, l := range f.LLMs {
			c.llm(l)
		}
		for _, a := range f.Actions {
			if p.Actions[a.Name] == a {
				c.action(a)
			}
		}
	}
	for _, s := range p.Schedules {
		c.schedule(s)
	}
	if a := p.Actions["run_script"]; a != nil && a.Kind == "action" && p.Server != nil && p.Server.CodeMode {
		c.add(a.Pos, "duplicate_name", "codemode = true adds its own tool named run_script", "give the action another name")
	}
	for _, w := range p.Webhooks {
		switch {
		case w.Token == "":
			c.add(w.Pos, "webhook_token", "webhook "+w.Path+" has no token", "add token = SECRET_NAME to the webhook block")
		case !p.Secrets[w.Token]:
			c.unknownSecret(w.Pos, w.Token)
		}
		c.target(w.Pos, "webhook "+w.Path, w.Action)
	}
	if s := p.Server; s != nil && s.ModelPos.Line > 0 {
		c.model(s.ModelPos, s.Model)
	}
	if s := p.Server; s != nil && s.A2A != nil {
		a := s.A2A
		switch {
		case a.Actions == nil:
			c.add(a.Pos, "bad_block", "a2a has no action", "add action = the_action_to_run")
		case len(a.Actions) == 0:
			c.add(a.Pos, "bad_block", "a2a has an empty list of actions", "write actions = [the_action_to_run]")
		}
		for i, name := range a.Actions {
			if slices.Contains(a.Actions[:i], name) {
				c.add(a.Pos, "bad_block", "a2a lists "+name+" twice", "list "+name+" once")
				continue
			}
			c.target(a.Pos, "a2a", name)
		}
		if a.Turns < 1 || a.Turns > 200 {
			c.add(a.Pos, "bad_block", "a2a has turns = "+strconv.Itoa(a.Turns), "write a number from 1 to 200")
		}
		if a.Version == "" {
			c.add(a.Pos, "bad_block", "a2a has no version", `add version = "1.0.0"`)
		}
	}
	for _, t := range p.Tests {
		c.test(t)
	}
	c.missingSecrets()
}

func (c *checker) upperName(pos errs.Pos, kind, name string) {
	if !upperRe.MatchString(name) {
		c.add(pos, "bad_name", kind+" name "+name+" is not UPPER_CASE", "use UPPER_CASE, for example "+upperize(name))
	}
}

func (c *checker) unknownSecret(pos errs.Pos, name string) {
	c.add(pos, "unknown_secret", "the secret "+name+" is not declared", "declare it with: secret "+name)
}

// typ reports duplicate field names and unknown type names in a written type.
func (c *checker) typ(te ast.TypeExpr) {
	if te == nil {
		return
	}
	c.fieldNames(te)
	if _, err := types.FromAST(te, c.p.Types); err != nil {
		c.addErr(err)
	}
}

func (c *checker) fieldNames(te ast.TypeExpr) {
	switch t := te.(type) {
	case *ast.ListType:
		c.fieldNames(t.Elem)
	case *ast.MapType:
		c.fieldNames(t.Elem)
	case *ast.OptionalType:
		c.fieldNames(t.Inner)
	case *ast.RecordType:
		seen := map[string]bool{}
		for _, f := range t.Fields {
			c.once(seen, f.Pos, f.Name)
			c.fieldNames(f.Type)
		}
	}
}

func (c *checker) once(seen map[string]bool, pos errs.Pos, name string) {
	if seen[name] {
		c.add(pos, "duplicate_name", "the field "+name+" is declared twice", "keep one "+name+" field")
	}
	seen[name] = true
}

func (c *checker) action(a *ast.Action) {
	if _, isStep := steps.Lookup(a.Name); isStep {
		c.add(a.Pos, "bad_name", a.Name+" is the name of a built-in step or option", "give the "+a.Kind+" another name")
	} else if !errs.Snake.MatchString(a.Name) {
		c.add(a.Pos, "bad_name", a.Kind+" name "+a.Name+" is not snake_case", "use snake_case, for example "+snakeize(a.Name))
	}
	isAction := a.Kind == "action"
	if isAction && a.Desc == "" {
		c.add(a.Pos, "missing_description", "action "+a.Name+" has no description", `add description = "What this action does."`)
	}
	if isAction && a.Output == nil {
		c.add(a.Pos, "bad_block", "action "+a.Name+" has no output", "add output = Type or output { name: type }")
	}
	if a.Input != nil && len(a.Input) == 0 {
		c.add(a.Pos, "bad_block", "the input block of "+a.Name+" is empty", "add a field, or remove the input block")
	}
	seen := map[string]bool{}
	for _, in := range a.Input {
		c.once(seen, in.Pos, in.Name)
		c.typ(in.Type)
		if in.Default != nil {
			c.expect(in.Default, c.expr(in.Default, env{sc: newScope(nil), it: types.Any}), c.typeOf(in.Type), "the default of input "+in.Name)
		}
		if isAction && in.Desc == "" {
			typ := "str"
			if t, err := types.FromAST(in.Type, c.p.Types); err == nil {
				typ = t.String()
			}
			c.add(in.Pos, "missing_description", "input "+in.Name+" has no description", "write "+in.Name+": "+typ+` "what it is"`)
		}
	}
	c.typ(a.Output)
	if a.Kind == "hook" {
		c.hook(a)
	}
	if a.Body == nil {
		c.add(a.Pos, "bad_block", a.Kind+" "+a.Name+" has no do block", "add do { ... } with one chain of steps")
		return
	}
	c.act, c.in, c.input = a, a.Kind, c.inputType(a)
	got := c.expr(a.Body, env{sc: newScope(nil), it: c.input})
	c.locks(a)
	c.earlyRelease(a)
	c.unreachable(a)
	if a.Output != nil {
		c.expect(last(a.Body), got, c.typeOf(a.Output), "the result of "+a.Name)
	}
}

// decisionsOf lists what a hook may decide on each event (design 5.13).
var decisionsOf = map[string][]string{
	"before_tool": {"DENY", "CONFIRM", "REWRITE", "NOTE"},
	"after_tool":  {"DENY", "NOTE"},
	"stop":        {"DENY"},
}

// jsOnly is the regex syntax Go reads and the harness's JavaScript does not; such a hook would never fire there.
var jsOnly = regexp.MustCompile(`\(\?[^:]|\\[AzQ]|\[\[:`)

func (c *checker) hook(a *ast.Action) {
	bad := func(msg, fix string) { c.add(a.Pos, "bad_hook", "hook "+a.Name+" "+msg, fix) }
	switch {
	case decisionsOf[a.On] == nil:
		bad("has no event this harness knows", "write on = before_tool, after_tool or stop")
	case a.On == "stop":
		if a.Match != "" {
			bad("runs on stop, which has no tool to match", "remove match")
		}
	case a.Match == "":
		bad("has no match", `add match = "Bash", a regex over the whole tool name`)
	default:
		if _, err := regexp.Compile(a.Match); err != nil || jsOnly.MatchString(a.Match) {
			bad("has a match that is not a regex both Ostio and the harness read", `write plain regex syntax, such as "Edit|Write" or "files/delete.*"`)
		}
	}
}

// last is the step that gives a body its value, where an output mismatch is shown.
func last(x ast.Expr) ast.Expr {
	if b, ok := x.(*ast.Block); ok {
		return last(b.Body)
	}
	if ch, ok := x.(*ast.Chain); ok {
		if n := len(ch.Steps); n > 0 {
			return ch.Steps[n-1]
		}
		return ch.Head
	}
	return x
}

// target checks that a schedule, webhook or a2a block names an action.
func (c *checker) target(pos errs.Pos, who, name string) *ast.Action {
	a := c.p.Actions[name]
	if a != nil && a.Kind == "action" {
		return a
	}
	var names []string
	for _, t := range c.p.Tools() {
		names = append(names, t.Name)
	}
	msg := who + " names " + name + ", which is not an action"
	if a != nil {
		msg = who + " names " + name + ", which is a " + a.Kind + ", not an action"
	}
	c.add(pos, "unknown_name", msg, didYouMean(name, names, "name an action of this program"))
	return nil
}

func (c *checker) schedule(s *ast.Schedule) {
	if _, err := program.CronSpec(s); err != nil {
		c.addErr(err)
	}
	given, computed := map[string]bool{}, false
	if s.With != nil {
		ast.Walk(s.With, func(x ast.Expr) {
			switch x.(type) {
			case *ast.Ref, *ast.Step:
				computed = true
				c.add(x.P(), "validation_error", "with cannot be computed", "give each input a literal value")
			}
		})
		for _, k := range s.With.Keys {
			given[k] = true
		}
	}
	a := c.target(s.Pos, "schedule "+s.Name, s.Action)
	if a == nil {
		return
	}
	var all []string
	for _, in := range a.Input {
		all = append(all, in.Name)
		if i := slices.Index(withKeys(s), in.Name); i >= 0 && !computed {
			c.in, c.input = "config", nil
			v := s.With.Values[i]
			c.expect(v, c.expr(v, env{sc: newScope(nil), it: types.Any}), c.typeOf(in.Type), "the input "+in.Name+" of "+a.Name)
		}
		if c.required(in) && !given[in.Name] {
			c.add(s.Pos, "validation_error", "schedule "+s.Name+" does not give the input "+in.Name+" of "+a.Name, "add "+in.Name+" to with = {...}")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(given)) {
		if !slices.Contains(all, k) {
			c.add(s.With.Pos, "validation_error", a.Name+" has no input "+k, "the inputs of "+a.Name+" are: "+strings.Join(all, ", "))
		}
	}
}

func withKeys(s *ast.Schedule) []string {
	if s.With == nil {
		return nil
	}
	return s.With.Keys
}

func (c *checker) required(f ast.Field) bool {
	return f.Default == nil && !c.p.IsOptional(f)
}

// api checks the values of an api block: they exist before any action runs, so they cannot be computed.
func (c *checker) api(a *ast.API) {
	c.in, c.input = "config", nil
	e := env{sc: newScope(nil), it: types.Any}
	c.apiBase(a.Pos, a.Name, a.Base)
	if a.Auth != nil {
		const fix = "name a secret, as in auth = API_KEY, or auth = basic(USER, PASS) with secret names"
		if r, ok := a.Auth.(*ast.Ref); ok && len(r.Path) == 0 {
			if !c.p.Secrets[r.Name] {
				c.unknownSecret(r.Pos, r.Name)
			}
		} else if s, ok := basicCall(a.Auth); ok {
			c.basic(s, e)
		} else {
			c.add(a.Auth.P(), "type_error", "api "+a.Name+": auth is not a secret", fix)
		}
	}
	if a.Headers != nil {
		ast.Walk(a.Headers, func(x ast.Expr) {
			switch x := x.(type) {
			case *ast.Step:
				c.add(x.Pos, "type_error", "api headers cannot run a step", "use literal values or settings; set a computed header with .header(name, value) on the step")
			case *ast.Ref:
				c.ref(x, e)
			}
		})
	}
}

// llm checks an llm block. A key must not travel unencrypted, so plain http stays on this computer.
func (c *checker) llm(l *ast.LLM) {
	if !llmNameRe.MatchString(l.Name) {
		c.add(l.Pos, "bad_name", "llm name "+strconv.Quote(l.Name)+" is not lower-case letters, digits, - or _", `write a name a model can start with, as in llm "my-llm" { ... }`)
	}
	u, err := url.Parse(l.Base)
	ok := err == nil && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(l.Base, "?#")
	if ok {
		ip := net.ParseIP(u.Hostname())
		local := strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()
		ok = u.Scheme == "https" || u.Scheme == "http" && local
	}
	if !ok {
		c.add(l.Pos, "validation_error", "llm "+l.Name+": base is not an address a key can be sent to",
			`write base = "https://host/v1", or http://localhost for this computer, with no user, ? or #`)
	}
	if l.Auth != "" && !c.p.Secrets[l.Auth] {
		c.unknownSecret(l.Pos, l.Auth)
	}
}

// model checks a model name written out in the program, and notes the built-in key it needs.
func (c *checker) model(pos errs.Pos, model string) {
	v, _, err := c.p.Vendor(model)
	if err != nil {
		c.add(pos, err.Code, err.Message, err.Fix)
	} else if slices.Contains(program.LLMKeys, v.Key) {
		c.llmKeys = append(c.llmKeys, keyUse{pos, v.Key})
	}
}

// test checks the lines of a test: mock values, and the chains of call and expect.
func (c *checker) test(t *ast.Test) {
	c.act = nil
	c.in, c.input = "test", nil
	defer func() { c.anyArgs, c.lenient = false, false }()
	for _, l := range t.Lines {
		c.anyArgs, c.lenient = l.FailCode == "validation_error", l.FailCode != ""
		if l.Kind == "mock" {
			c.lenient = false
		}
		c.expr(l.X, env{sc: newScope(nil), it: types.Any})
	}
}
