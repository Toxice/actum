package parser

import (
	"strconv"
	"strings"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/lexer"
)

// Parse parses one .act file: declarations, and for a script its top-level allow lines and statements (spec 5.4).
func Parse(file string, src []byte) (*ast.File, *errs.Error) {
	p, err := newParser(file, string(src))
	if err != nil {
		return nil, err
	}
	f := &ast.File{Path: file}
	if err := p.run(func() { p.topLevel(f) }); err != nil {
		return nil, err
	}
	return f, nil
}

func (p *parser) topLevel(f *ast.File) {
	for {
		p.skipNewlines()
		t := p.peek()
		if t.Kind == lexer.EOF {
			return
		}
		what := "declaration"
		switch t.Kind {
		case lexer.Server:
			p.serverDecl(f)
		case lexer.Use:
			p.next()
			path := p.strTok(`a file path in quotes after 'use'`, `write use "./other.act"`)
			f.Uses = append(f.Uses, ast.Use{Pos: t.Pos, Path: p.plainStr(path)})
		case lexer.Type:
			p.next()
			name := p.ident("a type name after 'type'", "write type Row = {name: str}")
			p.expect(lexer.Assign, "write = and the type, as in: type "+name.Text+" = {name: str}")
			f.Types = append(f.Types, ast.TypeDecl{Pos: t.Pos, Name: name.Text, Type: p.typeExpr()})
		case lexer.Secret:
			p.next()
			name := p.ident("a secret name after 'secret'", "write secret NOTION_KEY")
			f.Secrets = append(f.Secrets, ast.SecretDecl{Pos: t.Pos, Name: name.Text})
		case lexer.Mcp:
			f.MCPs = append(f.MCPs, p.mcpDecl())
		case lexer.Fn:
			f.Fns = append(f.Fns, p.fnDecl())
		case lexer.Action:
			f.Actions = append(f.Actions, p.actionDecl())
		case lexer.Every:
			f.Schedules = append(f.Schedules, p.everyDecl())
		case lexer.Webhook:
			f.Webhooks = append(f.Webhooks, p.webhookDecl())
		case lexer.Test:
			f.Tests = append(f.Tests, p.testDecl())
		case lexer.Allow:
			f.Allows = append(f.Allows, p.allow())
		default:
			what = "statement"
			// A top-level `let` with an UPPER_CASE name is a module constant; any other is a script statement (it may be reassigned).
			if n := p.peekAt(1); t.Kind == lexer.Let && n.Kind == lexer.Ident && isConstName(n.Text) {
				f.Consts = append(f.Consts, *p.stmt().(*ast.Let))
			} else {
				f.Stmts = append(f.Stmts, p.stmt())
			}
		}
		p.endOfLine(what)
	}
}

func isConstName(s string) bool {
	return strings.ToUpper(s) == s && s[0] >= 'A' && s[0] <= 'Z'
}

func (p *parser) endOfLine(what string) {
	switch t := p.peek(); t.Kind {
	case lexer.Newline:
		p.next()
	case lexer.EOF:
	default:
		p.fail(t.Pos, "unexpected "+describe(t)+" after the "+what, "put each "+what+" on its own line")
	}
}

// strTok takes a Str or StrTriple token.
func (p *parser) strTok(what, fix string) lexer.Token {
	t := p.peek()
	if t.Kind != lexer.Str && t.Kind != lexer.StrTriple {
		p.fail(t.Pos, "expected "+what+", found "+describe(t), fix)
	}
	return p.next()
}

func (p *parser) serverDecl(f *ast.File) {
	pos := p.next().Pos
	if f.Server != nil {
		p.fail(pos, "a file can have only one server line", "remove this line, or move the second server to its own file")
	}
	const usage = `write server notes "what the tools are for"`
	name := p.ident("a server name after 'server'", usage)
	s := &ast.Server{Pos: pos, Name: name.Text, Desc: p.plainStr(p.strTok("a description in quotes", usage))}
	if t := p.peek(); t.Kind == lexer.Ident {
		if t.Text != "codemode" {
			p.fail(t.Pos, "unknown server option '"+t.Text+"' (only codemode exists)", "write codemode after the description, or remove '"+t.Text+"'")
		}
		p.next()
		s.CodeMode = true
	}
	f.Server = s
}

func (p *parser) mcpDecl() ast.MCPDecl {
	pos := p.next().Pos
	const usage = `write mcp github = stdio "npx -y some-server" or mcp search = http "https://example.com/mcp" auth KEY`
	name := p.ident("a name after 'mcp'", usage)
	p.expect(lexer.Assign, usage)
	kind := p.ident("stdio or http", usage)
	if kind.Text != "stdio" && kind.Text != "http" {
		p.fail(kind.Pos, "an mcp server is stdio or http, found '"+kind.Text+"'", usage)
	}
	m := ast.MCPDecl{Pos: pos, Name: name.Text, Kind: kind.Text}
	m.Target = p.plainStr(p.strTok("the command or URL in quotes", usage))
	if t := p.peek(); t.Kind == lexer.Ident && t.Text == "auth" {
		p.next()
		m.Auth = p.ident("a secret name after 'auth'", "declare the secret with: secret SEARCH_KEY").Text
	}
	return m
}

