package ostiofile

import (
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

// Gate decides whether a Manifest may start, and records a person's approval of it.
type Gate struct {
	store Store
	now   func() time.Time
}

// NewGate checks Manifests against s; now stamps approvals.
func NewGate(s Store, now func() time.Time) *Gate { return &Gate{store: s, now: now} }

// State is where a Manifest stands against its last approval.
type State int

const (
	Unapproved State = iota // never approved: ask the person
	Unchanged               // the digest matches: start with no prompt
	Drifted                 // approved before, and something changed: show the Diff and ask again
)

// Verdict is the outcome of Verify.
type Verdict struct {
	State    State
	Previous *Approval // nil when Unapproved
	Diff     Diff      // empty unless Drifted
}

// Verify compares m with the approval of its project.
func (g *Gate) Verify(m *Manifest) (Verdict, *errs.Error) {
	if m == nil || m.File == nil {
		return Verdict{}, errs.New("validation_error", "cannot verify an empty manifest", "load the Ostiofile first")
	}
	prev, ok, e := g.store.Get(m.ID)
	if e != nil {
		return Verdict{}, e
	}
	if !ok {
		return Verdict{State: Unapproved}, nil
	}
	p := prev
	if prev.Digest == m.Digest {
		return Verdict{State: Unchanged, Previous: &p}, nil
	}
	return Verdict{State: Drifted, Previous: &p, Diff: Compare(prev, m)}, nil
}

// Approve records m only when m.Digest equals seen, the digest the person was shown. Callers Load again after the
// prompt and pass the earlier digest, so files that change while the person decides are never approved unseen.
func (g *Gate) Approve(m *Manifest, seen string) *errs.Error {
	if m == nil || m.File == nil {
		return errs.New("validation_error", "cannot approve an empty manifest", "load the Ostiofile first")
	}
	if seen == "" || m.Digest != seen {
		return errs.New("digest_changed",
			"project files changed after the diff was displayed",
			"re-run ostio up or ostio approve to review the latest changes")
	}
	hashes := make(map[string]string, len(m.Acts))
	perms := make(map[string][]string)
	for _, a := range m.Acts {
		hashes[a.Rel] = a.SHA256
		if len(a.Permissions) > 0 {
			perms[a.Rel] = a.Permissions
		}
	}
	clock := g.now
	if clock == nil {
		clock = time.Now
	}
	return g.store.Put(Approval{
		ProjectID:  m.ID,
		Name:       m.File.Project.Name,
		Root:       m.Root,
		Path:       m.Path,
		Digest:     m.Digest,
		FileHashes: hashes,
		FilePerms:  perms,
		Snapshot:   string(m.File.Canonical()),
		ApprovedAt: clock().UTC(),
	})
}
