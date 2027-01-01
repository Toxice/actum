package ostiofile

import (
	"maps"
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
		if prev, es := parse("approved", []byte(old.Snapshot), Options{AllowInsecureLocalRelay: true, approved: true}); len(es) == 0 && prev != nil {
			diffFiles(&d, prev, m.File)
		} else if old.Snapshot != string(m.File.Canonical()) {
			d.Fields = append(d.Fields, Change{Field: "ostiofile", Old: old.Snapshot, New: string(m.File.Canonical())})
		}
	}

	if len(old.FileHashes) > 0 {
		d.Fields = append(d.Fields, Change{Field: "load", Old: strings.Join(slices.Sorted(maps.Keys(old.FileHashes)), ", ")})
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
	return "sessions=[" + joinList(r.Sessions) + "] per_hour=" + strconv.Itoa(r.PerHour)
}
