// Package check is the static checker behind `ostio check` (design 5): blocks, names, step placement, types
// and secret leaks. It never runs anything, and it reports only what it is sure of.
package check

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/types"
)

type checker struct {
	p    *program.Program
	out  []*errs.Error
	seen map[string]bool

	act     *ast.Action // the block with the body being checked; nil in a test
	in      string      // the block being checked: "action", "script", "hook", "test" or "config"
	input   types.Type  // the input record of that block; nil when it has none
	lenient bool        // inside expect ... fails: wrong values are what is tested
	anyArgs bool        // inside expect ... fails "validation_error": wrong arguments are what is tested

	llmKeys []keyUse // the built-in keys that written-out model names need
}

type keyUse struct {
	pos  errs.Pos
	name string
}

// Check returns every finding for p, sorted by file, line and column. Warnings have Warning set.
func Check(p *program.Program) (out []*errs.Error) {
	defer func() {
		if r := recover(); r != nil {
			out = []*errs.Error{panicError(r)}
		}
	}()
	c := &checker{p: p, seen: map[string]bool{}}
	for _, w := range p.Warnings {
		c.addErr(w)
	}
	c.blocks()
	slices.SortStableFunc(c.out, func(a, b *errs.Error) int {
		x, y := parseWhere(a.Where), parseWhere(b.Where)
		return cmp.Or(strings.Compare(x.File, y.File), x.Line-y.Line, x.Col-y.Col)
	})
	return c.out
}

func parseWhere(w string) errs.Pos {
	i := strings.LastIndex(w, ":")
	if i < 0 {
		return errs.Pos{File: w}
	}
	col, _ := strconv.Atoi(w[i+1:])
	rest := w[:i]
	j := strings.LastIndex(rest, ":")
	if j < 0 {
		return errs.Pos{File: rest, Line: col}
	}
	line, _ := strconv.Atoi(rest[j+1:])
	return errs.Pos{File: rest[:j], Line: line, Col: col}
}

func (c *checker) addErr(e *errs.Error) {
	key := e.Where + "|" + e.Code + "|" + e.Message
	if !c.seen[key] {
		c.seen[key] = true
		c.out = append(c.out, e)
	}
}

func (c *checker) add(pos errs.Pos, code, msg, fix string) {
	c.addErr(errs.At(pos, code, msg, fix))
}

func (c *checker) warn(pos errs.Pos, code, msg, fix string) {
	e := errs.At(pos, code, msg, fix)
	e.Warning = true
	c.addErr(e)
}

// missingSecrets warns about a declared secret, or a key a written-out model needs, that is in neither the environment nor .env.
func (c *checker) missingSecrets() {
	dot, _ := host.LoadDotEnv(filepath.Join(c.p.Dir, ".env"))
	done := map[string]bool{}
	need := func(pos errs.Pos, name string) {
		if done[name] {
			return
		}
		done[name] = true
		if _, ok := os.LookupEnv(name); ok {
			return
		}
		if _, ok := dot[name]; ok {
			return
		}
		c.warn(pos, "missing_secret", "the secret "+name+" is not set", "set "+name+" in the environment or in .env next to "+filepath.Base(c.p.Entry.Path))
	}
	for _, f := range c.p.Files {
		for _, s := range f.Secrets {
			need(s.Pos, s.Name)
		}
	}
	for _, k := range c.llmKeys {
		need(k.pos, k.name)
	}
}

// panicError turns a checker panic into one error, so `ostio check` never crashes on a program it cannot follow.
func panicError(r any) *errs.Error {
	return errs.New("internal_error", fmt.Sprint("the checker failed: ", r), "this is a bug in ostio; please report it with the program")
}
