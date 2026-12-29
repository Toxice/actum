// Package interp is the runtime of Ostio (design 5.2 to 5.10): an action's body is one chain of steps.
package interp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/perms"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/types"
	"github.com/toxice/ostio-cli/internal/value"
)

const (
	loopLimit = 1_000_000 // items and calls in one action call
	maxDepth  = 1000      // actions calling actions
	maxLive   = 256       // map goroutines at once; past it an item runs on the caller's goroutine
)

// Runtime runs the actions of one Program.
type Runtime struct {
	Prog    *program.Program
	Host    host.Host
	Secrets map[string]string // secret name -> value
	Log     io.Writer         // stderr by default, never stdout
	NoScrub bool              // ostio test: secrets are literals in the file, so hiding them only garbles text

	settings   map[string]any
	settingErr map[string]*errs.Error
	secretErr  map[string]*errs.Error // mock secret X fails "code"
	perms      map[string]perms.Set
	limits     map[string]time.Duration
	locks      map[*ast.Step]bool // the KV steps that take a lock

	retrySleep  func(time.Duration) // tests replace these two; nil means real sleeping and math/rand
	retryJitter func() float64

	logMu   sync.Mutex
	scrubMu sync.Mutex
	extra   []string // derived forms of secrets (e.g. base64 of basic auth) that scrubText also hides
}

// New builds a runtime. Secrets and settings are read from the host's environment (then .env) now.
func New(p *program.Program, h host.Host) *Runtime {
	rt := &Runtime{Prog: p, Host: h, Secrets: map[string]string{}, Log: os.Stderr,
		perms: map[string]perms.Set{}, limits: map[string]time.Duration{}, locks: map[*ast.Step]bool{}}
	for name, a := range p.Actions {
		rt.perms[name], rt.limits[name] = p.Permissions(a), p.Limit(a)
		maps.Copy(rt.locks, p.Locks(a))
	}
	rt.LoadSecrets()
	rt.loadSettings()
	return rt
}

func (rt *Runtime) getenv(name string) (string, bool) {
	if rt.Host == nil {
		return "", false
	}
	return rt.Host.Getenv(name)
}

// LoadSecrets fills Secrets for every declared secret the host has, and for the LLM keys, so that they are
// scrubbed like one. A missing one raises missing_secret at its use.
func (rt *Runtime) LoadSecrets() {
	for _, name := range append(slices.Collect(maps.Keys(rt.Prog.Secrets)), program.LLMKeys...) {
		if v, ok := rt.getenv(name); ok {
			rt.Secrets[name] = v
		}
	}
}

// loadSettings reads each setting from the environment, parsed to the type of its default.
func (rt *Runtime) loadSettings() {
	rt.settings, rt.settingErr = map[string]any{}, map[string]*errs.Error{}
	for name, s := range rt.Prog.Settings {
		text, ok := rt.getenv(name)
		if !ok {
			if s.HasDefault {
				rt.settings[name] = s.Default
			} else {
				rt.settingErr[name] = errs.At(s.Pos, "missing_setting", "the setting "+name+" is not set", "set "+name+" in the environment or in .env next to "+rt.entryName())
			}
			continue
		}
		v, err := parseSetting(s.Default, text)
		if err != nil {
			rt.settingErr[name] = errs.At(s.Pos, "validation_error", "the setting "+name+" is "+strconv.Quote(text)+", which is not "+err.Error(), "set "+name+" to a value like its default")
			continue
		}
		rt.settings[name] = v
	}
}

func parseSetting(def any, text string) (any, error) {
	switch def.(type) {
	case int64:
		if v, err := strconv.ParseInt(text, 10, 64); err == nil {
			return v, nil
		}
		return nil, fmt.Errorf("an int")
	case float64:
		if v, err := strconv.ParseFloat(text, 64); err == nil {
			return v, nil
		}
		return nil, fmt.Errorf("a number")
	case bool:
		if v, err := strconv.ParseBool(text); err == nil {
			return v, nil
		}
		return nil, fmt.Errorf("true or false")
	case time.Duration:
		if v, err := types.Validate(types.Duration, text, "$"); err == nil {
			return v, nil
		}
		return nil, fmt.Errorf("a duration such as 30s")
	}
	return text, nil
}

// SetSetting replaces a setting, as `mock setting` does. Text is parsed like a value from the environment.
func (rt *Runtime) SetSetting(name string, v any) *errs.Error {
	s := rt.Prog.Settings[name]
	if s == nil {
		return unknown("setting", name, slices.Collect(maps.Keys(rt.Prog.Settings)))
	}
	if text, ok := v.(string); ok {
		parsed, err := parseSetting(s.Default, text)
		if err != nil {
			return errs.New("validation_error", "the setting "+name+" is "+strconv.Quote(text)+", which is not "+err.Error(), "set "+name+" to a value like its default")
		}
		v = parsed
	}
	rt.settings[name] = v
	delete(rt.settingErr, name)
	return nil
}

