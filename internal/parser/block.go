package parser

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/lexer"
	"github.com/toxice/ostio-cli/internal/types"
)

// Parse parses one .act file: a list of top-level blocks (design 5.2).
func Parse(file string, src []byte) (*ast.File, *errs.Error) {
	p, err := newParser(file, string(src))
	if err != nil {
		return nil, err
	}
	clean := bytes.ReplaceAll(bytes.TrimPrefix(src, []byte("\xEF\xBB\xBF")), []byte("\r\n"), []byte("\n"))
	p.lines = strings.Split(string(clean), "\n")
	f := &ast.File{Path: file}
	if err := p.run(func() { p.topLevel(f) }); err != nil {
		return nil, err
	}
	return f, nil
}

var blockWords = []string{"use", "server", "secret", "setting", "type", "api", "mcp", "llm", "action", "script", "hook", "schedule", "webhook", "test"}

func (p *parser) topLevel(f *ast.File) {
	for {
		p.skipNewlines()
		t := p.peek()
		if t.Kind == lexer.EOF {
			return
		}
		p.block(f)
		if t := p.peek(); t.Kind != lexer.Newline && t.Kind != lexer.EOF {
			p.fail(t.Pos, "unexpected "+describe(t)+" after the block", "start each top-level block on its own line")
		}
	}
}

func (p *parser) block(f *ast.File) {
	t := p.peek()
	if t.Kind != lexer.Ident || !slices.Contains(blockWords, t.Text) {
		fix := "a file is a list of blocks: " + strings.Join(blockWords, ", ")
		if t.Text == "let" {
			fix = "let bindings go inside a do { ... } block (or name a step's value with .as(name) inside a chain)"
		} else if c := types.Closest(t.Text, blockWords); c != "" {
			fix = "did you mean " + c + "? " + fix
		}
		p.fail(t.Pos, "expected a top-level block, found "+describe(t), fix)
	}
	p.next()
	switch t.Text {
	case "use":
		s := p.peek()
		if !isStr(s.Kind) {
			p.fail(s.Pos, "expected a file path in quotes after use", `write use "./other.act"`)
		}
		f.Uses = append(f.Uses, ast.Use{Pos: t.Pos, Path: p.plainStr(p.next())})
	case "secret":
		f.Secrets = append(f.Secrets, ast.Secret{Pos: t.Pos, Name: p.name("a secret name", "write secret API_KEY").Text})
	case "setting":
		s := ast.Setting{Pos: t.Pos, Name: p.name("a setting name", `write setting SKU or setting SKU = "sku-1"`).Text}
		if p.accept(lexer.Assign) {
			s.Default, s.HasDefault = literalValue(p, p.literal()), true
		}
		f.Settings = append(f.Settings, s)
	case "type":
		name := p.name("a type name", "write type Row = {name: str}")
		p.expect(lexer.Assign, "write = and the type, as in: type "+name.Text+" = {name: str}")
		p.skipNewlines()
		f.Types = append(f.Types, ast.TypeDecl{Pos: t.Pos, Name: name.Text, Type: p.typeExpr()})
	case "server":
		f.Servers = append(f.Servers, p.server(t.Pos))
	case "api":
		f.APIs = append(f.APIs, p.api(t.Pos))
	case "mcp":
		f.MCPs = append(f.MCPs, p.mcp(t.Pos))
	case "llm":
		f.LLMs = append(f.LLMs, p.llm(t.Pos))
	case "action", "script", "hook":
		f.Actions = append(f.Actions, p.action(t.Pos, t.Text))
	case "schedule":
		f.Schedules = append(f.Schedules, p.schedule(t.Pos))
	case "webhook":
		f.Webhooks = append(f.Webhooks, p.webhook(t.Pos))
	case "test":
		f.Tests = append(f.Tests, p.test(t.Pos))
	}
}

func (p *parser) name(what, fix string) lexer.Token {
	t := p.peek()
	if t.Kind != lexer.Ident {
		p.fail(t.Pos, "expected "+what+", found "+describe(t), fix)
	}
	return p.next()
}