// params parses (name: Type "description" = default, ...).
func (p *parser) params() []ast.Param {
	p.expect(lexer.LParen, "write the parameters in parentheses, as in (title: str, limit: int = 10)")
	var ps []ast.Param
	for !p.accept(lexer.RParen) {
		name := p.ident("a parameter name", "write each parameter as name: Type")
		p.expect(lexer.Colon, "give every parameter a type, as in "+name.Text+": str")
		pr := ast.Param{Pos: name.Pos, Name: name.Text, Type: p.typeExpr()}
		if s := p.peek(); s.Kind == lexer.Str || s.Kind == lexer.StrTriple {
			p.next()
			pr.Desc = p.plainStr(s)
		}
		if p.accept(lexer.Assign) {
			pr.Default = p.expr()
		}
		ps = append(ps, pr)
		if !p.accept(lexer.Comma) && !p.is(lexer.RParen) {
			p.fail(p.peek().Pos, "expected ',' or ')' in the parameters, found "+describe(p.peek()), "separate parameters with commas and close the list with )")
		}
	}
	return ps
}

func (p *parser) fnDecl() ast.Fn {
	pos := p.next().Pos
	fn := ast.Fn{Pos: pos, Name: p.ident("a function name after 'fn'", "write fn name(x: int) -> int { ... }").Text}
	fn.Params = p.params()
	p.expect(lexer.Arrow, "write -> and the return type, as in: fn "+fn.Name+"() -> str")
	fn.Ret = p.typeExpr()
	p.skipNewlines()
	fn.Body = p.blockAfter("the fn header")
	return fn
}

func (p *parser) actionDecl() ast.Action {
	pos := p.next().Pos
	a := ast.Action{Pos: pos, Name: p.ident("an action name after 'action'", "write action name(param: str) -> str").Text}
	a.Params = p.params()
	p.expect(lexer.Arrow, "write -> and the return type, as in: action "+a.Name+"() -> str")
	a.Ret = p.typeExpr()
	seenDesc, seenRetry, seenTimeout := false, false, false
	for {
		p.skipNewlines()
		t := p.peek()
		switch t.Kind {
		case lexer.Str, lexer.StrTriple:
			if seenDesc {
				p.fail(t.Pos, "this action has a second description", "keep one description line; remove or merge this one")
			}
			seenDesc = true
			p.next()
			a.Desc = p.plainStr(t)
		case lexer.Allow:
			a.Allows = append(a.Allows, p.allow())
		case lexer.Retry:
			if seenRetry {
				p.fail(t.Pos, "retry is given twice", "keep one retry line")
			}
			seenRetry = true
			p.next()
			n := p.expect(lexer.Int, "write retry 3, or retry 3 safe")
			v, err := strconv.Atoi(n.Text)
			if err != nil || v < 1 {
				p.fail(n.Pos, "retry needs a count of 1 or more, found "+n.Text, "write retry 3, or retry 3 safe")
			}
			a.Retry = v
			a.RetrySafe = p.accept(lexer.Safe)
		case lexer.Timeout:
			if seenTimeout {
				p.fail(t.Pos, "timeout is given twice", "keep one timeout line")
			}
			seenTimeout = true
			p.next()
			a.Timeout = p.duration(p.expect(lexer.Duration, "write a duration such as timeout 20s"))
		case lexer.LBrace:
			a.Body = p.block()
			return a
		default:
			p.fail(t.Pos, "expected '{' to start the action body, found "+describe(t),
				`the lines before the body are: a description in quotes, allow ..., retry N [safe], timeout D`)
		}
	}
}

const allowFix = `write allow net "host", allow run "cmd", allow read "./dir", allow write "./dir", allow mcp "name", allow llm or allow store`

// allow parses one allow clause (spec 5.5).
func (p *parser) allow() ast.Allow {
	pos := p.next().Pos
	k := p.word("what to allow after 'allow'", allowFix)
	a := ast.Allow{Pos: pos, Kind: k.Text}
	switch k.Text {
	case "net", "run", "read", "write", "mcp":
		for {
			a.Values = append(a.Values, p.plainStr(p.strTok(`a quoted value after "allow `+k.Text+`"`, allowFix)))
			if !p.accept(lexer.Comma) {
				return a
			}
		}
	case "llm", "store":
		if s := p.peek(); s.Kind == lexer.Str || s.Kind == lexer.StrTriple {
			p.fail(s.Pos, "allow "+k.Text+" takes no values", "remove the text; a description goes on its own line")
		}
		return a
	}
	p.fail(k.Pos, "unknown allow kind '"+k.Text+"'", allowFix)
	return a
}

