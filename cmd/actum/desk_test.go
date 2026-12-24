package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/hub/desk"
)

// In this process only, so that the folders are the test's own.
func TestHubInstallAndUninstall(t *testing.T) {
	root := t.TempDir()
	old := desk.Find
	desk.Find = func() (desk.Folders, error) {
		at := func(name string) string { return filepath.Join(root, name) }
		return desk.Folders{Home: root, Menu: at("menu"), Desktop: at("desktop"), Login: at("login"), Icons: at("icons")}, nil
	}
	defer func() { desk.Find, iconExe = old, "" }()
	hub := func(want int, args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := cmdHub(args, &out, &errs); code != want {
			t.Fatal(args, code, out.String(), errs.String())
		}
		return out.String() + errs.String()
	}
	if got := hub(1, "--install"); !strings.Contains(got, "install actum first") {
		t.Error(got)
	}
	iconExe = filepath.Join(root, "bin", "actum")
	for _, args := range [][]string{{"--install", "--uninstall"}, {"--desktop"}, {"--at-login"}, {"--install", "--port", "8000"},
		{"--install", "--terminal"}, {"--uninstall", "--desktop"}, {"--uninstall", "a.act"}} {
		hub(2, args...)
	}
	if got := hub(1, "--install", "missing.act"); !strings.Contains(got, "missing.act") || desk.Installed() {
		t.Error(got)
	}
	file := filepath.Join(root, "a b.act")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	made := hub(0, "--install", "--desktop", "--at-login", file)
	have, err := desk.Present()
	if err != nil || len(have) < 3 {
		t.Fatal(have, err)
	}
	removed := hub(0, "--uninstall")
	for _, p := range have {
		if !strings.Contains(made, "Made: "+p+"\n") || !strings.Contains(removed, "Removed: "+p+"\n") {
			t.Error(p, made, removed)
		}
	}
	if got := hub(0, "--uninstall"); got != "There was no icon to remove.\n" {
		t.Error(got)
	}
}
