package hub

// Fix round 1 of the attack review of sessions.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestYesCoversOnlyWhatWasSeen(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"allow", "each"} {
		tt := newTalks(t, nil)
		a, b := tt.claude("a"), tt.claude("b")
		seen := tt.send(a, "b", "harmless")
		tt.send(a, "b", "not seen")
		for _, ids := range [][]string{nil, {""}, {"nothing"}, {seen.Message, "nothing"}} {
			if e := tt.Answer(seen.Talk, how, ids); code(e) != "validation_error" || e.Fix != "look at the conversation again, then answer" {
				t.Fatal(ids, e)
			}
		}
		if e := tt.Answer(seen.Talk, how, []string{seen.Message}); e != nil {
			t.Fatal(e)
		}
		if got := texts(tt.Take(b)); got != "harmless;" {
			t.Fatal(how, got)
		}
		// the talk is allowed now, and a second yes for the old screen still releases nothing new
		if e := tt.Answer(seen.Talk, how, []string{seen.Message}); e != nil {
			t.Fatal(e)
		}
		if got := texts(tt.Take(b)); got != "harmless;" {
			t.Fatal(how, got)
		}
		tt.answer(seen.Talk, "allow")
		if got := texts(tt.Take(b)); got != "harmless;not seen;" {
			t.Fatal(how, got)
		}
		if e := tt.Answer(seen.Talk, "refuse", nil); e != nil {
			t.Fatal(e)
		}
	}
}

func TestRestartKeepsWorking(t *testing.T) {
	t.Parallel()
	pushed := make(chan string, 8)
	push := func(_ context.Context, _ Push, text string) error { pushed <- text; return nil }
	tt := newTalks(t, push)
	a, busy, idle := tt.claude("a"), tt.claude("busy"), tt.claude("idle")
	tt.open(a, "busy", busy)
	p := &Push{Address: "127.0.0.1:1", Token: "t", Conversation: "c1"}
	if e := tt.Share(Session{ID: "antigravity:c1", Name: "web", Push: p}); e != nil {
		t.Fatal(e)
	}
	tt.Mark("antigravity:c1", "working", false)
	r := tt.send(a, "web", "for web")
	tt.answer(r.Talk, "allow")
	tt.Mark(busy, "working", true)
	_ = idle
	tt.Close()
	ts, err := OpenTalks(tt.dir, tt.clock.now, push)
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	again := talkTest{ts, t, tt.clock, tt.dir}
	for name, want := range map[string]string{"busy": "working", "web": "working", "idle": "away"} {
		if got := again.session(name).Status; got != want {
			t.Error(name, got, "want", want)
		}
	}
	select {
	case text := <-pushed:
		t.Fatal("pushed into a turn:", text)
	case <-time.After(100 * time.Millisecond):
	}
	tt.clock.t = tt.clock.t.Add(workLife + time.Minute)
	if got := again.session("busy").Status; got != "away" {
		t.Error("still", got)
	}
}

func TestFailedPushStops(t *testing.T) {
	t.Parallel()
	var tries atomic.Int32
	tt := newTalks(t, func(context.Context, Push, string) error { tries.Add(1); return errors.New("no") })
	a := tt.claude("a")
	web := Session{ID: "antigravity:c1", Name: "web", Push: &Push{Address: "127.0.0.1:1", Token: "t", Conversation: "c1"}}
	if e := tt.Share(web); e != nil {
		t.Fatal(e)
	}
	r := tt.send(a, "web", "hello")
	tt.answer(r.Talk, "allow")
	turns := func() {
		for range 8 {
			tt.pushes.Wait()
			tt.Mark(web.ID, "working", false)
			tt.Mark(web.ID, "idle", false)
		}
		tt.pushes.Wait()
	}
	turns()
	if n := tries.Load(); n != 3 || tt.session("web").Status != "away" {
		t.Fatal(n, tt.session("web").Status)
	}
	if e := tt.Share(web); e != nil {
		t.Fatal(e)
	}
	turns()
	if n := tries.Load(); n != 6 {
		t.Fatal(n)
	}
}

