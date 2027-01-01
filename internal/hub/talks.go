// The store of the sessions that agents share, and of what they say to each other (sessions design 5 and 6).
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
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
	"github.com/toxice/ostio-cli/internal/files"
)

const (
	maxText = 16 << 10
	// Windows ends a command line at 32767 characters, and agy gets the text as an argument
	maxPushText  = 28000 // a message for a session that is pushed to
	maxPushLine  = 30000 // the frame of one push stays under it
	maxWaiting   = 200
	beforePause  = 20
	talkLife     = 7 * 24 * time.Hour // of a message, and of a session that is away
	refusedLife  = 24 * time.Hour
	waitGrace    = 30 * time.Second
	workLife     = 30 * time.Minute
	maxTries     = 3 // of one message: pushes that fail, or wakes that no read follows
	leaseTTL     = 5 * time.Second
	pushLeaseTTL = 60 * time.Second
)

// knownAgents maps canonical session-ID prefixes to their trusted display names.
var knownAgents = map[string]string{
	"claude":      "Claude Code",
	"antigravity": "Antigravity",
	"codex":       "Codex CLI",
	"gemini":      "Gemini CLI",
	"opencode":    "OpenCode",
	"cursor":      "Cursor",
	"windsurf":    "Windsurf",
	"acp":         "ACP",
	"tmux":        "tmux",
}

// KnownAgentPrefix reports whether prefix is a recognized session-ID harness prefix.
func KnownAgentPrefix(prefix string) bool {
	_, ok := knownAgents[prefix]
	return ok
}

// KnownAgentName reports whether display is a trusted canonical harness display name.
func KnownAgentName(display string) bool {
	for _, name := range knownAgents {
		if name == display {
			return true
		}
	}
	return false
}

// Session is an agent's session that its user shared.
type Session struct {
	ID     string    `json:"id"`    // "<harness>:<session id>"
	Agent  string    `json:"agent"` // canonical display name, e.g. "Claude Code", "Codex CLI", "tmux"
	Name   string    `json:"name"`
	Folder string    `json:"folder"`
	Status string    `json:"status"` // working, idle, away
	Asks   bool      `json:"asks"`   // every message to it waits: it can act without asking the user
	Blind  bool      `json:"blind"`  // we cannot tell whether it does (Antigravity)
	Seen   time.Time `json:"seen"`
	Push   *Push     `json:"-"`                // how the hub writes to it; nil for Claude Code, which waits. Stored, never shown
	People []string  `json:"people,omitempty"` // the persons who may reach it
	// Terminal is the id that the desktop app gave the terminal in which the session runs; "" outside it
	Terminal string `json:"terminal,omitempty"`
}

// Message is one text in a conversation. State: held, waiting, read, refused, sent (the other hub has it).
type Message struct {
	ID          string          `json:"id"`
	From        string          `json:"from"` // a session's name, or "" for the user
	Text        string          `json:"text"`
	At          time.Time       `json:"at"`
	State       string          `json:"state"`
	ReadAt      *time.Time      `json:"read_at,omitempty"`     // when the last receiver had it; nil before that, and for messages read by an older hub
	Person      bool            `json:"person,omitempty"`      // written by the other user, not by their agent
	Attachments []files.FileRef `json:"attachments,omitempty"` // compact file pointers (no raw payloads)
}

// Talk is the conversation of two sessions. State: asked, open, refused, paused.
type Talk struct {
	ID            string     `json:"id"`
	A             string     `json:"a"` // names of the two sessions; A wrote first
	B             string     `json:"b"`
	State         string     `json:"state"`
	EachTime      bool       `json:"each_time"`
	Allowed       bool       `json:"allowed"`                   // always there, so that a screen knows that this hub can take it back
	AllowedAt     *time.Time `json:"allowed_at,omitempty"`      // nil also where an older hub got the yes
	Stopped       bool       `json:"stopped"`                   // paused by the user, not by the count
	AfterTurnOnly bool       `json:"after_turn_only,omitempty"` // when true, mid-task step hooks skip this talk
	Hour          int        `json:"hour"`                      // messages in the last hour
	Messages      []Message  `json:"messages"`
}

// ClaimResult is what a single-taker Claim hands to one hook or push at a time.
type ClaimResult struct {
	Session  string            `json:"session,omitempty"`
	Messages []Message         `json:"messages"`
	Agents   map[string]string `json:"agents,omitempty"`
	Left     bool              `json:"left,omitempty"`
}

// Receipt says what became of a sent message. State: held, waiting, away, choose_transport, or cancelled.
type Receipt struct {
	Talk        string `json:"Talk"`
	Message     string `json:"Message"`
	State       string `json:"State"`
	PendingSend string `json:"pending_send,omitempty"`
}

// talk and letter are a Talk and a Message with what only the store needs.
type talk struct {
	ID            string    `json:"id"`
	A             string    `json:"a"`
	B             string    `json:"b"`
	State         string    `json:"state"`
	EachTime      bool      `json:"each_time"`
	Allowed       bool      `json:"allowed"`
	AllowedAt     time.Time `json:"allowed_at,omitzero"`       // of the yes; only good while Allowed, zero where an older hub got it
	Stopped       bool      `json:"stopped"`                   // the user paused it: what waits is not handed out. The automatic pause is not this
	AfterTurnOnly bool      `json:"after_turn_only,omitempty"` // when true, mid-task step hooks skip this talk
	Count         int       `json:"count"`                     // since the last Go on or message of the user
	Changed       time.Time `json:"changed"`
	Messages      []letter  `json:"messages"`
}

type letter struct {
	Message
	Left  []string `json:"left"`            // the names that still have to get it
	Their string   `json:"their,omitempty"` // the id it has in the other hub
}

type talkState struct {
	sessions []Session
	talks    []talk
	onHold   bool // the user holds everything: nothing is handed out to anyone
}

