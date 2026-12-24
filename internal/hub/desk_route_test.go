package hub

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/toxice/actum/internal/hub/desk"
)

// iconRoot is where every test of this package has its icons: never the real folders.
var iconRoot string

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "actumicons")
	if err != nil {
		panic(err)
	}
	iconRoot = root
	desk.Find = func() (desk.Folders, error) {
		at := func(name string) string { return filepath.Join(root, name) }
		return desk.Folders{Home: root, Menu: at("menu"), Desktop: at("desktop"), Login: at("login"), Icons: at("icons")}, nil
	}
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

func TestControlIcon(t *testing.T) { // not parallel: it changes the icon folders that all share
	c := newControlRig(t)
	defer func() {
		if err := desk.Remove(); err != nil {
			t.Error(err)
		}
	}()
	if c.state().Icon {
		t.Fatal("an icon before anything")
	}
	// the test program lies in the temp folder
	c.want(400, "POST", "/api/desk", "{}")
	c.want(403, "POST", "/api/desk", "{}", "Origin", "http://evil.example")
	c.want(400, "POST", "/api/desk", "desktop")
	if c.state().Icon {
		t.Fatal("made by a refused call")
	}
	c.hub.exe = filepath.Join(iconRoot, "bin", "actum")
	if got := c.want(200, "POST", "/api/desk", `{"desktop":true}`); got != "{}\n" && got != "{}" {
		t.Error(got)
	}
	if !c.state().Icon {
		t.Fatal("no icon")
	}
	inMenu, _ := os.ReadDir(filepath.Join(iconRoot, "menu"))
	onDesktop, _ := os.ReadDir(filepath.Join(iconRoot, "desktop"))
	atLogin, _ := os.ReadDir(filepath.Join(iconRoot, "login"))
	if len(inMenu) == 0 || len(onDesktop) != 1 || len(atLogin) != 0 {
		t.Fatal(inMenu, onDesktop, atLogin)
	}
}