// blockName reads the quoted name of a block.
func (p *parser) blockName(kind string) string {
	t := p.peek()
	if !isStr(t.Kind) {
		example := "name"
		if t.Kind == lexer.Ident {
			example = t.Text
		}
		p.fail(t.Pos, "expected a quoted name after "+kind+", found "+describe(t), "write "+kind+` "`+example+`" { ... }`)
	}
	return p.plainStr(p.next())
}

func (p *parser) badBlock(pos errs.Pos, msg, fix string) {
	panic(bail{errs.At(pos, "bad_block", msg, fix)})
}

// items parses { item, item } with items split by commas or new lines.
func (p *parser) items(what string, item func()) {
	p.skipNewlines()
	p.expect(lexer.LBrace, "open the "+what+" with {")
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrace) {
			return
		}
		item()
		sawNL := p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrace) && !sawNL {
			p.fail(p.peek().Pos, "expected ',', a new line or '}' in the "+what+", found "+describe(p.peek()), "put each part on its own line, or separate them with commas, and close with }")
		}
	}
}

// attrs parses a block body whose parts are named; each may appear once.
func (p *parser) attrs(kind string, allowed []string, attr func(name lexer.Token)) map[string]bool {
	seen := map[string]bool{}
	p.items(kind+" block", func() {
		t := p.word("an attribute name", "a "+kind+" has: "+strings.Join(allowed, ", "))
		if !slices.Contains(allowed, t.Text) {
			fix := "a " + kind + " has: " + strings.Join(allowed, ", ")
			if c := types.Closest(t.Text, allowed); c != "" {
				fix = "did you mean " + c + "? " + fix
			}
			p.badBlock(t.Pos, kind+" has no '"+t.Text+"'", fix)
		}
		if seen[t.Text] {
			p.badBlock(t.Pos, "'"+t.Text+"' is given twice", "give "+t.Text+" once")
		}
		seen[t.Text] = true
		attr(t)
	})
	return seen
}

// assign takes the '=' after an attribute name.
func (p *parser) assign(name lexer.Token) {
	if t := p.peek(); t.Kind != lexer.Assign {
		p.fail(t.Pos, "expected '=' after "+name.Text+", found "+describe(t), "write "+name.Text+" = "+t.Text)
	}
	p.next()
	p.skipNewlines()
}

func (p *parser) str(name lexer.Token) string {
	p.assign(name)
	t := p.peek()
	if !isAnyStr(t.Kind) {
		p.fail(t.Pos, name.Text+" needs a quoted string, found "+describe(t), "write "+name.Text+` = "..."`)
	}
	return p.plainStr(p.next())
}

// literalStr is a string that must be known before the program runs.
func (p *parser) literalStr(name lexer.Token) string {
	p.assign(name)
	fix := name.Text + ` must be a literal string without {...}, as in ` + name.Text + ` = "..."`
	t := p.peek()
	if !isAnyStr(t.Kind) {
		p.badBlock(t.Pos, name.Text+" must be a string", fix)
	}
	var sb strings.Builder
	for _, part := range p.strLit(p.next()).Parts {
		if part.X != nil {
			p.badBlock(part.X.P(), name.Text+" cannot be built at run time", fix)
		}
		sb.WriteString(part.Text)
	}
	return sb.String()
}

func (p *parser) ref(name lexer.Token, what string) string {
	p.assign(name)
	return p.name(what, "write "+name.Text+" = "+what).Text
}

func (p *parser) dur(name lexer.Token) time.Duration {
	p.assign(name)
	t := p.peek()
	if t.Kind != lexer.Duration {
		p.fail(t.Pos, name.Text+" needs a duration, found "+describe(t), "write "+name.Text+" = 20s")
	}
	return p.duration(p.next())
}

func (p *parser) rec(name lexer.Token) *ast.Record {
	p.assign(name)
	if t := p.peek(); t.Kind != lexer.LBrace {
		p.fail(t.Pos, name.Text+" needs a record, found "+describe(t), "write "+name.Text+` = {key: value}`)
	}
	return p.record()
}

