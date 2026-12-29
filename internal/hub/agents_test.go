package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

// notes is an agent named name that offers the actions; each is "hi" or a slow one.
func notes(name string, actions ...string) string {
	src := `server "` + name + `" {
  description = "Notes"
  a2a { actions = [` + strings.Join(actions, ", ") + `], version = "1.0.0" }
}
`
	for _, a := range actions {
		body := `"` + a + `"`
		if a == "slow" {
			body = `GET("https://api.test/x").then("v")`
		}
		src += `action "` + a + `" {
  description = "Does ` + a + `."
  input { q: str = "x" "Q" }
  output = str
  do { ` + body + ` }
}
`
	}
	return src
}

type agentRig struct {
	t    *testing.T
	dir  string
	h    *taskHost
	data string
}

func newAgentRig(t *testing.T) *agentRig {
	dir := t.TempDir()
	return &agentRig{t: t, dir: dir, data: filepath.Join(dir, ".ostio"), h: &taskHost{in: make(chan struct{}, 100), release: make(chan struct{})}}
}

func (g *agentRig) write(name, src string) string {
	g.t.Helper()
	path := filepath.Join(g.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		g.t.Fatal(err)
	}
	return path
}

func (g *agentRig) open(file string) (*interp.Runtime, string, []*errs.Error) {
	p, list := program.Load(file)
	if len(list) == 0 {
		for _, e := range check.Check(p) {
			if !e.Warning {
				list = append(list, e)
			}
		}
	}
	if len(list) > 0 {
		return nil, "", list
	}
	rt := interp.New(p, g.h)
	rt.Log = &logBuf{}
	return rt, g.data, nil
}

func (g *agentRig) agents(files ...string) *Agents {
	a := NewAgents(files, g.open)
	g.t.Cleanup(func() {
		for _, x := range a.List() {
			if x.Status == "running" {
				a.Stop(x.Name)
			}
		}
	})
	return a
}

// shown is "name:status" of every agent.
func shown(a *Agents) string {
	var out []string
	for _, x := range a.List() {
		out = append(out, x.Name+":"+x.Status)
	}
	return strings.Join(out, " ")
}

func (g *agentRig) is(a *Agents, want string) {
	g.t.Helper()
	if got := shown(a); got != want {
		g.t.Fatalf("got %q, want %q: %v", got, want, a.List())
	}
}

func offers(a *Agents, agent, action string) bool {
	_, act, ok := a.Runtime(agent, action)
	return ok && act.Name == action
}

func TestAgentsGoodAndBroken(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	good := g.write("good.act", notes("notes", "hi")+"action \"private\" {\n description = \"P.\"\n output = str\n do { \"p\" }\n}\n")
	bad := g.write("bad.act", `server "bad" {`)
	a := g.agents(good, bad, good)
	g.is(a, "notes:running bad.act:broken")
	list := a.List()
	if len(list[1].Problems) == 0 || len(list[0].Actions) != 1 {
		t.Fatalf("%+v", list)
	}
	o := list[0].Actions[0]
	if o.Agent != "notes" || o.Action != "hi" || o.Description != "Does hi." || o.Input == nil || o.Output == nil {
		t.Fatalf("%+v", o)
	}
	if !offers(a, "notes", "hi") || offers(a, "notes", "private") || offers(a, "bad.act", "hi") {
		t.Fatal("offers")
	}
	for _, e := range []*errs.Error{a.Start("nobody"), a.Stop("nobody"), a.Reload("nobody")} {
		if e == nil || e.Code != "not_found" {
			t.Fatal(e)
		}
	}
	if e := a.Start("notes"); e != nil { // already running
		t.Fatal(e)
	}
	if e := a.Stop("bad.act"); e != nil {
		t.Fatal(e)
	}
	if e := a.Reload("bad.act"); e == nil {
		t.Fatal("reload of a broken file")
	}
	g.write("bad.act", notes("fixed", "hi"))
	if e := a.Reload("bad.act"); e != nil {
		t.Fatal(e)
	}
	g.is(a, "notes:running fixed:running")
}

