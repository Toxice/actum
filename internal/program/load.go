// Package program loads an entry .act file and the files it `use`s into one Program (design 5.6).
package program

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/parser"
	"github.com/toxice/ostio-cli/internal/types"
)

// Program is every loaded file joined into one set of symbol tables.
// Files lists dependencies before the files that use them, with Entry last.
// Server, Schedules, Webhooks, Tests and hooks come from the entry file only.
type Program struct {
	Dir       string // absolute directory of the entry file
	Entry     *ast.File
	Files     []*ast.File
	Types     map[string]types.Type
	Actions   map[string]*ast.Action // actions, scripts and hooks
	Secrets   map[string]bool
	Settings  map[string]*ast.Setting
	APIs      map[string]*ast.API
	MCPs      map[string]*ast.MCP
	LLMs      map[string]*ast.LLM
	Server    *ast.Server
	Schedules []*ast.Schedule
	Webhooks  []*ast.Webhook
	Tests     []*ast.Test
	Warnings  []*errs.Error // ignored blocks of used files
}

// Tools lists the actions an agent can call, sorted by name.
func (p *Program) Tools() []*ast.Action {
	var out []*ast.Action
	for _, a := range p.Actions {
		if a.Kind == "action" {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b *ast.Action) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// FileDir is the folder of a loaded file, which its relative paths resolve against. name is a Pos.File.
func (p *Program) FileDir(name string) string {
	n := filepath.FromSlash(name)
	if !filepath.IsAbs(n) {
		n = filepath.Join(p.Dir, n)
	}
	return filepath.Dir(n)
}

type loader struct {
	p    *Program
	errs []*errs.Error
	seen map[string]bool     // file key -> loaded (or being loaded)
	at   map[string]errs.Pos // "namespace name" -> first declaration
}

// Load reads path and everything it uses. Errors are collected, not stopped at the first: the Program is
// always returned, partly filled when there are errors.
func Load(path string) (*Program, []*errs.Error) {
	p := &Program{
		Types: map[string]types.Type{}, Actions: map[string]*ast.Action{}, Secrets: map[string]bool{},
		Settings: map[string]*ast.Setting{}, APIs: map[string]*ast.API{}, MCPs: map[string]*ast.MCP{},
		LLMs: map[string]*ast.LLM{},
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return p, []*errs.Error{errs.New("not_found", "cannot resolve "+path, "check the file path")}
	}
	p.Dir = filepath.Dir(abs)
	l := &loader{p: p, seen: map[string]bool{}, at: map[string]errs.Pos{}}
	var decls []ast.TypeDecl
	l.load(abs, nil, errs.Pos{}, &decls)
	l.resolveTypes(decls)
	return p, l.errs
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

// Limits of what use may pull in.
const (
	maxUsed     = 200
	maxUsedSize = 1 << 20
	maxFields   = 2000 // of one type written out in full
)

func isAct(p string) bool { return strings.EqualFold(filepath.Ext(p), ".act") }

// readUsed reads a used file: a regular file of at most 1 MB.
func readUsed(abs string) ([]byte, error) {
	st, err := os.Stat(abs) // before Open, which would wait on a pipe
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUsedSize+1))
	if err == nil && len(b) > maxUsedSize {
		err = errors.New("it is larger than 1 MB")
	}
	return b, err
}

// load reads one file, then the files it uses, then adds its own symbols. stack holds the files being loaded, for cycle detection.
func (l *loader) load(abs string, stack []string, usedAt errs.Pos, decls *[]ast.TypeDecl) {
	name := l.display(abs)
	src, err := os.ReadFile(abs)
	if usedAt.Line > 0 {
		src, err = readUsed(abs)
	}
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
		if i := slices.Index(stack, depName); i >= 0 {
			cycle := append(slices.Clone(stack[i:]), depName)
			l.add(errs.At(u.Pos, "parse_error", "use cycle: "+strings.Join(cycle, " -> "), "remove one of the use lines so the files no longer use each other in a circle"))
			continue
		}
		// only Ostio source is read, by its own name and by what a link leads to: an error quotes what it read
		real, err := filepath.EvalSymlinks(dep)
		if err != nil {
			real = dep // missing: the read reports it
		}
		if !isAct(dep) || !isAct(real) {
			l.add(errs.At(u.Pos, "validation_error", "use takes only .act files, not "+depName, `write use "./file.act"`))
			continue
		}
		if !l.seen[key(dep)] {
			if len(l.seen) > maxUsed { // seen holds the entry file too
				l.add(errs.At(u.Pos, "too_large", "a program may use at most 200 files", "put related blocks in one file"))
				break
			}
			l.load(dep, stack, u.Pos, decls)
		}
	}
	l.p.Files = append(l.p.Files, f)
	l.declare(f, len(stack) == 1, decls)
}

