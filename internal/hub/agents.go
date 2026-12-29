package hub

// The user's .act files: each is loaded into its own runtime, started, stopped and reloaded (design 5.1, 5.2).

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/mcpserve"
	"github.com/toxice/ostio-cli/internal/serve"
)

// Agent is what the app shows of one file. Status: running, stopped, broken.
type Agent struct {
	Name, File, Status string
	Problems           []*errs.Error
	Actions            []Offer
}

// Offer is an action that others may be allowed to call.
type Offer struct {
	Agent       string `json:"agent"`
	Action      string `json:"action"`
	Description string `json:"description"`
	Input       any    `json:"input"`
	Output      any    `json:"output"`
}

// loaded is one file. op is held for a whole Start, Stop or Reload; the fields under it are written under
// Agents.mu too, so whoever holds either may read them.
type loaded struct {
	op          sync.Mutex
	file, label string

	name     string // the server name; "" while broken
	claim    string // a name being switched to, under Agents.mu
	status   string
	problems []*errs.Error
	offers   []Offer
	rt       *interp.Runtime // only while running
	data     string
	stop     func() // of the schedules of rt
}

func (l *loaded) listed() string {
	if l.name != "" {
		return l.name
	}
	return l.label
}

// Agents runs the files. It is safe for concurrent use.
type Agents struct {
	open      func(file string) (*interp.Runtime, string, []*errs.Error)
	forget    func(agent string, offered []string) *errs.Error // nil: nothing to do
	drain     func(rt *interp.Runtime, wait time.Duration)     // nil: nothing to do
	drainWait time.Duration

	// Tasks asks Runtime under its own lock, so forget and drain are never called under mu.
	mu     sync.Mutex
	all    []*loaded // fixed once NewAgents returns
	closed bool      // no agent starts any more

	// held to check that a tick is offered and save it, and to forget ticks and switch the offers, so that no tick
	// stays for an action that is gone. Taken before mu and the book's lock; never while Tasks holds its own.
	offering sync.Mutex
}

// NewAgents loads and starts every file. A file that cannot run is listed as broken, under its file name.
func NewAgents(files []string, open func(file string) (*interp.Runtime, string, []*errs.Error)) *Agents {
	a := &Agents{open: open, drainWait: 5 * time.Second}
	a.all = buildLoaded(files)
	for _, l := range a.all {
		a.load(l, true) // the problems are listed
	}
	return a
}

func buildLoaded(files []string) []*loaded {
	var all []*loaded
	seen := map[string]bool{}
	for _, file := range files {
		if abs, err := filepath.Abs(file); err == nil {
			file = abs
		}
		key := file
		if runtime.GOOS == "windows" {
			key = strings.ToLower(file)
		}
		if !seen[key] {
			seen[key] = true
			all = append(all, &loaded{file: file})
		}
	}
	// a label has a dot, so it can never equal a server name
	short := func(file string) string { return filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file) }
	bases, shorts := map[string]int{}, map[string]int{}
	for _, l := range all {
		bases[filepath.Base(l.file)]++
		shorts[short(l.file)]++
	}
	for _, l := range all {
		switch {
		case bases[filepath.Base(l.file)] == 1:
			l.label = filepath.Base(l.file)
		case shorts[short(l.file)] == 1:
			l.label = short(l.file)
		default:
			l.label = filepath.ToSlash(l.file)
		}
	}
	return all
}

// Replace swaps the running agent set to files (used by MountProject/UnmountProject) without closing Agents
// permanently and without calling forget on inactive projects. It returns the previous file paths.
func (a *Agents) Replace(files []string) []string {
	a.mu.Lock()
	old := a.all
	prevFiles := make([]string, 0, len(old))
	for _, l := range old {
		prevFiles = append(prevFiles, l.file)
	}
	a.all = nil
	a.mu.Unlock()

	for _, l := range old {
		l.op.Lock()
		a.halt(l)
		l.op.Unlock()
	}

	next := buildLoaded(files)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return prevFiles
	}
	a.all = next
	a.mu.Unlock()

	prevForget := a.forget
	a.forget = nil // mounting/unmounting a project must never wipe ticks from inactive projects
	for _, l := range next {
		a.load(l, true)
	}
	a.forget = prevForget
	return prevFiles
}

// List is every file, in the order given.
func (a *Agents) List() []Agent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Agent{}
	for _, l := range a.all {
		out = append(out, Agent{Name: l.listed(), File: l.file, Status: l.status, Problems: slices.Clone(l.problems), Actions: slices.Clone(l.offers)})
	}
	return out
}