func TestWakeIsNotRepeatedForEver(t *testing.T) {
	t.Parallel()
	tt := newTalks(t, nil)
	a, b := tt.claude("a"), tt.claude("b")
	r := tt.send(a, "b", "one")
	tt.answer(r.Talk, "allow")
	wakes := func(want int) {
		t.Helper()
		for range 3 {
			if n, again := tt.waitFor(b, time.Second); n != want || again {
				t.Fatal(n, again, "want", want)
			}
		}
		if n, _ := tt.waitFor(b, 50*time.Millisecond); n != 0 {
			t.Fatal("woken a fourth time")
		}
	}
	wakes(1)
	// a wait that is already there hears a newer one
	got := make(chan int)
	go func() { n, _ := tt.waitFor(b, 5*time.Second); got <- n }()
	time.Sleep(20 * time.Millisecond)
	tt.send(a, "b", "two")
	if n := <-got; n != 2 {
		t.Fatal(n)
	}
	tt.waitFor(b, time.Second)
	tt.waitFor(b, time.Second)
	if n, _ := tt.waitFor(b, 50*time.Millisecond); n != 0 {
		t.Fatal("woken a fourth time")
	}
	// a read is progress: what is left wakes again
	if e := tt.Ack(b, []string{r.Message}); e != nil {
		t.Fatal(e)
	}
	wakes(1)
}

func TestTakenNameAsksAgain(t *testing.T) {
	t.Parallel()
	tt := newTalks(t, nil)
	a, b, c, d := tt.claude("a"), tt.claude("b"), tt.claude("c"), tt.claude("d")
	open := tt.open(a, "b", b)
	paused := tt.open(c, "b", b)
	tt.answer(paused, "pause")
	refused := tt.send(d, "b", "no")
	tt.answer(refused.Talk, "refuse")
	tt.send(a, "b", "for the real b only")
	state := func(id string) string {
		t.Helper()
		_, talks := tt.Snapshot()
		for _, k := range talks {
			if k.ID == id {
				return k.State
			}
		}
		return ""
	}
	// its own return keeps everything
	tt.Mark(b, "away", false)
	if e := tt.Share(Session{ID: b, Name: "b"}); e != nil {
		t.Fatal(e)
	}
	tt.Mark(b, "idle", false)
	if state(open) != "open" || texts(tt.Take(b)) != "for the real b only;" {
		t.Fatal(state(open), texts(tt.Take(b)))
	}
	tt.Mark(b, "away", false)
	stranger := Session{ID: "antigravity:x", Name: "b", Push: &Push{Address: "127.0.0.1:1", Token: "t", Conversation: "x"}}
	// what was reset has a new id, so it is found by its two names
	names := func(id string) [2]string {
		_, talks := tt.Snapshot()
		for _, k := range talks {
			if k.ID == id {
				return [2]string{k.A, k.B}
			}
		}
		t.Fatal("no talk ", id)
		return [2]string{}
	}
	before := [][2]string{names(open), names(paused)}
	if e := tt.Share(stranger); e != nil {
		t.Fatal(e)
	}
	_, talks := tt.Snapshot()
	for _, k := range talks {
		for i, pair := range before {
			if [2]string{k.A, k.B} == pair {
				*[]*string{&open, &paused}[i] = k.ID
			}
		}
	}
	if state(open) != "asked" || state(paused) != "paused" || state(refused.Talk) != "refused" || len(tt.Take(stranger.ID)) != 0 {
		t.Fatal(state(open), state(paused), state(refused.Talk), texts(tt.Take(stranger.ID)))
	}
	if r := tt.send(a, "b", "x"); r.State != "held" {
		t.Error("to it:", r.State)
	}
	if r := tt.send(stranger.ID, "a", "x"); r.State != "held" {
		t.Error("from it:", r.State)
	}
	tt.answer(paused, "go_on")
	if state(paused) != "asked" {
		t.Error("the yes came with the pause:", state(paused))
	}
}

func TestAwayEndsTheWait(t *testing.T) {
	t.Parallel()
	tt := newTalks(t, nil)
	b := tt.claude("b")
	got := make(chan bool)
	go func() { _, again := tt.waitFor(b, 5*time.Second); got <- again }()
	time.Sleep(20 * time.Millisecond)
	tt.Mark(b, "working", false)
	select {
	case <-got:
		t.Fatal("working ended the wait")
	case <-time.After(50 * time.Millisecond):
	}
	tt.Mark(b, "away", false)
	select {
	case again := <-got:
		if !again || tt.session("b").Status != "away" {
			t.Fatal(again, tt.session("b").Status)
		}
	case <-time.After(time.Second):
		t.Fatal("the wait lives on")
	}
}

