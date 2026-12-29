package ostio_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The command line has no screens of its own: approving happens in the desktop app.
func TestNoScreens(t *testing.T) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mod), "charm") {
		t.Error("go.mod still needs the terminal screen's modules")
	}
	for _, gone := range []string{"look", "term", "page", "desk"} {
		if _, err := os.Stat("internal/hub/" + gone); err == nil {
			t.Errorf("internal/hub/%s is still here", gone)
		}
	}
	for _, flag := range []string{"--terminal", "--no-browser", "--install", "--uninstall"} {
		out, err := exec.Command(bin, "hub", flag).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "flag provided but not defined") {
			t.Errorf("hub %s: %v %s", flag, err, out)
		}
	}
}
