// Not run: nobody had a Mac.

package desk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApp(t *testing.T) {
	f, o := rig(t)
	o.Desktop, o.AtLogin = true, true
	install(t, o)
	app := filepath.Join(f.Menu, "ActumHub.app")
	if to, err := os.Readlink(filepath.Join(f.Desktop, "ActumHub.app")); err != nil || to != app {
		t.Fatal(to, err)
	}
	command, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "hub.command"))
	if err != nil || !strings.Contains(string(command), shell(o.Exe)+" 'hub' "+shell(o.Files[0])) {
		t.Fatal(string(command), err)
	}
	plist, err := os.ReadFile(filepath.Join(f.Login, "com.actum.hub.plist"))
	if err != nil || !strings.Contains(string(plist), "<string>--no-browser</string>") {
		t.Fatal(string(plist), err)
	}
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(app); err == nil {
		t.Error("the app folder stays")
	}
}
