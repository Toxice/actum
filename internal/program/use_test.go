package program

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
)

// loadTree writes the files into one temp folder and loads app/t.act from it.
func loadTree(t *testing.T, files map[string]string) []*errs.Error {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, list := Load(filepath.Join(dir, "app", "t.act"))
	return list
}

// use reads Ostio source only: nothing else is opened and quoted back, and the reading is bounded.
func TestUseTakesActFilesOnly(t *testing.T) {
	for _, name := range []string{".env", "token.txt", "token"} {
		list := loadTree(t, map[string]string{"app/t.act": `use "../` + name + `"`, name: "madeUpToken123"})
		if len(list) != 1 || strings.Contains(list[0].Message, "madeUpToken") || !strings.Contains(list[0].Message, ".act") || list[0].Fix == "" {
			t.Errorf("%s: %v", name, list)
		}
	}
	// a shared folder above the program is still fine
	if list := loadTree(t, map[string]string{"app/t.act": `use "../shared/lib.act"`, "shared/lib.act": "secret A_KEY"}); len(list) != 0 {
		t.Errorf("../: %v", list)
	}
	if list := loadTree(t, map[string]string{"app/t.act": `use "./big.act"`, "app/big.act": "//" + strings.Repeat("x", 1<<20)}); len(list) != 1 || !strings.Contains(list[0].Message, "1 MB") {
		t.Errorf("big: %v", list)
	}
	many := map[string]string{}
	top := ""
	for i := range 201 {
		top += fmt.Sprintf("use \"./f%d.act\"\n", i)
		many[fmt.Sprintf("app/f%d.act", i)] = ""
	}
	many["app/t.act"] = top
	if list := loadTree(t, many); len(list) != 1 || !strings.Contains(list[0].Message, "200") {
		t.Errorf("many: %d errors %v", len(list), list)
	}
}
