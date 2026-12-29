// Package peers is the hub folder's location and the agents we can reach: reach.json, written by the hub and
// read by ASK (design 8.2).
package peers

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
)

// Reach is one agent's hub we can ask. URL is its door, with no trailing slash; Key is what it gave us.
type Reach struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Key  string `json:"key"`
	// HubKey is the public key of that hub, and SessionKey what we say to be let in to its sessions. Both are empty for
	// a connection made with an Ostio before 0.4, which has no sessions.
	HubKey     string `json:"hub_key,omitempty"`
	SessionKey string `json:"session_key,omitempty"`
	// Project is the local Ostiofile project_id scoping this peer; empty means a legacy global connection.
	Project string `json:"project,omitempty"`
	// Relay is the blind relay origin; when non-empty, sealed requests route via <Relay>/relay/v1/send/<HubKey>.
	Relay string `json:"relay,omitempty"`
}

type scopeKey struct {
	project, name string
}

func keyOf(r Reach) scopeKey { return scopeKey{project: r.Project, name: r.Name} }

// Dir is the hub folder: OSTIO_HUB_DIR, else ~/.ostio/hub. It is absolute and need not exist.
func Dir() (string, error) {
	if d := os.Getenv("OSTIO_HUB_DIR"); d != "" {
		return filepath.Abs(d)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ostio", "hub"), nil
}

// read is reach.json by (project, name). Only a missing file is empty: a damaged one must not be written over.
func read(dir string) (map[scopeKey]Reach, error) {
	path := filepath.Join(dir, "reach.json")
	m := map[scopeKey]Reach{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	var list []Reach
	if err == nil {
		err = json.Unmarshal(b, &list)
	}
	if err != nil {
		return nil, errs.New("internal_error", path+" cannot be read: "+err.Error(), "repair "+path+", or delete it and connect again: ostio hub")
	}
	for _, r := range list {
		m[keyOf(r)] = r
	}
	return m, nil
}

func sorted(m map[scopeKey]Reach) []Reach {
	return slices.SortedFunc(maps.Values(m), func(a, b Reach) int {
		if c := strings.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// List is every entry, sorted by (project, name).
func List(dir string) ([]Reach, error) {
	m, err := read(dir)
	return sorted(m), err
}

// ListActive returns all legacy global peers (Project == "") plus peers scoped to activeProject when non-empty.
func ListActive(dir, activeProject string) ([]Reach, error) {
	m, err := read(dir)
	if err != nil {
		return nil, err
	}
	var out []Reach
	for _, r := range sorted(m) {
		if r.Project == "" || (activeProject != "" && r.Project == activeProject) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Put adds r, or replaces the entry of its (project, name).
func Put(dir string, r Reach) error {
	return change(dir, func(m map[scopeKey]Reach) { m[keyOf(r)] = r })
}

// Drop removes the legacy global entry of name, if there is one.
func Drop(dir, name string) error {
	return DropProject(dir, "", name)
}

// DropProject removes the entry of (project, name), if there is one.
func DropProject(dir, project, name string) error {
	return change(dir, func(m map[scopeKey]Reach) { delete(m, scopeKey{project: project, name: name}) })
}

// change rewrites reach.json under reach.lock: the hub and commands may write at the same time.
func change(dir string, f func(map[scopeKey]Reach)) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "reach.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // which also releases the lock
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		ok, err := disk.TryLock(lock)
		if err != nil {
			return err
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return errs.New("internal_error", "reach.json is locked by another process", "wait and try again")
		}
	}
	defer disk.Unlock(lock)
	m, err := read(dir)
	if err != nil {
		return err
	}
	f(m)
	b, err := json.Marshal(sorted(m))
	if err != nil {
		return err
	}
	return disk.Replace(filepath.Join(dir, "reach.json"), b, 0o600)
}

// Find is the legacy global entry of name, read afresh: the hub may have changed it.
func Find(dir, name string) (Reach, *errs.Error) {
	return FindProject(dir, "", name)
}

// FindProject is the entry of (project, name), read afresh without leaking across projects.
func FindProject(dir, project, name string) (Reach, *errs.Error) {
	m, err := read(dir)
	if err != nil {
		var e *errs.Error
		errors.As(err, &e) // read returns no other kind
		return Reach{}, e
	}
	r, ok := m[scopeKey{project: project, name: name}]
	if !ok {
		fix := "connect to it in the hub: ostio hub"
		if project != "" {
			fix = "pair with this teammate for this project: ostio pair"
		}
		return Reach{}, errs.New("unknown_peer", "no connection is named "+strconv.Quote(name), fix)
	}
	return r, nil
}

// Split reads "name/agent/action": exactly three snake_case parts.
func Split(target string) (peer, agent, action string, ok bool) {
	p := strings.Split(target, "/")
	if len(p) != 3 || slices.ContainsFunc(p, func(s string) bool { return !errs.Snake.MatchString(s) }) {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

// BadTarget is the error for a target of ASK that is neither a web address nor three parts. The checker and the
// runtime share it.
func BadTarget(target string) *errs.Error {
	return errs.New("validation_error", "cannot use "+strconv.Quote(target)+" as an agent's address",
		`write "name/agent/action" for an agent the hub is connected to, or a full URL such as "https://agent.example.com"`)
}
