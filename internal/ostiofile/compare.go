package ostiofile

import (
	"slices"
	"strconv"
	"strings"
)

func compare(old Approval, m *Manifest) Diff {
	var d Diff
	if m == nil || m.File == nil {
		return d
	}

	// Compare Ostiofile fields using the stored canonical snapshot.
	if old.Snapshot != "" {
		if prev, es := parse("approved", []byte(old.Snapshot), Options{AllowInsecureLocalRelay: true}); len(es) == 0 && prev != nil {
			diffFiles(&d, prev, m.File)
		} else if old.Snapshot != string(m.File.Canonical()) {
			d.Fields = append(d.Fields, Change{Field: "ostiofile", Old: old.Snapshot, New: string(m.File.Canonical())})
		}
	}

	// Compare resolved .act files and raw hashes.
	curHashes := make(map[string]string, len(m.Acts))
	curPerms := make(map[string][]string, len(m.Acts))
	for _, a := range m.Acts {
		curHashes[a.Rel] = a.SHA256
		if len(a.Permissions) > 0 {
			curPerms[a.Rel] = a.Permissions
		}
	}
	for rel, h := range curHashes {
		oldH, ok := old.FileHashes[rel]
		if !ok {
			d.Added = append(d.Added, rel)
		} else if oldH != h {
			d.Modified = append(d.Modified, rel)
		}
	}
	for rel := range old.FileHashes {
		if _, ok := curHashes[rel]; !ok {
			d.Removed = append(d.Removed, rel)
		}
	}
	slices.Sort(d.Added)
	slices.Sort(d.Removed)
	slices.Sort(d.Modified)

	// Compare per-file inferred permissions.
	allRels := map[string]bool{}
	for rel := range curPerms {
		allRels[rel] = true
	}
	for rel := range old.FilePerms {
		allRels[rel] = true
	}
	relList := make([]string, 0, len(allRels))
	for rel := range allRels {
		relList = append(relList, rel)
	}
	slices.Sort(relList)
	for _, rel := range relList {
		oldP := joinList(old.FilePerms[rel])
		newP := joinList(curPerms[rel])
		if oldP != newP {
			d.Perms = append(d.Perms, Change{Field: rel, Old: oldP, New: newP})
		}
	}

	return d
}

func diffFiles(d *Diff, prev, cur *File) {
	addField := func(name, a, b string) {
		if a != b {
			d.Fields = append(d.Fields, Change{Field: name, Old: a, New: b})
		}
	}

	addField("project.name", prev.Project.Name, cur.Project.Name)
	addField("project.description", prev.Project.Description, cur.Project.Description)
	addField("transport.mode", prev.Transport.Mode, cur.Transport.Mode)
	addField("transport.relay", prev.Transport.Relay, cur.Transport.Relay)
	addField("transport.url", prev.Transport.URL, cur.Transport.URL)
	addField("load.files", joinList(prev.Load), joinList(cur.Load))

	// Slots
	prevSlots := map[string]Slot{}
	for _, s := range prev.Slots {
		prevSlots[s.Name] = s
	}
	curSlots := map[string]Slot{}
	for _, s := range cur.Slots {
		curSlots[s.Name] = s
	}
	for _, name := range unionKeys(prevSlots, curSlots) {
		ps, okP := prevSlots[name]
		cs, okC := curSlots[name]
		switch {
		case !okP:
			d.Fields = append(d.Fields, Change{Field: "slot." + name, Old: "", New: slotSummary(cs)})
		case !okC:
			d.Fields = append(d.Fields, Change{Field: "slot." + name, Old: slotSummary(ps), New: ""})
		default:
			addField("slot."+name+".description", ps.Description, cs.Description)
		}
	}

	// Roles
	prevRoles := map[string]Role{}
	for _, r := range prev.Roles {
		prevRoles[r.Name] = r
	}
	curRoles := map[string]Role{}
	for _, r := range cur.Roles {
		curRoles[r.Name] = r
	}
	for _, name := range unionKeys(prevRoles, curRoles) {
		pr, okP := prevRoles[name]
		cr, okC := curRoles[name]
		switch {
		case !okP:
			d.Fields = append(d.Fields, Change{Field: "role." + name, Old: "", New: roleSummary(cr)})
			d.Roles = append(d.Roles, name)
		case !okC:
			d.Fields = append(d.Fields, Change{Field: "role." + name, Old: roleSummary(pr), New: ""})
			d.Roles = append(d.Roles, name)
		default:
			changed := false
			if a, b := joinList(pr.Allow), joinList(cr.Allow); a != b {
				d.Fields = append(d.Fields, Change{Field: "role." + name + ".allow", Old: a, New: b})
				changed = true
			}
			if a, b := joinList(pr.Sessions), joinList(cr.Sessions); a != b {
				d.Fields = append(d.Fields, Change{Field: "role." + name + ".sessions", Old: a, New: b})
				changed = true
			}
			if pr.PerHour != cr.PerHour {
				d.Fields = append(d.Fields, Change{Field: "role." + name + ".per_hour", Old: strconv.Itoa(pr.PerHour), New: strconv.Itoa(cr.PerHour)})
				changed = true
			}
			if changed {
				d.Roles = append(d.Roles, name)
			}
		}
	}
	slices.Sort(d.Roles)
}

func unionKeys[V any](a, b map[string]V) []string {
	m := make(map[string]bool, len(a)+len(b))
	for k := range a {
		m[k] = true
	}
	for k := range b {
		m[k] = true
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func joinList(xs []string) string {
	return strings.Join(sortedUnique(xs), ", ")
}

func slotSummary(s Slot) string {
	if s.Description == "" {
		return s.Name
	}
	return s.Name + " (" + s.Description + ")"
}

func roleSummary(r Role) string {
	return "allow=[" + joinList(r.Allow) + "] sessions=[" + joinList(r.Sessions) + "] per_hour=" + strconv.Itoa(r.PerHour)
}
