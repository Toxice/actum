// Package hub runs the user's agents for others. This file is the book of who may reach them: invites, requests
// that wait for the user's yes, and connections with their limits (design 6).
package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
)

const (
	inviteLife  = 24 * time.Hour
	requestLife = 7 * 24 * time.Hour
	perHour     = 60
)

// Connection is someone who may reach us. KeyHash is all we keep of their key.
type Connection struct {
	Name    string    `json:"name"`
	KeyHash string    `json:"key_hash"`
	Address string    `json:"address,omitempty"`
	Other   bool      `json:"other,omitempty"` // not an Ostio hub
	Allowed []string  `json:"allowed"`         // "agent/action", sorted
	PerHour int       `json:"per_hour"`
	Paused  bool      `json:"paused,omitempty"`
	Since   time.Time `json:"since"`

	// both are empty for a connection of before 0.4 and for one that is not an Ostio hub: it has no sessions
	SessionHash string `json:"session_hash,omitempty"` // of the key for sessions
	HubKey      string `json:"hub_key,omitempty"`      // the public key of their hub

	// Project-scoped Ostiofile fields; all empty for legacy global connections.
	Project    string   `json:"project,omitempty"`
	Role       string   `json:"role,omitempty"`
	Denied     []string `json:"denied,omitempty"`
	MaxPerHour int      `json:"max_per_hour,omitempty"`
}

// Request is an invite that was used and waits for the user. State: waiting, confirmed, refused.
type Request struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SaidName   string    `json:"said_name,omitempty"`
	Address    string    `json:"address,omitempty"`
	KeyHash    string    `json:"key_hash"`
	WaitHash   string    `json:"wait_hash,omitempty"`
	BackInvite string    `json:"back_invite,omitempty"` // a code for their hub, so readable until answered
	State      string    `json:"state"`
	Asked      time.Time `json:"asked"`

	SessionHash string `json:"session_hash,omitempty"`
	HubKey      string `json:"hub_key,omitempty"`
	Check       string `json:"check,omitempty"` // the code that both people see
}

type invite struct {
	Name     string    `json:"name"`
	CodeHash string    `json:"code_hash"`
	Made     time.Time `json:"made"`
	Back     bool      `json:"back,omitempty"`  // sent along by Connect, not a link the user made
	Moved    bool      `json:"moved,omitempty"` // for a connection, to a changed address: see InviteMoved
}

// state is what hub.json holds.
type state struct {
	Invites     []invite     `json:"invites"`
	Requests    []Request    `json:"requests"`
	Connections []Connection `json:"connections"`
	Files       []string     `json:"files,omitempty"` // the .act files of the hub
}

// Book is hub.json and the calls of the last hour. It is safe for concurrent use.
type Book struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
	s    state
	// shortcut: counts are in memory and start again with the hub; store them if a restart must not reset limits.
	calls map[string][]time.Time
}

// OpenBook reads dir/hub.json. Only a missing file is an empty book: a damaged one must not be written over.
func OpenBook(dir string, now func() time.Time) (*Book, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := &Book{path: filepath.Join(dir, "hub.json"), now: now, calls: map[string][]time.Time{}}
	data, err := os.ReadFile(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	var s *state
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err == nil && s == nil {
		err = errors.New("it holds null")
	}
	if err != nil {
		return nil, errs.New("internal_error", b.path+" cannot be read: "+err.Error(), "repair "+b.path+", or delete it and connect again")
	}
	b.s = *s
	return b, nil
}

// change applies f to a copy of the state, without what has expired, and keeps the copy only once it is saved.
func (b *Book) change(f func(s *state, now time.Time) *errs.Error) *errs.Error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	s := state{slices.Clone(b.s.Invites), slices.Clone(b.s.Requests), slices.Clone(b.s.Connections), slices.Clone(b.s.Files)}
	for i := range s.Connections {
		s.Connections[i] = s.Connections[i].clone()
	}
	s.Invites = slices.DeleteFunc(s.Invites, func(i invite) bool { return now.Sub(i.Made) > inviteLife })
	s.Requests = slices.DeleteFunc(s.Requests, func(r Request) bool { return r.old(now) })
	if e := f(&s, now); e != nil {
		return e
	}
	data, err := json.Marshal(s)
	if err == nil {
		err = disk.Replace(b.path, data, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", b.path+" cannot be saved: "+err.Error(), "check that its folder can be written, then try again")
	}
	b.s = s
	return nil
}

// Files is the .act files the hub had last time.
func (b *Book) Files() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.s.Files)
}