func (p *parser) strList(name lexer.Token) []string {
	p.assign(name)
	pos := p.peek().Pos
	fix := "write " + name.Text + ` = ["a", "b"]`
	if !p.is(lexer.LBrack) {
		p.fail(pos, name.Text+" needs a list of strings", fix)
	}
	out := []string{}
	for _, x := range p.list().(*ast.List).Items {
		s, ok := x.(*ast.Str)
		if !ok || (len(s.Parts) > 0 && (len(s.Parts) > 1 || s.Parts[0].X != nil)) {
			p.fail(x.P(), name.Text+" holds literal strings only", fix)
		}
		v := ""
		if len(s.Parts) == 1 {
			v = s.Parts[0].Text
		}
		out = append(out, v)
	}
	return out
}

// nameList is [a, b]: names, not strings, on one line or several.
func (p *parser) nameList(name lexer.Token) []string {
	p.assign(name)
	fix := "write " + name.Text + " = [first_action, second_action]"
	if t := p.peek(); t.Kind != lexer.LBrack {
		p.fail(t.Pos, name.Text+" needs a list of names, found "+describe(t), fix)
	}
	p.next()
	out := []string{}
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrack) {
			return out
		}
		out = append(out, p.name("an action name", fix).Text)
		p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrack) {
			p.fail(p.peek().Pos, "expected ',' or ']' in "+name.Text+", found "+describe(p.peek()), fix)
		}
	}
}

// turns reads a2a's turns; the checker holds it to its range.
func (p *parser) turns(name lexer.Token) int {
	p.assign(name)
	t := p.peek()
	n, err := strconv.Atoi(t.Text)
	if t.Kind != lexer.Int || err != nil {
		p.badBlock(t.Pos, "turns is not a whole number", "write turns = 20, a number from 1 to 200")
	}
	p.next()
	return n
}

// literal parses a constant: a string, number, bool, null, duration, list or record of constants.
func (p *parser) literal() ast.Expr {
	x := p.expr()
	var constant func(x ast.Expr) bool
	constant = func(x ast.Expr) bool {
		switch x := x.(type) {
		case *ast.Lit:
			return true
		case *ast.Str:
			return !slices.ContainsFunc(x.Parts, func(s ast.StrPart) bool { return s.X != nil })
		case *ast.List:
			return !slices.ContainsFunc(x.Items, func(x ast.Expr) bool { return !constant(x) })
		case *ast.Record:
			return !slices.ContainsFunc(x.Values, func(x ast.Expr) bool { return !constant(x) })
		}
		return false
	}
	if !constant(x) {
		p.fail(x.P(), "a default must be a literal value", `write a literal such as "text", 3, true, null or []`)
	}
	return x
}

// literalValue turns a setting's default into its plain value; a setting is a single value.
func literalValue(p *parser, x ast.Expr) any {
	switch x := x.(type) {
	case *ast.Lit:
		return x.Value
	case *ast.Str:
		var sb strings.Builder
		for _, part := range x.Parts {
			sb.WriteString(part.Text)
		}
		return sb.String()
	}
	p.fail(x.P(), "a setting holds one value", `write a literal such as "text", 3 or true`)
	return nil
}

func (p *parser) server(pos errs.Pos) *ast.Server {
	s := &ast.Server{Pos: pos, Name: p.blockName("server")}
	p.attrs("server", []string{"description", "model", "codemode", "a2a"}, func(t lexer.Token) {
		switch t.Text {
		case "description":
			s.Desc = p.str(t)
		case "model":
			s.ModelPos = p.toks[p.i+1].Pos // the value, after =
			s.Model = p.literalStr(t)
		case "codemode":
			p.assign(t)
			v := p.peek()
			if v.Kind != lexer.True && v.Kind != lexer.False {
				p.badBlock(v.Pos, "codemode is true or false", "write codemode = true")
			}
			s.CodeMode = p.next().Kind == lexer.True
		case "a2a":
			a := &ast.A2A{Pos: t.Pos, Turns: 20}
			seen := p.attrs("a2a", []string{"action", "actions", "version", "turns", "tags", "examples"}, func(t lexer.Token) {
				switch t.Text {
				case "action":
					a.Actions = []string{p.ref(t, "an action name")}
				case "actions":
					a.Actions = p.nameList(t)
				case "turns":
					a.Turns = p.turns(t)
				case "version":
					a.Version = p.str(t)
				case "tags":
					a.Tags = p.strList(t)
				case "examples":
					a.Examples = p.strList(t)
				}
			})
			if seen["action"] && seen["actions"] {
				p.badBlock(t.Pos, "a2a has both action and actions", "keep actions")
			}
			s.A2A = a
		}
	})
	return s
}

