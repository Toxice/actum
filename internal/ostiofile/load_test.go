package ostiofile_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ostiofile"
)

const projectFile = `ostiofile 1
project "payments-api" { description = "Payments" }
transport { relay = "https://relay.example.com" }
slot "backend" {}
slot "reviewer" {}
role "teammate" {
  sessions = ["backend", "reviewer"]
  per_hour = 120
}
role "reviewer" {
  sessions = ["reviewer"]
}
`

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

func baseFiles() map[string]string { return map[string]string{"Ostiofile": projectFile} }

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

func TestDigest(t *testing.T) {
	root := project(t, baseFiles())
	before := mustLoad(t, root).Digest
	// layout alone does not count
	write(t, root, "Ostiofile", "# reformatted\n"+strings.ReplaceAll(projectFile, "  ", "\t"))
	if got := mustLoad(t, root).Digest; got != before {
		t.Errorf("reformatting the Ostiofile changed the digest")
	}
	write(t, root, "Ostiofile", strings.Replace(projectFile, "per_hour = 120", "per_hour = 121", 1))
	if got := mustLoad(t, root).Digest; got == before {
		t.Errorf("another limit has the same digest")
	}
}

// The digest that Ostio 0.6.1 gave to this file, which has no .act files: its approval must still count.
func TestDigestOfAnEarlierVersion(t *testing.T) {
	root := project(t, map[string]string{"Ostiofile": "ostiofile 1\nproject \"p\" {}\ntransport { relay = \"https://r.example.com\" }\nslot \"backend\" {}\nrole \"r\" { sessions = [\"backend\"] }\n"})
	if got := mustLoad(t, root).Digest; got != "sha256:8a2456a63d932b6a67625d9e84c61a6425e5ebf1c56eada708b23082ee987768" {
		t.Errorf("digest = %s", got)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, c := range map[string][2]string{
		"parse error": {"ostiofile 7\n", "unsupported_version"},
		"too large":   {projectFile + strings.Repeat("# pad\n", ostiofile.MaxSize/6+1), "too_large"},
	} {
		if got := loadCodes(t, project(t, map[string]string{"Ostiofile": c[0]})); !slices.Contains(got, c[1]) {
			t.Errorf("%s: codes %v, want %s", name, got, c[1])
		}
	}
	if got := loadCodes(t, t.TempDir()); !slices.Contains(got, "not_found") {
		t.Errorf("no file: codes %v", got)
	}
}