// FailSecret and FailSetting make every use of the name raise err, as `mock secret X fails "code"` does.
func (rt *Runtime) FailSecret(name string, err *errs.Error) {
	if rt.secretErr == nil {
		rt.secretErr = map[string]*errs.Error{}
	}
	rt.secretErr[name] = err
}

func (rt *Runtime) FailSetting(name string, err *errs.Error) *errs.Error {
	if rt.Prog.Settings[name] == nil {
		return unknown("setting", name, slices.Collect(maps.Keys(rt.Prog.Settings)))
	}
	rt.settingErr[name] = err
	return nil
}

// secret is the value of a secret at its use.
func (rt *Runtime) secret(name string) (string, *errs.Error) {
	if e := rt.secretErr[name]; e != nil {
		c := *e
		return "", &c
	}
	if v, ok := rt.Secrets[name]; ok {
		return v, nil
	}
	return "", errs.New("missing_secret", "the secret "+name+" is not set", "set "+name+" in the environment or in .env next to "+rt.entryName())
}

// CheckSettings is the first setting that is missing or has a bad value; `run` and `serve` stop on it.
func (rt *Runtime) CheckSettings() *errs.Error {
	for _, name := range slices.Sorted(maps.Keys(rt.settingErr)) {
		return rt.scrub(rt.settingErr[name])
	}
	return nil
}

func (rt *Runtime) entryName() string {
	if rt.Prog.Entry == nil {
		return "the entry file"
	}
	return filepath.Base(rt.Prog.Entry.Path)
}

// SetRetrySleep replaces the backoff wait; the test runner passes a no-op. nil restores real sleeping.
func (rt *Runtime) SetRetrySleep(f func(time.Duration)) { rt.retrySleep = f }

