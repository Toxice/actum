package ostiofile_test

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ostiofile"
)

// Fixture .act files; each passes `ostio check` on its own.
const (
	repoAct = `use "../lib/note.act"

server "repo" {
  description = "Repo tools"
  a2a {
    actions = [search, diff]
    version = "1.0.0"
  }
}

action "search" {
  description = "Searches the repo."
  input { q: str "What to find" }
  output = str
  do { input.q }
}

action "diff" {
  description = "Shows the diff."
  input { q: str "What to diff" }
  output = str
  do { input.q }
}

action "local_only" {
  description = "Not offered."
  input { q: str "Anything" }
  output = str
  do { input.q }
}
`
	ciAct = `server "ci" {
  description = "CI tools"
  a2a {
    actions = [status]
    version = "1.0.0"
  }
}

action "status" {
  description = "Says the CI status."
  input { q: str "Which run" }
  output = str
  do { input.q }
}
`
	ciActWithNet = `server "ci" {
  description = "CI tools"
  a2a {
    actions = [status]
    version = "1.0.0"
  }
}

action "status" {
  description = "Says the CI status."
  input { q: str "Which run" }
  output = any
  do { GET("https://api.github.com/zen") }
}
`
	noteAct   = "type Note = {title: str}\n"
	brokenAct = `server "broken" {
  description = "Does not check"
}

action "x" {
  description = "Calls nothing real."
  input { q: str "Anything" }
  output = str
  do { NOPE(input.q) }
}
`
	projectFile = `ostiofile 1
project "payments-api" { description = "Payments" }
transport { relay = "https://relay.example.com" }
load { files = ["./tools/repo.act", "./tools/ci.act"] }
slot "backend" {}
slot "reviewer" {}
role "teammate" {
  allow    = ["repo/search", "ci/status"]
  sessions = ["backend", "reviewer"]
  per_hour = 120
}
role "reviewer" {
  allow    = ["repo/search"]
  sessions = ["reviewer"]
}
`
)

// project writes files (slash paths relative to a fresh root) and returns the root.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		write(t, root, rel, body)
	}
	return root
}

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func baseFiles() map[string]string {
	return map[string]string{
		"Ostiofile":      projectFile,
		"tools/repo.act": repoAct,
		"tools/ci.act":   ciAct,
		"lib/note.act":   noteAct,
	}
}

func mustLoad(t *testing.T, root string) *ostiofile.Manifest {
	t.Helper()
	m, es := ostiofile.Load(filepath.Join(root, "Ostiofile"), ostiofile.Options{})
	if len(es) > 0 || m == nil {
		t.Fatalf("load: %v", es)
	}
	return m
}

func loadCodes(t *testing.T, root string) []string {
	t.Helper()
	m, es := ostiofile.Load(filepath.Join(root, "Ostiofile"), ostiofile.Options{})
	if m != nil {
		t.Errorf("got a Manifest despite errors %v", es)
	}
	for _, e := range es {
		if e.Fix == "" {
			t.Errorf("%s has no fix: %v", e.Code, e)
		}
	}
	return codes(es)
}

func rels(m *ostiofile.Manifest) []string {
	var out []string
	for _, a := range m.Acts {
		out = append(out, a.Rel)
	}
	return out
}

func act(m *ostiofile.Manifest, rel string) ostiofile.Act {
	for _, a := range m.Acts {
		if a.Rel == rel {
			return a
		}
	}
	return ostiofile.Act{}
}