func (p *parser) api(pos errs.Pos) *ast.API {
	a := &ast.API{Pos: pos, Name: p.blockName("api")}
	seen := p.attrs("api", []string{"base", "auth", "headers", "timeout"}, func(t lexer.Token) {
		switch t.Text {
		case "base":
			a.Base = p.literalStr(t)
		case "auth":
			p.assign(t)
			a.Auth = p.expr()
		case "headers":
			a.Headers = p.rec(t)
		case "timeout":
			a.Timeout = p.dur(t)
		}
	})
	if !seen["base"] {
		p.badBlock(pos, "api "+a.Name+" has no base", `add base = "https://host"`)
	}
	return a
}

func (p *parser) mcp(pos errs.Pos) *ast.MCP {
	m := &ast.MCP{Pos: pos, Name: p.blockName("mcp")}
	seen := p.attrs("mcp", []string{"stdio", "http", "auth"}, func(t lexer.Token) {
		switch t.Text {
		case "stdio", "http":
			m.Kind, m.Target = t.Text, p.literalStr(t)
		case "auth":
			m.Auth = p.ref(t, "a secret name")
		}
	})
	if seen["stdio"] == seen["http"] {
		p.badBlock(pos, "mcp "+m.Name+" needs a server to run or to call", `give one of stdio = "command" or http = "https://.../mcp"`)
	}
	return m
}

func (p *parser) llm(pos errs.Pos) *ast.LLM {
	l := &ast.LLM{Pos: pos, Name: p.blockName("llm")}
	seen := p.attrs("llm", []string{"base", "auth"}, func(t lexer.Token) {
		switch t.Text {
		case "base":
			l.Base = p.literalStr(t)
		case "auth":
			l.Auth = p.ref(t, "a secret name")
		}
	})
	if !seen["base"] {
		p.badBlock(pos, "llm "+l.Name+" has no base", `add base = "https://host/v1"`)
	}
	return l
}

var actionAttrs = map[string][]string{
	"action": {"description", "input", "output", "timeout", "allow", "do"},
	"script": {"description", "input", "output", "timeout", "allow", "do"},
	"hook":   {"description", "on", "match", "fail", "do"},
}

var allowKinds = []string{"net", "run", "read", "write", "mcp", "peer"}

func (p *parser) action(pos errs.Pos, kind string) *ast.Action {
	a := &ast.Action{Pos: pos, Kind: kind, Name: p.blockName(kind)}
	p.attrs(kind, actionAttrs[kind], func(t lexer.Token) {
		switch t.Text {
		case "description":
			a.Desc = p.str(t)
		case "input":
			a.Input = []ast.Field{}
			p.items("input block", func() { a.Input = append(a.Input, p.field(true)) })
		case "output":
			if p.accept(lexer.Assign) {
				p.skipNewlines()
				a.Output = p.typeExpr()
				return
			}
			rt := &ast.RecordType{Pos: t.Pos}
			p.items("output block", func() {
				f := p.field(false)
				_, optional := f.Type.(*ast.OptionalType)
				rt.Fields = append(rt.Fields, ast.FieldType{Pos: f.Pos, Name: f.Name, Type: f.Type, Optional: optional, Desc: f.Desc})
			})
			a.Output = rt
		case "timeout":
			a.Timeout = p.dur(t)
		case "allow":
			p.attrs("allow", allowKinds, func(k lexer.Token) {
				a.Allows = append(a.Allows, ast.Allow{Pos: k.Pos, Kind: k.Text, Values: p.strList(k)})
			})
		case "on":
			a.On = p.ref(t, "before_tool")
		case "match":
			a.Match = p.str(t)
		case "fail":
			a.Fail = p.ref(t, "open")
			if a.Fail != "open" && a.Fail != "closed" {
				p.badBlock(t.Pos, "fail is open or closed", "write fail = open or fail = closed")
			}
		case "do":
			a.Body = p.doBody()
		}
	})
	return a
}

