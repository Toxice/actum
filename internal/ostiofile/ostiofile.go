// Package ostiofile parses, validates, resolves and fingerprints an Ostiofile, the declarative shape of a project
// that teammates share through Ostio, and records a person's approval of it. An Ostiofile never holds keys,
// secrets or peers: trust lives only in ~/.ostio/hub/.
package ostiofile

import "github.com/toxice/ostio-cli/internal/errs"

const (
	Version        = 1        // the only schema version this build reads
	MaxSize        = 64 << 10 // largest Ostiofile read, in bytes
	ModeRelay      = "relay"
	ModeDirect     = "direct"
	DefaultPerHour = 60
)

// File is a parsed, statically valid Ostiofile. Parse fills Transport.Mode, normalises Relay and URL to their
// lowercase origin and Load to clean slash paths, and gives every Role its PerHour.
type File struct {
	Project   Project
	Transport Transport
	Load      []string // relative, slash-separated, cleaned
	Slots     []Slot
	Roles     []Role
}

// Project names the project for people and for the pairing check code.
type Project struct{ Name, Description string }

// Transport is how paired hubs reach each other: through a blind relay, or a direct door URL.
type Transport struct{ Mode, Relay, URL string }

// Slot is a session name that roles may let a teammate reach.
type Slot struct{ Name, Description string }

// Role is a named permission set a person assigns to a paired teammate.
type Role struct {
	Name     string
	Allow    []string // "agent/action", each named in full: no wildcards
	Sessions []string // slot names
	PerHour  int      // 1..3600
}

// Options are the caller's switches; the zero value is the strict production setting.
type Options struct {
	AllowInsecureLocalRelay bool // permits http://127.0.0.1, http://[::1] and http://localhost for tests and local use
}

// Parse reads src and applies every rule that needs no filesystem: version, unknown and forbidden keys, names,
// URL rules, key and link patterns, wildcards, path syntax, per_hour range and slot references. It collects every
// error; the File is nil when there is any.
func Parse(name string, src []byte, opt Options) (*File, []*errs.Error) {
	return parse(name, src, opt)
}

// Canonical is the normal text of f: fixed block order, mode written, slots, roles and lists sorted, no comments.
// Parse(Canonical()) gives f back. The digest is taken over it and approvals keep it as their snapshot.
func (f *File) Canonical() []byte {
	return canonical(f)
}