// talkFile is what talks.json holds.
type talkFile struct {
	Sessions []storedSession `json:"sessions"`
	Talks    []talk          `json:"talks"`
	Hold     bool            `json:"hold,omitempty"`
}

type storedSession struct {
	Session
	Push *Push `json:"push,omitempty"`
}

// tries counts how often the same message was tried. Memory only: a restart starts again.
type tries struct {
	message string
	n       int
}

// Talks is the store. Every change is saved before it is kept, as in Book.
type Talks struct {
	mu            sync.Mutex
	path          string
	now           func() time.Time
	push          func(context.Context, Push, string) error
	s             talkState
	waits         map[string]chan struct{}   // by session id: the one wait that is attached
	pushing, down map[string]bool            // by session id: a push runs; the last one failed
	failed, woke  map[string]tries           // by session id: of its oldest message that was pushed, its newest that woke it
	leases        map[string]time.Time       // by sessionID\x00msgID: active single-taker delivery lease expiry. Memory only
	remote        map[string][]RemoteSession // by person: theirs that we may reach. Not saved
	heard         map[string]time.Time       // by person: when their hub was last in touch; zero after it did not answer
	autoExpose    func(person string, s Session) bool
	ctx           context.Context // ends when Close is called
	stop          context.CancelFunc
	pushes        sync.WaitGroup
}

// SetAutoExpose installs a lock-free predicate reporting whether person may reach session s through an active
// Ostiofile project. Pass nil to clear auto-exposure (e.g., on UnmountProject).
func (t *Talks) SetAutoExpose(fn func(person string, s Session) bool) {
	t.mu.Lock()
	t.autoExpose = fn
	t.kick()
	t.mu.Unlock()
}

func (t *Talks) canReach(s Session, person string) bool {
	if slices.Contains(s.People, person) {
		return true
	}
	return t.autoExpose != nil && t.autoExpose(person, s)
}