// Runtime is what answers a call of agent/action: only a running agent, only an offered action.
func (a *Agents) Runtime(agent, action string) (*interp.Runtime, *ast.Action, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, l := range a.all {
		if l.status == "running" && l.name == agent && slices.ContainsFunc(l.offers, func(o Offer) bool { return o.Action == action }) {
			return l.rt, l.rt.Prog.Actions[action], true
		}
	}
	return nil, nil, false
}

// lock finds the agent listed as name and holds its op lock.
func (a *Agents) lock(name string) (*loaded, *errs.Error) {
	a.mu.Lock()
	i := slices.IndexFunc(a.all, func(l *loaded) bool { return l.listed() == name })
	a.mu.Unlock()
	if i < 0 {
		return nil, errs.New("not_found", "no agent is named "+strconv.Quote(name), "reload the list of agents")
	}
	a.all[i].op.Lock()
	return a.all[i], nil
}

// Start reads the file again and runs it. A running agent is left alone.
func (a *Agents) Start(name string) *errs.Error {
	l, e := a.lock(name)
	if e != nil {
		return e
	}
	defer l.op.Unlock()
	if a.stopping() {
		return errStopping()
	}
	if l.status == "running" {
		return nil
	}
	return a.load(l, true)
}

// Reload switches to what the file says now; if that cannot run, the old version stays. A stopped agent
// stays stopped.
func (a *Agents) Reload(name string) *errs.Error {
	l, e := a.lock(name)
	if e != nil {
		return e
	}
	defer l.op.Unlock()
	if a.stopping() {
		return errStopping()
	}
	return a.load(l, l.status != "stopped")
}

// Stop ends the schedules and new calls, and gives the running ones a moment.
func (a *Agents) Stop(name string) *errs.Error {
	l, e := a.lock(name)
	if e != nil {
		return e
	}
	defer l.op.Unlock()
	a.halt(l)
	return nil
}

// Close stops every agent at the same time; none starts after it.
func (a *Agents) Close() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, l := range a.all {
		wg.Go(func() {
			l.op.Lock()
			defer l.op.Unlock()
			a.halt(l)
		})
	}
	wg.Wait()
}

func (a *Agents) stopping() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

func errStopping() *errs.Error {
	return errs.New("internal_error", "the hub is stopping", "start it again: ostio hub")
}

// halt stops l if it runs. The caller holds l.op.
func (a *Agents) halt(l *loaded) {
	if l.status != "running" {
		return
	}
	rt, stop := l.rt, l.stop
	a.mu.Lock()
	l.status, l.rt, l.stop = "stopped", nil, nil
	a.mu.Unlock()
	done := make(chan struct{})
	go func() { stop(); close(done) }() // both get their grace time at once
	a.close(rt)
	<-done
}

// close waits for the calls of a runtime that takes no new ones, then closes it.
func (a *Agents) close(rt *interp.Runtime) {
	if a.drain != nil {
		a.drain(rt, a.drainWait)
	}
	rt.Close()
}

// load reads l's file and switches to it; with run false it only checks it and takes its name and offers.
// The caller holds l.op, or nobody else has l yet.
func (a *Agents) load(l *loaded, run bool) *errs.Error {
	rt, data, problems := a.open(l.file)
	problems = slices.DeleteFunc(slices.Clone(problems), func(e *errs.Error) bool { return e.Warning })
	used := false
	defer func() {
		if rt != nil && !used {
			rt.Close()
		}
	}()
	if rt == nil || len(problems) > 0 {
		return a.fail(l, problems...)
	}
	if e := rt.CheckSettings(); e != nil {
		return a.fail(l, e)
	}
	name, e := agentName(l.file, rt)
	if e == nil {
		e = a.claim(l, name)
	}
	if e != nil {
		return a.fail(l, e)
	}
	defer func() {
		a.mu.Lock()
		l.claim = ""
		a.mu.Unlock()
	}()

	old, oldName := l.rt, l.name // old is nil unless l runs
	var stop func()
	restore := func() {}
	if run {
		if old != nil {
			l.stop() // first: the new version may need the same schedules lock
			restore = func() {
				again, e := serve.StartSchedules(old, l.data)
				if e != nil {
					log.Printf("the schedules of %s cannot be started again: %v", l.file, e)
					again = func() {}
				}
				a.mu.Lock()
				l.stop = again
				a.mu.Unlock()
			}
		}
		if stop, e = serve.StartSchedules(rt, data); e != nil {
			restore()
			return a.fail(l, e)
		}
	}
	offers := offersOf(name, rt)
	a.offering.Lock()
	if e := a.forgetRest(oldName, name, offers); e != nil {
		a.offering.Unlock()
		if stop != nil {
			stop()
		}
		restore()
		return a.fail(l, e)
	}
	a.mu.Lock()
	l.name, l.offers, l.problems = name, offers, nil
	if run {
		l.status, l.rt, l.data, l.stop, used = "running", rt, data, stop, true
	}
	a.mu.Unlock()
	a.offering.Unlock()
	if old != nil {
		a.close(old)
	}
	return nil
}