// SetFiles replaces that list.
func (b *Book) SetFiles(files []string) *errs.Error {
	return b.change(func(s *state, _ time.Time) *errs.Error {
		s.Files = slices.Clone(files)
		return nil
	})
}

func (c Connection) clone() Connection {
	c.Allowed = slices.Clone(c.Allowed)
	c.Denied = slices.Clone(c.Denied)
	return c
}

func (r Request) old(now time.Time) bool { return now.Sub(r.Asked) > requestLife }

func callKey(project, name string) string {
	if project == "" {
		return name
	}
	return project + "\x00" + name
}

func (s *state) connectionProject(project, name string) int {
	return slices.IndexFunc(s.Connections, func(c Connection) bool { return c.Project == project && c.Name == name })
}

func (s *state) connection(name string) int {
	return s.connectionProject("", name)
}

// free says whether no connection and no waiting request has the name.
func (s *state) free(name string) *errs.Error {
	if s.connection(name) < 0 && !slices.ContainsFunc(s.Requests, func(r Request) bool { return r.Name == name && r.State == "waiting" }) {
		return nil
	}
	return errs.New("duplicate_name", "the name "+strconv.Quote(name)+" is in use", "choose another name, or remove that connection first")
}

func (s *state) dropInvites(name string) {
	s.Invites = slices.DeleteFunc(s.Invites, func(i invite) bool { return i.Name == name })
}

// token is 256 random bits, URL-safe.
func token() string {
	var b [32]byte
	rand.Read(b[:]) // never fails
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

var (
	notWord = regexp.MustCompile(`[^a-z0-9]+`)
	hexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ourCode = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	dnsName = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
)

func goodName(s string) bool {
	return len(s) <= 40 && s != "local" && s != "outside" && errs.Snake.MatchString(s)
}

// CheckName refuses what ASK could not target: a connection's name is snake_case, at most 40 long, never "local" or
// "outside", which `caller` already means.
func CheckName(name string) *errs.Error {
	if goodName(name) {
		return nil
	}
	example := strings.Trim(notWord.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if !goodName(example) {
		example = "dana_cohen"
	}
	return errs.New("bad_name", strconv.Quote(name)+" cannot name a connection",
		`use small letters, digits and single "_", at most 40, not "local" or "outside", for example `+example)
}

// Invite makes a code that works once, for 24 hours. It replaces an unused one of the same name.
func (b *Book) Invite(name string) (code string, err *errs.Error) { return b.invite(name, false) }

// InviteBack is Invite for a code that Connect sends along. A link the user made for name stays usable next to it.
func (b *Book) InviteBack(name string) (code string, err *errs.Error) { return b.invite(name, true) }

func (b *Book) invite(name string, back bool) (code string, err *errs.Error) {
	if e := CheckName(name); e != nil {
		return "", e
	}
	code = token()
	if e := b.change(func(s *state, now time.Time) *errs.Error {
		if e := s.free(name); e != nil {
			return e
		}
		s.Invites = slices.DeleteFunc(s.Invites, func(i invite) bool { return i.Name == name && i.Back == back })
		s.Invites = append(s.Invites, invite{Name: name, CodeHash: hash(code), Made: now, Back: back})
		return nil
	}); e != nil {
		return "", e
	}
	return code, nil
}

// checkAddress is "" or scheme://host[:port]: https, or http on this computer.
func checkAddress(address string) (string, *errs.Error) {
	if address == "" {
		return "", nil
	}
	bad := errs.New("validation_error", "the address is not usable", `send "https://host" or "https://host:port", at most 300 characters, or nothing`)
	u, err := url.Parse(address)
	if err != nil || utf8.RuneCountInString(address) > 300 || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(address, "#") || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return "", bad
	}
	host, ip := u.Hostname(), net.ParseIP(u.Hostname())
	if ip == nil && !dnsName.MatchString(host) {
		return "", bad
	}
	if p := u.Port(); p != "" {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			return "", bad
		}
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(host)) {
		return "", bad
	}
	return u.Scheme + "://" + u.Host, nil
}

