package deploy

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
)

// Every .env under the folder, in any letter case, must be left out of the upload and of the image.
func TestUpRefusesAnyEnvThatWouldTravel(t *testing.T) {
	const good = "**/[.][eE][nN][vV]\n"
	ours := map[string]string{".dockerignore": ignoreText, ".railwayignore": ignoreText, "Dockerfile": "x"}
	cases := map[string]struct {
		files map[string]string
		ok    bool
	}{
		"upper-case name, lower-case rules": {map[string]string{".ENV": "k", ".dockerignore": ".env\n", ".railwayignore": ".env\n", "Dockerfile": "x"}, false},
		"own .dockerignore without it":      {map[string]string{".env": "k", ".dockerignore": "dist/\n", ".railwayignore": ".env\n", "Dockerfile": "x"}, false},
		"a Dockerfile and no .dockerignore": {map[string]string{".env": "k", ".railwayignore": ".env\n", "Dockerfile": "x"}, false},
		".railwayignore hides .gitignore":   {map[string]string{".env": "k", ".railwayignore": "dist/\n", ".gitignore": ".env\n"}, false},
		"negated later":                     {map[string]string{".env": "k", ".gitignore": ".env\n!.env\n"}, false},
		"negated by a wildcard":             {map[string]string{".env": "k", ".dockerignore": ".env\n!.e*\n", ".gitignore": ".env\n", "Dockerfile": "x"}, false},
		"excluded again":                    {map[string]string{".env": "k", ".gitignore": "!.env\n.env\n"}, true},
		"in a subfolder, root rules":        {map[string]string{"sub/.env": "k", ".dockerignore": ".env\n", ".gitignore": ".env\n", "Dockerfile": "x"}, false},
		"in a subfolder, anchored upload":   {map[string]string{"sub/.env": "k", ".gitignore": "/.env\n"}, false},
		"in a subfolder, folder ignored":    {map[string]string{"sub/.env": "k", ".gitignore": "sub/\n", ".dockerignore": "sub\n"}, true},
		"in a subfolder, any depth":         {map[string]string{"sub/deep/.Env": "k", ".gitignore": good}, true},
		"the files Ostio writes":            {merge(ours, map[string]string{".env": "k", "sub/.ENV": "k"}), true},
		"no .env anywhere":                  {map[string]string{"a.env.md": "k"}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, text := range c.files {
				p := filepath.Join(dir, filepath.FromSlash(f))
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, []byte(text), 0o644)
			}
			ran := false
			swapRailway(t,
				func(name string) (string, error) { return name, nil },
				func(*exec.Cmd) error { ran = true; return nil })
			_, err := Up(dir, io.Discard, io.Discard)
			var e *errs.Error
			if c.ok && (err != nil || !ran) || !c.ok && (ran || !errors.As(err, &e) || e.Code != "secret_upload" || e.Fix == "") {
				t.Errorf("ran=%v err=%v", ran, err)
			}
		})
	}
}

func merge(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range []map[string]string{a, b} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}
