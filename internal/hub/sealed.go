package hub

// What two hubs say to each other goes in envelopes (package seal), as the tunnel between them can read and change
// everything else. This file is the wrapper of the door's sealed routes, the client's side of it, and the check code
// that two people compare.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"maps"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
	"github.com/toxice/ostio-cli/internal/serve"
)

const (
	clockSlack = 10 * time.Minute // how far two clocks may differ
	maxSeen    = 5000             // requests of one person that are remembered; an Ostio hub makes half of that at most
)

// sealedRoute is one route of the door that takes only sealed requests.
type sealedRoute struct {
	most  int64                              // bytes of the body
	who   func(seal.Head) (Connection, bool) // nil: the body proves who asks
	once  bool                               // refuse a copy of a request; needs who
	serve func(*http.Request, *sealedCall) sealedReply
}

type sealedCall struct {
	conn  Connection
	head  seal.Head
	body  []byte // nil when it was too large or damaged
	leave func() // gives the place among the requests in progress back early
}

// sealedReply is what an answer holds inside.
type sealedReply struct {
	Status int             `json:"status"`
	Retry  int             `json:"retry,omitempty"` // seconds
	Body   json.RawMessage `json:"body,omitempty"`

	Extensions string `json:"a2a_extensions,omitempty"` // those that were used
}

// seenRequests is the requests that could still be repeated, by person. It is in memory only: after a restart the id of
// a message stops its copy.
type seenRequests struct {
	mu sync.Mutex
	by map[string]map[string]time.Time
}

// add remembers a request of person. again: it was here before. full: they made too many.
func (s *seenRequests) add(person, id string, now time.Time) (again, full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.by[person]
	if _, again = m[id]; again {
		return true, false
	}
	if len(m) >= maxSeen/2 { // rarely, as it looks at all of them
		maps.DeleteFunc(m, func(_ string, at time.Time) bool { return now.Sub(at) > 2*clockSlack })
	}
	if len(m) >= maxSeen {
		return false, true
	}
	if m == nil {
		m = map[string]time.Time{}
		if s.by == nil {
			s.by = map[string]map[string]time.Time{}
		}
		s.by[person] = m
	}
	m[id] = now
	return false, false
}

func say(status int, v any) sealedReply {
	b, err := json.Marshal(v)
	if err != nil {
		return sealedReply{Status: http.StatusInternalServerError}
	}
	return sealedReply{Status: status, Body: b}
}

func sayError(status int, code string) sealedReply {
	return say(status, map[string]any{"error": map[string]string{"code": code}})
}

func sayBusy(retry time.Duration) sealedReply {
	r := sayError(http.StatusTooManyRequests, "too_many_requests")
	r.Retry = serve.Seconds(retry)
	return r
}

// sealed serves path. Whoever cannot open envelopes for this hub learns only that it wants one; nobody makes it read
// more than a head before their key is known.
func (d *door) sealed(path string, s sealedRoute) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != seal.ContentType {
			refuse(w, http.StatusUnsupportedMediaType, "not_sealed", "this hub takes only sealed requests here", "update Ostio on both computers")
			return
		}
		o, err := d.seal.Open(path, r.Body)
		if err != nil {
			refuse(w, http.StatusBadRequest, "not_sealed", "the request is not sealed for this hub", "ask the owner of this hub for a new link")
			return
		}
		plain, err := json.Marshal(d.opened(r, o, s))
		if err != nil {
			log.Printf("an answer cannot be written: %v", err)
			plain = []byte(`{"status":500}`)
		}
		w.Header().Set("Content-Type", seal.ContentType)
		_, _ = w.Write(seal.Answer(o.AnswerKey, plain)) // the caller has gone
	}
}

