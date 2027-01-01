package ostio_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestThirdPartyLicenses: every module linked into a released binary is in THIRD_PARTY_LICENSES.md, with its
// version and the full text of each licence and notice file it ships.
func TestThirdPartyLicenses(t *testing.T) {
	file := readText(t, "THIRD_PARTY_LICENSES.md")
	modules := map[string]string{} // "path version" -> folder
	for _, goos := range []string{"windows", "linux", "darwin"} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}", "./cmd/ostio")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if name, dir, ok := strings.Cut(strings.TrimSpace(line), "|"); ok {
				modules[name] = dir
			}
		}
	}
	if len(modules) == 0 {
		t.Fatalf("go list gave only %v", modules)
	}
	for name, dir := range modules {
		if !strings.Contains(file, "\n## "+name+"\n") {
			t.Errorf("THIRD_PARTY_LICENSES.md has no section %q", name)
			continue
		}
		var found int
		for _, pattern := range []string{"LICENSE*", "NOTICE*", "COPYING*", "PATENTS*"} {
			paths, _ := filepath.Glob(filepath.Join(dir, pattern))
			for _, p := range paths {
				found++
				if !strings.Contains(file, strings.TrimSpace(readText(t, p))) {
					t.Errorf("%s: the text of %s is not in THIRD_PARTY_LICENSES.md", name, filepath.Base(p))
				}
			}
		}
		if found == 0 {
			t.Errorf("%s ships no licence file", name)
		}
	}
}
