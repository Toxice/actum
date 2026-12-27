package actumfile

// Diff is what changed between an approved record and the current Manifest.
type Diff struct {
	Fields   []Change // Actumfile fields, e.g. {Field: "role.teammate.allow", Old: "a/b", New: "a/b, a/c"}
	Added    []string // .act Rel paths
	Removed  []string
	Modified []string
	Perms    []Change // per file: {Field: Rel, Old: "net a.com", New: "net a.com, run git"}; shown first
	Roles    []string // roles added, removed, or whose allow, sessions or per_hour changed; sorted
}

// Change is one field that differs. The side where the field is absent is "".
type Change struct{ Field, Old, New string }

// Empty reports that nothing changed.
func (d Diff) Empty() bool {
	return len(d.Fields)+len(d.Added)+len(d.Removed)+len(d.Modified)+len(d.Perms)+len(d.Roles) == 0
}

// Compare diffs an approved record against m. It does no I/O.
func Compare(old Approval, m *Manifest) Diff {
	return compare(old, m)
}
