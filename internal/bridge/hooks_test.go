package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
)

// The test program is also the fake agy: it writes down the text it was given.
func init() {
	if out := os.Getenv("OSTIO_FAKE_AGY"); out != "" && len(os.Args) > 1 && os.Args[1] == "agentapi" {
		if os.WriteFile(out, []byte(os.Args[len(os.Args)-1]), 0o600) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func fakeAgy(t *testing.T) (got string) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "agy"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(self)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), data, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	got = filepath.Join(dir, "got")
	t.Setenv("PATH", dir)
	t.Setenv("OSTIO_FAKE_AGY", got)
	return got
}

func freePort(t *testing.T) int {
	t.Helper()
	for range 200 {
		p := 20000 + 2*rand.IntN(4000)
		a, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		b, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p+1))
		a.Close()
		if err == nil {
			b.Close()
			return p
		}
	}
	t.Fatal("no free ports")
	return 0
}

func dialer(dir string) func() (*hub.Client, *errs.Error) {
	return func() (*hub.Client, *errs.Error) { return hub.Dial(dir) }
}

// startHub runs a hub in this process on the folder of OSTIO_HUB_DIR.
func startHub(t *testing.T) (c *hub.Client, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *errs.Error, 1)
	port := freePort(t)
	go func() { done <- hub.Run(ctx, hub.Options{Port: port}) }()
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(stop)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if c, e := hub.Dial(os.Getenv("OSTIO_HUB_DIR")); e == nil {
			if _, e = c.State(); e == nil {
				return c, stop
			}
		}
	}
	t.Fatal("the hub did not start")
	return nil, nil
}

func newDir(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("OSTIO_HUB_DIR", dir)
	return dir
}

type ran struct {
	exit        int
	out, errOut string
	took        time.Duration
}

func hook(dir, agent, event, input string) ran {
	var o, e bytes.Buffer
	start := time.Now()
	exit := Hook(context.Background(), agent, event, strings.NewReader(input), &o, &e, dialer(dir))
	return ran{exit, o.String(), e.String(), time.Since(start)}
}

func claudeIn(id, mode string) string {
	in := map[string]string{"session_id": id}
	if mode != "" {
		in["permission_mode"] = mode
	}
	b, _ := json.Marshal(in)
	return string(b)
}

const agyIn = `{"conversationId":"ab-1","hookEventName":"Stop"}`

// shareAll shares two Claude Code sessions, one and two.
func shareAll(t *testing.T, c *hub.Client) {
	t.Helper()
	for _, s := range []hub.Session{{ID: "claude:c-1", Name: "one", Agent: "Claude Code"}, {ID: "claude:c-2", Name: "two", Agent: "Claude Code"}} {
		if e := c.Share(s); e != nil {
			t.Fatal(e)
		}
		if e := c.Mark(s.ID, "idle", false); e != nil {
			t.Fatal(e)
		}
	}
}

// send sends and allows the conversation.
func send(t *testing.T, c *hub.Client, from, to, text string) hub.Receipt {
	t.Helper()
	got, e := c.SendMessage(from, to, text)
	if e == nil && got.State == "held" {
		e = c.Answer(got.Talk, "allow", []string{got.Message})
	}
	if e != nil {
		t.Fatal(e)
	}
	return got
}

func session(t *testing.T, c *hub.Client, id string) hub.Session {
	t.Helper()
	s, e := c.State()
	if e != nil {
		t.Fatal(e)
	}
	i := slices.IndexFunc(s.Sessions, func(x hub.Session) bool { return x.ID == id })
	if i < 0 {
		t.Fatal("no session ", id)
	}
	return s.Sessions[i]
}