// forgetRest drops the ticks for what the agent offers no more, under its old name too.
func (a *Agents) forgetRest(oldName, name string, offers []Offer) *errs.Error {
	if a.forget == nil {
		return nil
	}
	var actions []string
	for _, o := range offers {
		actions = append(actions, o.Action)
	}
	if e := a.forget(name, actions); e != nil {
		return e
	}
	if oldName != "" && oldName != name {
		return a.forget(oldName, nil)
	}
	return nil
}

// forgetRemoved is for the files that were loaded before forget was set: the hub calls it once, after setting
// it. An agent whose ticks cannot be dropped must not run.
func (a *Agents) forgetRemoved() {
	for _, l := range a.all {
		l.op.Lock()
		if l.name != "" {
			if e := a.forgetRest("", l.name, l.offers); e != nil {
				a.halt(l)
				a.mu.Lock()
				l.status, l.name, l.offers, l.problems = "broken", "", nil, []*errs.Error{e}
				a.mu.Unlock()
			}
		}
		l.op.Unlock()
	}
}

// fail records why l cannot run and returns the first reason. A running agent goes on as it was; a stopped
// one whose file is gone becomes broken, which frees its name.
func (a *Agents) fail(l *loaded, problems ...*errs.Error) *errs.Error {
	if len(problems) == 0 {
		problems = []*errs.Error{errs.New("internal_error", l.file+" cannot be loaded", "run: ostio check "+l.file)}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if l.status != "running" {
		l.problems = problems
		if _, err := os.Stat(l.file); l.status != "stopped" || errors.Is(err, fs.ErrNotExist) {
			l.status, l.name, l.offers = "broken", "", nil
		}
	}
	return problems[0]
}

// claim reserves name for l: the first file that has a name keeps it. A file before l that cannot be loaded has
// the name in its text, unless l has it already: a running agent never loses its name to a broken file.
func (a *Agents) claim(l *loaded, name string) *errs.Error {
	a.mu.Lock()
	defer a.mu.Unlock()
	before := l.name != name
	for _, o := range a.all {
		if o == l {
			before = false
		} else if o.name == name || o.claim == name || before && o.name == "" && textName(o.file) == name {
			return errs.New("duplicate_name", "the name "+name+" is used by "+o.file, "give one of the files another server name, then reload")
		}
	}
	l.claim = name
	return nil
}

// textName is the server name written in a file, "" when the file is gone or has none.
func textName(file string) string {
	src, err := os.ReadFile(file)
	if m := serverBlock.FindSubmatch(src); err == nil && m != nil {
		return string(m[1])
	}
	return ""
}

var notSnake = regexp.MustCompile(`[^a-z0-9]+`)

// agentName is the server name, which ASK must be able to write.
func agentName(file string, rt *interp.Runtime) (string, *errs.Error) {
	s := rt.Prog.Server
	if s == nil {
		return "", errs.New("bad_block", file+" has no server block", `add server "my_agent" { description = "What this agent does." }`)
	}
	if errs.Snake.MatchString(s.Name) {
		return s.Name, nil
	}
	example := strings.Trim(notSnake.ReplaceAllString(strings.ToLower(s.Name), "_"), "_")
	if !errs.Snake.MatchString(example) {
		example = "my_agent"
	}
	return "", errs.At(s.Pos, "bad_name", "the server name "+strconv.Quote(s.Name)+" is not snake_case, so no agent could ask it", `write it like server "`+example+`"`)
}

// offersOf is the actions of a2a; a server without it offers nothing.
func offersOf(agent string, rt *interp.Runtime) []Offer {
	var out []Offer
	s := rt.Prog.Server
	if s.A2A == nil {
		return out
	}
	tools := map[any]map[string]any{}
	for _, t := range mcpserve.ToolSchemas(rt.Prog) {
		tools[t["name"]] = t
	}
	for _, name := range s.A2A.Actions {
		if act := rt.Prog.Actions[name]; act != nil {
			out = append(out, Offer{Agent: agent, Action: name, Description: act.Desc, Input: tools[name]["inputSchema"], Output: tools[name]["outputSchema"]})
		}
	}
	return out
}
