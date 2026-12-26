package hub

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/peers"
)

func openActivity(t *testing.T, dir string) *Activity {
	t.Helper()
	l, err := OpenActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestActivityAddAndReopen(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "hub")
	l := openActivity(t, dir)
	if got := l.Last(5); len(got) != 0 {
		t.Fatal(got)
	}
	l.Add(Event{At: time.Unix(1, 0).UTC(), Conn: "dana", Agent: "a", Action: "b", State: "COMPLETED", Text: strings.Repeat("ש", 600), Took: time.Second})
	for i := range 250 {
		l.Add(Event{Conn: strconv.Itoa(i), Text: strings.Repeat("x", 500)})
	}
	path := filepath.Join(dir, "activity.jsonl")
	data, _ := os.ReadFile(path)
	first, _, _ := strings.Cut(string(data), "\n")
	for _, want := range []string{`"at":`, `"conn":"dana"`, `"state":"COMPLETED"`, `"took_ns":1000000000`, `"text":"` + strings.Repeat("ש", 500) + `"`} {
		if !strings.Contains(first, want) {
			t.Fatalf("no %s in %s", want, first)
		}
	}
	// a damaged line, then one cut off by a crash
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("not json\n{\"conn\":\"cut")
	f.Close()
	l = openActivity(t, dir)
	got := l.Last(1000)
	if len(got) < 198 || len(got) > 200 || got[0].Conn != "249" || got[1].Conn != "248" {
		t.Fatalf("%d, %+v", len(got), got[:2])
	}
	l.Add(Event{Conn: "after"})
	if got := openActivity(t, dir).Last(2); len(got) != 2 || got[0].Conn != "after" || got[1].Conn != "249" {
		t.Fatalf("%+v", got)
	}
}

func TestActivityKeepsNewestHalf(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := openActivity(t, dir)
	l.max = 2000
	for i := range 100 {
		l.Add(Event{Conn: strconv.Itoa(i)})
		data, err := os.ReadFile(filepath.Join(dir, "activity.jsonl"))
		if err != nil || len(data) > 2000 || data[0] != '{' || data[len(data)-1] != '\n' {
			t.Fatalf("after %d: %d bytes, %v", i, len(data), err)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "activity.jsonl"))
	if !strings.Contains(string(data), `"conn":"99"`) || strings.Contains(string(data), `"conn":"0"`) {
		t.Fatalf("%s", data)
	}
}

func TestActivityFailedWriteKeepsGoing(t *testing.T) {
	t.Parallel()
	l := openActivity(t, t.TempDir())
	l.path = filepath.Join(l.path, "no", "such")
	l.Add(Event{Conn: "dana"})
	if got := l.Last(1); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestActivityNotes(t *testing.T) {
	t.Parallel()
	a, b := newSide(t, "Alice", "api_work", "bob"), newSide(t, "Bob", "web_page", "alice")
	kinds := func(s *side) string {
		var out []string
		for _, e := range s.hub.activity.Last(100) {
			out = append([]string{e.Kind + " " + e.Conn}, out...)
		}
		return strings.Join(out, ", ")
	}
	link := func() string { return a.front.URL + "/connect#" + invited(t, a.hub.book, "bob") }
	first := link()
	if e := b.hub.Connect(first, "alice", false); e != nil {
		t.Fatal(e)
	}
	a.control("POST", "/api/requests/"+a.request().ID+"/refuse")
	b.hub.askAll(context.Background())
	if e := b.hub.forgetPending("alice"); e != nil {
		t.Fatal(e)
	}
	join(t, a, b)
	key := reachKey(t, b, "alice")
	b.move()
	a.move()
	moved, _ := again(t, a)
	if e := b.hub.Connect(moved, "alice", false); e != nil {
		t.Fatal(e)
	}
	a.control("DELETE", "/api/connections/bob")
	if got, want := kinds(a), "asked bob, refused bob, asked bob, confirmed bob, removed bob"; !strings.HasPrefix(got, want) {
		t.Errorf("%s, want %s", got, want)
	}
	if got := kinds(b); !strings.Contains(got, "moved alice") {
		t.Error(got)
	}

	c := newDoorRig(t)
	for range 50 {
		c.do("GET", "/offers", token(), "")
	}
	c.do("GET", "/offers", "", "") // no key at all is no attempt
	got := c.hub.activity.Last(100)
	if len(got) != 1 || got[0].Kind != "bad_key" || got[0].Conn != "" {
		t.Errorf("%+v", got)
	}
	c.clock.add(time.Minute + time.Second)
	c.do("GET", "/offers", token(), "")
	if got := c.hub.activity.Last(100); len(got) != 2 {
		t.Errorf("%+v", got)
	}

	text, err := os.ReadFile(filepath.Join(a.dir, "activity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := strings.Cut(first, "#")
	for _, s := range []string{key, hash(key), secret} {
		if strings.Contains(string(text), s) {
			t.Error("a key or a code is in the activity")
		}
	}
}

func reachKey(t *testing.T, s *side, name string) string {
	t.Helper()
	r, e := peers.Find(s.dir, name)
	if e != nil {
		t.Fatal(e)
	}
	return r.Key
}
