// Package program loads an entry .act file and the files it `use`s into one Program (spec 5.4).
package program

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/types"
	"github.com/toxice/actum/internal/v1/ast"
	"github.com/toxice/actum/internal/v1/parser"
)

// Program is every loaded file joined into one set of symbol tables.
// Files lists dependencies before the files that use them, with Entry last, so Consts run in a safe order.
// Server, Schedules, Webhooks and Tests come from the entry file only.
type Program struct {
	Dir       string // absolute directory of the entry file
	Entry     *ast.File
	Files     []*ast.File
	Types     map[string]types.Type
	Actions   map[string]*ast.Action
	Fns       map[string]*ast.Fn
	Secrets   map[string]bool
	MCPs      map[string]*ast.MCPDecl
	Consts    []*ast.Let
	Server    *ast.Server
	Schedules []ast.Schedule
	Webhooks  []ast.Webhook
	Tests     []ast.Test
}

type loader struct {
	p       *Program
	errs    []*errs.Error
	seen    map[string]bool // file key -> loaded (or being loaded)
	typeAt  map[string]errs.Pos
	valueAt map[string]errs.Pos // fns, actions, mcps and consts share one namespace
}

// Load reads path and everything it uses. Errors are collected, not stopped at the first: the Program is
// always returned, partly filled when there are errors.
func Load(path string) (*Program, []*errs.Error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return &Program{}, []*errs.Error{errs.New("not_found", "cannot resolve "+path, "check the file path")}
	}
	l := &loader{
		p: &Program{
			Dir: filepath.Dir(abs), Types: map[string]types.Type{}, Actions: map[string]*ast.Action{},
			Fns: map[string]*ast.Fn{}, Secrets: map[string]bool{}, MCPs: map[string]*ast.MCPDecl{},
		},
		seen: map[string]bool{}, typeAt: map[string]errs.Pos{}, valueAt: map[string]errs.Pos{},
	}
	var decls []ast.TypeDecl
	l.load(abs, nil, errs.Pos{}, &decls)
	if l.p.Entry != nil {
		e := l.p.Entry
		l.p.Server, l.p.Schedules, l.p.Webhooks, l.p.Tests = e.Server, e.Schedules, e.Webhooks, e.Tests
	}
	l.resolveTypes(decls)
	return l.p, l.errs
}

func (l *loader) add(e *errs.Error) { l.errs = append(l.errs, e) }

// key makes two spellings of one file equal. Windows paths ignore case.
func key(abs string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(abs)
	}
	return abs
}

// display is how a file is named in messages: its path from the entry file's directory, with slashes.
func (l *loader) display(abs string) string {
	if rel, err := filepath.Rel(l.p.Dir, abs); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(abs)
}

// load reads one file, then the files it uses, then adds its own symbols. stack holds the files being loaded, for cycle detection.
func (l *loader) load(abs string, stack []string, usedAt errs.Pos, decls *[]ast.TypeDecl) {
	name := l.display(abs)
	src, err := os.ReadFile(abs)
	if err != nil {
		e := errs.New("not_found", "cannot read "+name+": "+err.Error(), "check that the file exists and the path is right")
		if usedAt.Line > 0 {
			e = errs.At(usedAt, e.Code, e.Message, e.Fix)
		}
		l.add(e)
		return
	}
	f, perr := parser.Parse(name, src)
	if perr != nil {
		l.add(perr)
		return
	}
	stack = append(stack, name)
	l.seen[key(abs)] = true
	for _, u := range f.Uses {
		dep := filepath.Join(filepath.Dir(abs), filepath.FromSlash(strings.ReplaceAll(u.Path, `\`, "/")))
		dep, _ = filepath.Abs(dep) // Abs also cleans, so ./x/../b.act and b.act are one file
		depName := l.display(dep)
		if i := indexOf(stack, depName); i >= 0 {
			cycle := append(append([]string(nil), stack[i:]...), depName)
			l.add(errs.At(u.Pos, "parse_error", "use cycle: "+strings.Join(cycle, " -> "), "remove one of the use lines so the files no longer use each other in a circle"))
			continue
		}
		if !l.seen[key(dep)] {
			l.load(dep, stack, u.Pos, decls)
		}
	}
	l.p.Files = append(l.p.Files, f)
	if len(stack) == 1 {
		l.p.Entry = f
	}
	l.declare(f, len(stack) == 1, decls)
}

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}

func (l *loader) dup(pos errs.Pos, kind, name string, first errs.Pos) {
	l.add(errs.At(pos, "duplicate_name", kind+" "+name+" is already declared at "+first.String(), "rename one of them, or delete the duplicate"))
}

func (l *loader) declareValue(pos errs.Pos, kind, name string) bool {
	if first, ok := l.valueAt[name]; ok {
		l.dup(pos, kind, name, first)
		return false
	}
	l.valueAt[name] = pos
	return true
}

// declare adds the symbols of one file. In a used file (not the entry) a top-level let is a constant, and
// any other top-level statement or allow is an error, because nothing would run it.
func (l *loader) declare(f *ast.File, entry bool, decls *[]ast.TypeDecl) {
	if !entry {
		const fix = "move this into an action or fn; a used file may only declare types, secrets, mcp, let, fn and action"
		for _, a := range f.Allows {
			l.add(errs.At(a.Pos, "use_script", "allow is not allowed at the top level of a used file", fix))
		}
		for _, s := range f.Stmts {
			if let, ok := s.(*ast.Let); ok {
				f.Consts = append(f.Consts, *let)
			} else {
				l.add(errs.At(s.P(), "use_script", "a used file cannot hold top-level statements", fix))
			}
		}
		f.Stmts = nil
	}
	for _, t := range f.Types {
		if first, ok := l.typeAt[t.Name]; ok {
			l.dup(t.Pos, "type", t.Name, first)
			continue
		}
		l.typeAt[t.Name] = t.Pos
		*decls = append(*decls, t)
	}
	for i := range f.Fns {
		if fn := &f.Fns[i]; l.declareValue(fn.Pos, "fn", fn.Name) {
			l.p.Fns[fn.Name] = fn
		}
	}
	for i := range f.Actions {
		if a := &f.Actions[i]; l.declareValue(a.Pos, "action", a.Name) {
			l.p.Actions[a.Name] = a
		}
	}
	for i := range f.MCPs {
		if m := &f.MCPs[i]; l.declareValue(m.Pos, "mcp", m.Name) {
			l.p.MCPs[m.Name] = m
		}
	}
	for i := range f.Consts {
		if c := &f.Consts[i]; l.declareValue(c.Pos, "let", c.Name) {
			l.p.Consts = append(l.p.Consts, c)
		}
	}
	for _, s := range f.Secrets {
		l.p.Secrets[s.Name] = true // the same secret may be declared by several files
	}
}

// resolveTypes resolves every type declaration, in any order, by retrying until nothing more resolves.
// A type that uses its own name (a recursive type) never resolves and is reported as an unknown name.
func (l *loader) resolveTypes(pending []ast.TypeDecl) {
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var rest []ast.TypeDecl
		for _, d := range pending {
			if t, err := types.FromAST(d.Type, l.p.Types); err == nil {
				l.p.Types[d.Name] = t
				progress = true
			} else {
				rest = append(rest, d)
			}
		}
		pending = rest
	}
	for _, d := range pending {
		_, err := types.FromAST(d.Type, l.p.Types)
		l.add(err)
	}
}