func (d *door) opened(r *http.Request, o *seal.Opened, s sealedRoute) sealedReply {
	c := &sealedCall{head: o.Head, leave: func() {}}
	ck := ""
	if s.who != nil {
		var ok bool
		if c.conn, ok = s.who(o.Head); !ok {
			d.badKeyGiven(o.Head.Key)
			return sayError(http.StatusUnauthorized, "unauthorized")
		}
		ck = callKey(c.conn.Project, c.conn.Name)
		if !d.enter(ck) {
			return sayBusy(busyRetry)
		}
		c.leave = sync.OnceFunc(func() { d.leave(ck) })
		defer c.leave()
	}
	now := d.now()
	if off := now.Sub(time.Unix(o.Head.Time, 0)); off > clockSlack || off < -clockSlack {
		return say(http.StatusConflict, map[string]any{"error": map[string]string{"code": "clock"}, "now": now.Unix()})
	}
	if s.once {
		switch again, full := d.seen.add(ck, o.ID, now); {
		case again:
			return sayError(http.StatusConflict, "repeated")
		case full:
			return sayBusy(time.Minute)
		}
	}
	if body, err := o.Body(r.Body, s.most); err == nil {
		c.body = append([]byte{}, body...)
	}
	return s.serve(r, c)
}

// toSealed posts head and body to a route of the hub with the public key hubKey. When sealed is false that hub did
// not make the answer: reply then says no more than how long to wait.
func (h *Hub) toSealed(ctx context.Context, client *http.Client, origin, route, hubKey string, head seal.Head, body []byte, most int64) (reply sealedReply, sealed bool, err error) {
	head.Time = h.now().Unix()
	data, answerKey, err := seal.Request(hubKey, route, head, body)
	if err != nil {
		return reply, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+route, bytes.NewReader(data))
	if err != nil {
		return reply, false, err
	}
	req.Header.Set("Content-Type", seal.ContentType)
	resp, err := client.Do(req)
	if err != nil {
		return reply, false, err
	}
	defer resp.Body.Close()
	reply.Status = resp.StatusCode
	reply.Retry, _ = strconv.Atoi(resp.Header.Get("Retry-After"))
	if resp.StatusCode != http.StatusOK {
		return reply, false, nil
	}
	got, err := io.ReadAll(io.LimitReader(resp.Body, most))
	if err != nil {
		return sealedReply{}, false, err
	}
	var inside sealedReply
	if plain, err := seal.OpenAnswer(answerKey, got); err != nil || json.Unmarshal(plain, &inside) != nil || inside.Status == 0 {
		return reply, false, nil
	}
	return inside, true, nil
}

// clockOff is how many minutes the other hub's clock differs from ours, and whether that is what reply says.
func (h *Hub) clockOff(reply sealedReply) (minutes int, ok bool) {
	var f struct {
		Error struct{ Code string }
		Now   int64
	}
	if reply.Status != http.StatusConflict || json.Unmarshal(reply.Body, &f) != nil || f.Error.Code != "clock" {
		return 0, false
	}
	return int(h.now().Sub(time.Unix(f.Now, 0)).Abs().Round(time.Minute) / time.Minute), true
}

func wrongClock(minutes int) *errs.Error {
	return errs.New("clock", "your clock and theirs differ by "+strconv.Itoa(minutes)+" minutes", "set the clock on both computers, then use the same link again")
}

const checkLetters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // Crockford's: none looks or sounds like another

// checkCode is what both people see while a request waits: 60 bits of everything that the request ties together. With
// a stolen link, a hub in between, or a link that leads to another address, the two codes differ.
func checkCode(ownerAddress, ownerHubKey, inviteHash, keyHash, sessionHash, friendHubKey string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{"ostio check v1", strings.ToLower(ownerAddress), ownerHubKey, inviteHash, keyHash, sessionHash, friendHubKey}, "\n")))
	n := binary.BigEndian.Uint64(sum[:8])
	var b strings.Builder
	for i := range 12 {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(checkLetters[n>>59])
		n <<= 5
	}
	return b.String()
}

// link is the link that someone connects with. What follows "#" is not sent to the tunnel by itself.
func (h *Hub) link(code string) string {
	return h.doorAddress() + "/connect#" + code + "." + h.seal.Public()
}