func TestHookSilent(t *testing.T) {
	dir := newDir(t)
	check := func(label string, dir, agent, event, input string) {
		t.Helper()
		got := hook(dir, agent, event, input)
		want := ""
		if agent == "antigravity" {
			want = "{}\n"
		}
		if got.exit != 0 || got.out != want || got.errOut != "" || got.took > time.Second {
			t.Errorf("%s, %s %s: %+v", label, agent, event, got)
		}
		t.Logf("%s, %s %s: %v", label, agent, event, got.took)
	}
	all := func(label, dir string) {
		t.Helper()
		for _, e := range []string{"UserPromptSubmit", "Stop", "SessionEnd", "Unknown"} {
			check(label, dir, "claude", e, claudeIn("c-9", "default"))
		}
		for _, e := range []string{"PreInvocation", "Stop", "Unknown"} {
			check(label, dir, "antigravity", e, agyIn)
		}
		for _, in := range []string{"", "not json", "{}", `{"session_id":7}`} {
			check(label+" damaged "+in, dir, "claude", "Stop", in)
			check(label+" damaged "+in, dir, "antigravity", "Stop", in)
		}
		if got := hook(dir, "unknown-agent", "Stop", "{}"); got.exit != 0 || got.out+got.errOut != "" {
			t.Errorf("unknown agent: %+v", got)
		}
		if got := hook(dir, "codex", "Stop", "{}"); got.exit != 0 || got.out+got.errOut != "" {
			t.Errorf("codex empty input: %+v", got)
		}
	}
	all("no hub", dir)
	startHub(t)
	all("not shared", dir)
}

// A hub that holds its lock and never answers must not hold a turn up.
func TestHookWithAHungHub(t *testing.T) {
	dir := t.TempDir()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	lock, err := os.Create(filepath.Join(dir, "hub.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ok, err := disk.TryLock(lock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	defer disk.Unlock(lock)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(dir, "control.json"), []byte(`{"port":`+port+`,"key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for agent, event := range map[string]string{"claude": "UserPromptSubmit", "antigravity": "Stop"} {
		got := hook(dir, agent, event, `{"session_id":"c-1","conversationId":"ab-1"}`)
		if got.exit != 0 || got.took > time.Second {
			t.Errorf("%s: %+v", agent, got)
		}
		t.Logf("hung hub, %s: %v", agent, got.took)
	}
}

func TestClaudeStopWakes(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	for i, want := range []string{"You have 1 message in Ostio. Read it with: ostio read\n", "You have 2 messages in Ostio. Read them with: ostio read\n"} {
		send(t, c, "claude:c-2", "one", "the secret plan "+strconv.Itoa(i))
		got := hook(dir, "claude", "Stop", claudeIn("c-1", "default"))
		if got.exit != 2 || got.errOut != want || got.out != "" || strings.Contains(got.errOut, "plan") {
			t.Fatalf("%+v", got)
		}
	}
}

func TestClaudeBypass(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	send(t, c, "claude:c-2", "one", "first")
	mode := func(mode string) {
		t.Helper()
		if got := hook(dir, "claude", "UserPromptSubmit", claudeIn("c-1", mode)); got.exit != 0 || got.out+got.errOut != "" {
			t.Fatalf("%+v", got)
		}
	}
	next := func(want string) {
		t.Helper()
		got, e := c.SendMessage("claude:c-2", "one", "next")
		if e != nil || got.State != want {
			t.Fatal(got, e, "want", want)
		}
	}
	for _, m := range []string{"bypassPermissions", ""} {
		mode(m)
		if s := session(t, c, "claude:c-1"); !s.Asks || s.Status != "working" {
			t.Fatalf("%q: %+v", m, s)
		}
		next("waiting") // the user answers for their own sessions, also for one that asks nothing (ADR 0019)
		mode("default")
		next("waiting")
	}
	// the end of a session says nothing about its permissions: what waits for it must go on waiting
	before, _ := c.Take("claude:c-1")
	hook(dir, "claude", "SessionEnd", claudeIn("c-1", ""))
	after, _ := c.Take("claude:c-1")
	if s := session(t, c, "claude:c-1"); s.Status != "away" || s.Asks || len(after) != len(before) {
		t.Fatal(s, len(before), len(after))
	}
}

func TestClaudeModes(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	for mode, asks := range map[string]bool{"default": false, "plan": false, "acceptEdits": true, "auto": true, "dontAsk": true,
		"bypassPermissions": true, "somethingNew": true, "": true} {
		hook(dir, "claude", "UserPromptSubmit", claudeIn("c-1", mode))
		if s := session(t, c, "claude:c-1"); s.Asks != asks {
			t.Errorf("%q: every message waits: %v, want %v", mode, s.Asks, asks)
		}
	}
}

func shareAgy(t *testing.T, c *hub.Client) {
	t.Helper()
	p := &hub.Push{Address: "127.0.0.1:5555", Token: "tok", Conversation: "ab-1"}
	if e := c.Share(hub.Session{ID: "antigravity:ab-1", Name: "web", Agent: "Antigravity", Push: p}); e != nil {
		t.Fatal(e)
	}
}

func pushed(t *testing.T, path, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("agy got %q, want %q", data, want)
		}
	}
}

