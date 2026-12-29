package interp

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/value"
)

func init() {
	effects["NOW"] = func(f *frame, _ *ast.Step) (any, *errs.Error) {
		h, err := f.hostFor("NOW")
		if err != nil {
			return nil, err
		}
		return h.Now().UTC().Format(time.RFC3339), nil
	}
	effects["UUID"] = func(f *frame, _ *ast.Step) (any, *errs.Error) {
		h, err := f.hostFor("UUID")
		if err != nil {
			return nil, err
		}
		return h.UUID(), nil
	}
	effects["LOG"] = logStep
	effects["RUN"], effects["READ"], effects["WRITE"] = runStep, readStep, writeStep
}

func (f *frame) host() (host.Host, *errs.Error) {
	if f.rt.Host == nil {
		return nil, errs.New("internal_error", "this run has no host for outside calls", "run the file with the ostio command, or give the Runtime a host")
	}
	return f.rt.Host, nil
}

// A test's host may implement these two. Unmocked refuses a step whose host method cannot fail (NOW, UUID).
// Ordered asks map to run one item at a time, so that mocked ids come in item order.
type (
	mocker  interface{ Unmocked(step string) *errs.Error }
	orderer interface{ Ordered() bool }
)

func (f *frame) hostFor(step string) (host.Host, *errs.Error) {
	h, err := f.host()
	if m, ok := h.(mocker); ok && err == nil {
		if err := m.Unmocked(step); err != nil {
			c := *err
			return nil, &c
		}
	}
	return h, err
}

func (f *frame) ordered() bool {
	o, ok := f.rt.Host.(orderer)
	return ok && o.Ordered()
}

// logStep writes a JSON line to stderr and keeps _.
func logStep(f *frame, s *ast.Step) (any, *errs.Error) {
	v, err := f.eval(s.Args[0].Value)
	if err != nil {
		return nil, err
	}
	line := value.NewObject()
	line.Set("time", time.Now().UTC().Format(time.RFC3339Nano))
	line.Set("message", toStr(v))
	b, merr := value.Marshal(line)
	if merr != nil {
		return nil, value.AsErr(merr, errs.New("type_error", "cannot log this value: "+merr.Error(), "log plain values only"))
	}
	f.rt.logLine(f.rt.scrubText(string(b)))
	return f.it, nil
}