// field parses name: type, then for inputs an optional default, then an optional description.
func (p *parser) field(input bool) ast.Field {
	name := p.word("a field name", `write each field as name: type "description"`)
	if !p.accept(lexer.Colon) {
		typ := "str"
		if t := p.peek(); t.Kind == lexer.Ident {
			typ = t.Text
		}
		p.fail(p.peek().Pos, "expected ':' after "+name.Text, "write "+name.Text+": "+typ)
	}
	p.skipNewlines()
	f := ast.Field{Pos: name.Pos, Name: name.Text, Type: p.typeExpr()}
	if p.is(lexer.Assign) {
		if !input {
			p.fail(p.peek().Pos, "an output field has no default", "remove the default, or move the field to the input block")
		}
		p.next()
		f.Default = p.literal()
	}
	if t := p.peek(); isAnyStr(t.Kind) {
		f.Desc = p.plainStr(p.next())
	}
	return f
}

// doBody parses { [let name = expr ...] chain }.
func (p *parser) doBody() ast.Expr {
	p.skipNewlines()
	open := p.expect(lexer.LBrace, "write do { ... }")
	p.skipNewlines()
	if p.is(lexer.RBrace) {
		p.fail(p.peek().Pos, "the do block is empty", "write one chain of steps inside it")
	}
	var lets []ast.Let
	for p.peek().Kind == lexer.Ident && p.peek().Text == "let" && p.peekAt(1).Kind == lexer.Ident {
		letTok := p.next()
		name := p.next()
		p.expect(lexer.Assign, "write let "+name.Text+" = value")
		p.skipNewlines()
		val := p.expr()
		lets = append(lets, ast.Let{Pos: letTok.Pos, Name: name.Text, Value: val})
		sawNL := p.skipNewlines()
		if !sawNL && !p.is(lexer.RBrace) {
			p.fail(p.peek().Pos, "expected a new line after let "+name.Text, "put each let binding and the final expression on its own line")
		}
	}
	if len(lets) > 0 {
		if p.is(lexer.RBrace) {
			p.fail(p.peek().Pos, "the do block ends with let and has no final expression", "add the final expression to return after the let lines")
		}
		body := p.expr()
		p.skipNewlines()
		p.expect(lexer.RBrace, "close the do block with }")
		return &ast.Block{Pos: open.Pos, Lets: lets, Body: body}
	}
	x := p.chain()
	p.skipNewlines()
	p.expectChainEnd()
	p.expect(lexer.RBrace, "a do body is one chain: join the steps with a dot, and close it with }")
	return x
}

func (p *parser) schedule(pos errs.Pos) *ast.Schedule {
	s := &ast.Schedule{Pos: pos, Name: p.blockName("schedule")}
	seen := p.attrs("schedule", []string{"every", "at", "cron", "action", "with"}, func(t lexer.Token) {
		switch t.Text {
		case "every":
			s.Every = p.dur(t)
		case "at":
			s.At = p.str(t)
		case "cron":
			s.Cron = p.str(t)
		case "action":
			s.Action = p.ref(t, "an action name")
		case "with":
			s.With = p.rec(t)
		}
	})
	n := 0
	for _, k := range []string{"every", "at", "cron"} {
		if seen[k] {
			n++
		}
	}
	if n != 1 {
		p.badBlock(pos, "a schedule says when to run once", `give one of every = 30m, at = "09:00 UTC" or cron = "0 9 * * 1"`)
	}
	if !seen["action"] {
		p.badBlock(pos, "the schedule has no action", "add action = the_action_to_run")
	}
	return s
}

func (p *parser) webhook(pos errs.Pos) *ast.Webhook {
	w := &ast.Webhook{Pos: pos, Path: p.blockName("webhook")}
	seen := p.attrs("webhook", []string{"token", "action"}, func(t lexer.Token) {
		switch t.Text {
		case "token":
			w.Token = p.ref(t, "a secret name")
		case "action":
			w.Action = p.ref(t, "an action name")
		}
	})
	if !seen["action"] {
		p.badBlock(pos, "the webhook has no action", "add action = the_action_to_run")
	}
	return w
}