func TestAntigravityHooks(t *testing.T) {
	got := fakeAgy(t)
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	shareAgy(t, c)
	if r := hook(dir, "antigravity", "PreInvocation", agyIn); r.exit != 0 || r.out != "{}\n" || r.errOut != "" {
		t.Fatalf("%+v", r)
	}
	// the argument decides, not the hookEventName in the input, which says Stop
	if s := session(t, c, "antigravity:ab-1"); s.Status != "working" {
		t.Fatal(s)
	}
	send(t, c, "claude:c-1", "web", "which fields?")
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(got); err == nil {
		t.Fatal("delivered in the middle of a turn")
	}
	if r := hook(dir, "antigravity", "Stop", agyIn); r.exit != 0 || r.out != "{}\n" || r.errOut != "" {
		t.Fatalf("%+v", r)
	}
	pushed(t, got, "which fields?")
}

func TestHookAfterHubRestart(t *testing.T) {
	got := fakeAgy(t)
	dir := newDir(t)
	c, stop := startHub(t)
	shareAll(t, c)
	shareAgy(t, c)
	first := send(t, c, "claude:c-2", "web", "before")
	pushed(t, got, "before")

	read := send(t, c, "claude:c-2", "one", "hello")
	if e := c.Ack("claude:c-1", []string{read.Message}); e != nil {
		t.Fatal(e)
	}
	if e := c.Answer(read.Talk, "each", []string{read.Message}); e != nil {
		t.Fatal(e)
	}
	waited := make(chan ran, 1)
	go func() { waited <- hook(dir, "claude", "Stop", claudeIn("c-1", "default")) }()
	time.Sleep(200 * time.Millisecond)
	before, e := c.SendMessage("claude:c-2", "one", "from before") // held, so it is not handed out yet
	if e != nil || before.State != "held" {
		t.Fatal(before, e)
	}
	stop()
	c, _ = startHub(t)
	start := time.Now()
	if e := c.Answer(before.Talk, "allow", []string{before.Message}); e != nil {
		t.Fatal(e)
	}
	select {
	case r := <-waited:
		if r.exit != 2 || r.errOut != "You have 1 message in Ostio. Read it with: ostio read\n" {
			t.Fatalf("%+v", r)
		}
		t.Logf("woke %v after the new hub", time.Since(start))
	case <-time.After(6 * time.Second):
		t.Fatal("the waiting hook did not find the new hub")
	}
	if e := c.Write(first.Talk, "after the restart"); e != nil {
		t.Fatal(e)
	}
	pushed(t, got, "after the restart")
}

