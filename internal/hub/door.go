package hub

// The agents' door: the only routes that others reach, over the internet (design 5.4, 6.1). Whatever comes
// in is hostile until a key says otherwise.

import (
	"encoding/json"
	"log"
	"net/http"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

const (
	callBody     = 1 << 20
	connectBody  = 16 << 10
	heldPerConn  = 16 // requests with a key that are in progress
	heldTotal    = 64
	failsAMinute = 30 // of /connect, from everyone together
	busyRetry    = time.Second
	failWindow   = time.Minute
)

// writeWait is how long a caller has to take an answer; a var so that a test can shorten it.
var writeWait = 30 * time.Second

type door struct {
	*Hub

	mu     sync.Mutex // the counts of requests in progress
	held   map[string]int
	total  int
	joins  sync.Mutex // one /connect is answered at a time, so the limit is exact
	failed []time.Time
	seen   seenRequests
}

func (h *Hub) door() http.Handler {
	d := &door{Hub: h, held: map[string]int{}}
	h.projMu.Lock()
	h.doorInst = d
	h.projMu.Unlock()
	mux := http.NewServeMux()
	for path, serve := range map[string]func(*http.Request, *sealedCall) sealedReply{
		"/connect": d.connect, "/connect/status": d.status, "/connect/moved": d.moved,
		"/pair/propose": d.pairPropose, "/pair/commit": d.pairCommit, "/pair/status": d.pairStatus,
	} {
		mux.HandleFunc("POST "+path, d.sealed(path, sealedRoute{most: connectBody, serve: serve}))
	}
	mux.HandleFunc("GET /hello", d.hello)
	mux.HandleFunc("POST /sessions", d.sealed("/sessions", sealedRoute{most: callBody, once: true, serve: d.sessions, who: d.whoSession}))
	mux.HandleFunc("POST /files", d.sealed("/files", sealedRoute{most: connectBody, once: true, serve: d.files, who: d.whoSession}))
	mux.HandleFunc("GET /.well-known/agent-card.json", d.sessionCard)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The time to take an answer starts when the answer does, so a held request is not cut, and a caller who
		// never reads gives the place back. net/http clears the deadline after each answer.
		w = &answering{ResponseWriter: w}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// the mux would redirect a path that is not clean, and an escaped one could read two ways
		if p := r.URL.Path; r.URL.RawPath != "" || !path.IsAbs(p) || path.Clean(p) != p {
			notFound(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// answering starts the clock of writeWait at the first byte of an answer.
type answering struct {
	http.ResponseWriter
	started bool
}

func (a *answering) start() {
	if !a.started {
		a.started = true
		_ = http.NewResponseController(a.ResponseWriter).SetWriteDeadline(time.Now().Add(writeWait)) // not a recorder's
	}
}

func (a *answering) WriteHeader(status int) {
	a.start()
	a.ResponseWriter.WriteHeader(status)
}

func (a *answering) Write(b []byte) (int, error) {
	a.start()
	return a.ResponseWriter.Write(b)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // the caller has gone
}

type doorError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

func refuse(w http.ResponseWriter, status int, code, message, fix string) {
	answer(w, status, map[string]doorError{"error": {code, message, fix}})
}

// notFound is one answer for everything that is not there for this caller, so it tells nothing apart.
func notFound(w http.ResponseWriter) {
	refuse(w, http.StatusNotFound, "not_found", "there is nothing here", "check the address; the owner of this hub says what you may use")
}

// badKeyGiven notes a wrong key; a request with none is only a visitor.
func (d *door) badKeyGiven(key string) {
	if key != "" {
		d.note("bad_key", "")
	}
}

func (d *door) enter(conn string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.held[conn] >= heldPerConn || d.total >= heldTotal {
		return false
	}
	d.held[conn]++
	d.total++
	return true
}

func (d *door) leave(conn string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.total--
	if d.held[conn]--; d.held[conn] == 0 {
		delete(d.held, conn)
	}
}

// joinForm is what another hub sends to /connect.
type joinForm struct {
	Invite     string `json:"invite"`
	Name       string `json:"name"`
	Address    string `json:"address"`
	KeyHash    string `json:"key_hash"`
	BackInvite string `json:"back_invite"`

	SessionHash string `json:"session_hash"`
	HubKey      string `json:"hub_key"` // of the hub that asks
}

// wait is how long /connect stays closed after too many failures. The caller holds joins.
func (d *door) wait() time.Duration {
	now := d.now()
	d.failed = slices.DeleteFunc(d.failed, func(at time.Time) bool { return now.Sub(at) >= failWindow })
	if len(d.failed) < failsAMinute {
		return 0
	}
	return d.failed[0].Add(failWindow).Sub(now)
}

// join files the request. form is nil when the body was not usable. A good invite is always taken, so that a
// stranger's failures cannot keep a friend out; a code is too long to guess. retry is set for a failure that
// came while /connect is closed.
func (d *door) join(form *joinForm) (id, code string, retry time.Duration, e *errs.Error) {
	d.joins.Lock()
	defer d.joins.Unlock()
	if form == nil {
		e = errs.New("validation_error", "the request is not usable", "send a JSON object of at most 16 KB as application/json")
	} else {
		id, code, e = d.book.Ask(*form, d.seal.Public(), d.doorAddress())
	}
	if e != nil {
		if retry = d.wait(); retry == 0 {
			d.failed = append(d.failed, d.now())
		}
	}
	return
}

func (d *door) connect(_ *http.Request, c *sealedCall) sealedReply {
	var form *joinForm
	if json.Unmarshal(c.body, &form) != nil {
		form = nil
	}
	id, code, retry, e := d.join(form)
	if e == nil {
		_, requests, _ := d.book.Snapshot()
		if i := slices.IndexFunc(requests, func(q Request) bool { return q.ID == id }); i >= 0 {
			d.note("asked", requests[i].Name)
		}
		return say(http.StatusAccepted, map[string]string{"id": id, "wait": code})
	}
	return joinRefused(e, retry, "a request to connect cannot be filed")
}

// joinRefused is the answer to a failure at /connect or /connect/moved. what is for the log only.
func joinRefused(e *errs.Error, retry time.Duration, what string) sealedReply {
	switch {
	case retry > 0:
		return sayBusy(retry)
	case e.Code == "validation_error":
		return sayError(http.StatusBadRequest, e.Code)
	case e.Code == "bad_invite":
		return sayError(http.StatusForbidden, e.Code)
	default: // its text names files of this computer
		log.Printf("%s: %v", what, e)
		return sayError(http.StatusInternalServerError, "internal_error")
	}
}

// status tells whoever holds the waiting code of a request what became of it.
func (d *door) status(_ *http.Request, c *sealedCall) sealedReply {
	var f struct{ ID string }
	_ = json.Unmarshal(c.body, &f) // without an id there is no such request
	state, ok := d.book.Status(f.ID, c.head.Key)
	if !ok {
		return sayError(http.StatusUnauthorized, "unauthorized")
	}
	return say(http.StatusOK, map[string]string{"state": state})
}
