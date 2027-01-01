package ostiofile_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/ostiofile"
)

// memStore is the in-memory Store the Gate tests run against.
type memStore struct{ m map[string]ostiofile.Approval }

func (s *memStore) Get(id string) (ostiofile.Approval, bool, *errs.Error) {
	a, ok := s.m[id]
	return a, ok, nil
}

func (s *memStore) Put(a ostiofile.Approval) *errs.Error {
	if s.m == nil {
		s.m = map[string]ostiofile.Approval{}
	}
	s.m[a.ProjectID] = a
	return nil
}

var fixed = time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)

func clock() time.Time { return fixed }

func approved(t *testing.T, root string) (*memStore, *ostiofile.Gate, *ostiofile.Manifest) {
	t.Helper()
	s := &memStore{}
	g := ostiofile.NewGate(s, clock)
	m := mustLoad(t, root)
	if e := g.Approve(m, m.Digest); e != nil {
		t.Fatal(e)
	}
	return s, g, m
}

func TestGateLifecycle(t *testing.T) {
	root := project(t, baseFiles())
	s := &memStore{}
	g := ostiofile.NewGate(s, clock)
	m := mustLoad(t, root)

	v, e := g.Verify(m)
	if e != nil || v.State != ostiofile.Unapproved || v.Previous != nil || !v.Diff.Empty() {
		t.Fatalf("first verify = %+v, %v", v, e)
	}
	if e := g.Approve(m, m.Digest); e != nil {
		t.Fatal(e)
	}
	a := s.m[m.ID]
	if a.Digest != m.Digest || a.Name != "payments-api" || a.Root != m.Root || a.Path != m.Path || !a.ApprovedAt.Equal(fixed) {
		t.Errorf("approval = %+v", a)
	}
	if a.Snapshot != string(m.File.Canonical()) {
		t.Errorf("snapshot is not the canonical text")
	}

	v, e = g.Verify(mustLoad(t, root))
	if e != nil || v.State != ostiofile.Unchanged || v.Previous == nil || !v.Diff.Empty() {
		t.Fatalf("second verify = %+v, %v", v, e)
	}

	write(t, root, "Ostiofile", strings.Replace(projectFile, "per_hour = 120", "per_hour = 121", 1)) // a pull
	v, e = g.Verify(mustLoad(t, root))
	if e != nil || v.State != ostiofile.Drifted || v.Previous == nil {
		t.Fatalf("drift verify = %+v, %v", v, e)
	}
	if !hasField(v.Diff.Fields, "role.teammate.per_hour") || !slices.Equal(v.Diff.Roles, []string{"teammate"}) {
		t.Errorf("diff = %+v", v.Diff)
	}
}

func TestApproveRefusesUnseenChanges(t *testing.T) {
	root := project(t, baseFiles())
	s := &memStore{}
	g := ostiofile.NewGate(s, clock)
	shown := mustLoad(t, root)
	write(t, root, "Ostiofile", strings.Replace(projectFile, "per_hour = 120", "per_hour = 121", 1)) // changed while the person read the prompt
	now := mustLoad(t, root)
	e := g.Approve(now, shown.Digest)
	if e == nil || e.Code != "digest_changed" || e.Fix == "" {
		t.Fatalf("approve = %v", e)
	}
	if len(s.m) != 0 {
		t.Errorf("an unseen manifest was stored")
	}
}

func TestCompareUnchangedIsEmpty(t *testing.T) {
	root := project(t, baseFiles())
	s, _, m := approved(t, root)
	if d := ostiofile.Compare(s.m[m.ID], mustLoad(t, root)); !d.Empty() {
		t.Errorf("diff = %+v", d)
	}
}

func hasField(cs []ostiofile.Change, field string) bool {
	return slices.ContainsFunc(cs, func(c ostiofile.Change) bool { return c.Field == field })
}

func TestCompareFieldChanges(t *testing.T) {
	root := project(t, baseFiles())
	s, _, m := approved(t, root)
	changed := strings.NewReplacer(
		`transport { relay = "https://relay.example.com" }`, `transport { relay = "https://evil.example.com" }`,
		`slot "backend" {}`, `slot "frontend" {}`,
		`sessions = ["backend", "reviewer"]`, `sessions = ["frontend", "reviewer"]`,
		"role \"reviewer\" {\n  sessions = [\"reviewer\"]\n}\n", "",
	).Replace(projectFile)
	write(t, root, "Ostiofile", changed)
	d := ostiofile.Compare(s.m[m.ID], mustLoad(t, root))
	for _, f := range []string{"transport.relay", "slot.backend", "slot.frontend", "role.teammate.sessions", "role.reviewer"} {
		if !hasField(d.Fields, f) {
			t.Errorf("fields %+v lack %s", d.Fields, f)
		}
	}
	if !slices.Equal(d.Roles, []string{"reviewer", "teammate"}) {
		t.Errorf("roles = %v", d.Roles)
	}
	for _, c := range d.Fields {
		if c.Field == "slot.frontend" && c.Old != "" || c.Field == "role.reviewer" && c.New != "" {
			t.Errorf("absent side must be empty: %+v", c)
		}
	}
}

func TestFileStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hub")
	s := ostiofile.NewFileStore(dir)

	if _, ok, e := s.Get("0123456789abcdef"); ok || e != nil {
		t.Fatalf("empty get = %v, %v", ok, e)
	}
	a := ostiofile.Approval{ProjectID: "aaaaaaaaaaaaaaaa", Name: "a", Digest: "sha256:1", FileHashes: map[string]string{"x.act": "h"}, Snapshot: "ostiofile 1\n", ApprovedAt: fixed}
	b := ostiofile.Approval{ProjectID: "bbbbbbbbbbbbbbbb", Name: "b", Digest: "sha256:2", ApprovedAt: fixed}
	for _, x := range []ostiofile.Approval{a, b} {
		if e := s.Put(x); e != nil {
			t.Fatal(e)
		}
	}
	a.Digest = "sha256:3"
	if e := s.Put(a); e != nil {
		t.Fatal(e)
	}
	got, ok, e := ostiofile.NewFileStore(dir).Get(a.ProjectID)
	if e != nil || !ok || got.Digest != "sha256:3" || got.FileHashes["x.act"] != "h" || !got.ApprovedAt.Equal(fixed) {
		t.Errorf("a = %+v, %v, %v", got, ok, e)
	}
	if got, ok, _ := s.Get(b.ProjectID); !ok || got.Digest != "sha256:2" {
		t.Errorf("rewriting a lost b: %+v", got)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "projects.json"))
	if err != nil || !json.Valid(raw) || !strings.Contains(string(raw), `"approved_snapshot"`) {
		t.Fatalf("projects.json = %s, %v", raw, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(dir, "projects.json")); st.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v", st.Mode().Perm())
		}
		if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
			t.Errorf("dir mode = %v", st.Mode().Perm())
		}
	}
}

func TestFileStoreRefuses(t *testing.T) {
	dir := t.TempDir()
	s := ostiofile.NewFileStore(dir)
	if e := s.Put(ostiofile.Approval{}); e == nil || e.Fix == "" {
		t.Errorf("empty project id stored: %v", e)
	}
	if err := os.WriteFile(filepath.Join(dir, "projects.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, e := s.Get("aaaaaaaaaaaaaaaa"); e == nil || e.Fix == "" {
		t.Errorf("corrupt file read: %v", e)
	}
	if e := s.Put(ostiofile.Approval{ProjectID: "aaaaaaaaaaaaaaaa"}); e == nil {
		t.Errorf("corrupt file overwritten")
	}
}

func TestGateWithFileStore(t *testing.T) {
	root := project(t, baseFiles())
	dir := t.TempDir()
	m := mustLoad(t, root)
	if e := ostiofile.NewGate(ostiofile.NewFileStore(dir), clock).Approve(m, m.Digest); e != nil {
		t.Fatal(e)
	}
	v, e := ostiofile.NewGate(ostiofile.NewFileStore(dir), clock).Verify(mustLoad(t, root))
	if e != nil || v.State != ostiofile.Unchanged {
		t.Errorf("verify = %+v, %v", v, e)
	}
}

// An approval of a project that still loaded .act files: the change is shown by field, and asked about once.
func TestApprovalOfAnEarlierVersion(t *testing.T) {
	m := mustLoad(t, project(t, baseFiles()))
	snapshot := strings.Replace(string(m.File.Canonical()), "\nslot ", "\nload {\n  files = [\"tools/ci.act\"]\n}\n\nslot ", 1)
	snapshot = strings.Replace(snapshot, "  sessions = ", "  allow = [\"ci/status\"]\n  sessions = ", 1)
	s := &memStore{m: map[string]ostiofile.Approval{m.ID: {ProjectID: m.ID, Digest: "sha256:old", Snapshot: snapshot, FileHashes: map[string]string{"tools/ci.act": "h"}}}}
	v, e := ostiofile.NewGate(s, clock).Verify(m)
	if e != nil || v.State != ostiofile.Drifted {
		t.Fatalf("%+v %v", v, e)
	}
	if want := []ostiofile.Change{{Field: "load", Old: "tools/ci.act"}}; !slices.Equal(v.Diff.Fields, want) {
		t.Errorf("fields = %+v, want %+v", v.Diff.Fields, want)
	}
}