// The hook of an earlier turn must not change what a later one said, not even after a restart of the hub.
func TestOldHookLeavesANewTurnAlone(t *testing.T) {
	dir := newDir(t)
	c, stop := startHub(t)
	shareAll(t, c)
	send(t, c, "claude:c-2", "one", "read")
	list, _ := c.Take("claude:c-1")
	if e := c.Ack("claude:c-1", []string{list[0].ID}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan int, 1)
	go func() {
		var o bytes.Buffer
		waited <- Hook(ctx, "claude", "Stop", strings.NewReader(claudeIn("c-1", "default")), &o, &o, dialer(dir))
	}()
	time.Sleep(200 * time.Millisecond)
	hook(dir, "claude", "UserPromptSubmit", claudeIn("c-1", "bypassPermissions"))
	stop()
	c, _ = startHub(t)
	time.Sleep(retryEvery + time.Second)
	if s := session(t, c, "claude:c-1"); s.Status != "working" || !s.Asks {
		t.Errorf("%+v", s)
	}
	select {
	case exit := <-waited:
		t.Error("woken in the middle of a turn:", exit)
	default:
	}
	cancel()
	<-waited
}

// Esc ends a turn without a Stop.
func TestClaudeInterrupt(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	send(t, c, "claude:c-2", "one", "waits")
	hook(dir, "claude", "UserPromptSubmit", claudeIn("c-1", "default"))
	if got := hook(dir, "claude", "Interrupt", claudeIn("c-1", "default")); got.exit != 0 || got.out+got.errOut != "" {
		t.Fatalf("%+v", got)
	}
	if s := session(t, c, "claude:c-1"); s.Status != "idle" || s.Asks {
		t.Fatalf("%+v", s)
	}
	if list, _ := c.Take("claude:c-1"); len(list) != 1 {
		t.Fatal(list)
	}
}

// A turn that ends in an API error runs StopFailure instead of Stop, and its input says no permission mode.
func TestClaudeStopFailure(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	for mode, asks := range map[string]bool{"default": false, "bypassPermissions": true} {
		hook(dir, "claude", "UserPromptSubmit", claudeIn("c-1", mode))
		if got := hook(dir, "claude", "StopFailure", claudeIn("c-1", "")); got.exit != 0 || got.out+got.errOut != "" {
			t.Fatalf("%+v", got)
		}
		if s := session(t, c, "claude:c-1"); s.Status != "idle" || s.Asks != asks {
			t.Fatalf("%s: %+v", mode, s)
		}
	}
}

func TestPluginsAreValid(t *testing.T) {
	t.Parallel()
	const program = `C:\a "b" & c\ostio"`
	files := PluginFiles(program)
	known := map[string][]string{"claude": {"UserPromptSubmit", "PostToolBatch", "Stop", "SessionEnd", "Interrupt", "StopFailure"}, "antigravity": {"PreInvocation", "Stop"}}
	var names []string
	for name, data := range files {
		names = append(names, name)
		if strings.Contains(string(data), "{{") {
			t.Error(name, "has a placeholder left")
		}
		if strings.HasSuffix(name, ".json") && !json.Valid(data) {
			t.Error(name, "is not JSON:", string(data))
		}
		if strings.HasSuffix(name, "SKILL.md") {
			if n := len(strings.Fields(string(data))); n >= 250 {
				t.Error(name, "has", n, "words")
			}
		}
	}
	slices.Sort(names)
	want := []string{
		"antigravity/hooks.json", "antigravity/plugin.json", "antigravity/skills/orchestrate/SKILL.md", "antigravity/skills/share/SKILL.md",
		"claude/.claude-plugin/marketplace.json", "claude/ostio/.claude-plugin/plugin.json",
		"claude/ostio/hooks/hooks.json", "claude/ostio/skills/orchestrate/SKILL.md", "claude/ostio/skills/share/SKILL.md",
		"codex/hooks.json", "codex/skills/orchestrate/SKILL.md", "codex/skills/share/SKILL.md",
		"cursor/hooks.json", "cursor/skills/orchestrate/SKILL.md", "cursor/skills/share/SKILL.md",
		"gemini/hooks.json", "gemini/skills/orchestrate/SKILL.md", "gemini/skills/share/SKILL.md",
		"opencode/skills/orchestrate/SKILL.md", "opencode/skills/share/SKILL.md",
	}
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
	type command struct {
		Command string
		Args    []string
		Rewake  bool `json:"asyncRewake"`
		Timeout int
	}
	var claude struct {
		Hooks map[string][]struct{ Hooks []command }
	}
	if err := json.Unmarshal(files["claude/ostio/hooks/hooks.json"], &claude); err != nil || len(claude.Hooks) != 6 {
		t.Fatal(claude, err)
	}
	for event, list := range claude.Hooks {
		h := list[0].Hooks[0]
		if !slices.Contains(known["claude"], event) || h.Command != program || !slices.Equal(h.Args, []string{"session-hook", "claude", event}) ||
			h.Rewake != (event == "Stop") || event == "Stop" && h.Timeout != 86400 || (event == "Interrupt" || event == "StopFailure" || event == "PostToolBatch") && h.Timeout != 5 {
			t.Errorf("%s: %+v", event, h)
		}
	}
	var agy map[string]map[string][]command
	if err := json.Unmarshal(files["antigravity/hooks.json"], &agy); err != nil || len(agy["ostio"]) != 2 {
		t.Fatal(agy, err)
	}
	for event, list := range agy["ostio"] {
		if !slices.Contains(known["antigravity"], event) || list[0].Command != `"`+program+`" session-hook antigravity `+event {
			t.Errorf("%s: %+v", event, list)
		}
	}
}

