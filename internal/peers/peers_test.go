package peers

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
)

func TestReach(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hub")
	if l, err := List(dir); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	dana := Reach{Name: "dana", URL: "https://dana.example", Key: "k1", HubKey: "h1", SessionKey: "s1"}
	for _, r := range []Reach{{Name: "yoav", URL: "http://127.0.0.1:7718", Key: "k2"}, {Name: "dana", URL: "https://old.example", Key: "k0"}, dana} {
		if err := Put(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "reach.json")); err != nil {
		t.Fatal(err)
	}
	if got, err := Find(dir, "dana"); err != nil || got != dana {
		t.Fatal(got, err)
	}
	if l, err := List(dir); err != nil || len(l) != 2 || !reflect.DeepEqual(l[0], dana) {
		t.Fatal(l, err)
	}
	if err := Drop(dir, "dana"); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(dir, "dana"); err == nil || err.Code != "unknown_peer" || err.Fix != "connect to it in the hub: actum hub" {
		t.Fatal(err)
	}
}

func TestDamagedFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reach.json")
	os.WriteFile(path, []byte("{broken"), 0o600)
	if _, err := List(dir); err == nil {
		t.Error("List took it for empty")
	}
	if err := Put(dir, Reach{Name: "dana", URL: "u", Key: "k"}); err == nil {
		t.Error("Put overwrote it")
	}
	if _, err := Find(dir, "dana"); err == nil || err.Code == "unknown_peer" || err.Fix == "" {
		t.Error(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{broken" {
		t.Error("changed:", string(b))
	}
}

func TestPutAtTheSameTime(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if err := Put(dir, Reach{Name: "p" + strconv.Itoa(i), URL: "u", Key: "k"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if l, err := List(dir); err != nil || len(l) != 8 {
		t.Fatal(len(l), err)
	}
}

func TestDirAndSplit(t *testing.T) {
	want := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", want)
	if got, err := Dir(); err != nil || got != want {
		t.Fatal(got, err)
	}
	if p, a, x, ok := Split("dana/planner/ask_calendar"); !ok || p != "dana" || a != "planner" || x != "ask_calendar" {
		t.Fatal(p, a, x, ok)
	}
	for _, s := range []string{"dana", "dana/x", "a/b/c/d", "Dana/b/c", "dana/../c", "dana//c", "agent.example.com"} {
		if _, _, _, ok := Split(s); ok {
			t.Error(s)
		}
	}
}
