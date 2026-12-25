// The sessions of other people: a name with a slash, such as "dana/landing_page" (sessions design 5 and 6).
package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/toxice/actum/internal/errs"
)

const (
	maxRemote   = 100              // sessions that one person can offer
	maxOutgoing = 1 << 20          // bytes of text in one Outgoing
	farFresh    = 40 * time.Second // a person not heard from for longer is away
)

var parcelID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// RemoteSession is a session as the other hub sees it. Status: working, idle, away.
type RemoteSession struct {
	Name   string `json:"name"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
}

// Parcel is a message between two hubs. From and To are session names without a person.
type Parcel struct {
	ID     string `json:"id"`
	From   string `json:"from"`
	To     string `json:"to"`
	Text   string `json:"text"`
	Person bool   `json:"person,omitempty"`
}

func isFar(name string) bool { return strings.Contains(name, "/") }

// farEnd is the two names of k when one of them is a session of person.
func (k talk) farEnd(person string) (ours, theirs string, ok bool) {
	ours, theirs = k.A, k.B
	if strings.HasPrefix(ours, person+"/") {
		ours, theirs = theirs, ours
	}
	return ours, theirs, strings.HasPrefix(theirs, person+"/")
}

// forgetFar drops what name had with other people, so that none of it leaves for a later session of that name. A
// refusal is kept, without what still had to go out in it.
func (s *talkState) forgetFar(name string) {
	s.talks = slices.DeleteFunc(s.talks, func(k talk) bool {
		return (k.A == name && isFar(k.B) || k.B == name && isFar(k.A)) && k.State != "refused"
	})
	for i := range s.talks {
		if k := &s.talks[i]; k.A == name || k.B == name {
			k.Messages = slices.DeleteFunc(k.Messages, func(m letter) bool { return slices.ContainsFunc(m.Left, isFar) })
		}
	}
}

// offer is the session name of person that we may reach. The mutex is held.
func (t *Talks) offer(person, name string) (RemoteSession, bool) {
	i := slices.IndexFunc(t.remote[person], func(x RemoteSession) bool { return x.Name == name })
	if i < 0 {
		return RemoteSession{}, false
	}
	x := t.remote[person][i]
	if !t.online(person) {
		x.Status = "away"
	}
	return x, true
}

// online says whether person was heard from lately. The mutex is held.
func (t *Talks) online(person string) bool { return t.now().Sub(t.heard[person]) <= farFresh }

// Lost records that person's hub did not answer: they are away until it is heard from again.
func (t *Talks) Lost(person string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.heard[person] = time.Time{}
}

// People is every person whose hub was in touch, by name, with what they share with us.
func (t *Talks) People() []RemotePerson {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := []RemotePerson{}
	for person := range t.heard {
		p := RemotePerson{Name: person, Online: t.online(person), Sessions: []RemoteSession{}}
		for _, x := range t.remote[person] {
			x, _ = t.offer(person, x.Name)
			p.Sessions = append(p.Sessions, x)
		}
		list = append(list, p)
	}
	slices.SortFunc(list, func(a, b RemotePerson) int { return strings.Compare(a.Name, b.Name) })
	return list
}

// Tick makes exactly the sessions in ids the ones that person may reach.
func (t *Talks) Tick(person string, ids []string) *errs.Error {
	if e := CheckName(person); e != nil {
		return e
	}
	return t.change(func(s *talkState, _ time.Time) *errs.Error {
		for _, id := range ids {
			if s.session(id) < 0 {
				return notShared()
			}
		}
		for i := range s.sessions {
			x := &s.sessions[i]
			x.People = slices.DeleteFunc(slices.Clone(x.People), func(p string) bool { return p == person })
			if slices.Contains(ids, x.ID) {
				x.People = append(x.People, person)
			}
		}
		return nil
	})
}

// DropPerson forgets person: the next one of that name is someone else.
func (t *Talks) DropPerson(person string) *errs.Error {
	return t.change(func(s *talkState, _ time.Time) *errs.Error {
		for i := range s.sessions {
			x := &s.sessions[i]
			x.People = slices.DeleteFunc(slices.Clone(x.People), func(p string) bool { return p == person })
		}
		s.talks = slices.DeleteFunc(s.talks, func(k talk) bool {
			_, _, ok := k.farEnd(person)
			return ok
		})
		delete(t.remote, person)
		delete(t.heard, person)
		return nil
	})
}

// Offered is our sessions that person may reach, by name.
func (t *Talks) Offered(person string) []RemoteSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	list := []RemoteSession{}
	for _, x := range t.current(now).sessions {
		if slices.Contains(x.People, person) {
			list = append(list, RemoteSession{x.Name, x.Agent, t.status(x, now)})
		}
	}
	slices.SortFunc(list, func(a, b RemoteSession) int { return strings.Compare(a.Name, b.Name) })
	return list
}

// SetRemote takes what person's hub says it shares with us. It is kept in memory only.
func (t *Talks) SetRemote(person string, list []RemoteSession) {
	if !goodName(person) {
		return
	}
	var kept []RemoteSession
	seen := map[string]bool{}
	for _, x := range list {
		// the agent's name goes into a frame: no line breaks, nothing invisible
		if len(kept) == maxRemote || !goodName(x.Name) || seen[x.Name] || len([]rune(x.Agent)) > 40 ||
			strings.ContainsFunc(x.Agent, func(r rune) bool { return !unicode.IsPrint(r) }) ||
			x.Status != "working" && x.Status != "idle" && x.Status != "away" {
			continue
		}
		seen[x.Name] = true
		kept = append(kept, x)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.heard[person] = t.now()
	if slices.Equal(t.remote[person], kept) {
		return
	}
	if len(kept) == 0 {
		delete(t.remote, person)
	} else {
		t.remote[person] = kept
	}
	t.kick()
}

// Remote is the sessions of other people that we may reach, by person.
func (t *Talks) Remote() map[string][]RemoteSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string][]RemoteSession{}
	for person, list := range t.remote {
		out[person] = slices.Clone(list)
	}
	return out
}

// Outgoing is what person's hub has to get, oldest first.
func (t *Talks) Outgoing(person string) []Parcel {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.current(t.now())
	type due struct {
		Parcel
		at time.Time
	}
	var all []due
	for _, k := range s.talks {
		ours, theirs, ok := k.farEnd(person)
		i := s.named(ours)
		if !ok || i < 0 || !slices.Contains(s.sessions[i].People, person) {
			continue
		}
		_, to, _ := strings.Cut(theirs, "/")
		if _, offered := t.offer(person, to); !offered {
			continue
		}
		for _, m := range k.Messages {
			if m.State == "waiting" && slices.Contains(m.Left, theirs) && (!k.Stopped || m.From == "") {
				all = append(all, due{Parcel{ID: m.ID, From: ours, To: to, Text: m.Text, Person: m.From == ""}, m.At})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b due) int { return a.at.Compare(b.at) })
	var out []Parcel
	size := 0
	for _, d := range all {
		if size += len(d.Text); size > maxOutgoing && len(out) > 0 {
			break
		}
		out = append(out, d.Parcel)
	}
	return out
}

// Delivered records what person's hub did with the message id: code "" means it has it, else why it did not take it.
func (t *Talks) Delivered(person, id, code string) *errs.Error {
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		found := false
		for i := range s.talks {
			k := &s.talks[i]
			_, theirs, ok := k.farEnd(person)
			if !ok {
				continue
			}
			j := slices.IndexFunc(k.Messages, func(m letter) bool { return m.ID == id && slices.Contains(m.Left, theirs) })
			if j < 0 {
				continue
			}
			found = true
			m := &k.Messages[j]
			m.Left = slices.DeleteFunc(m.Left, func(n string) bool { return n == theirs })
			if len(m.Left) == 0 { // else it is the user's own, and our session still has to get it
				m.State = "sent"
				if code != "" {
					m.State = "refused"
				}
			}
			if code == "talk_refused" {
				k.refuse()
				k.Changed = now
			}
		}
		if !found {
			return unchanged
		}
		return nil
	})
}

// Receive takes a message from person's hub. All of p is hostile. One that is here already is a success.
func (t *Talks) Receive(person string, p Parcel) *errs.Error {
	if !goodName(person) || !goodName(p.From) || !goodName(p.To) || !parcelID.MatchString(p.ID) {
		return errs.New("validation_error", "the message's names or id are not usable", "send it from a shared session")
	}
	text, e := cleanText(p.Text)
	if e != nil {
		return e
	}
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		i := s.named(p.To)
		if i < 0 || !slices.Contains(s.sessions[i].People, person) { // the same answer, or it would tell which sessions exist
			return errs.New("not_found", "there is no such session", "write to a session that is shared with you")
		}
		from := person + "/" + p.From
		n := s.between(from, p.To)
		if n < 0 {
			n = len(s.talks)
			s.talks = append(s.talks, talk{ID: token()[:16], A: from, B: p.To, State: "asked"})
		}
		k := &s.talks[n]
		if slices.ContainsFunc(k.Messages, func(m letter) bool { return m.Their == p.ID }) {
			return unchanged
		}
		if !k.reopen(now) {
			return errs.New("talk_refused", "the user refused this conversation", "do not send again")
		}
		if hour, _ := lastHour(k.Messages, now); hour >= perHour {
			return errs.New("too_many_requests", "this conversation had "+strconv.Itoa(perHour)+" messages in an hour", "wait, then send again")
		}
		if e := s.room(p.To); e != nil {
			return e
		}
		if e := fits(s.sessions[i], text); e != nil {
			return e
		}
		m := letter{Message: Message{ID: token()[:16], From: from, Text: text, At: now, State: "waiting", Person: p.Person}, Left: []string{p.To}, Their: p.ID}
		if !k.Allowed || k.EachTime || s.sessions[i].Asks || k.State == "paused" || k.Count >= beforePause {
			m.State = "held"
		}
		k.Messages = append(k.Messages, m)
		k.Count, k.Changed = k.Count+1, now
		if k.Count >= beforePause && k.State == "open" {
			k.State = "paused"
		}
		return nil
	})
}

// listen is woken by every change, under a key that no session id can be. A newer one of the key wakes the older,
// which newest then tells apart.
func (t *Talks) listen(key string) (changed chan struct{}, newest func() bool, done func()) {
	mine := make(chan struct{}, 1)
	t.mu.Lock()
	defer t.mu.Unlock()
	if old := t.waits[key]; old != nil {
		wake(old)
	}
	t.waits[key] = mine
	newest = func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.waits[key] == mine
	}
	done = func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.waits[key] == mine {
			delete(t.waits, key)
		}
	}
	return mine, newest, done
}

// digest tells two offers of sessions apart.
func digest(list []RemoteSession) string {
	data, _ := json.Marshal(list) // strings only: it cannot fail
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Fetch blocks until there is a parcel for person, or what they may reach differs from known, or ctx ends.
// A newer Fetch for the same person ends the older one.
func (t *Talks) Fetch(ctx context.Context, person, known string) (out []Parcel, offered []RemoteSession, sum string) {
	changed, newest, done := t.listen("fetch:" + person)
	defer done()
	for {
		offered = t.Offered(person)
		sum = digest(offered)
		if !newest() {
			return nil, offered, sum
		}
		if out = t.Outgoing(person); len(out) > 0 || sum != known || ctx.Err() != nil || t.ctx.Err() != nil {
			return out, offered, sum
		}
		select {
		case <-changed:
		case <-ctx.Done():
		case <-t.ctx.Done():
		}
	}
}