// declareOnce reports a second declaration of name in one namespace.
func (l *loader) declareOnce(pos errs.Pos, space, kind, name string) bool {
	k := space + " " + name
	if first, ok := l.at[k]; ok {
		what := kind + " " + name
		l.add(errs.At(pos, "duplicate_name", what+" is already declared at "+first.String(), "rename one of them, or delete the duplicate"))
		return false
	}
	l.at[k] = pos
	return true
}

// ignore warns about a block that only counts in the entry file.
func (l *loader) ignore(pos errs.Pos, kind string) {
	e := errs.At(pos, "ignored_block", "the "+kind+" block of a used file is ignored", "move it into the file you run, or delete it")
	e.Warning = true
	l.p.Warnings = append(l.p.Warnings, e)
}

func (l *loader) declare(f *ast.File, entry bool, decls *[]ast.TypeDecl) {
	p := l.p
	if entry {
		p.Entry, p.Schedules, p.Webhooks, p.Tests = f, f.Schedules, f.Webhooks, f.Tests
		for _, s := range f.Servers {
			if l.declareOnce(s.Pos, "server", "server", "block") {
				p.Server = s
			}
		}
	} else {
		for _, s := range f.Servers {
			l.ignore(s.Pos, "server")
		}
		for _, s := range f.Schedules {
			l.ignore(s.Pos, "schedule")
		}
		for _, w := range f.Webhooks {
			l.ignore(w.Pos, "webhook")
		}
		for _, t := range f.Tests {
			l.ignore(t.Pos, "test")
		}
	}
	for _, t := range f.Types {
		if l.declareOnce(t.Pos, "type", "type", t.Name) {
			*decls = append(*decls, t)
		}
	}
	for _, a := range f.Actions {
		if a.Kind == "hook" && !entry {
			l.ignore(a.Pos, "hook")
		} else if l.declareOnce(a.Pos, "action", a.Kind, a.Name) {
			p.Actions[a.Name] = a
		}
	}
	for _, a := range f.APIs {
		if l.declareOnce(a.Pos, "api", "api", a.Name) {
			p.APIs[a.Name] = a
		}
	}
	for _, m := range f.MCPs {
		if l.declareOnce(m.Pos, "mcp", "mcp", m.Name) {
			p.MCPs[m.Name] = m
		}
	}
	for _, v := range f.LLMs {
		if _, ok := builtinVendors[v.Name]; ok {
			l.add(errs.At(v.Pos, "duplicate_name", "llm "+v.Name+" is built in", "remove the block to use the built-in "+v.Name+", or give it another name"))
		} else if l.declareOnce(v.Pos, "llm", "llm", v.Name) {
			p.LLMs[v.Name] = v
		}
	}
	// secrets and settings are both read as UPPER names; several files may declare the same one
	for _, s := range f.Secrets {
		if p.Settings[s.Name] != nil {
			l.declareOnce(s.Pos, "value", "secret", s.Name)
		} else if !p.Secrets[s.Name] {
			p.Secrets[s.Name] = true
			l.at["value "+s.Name] = s.Pos
		}
	}
	for i := range f.Settings {
		s := &f.Settings[i]
		if old := p.Settings[s.Name]; old != nil && old.HasDefault == s.HasDefault && old.Default == s.Default {
			continue
		}
		if l.declareOnce(s.Pos, "value", "setting", s.Name) {
			p.Settings[s.Name] = s
		}
	}
}

// resolveTypes resolves every type declaration, in any order, by retrying until nothing more resolves.
// A type that uses its own name (a recursive type) never resolves and is reported as an unknown name.
func (l *loader) resolveTypes(pending []ast.TypeDecl) {
	sizes := map[types.Type]int{}
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var rest []ast.TypeDecl
		for _, d := range pending {
			if t, err := types.FromAST(d.Type, l.p.Types); err == nil {
				if types.Size(t, sizes) > maxFields {
					l.add(errs.At(d.Pos, "validation_error", "type "+d.Name+" expands to more than 2000 fields",
						"a type counts once each time it is used; make it smaller, or use list<T> or any for the repeated part"))
					t = types.Any // so what uses the name is still checked
				}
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