// runStep starts a program directly, with no shell, and gives its stdout. Arguments are not path-checked
// (design 5.7); only the program itself needs permission.
func runStep(f *frame, s *ast.Step) (any, *errs.Error) {
	cmd, err := arg[string](f, s, 0, "the program in quotes")
	if err != nil {
		return nil, err
	}
	name := filepath.Base(strings.ReplaceAll(cmd, `\`, "/"))
	byPath := strings.ContainsAny(cmd, `/\`)
	if !f.testing && !f.perms.Cmd(cmd) {
		if byPath { // a program given by path needs that path in the allow
			name = filepath.ToSlash(cmd)
		} else {
			name = strings.TrimSuffix(name, filepath.Ext(name))
		}
		return nil, f.denied("run "+cmd, "run", name)
	}
	req := host.RunRequest{Cmd: cmd, Cwd: f.perms.Base, Hide: f.rt.Prog.SecretEnv()}
	if byPath { // run the file that was checked, not one of the same relative name under cwd
		req.Cmd = f.perms.Abs(cmd)
	}
	if len(s.Args) > 1 {
		list, err := arg[[]any](f, s, 1, "the arguments as a list")
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			switch x.(type) {
			case string, int64, float64, bool:
				req.Args = append(req.Args, toStr(x))
			default:
				return nil, errs.New("type_error", "a RUN argument must be a str or a number, got "+typeOf(x), "pass text; a secret can only go to env({NAME: SECRET})")
			}
		}
	}
	if err := f.runOptions(s, &req); err != nil {
		return nil, err
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	var out []byte
	err = f.attempt(s, runCall, func(ctx context.Context, _ int) error {
		r, e := h.Run(ctx, req)
		if e != nil {
			return e
		}
		out = r.Out
		if r.Code == 0 {
			return nil
		}
		// scrub before the cut, which could leave half a secret
		tail := f.rt.scrubText(strings.ToValidUTF8(strings.TrimSpace(string(r.Err)), "?"))
		if len(tail) > snippetMax {
			tail = strings.ToValidUTF8(tail[len(tail)-snippetMax:], "")
		}
		fe := errs.New("run_failed", fmt.Sprintf("%s exited with code %d: %s", name, r.Code, tail), "read the program's error text above, then check its arguments and input")
		fe.Retryable = r.Code > 125 || r.Code < 0 // 1-125 is the program's own verdict; else it was killed or could not start
		return fe
	})
	if err != nil {
		return nil, err
	}
	return strings.ToValidUTF8(string(out), "?"), nil
}

// runOptions reads cwd, stdin and env. env is one of the places where a secret may be named.
func (f *frame) runOptions(s *ast.Step, req *host.RunRequest) *errs.Error {
	if o, ok := f.opt(s, "cwd"); ok {
		dir, err := arg[string](f, o, 0, "a folder in quotes")
		if err != nil {
			return err
		}
		req.Cwd = f.perms.Abs(dir)
	}
	if o, ok := f.opt(s, "stdin"); ok {
		text, err := arg[string](f, o, 0, "text (use .text() on a value)")
		if err != nil {
			return err
		}
		req.Stdin = []byte(text)
	}
	o, ok := f.opt(s, "env")
	if !ok {
		return nil
	}
	x := o.Args[0].Value
	if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
		x = c.Head
	}
	req.Env = map[string]string{}
	set := func(k string, v any) *errs.Error {
		text, err := plain("env "+k, v)
		req.Env[k] = text
		return err
	}
	if rec, ok := x.(*ast.Record); ok {
		for i, e := range rec.Values {
			v, err := f.secretValue(e)
			if err != nil {
				return err
			}
			if err := set(rec.Keys[i], v); err != nil {
				return err
			}
		}
		return nil
	}
	v, err := f.eval(x)
	if err != nil {
		return err
	}
	rec, ok := v.(*value.Object)
	if !ok {
		return errs.New("type_error", "env needs a record, got "+typeOf(v), `write env({"NAME": value})`)
	}
	keys, vals := rec.Entries()
	for i, k := range keys {
		if err := set(k, vals[i]); err != nil {
			return err
		}
	}
	return nil
}

// denied is the error of a call the action has no permission for, with the line that would give it.
func (f *frame) denied(what, key, val string) *errs.Error {
	who := "this script"
	if f.act != nil {
		who = f.act.Kind + " " + f.act.Name
	}
	return errs.New("permission_denied", who+" may not "+what, f.allowFix("add: allow { "+key+" = ["+strconv.Quote(val)+"] }"))
}

// pathArg is the path of READ or WRITE. Where text comes before a {...}, that value may not be an absolute
// path: "./docs/{p}" says "a file under docs", and p = "/etc/passwd" asks for something else.
func (f *frame) pathArg(x ast.Expr) (string, *errs.Error) {
	if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
		x = c.Head
	}
	str, ok := x.(*ast.Str)
	if !ok {
		v, err := f.eval(x)
		if err != nil {
			return "", err
		}
		s, ok := v.(string)
		if !ok {
			return "", errs.New("type_error", "the path must be a str, got "+typeOf(v), `write READ("./folder/file")`)
		}
		return s, nil
	}
	var b strings.Builder
	for _, p := range str.Parts {
		text := p.Text
		if p.X != nil {
			v, err := f.eval(p.X)
			if err != nil {
				return "", err
			}
			text = toStr(v)
			drive := len(text) > 1 && text[1] == ':'
			if b.Len() > 0 && (drive || strings.HasPrefix(text, "/") || strings.HasPrefix(text, `\`)) {
				return "", errs.New("permission_denied", "a value put into a path may not be an absolute path: "+strconv.Quote(f.short(text, 80)), "pass a name relative to the folder, as in notes/a.md")
			}
		}
		if err := f.bytes(len(text)); err != nil {
			return "", err
		}
		b.WriteString(text)
	}
	return b.String(), nil
}

// file checks a READ or WRITE path after cleaning it, and gives it absolute.
// shortcut: the check reads the path's text, so a link that already sits in an allowed folder is followed;
// resolve links here if folders written by others ever become a target.
func (f *frame) file(s *ast.Step, write bool) (string, *errs.Error) {
	p, err := f.pathArg(s.Args[0].Value)
	if err != nil {
		return "", err
	}
	abs := f.perms.Abs(p)
	verb, key, can := "read", "read", f.perms.CanRead
	if write {
		verb, key, can = "write", "write", f.perms.CanWrite
	}
	if f.testing {
		return abs, nil
	}
	if inHub(abs) {
		return "", f.hubClosed(verb, p)
	}
	// inHub takes any folder with this file for a hub's, so writing one would close the folder to the program
	if write && slices.ContainsFunc(linked(abs), func(t string) bool { return path.Base(plainName(t)) == "hub.lock" }) {
		return "", errs.New("permission_denied", "nothing may write "+f.short(filepath.ToSlash(p), 200)+": a file named hub.lock marks a hub folder, which no allow opens",
			"give the file another name")
	}
	if can(p) {
		if !literal(s.Args[0].Value) && f.protected(abs) && !f.named(abs, write) {
			return "", errs.New("permission_denied", "a path built at run time may not "+verb+" "+f.short(filepath.ToSlash(p), 200)+": .env, the data folder and the program's files are protected",
				f.allowFix("write the path as a literal in the code, or name that exact file in allow { "+key+" = [...] }"))
		}
		return abs, nil
	}
	dir := filepath.Dir(abs)
	if rel, err := filepath.Rel(f.perms.Base, dir); err == nil && f.perms.Base != "" && !strings.HasPrefix(rel, "..") {
		if dir = "./" + rel; rel == "." {
			dir = "."
		}
	}
	return "", f.denied(verb+" "+f.short(filepath.ToSlash(p), 200), key, filepath.ToSlash(dir))
}

func readStep(f *frame, s *ast.Step) (any, *errs.Error) {
	p, err := f.file(s, false)
	if err != nil {
		return nil, err
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	b, e := h.ReadFile(p)
	if e != nil {
		return nil, f.hostErr(e)
	}
	return strings.ToValidUTF8(string(b), "?"), nil
}

// writeStep writes the text and gives it back, so the chain can go on with it.
func writeStep(f *frame, s *ast.Step) (any, *errs.Error) {
	p, err := f.file(s, true)
	if err != nil {
		return nil, err
	}
	text, err := arg[string](f, s, 1, "the text (use .text() on a value)")
	if err != nil {
		return nil, err
	}
	h, err := f.host()
	if err != nil {
		return nil, err
	}
	if err := f.check(); err != nil { // working out the text may have outlasted the call
		return nil, err
	}
	if e := h.WriteFile(p, []byte(text)); e != nil {
		return nil, f.hostErr(e)
	}
	return text, nil
}