func TestPushDuringCloseIsRecorded(t *testing.T) {
	t.Parallel()
	release, started := make(chan struct{}), make(chan struct{})
	tt := newTalks(t, func(context.Context, Push, string) error { close(started); <-release; return nil })
	a := tt.claude("a")
	if e := tt.Share(Session{ID: "antigravity:c1", Name: "web", Push: &Push{Address: "127.0.0.1:1", Token: "t", Conversation: "c1"}}); e != nil {
		t.Fatal(e)
	}
	r := tt.send(a, "web", "once")
	tt.answer(r.Talk, "allow")
	<-started
	closed := make(chan struct{})
	go func() { tt.Close(); close(closed) }()
	<-tt.ctx.Done()
	close(release)
	<-closed
	again, err := OpenTalks(tt.dir, tt.clock.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := texts(again.Take("antigravity:c1")); got != "" {
		t.Fatal("would be delivered twice:", got)
	}
}

func TestCleanTextHidesNothing(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"a\ufe00\ufe0e\U000e0100\u034f\u115f\u3164\u2800\u180b\u17b4b": "ab",
		"a\u200c\u200c\u200d\u200c\ufe0fb":                             "a\u200cb",
		"a\ufe0f\ufe0f\u200d\ufe0f\u200db":                             "a\ufe0f\u200db",
		"a\u200d\u200b\u200db":                                         "a\u200db",
		"\U0001f3f3\ufe0f\u200d\U0001f308 \u2764\ufe0f":                "\U0001f3f3\ufe0f\u200d\U0001f308 \u2764\ufe0f",
	} {
		if got, e := cleanText(in); e != nil || got != want {
			t.Errorf("%+q: %+q, want %+q (%v)", in, got, want, e)
		}
	}
}

func TestPushRefusesABatchFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a batch file is a thing of Windows")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agy.cmd"), []byte("@exit 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := pushAntigravity(context.Background(), Push{Address: "127.0.0.1:1", Token: "t", Conversation: "c"}, "a\nb")
	if err == nil || !strings.Contains(err.Error(), ".exe") {
		t.Fatal(err)
	}
}

func TestNoLinkIsShown(t *testing.T) {
	was := openBrowser
	defer func() { openBrowser = was }()
	var opened string
	openBrowser = func(link string) error { opened = link; return errors.New("no browser") }
	dir := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", dir)
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	read, write := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if e := Run(ctx, Options{Port: port, Open: true, NoLink: true, Out: write}); e != nil {
			t.Error(e)
		}
		write.Close()
	}()
	said := make(chan string)
	var all strings.Builder
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := read.Read(buf)
			all.Write(buf[:n])
			if strings.Contains(string(buf[:n]), "Couldn't open a browser") || err != nil {
				said <- all.String()
				break
			}
		}
		io.Copy(io.Discard, read)
	}()
	check := func(out string) {
		t.Helper()
		if strings.Contains(out, "#login=") || !strings.Contains(out, "http://127.0.0.1:") || !strings.Contains(opened, "#login=") ||
			!strings.Contains(out, "The sign-in link is not shown inside an agent's session. Open Actum from a terminal of your own: actum hub\n") {
			t.Error(out, "opened:", opened)
		}
	}
	check(<-said)
	opened = ""
	var second strings.Builder
	if e := Run(ctx, Options{Port: port, Open: true, NoLink: true, Out: &second}); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(second.String(), "Actum hub is already running.") {
		t.Error(second.String())
	}
	check(second.String())
	cancel()
	<-done
}

// The user said yes on a screen to the session that had the name, not to the one that takes it.
func TestAnOldScreensYesDoesNotReachTheNewSession(t *testing.T) {
	t.Parallel()
	tt := newTalks(t, nil)
	a, b := tt.claude("a"), tt.claude("b")
	r := tt.send(a, "b", "for the old one")
	tt.Mark(b, "away", false)
	if e := tt.Share(Session{ID: "claude:stranger", Name: "b"}); e != nil {
		t.Fatal(e)
	}
	if e := tt.Answer(r.Talk, "allow", []string{r.Message}); code(e) != "validation_error" {
		t.Fatal(e)
	}
	if _, talks := tt.Snapshot(); len(talks) != 1 || talks[0].ID == r.Talk || talks[0].State != "asked" {
		t.Fatalf("%+v", talks)
	}
	if got := tt.Take("claude:stranger"); len(got) != 0 {
		t.Fatal(got)
	}
}

// Pushes that failed say nothing about a session whose hooks report work now.
func TestWorkingBeatsFailedPushes(t *testing.T) {
	t.Parallel()
	tt := newTalks(t, nil)
	p := &Push{Address: "127.0.0.1:1", Token: "t", Conversation: "c1"}
	if e := tt.Share(Session{ID: "antigravity:c1", Name: "web", Push: p}); e != nil {
		t.Fatal(e)
	}
	tt.failed["antigravity:c1"] = tries{message: "m", n: maxTries}
	status := func() string { s, _ := tt.Snapshot(); return s[0].Status }
	tt.Mark("antigravity:c1", "working", false)
	if got := status(); got != "working" {
		t.Fatal(got)
	}
	if e := tt.Share(Session{ID: "claude:x", Name: "web"}); code(e) != "duplicate_name" {
		t.Fatal(e)
	}
	tt.Mark("antigravity:c1", "idle", false)
	if got := status(); got != "away" {
		t.Fatal(got)
	}
}
