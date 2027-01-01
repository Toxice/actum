package ostiofile

// Diff is what changed between an approved record and the current Manifest.
type Diff struct {
	Fields []Change // Ostiofile fields, e.g. {Field: "role.teammate.sessions", Old: "api", New: "api, web"}
	Roles  []string // roles added, removed, or whose sessions or per_hour changed; sorted
}

// Change is one field that differs. The side where the field is absent is "".
type Change struct{ Field, Old, New string }

// Empty reports that nothing changed.
func (d Diff) Empty() bool {
	return len(d.Fields)+len(d.Roles) == 0
}

// Compare diffs an approved record against m. It does no I/O.
func Compare(old Approval, m *Manifest) Diff {
	return compare(old, m)
}