// Ask uses an invite up and files a request. The form is checked first, so a bad form says nothing about the code.
// ourHubKey and ourAddress are parts of the code that both people see.
func (b *Book) Ask(f joinForm, ourHubKey, ourAddress string) (id, wait string, err *errs.Error) {
	code, saidName, address, keyHash, backInvite := f.Invite, f.Name, f.Address, f.KeyHash, f.BackInvite
	// the name is shown in the app and in the terminal: no control or direction characters
	if !utf8.ValidString(saidName) || utf8.RuneCountInString(saidName) > 100 ||
		strings.ContainsFunc(saidName, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) {
		return "", "", errs.New("validation_error", "the name is not usable", "send plain text of at most 100 characters")
	}
	address, err = checkAddress(address)
	if err != nil {
		return "", "", err
	}
	if !hexHash.MatchString(keyHash) {
		return "", "", errs.New("validation_error", "the key fingerprint is not usable", "send the SHA-256 of the key as 64 lower-case hex characters")
	}
	if !hexHash.MatchString(f.SessionHash) || f.SessionHash == keyHash || !seal.ValidPublic(f.HubKey) {
		return "", "", errs.New("validation_error", "the keys for sessions are not usable", "send session_hash, of a key of its own, and hub_key")
	}
	if backInvite != "" && !ourCode.MatchString(backInvite) {
		return "", "", errs.New("validation_error", "the invite sent back is not usable", "send the code of an Ostio invite, or nothing")
	}
	id, wait = token(), token()
	if e := b.change(func(s *state, now time.Time) *errs.Error {
		found, h := -1, hash(code)
		for i, inv := range s.Invites {
			if !inv.Moved && same(inv.CodeHash, h) {
				found = i
			}
		}
		if found < 0 {
			return errs.New("bad_invite", "this invite cannot be used", "ask for a new invite")
		}
		if slices.ContainsFunc(s.Connections, func(c Connection) bool { return c.KeyHash == keyHash || c.SessionHash == f.SessionHash }) ||
			slices.ContainsFunc(s.Requests, func(r Request) bool {
				return (r.KeyHash == keyHash || r.SessionHash == f.SessionHash) && r.State == "waiting"
			}) {
			return errs.New("validation_error", "this key is already in use", "make a new key and ask again")
		}
		s.Requests = append(s.Requests, Request{ID: id, Name: s.Invites[found].Name, SaidName: saidName, Address: address,
			KeyHash: keyHash, WaitHash: hash(wait), BackInvite: backInvite, State: "waiting", Asked: now,
			SessionHash: f.SessionHash, HubKey: f.HubKey, Check: checkCode(ourAddress, ourHubKey, h, keyHash, f.SessionHash, f.HubKey)})
		s.dropInvites(s.Invites[found].Name) // all of them, or another would make a second connection of this name
		return nil
	}); e != nil {
		return "", "", e
	}
	return id, wait, nil
}

// Status is the state of a request, for whoever holds its waiting code.
func (b *Book) Status(id, wait string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now, h := b.now(), hash(wait)
	for _, r := range b.s.Requests {
		if r.ID == id && same(r.WaitHash, h) && !r.old(now) {
			return r.State, true
		}
	}
	return "", false
}

// answer ends a waiting request as to, after f has done its part.
func (b *Book) answer(id, to string, f func(s *state, r Request, now time.Time)) *errs.Error {
	return b.change(func(s *state, now time.Time) *errs.Error {
		i := slices.IndexFunc(s.Requests, func(r Request) bool { return r.ID == id && r.State == "waiting" })
		if i < 0 {
			return errs.New("not_found", "no request with this id is waiting", "reload the list of requests")
		}
		f(s, s.Requests[i], now)
		s.Requests[i].State, s.Requests[i].BackInvite = to, ""
		return nil
	})
}