func TestAgentsNames(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	one := g.write("one.act", notes("notes", "hi"))
	two := g.write("two.act", notes("notes", "hi"))
	a := g.agents(one, two,
		g.write("x/n.act", notes("My Notes", "hi")),
		g.write("y/n.act", `action "a" {
  description = "A."
  output = str
  do { "a" }
}
`),
		g.write("quiet.act", `server "quiet" { description = "Q" }`))
	g.is(a, "notes:running two.act:broken x/n.act:broken y/n.act:broken quiet:running")
	list := a.List()
	if p := list[1].Problems[0]; p.Code != "duplicate_name" || !strings.Contains(p.Message, "the name notes is used by "+one) {
		t.Fatal(p)
	}
	if p := list[2].Problems[0]; p.Code != "bad_name" || !strings.Contains(p.Fix, `server "my_notes"`) {
		t.Fatal(p)
	}
	if p := list[3].Problems[0]; !strings.Contains(p.Fix, `server "`) {
		t.Fatal(p)
	}
	if len(list[4].Actions) != 0 {
		t.Fatal(list[4])
	}

	// the first one is stopped and gone: its name is free
	if e := a.Stop("notes"); e != nil {
		t.Fatal(e)
	}
	if e := a.Reload("two.act"); e == nil || e.Code != "duplicate_name" {
		t.Fatal(e)
	}
	os.Remove(one)
	if e := a.Reload("notes"); e == nil || e.Code != "not_found" {
		t.Fatal(e)
	}
	if e := a.Reload("two.act"); e != nil {
		t.Fatal(e)
	}
	g.is(a, "one.act:broken notes:running x/n.act:broken y/n.act:broken quiet:running")

	// a rename drops the old ticks, and cannot take a used name
	forgot := map[string][]string{}
	a.forget = func(agent string, offered []string) *errs.Error { forgot[agent] = offered; return nil }
	g.write("two.act", notes("quiet", "hi"))
	if e := a.Reload("notes"); e == nil || e.Code != "duplicate_name" || !offers(a, "notes", "hi") || len(forgot) != 0 {
		t.Fatal(e, forgot)
	}
	g.write("two.act", notes("memo", "hi"))
	if e := a.Reload("notes"); e != nil {
		t.Fatal(e)
	}
	if old, ok := forgot["notes"]; !ok || len(old) != 0 || len(forgot["memo"]) != 1 || !offers(a, "memo", "hi") || offers(a, "notes", "hi") {
		t.Fatal(forgot)
	}
}