// mockTargets says whether each target takes a quoted pattern.
var mockTargets = map[string]bool{
	"GET": true, "HEAD": true, "OPTIONS": true, "DELETE": true, "POST": true, "PUT": true, "PATCH": true,
	"GRPC": true, "ASK": true, "TOOL": true, "RUN": true, "READ": true, "WRITE": true, "KV": true,
	"LLM": false, "NOW": false, "UUID": false, "caller": false, "secret": false, "setting": false,
}

func (p *parser) test(pos errs.Pos) *ast.Test {
	tt := &ast.Test{Pos: pos, Name: p.blockName("test")}
	p.items("test block", func() { tt.Lines = append(tt.Lines, p.testLine()) })
	return tt
}

func (p *parser) testLine() ast.TestLine {
	start := p.peek()
	l := ast.TestLine{Pos: start.Pos, Kind: start.Text}
	const lineFix = "each line of a test is mock, call or expect"
	switch start.Text {
	case "mock":
		p.next()
		p.mock(&l)
	case "call":
		p.next()
		l.X = p.chain()
	case "expect":
		p.next()
		l.X = p.expr()
		if t := p.peek(); t.Kind == lexer.Ident && t.Text == "fails" {
			switch l.X.(type) {
			case *ast.Binary, *ast.Not:
				p.fail(t.Pos, "only a call can be expected to fail", `write expect the_call(...) fails "code"`)
			}
			p.next()
			l.FailCode = p.failCode()
		}
	default:
		p.fail(start.Pos, "unknown test line "+describe(start), lineFix)
	}
	l.Src = p.source(start.Pos)
	return l
}

func (p *parser) mock(l *ast.TestLine) {
	const targetFix = `mock a step: GET POST PUT PATCH DELETE HEAD OPTIONS GRPC ASK TOOL RUN READ WRITE KV with a "pattern", or LLM NOW UUID caller, secret NAME, setting NAME`
	t := p.peek()
	pattern, known := mockTargets[t.Text]
	if t.Kind != lexer.Ident || !known {
		p.fail(t.Pos, "cannot mock "+describe(t), targetFix)
	}
	p.next()
	l.Target = t.Text
	switch {
	case pattern:
		s := p.peek()
		if !isStr(s.Kind) {
			p.fail(s.Pos, "mock "+l.Target+" needs a quoted pattern, found "+describe(s), "write mock "+l.Target+` "host/path" = value`)
		}
		l.Pattern = p.plainStr(p.next())
	case l.Target == "secret" || l.Target == "setting":
		l.Pattern = p.name("a "+l.Target+" name", "write mock "+l.Target+` NAME = "value"`).Text
	}
	switch s := p.peek(); {
	case s.Kind == lexer.Assign:
		p.next()
		p.skipNewlines()
		l.X, l.HasValue = p.expr(), true
	case s.Kind == lexer.Ident && s.Text == "fails":
		p.next()
		l.FailCode = p.failCode()
	case l.Target != "WRITE": // a write has no result to give
		p.fail(s.Pos, "the mock says nothing about the result", `add = value, or fails "code"`)
	}
}

func (p *parser) failCode() string {
	t := p.peek()
	if !isStr(t.Kind) {
		p.fail(t.Pos, "fails needs a quoted error code, found "+describe(t), `write fails "http_error"`)
	}
	code := p.plainStr(p.next())
	if code == "" {
		p.fail(t.Pos, "the error code is empty", `write fails "http_error"`)
	}
	return code
}

// source returns the text from start up to the next token, or to the end of the last line used.
func (p *parser) source(start errs.Pos) string {
	last, next := p.toks[p.i-1], p.peek()
	end := last.Pos.Line + strings.Count(last.Text, "\n")
	if last.Kind == lexer.Newline {
		end--
	}
	end = min(max(end, start.Line), len(p.lines))
	lines := slices.Clone(p.lines[start.Line-1 : end])
	if next.Kind != lexer.Newline && next.Kind != lexer.EOF && next.Pos.Line == end {
		r := []rune(lines[len(lines)-1])
		lines[len(lines)-1] = string(r[:min(next.Pos.Col-1, len(r))])
	}
	r := []rune(lines[0])
	lines[0] = string(r[min(start.Col-1, len(r)):])
	return strings.TrimRight(strings.TrimSpace(strings.Join(lines, "\n")), ", ")
}
