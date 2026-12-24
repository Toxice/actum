package hub

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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