// Close releases what the host keeps open, such as MCP sessions.
func (rt *Runtime) Close() error {
	if c, ok := rt.Host.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// frame is the state of one chain. It is copied for each nested chain and map item; loops is shared.
type frame struct {
	rt       *Runtime
	ctx      context.Context
	act      *ast.Action // the block we are inside; nil in a test line or a Code Mode script
	perms    perms.Set
	it       any // _
	input    any
	names    *scope
	loops    *int64
	depth    int
	codemode bool
	calls    []string // actions on the call stack, each name once
	live     *atomic.Int32
	holds    *holds     // key locks of this action call or map item
	dec      *decisions // what the hook being run has decided; nil outside a hook
	inHook   bool       // a hook's own TOOL calls are not guarded, or hooks would call each other without end
	testing  bool       // a line of a test: mocks answer everything, so it needs no permission
}

func (rt *Runtime) newFrame(ctx context.Context) *frame {
	return &frame{rt: rt, ctx: ctx, loops: new(int64), live: new(atomic.Int32), holds: &holds{}}
}

// run is the boundary of every entry point: a panic becomes an error, and errors are scrubbed.
func (rt *Runtime) run(f func() (any, *errs.Error)) (any, *errs.Error) {
	v, err := guard(f)
	return v, rt.scrub(err)
}

// Call runs an action, script or hook by name.
func (rt *Runtime) Call(ctx context.Context, name string, args *value.Object) (any, *errs.Error) {
	return rt.run(func() (any, *errs.Error) {
		a, ok := rt.Prog.Actions[name]
		if !ok {
			return nil, unknown("action", name, slices.Collect(maps.Keys(rt.Prog.Actions)))
		}
		return rt.newFrame(ctx).call(a, args)
	})
}

// Eval evaluates one expression outside any action: test lines and mock values.
func (rt *Runtime) Eval(ctx context.Context, x ast.Expr) (any, *errs.Error) {
	return rt.run(func() (any, *errs.Error) {
		f := rt.newFrame(ctx)
		defer f.holds.release()
		return f.eval(x)
	})
}

// TestLine evaluates one expression of a test block. It has no action, so no permissions: only the test runner
// may call it, on a host that answers everything from mocks. Paths start at the program's folder.
func (rt *Runtime) TestLine(ctx context.Context, x ast.Expr) (any, *errs.Error) {
	return rt.run(func() (any, *errs.Error) {
		f := rt.newFrame(ctx)
		f.testing, f.perms.Base = true, rt.Prog.Dir
		defer f.holds.release()
		return f.eval(x)
	})
}

// RunCodeMode runs a model-written chain: it sees the actions and the pure steps, nothing else.
func (rt *Runtime) RunCodeMode(ctx context.Context, c *ast.Chain) (any, *errs.Error) {
	return rt.run(func() (any, *errs.Error) {
		if err := rt.refuse(c); err != nil {
			return nil, err
		}
		f := rt.newFrame(ctx)
		f.codemode, f.it, f.input = true, value.NewObject(), value.NewObject()
		defer f.holds.release()
		return f.eval(c)
	})
}

// PanicPrefix starts the message of the error a panic became; a server for strangers must not pass the rest on.
const PanicPrefix = "internal panic: "

// guard turns a Go panic into an internal_error, so one bad call never crashes the process.
func guard(fn func() (any, *errs.Error)) (v any, err *errs.Error) {
	defer func() {
		if r := recover(); r != nil {
			v, err = nil, errs.New("internal_error", fmt.Sprintf(PanicPrefix+"%v", r), "this is a bug in ostio; report it together with the code that caused it")
		}
	}()
	return fn()
}

func (rt *Runtime) scrub(e *errs.Error) *errs.Error {
	if e == nil {
		return e
	}
	c := *e
	c.Message, c.Fix, c.Where = rt.scrubText(c.Message), rt.scrubText(c.Fix), rt.scrubText(c.Where)
	return &c
}

// ScrubText hides every secret value (and derived form) in s; the CLI uses it on what it prints.
func (rt *Runtime) ScrubText(s string) string { return rt.scrubText(s) }

func (rt *Runtime) addScrub(s string) {
	rt.scrubMu.Lock()
	defer rt.scrubMu.Unlock()
	if !slices.Contains(rt.extra, s) {
		rt.extra = append(rt.extra, s)
	}
}

// jsonLevels is how often a result may have been JSON-encoded on top of itself: .text() in an action, again in
// a Code Mode script, then the reply and its text content.
const jsonLevels = 5

// spellings is v as output may hold it: plain and Go-quoted, each JSON-escaped up to jsonLevels times, with and
// without the \u003c form of < > &.
func spellings(v string, out map[string]bool) {
	q := strconv.Quote(v)
	level := []string{v, q[1 : len(q)-1]}
	out[level[0]], out[level[1]] = true, true
	var b strings.Builder
	enc := json.NewEncoder(&b)
	for range jsonLevels {
		var next []string
		for _, s := range level {
			for _, html := range []bool{true, false} {
				b.Reset()
				enc.SetEscapeHTML(html)
				_ = enc.Encode(s) // a string cannot fail
				e := strings.TrimSuffix(b.String(), "\n")
				if e = e[1 : len(e)-1]; e != s && !slices.Contains(next, e) {
					next, out[e] = append(next, e), true
				}
			}
		}
		level = next
	}
}

// scrubText hides every spelling of every secret value in s.
func (rt *Runtime) scrubText(s string) string {
	if rt.NoScrub {
		return s
	}
	values := slices.Collect(maps.Values(rt.Secrets))
	rt.scrubMu.Lock()
	values = append(values, rt.extra...)
	rt.scrubMu.Unlock()
	return Hide(s, values)
}

// Hide replaces every spelling of every value in s with ***, longest first so "abcdef" is not left as
// "***def". The runtime and the commands without one both use it.
func Hide(s string, values []string) string {
	forms := map[string]bool{}
	for _, v := range values {
		if v != "" {
			// as it is, and as each way of writing a url puts it
			for _, u := range []string{v, url.PathEscape(v), url.QueryEscape(v), escapeKept(v)} {
				spellings(u, forms)
			}
		}
	}
	for _, f := range slices.SortedFunc(maps.Keys(forms), func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	}) {
		s = strings.ReplaceAll(s, f, "***")
	}
	return s
}

// check stops a call whose context ended: timeout for a deadline, internal_error for a cancel.
func (f *frame) check() *errs.Error {
	err := f.ctx.Err()
	if err == nil {
		return nil
	}
	if err != context.DeadlineExceeded {
		return errs.New("internal_error", "the call was cancelled", "run it again")
	}
	who := "the script"
	if f.act != nil {
		who = f.act.Kind + " " + f.act.Name + " (limit " + value.FormatDuration(f.rt.limits[f.act.Name]) + ")"
	}
	return errs.New("timeout", who+" ran out of time", "raise the limit with timeout = 2m on the action, or make the work smaller")
}

// charge counts n items against the call's limit, so no chain can loop or build without end.
func (f *frame) charge(n int) *errs.Error {
	if atomic.AddInt64(f.loops, int64(min(n, loopLimit+1))) > loopLimit {
		return errs.New("loop_limit", fmt.Sprintf("one call handled more than %d items", loopLimit), "work on a smaller list: filter or take(n) first")
	}
	return nil
}

// bytes charges for text: a hundred bytes count as one item.
func (f *frame) bytes(n int) *errs.Error { return f.charge(n / 100) }

func unknown(what, name string, cands []string) *errs.Error {
	slices.Sort(cands) // map order is random; keep messages stable
	fix := "check the spelling, or declare it first"
	if c := types.Closest(name, cands); c != "" {
		fix = `did you mean "` + c + `"?`
	}
	return errs.New("unknown_name", "unknown "+what+" "+name, fix)
}
