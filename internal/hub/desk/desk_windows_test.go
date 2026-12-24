package desk

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestShortcuts(t *testing.T) {
	f, o := rig(t)
	o.Desktop, o.AtLogin = true, true
	install(t, o)
	args := []string{"hub"}
	args = append(args, o.Files...)
	login := append([]string{"hub", "--no-browser"}, o.Files...)
	for _, c := range []struct {
		folder string
		args   []string
		show   int
	}{{f.Menu, args, 1}, {f.Desktop, args, 1}, {f.Login, login, 7}} {
		got, err := readLink(filepath.Join(c.folder, "ActumHub.lnk"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.EqualFold(got.path, o.Exe) || got.args != windows.ComposeCommandLine(c.args) ||
			!strings.EqualFold(got.dir, f.Home) || !strings.EqualFold(got.icon, o.Exe) || got.show != c.show {
			t.Errorf("%s: %+v", c.folder, got)
		}
	}
}

func TestNoFilesNoArguments(t *testing.T) {
	f, o := rig(t)
	o.Files = nil
	install(t, o)
	if got, err := readLink(filepath.Join(f.Menu, "ActumHub.lnk")); err != nil || got.args != "hub" {
		t.Fatal(got, err)
	}
}