func TestExtraAdapterHooks(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	cases := []struct {
		agent, display, id, workEvent, idleEvent, awayEvent, payload, wantOut string
	}{
		{"codex", "Codex CLI", "cx-1", "UserPromptSubmit", "Stop", "SessionEnd", `{"thread_id":"cx-1"}`, ""},
		{"gemini", "Gemini CLI", "gm-1", "BeforeAgent", "AfterAgent", "SessionEnd", `{"session_id":"gm-1"}`, "{}\n"},
		{"opencode", "OpenCode", "oc-1", "session.busy", "session.idle", "session.deleted", `{"session_id":"oc-1"}`, ""},
		{"cursor", "Cursor", "cu-1", "beforeSubmitPrompt", "stop", "", `{"conversation_id":"cu-1"}`, "{}\n"},
		{"acp", "ACP", "ac-1", "prompt", "idle", "end", `{"sessionId":"ac-1"}`, ""},
	}
	for _, tc := range cases {
		fullID := tc.agent + ":" + tc.id
		if e := c.Share(hub.Session{ID: fullID, Name: tc.agent + "_s", Agent: tc.display, Blind: true}); e != nil {
			t.Fatalf("%s share: %v", tc.agent, e)
		}
		if r := hook(dir, tc.agent, tc.workEvent, tc.payload); r.exit != 0 || r.out != tc.wantOut || r.errOut != "" {
			t.Fatalf("%s work: %+v", tc.agent, r)
		}
		if s := session(t, c, fullID); s.Status != "working" {
			t.Fatalf("%s work status: %+v", tc.agent, s)
		}
		if r := hook(dir, tc.agent, tc.idleEvent, tc.payload); r.exit != 0 || r.out != tc.wantOut || r.errOut != "" {
			t.Fatalf("%s idle: %+v", tc.agent, r)
		}
		if s := session(t, c, fullID); s.Status != "idle" {
			t.Fatalf("%s idle status: %+v", tc.agent, s)
		}
		if tc.awayEvent != "" {
			if r := hook(dir, tc.agent, tc.awayEvent, tc.payload); r.exit != 0 || r.out != tc.wantOut || r.errOut != "" {
				t.Fatalf("%s away: %+v", tc.agent, r)
			}
			if s := session(t, c, fullID); s.Status != "away" {
				t.Fatalf("%s away status: %+v", tc.agent, s)
			}
		}
	}
}

