package desk

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
)

// odd has what a path can hold that needs care: spaces, Hebrew letters and, for the quoting, signs.
const odd = "my \u05d4\u05e1\u05d5\u05db\u05df $1 `a` %f"

// rig points Find at folders under a temp folder, so that nothing real is touched.
func rig(t *testing.T) (f Folders, o Options) {
	t.Helper()
	temp, err := filepath.EvalSymlinks(t.TempDir()) // the full name: Windows writes a short one, RUNNER~1, out in a link
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(temp, "root")
	dir := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	f = Folders{Home: dir("home dir"), Menu: dir("menu"), Desktop: dir("desktop"), Login: dir("login"), Icons: dir("icons")}
	old := Find
	Find = func() (Folders, error) { return f, nil }
	t.Cleanup(func() { Find = old })
	p := dir(odd)
	o = Options{Exe: filepath.Join(p, "actum it.exe"), Files: []string{filepath.Join(p, "a b.act"), filepath.Join(p, "two.act")}}
	for _, name := range append([]string{o.Exe}, o.Files...) {
		if err := os.WriteFile(name, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f, o
}

func install(t *testing.T, o Options) []string {
	t.Helper()
	made, err := Install(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range made {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal("listed but not there:", p, err)
		}
	}
	return made
}

// within says how many of the files lie in the folder.
func within(files []string, folder string) (n int) {
	for _, p := range files {
		if strings.HasPrefix(p, folder+string(filepath.Separator)) {
			n++
		}
	}
	return n
}

func TestInstallAndRemove(t *testing.T) {
	f, o := rig(t)
	if Installed() {
		t.Fatal("installed before anything")
	}
	if err := Remove(); err != nil {
		t.Fatal("nothing to remove:", err)
	}
	made := install(t, o)
	if !Installed() || within(made, f.Menu) == 0 || within(made, f.Desktop)+within(made, f.Login) != 0 {
		t.Fatal(made)
	}
	o.Desktop, o.AtLogin = true, true
	all := install(t, o)
	if within(all, f.Desktop) != 1 || within(all, f.Login) != 1 {
		t.Fatal(all)
	}
	if again := install(t, o); !slices.Equal(again, all) {
		t.Fatal(again, all)
	}
	// what is not asked now stays
	o.Desktop, o.AtLogin = false, false
	install(t, o)
	got, err := Present()
	slices.Sort(got)
	slices.Sort(all)
	if err != nil || !slices.Equal(got, all) {
		t.Fatal(got, all, err)
	}
	// a file that is not ours stays, and so does its folder
	other := filepath.Join(f.Menu, "other")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if _, err := os.Lstat(p); err == nil {
			t.Error("still there:", p)
		}
	}
	for _, p := range []string{other, f.Menu, f.Desktop, f.Login, f.Icons} {
		if _, err := os.Stat(p); err != nil {
			t.Error("removed:", err)
		}
	}
	if Installed() {
		t.Error("still installed")
	}
}

func TestProgramInTempIsRefused(t *testing.T) {
	// the test binary lies in the temp folder, as with go run
	if p, err := Program(); err == nil || !strings.Contains(err.(*errs.Error).Fix, "install actum") {
		t.Fatal(p, err)
	}
	rig(t)
	if made, err := Install(Options{}); err == nil || len(made) != 0 || Installed() {
		t.Fatal(made, err)
	}
}

func TestControlCodesAreRefused(t *testing.T) {
	_, o := rig(t)
	o.Files = []string{filepath.Join(o.Files[0], "a\nb.act")}
	if _, err := Install(o); err == nil || Installed() {
		t.Fatal(err)
	}
}

func TestPictureIsThePages(t *testing.T) {
	page, err := os.ReadFile("../page/icon.svg")
	if err != nil || !bytes.Equal(page, picture) {
		t.Fatal("icon.svg differs from the page's:", err)
	}
}
