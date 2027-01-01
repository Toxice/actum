// The sessions of other people: a name with a slash, such as "dana/landing_page" (sessions design 5 and 6).
package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
)

const (
	maxRemote   = 100              // sessions that one person can offer
	maxOutgoing = 1 << 20          // bytes of text in one Outgoing
	farFresh    = 40 * time.Second // a person not heard from for longer is away
	maxFromOne  = 20               // held or waiting messages from one person to one session
	maxAsked    = 5                // conversations of one person that wait for a first yes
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
	ID          string          `json:"id"`
	From        string          `json:"from"`
	To          string          `json:"to"`
	Text        string          `json:"text"`
	Person      bool            `json:"person,omitempty"`
	Attachments []files.FileRef `json:"attachments,omitempty"`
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

// online says whether person was heard from lately; a time that the clock has not reached does not count. The mutex
// is held.
func (t *Talks) online(person string) bool {
	since := t.now().Sub(t.heard[person])
	return since >= 0 && since <= farFresh
}

// Lost records that person's hub did not answer a request made at asked. They are away until heard from again,
// unless they were heard from since.
func (t *Talks) Lost(person string, asked time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.heard[person].After(asked) {
		t.heard[person] = time.Time{}
	}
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
		if t.canReach(x, person) {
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
		if len(kept) == maxRemote || !goodName(x.Name) || seen[x.Name] ||
			x.Status != "working" && x.Status != "idle" && x.Status != "away" {
			continue
		}
		seen[x.Name] = true
		// the agent's name goes into a frame's own lines: only our words, or it could speak as the user
		if !KnownAgentName(x.Agent) {
			x.Agent = "another agent"
		}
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
	if s.onHold {
		return nil
	}
	type due struct {
		Parcel
		at time.Time
	}
	var all []due
	for _, k := range s.talks {
		ours, theirs, ok := k.farEnd(person)
		i := s.named(ours)
		if !ok || i < 0 || !t.canReach(s.sessions[i], person) {
			continue
		}
		_, to, _ := strings.Cut(theirs, "/")
		if _, offered := t.offer(person, to); !offered {
			continue
		}
		for _, m := range k.Messages {
			if m.State == "waiting" && slices.Contains(m.Left, theirs) && (!k.Stopped || m.From == "") {
				var atts []files.FileRef
				if len(m.Attachments) > 0 {
					atts = make([]files.FileRef, len(m.Attachments))
					for idx, a := range m.Attachments {
						a.LocalPath = ""
						atts[idx] = a
					}
				}
				all = append(all, due{Parcel{ID: m.ID, From: ours, To: to, Text: m.Text, Person: m.From == "", Attachments: atts}, m.At})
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

// Delivered records what person's hub did with messages of ours: code "" means it has one, else why it did not take
// it. Only a waiting one can have been given out.
func (t *Talks) Delivered(person string, list []receipt) *errs.Error {
	codes := map[string]string{}
	for _, r := range list {
		codes[r.ID] = r.Code
	}
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		found := false
		for i := range s.talks {
			k := &s.talks[i]
			_, theirs, ok := k.farEnd(person)
			if !ok {
				continue
			}
			for j := range k.Messages {
				m := &k.Messages[j]
				code, told := codes[m.ID]
				if !told || m.State != "waiting" || !slices.Contains(m.Left, theirs) {
					continue
				}
				found = true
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
	atts, e := validateIncomingAttachments(p.Attachments)
	if e != nil {
		return e
	}
	return t.change(func(s *talkState, now time.Time) *errs.Error {
		i := s.named(p.To)
		if i < 0 || !t.canReach(s.sessions[i], person) { // the same answer, or it would tell which sessions exist
			return errs.New("not_found", "there is no such session", "write to a session that is shared with you")
		}
		from := person + "/" + p.From
		// one that is here already, in any of their conversations with this session: they may have renamed theirs
		asked, held := 0, 0
		for _, k := range s.talks {
			ours, _, ok := k.farEnd(person)
			if !ok {
				continue
			}
			if k.State == "asked" {
				asked++
			}
			for _, m := range k.Messages {
				theirs := strings.HasPrefix(m.From, person+"/")
				if ours == p.To && theirs && m.Their == p.ID {
					if k.State == "refused" && now.Sub(k.Changed) < refusedLife {
						return errs.New("talk_refused", "the user refused this conversation", "do not send again")
					}
					return unchanged
				}
				if theirs && (m.State == "held" || m.State == "waiting") && slices.Contains(m.Left, p.To) {
					held++
				}
			}
		}
		n := s.between(from, p.To)
		// or one person could fill what a session can hold, and ask the user without end
		if held >= maxFromOne || asked >= maxAsked && (n < 0 || s.talks[n].State == "refused") {
			return errs.New("too_many_requests", "too many messages wait for the user", "wait until they are answered")
		}
		if n < 0 {
			n = len(s.talks)
			s.talks = append(s.talks, talk{ID: token()[:16], A: from, B: p.To, State: "asked", EachTime: s.startsEach(from, p.To)})
		}
		k := &s.talks[n]
		if !k.reopen(now, s.startsEach(k.A, k.B)) {
			return errs.New("talk_refused", "the user refused this conversation", "do not send again")
		}
		if hour, _ := lastHour(k.Messages, now); hour >= perHour {
			return errs.New("too_many_requests", "this conversation had "+strconv.Itoa(perHour)+" messages in an hour", "wait, then send again")
		}
		if e := s.roomWith(p.To, t.autoExpose); e != nil {
			return e
		}
		if e := fits(s.sessions[i], text); e != nil {
			return e
		}
		m := letter{Message: Message{ID: token()[:16], From: from, Text: text, At: now, State: "waiting", Person: p.Person, Attachments: atts}, Left: []string{p.To}, Their: p.ID}
		// Zero-bytes-before-approval: incoming remote attachments are ALWAYS held until receiver presses y.
		if len(atts) > 0 || !k.Allowed || k.EachTime || s.sessions[i].Asks || k.State == "paused" || k.Count >= beforePause {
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

func isValidHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validBlobURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost" || h == "::1"
	}
	return false
}

func validateIncomingAttachments(in []files.FileRef) ([]files.FileRef, *errs.Error) {
	if len(in) == 0 {
		return nil, nil
	}
	bad := errs.New("validation_error", "an attachment pointer is not valid", "update Ostio on both computers")
	if len(in) > maxAttachments {
		return nil, bad
	}
	out := make([]files.FileRef, 0, len(in))
	for _, ref := range in {
		if !parcelID.MatchString(ref.ID) || !isValidHex64(ref.SHA256) || ref.Size < 0 {
			return nil, bad
		}
		if ref.Tier != files.TierStandard && ref.Tier != files.TierWarning {
			return nil, bad
		}
		if len(ref.ChunkHashes) == 0 || len(ref.ChunkHashes) > 2048 {
			return nil, bad
		}
		for _, ch := range ref.ChunkHashes {
			if !isValidHex64(ch) {
				return nil, bad
			}
		}
		switch ref.Transport {
		case "relay":
			if ref.Size > files.MaxRelaySize || ref.ChunkSize <= 0 || ref.ChunkSize > files.RelayChunkSize {
				return nil, bad
			}
			ref.EncKeyB64, ref.EncSaltB64, ref.BlobURLs, ref.StoreHint = "", "", nil, ""
		case "blob":
			if ref.Size > files.MaxBlobSize || ref.ChunkSize <= 0 || ref.ChunkSize > files.BlobChunkSize {
				return nil, bad
			}
			if ref.StoreHint != "github" && ref.StoreHint != "s3" {
				return nil, bad
			}
			if _, e := files.ParseCipherKey(ref.EncKeyB64, ref.EncSaltB64); e != nil {
				return nil, bad
			}
			if len(ref.BlobURLs) != len(ref.ChunkHashes) {
				return nil, bad
			}
			for _, u := range ref.BlobURLs {
				if !validBlobURL(u) {
					return nil, bad
				}
			}
		default:
			return nil, bad
		}
		ref.Name = files.SanitizeFilename(ref.Name)
		ref.MediaType = plain(ref.MediaType, 120)
		ref.Warning = plain(ref.Warning, 300)
		ref.LocalPath = "" // never trust peer local path
		out = append(out, ref)
	}
	return out, nil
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