func TestClaudePostToolBatchMidTaskDelivery(t *testing.T) {
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	send(t, c, "claude:c-2", "one", "live update from two")

	got := hook(dir, "claude", "PostToolBatch", claudeIn("c-1", "default"))
	if got.exit != 0 || got.errOut != "" {
		t.Fatalf("unexpected exit/stderr: %+v", got)
	}
	var resp struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(got.out), &resp); err != nil {
		t.Fatalf("invalid JSON stdout %q: %v", got.out, err)
	}
	if resp.HookSpecificOutput.HookEventName != "PostToolBatch" {
		t.Fatalf("hookEventName = %q, want PostToolBatch", resp.HookSpecificOutput.HookEventName)
	}
	ctxText := resp.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctxText, "live update from two") || !strings.Contains(ctxText, "not your user") {
		t.Fatalf("missing framed message in additionalContext: %q", ctxText)
	}
	if left, _ := c.Take("claude:c-1"); len(left) != 0 {
		t.Fatalf("message should be acked after mid-task delivery: %+v", left)
	}
	// Second PostToolBatch with nothing waiting prints empty output.
	if empty := hook(dir, "claude", "PostToolBatch", claudeIn("c-1", "default")); empty.exit != 0 || empty.out != "" || empty.errOut != "" {
		t.Fatalf("expected empty on idle poll: %+v", empty)
	}
}

