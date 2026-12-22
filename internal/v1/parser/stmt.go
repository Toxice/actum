package parser

import (
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/lexer"
)

// block parses { statements }.
func (p *parser) block() *ast.Block {
	open := p.expect(lexer.LBrace, "start the block with {")
	p.enter(open.Pos)
	defer p.leave()
	b := &ast.Block{Pos: open.Pos}
	p.stmtsUntil(lexer.RBrace, b)
	if !p.accept(lexer.RBrace) {
		p.fail(open.Pos, "this block is never closed", "add } to close it")
	}
	return b
}

// blockAfter parses the block that must follow a statement header such as `if cond`.
func (p *parser) blockAfter(header string) *ast.Block {
	if t := p.peek(); t.Kind != lexer.LBrace {
		fix := "write { on the same line to start the block: " + header + " { ... }"
		if t.Kind == lexer.Assign {
			fix = "use == to compare values; = assigns"
		}
		p.fail(t.Pos, "expected '{' after "+header+", found "+describe(t), fix)
	}
	return p.block()
}

// stmtsUntil parses statements into b until the closing token end (not consumed).
func (p *parser) stmtsUntil(end lexer.Kind, b *ast.Block) {
	for {
		p.skipNewlines()
		if p.is(end) || p.is(lexer.EOF) {
			return
		}
		b.Stmts = append(b.Stmts, p.stmt())
		switch t := p.peek(); t.Kind {
		case lexer.Newline:
			p.next()
		case lexer.RBrace, lexer.EOF:
		default:
			p.fail(t.Pos, "unexpected "+describe(t)+" after the statement", "put each statement on its own line")
		}
	}
}

func (p *parser) stmt() ast.Stmt {
	t := p.peek()
	switch t.Kind {
	case lexer.Let:
		p.next()
		name := p.ident("a name after 'let'", "give the variable a name, as in: let total = 3")
		p.expect(lexer.Assign, "write = and a value, as in: let "+name.Text+" = 3")
		return &ast.Let{Pos: t.Pos, Name: name.Text, Value: p.expr()}
	case lexer.If:
		return p.ifStmt()
	case lexer.For:
		p.next()
		first := p.ident("a loop variable name", "write for item in list { ... } or for i, item in list { ... }")
		f := &ast.For{Pos: t.Pos, Val: first.Text}
		if p.accept(lexer.Comma) {
			f.Key = first.Text
			f.Val = p.ident("a second loop variable name", "write for i, item in list { ... }").Text
		}
		p.expect(lexer.In, "write 'in' and the list or map to loop over, as in: for item in items { ... }")
		f.Iter = p.expr()
		f.Body = p.blockAfter("the for header")
		return f
	case lexer.While:
		p.next()
		cond := p.expr()
		return &ast.While{Pos: t.Pos, Cond: cond, Body: p.blockAfter("the while condition")}
	case lexer.Return:
		p.next()
		r := &ast.Return{Pos: t.Pos}
		if k := p.peek().Kind; k != lexer.Newline && k != lexer.RBrace && k != lexer.EOF {
			r.Value = p.expr()
		}
		return r
	case lexer.Fail:
		return p.failStmt()
	case lexer.Try:
		p.next()
		tr := &ast.Try{Pos: t.Pos, Body: p.blockAfter("try")}
		if p.is(lexer.Newline) {
			j := 0
			for p.peekAt(j).Kind == lexer.Newline {
				j++
			}
			if c := p.peekAt(j); c.Kind == lexer.Catch {
				p.misplaced(c)
			}
		}
		p.expect(lexer.Catch, "add catch e { ... } on the same line as the closing }")
		tr.ErrName = p.ident("a name for the error after 'catch'", "name the error, as in: catch e { ... }").Text
		tr.Catch = p.blockAfter("catch")
		return tr
	case lexer.Else, lexer.Catch:
		p.misplaced(t)
	case lexer.Mock:
		return p.mockStmt()
	case lexer.Expect:
		p.next()
		return &ast.Expect{Pos: t.Pos, Cond: p.expr()}
	}
	x := p.expr()
	if !p.is(lexer.Assign) {
		return &ast.ExprStmt{Pos: x.P(), X: x}
	}
	switch x.(type) {
	case *ast.Ident, *ast.Field, *ast.Index:
	default:
		p.fail(p.peek().Pos, "cannot assign to this expression", "assign to a name, a field or an index: x = 1, x.a = 1, x[0] = 1")
	}
	p.next()
	return &ast.Assign{Pos: x.P(), Target: x, Value: p.expr()}
}

func (p *parser) ifStmt() ast.Stmt {
	pos := p.next().Pos
	n := &ast.If{Pos: pos, Cond: p.expr()}
	n.Then = p.blockAfter("the if condition")
	if p.accept(lexer.Else) {
		if p.is(lexer.If) {
			n.Else = p.ifStmt()
		} else {
			n.Else = p.blockAfter("else")
		}
	}
	return n
}

// failStmt parses fail("code", "message", fix: "how to fix").
func (p *parser) failStmt() ast.Stmt {
	pos := p.next().Pos
	const usage = `write fail("code", "message", fix: "how to fix")`
	p.expect(lexer.LParen, usage)
	args, named := p.callArgs()
	if len(args) != 2 {
		p.fail(pos, "fail needs a code and a message", usage)
	}
	f := &ast.Fail{Pos: pos, Code: args[0], Msg: args[1]}
	for _, a := range named {
		if a.Name != "fix" || f.Fix != nil {
			p.fail(a.Pos, "fail takes one named argument, fix:", usage)
		}
		f.Fix = a.Value
	}
	return f
}

// misplaced reports an else or catch that starts a line instead of following the closing }.
func (p *parser) misplaced(t lexer.Token) {
	p.fail(t.Pos, "'"+t.Text+"' must follow a closing } on the same line",
		"put '"+t.Text+"' on the same line as the closing }, as in: } "+t.Text+" ...")
}
