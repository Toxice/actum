package ostio_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/disk"
)

// Ostio was called Actum until 0.5.1, and that is the name of the .act language, a program of its own. It is left only
// where data of the old program is taken over, and where people are sent to the language.
func TestNoOldName(t *testing.T) {
	address := regexp.MustCompile(`toxice-` + disk.OldName + `-zup8yd`)
	sends := map[string]bool{"plain_name_test.go": true, "cmd/ostio/cmd_hub.go": true, "cmd/ostio/hub_test.go": true, "cmd/ostio/moved.go": true, "cmd/ostio/moved_test.go": true, "cmd/ostio/main.go": true, "internal/ostiofile/validate.go": true}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".superpowers", "dist", "." + disk.OldName, "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if path == ".git" { // a worktree has a file there
			return nil
		}
		if strings.Contains(strings.ToLower(filepath.Base(path)), disk.OldName) {
			t.Error("the file name:", path)
		}
		data, err := os.ReadFile(path)
		if err != nil || filepath.ToSlash(path) == "internal/disk/old.go" || sends[filepath.ToSlash(path)] || strings.Contains(string(data), "\x00") {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if path == "README.md" && strings.Contains(line, "github.com/Toxice/"+disk.OldName+"-lang") { // where the language went
				continue
			}
			if strings.Contains(strings.ToLower(address.ReplaceAllString(line, "")), disk.OldName) {
				t.Errorf("%s:%d: %.120s", filepath.ToSlash(path), i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
