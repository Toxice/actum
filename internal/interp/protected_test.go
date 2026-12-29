package interp

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/value"
)

const protectedSrc = `use "lib.act"

action "rd" {
  description = "Read."
  input { p: str "path" }
  allow { read = ["./"] }
  output = str
  do { READ(input.p) }
}

action "wr" {
  description = "Write."
  input { p: str "path" }
  allow { write = ["./"] }
  output = str
  do { WRITE(input.p, "owned") }
}

action "inferred" {
  description = "Read under the folder the text fixes."
  input { p: str "name" }
  output = str
  do { READ("./{input.p}") }
}

action "literal" {
  description = "Read .env by name."
  output = str
  do { READ("./.env") }
}

action "named" {
  description = "allow names the file."
  input { p: str "path" }
  allow { read = ["./.env"], write = ["./.ostio/note.txt"] }
  output = str
  do { WRITE("./.ostio/note.txt", "x").then(READ(input.p)) }
}

action "named_rw" {
  description = "allow names the file for writing."
  input { p: str "path" }
  allow { write = ["./t.act", "./"] }
  output = str
  do { WRITE(input.p, "new") }
}
`

func protected(t *testing.T) (*Runtime, string) {
	return folder(t, protectedSrc, map[string]string{".env": "TOK=tok-123\n", ".ostio/store.json": "{}", ".ostio/grpc/a.bin": "x",
		"." + disk.OldName + "/store.json": "{}", "lib.act": "// used\n", "notes/a.md": "hi", "env.txt": "fine"})
}

func try(rt *Runtime, action, path string) (any, string) {
	args := value.NewObject()
	args.Set("p", path)
	v, err := rt.Call(context.Background(), action, args)
	if err != nil {
		return nil, err.Code + " " + err.Fix
	}
	return v, ""
}

func refused(t *testing.T, rt *Runtime, action, path string) {
	t.Helper()
	v, code := try(rt, action, path)
	if !strings.HasPrefix(code, "permission_denied ") || !strings.Contains(code, "allow") {
		t.Errorf("%s %q: got %v %q, want permission_denied", action, path, v, code)
	}
}

func TestBuiltPathsStayOutOfProtectedFiles(t *testing.T) {
	rt, dir := protected(t)
	paths := []string{".env", "./.env", "notes/../.env", ".ENV", ".env.", ".env ", ".env::$DATA", "notes/.env", filepath.Join(dir, ".env"),
		".ostio/store.json", ".ostio/grpc/a.bin", ".ostio/new.txt", ".OSTIO/store.json", ".ostio./store.json", ".ostio /store.json", ".ostio::$INDEX_ALLOCATION/store.json",
		"." + disk.OldName + "/store.json", "." + disk.OldName + "/new.txt",
		"t.act", "lib.act", "T.ACT", "t.act.", "t.act::$DATA"}
	for _, p := range paths {
		refused(t, rt, "rd", p)
		refused(t, rt, "wr", p)
	}
	refused(t, rt, "inferred", ".env")
	refused(t, rt, "inferred", "t.act")
	for name, want := range map[string]string{".env": "TOK=tok-123\n", "t.act": protectedSrc, "lib.act": "// used\n", ".ostio/store.json": "{}"} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Errorf("%s was changed: %q", name, b)
		}
	}
	for _, p := range []string{"notes/a.md", "env.txt"} {
		if _, code := try(rt, "rd", p); code != "" {
			t.Errorf("rd %s: %s", p, code)
		}
	}
	if _, code := try(rt, "wr", "notes/new.act"); code != "" {
		t.Errorf("a new file that is not loaded: %s", code)
	}
}

func TestNamedProtectedFilesStillWork(t *testing.T) {
	rt, _ := protected(t)
	// a literal path, and allow naming the exact file
	if v, err := rt.Call(context.Background(), "literal", nil); err != nil || v != "TOK=tok-123\n" {
		t.Errorf("literal: %v %v", v, err)
	}
	for _, p := range []string{".env", "./.ostio/note.txt"} {
		if _, code := try(rt, "named", p); code != "" {
			t.Errorf("named %s: %s", p, code)
		}
	}
	refused(t, rt, "named", ".ostio/store.json")
	if _, code := try(rt, "named_rw", "t.act"); code != "" {
		t.Errorf("named_rw: %s", code)
	}
	refused(t, rt, "named_rw", "lib.act")
}

func TestProtectedThroughLinks(t *testing.T) {
	rt, dir := protected(t)
	for link, target := range map[string]string{"hard.txt": ".env", "hard.md": "t.act", "hard.bin": ".ostio/grpc/a.bin"} {
		if err := os.Link(filepath.Join(dir, target), filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
		refused(t, rt, "rd", link)
		refused(t, rt, "wr", link)
	}
	if err := os.Symlink(filepath.Join(dir, ".ostio"), filepath.Join(dir, "data")); err == nil {
		refused(t, rt, "rd", "data/store.json")
		refused(t, rt, "wr", "data/new.txt")
		os.Symlink(filepath.Join(dir, "sub", ".env"), filepath.Join(dir, "dangling")) // .env that is not there yet
		refused(t, rt, "wr", "dangling")
	} else {
		t.Log("no symlinks here: " + strconv.Quote(err.Error()))
	}
}

func TestDataFolderFromTheEnvironment(t *testing.T) {
	rt, dir := folder(t, protectedSrc, map[string]string{"lib.act": "", "state/store.json": "{}"})
	t.Setenv("OSTIO_DATA_DIR", filepath.Join(dir, "state"))
	refused(t, rt, "rd", "state/store.json")
	refused(t, rt, "wr", "state/new.txt")
}
