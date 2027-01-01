package ostio_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestImports is the table of ADR 0009: the .act language is another program, so nothing of it comes back in.
func TestImports(t *testing.T) {
	ours := map[string]bool{}
	for _, p := range strings.Fields("a2a bridge disk errs files hub hub/clean ostiofile peers relay seal") {
		ours[p] = true
	}
	out, err := exec.Command("go", "list", "-deps", "./cmd/ostio").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range strings.Fields(string(out)) {
		if name, in := strings.CutPrefix(p, "github.com/toxice/ostio-cli/internal/"); in && !ours[name] {
			t.Errorf("ostio imports internal/%s, which is not in the table", name)
		}
		for _, module := range []string{"google.golang.org/", "github.com/bufbuild/", "github.com/modelcontextprotocol/", "github.com/robfig/cron"} {
			if strings.HasPrefix(p, module) {
				t.Errorf("ostio links %s, which only the language needed", p)
			}
		}
	}
}