func TestAntigravityPreInvocationMidTaskDelivery(t *testing.T) {
	fakeAgy(t)
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	shareAgy(t, c)
	// Mark working first so idle push does not fire
	if e := c.Mark("antigravity:ab-1", "working", false); e != nil {
		t.Fatal(e)
	}
	send(t, c, "claude:c-1", "web", "mid-task for agy")

	in := `{"conversationId":"ab-1","rootConversationId":"ab-1","invocationNum":1,"hookEventName":"PreInvocation"}`
	got := hook(dir, "antigravity", "PreInvocation", in)
	if got.exit != 0 || got.errOut != "" {
		t.Fatalf("unexpected exit/stderr: %+v", got)
	}
	var resp struct {
		InjectSteps []struct {
			SystemMessage *struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
			UserMessage string `json:"userMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(got.out), &resp); err != nil {
		t.Fatalf("invalid JSON stdout %q: %v", got.out, err)
	}
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil || resp.InjectSteps[0].UserMessage != "" {
		t.Fatalf("expected single systemMessage injectStep (never userMessage): %s", got.out)
	}
	msg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(msg, "mid-task for agy") || !strings.Contains(msg, "not your user") {
		t.Fatalf("missing framed message in systemMessage: %q", msg)
	}
	if left, _ := c.Take("antigravity:ab-1"); len(left) != 0 {
		t.Fatalf("message should be acked after PreInvocation delivery: %+v", left)
	}
}

func TestMidTaskSkipsHeldAfterTurnSubagentAndHungHub(t *testing.T) {
	fakeAgy(t)
	dir := newDir(t)
	c, _ := startHub(t)
	shareAll(t, c)
	shareAgy(t, c)
	if e := c.Mark("antigravity:ab-1", "working", false); e != nil {
		t.Fatal(e)
	}

	// 1. Held (unapproved) message never comes out of step hooks.
	first := send(t, c, "claude:c-2", "one", "hello")
	if e := c.Ack("claude:c-1", []string{first.Message}); e != nil {
		t.Fatal(e)
	}
	if e := c.Answer(first.Talk, "each", []string{first.Message}); e != nil {
		t.Fatal(e)
	}
	held, e := c.SendMessage("claude:c-2", "one", "secret held msg")
	if e != nil || held.State != "held" {
		t.Fatalf("expected held: %+v %v", held, e)
	}
	if got := hook(dir, "claude", "PostToolBatch", claudeIn("c-1", "default")); got.exit != 0 || got.out != "" {
		t.Fatalf("held message leaked: %+v", got)
	}

	// 2. Allow conversation, switch to AfterTurnOnly -> mid-task hook gets nothing.
	if e := c.Answer(held.Talk, "allow", []string{held.Message}); e != nil {
		t.Fatal(e)
	}
	if e := c.SetAfterTurnOnly(held.Talk, true); e != nil {
		t.Fatal(e)
	}
	if got := hook(dir, "claude", "PostToolBatch", claudeIn("c-1", "default")); got.exit != 0 || got.out != "" {
		t.Fatalf("AfterTurnOnly message leaked to mid-task hook: %+v", got)
	}
	if e := c.SetAfterTurnOnly(held.Talk, false); e != nil {
		t.Fatal(e)
	}

	// 3. Subagent hook calls must not take main-session messages.
	subClaude := `{"session_id":"c-1","permission_mode":"default","agent_id":"sub-123","agent_type":"general-purpose"}`
	if got := hook(dir, "claude", "PostToolBatch", subClaude); got.exit != 0 || got.out != "" {
		t.Fatalf("claude subagent took main message: %+v", got)
	}
	if left, _ := c.Take("claude:c-1"); len(left) != 1 {
		t.Fatalf("claude main message should remain after subagent call: %+v", left)
	}

	send(t, c, "claude:c-2", "web", "agy main only")
	subAgy := `{"conversationId":"ab-1","rootConversationId":"different-root","invocationNum":1}`
	if got := hook(dir, "antigravity", "PreInvocation", subAgy); got.exit != 0 || got.out != "{}\n" {
		t.Fatalf("antigravity subagent took main message: %+v", got)
	}
	if left, _ := c.Take("antigravity:ab-1"); len(left) != 1 {
		t.Fatalf("antigravity main message should remain after subagent call: %+v", left)
	}

	// 4. Hung hub times out quickly and exits 0 with empty answer.
	hungDir := t.TempDir()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	lock, err := os.Create(filepath.Join(hungDir, "hub.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ok, err := disk.TryLock(lock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	defer disk.Unlock(lock)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(hungDir, "control.json"), []byte(`{"port":`+port+`,"key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := hook(hungDir, "claude", "PostToolBatch", claudeIn("c-1", "default")); got.exit != 0 || got.out != "" || got.took > time.Second {
		t.Fatalf("hung hub claude PostToolBatch: %+v", got)
	}
	if got := hook(hungDir, "antigravity", "PreInvocation", agyIn); got.exit != 0 || got.out != "{}\n" || got.took > time.Second {
		t.Fatalf("hung hub agy PreInvocation: %+v", got)
	}
}

func TestMidTaskPrintsBeforeAck(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	ackSawOutput := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/mark"):
			w.Write([]byte(`{"ok":true}`))
		case strings.HasSuffix(r.URL.Path, "/claim"):
			resp := hub.ClaimResult{
				Session:  "one",
				Messages: []hub.Message{{ID: "m1", From: "two", Text: "print first", At: time.Now(), State: "waiting"}},
				Agents:   map[string]string{"two": "Claude Code"},
			}
			json.NewEncoder(w).Encode(resp)
		case strings.HasSuffix(r.URL.Path, "/ack"):
			if strings.Contains(out.String(), "print first") {
				ackSawOutput = true
			}
			w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	lock, err := os.Create(filepath.Join(dir, "hub.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ok, err := disk.TryLock(lock); !ok || err != nil {
		t.Fatal(ok, err)
	}
	defer disk.Unlock(lock)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(dir, "control.json"), []byte(`{"port":`+port+`,"key":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	exit := Hook(context.Background(), "claude", "PostToolBatch", strings.NewReader(claudeIn("c-1", "default")), &out, &errOut, dialer(dir))
	if exit != 0 || !ackSawOutput {
		t.Fatalf("exit=%d ackSawOutput=%v out=%q err=%q", exit, ackSawOutput, out.String(), errOut.String())
	}
}