func TestLoadResolvesTheProject(t *testing.T) {
	root := project(t, baseFiles())
	m := mustLoad(t, root)

	real, _ := filepath.EvalSymlinks(root)
	if m.Root != real {
		t.Errorf("Root = %q, want %q", m.Root, real)
	}
	if m.Path != filepath.Join(real, "Ostiofile") {
		t.Errorf("Path = %q", m.Path)
	}
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(m.ID) {
		t.Errorf("ID = %q", m.ID)
	}
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(m.Digest) {
		t.Errorf("Digest = %q", m.Digest)
	}
	if m.File == nil || m.File.Project.Name != "payments-api" {
		t.Fatalf("File = %#v", m.File)
	}
	// the used library is reached through repo.act, so it is part of the project (G1)
	if got, want := rels(m), []string{"lib/note.act", "tools/ci.act", "tools/repo.act"}; !slices.Equal(got, want) {
		t.Errorf("Acts = %v, want %v", got, want)
	}
	repo := act(m, "tools/repo.act")
	if repo.Agent != "repo" || !slices.Equal(repo.Offers, []string{"diff", "search"}) {
		t.Errorf("repo = %+v", repo)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(repo.SHA256) {
		t.Errorf("repo hash = %q", repo.SHA256)
	}
	if lib := act(m, "lib/note.act"); lib.Agent != "" || lib.Offers != nil {
		t.Errorf("library = %+v", lib)
	}
}

func TestIDIsPerRoot(t *testing.T) {
	a := mustLoad(t, project(t, baseFiles()))
	b := mustLoad(t, project(t, baseFiles()))
	if a.ID == b.ID {
		t.Errorf("two repos declaring one project name share ID %s", a.ID)
	}
	if a.Digest != b.Digest {
		t.Errorf("identical content gave different digests")
	}
}

func TestPermissionsAreListed(t *testing.T) {
	files := baseFiles()
	files["tools/ci.act"] = ciActWithNet
	m := mustLoad(t, project(t, files))
	ci := act(m, "tools/ci.act")
	if !slices.ContainsFunc(ci.Permissions, func(p string) bool { return strings.Contains(p, "api.github.com") }) {
		t.Errorf("ci permissions = %v", ci.Permissions)
	}
}

func TestFoldersExpandOneLevel(t *testing.T) {
	files := baseFiles()
	files["Ostiofile"] = strings.Replace(projectFile, `["./tools/repo.act", "./tools/ci.act"]`, `["tools"]`, 1)
	files["tools/helpers.act"] = noteAct        // a library in the folder: hashed, not an agent
	files["tools/deeper/other.act"] = brokenAct // one level only: never read
	files["tools/readme.md"] = "not ostio"
	m := mustLoad(t, project(t, files))
	if got, want := rels(m), []string{"lib/note.act", "tools/ci.act", "tools/helpers.act", "tools/repo.act"}; !slices.Equal(got, want) {
		t.Errorf("Acts = %v, want %v", got, want)
	}
}

func TestDigestTracksEveryReachedFile(t *testing.T) {
	root := project(t, baseFiles())
	before := mustLoad(t, root).Digest

	// layout of the Ostiofile alone does not count
	write(t, root, "Ostiofile", "# reformatted\n"+strings.ReplaceAll(projectFile, "  ", "\t"))
	if got := mustLoad(t, root).Digest; got != before {
		t.Errorf("reformatting the Ostiofile changed the digest")
	}

	for name, change := range map[string]func(string){
		"listed file":  func(r string) { write(t, r, "tools/ci.act", ciAct+"\n// one more line\n") },
		"used library": func(r string) { write(t, r, "lib/note.act", noteAct+"type Tag = {name: str}\n") },
		"role field": func(r string) {
			write(t, r, "Ostiofile", strings.Replace(projectFile, "per_hour = 120", "per_hour = 121", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := project(t, baseFiles())
			d := mustLoad(t, r).Digest
			change(r)
			if mustLoad(t, r).Digest == d {
				t.Errorf("digest did not change")
			}
		})
	}

	t.Run("new file in listed folder", func(t *testing.T) {
		files := baseFiles()
		files["Ostiofile"] = strings.Replace(projectFile, `["./tools/repo.act", "./tools/ci.act"]`, `["tools"]`, 1)
		r := project(t, files)
		d := mustLoad(t, r).Digest
		write(t, r, "tools/extra.act", noteAct)
		if mustLoad(t, r).Digest == d {
			t.Errorf("digest did not change")
		}
	})
}

func TestLoadRejects(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(map[string]string)
		code  string
		extra func(t *testing.T, root string)
	}{
		{"missing target", func(f map[string]string) { delete(f, "tools/ci.act") }, "not_found", nil},
		{"use escapes root", func(f map[string]string) {
			f["tools/repo.act"] = strings.Replace(repoAct, `use "../lib/note.act"`, `use "../../outside.act"`, 1)
		}, "path_escape", func(t *testing.T, root string) {
			write(t, filepath.Dir(root), "outside.act", noteAct)
		}},
		{"listed file without server", func(f map[string]string) { f["tools/ci.act"] = noteAct }, "validation_error", nil},
		{"listed file not .act", func(f map[string]string) {
			f["Ostiofile"] = strings.Replace(projectFile, "./tools/ci.act", "./tools/ci.txt", 1)
			f["tools/ci.txt"] = ciAct
		}, "validation_error", nil},
		{"empty folder", func(f map[string]string) {
			f["Ostiofile"] = strings.Replace(projectFile, `"./tools/ci.act"`, `"./empty"`, 1)
			f["empty/readme.md"] = "nothing"
		}, "not_found", nil},
		{"allow names an unoffered action", func(f map[string]string) {
			f["Ostiofile"] = strings.Replace(projectFile, `"repo/search", "ci/status"`, `"repo/local_only", "ci/status"`, 1)
		}, "unknown_action", nil},
		{"allow names an unknown agent", func(f map[string]string) {
			f["Ostiofile"] = strings.Replace(projectFile, `"repo/search", "ci/status"`, `"repos/search", "ci/status"`, 1)
		}, "unknown_action", nil},
		{"duplicate agent", func(f map[string]string) {
			f["tools/ci.act"] = strings.Replace(ciAct, `server "ci"`, `server "repo"`, 1)
		}, "duplicate_name", nil},
		{"act fails check", func(f map[string]string) {
			f["Ostiofile"] = strings.Replace(projectFile, "./tools/ci.act", "./tools/broken.act", 1)
			f["Ostiofile"] = strings.Replace(f["Ostiofile"], `, "ci/status"`, "", 1)
			f["tools/broken.act"] = brokenAct
		}, "", nil},
		{"parse error surfaces", func(f map[string]string) { f["Ostiofile"] = "ostiofile 7\n" }, "unsupported_version", nil},
		{"too large", func(f map[string]string) {
			f["Ostiofile"] = projectFile + strings.Repeat("# pad\n", ostiofile.MaxSize/6+1)
		}, "too_large", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := baseFiles()
			c.edit(files)
			root := project(t, files)
			if c.extra != nil {
				c.extra(t, root)
			}
			got := loadCodes(t, root)
			if len(got) == 0 || c.code != "" && !slices.Contains(got, c.code) {
				t.Errorf("codes %v, want %q", got, c.code)
			}
		})
	}
}

func TestLoadRejectsLinksLeavingRoot(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "evil.act", ciAct)
	files := baseFiles()
	files["Ostiofile"] = strings.Replace(projectFile, "./tools/ci.act", "./tools/ci_link.act", 1)
	root := project(t, files)
	if err := os.Symlink(filepath.Join(outside, "evil.act"), filepath.Join(root, "tools", "ci_link.act")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privilege on this Windows host:", err)
		}
		t.Fatal(err)
	}
	if got := loadCodes(t, root); !slices.Contains(got, "path_escape") {
		t.Errorf("codes %v", got)
	}
}

func TestLoadRejectsLinkedFolderEntryLeavingRoot(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "evil.act", noteAct)
	files := baseFiles()
	files["Ostiofile"] = strings.Replace(projectFile, `["./tools/repo.act", "./tools/ci.act"]`, `["tools"]`, 1)
	root := project(t, files)
	if err := os.Symlink(filepath.Join(outside, "evil.act"), filepath.Join(root, "tools", "evil.act")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privilege on this Windows host:", err)
		}
		t.Fatal(err)
	}
	if got := loadCodes(t, root); !slices.Contains(got, "path_escape") {
		t.Errorf("codes %v", got)
	}
}