func (p *parser) everyDecl() ast.Schedule {
	pos := p.next().Pos
	s := ast.Schedule{Pos: pos}
	switch t := p.peek(); t.Kind {
	case lexer.Duration:
		p.next()
		s.Spec, s.IsDuration, s.Dur = t.Text, true, p.duration(t)
	case lexer.Str, lexer.StrTriple:
		p.next()
		s.Spec = p.plainStr(t)
	default:
		p.fail(t.Pos, "expected a duration or a quoted schedule after 'every', found "+describe(t), `write every 5m do job() or every "09:00 Asia/Jerusalem" do job()`)
	}
	p.expect(lexer.Do, "write do and the action to call, as in: every 5m do sync_inbox()")
	x := p.expr()
	call, ok := x.(*ast.Call)
	if !ok {
		p.fail(x.P(), "a schedule must be a call to an action", "write every 5m do sync_inbox()")
	}
	s.Call = call
	return s
}

func (p *parser) webhookDecl() ast.Webhook {
	pos := p.next().Pos
	const usage = `write webhook "/notion" do add_note token HOOK_TOKEN`
	w := ast.Webhook{Pos: pos, Path: p.plainStr(p.strTok("a path in quotes", usage))}
	p.expect(lexer.Do, usage)
	w.Action = p.ident("an action name after 'do'", usage).Text
	if t := p.peek(); t.Kind == lexer.Ident && t.Text == "token" {
		p.next()
		w.Token = p.ident("a secret name after 'token'", "declare the secret with: secret HOOK_TOKEN").Text
	}
	return w
}

func (p *parser) testDecl() ast.Test {
	pos := p.next().Pos
	t := ast.Test{Pos: pos, Name: p.plainStr(p.strTok(`a test name in quotes`, `write test "what it checks" { ... }`))}
	p.inTest = true
	t.Body = p.blockAfter("the test name")
	p.inTest = false
	return t
}

var httpMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true}

const mockFix = `mock forms: http.post "host/*" -> v, run "cmd" -> v, mcp server.tool -> v, llm -> v, fs.read "path" -> v, secret NAME = v, env NAME = v, time v, uuid v1, v2`

// mockStmt parses a mock line inside a test (spec 5.17).
func (p *parser) mockStmt() ast.Stmt {
	pos := p.next().Pos
	if !p.inTest {
		p.fail(pos, "mock is only inside a test", `move this line into a test "name" { ... } block`)
	}
	t := p.word("what to mock after 'mock'", mockFix)
	m := &ast.Mock{Pos: pos, Target: t.Text}
	switch t.Text {
	case "http", "fs":
		p.expect(lexer.Dot, mockFix)
		meth := p.word("a method name after '"+t.Text+".'", mockFix)
		if (t.Text == "http" && !httpMethods[meth.Text]) || (t.Text == "fs" && meth.Text != "read") {
			p.fail(meth.Pos, "cannot mock "+t.Text+"."+meth.Text, mockFix)
		}
		m.Target = t.Text + "." + meth.Text
		m.Pattern = p.plainStr(p.strTok("a quoted pattern", mockFix))
		p.mockResult(m)
	case "run":
		m.Pattern = p.plainStr(p.strTok("a quoted command name", mockFix))
		p.mockResult(m)
	case "mcp":
		srv := p.word("an mcp server name", mockFix)
		p.expect(lexer.Dot, `write the tool as server.tool, as in: mock mcp github.create_issue -> {number: 7}`)
		tool := p.word("a tool name", mockFix)
		m.Pattern = srv.Text + "." + tool.Text
		p.mockResult(m)
	case "llm":
		p.mockResult(m)
	case "secret", "env":
		m.Pattern = p.ident("a name", mockFix).Text
		p.expect(lexer.Assign, "write = and the test value, as in: mock "+t.Text+" NAME = \"test\"")
		m.Values = []ast.Expr{p.expr()}
	case "time":
		m.Values = []ast.Expr{p.expr()}
	case "uuid":
		for {
			m.Values = append(m.Values, p.expr())
			if !p.accept(lexer.Comma) {
				break
			}
		}
	default:
		p.fail(t.Pos, "cannot mock '"+t.Text+"'", mockFix)
	}
	return m
}

// mockResult parses `-> value` or `fail("code", "message")`.
func (p *parser) mockResult(m *ast.Mock) {
	const usage = `write -> and the mocked value, or fail("code", "message")`
	if p.is(lexer.Fail) {
		pos := p.next().Pos
		p.expect(lexer.LParen, usage)
		args, named := p.callArgs()
		if len(args) != 2 || len(named) != 0 {
			p.fail(pos, "fail needs a code and a message", usage)
		}
		m.FailCode, m.FailMsg = args[0], args[1]
		return
	}
	p.expect(lexer.Arrow, usage)
	m.Values = []ast.Expr{p.expr()}
}
