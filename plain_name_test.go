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

// The old name is left only in the address of a badge on another site, and where data of the old program is taken over.
func TestNoOldName(t *testing.T) {
	address := regexp.MustCompile(`toxice-` + disk.OldName + `-zup8yd`)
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
		if err != nil || filepath.ToSlash(path) == "internal/disk/old.go" || strings.Contains(string(data), "\x00") {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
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
