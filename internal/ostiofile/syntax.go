package ostiofile

import (
	"strconv"

	"github.com/toxice/ostio-cli/internal/errs"
)

// The syntax tree: blocks of fields, before any schema rule is applied.

type valKind int

const (
	vString valKind = iota
	vInt
	vBool
	vList
)

type value struct {
	kind valKind
	str  string
	num  int
	list []value
	pos  errs.Pos
}

type field struct {
	name string
	val  value
	pos  errs.Pos
}

type block struct {
	name     string
	pos      errs.Pos
	label    string
	labelled bool
	labelPos errs.Pos
	fields   []field
}

// syntax reads the version line and the blocks. It stops at the first syntax error. An unknown or forbidden block
// is reported and skipped, so the rest of the file is still checked.
type syntax struct {
	toks []token
	i    int
	errs []*errs.Error
}

type stop struct{ e *errs.Error }

func (p *syntax) peek() token { return p.toks[p.i] }

func (p *syntax) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func describe(t token) string {
	switch t.kind {
	case tEOF:
		return "the end of the file"
	case tString:
		return "the string " + strconv.Quote(t.text)
	}
	return strconv.Quote(t.text)
}

func (p *syntax) fail(t token, msg, fix string) {
	panic(stop{errs.At(t.pos, "parse_error", msg+", not "+describe(t), fix)})
}

func (p *syntax) expect(text, fix string) token {
	t := p.next()
	if t.kind != tPunct || t.text != text {
		p.fail(t, "expected "+text, fix)
	}
	return t
}

// file parses the whole token list. The version is checked first: a newer schema is not read further.
func (p *syntax) file() (blocks []block) {
	defer func() {
		if r := recover(); r != nil {
			s, ok := r.(stop)
			if !ok {
				panic(r)
			}
			p.errs = append(p.errs, s.e)
		}
	}()
	t := p.next()
	if t.kind != tIdent || t.text != "ostiofile" {
		p.fail(t, "an Ostiofile starts with its version", "make the first line: ostiofile 1")
	}
	v := p.next()
	if v.kind != tInt {
		p.fail(v, "expected the version number after ostiofile", "make the first line: ostiofile 1")
	}
	if n, _ := strconv.Atoi(v.text); n != Version {
		p.errs = append(p.errs, errs.At(v.pos, "unsupported_version", "this Ostiofile is version "+v.text+"; this ostio reads version 1",
			"update ostio to read it, or write ostiofile 1"))
		return nil
	}
	for p.peek().kind != tEOF {
		if b, ok := p.block(); ok {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

func (p *syntax) block() (block, bool) {
	t := p.next()
	if t.kind != tIdent {
		p.fail(t, "expected a block name such as project, transport, load, slot or role", `write blocks like role "teammate" { per_hour = 60 }`)
	}
	b := block{name: t.text, pos: t.pos}
	if l := p.peek(); l.kind == tString {
		p.next()
		b.label, b.labelled, b.labelPos = l.text, true, l.pos
	}
	p.expect("{", "open the block with {")
	if _, known := schema[b.name]; !known {
		p.errs = append(p.errs, unknownName(b.pos, b.name, "block", blockNames))
		p.skip()
		return b, false
	}
	for {
		t := p.peek()
		if t.kind == tPunct && t.text == "}" {
			p.next()
			return b, true
		}
		name := p.next()
		if name.kind != tIdent {
			p.fail(name, "expected a field name or }", "write fields as name = value, and close the block with }")
		}
		if n := p.peek(); n.kind == tString || n.kind == tPunct && n.text == "{" {
			p.fail(n, "blocks do not nest in an Ostiofile; expected =", `write slots and roles at the top level, e.g. slot "backend" { description = "..." }`)
		}
		p.expect("=", "write fields as name = value")
		b.fields = append(b.fields, field{name: name.text, val: p.value(), pos: name.pos})
	}
}

// skip passes over the body of a block that is reported already, up to its matching }.
func (p *syntax) skip() {
	for depth := 1; depth > 0; {
		t := p.next()
		switch {
		case t.kind == tEOF:
			p.fail(t, "this block never ends", "close it with }")
		case t.kind == tPunct && t.text == "{":
			depth++
		case t.kind == tPunct && t.text == "}":
			depth--
		}
	}
}

func (p *syntax) value() value {
	t := p.next()
	switch {
	case t.kind == tString:
		return value{kind: vString, str: t.text, pos: t.pos}
	case t.kind == tInt:
		n, _ := strconv.Atoi(t.text)
		return value{kind: vInt, num: n, pos: t.pos}
	case t.kind == tIdent && (t.text == "true" || t.text == "false"):
		return value{kind: vBool, str: t.text, pos: t.pos}
	case t.kind == tPunct && t.text == "[":
		v := value{kind: vList, pos: t.pos}
		for {
			if c := p.peek(); c.kind == tPunct && c.text == "]" {
				p.next()
				return v
			}
			v.list = append(v.list, p.value())
			c := p.next()
			if c.kind == tPunct && c.text == "]" {
				return v
			}
			if c.kind != tPunct || c.text != "," {
				p.fail(c, "expected , or ] in the list", `write lists like ["a", "b"]`)
			}
		}
	}
	p.fail(t, "expected a value", `write a "string", a whole number or a list ["a", "b"]`)
	return value{}
}