func TestAgentsReloadForgets(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	file := g.write("notes.act", notes("notes", "hi", "bye"))
	b, _, hubDir := newBook(t)
	connect(t, b, "dana", 0)
	all := []string{"notes/bye", "notes/hi"}
	if e := b.Update("dana", &all, nil, nil); e != nil {
		t.Fatal(e)
	}
	allowed := func() string {
		c, _ := b.Who("key-dana")
		return strings.Join(c.Allowed, " ")
	}
	a := g.agents(file)
	a.forget = b.Forget

	g.write("notes.act", notes("notes", "hi"))
	// a save that fails keeps the old version, or a removed action could come back ticked
	if err := os.Rename(filepath.Join(hubDir, "hub.json"), filepath.Join(hubDir, "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hubDir, "hub.json", "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	if e := a.Reload("notes"); e == nil || !offers(a, "notes", "bye") {
		t.Fatal(e)
	}
	os.RemoveAll(filepath.Join(hubDir, "hub.json"))

	if e := a.Reload("notes"); e != nil {
		t.Fatal(e)
	}
	if offers(a, "notes", "bye") || allowed() != "notes/hi" {
		t.Fatal(allowed())
	}
	g.write("notes.act", `server "notes" {`) // a broken file forgets nothing and the old version answers
	if e := a.Reload("notes"); e == nil || !offers(a, "notes", "hi") || allowed() != "notes/hi" {
		t.Fatal(e, allowed())
	}
	g.write("notes.act", notes("notes", "hi", "bye"))
	if e := a.Reload("notes"); e != nil {
		t.Fatal(e)
	}
	if !offers(a, "notes", "bye") || allowed() != "notes/hi" {
		t.Fatal(allowed())
	}

	// what was removed while the hub was off is forgotten when it starts
	g.write("notes.act", notes("notes", "bye"))
	a = g.agents(file)
	a.forget = b.Forget
	a.forgetRemoved()
	if allowed() != "" {
		t.Fatal(allowed())
	}
}

func TestAgentsStopStartReload(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	g.write("notes.act", notes("notes", "hi"))
	a := g.agents(filepath.Join(g.dir, "notes.act"))
	var drained []*interp.Runtime
	a.drain = func(rt *interp.Runtime, wait time.Duration) {
		if wait != 5*time.Second {
			t.Error(wait)
		}
		drained = append(drained, rt)
	}
	first, _, _ := a.Runtime("notes", "hi")
	if e := a.Stop("notes"); e != nil {
		t.Fatal(e)
	}
	if e := a.Stop("notes"); e != nil || len(drained) != 1 || drained[0] != first {
		t.Fatal(e, drained)
	}
	g.is(a, "notes:stopped")
	if offers(a, "notes", "hi") || len(a.List()[0].Actions) != 1 {
		t.Fatal("stopped")
	}
	g.write("notes.act", notes("notes", "hi", "bye"))
	if e := a.Reload("notes"); e != nil {
		t.Fatal(e)
	}
	g.is(a, "notes:stopped")
	if len(a.List()[0].Actions) != 2 {
		t.Fatal(a.List())
	}
	if e := a.Start("notes"); e != nil {
		t.Fatal(e)
	}
	second, _, _ := a.Runtime("notes", "bye")
	if e := a.Reload("notes"); e != nil {
		t.Fatal(e)
	}
	third, _, _ := a.Runtime("notes", "bye")
	if second == nil || third == second || len(drained) != 2 || drained[1] != second {
		t.Fatal(second, third, drained)
	}
}

func TestAgentsSchedules(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	tick := "schedule \"s\" { every = 1h, action = hi }\n"
	file := g.write("notes.act", notes("notes", "hi")+tick)
	a, b := g.agents(file), g.agents(file)
	g.is(a, "notes:running")
	g.is(b, "notes.act:broken")
	if p := b.List()[0].Problems[0]; p.Code != "already_running" {
		t.Fatal(p)
	}
	if e := a.Reload("notes"); e != nil { // it frees its own lock first
		t.Fatal(e)
	}
	if e := a.Stop("notes"); e != nil {
		t.Fatal(e)
	}
	if e := b.Reload("notes.act"); e != nil {
		t.Fatal(e)
	}
	if e := a.Start("notes"); e == nil || e.Code != "already_running" {
		t.Fatal(e)
	}
	g.is(a, "notes:stopped")

	// a failed switch leaves the old schedules running
	b.forget = func(string, []string) *errs.Error { return errs.New("internal_error", "no", "no") }
	if e := b.Reload("notes"); e == nil {
		t.Fatal("reload")
	}
	if e := a.Start("notes"); e == nil || e.Code != "already_running" {
		t.Fatal(e)
	}
}

// Stop lets a call that ends in time finish, and cancels a longer one.
func TestAgentsDrainCalls(t *testing.T) {
	t.Parallel()
	for _, ends := range []bool{true, false} {
		g := newAgentRig(t)
		a := g.agents(g.write("notes.act", notes("notes", "slow")))
		tasks, err := OpenTasks(t.TempDir(), time.Now)
		if err != nil {
			t.Fatal(err)
		}
		a.drain, a.drainWait = tasks.Drain, 100*time.Millisecond
		if ends {
			a.drainWait = 2 * time.Second
		}
		rt, _, _ := a.Runtime("notes", "slow")
		b := tasks.For(rt, "notes", "slow", "dana", yes, func(Event) {})
		task, bad := b.Send(req(), textMsg("hello"), true)
		if bad != nil {
			t.Fatal(bad)
		}
		<-g.h.in
		if ends {
			time.AfterFunc(50*time.Millisecond, func() { close(g.h.release) })
		}
		if e := a.Stop("notes"); e != nil {
			t.Fatal(e)
		}
		want := "TASK_STATE_FAILED"
		if ends {
			want = "TASK_STATE_COMPLETED"
		}
		if tasks.Running("") != 0 {
			t.Fatal("still running")
		}
		wait(t, func() bool { return get(t, b, task.ID).Status.State == want })
		tasks.Close(time.Second)
	}
}

// A file that cannot be loaded keeps the server name in its text from the files after it in the list.
func TestAgentsBrokenKeepsName(t *testing.T) {
	t.Parallel()
	g := newAgentRig(t)
	first := g.write("first.act", "server \"memo\" {\n  nonsense")
	second := g.write("second.act", notes("memo", "hi"))
	a := g.agents(first, second)
	g.is(a, "first.act:broken second.act:broken")
	if p := a.List()[1].Problems[0]; p.Code != "duplicate_name" || !strings.Contains(p.Message, "the name memo is used by "+first) {
		t.Fatal(p)
	}
	// gone: it claims nothing
	os.Remove(first)
	if e := a.Reload("second.act"); e != nil {
		t.Fatal(e)
	}
	g.is(a, "first.act:broken memo:running")
	// a running agent keeps its name, whatever an earlier broken file says, and can still be reloaded
	g.write("first.act", "server \"memo\" {\n  nonsense")
	a.Reload("first.act")
	if e := a.Reload("memo"); e != nil {
		t.Fatal(e)
	}

	// both broken: the first one, repaired, comes up
	a = g.agents(first, g.write("third.act", "server \"memo\" {\n  nonsense"))
	g.write("first.act", notes("memo", "hi"))
	if e := a.Reload("first.act"); e != nil {
		t.Fatal(e)
	}
	g.is(a, "memo:running third.act:broken")

	// a comment claims nothing
	a = g.agents(g.write("c.act", "// server \"memo\"\nnonsense"), second)
	g.is(a, "c.act:broken memo:running")
}
