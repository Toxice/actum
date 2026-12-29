package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func holds(path string) bool { b, err := os.ReadFile(path); return err == nil && string(b) == "kept" }

func TestDataDirTakesOverTheOldOne(t *testing.T) {
	dir := t.TempDir()
	if got := DataDir(dir); got != filepath.Join(dir, ".ostio") {
		t.Fatal("nothing there:", got)
	}
	put(t, filepath.Join(dir, "."+OldName, "store.json"))
	if got := DataDir(dir); !holds(filepath.Join(got, "store.json")) || got != filepath.Join(dir, ".ostio") {
		t.Fatal("not moved:", got)
	}
	// the new one is never written over
	put(t, filepath.Join(dir, "."+OldName, "later.json"))
	if got := DataDir(dir); holds(filepath.Join(got, "later.json")) || !holds(filepath.Join(got, "store.json")) {
		t.Fatal("the new folder was changed")
	}
}

func TestTakeOverHub(t *testing.T) {
	home := t.TempDir()
	to := filepath.Join(home, ".ostio", "hub")
	if err := TakeOverHub(home, to); err != nil {
		t.Fatal("nothing to move:", err)
	}
	old := filepath.Join(home, "."+OldName, "hub")
	put(t, filepath.Join(old, "talks.json"))
	put(t, filepath.Join(home, "."+OldName, "plugins", "x"))

	// a hub that still runs keeps its folder
	lock, err := os.OpenFile(filepath.Join(old, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if free, err := TryLock(lock); !free || err != nil {
		t.Fatal(free, err)
	}
	if err := TakeOverHub(home, to); err != ErrOldHubRuns || !holds(filepath.Join(old, "talks.json")) {
		t.Fatal("a running hub:", err)
	}
	Unlock(lock)
	lock.Close()

	if err := TakeOverHub(home, to); err != nil || !holds(filepath.Join(to, "talks.json")) {
		t.Fatal(err)
	}
	if !holds(filepath.Join(home, "."+OldName, "plugins", "x")) {
		t.Error("the plugins stay until setup replaces them")
	}
	put(t, filepath.Join(old, "talks2.json"))
	if err := TakeOverHub(home, to); err != nil || holds(filepath.Join(to, "talks2.json")) {
		t.Fatal("a second time:", err)
	}
}