// OpenTalks reads dir/talks.json; a damaged one is an error. push writes text to a session that has a Push; an error
// means that it is not there.
func OpenTalks(dir string, now func() time.Time, push func(context.Context, Push, string) error) (*Talks, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	t := &Talks{path: filepath.Join(dir, "talks.json"), now: now, push: push,
		waits: map[string]chan struct{}{}, pushing: map[string]bool{}, down: map[string]bool{},
		failed: map[string]tries{}, woke: map[string]tries{}, leases: map[string]time.Time{},
		remote: map[string][]RemoteSession{}, heard: map[string]time.Time{}}
	t.ctx, t.stop = context.WithCancel(context.Background())
	data, err := os.ReadFile(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	var f *talkFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err == nil && f == nil {
		err = errors.New("it holds null")
	}
	if err != nil {
		return nil, errs.New("internal_error", t.path+" cannot be read: "+err.Error(), "repair "+t.path+", or delete it and share the sessions again")
	}
	for _, s := range f.Sessions {
		s.Session.Push = s.Push
		if s.Status != "working" { // one in a turn must not be written to; workLife ends it
			s.Status = "away"
		}
		t.s.sessions = append(t.s.sessions, s.Session)
	}
	t.s.talks, t.s.onHold = f.Talks, f.Hold
	t.mu.Lock()
	defer t.mu.Unlock()
	t.kick()
	return t, nil
}

// Close ends all waits and pushes. It is safe to call twice.
func (t *Talks) Close() {
	t.mu.Lock()
	t.stop() // under the mutex, so that no push starts after it
	t.mu.Unlock()
	t.pushes.Wait()
}

// status is what s is now: a silent session is away although nothing said so.
func (t *Talks) status(s Session, now time.Time) string {
	switch {
	case s.Status == "working": // its hooks say so, whatever the pushes did
		if now.Sub(s.Seen) > workLife {
			return "away"
		}
	case t.failed[s.ID].n >= maxTries: // until it is shared again
		return "away"
	case s.Push == nil && t.waits[s.ID] == nil && now.Sub(s.Seen) > waitGrace:
		return "away"
	}
	return s.Status
}

// current is a copy of the state without what has expired.
func (t *Talks) current(now time.Time) talkState {
	s := talkState{sessions: slices.Clone(t.s.sessions), talks: slices.Clone(t.s.talks), onHold: t.s.onHold}
	var gone []string
	s.sessions = slices.DeleteFunc(s.sessions, func(x Session) bool {
		old := now.Sub(x.Seen) > talkLife && t.status(x, now) == "away"
		if old {
			gone = append(gone, x.Name)
		}
		return old
	})
	for i := range s.talks {
		k := &s.talks[i]
		k.Messages = slices.DeleteFunc(slices.Clone(k.Messages), func(m letter) bool { return now.Sub(m.At) > talkLife })
		for j := range k.Messages {
			k.Messages[j].Left = slices.Clone(k.Messages[j].Left)
			k.Messages[j].Attachments = slices.Clone(k.Messages[j].Attachments)
		}
	}
	s.talks = slices.DeleteFunc(s.talks, func(k talk) bool {
		return slices.Contains(gone, k.A) || slices.Contains(gone, k.B) || len(k.Messages) == 0 && now.Sub(k.Changed) > talkLife
	})
	return s
}

// unchanged is what f of change returns when there is nothing to keep.
var unchanged = &errs.Error{}

// change applies f to a copy of the state and keeps it only once it is saved. Then it wakes who has something to get.
func (t *Talks) change(f func(s *talkState, now time.Time) *errs.Error) *errs.Error {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.current(now)
	if e := f(&s, now); e == unchanged {
		return nil // nothing to save
	} else if e != nil {
		return e
	}
	out := talkFile{Sessions: []storedSession{}, Talks: s.talks, Hold: s.onHold}
	for _, x := range s.sessions {
		out.Sessions = append(out.Sessions, storedSession{x, x.Push})
	}
	data, err := json.Marshal(out)
	if err == nil {
		err = disk.Replace(t.path, data, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", t.path+" cannot be saved: "+err.Error(), "check that its folder can be written, then try again")
	}
	t.s = s
	t.kick()
	return nil
}

func leaseKey(sessionID, msgID string) string { return sessionID + "\x00" + msgID }

func (t *Talks) pruneLeases(now time.Time) {
	for k, exp := range t.leases {
		if !exp.After(now) {
			delete(t.leases, k)
		}
	}
}

func (t *Talks) isLeased(sessionID, msgID string, now time.Time) bool {
	exp, ok := t.leases[leaseKey(sessionID, msgID)]
	return ok && exp.After(now)
}

func (t *Talks) agentsMap(s talkState) map[string]string {
	agents := map[string]string{}
	for _, x := range s.sessions {
		agents[x.Name] = x.Agent
	}
	for person, theirs := range t.remote {
		for _, x := range theirs {
			agents[person+"/"+x.Name] = x.Agent
		}
	}
	return agents
}

// kick wakes every wait to look again and starts the pushes that are due. The mutex is held.
func (t *Talks) kick() {
	for _, c := range t.waits {
		wake(c)
	}
	if t.ctx.Err() != nil || t.push == nil {
		return
	}
	now := t.now()
	t.pruneLeases(now)
	for _, s := range t.s.sessions {
		if s.Push != nil && !t.pushing[s.ID] && !t.down[s.ID] && t.failed[s.ID].n < maxTries && t.status(s, now) != "working" {
			unleased := t.s.waitingFiltered(s.Name, t.autoExpose, func(_ talk, m letter) bool {
				return t.isLeased(s.ID, m.ID, now)
			})
			if len(unleased) > 0 {
				t.pushing[s.ID] = true
				t.pushes.Add(1)
				go t.pushTo(s.ID)
			}
		}
	}
}

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// pushTo writes what is waiting to the session, and ends: change starts it again when there is more.
func (t *Talks) pushTo(id string) {
	defer t.pushes.Done()
	t.mu.Lock()
	now := t.now()
	t.pruneLeases(now)
	i := t.s.session(id)
	var list []Message
	var s Session
	var agents map[string]string
	if i >= 0 {
		s = t.s.sessions[i]
		list = t.s.waitingFiltered(s.Name, t.autoExpose, func(_ talk, m letter) bool {
			return t.isLeased(id, m.ID, now)
		})
		agents = t.agentsMap(t.s)
	}
	if len(list) == 0 || s.Push == nil {
		delete(t.pushing, id) // under the same lock, or a message sent in between is not seen
		t.mu.Unlock()
		return
	}
	mark, n := newMark(), 1
	limit := s.Push.maxLine()
	for n < len(list) && (limit <= 0 || lineLength(Frame(s.Name, list[:n+1], agents, mark)) < limit) {
		n++
	}
	list = list[:n]
	leasedIDs := make([]string, len(list))
	exp := now.Add(pushLeaseTTL)
	for idx, m := range list {
		leasedIDs[idx] = m.ID
		t.leases[leaseKey(id, m.ID)] = exp
	}
	t.mu.Unlock()
	err := t.push(t.ctx, *s.Push, Frame(s.Name, list, agents, mark))
	// the change below kicks again, so the flags are settled inside it
	e := t.change(func(st *talkState, now time.Time) *errs.Error {
		delete(t.pushing, id)
		for _, mid := range leasedIDs {
			delete(t.leases, leaseKey(id, mid))
		}
		i := st.session(id)
		if i < 0 || err != nil && t.ctx.Err() != nil { // a push that arrived is recorded
			return nil
		}
		x := &st.sessions[i]
		if err != nil {
			if x.Push != nil && *x.Push == *s.Push { // else it was shared again meanwhile: try the new values
				t.down[id], x.Status = true, "away"
				f := t.failed[id]
				if f.message != list[0].ID {
					f = tries{message: list[0].ID}
				}
				f.n++
				t.failed[id] = f
			}
			return nil
		}
		delete(t.failed, id)
		if x.Status == "away" {
			x.Status = "idle"
		}
		x.Seen = now
		st.read(x.Name, leasedIDs, now)
		return nil
	})
	if e != nil { // not saved: without this mark the same text would be pushed again and again
		t.mu.Lock()
		t.down[id] = true
		delete(t.pushing, id)
		for _, mid := range leasedIDs {
			delete(t.leases, leaseKey(id, mid))
		}
		t.mu.Unlock()
	}
}

func (s *talkState) session(id string) int {
	return slices.IndexFunc(s.sessions, func(x Session) bool { return x.ID == id })
}

func (s *talkState) named(name string) int {
	return slices.IndexFunc(s.sessions, func(x Session) bool { return x.Name == name })
}

func (s *talkState) between(a, b string) int {
	return slices.IndexFunc(s.talks, func(k talk) bool { return k.A == a && k.B == b || k.A == b && k.B == a })
}

func (s *talkState) talk(id string) (*talk, *errs.Error) {
	i := slices.IndexFunc(s.talks, func(k talk) bool { return k.ID == id })
	if i < 0 {
		return nil, errs.New("validation_error", "there is no conversation with this id", "reload the list of conversations")
	}
	return &s.talks[i], nil
}

// waiting is what name has to get, oldest first. What a person sent is not given out while the session is not ticked
// for them (or auto-exposed via an active Ostiofile project).
func (s *talkState) waiting(name string, auto func(person string, x Session) bool) (list []Message) {
	return s.waitingFiltered(name, auto, nil)
}

func (s *talkState) waitingFiltered(name string, auto func(person string, x Session) bool, skip func(k talk, m letter) bool) (list []Message) {
	if s.onHold {
		return nil
	}
	var sess Session
	var found bool
	if i := s.named(name); i >= 0 {
		sess, found = s.sessions[i], true
	}
	for _, k := range s.talks {
		for _, m := range k.Messages {
			if person, _, far := strings.Cut(m.From, "/"); far {
				if !found || (!slices.Contains(sess.People, person) && (auto == nil || !auto(person, sess))) {
					continue
				}
			}
			if m.State == "waiting" && slices.Contains(m.Left, name) && (!k.Stopped || m.From == "") {
				if skip != nil && skip(k, m) {
					continue
				}
				list = append(list, m.Message)
			}
		}
	}
	slices.SortStableFunc(list, func(a, b Message) int { return a.At.Compare(b.At) })
	return list
}

// free: both sessions are this user's, and the user did not limit the conversation. Nobody has to allow its messages.
func (k *talk) free() bool { return !isFar(k.A) && !isFar(k.B) && k.Allowed && !k.EachTime }

// hold takes back the agents' messages that wait for name: the user has to allow them again.
func (s *talkState) hold(name string) {
	for i := range s.talks {
		if s.talks[i].free() {
			continue
		}
		for j := range s.talks[i].Messages {
			if m := &s.talks[i].Messages[j]; m.From != "" && m.State == "waiting" && slices.Contains(m.Left, name) {
				m.State = "held"
			}
		}
	}
}

// forgetYes makes the conversations of name wait for the user again. A refusal and the user's pause stay. Each gets a
// new id, so that a yes from a screen that showed the old one finds nothing.
func (s *talkState) forgetYes(name string) {
	s.hold(name)
	for i := range s.talks {
		if k := &s.talks[i]; (k.A == name || k.B == name) && k.State != "refused" && !k.free() {
			k.ID, k.Allowed, k.EachTime = token()[:16], false, false
			if k.State == "open" {
				k.State = "asked"
			}
		}
	}
}

// lineLength is what text takes on a Windows command line, where quotes and backslashes can be escaped.
func lineLength(text string) int {
	return len(text) + strings.Count(text, `"`) + strings.Count(text, `\`)
}

// fits refuses a text that could never be pushed to to, and would block everything behind it.
func fits(to Session, text string) *errs.Error {
	if to.Push == nil {
		return nil
	}
	limit := to.Push.maxLine()
	if limit <= 0 {
		return nil
	}
	maxBody := maxPushText
	if limit != maxPushLine && limit > 2000 {
		maxBody = limit - 2000
	}
	if lineLength(text) <= maxBody {
		return nil
	}
	who := to.Agent
	if who == "" {
		who = to.Push.driver()
	}
	return errs.New("validation_error", "the message is too long for "+who, "send it in two parts")
}

// read takes name off the waiting messages among ids.
func (s *talkState) read(name string, ids []string, now time.Time) {
	for i := range s.talks {
		for j := range s.talks[i].Messages {
			m := &s.talks[i].Messages[j]
			if m.State == "waiting" && slices.Contains(ids, m.ID) {
				m.Left = slices.DeleteFunc(m.Left, func(n string) bool { return n == name })
				if len(m.Left) == 0 {
					m.State, m.ReadAt = "read", &now
				}
			}
		}
	}
}

// room refuses one more message for a session that has too many to get. What a person sent who may not reach it
// is not given out, and takes no place.
func (s *talkState) room(name string) *errs.Error {
	return s.roomWith(name, nil)
}

func (s *talkState) roomWith(name string, auto func(person string, x Session) bool) *errs.Error {
	var sess Session
	var found bool
	if i := s.named(name); i >= 0 {
		sess, found = s.sessions[i], true
	}
	n := 0
	for _, k := range s.talks {
		for _, m := range k.Messages {
			if person, _, far := strings.Cut(m.From, "/"); far {
				if !found || (!slices.Contains(sess.People, person) && (auto == nil || !auto(person, sess))) {
					continue
				}
			}
			if (m.State == "held" || m.State == "waiting") && slices.Contains(m.Left, name) {
				n++
			}
		}
	}
	if n < maxWaiting {
		return nil
	}
	return errs.New("too_many_requests", strconv.Quote(name)+" already has "+strconv.Itoa(maxWaiting)+" messages to get", "wait until it has read some")
}

// rename moves the conversations of a session to its new name. Where both names talked with the same one, or with each
// other, the conversation of the old name is the one that goes.
func (s *talkState) rename(old, name string) {
	other := func(k talk, me string) string {
		if k.A == me {
			return k.B
		}
		return k.A
	}
	s.talks = slices.DeleteFunc(s.talks, func(k talk) bool {
		if k.A != name && k.B != name {
			return false
		}
		o := other(k, name)
		return o == old || s.between(old, o) >= 0
	})
	swap := func(n *string) {
		if *n == old {
			*n = name
		}
	}
	for i := range s.talks {
		k := &s.talks[i]
		swap(&k.A)
		swap(&k.B)
		for j := range k.Messages {
			m := &k.Messages[j]
			swap(&m.From)
			for l := range m.Left {
				swap(&m.Left[l])
			}
		}
	}
}

// Share adds a session, or changes the one with the same id. The name of a session that is away can be taken, and its
// conversations come with it. A new Claude Code session asks until its hooks say otherwise.
func (t *Talks) Share(s Session) *errs.Error {
	if e := CheckName(s.Name); e != nil {
		return e
	}
	agent, rest, _ := strings.Cut(s.ID, ":")
	if !KnownAgentPrefix(agent) || rest == "" || len(s.ID) > 200 {
		return errs.New("validation_error", "the session's id is not usable", "share the session from inside a supported coding agent, or with: ostio share --tmux <name>")
	}
	if s.Push == nil && agent == "antigravity" { // it could never get a message
		return errs.New("validation_error", "the hub cannot write to this session", "run this command outside the sandbox, and check that ostio hub runs")
	}
	if s.Push != nil {
		if !s.Push.good() {
			if s.Push.driver() == "antigravity" {
				return errs.New("validation_error", "what Antigravity gave to write to this session is not usable", "share the session again from inside Antigravity")
			}
			return errs.New("validation_error", "the push target for this session is not usable", "check the push driver and target, then share the session again")
		}
		p := *s.Push
		s.Push = &p
	}
	s.Agent, s.Folder, s.Terminal = plain(s.Agent, 100), plain(s.Folder, 500), plain(s.Terminal, 100)
	return t.change(func(st *talkState, now time.Time) *errs.Error {
		took := false
		s.People = nil // only Tick gives them
		if i := st.named(s.Name); i >= 0 && st.sessions[i].ID != s.ID {
			if t.status(st.sessions[i], now) != "away" {
				return errs.New("duplicate_name", "another open session is named "+strconv.Quote(s.Name), "choose another name, or stop sharing that session first")
			}
			st.sessions = slices.Delete(st.sessions, i, i+1)
			took = true
			st.forgetFar(s.Name)
			st.forgetYes(s.Name) // the user said yes to that session, not to this one
		}
		i := st.session(s.ID)
		if i >= 0 {
			old := st.sessions[i]
			s.Asks = old.Asks
			if !took {
				s.People = old.People
			}
			if s.Status == "" {
				s.Status = old.Status
			}
			if old.Name != s.Name {
				st.rename(old.Name, s.Name)
			}
		} else if s.Push == nil && agent == "claude" {
			s.Asks = true
		}
		if s.Status != "working" {
			s.Status = "idle"
		}
		s.Seen = now
		if took && s.Asks {
			st.hold(s.Name)
		}
		delete(t.down, s.ID)
		delete(t.failed, s.ID)
		if i >= 0 {
			st.sessions[i] = s
		} else {
			st.sessions = append(st.sessions, s)
		}
		return nil
	})
}

func notShared() *errs.Error {
	return errs.New("not_shared", "this session is not shared", "share it first: ostio share <name>")
}

// Unshare forgets the session and its conversations. Kept are a refusal, and without its messages a conversation that
// the user limited: a session that is shared again under the name must not be free of that.
func (t *Talks) Unshare(id string) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		i := s.session(id)
		if i < 0 {
			return notShared()
		}
		name := s.sessions[i].Name
		s.sessions = slices.Delete(s.sessions, i, i+1)
		s.forgetFar(name)
		s.talks = slices.DeleteFunc(s.talks, func(k talk) bool { return (k.A == name || k.B == name) && k.State != "refused" && k.free() })
		for i := range s.talks {
			if k := &s.talks[i]; (k.A == name || k.B == name) && k.State != "refused" {
				k.Messages, k.Changed = nil, now
			}
		}
		return nil
	})
}

// Mark records what a session's hooks say: working, idle or away; failed is idle where asks is not known. An unknown id is ignored: hooks run in every session.
func (t *Talks) Mark(id, status string, asks bool) {
	t.mu.Lock()
	known := t.s.session(id) >= 0
	t.mu.Unlock()
	if !known || status != "working" && status != "idle" && status != "away" && status != "failed" {
		return
	}
	// a status that cannot be saved is lost: the hooks send the next one
	_ = t.change(func(s *talkState, now time.Time) *errs.Error {
		if i := s.session(id); i >= 0 {
			x := &s.sessions[i]
			if status == "away" || status == "failed" { // neither says anything about its permissions
				asks = x.Asks
			}
			if status == "failed" {
				status = "idle"
			}
			if asks && !x.Asks {
				s.hold(x.Name)
			}
			x.Status, x.Asks, x.Seen = status, asks, now
			if status == "away" {
				t.down[id] = true
				if c := t.waits[id]; c != nil { // or its next request would bring the session back
					delete(t.waits, id)
					wake(c)
				}
			} else {
				delete(t.down, id)
			}
		}
		return nil
	})
}

var escapes = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[ -/]*[0-~])")

// cleanText is a message as it is stored: without escape sequences, control and invisible characters.
func cleanText(text string) (string, *errs.Error) {
	bad := errs.New("validation_error", "the message is not usable", "send text of at most 16 KB, in UTF-8")
	if len(text) > maxText || !utf8.ValidString(text) {
		return "", bad
	}
	var kept rune // the last one kept
	text = strings.Map(func(r rune) rune {
		// the user approves what they see: nothing invisible but the two joiners that languages and emoji need
		hidden := unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d' || r >= 0xe0000 && r <= 0xe007f
		// these show nothing either, and could carry a text of their own
		hidden = hidden || r == '\u2800' || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || r != '\ufe0f' && unicode.Is(unicode.Variation_Selector, r)
		joiner := func(r rune) bool { return r == '\u200c' || r == '\u200d' }
		// no two in a row; an emoji has a U+FE0F and then a joiner
		doubled := joiner(kept) && (joiner(r) || r == '\ufe0f') || kept == '\ufe0f' && r == '\ufe0f'
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || hidden) || doubled {
			return -1
		}
		kept = r
		return r
	}, escapes.ReplaceAllString(text, ""))
	if strings.TrimSpace(text) == "" {
		return "", bad
	}
	return text, nil
}

// CleanText is text as the hub would store it, "" when it would not.
func CleanText(text string) string {
	clean, _ := cleanText(text)
	return clean
}

// Send puts a message from the session fromID into its conversation with the session named to.
func (t *Talks) Send(fromID, to, text string) (Receipt, *errs.Error) {
	return t.sendWithAttachments(fromID, to, text, nil, false)
}

// validateSendTarget checks that fromID is shared and may send to target `to`.
func (t *Talks) validateSendTarget(fromID, to string) (from Session, person string, far bool, e *errs.Error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.current(t.now())
	i := s.session(fromID)
	if i < 0 {
		return Session{}, "", false, notShared()
	}
	from = s.sessions[i]
	if p, name, isRemote := strings.Cut(to, "/"); isRemote {
		if !t.canReach(from, p) {
			return Session{}, "", false, errs.New("not_ticked", "this session is not ticked for "+strconv.Quote(p), "ask your user to tick this session for "+p+" in Ostio")
		}
		if _, ok := t.offer(p, name); !ok && s.between(from.Name, to) < 0 {
			return Session{}, "", false, errs.New("unknown_session", strconv.Quote(p)+" shares no session named "+strconv.Quote(name)+" with you", "ask your user which sessions "+p+" shares")
		}
		return from, p, true, nil
	}
	j := s.named(to)
	if j < 0 {
		var names []string
		for _, x := range s.sessions {
			if x.ID != fromID {
				names = append(names, x.Name)
			}
		}
		fix := "no other session is shared: share one first"
		if len(names) > 0 {
			fix = "write to one of: " + strings.Join(names, ", ")
		}
		return Session{}, "", false, errs.New("unknown_session", "no shared session is named "+strconv.Quote(to), fix)
	}
	if i == j {
		return Session{}, "", false, errs.New("validation_error", "a session cannot write to itself", "write to another session")
	}
	return from, "", false, nil
}

func (t *Talks) sendWithAttachments(fromID, to, text string, attachments []files.FileRef, senderApproved bool) (Receipt, *errs.Error) {
	text, e := cleanText(text)
	if e != nil {
		return Receipt{}, e
	}
	var r Receipt
	e = t.change(func(s *talkState, now time.Time) *errs.Error {
		i := s.session(fromID)
		if i < 0 {
			return notShared()
		}
		from := s.sessions[i].Name
		var dest Session // stays empty for a session elsewhere: it has no Push, and its own hub holds for it
		j := -1
		if person, name, far := strings.Cut(to, "/"); far {
			if !t.canReach(s.sessions[i], person) {
				return errs.New("not_ticked", "this session is not ticked for "+strconv.Quote(person), "ask your user to tick this session for "+person+" in Ostio")
			}
			if _, ok := t.offer(person, name); !ok && s.between(from, to) < 0 {
				return errs.New("unknown_session", strconv.Quote(person)+" shares no session named "+strconv.Quote(name)+" with you", "ask your user which sessions "+person+" shares")
			}
		} else {
			if j = s.named(to); j < 0 {
				var names []string
				for _, x := range s.sessions {
					if x.ID != fromID {
						names = append(names, x.Name)
					}
				}
				fix := "no other session is shared: share one first"
				if len(names) > 0 {
					fix = "write to one of: " + strings.Join(names, ", ")
				}
				return errs.New("unknown_session", "no shared session is named "+strconv.Quote(to), fix)
			}
			if i == j {
				return errs.New("validation_error", "a session cannot write to itself", "write to another session")
			}
			dest = s.sessions[j]
		}
		if e := fits(dest, text); e != nil {
			return e
		}
		n := s.between(from, to)
		if n < 0 {
			n = len(s.talks)
			k := talk{ID: token()[:16], A: from, B: to, State: "asked", EachTime: s.startsEach(from, to)}
			if j >= 0 { // between the user's own sessions nobody has to say yes
				k.State, k.Allowed = "open", true
			}
			s.talks = append(s.talks, k)
		}
		k := &s.talks[n]
		if !k.reopen(now, s.startsEach(k.A, k.B)) {
			return errs.New("talk_refused", "the user refused this conversation", "do not send again; tell your user")
		}
		if k.State == "paused" || k.Count >= beforePause {
			return errs.New("talk_paused", "this conversation is paused", "tell your user: it resumes when they press p in Ostio")
		}
		hour, oldest := lastHour(k.Messages, now)
		if hour >= perHour {
			seconds := int((time.Hour - now.Sub(oldest) + time.Second - 1) / time.Second)
			return errs.New("too_many_requests", "this conversation had "+strconv.Itoa(perHour)+" messages in an hour; try again in "+strconv.Itoa(seconds)+" seconds", "wait, then send again")
		}
		if e := s.roomWith(to, t.autoExpose); e != nil {
			return e
		}
		m := letter{Message: Message{ID: token()[:16], From: from, Text: text, At: now, State: "waiting", Attachments: slices.Clone(attachments)}, Left: []string{to}}
		if !senderApproved && (!k.Allowed || k.EachTime) {
			m.State = "held"
		}
		k.Messages = append(k.Messages, m)
		k.Count, k.Changed = k.Count+1, now
		if k.Count >= beforePause && k.State == "open" {
			k.State = "paused"
		}
		r = Receipt{Talk: k.ID, Message: m.ID, State: m.State}
		away := false
		if j >= 0 {
			away = t.status(dest, now) == "away"
		} else {
			person, name, _ := strings.Cut(to, "/")
			x, ok := t.offer(person, name)
			away = !ok || x.Status == "away"
		}
		if m.State == "waiting" && away {
			r.State = "away"
		}
		return nil
	})
	if e != nil {
		return Receipt{}, e
	}
	return r, nil
}

// startsEach says whether a conversation of a and b asks the user each time from its start: one is a session elsewhere,
// and we cannot see whether ours asks before it acts.
func (s *talkState) startsEach(a, b string) bool {
	if isFar(b) {
		a, b = b, a
	}
	i := s.named(b)
	return isFar(a) && i >= 0 && s.sessions[i].Blind
}

// reopen starts a refused conversation again once the refusal has run out; false while it lasts.
func (k *talk) reopen(now time.Time, each bool) bool {
	if k.State != "refused" {
		return true
	}
	if now.Sub(k.Changed) < refusedLife {
		return false
	}
	k.State, k.EachTime, k.Allowed, k.Stopped, k.Count = "asked", each, false, false, 0
	return true
}

// refuse ends the conversation: none of the agents' messages in it goes on.
func (k *talk) refuse() {
	for i := range k.Messages {
		if m := &k.Messages[i]; m.From != "" && (m.State == "held" || m.State == "waiting") {
			m.State = "refused"
		}
	}
	k.State, k.Allowed, k.Stopped = "refused", false, false
}

// lastHour counts the agents' messages of the last hour, and says when the oldest of them was sent.
func lastHour(list []letter, now time.Time) (n int, oldest time.Time) {
	for _, m := range list {
		if m.From != "" && now.Sub(m.At) < time.Hour {
			if n == 0 {
				oldest = m.At
			}
			n++
		}
	}
	return n, oldest
}

// Wait blocks until the session has a waiting message and is not working, and returns how many. again means that it
// should not wait on: another wait took over, the session is not shared, or the store closed.
func (t *Talks) Wait(ctx context.Context, id string) (n int, again bool) {
	mine := make(chan struct{}, 1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if old := t.waits[id]; old != nil {
		wake(old)
	}
	t.waits[id] = mine
	// Seen is kept in memory here: only the time since the wait ended counts, and a restart makes all of them away
	defer func() {
		if t.waits[id] == mine {
			delete(t.waits, id)
			if i := t.s.session(id); i >= 0 {
				t.s.sessions[i].Seen = t.now()
			}
		}
	}()
	if i := t.s.session(id); i >= 0 && t.s.sessions[i].Status == "away" {
		t.s.sessions[i].Status = "idle" // it waits, so it is there
	}
	for {
		i := t.s.session(id)
		if t.waits[id] != mine || i < 0 || t.ctx.Err() != nil {
			return 0, true
		}
		if s := t.s.sessions[i]; t.status(s, t.now()) != "working" {
			if list := t.s.waiting(s.Name, t.autoExpose); len(list) > 0 {
				// a wake that no read follows is not repeated for ever
				w, newest := t.woke[id], list[len(list)-1].ID
				if w.message != newest {
					w = tries{message: newest}
				}
				if w.n < maxTries {
					w.n++
					t.woke[id] = w
					return len(list), false
				}
			}
		}
		t.mu.Unlock()
		select {
		case <-mine:
		case <-ctx.Done():
		case <-t.ctx.Done():
		}
		t.mu.Lock()
		if ctx.Err() != nil {
			return 0, false
		}
	}
}

// Take is the messages that wait for the session. They stay until Ack.
func (t *Talks) Take(id string) []Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.current(t.now())
	i := s.session(id)
	if i < 0 {
		return nil
	}
	return s.waiting(s.sessions[i].Name, t.autoExpose)
}

// Claim reserves waiting messages for one taker at a time under a short in-memory lease so concurrent hooks or pushes
// do not deliver the same message twice. Held, paused, and (when midTask is true) AfterTurnOnly talks are excluded.
// If maxBytes > 0, Claim returns as many messages as fit within maxBytes (at least one) and leaves the rest unleased.
func (t *Talks) Claim(id string, maxBytes int, midTask bool) ClaimResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.pruneLeases(now)
	s := t.current(now)
	i := s.session(id)
	if i < 0 {
		return ClaimResult{}
	}
	sess := s.sessions[i]
	eligible := s.waitingFiltered(sess.Name, t.autoExpose, func(k talk, m letter) bool {
		if midTask && k.AfterTurnOnly {
			return true
		}
		return t.isLeased(id, m.ID, now)
	})
	if len(eligible) == 0 {
		return ClaimResult{Session: sess.Name}
	}
	agents := t.agentsMap(s)
	n := len(eligible)
	if maxBytes > 0 {
		n = 1
		mark := "00000000"
		for n < len(eligible) && len(Frame(sess.Name, eligible[:n+1], agents, mark)) <= maxBytes {
			n++
		}
	}
	chosen := eligible[:n]
	exp := now.Add(leaseTTL)
	for _, m := range chosen {
		t.leases[leaseKey(id, m.ID)] = exp
	}
	return ClaimResult{
		Session:  sess.Name,
		Messages: chosen,
		Agents:   agents,
		Left:     n < len(eligible),
	}
}

// SetAfterTurnOnly switches a conversation between mid-task delivery (false, default) and after-turn-only (true).
func (t *Talks) SetAfterTurnOnly(talkID string, only bool) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		k, e := s.talk(talkID)
		if e != nil {
			return e
		}
		k.AfterTurnOnly = only
		k.Changed = now
		return nil
	})
}

// Ack marks messages as read by the session. Ids that do not wait for it are ignored.
func (t *Talks) Ack(id string, messages []string) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		i := s.session(id)
		if i < 0 {
			return notShared()
		}
		s.read(s.sessions[i].Name, messages, now)
		for _, mid := range messages {
			delete(t.leases, leaseKey(id, mid))
		}
		delete(t.woke, id) // it reads: what is left may wake it again
		return nil
	})
}

// heldMessagesForAnswer returns held messages in talkID matching seen that carry remote attachments needing download.
func (t *Talks) heldMessagesForAnswer(talkID string, seen []string) ([]Message, *errs.Error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.current(t.now())
	k, e := s.talk(talkID)
	if e != nil {
		return nil, e
	}
	var out []Message
	for _, m := range k.Messages {
		if m.From != "" && m.State == "held" && slices.Contains(seen, m.ID) && len(m.Attachments) > 0 {
			cp := m.Message
			cp.Attachments = slices.Clone(m.Attachments)
			out = append(out, cp)
		}
	}
	return out, nil
}

// Answer is the user's word on a conversation: allow, each (again: off), refuse, pause, go_on. seen is the ids of the
// held messages that the user saw: allow and each release those and no other.
func (t *Talks) Answer(id, how string, seen []string) *errs.Error {
	return t.answerWithLocalPaths(id, how, seen, nil)
}

func (t *Talks) answerWithLocalPaths(id, how string, seen []string, localPaths map[string][]string) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		k, e := s.talk(id)
		if e != nil {
			return e
		}
		if how == "allow" || how == "each" {
			has := func(id string) bool {
				return slices.ContainsFunc(k.Messages, func(m letter) bool { return m.ID == id })
			}
			if len(seen) == 0 || slices.ContainsFunc(seen, func(id string) bool { return !has(id) }) {
				return errs.New("validation_error", "which messages this answers cannot be told", "look at the conversation again, then answer")
			}
		}
		open := func() {
			k.State = "asked"
			if k.Stopped {
				k.State = "paused"
			} else if k.Allowed {
				k.State = "open"
				if k.Count >= beforePause {
					k.State = "paused"
				}
			}
		}
		switch how {
		case "allow", "each":
			for i := range k.Messages {
				if m := &k.Messages[i]; m.From != "" && m.State == "held" && slices.Contains(seen, m.ID) {
					if paths := localPaths[m.ID]; len(paths) == len(m.Attachments) {
						atts := slices.Clone(m.Attachments)
						for idx := range atts {
							if paths[idx] != "" {
								atts[idx].LocalPath = paths[idx]
							}
						}
						m.Attachments = atts
					}
					m.State = "waiting"
				}
			}
			if !k.Allowed {
				k.AllowedAt = now
			}
			k.Allowed, k.EachTime = true, k.EachTime != (how == "each")
			open()
		case "refuse":
			k.refuse()
		case "pause":
			k.State, k.Stopped = "paused", true
		case "go_on":
			if k.State != "refused" {
				k.Count, k.Stopped = 0, false
				open()
			}
		default:
			return errs.New("validation_error", strconv.Quote(how)+" is not an answer", "use allow, each, refuse, pause or go_on")
		}
		k.Changed = now
		return nil
	})
}

// Write is the user's own message, to both sessions of a conversation. It starts the count toward the pause again.
func (t *Talks) Write(id, text string) *errs.Error {
	text, e := cleanText(text)
	if e != nil {
		return e
	}
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		k, e := s.talk(id)
		if e != nil {
			return e
		}
		for _, name := range []string{k.A, k.B} {
			if i := s.named(name); i >= 0 {
				if e := fits(s.sessions[i], text); e != nil {
					return e
				}
			}
			if e := s.roomWith(name, t.autoExpose); e != nil {
				return e
			}
		}
		k.Messages = append(k.Messages, letter{Message: Message{ID: token()[:16], Text: text, At: now, State: "waiting"}, Left: []string{k.A, k.B}})
		k.Count, k.Stopped = 0, false
		if k.State == "paused" {
			k.State = "asked"
			if k.Allowed {
				k.State = "open"
			}
		}
		// a refusal lasts from the answer, not from what the user writes later
		if k.State != "refused" {
			k.Changed = now
		}
		return nil
	})
}

// SetHold stops every message to every session, also to those of other people, until it is called with false.
func (t *Talks) SetHold(on bool) *errs.Error {
	return t.change(func(s *talkState, _ time.Time) *errs.Error {
		if s.onHold == on {
			return unchanged
		}
		s.onHold = on
		return nil
	})
}

// OnHold says whether all messages are on hold.
func (t *Talks) OnHold() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.s.onHold
}

// TakeBack ends the user's yes to a conversation: its next message waits for them again, and so does what nobody has read.
func (t *Talks) TakeBack(id string) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		k, e := s.talk(id)
		if e != nil {
			return e
		}
		if !k.Allowed {
			return unchanged
		}
		for i := range k.Messages {
			m := &k.Messages[i]
			// an agent may have a leased one in its hands already
			leased := slices.ContainsFunc(m.Left, func(name string) bool {
				i := s.named(name)
				return i >= 0 && t.isLeased(s.sessions[i].ID, m.ID, now)
			})
			if m.From != "" && m.State == "waiting" && !leased {
				m.State = "held"
			}
		}
		k.Allowed, k.EachTime, k.Changed = false, s.startsEach(k.A, k.B), now
		if k.State == "open" { // a pause stays, and ends in asked
			k.State = "asked"
		}
		return nil
	})
}

// SetEachTime makes every later message of a conversation wait for the user, or not.
func (t *Talks) SetEachTime(id string, on bool) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		k, e := s.talk(id)
		if e != nil {
			return e
		}
		if k.EachTime == on {
			return unchanged
		}
		k.EachTime = on
		if k.State != "refused" { // a refusal lasts from the answer
			k.Changed = now
		}
		return nil
	})
}

// Snapshot is what the screens show: no Push, and nothing that has expired.
func (t *Talks) Snapshot() ([]Session, []Talk) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.current(now)
	for i, x := range s.sessions {
		s.sessions[i].Status, s.sessions[i].Push = t.status(x, now), nil
	}
	talks := []Talk{}
	for _, k := range s.talks {
		hour, _ := lastHour(k.Messages, now)
		out := Talk{ID: k.ID, A: k.A, B: k.B, State: k.State, EachTime: k.EachTime, Allowed: k.Allowed, Stopped: k.Stopped, AfterTurnOnly: k.AfterTurnOnly, Hour: hour, Messages: []Message{}}
		if k.Allowed && !k.AllowedAt.IsZero() {
			out.AllowedAt = &k.AllowedAt
		}
		for _, m := range k.Messages {
			out.Messages = append(out.Messages, m.Message)
		}
		talks = append(talks, out)
	}
	return append([]Session{}, s.sessions...), talks
}
