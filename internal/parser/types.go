package parser

import (
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/lexer"
)

const typeFix = "write a type such as str, int, list<Row>, map<int>, int?, {a: str, b: int?} or \"draft\" | \"done\""

// typeExpr parses a type (design 5.3).
func (p *parser) typeExpr() ast.TypeExpr {
	p.enter(p.peek().Pos)
	defer p.leave()
	var t ast.TypeExpr
	if first := p.peek(); isStr(first.Kind) {
		e := &ast.EnumType{Pos: first.Pos}
		for {
			tk := p.peek()
			if !isStr(tk.Kind) {
				p.fail(tk.Pos, "expected string, found "+describe(tk), `write a quoted value, as in "draft" | "done"`)
			}
			e.Values = append(e.Values, p.plainStr(p.next()))
			if !p.accept(lexer.Bar) {
				break
			}
		}
		t = e
	} else {
		t = p.typePrimary()
	}
	for p.is(lexer.Question) {
		t = &ast.OptionalType{Pos: p.next().Pos, Inner: t}
	}
	return t
}

func (p *parser) typePrimary() ast.TypeExpr {
	t := p.peek()
	switch t.Kind {
	case lexer.Ident, lexer.Null: // null is a keyword and a type name
		p.next()
		if (t.Text == "list" || t.Text == "map") && p.is(lexer.Lt) {
			p.next()
			elem := p.typeExpr()
			p.expect(lexer.Gt, "close the type with >, as in list<Row>")
			if t.Text == "list" {
				return &ast.ListType{Pos: t.Pos, Elem: elem}
			}
			return &ast.MapType{Pos: t.Pos, Elem: elem}
		}
		if t.Text == "list" || t.Text == "map" {
			p.fail(t.Pos, t.Text+" needs an element type", "write "+t.Text+"<T>, as in "+t.Text+"<str>")
		}
		return &ast.NameType{Pos: t.Pos, Name: t.Text}
	case lexer.LBrace:
		return p.recordType()
	case lexer.LParen:
		p.next()
		inner := p.typeExpr()
		p.expect(lexer.RParen, "close the parenthesis with )")
		return inner
	}
	p.fail(t.Pos, "expected a type, found "+describe(t), typeFix)
	return nil
}

func (p *parser) recordType() ast.TypeExpr {
	rt := &ast.RecordType{Pos: p.next().Pos}
	for {
		p.skipNewlines()
		if p.accept(lexer.RBrace) {
			return rt
		}
		name := p.word("a field name", "write each field as name: Type, as in {name: str, age: int?}")
		if !p.acceptAfterNewlines(lexer.Colon) {
			p.fail(p.peek().Pos, "expected ':' after "+name.Text, "write the type after the name, as in "+name.Text+": str")
		}
		p.skipNewlines()
		f := ast.FieldType{Pos: name.Pos, Name: name.Text, Type: p.typeExpr()}
		_, f.Optional = f.Type.(*ast.OptionalType)
		if s := p.peek(); isAnyStr(s.Kind) {
			p.next()
			f.Desc = p.plainStr(s)
		}
		rt.Fields = append(rt.Fields, f)
		sawNL := p.skipNewlines()
		if !p.accept(lexer.Comma) && !p.is(lexer.RBrace) && !sawNL {
			p.fail(p.peek().Pos, "expected ',' or '}' in the record type, found "+describe(p.peek()),
				"separate fields with commas or new lines, and close the type with }")
		}
	}
}