// ticks is allowed as it is stored: "agent/action", sorted, without repeats.
func ticks(allowed []string) ([]string, *errs.Error) {
	for _, a := range allowed {
		agent, action, _ := strings.Cut(a, "/")
		if !errs.Snake.MatchString(agent) || !errs.Snake.MatchString(action) {
			return nil, errs.New("validation_error", strconv.Quote(a)+" is not an action", `write "agent/action", for example "cook/plan_meals"`)
		}
	}
	out := append([]string{}, allowed...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

func checkLimit(n int) *errs.Error {
	if n >= 1 && n <= 10000 {
		return nil
	}
	return errs.New("validation_error", "the limit cannot be "+strconv.Itoa(n)+" calls an hour", "choose 1 to 10000")
}

// Confirm makes a waiting request a connection. A limit of 0 means 60.
func (b *Book) Confirm(id string, allowed []string, limit int) (Connection, *errs.Error) {
	if limit == 0 {
		limit = perHour
	}
	if e := checkLimit(limit); e != nil {
		return Connection{}, e
	}
	allowed, e := ticks(allowed)
	if e != nil {
		return Connection{}, e
	}
	var c Connection
	if e := b.answer(id, "confirmed", func(s *state, r Request, now time.Time) {
		c = Connection{Name: r.Name, KeyHash: r.KeyHash, Address: r.Address, Allowed: allowed, PerHour: limit, Since: now,
			SessionHash: r.SessionHash, HubKey: r.HubKey}
		s.Connections = append(s.Connections, c)
	}); e != nil {
		return Connection{}, e
	}
	return c.clone(), nil
}

// Refuse ends a waiting request.
func (b *Book) Refuse(id string) *errs.Error {
	return b.answer(id, "refused", func(*state, Request, time.Time) {})
}

// AddOther connects an agent that is not an Ostio hub. The key is given out here and never again.
func (b *Book) AddOther(name string) (key string, err *errs.Error) {
	if e := CheckName(name); e != nil {
		return "", e
	}
	key = token()
	if e := b.change(func(s *state, now time.Time) *errs.Error {
		if e := s.free(name); e != nil {
			return e
		}
		s.dropInvites(name) // or its use would make a second connection of this name
		s.Connections = append(s.Connections, Connection{Name: name, KeyHash: hash(key), Other: true, Allowed: []string{}, PerHour: perHour, Since: now})
		return nil
	}); e != nil {
		return "", e
	}
	return key, nil
}

func unknown(name string) *errs.Error {
	return errs.New("not_found", "no connection is named "+strconv.Quote(name), "reload the list of connections")
}

// Update changes what is given and leaves the rest.
func (b *Book) Update(name string, allowed *[]string, limit *int, paused *bool) *errs.Error {
	return b.change(func(s *state, _ time.Time) *errs.Error {
		i := s.connection(name)
		if i < 0 {
			return unknown(name)
		}
		c := &s.Connections[i]
		if allowed != nil {
			a, e := ticks(*allowed)
			if e != nil {
				return e
			}
			c.Allowed = a
		}
		if limit != nil {
			if e := checkLimit(*limit); e != nil {
				return e
			}
			c.PerHour = *limit
		}
		if paused != nil {
			c.Paused = *paused
		}
		return nil
	})
}

// Remove deletes a connection and with it the fingerprint of its key.
func (b *Book) Remove(name string) *errs.Error {
	e := b.change(func(s *state, _ time.Time) *errs.Error {
		i := s.connection(name)
		if i < 0 {
			return unknown(name)
		}
		s.Connections = slices.Delete(s.Connections, i, i+1)
		s.dropInvites(name) // a new link for a changed address
		return nil
	})
	if e == nil {
		b.mu.Lock()
		delete(b.calls, name)
		b.mu.Unlock()
	}
	return e
}

// Who is the connection that holds key, unless it is paused.
func (b *Book) Who(key string) (Connection, bool) {
	return b.who(key, func(c Connection) string { return c.KeyHash })
}

// WhoSession is Who for the key that opens the sessions, which goes in envelopes only.
func (b *Book) WhoSession(key string) (Connection, bool) {
	return b.who(key, func(c Connection) string { return c.SessionHash })
}

func (b *Book) who(key string, hashOf func(Connection) string) (Connection, bool) {
	if key == "" { // someone could send the fingerprint of "" and open their connection to callers with no key
		return Connection{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	found, h := -1, hash(key)
	for i, c := range b.s.Connections {
		if same(hashOf(c), h) {
			found = i
		}
	}
	if found < 0 || b.s.Connections[found].Paused {
		return Connection{}, false
	}
	return b.s.Connections[found].clone(), true
}

// recent drops the calls of name that are an hour old and returns the rest. The caller holds mu.
func (b *Book) recent(name string, now time.Time) []time.Time {
	t := slices.DeleteFunc(b.calls[name], func(at time.Time) bool { return now.Sub(at) >= time.Hour })
	b.calls[name] = t
	return t
}

// Take counts one call of a legacy global connection. When the hour is full, retry says how long until a call is free.
func (b *Book) Take(name string) (left int, retry time.Duration, ok bool) {
	return b.TakeProject("", name)
}

// TakeProject counts one call of (project, name).
func (b *Book) TakeProject(project, name string) (left int, retry time.Duration, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.s.connectionProject(project, name)
	if i < 0 || b.s.Connections[i].Paused {
		return 0, 0, false
	}
	now, limit := b.now(), b.s.Connections[i].PerHour
	ck := callKey(project, name)
	t := b.recent(ck, now)
	if len(t) >= limit {
		if limit > 0 && len(t) > 0 {
			retry = t[len(t)-limit].Add(time.Hour).Sub(now)
		}
		return 0, retry, false
	}
	b.calls[ck] = append(t, now)
	return limit - len(t) - 1, 0, true
}

// GiveBack returns the call that Take counted last, for one that ran nothing.
func (b *Book) GiveBack(name string) {
	b.GiveBackProject("", name)
}

// GiveBackProject returns the call that TakeProject counted last.
func (b *Book) GiveBackProject(project, name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ck := callKey(project, name)
	if t := b.calls[ck]; len(t) > 0 {
		b.calls[ck] = t[:len(t)-1]
	}
}

// Forget drops the ticks for actions of agent that it no longer offers on legacy global connections.
// It never removes Allowed entries for Ostiofile projects.
func (b *Book) Forget(agent string, stillOffered []string) *errs.Error {
	return b.ForgetFor("", agent, stillOffered)
}

// ForgetFor drops the ticks for actions of agent that it no longer offers, scoped strictly to project.
func (b *Book) ForgetFor(project, agent string, stillOffered []string) *errs.Error {
	gone := func(a string) bool {
		of, action, _ := strings.Cut(a, "/")
		return of == agent && !slices.Contains(stillOffered, action)
	}
	b.mu.Lock()
	ticked := slices.ContainsFunc(b.s.Connections, func(c Connection) bool {
		return c.Project == project && slices.ContainsFunc(c.Allowed, gone)
	})
	b.mu.Unlock()
	if !ticked {
		return nil
	}
	return b.change(func(s *state, _ time.Time) *errs.Error {
		for i := range s.Connections {
			if s.Connections[i].Project == project {
				s.Connections[i].Allowed = slices.DeleteFunc(s.Connections[i].Allowed, gone)
			}
		}
		return nil
	})
}

// AddProjectConnection records a newly paired project-scoped connection atomically.
func (b *Book) AddProjectConnection(c Connection) *errs.Error {
	if c.Project == "" {
		return errs.New("validation_error", "project connection requires a project id", "pair inside an active Ostiofile project")
	}
	if e := CheckName(c.Name); e != nil {
		return e
	}
	if !hexHash.MatchString(c.KeyHash) {
		return errs.New("validation_error", "the key fingerprint is not usable", "generate a 256-bit action key")
	}
	if c.SessionHash != "" && (!hexHash.MatchString(c.SessionHash) || c.SessionHash == c.KeyHash) {
		return errs.New("validation_error", "the session key fingerprint is not usable", "generate a distinct 256-bit session key")
	}
	if c.HubKey != "" && !seal.ValidPublic(c.HubKey) {
		return errs.New("validation_error", "the peer hub_key is not valid", "use a valid 43-character X25519 public key")
	}
	if c.PerHour == 0 {
		c.PerHour = perHour
	}
	if e := checkLimit(c.PerHour); e != nil {
		return e
	}
	allowed, e := ticks(c.Allowed)
	if e != nil {
		return e
	}
	denied, e := ticks(c.Denied)
	if e != nil {
		return e
	}
	c.Allowed, c.Denied = allowed, denied
	return b.change(func(s *state, now time.Time) *errs.Error {
		if s.connectionProject(c.Project, c.Name) >= 0 {
			return errs.New("duplicate_name", "the name "+strconv.Quote(c.Name)+" is already paired in this project", "choose another --as name, or run ostio unpair "+c.Name+" first")
		}
		if slices.ContainsFunc(s.Connections, func(x Connection) bool {
			return x.KeyHash == c.KeyHash || (c.SessionHash != "" && x.SessionHash == c.SessionHash)
		}) {
			return errs.New("validation_error", "this key is already in use", "generate fresh keys and pair again")
		}
		if c.Since.IsZero() {
			c.Since = now
		}
		s.Connections = append(s.Connections, c.clone())
		return nil
	})
}

// RemoveProject deletes the connection scoped to (project, name).
func (b *Book) RemoveProject(project, name string) *errs.Error {
	e := b.change(func(s *state, _ time.Time) *errs.Error {
		i := s.connectionProject(project, name)
		if i < 0 {
			return unknown(name)
		}
		s.Connections = slices.Delete(s.Connections, i, i+1)
		return nil
	})
	if e == nil {
		b.mu.Lock()
		delete(b.calls, callKey(project, name))
		b.mu.Unlock()
	}
	return e
}

// UpdateProject changes a project-scoped connection and records local human downgrades in Denied / MaxPerHour
// so subsequent SyncRole calls preserve them.
func (b *Book) UpdateProject(project, name string, allowed *[]string, limit *int, paused *bool) *errs.Error {
	return b.change(func(s *state, _ time.Time) *errs.Error {
		i := s.connectionProject(project, name)
		if i < 0 {
			return unknown(name)
		}
		c := &s.Connections[i]
		if allowed != nil {
			a, e := ticks(*allowed)
			if e != nil {
				return e
			}
			// Track locally denied actions (dropped from previous Allowed) and clear re-enabled ones.
			denied := slices.Clone(c.Denied)
			for _, prev := range c.Allowed {
				if !slices.Contains(a, prev) && !slices.Contains(denied, prev) {
					denied = append(denied, prev)
				}
			}
			denied = slices.DeleteFunc(denied, func(x string) bool { return slices.Contains(a, x) })
			slices.Sort(denied)
			c.Denied = slices.Compact(denied)
			c.Allowed = a
		}
		if limit != nil {
			if e := checkLimit(*limit); e != nil {
				return e
			}
			c.PerHour = *limit
			c.MaxPerHour = *limit
		}
		if paused != nil {
			c.Paused = *paused
		}
		return nil
	})
}

// SyncRole propagates an approved Ostiofile role definition to all paired peers in project bound to role,
// while strictly preserving each peer's local Denied actions and MaxPerHour cap.
func (b *Book) SyncRole(project, role string, roleAllow []string, rolePerHour int) ([]string, *errs.Error) {
	if project == "" || role == "" {
		return nil, nil
	}
	if rolePerHour == 0 {
		rolePerHour = perHour
	}
	if e := checkLimit(rolePerHour); e != nil {
		return nil, e
	}
	base, e := ticks(roleAllow)
	if e != nil {
		return nil, e
	}
	var affected []string
	err := b.change(func(s *state, _ time.Time) *errs.Error {
		for i := range s.Connections {
			c := &s.Connections[i]
			if c.Project != project || c.Role != role {
				continue
			}
			effAllow := make([]string, 0, len(base))
			for _, a := range base {
				if !slices.Contains(c.Denied, a) {
					effAllow = append(effAllow, a)
				}
			}
			effLimit := rolePerHour
			if c.MaxPerHour > 0 && c.MaxPerHour < effLimit {
				effLimit = c.MaxPerHour
			}
			c.Allowed = effAllow
			c.PerHour = effLimit
			affected = append(affected, c.Name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(affected)
	return affected, nil
}

// ConnectionsFor returns clones of all connections belonging to project ("" for legacy global connections).
func (b *Book) ConnectionsFor(project string) []Connection {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Connection
	for _, c := range b.s.Connections {
		if c.Project == project {
			out = append(out, c.clone())
		}
	}
	return out
}

// Snapshot is what the app shows: copies, without the waiting codes' hashes, and each name's calls of the last hour.
func (b *Book) Snapshot() (conns []Connection, requests []Request, used map[string]int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	used = map[string]int{}
	for _, c := range b.s.Connections {
		conns = append(conns, c.clone())
		used[c.Name] = len(b.recent(c.Name, now))
	}
	for _, r := range b.s.Requests {
		if !r.old(now) {
			r.WaitHash = ""
			requests = append(requests, r)
		}
	}
	return conns, requests, used
}
