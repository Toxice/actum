package hub

// The control routes: the user's own app and commands (design 5.2, 5.3). An agent's own program can reach
// them too, so being on this computer is not enough: every call of /api brings a key, and never in a cookie.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
	"github.com/toxice/ostio-cli/internal/peers"
)

const (
	controlBody = 1 << 20
	offersBody  = 1 << 20
	offersMost  = 500
	descMost    = 500 // characters of another hub's description
	stateFresh  = 10 * time.Second
	eventsShown = 50
)

// State is what GET /api/state answers: what the app shows, and nothing secret.
type State struct {
	Door         string                 `json:"door"`
	Checked      bool                   `json:"door_checked"` // closed, or our check reached us at the public address
	Agents       []AgentState           `json:"agents"`
	Connections  []Connected            `json:"connections"`
	Requests     []Waiting              `json:"requests"`
	Pending      []PendingLink          `json:"pending"`
	Reach        []Reachable            `json:"reach"`
	Events       []Event                `json:"events"`   // newest first
	Problems     []Problem              `json:"problems"` // files of the hub that cannot be read
	Sessions     []Session              `json:"sessions"`
	Talks        []Talk                 `json:"talks"` // each with its last talkShown messages, and all that are held
	Hold         bool                   `json:"hold"`  // every message is on hold; always there, so that a screen knows that this hub can do it
	Remote       []RemotePerson         `json:"remote"`
	PendingSends []PendingSend          `json:"pending_sends,omitempty"`
	Storage      []files.StorageProfile `json:"storage,omitempty"`
}

// RemotePerson is another person's hub as it was last heard, and what it shares with us.
type RemotePerson struct {
	Name     string          `json:"name"`
	Online   bool            `json:"online"` // heard from in the last 40 seconds
	Sessions []RemoteSession `json:"sessions"`
}

type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

type AgentState struct {
	Name     string        `json:"name"`
	File     string        `json:"file"`
	Status   string        `json:"status"` // running, stopped, broken
	Problems []*errs.Error `json:"problems"`
	Actions  []ActionState `json:"actions"`
}

type ActionState struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Connected struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	Other   bool      `json:"other"`
	Allowed []string  `json:"allowed"`
	PerHour int       `json:"per_hour"`
	Used    int       `json:"used"` // calls in the last hour
	Paused  bool      `json:"paused"`
	Since   time.Time `json:"since"`
	Again   bool      `json:"again,omitempty"` // it has to be made again for sessions: it is from before 0.4, or the key of a hub changed
}

type Waiting struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	SaidName   string    `json:"said_name"`
	Address    string    `json:"address"`
	BackInvite bool      `json:"back_invite"` // they sent a way to reach them
	Asked      time.Time `json:"asked"`
	Check      string    `json:"check,omitempty"` // the code that both people see
}

type PendingLink struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	State   string    `json:"state"` // waiting, refused, failed
	Asked   time.Time `json:"asked"`
	Check   string    `json:"check,omitempty"` // the code that both people see
}

type Reachable struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Clock   int    `json:"clock_minutes,omitempty"` // their clock and ours differ by so many minutes: nothing gets through
	Again   bool   `json:"again,omitempty"`         // as in Connected
}

// Invitation is what POST /api/invites answers: a link, or for an agent that is not Ostio a key and where to use it.
type Invitation struct {
	Link      string    `json:"link,omitempty"`
	Moved     bool      `json:"moved,omitempty"` // the link is for someone connected already: a changed address
	Key       string    `json:"key,omitempty"`
	Addresses []Address `json:"addresses,omitempty"`
}

type Address struct {
	Agent  string `json:"agent"`
	Action string `json:"action"`
	URL    string `json:"url"`
}

// Change is the body of PATCH /api/connections/{name}: what is absent stays.
type Change struct {
	Allowed *[]string `json:"allowed,omitempty"`
	PerHour *int      `json:"per_hour,omitempty"`
	Paused  *bool     `json:"paused,omitempty"`
}

// UnmarshalJSON refuses "allowed": null, which would be read as absent and leave the ticks that were to go.
func (c *Change) UnmarshalJSON(data []byte) error {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(data, &sent); err != nil {
		return err
	}
	if string(sent["allowed"]) == "null" {
		return errors.New("allowed is null")
	}
	type plain Change
	return json.Unmarshal(data, (*plain)(c))
}

// RemoteOffer is an action another hub lets us call.
type RemoteOffer struct {
	Agent       string `json:"agent"`
	Action      string `json:"action"`
	Description string `json:"description"`
}

type inviteForm struct {
	Name    string   `json:"name"`
	Other   bool     `json:"other"`
	Actions []string `json:"actions"`
}

type openForm struct {
	URL string `json:"url"` // "" starts cloudflared
}

type connectForm struct {
	Link string `json:"link"`
	Name string `json:"name"`
	Back bool   `json:"back"`
}

type confirmForm struct {
	Allowed  []string `json:"allowed"`
	Sessions []string `json:"sessions"` // ids of the sessions they may reach
	PerHour  int      `json:"per_hour"`
	Back     bool     `json:"back"`
}

func (h *Hub) origin() string { return "http://127.0.0.1:" + strconv.Itoa(h.port) }

// watchedNow says whether someone asked for the state a moment ago: the app or a command.
func (h *Hub) watchedNow() bool {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	return !h.seen.IsZero() && h.now().Sub(h.seen) < stateFresh
}

// control is the handler of the control listener.
func (h *Hub) control() http.Handler {
	mux := http.NewServeMux()
	// keyed is a route behind the control key. Each route has its own check, so no spelling of a
	// path can reach one without it.
	keyed := func(pattern string, f http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !h.hasControlKey(r) {
				refuse(w, http.StatusUnauthorized, "unauthorized", "no valid hub key", "use the ostio command or the Ostio app")
				return
			}
			changes := r.Method != http.MethodGet && r.Method != http.MethodHead
			if !noOrigin(w, r) || changes && h.refuseStopping(w) {
				return
			}
			f(w, r)
		})
	}

	keyed("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		h.seenMu.Lock()
		h.seen = h.now()
		h.seenMu.Unlock()
		respond(w, h.state(), nil)
	})
	keyed("POST /api/agents/{name}/{op}", func(w http.ResponseWriter, r *http.Request) {
		op := map[string]func(string) *errs.Error{"start": h.agents.Start, "stop": h.agents.Stop, "reload": h.agents.Reload}[r.PathValue("op")]
		if op == nil {
			nothingHere(w)
			return
		}
		respond(w, done, op(r.PathValue("name")))
	})
	keyed("POST /api/invites", func(w http.ResponseWriter, r *http.Request) {
		var f inviteForm
		if body(w, r, &f) {
			got, e := h.invite(f)
			respond(w, got, e)
		}
	})
	keyed("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		var f openForm
		if body(w, r, &f) {
			address, e := h.Open(f.URL)
			respond(w, map[string]string{"address": address}, e)
		}
	})
	keyed("DELETE /api/open", func(w http.ResponseWriter, _ *http.Request) {
		h.Shut()
		respond(w, done, nil)
	})
	keyed("POST /api/connect", func(w http.ResponseWriter, r *http.Request) {
		var f connectForm
		if body(w, r, &f) {
			respond(w, done, h.Connect(f.Link, f.Name, f.Back))
		}
	})
	keyed("POST /api/requests/{id}/confirm", func(w http.ResponseWriter, r *http.Request) {
		var f confirmForm
		if !body(w, r, &f) {
			return
		}
		respond(w, done, h.confirm(r.PathValue("id"), f.Allowed, f.Sessions, f.PerHour, f.Back))
	})
	keyed("POST /api/requests/{id}/refuse", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		_, requests, _ := h.book.Snapshot()
		e := h.book.Refuse(id)
		if i := slices.IndexFunc(requests, func(q Request) bool { return q.ID == id }); e == nil && i >= 0 {
			h.note("refused", requests[i].Name)
		}
		respond(w, done, e)
	})
	keyed("PATCH /api/connections/{name}", func(w http.ResponseWriter, r *http.Request) {
		var f Change
		if !body(w, r, &f) {
			return
		}
		respond(w, done, h.change(r.PathValue("name"), f))
	})
	keyed("DELETE /api/connections/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		e := h.book.Remove(name)
		if e == nil {
			h.note("removed", name)
			h.tasks.Forget(func(conn string) bool { return conn == name })
			e = h.talks.DropPerson(name)
		}
		respond(w, done, e)
	})
	keyed("DELETE /api/reach/{name}", func(w http.ResponseWriter, r *http.Request) {
		_, e := peers.Find(h.dir, r.PathValue("name"))
		if e == nil {
			if err := peers.Drop(h.dir, r.PathValue("name")); err != nil {
				e = asError(err)
			} else {
				e = h.talks.DropPerson(r.PathValue("name"))
			}
		}
		respond(w, done, e)
	})
	keyed("DELETE /api/pending/{name}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, done, h.forgetPending(r.PathValue("name")))
	})
	keyed("GET /api/reach/{name}/offers", func(w http.ResponseWriter, r *http.Request) {
		offers, e := h.remoteOffers(r.Context(), r.PathValue("name"))
		respond(w, map[string]any{"actions": offers}, e)
	})
	h.talkRoutes(keyed)
	h.projectRoutes(keyed)
	h.fileRoutes(keyed)
	keyed("/api/", func(w http.ResponseWriter, _ *http.Request) { nothingHere(w) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { nothingHere(w) })

	host := "127.0.0.1:" + strconv.Itoa(h.port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Ostio-Hub", "1") // so that a second hub can tell what has its port
		// one origin, and no name of someone else's that points here
		if r.Host != host {
			refuse(w, http.StatusForbidden, "forbidden_host", "the hub answers only as "+host, "use "+h.origin())
			return
		}
		// the mux would redirect a path that is not clean; an escaped slash is part of a name and stays
		if p := r.URL.EscapedPath(); !path.IsAbs(p) || path.Clean(p) != p && p != "/api/" {
			nothingHere(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// refuseStopping answers a change that comes while the hub stops, which nothing would keep its word about.
func (h *Hub) refuseStopping(w http.ResponseWriter) bool {
	if !h.stopping.Load() {
		return false
	}
	refuse(w, http.StatusServiceUnavailable, "hub_stopping", "the hub is stopping", "start it again: ostio hub")
	return true
}

func (h *Hub) hasControlKey(r *http.Request) bool {
	key := r.Header.Get("X-Ostio-Hub")
	return key != "" && same(key, h.key)
}

// noOrigin refuses every web page: nothing that a browser shows is ours.
func noOrigin(w http.ResponseWriter, r *http.Request) bool {
	if len(r.Header.Values("Origin")) == 0 {
		return true
	}
	refuse(w, http.StatusForbidden, "forbidden_origin", "a web page cannot use the hub", "use the ostio command or the Ostio app")
	return false
}

func nothingHere(w http.ResponseWriter) {
	refuse(w, http.StatusNotFound, "not_found", "there is nothing here", "check the address")
}

var done = struct{}{}

// respond answers v, or e with the status that fits its code. 401 stays for our own key.
func respond(w http.ResponseWriter, v any, e *errs.Error) {
	if e == nil {
		answer(w, http.StatusOK, v)
		return
	}
	status := http.StatusBadRequest
	switch e.Code {
	case "bad_code":
		status = http.StatusForbidden
	case "not_found", "unknown_peer", "not_shared", "unknown_session":
		status = http.StatusNotFound
	case "duplicate_name", "already_running", "talk_paused", "talk_refused":
		status = http.StatusConflict
	case "too_many_requests":
		status = http.StatusTooManyRequests
	case "hub_stopping":
		status = http.StatusServiceUnavailable
	case "internal_error":
		status = http.StatusInternalServerError
	case "a2a_error", "tunnel_failed":
		status = http.StatusBadGateway
	}
	refuse(w, status, e.Code, e.Message, e.Fix)
}

// body reads a JSON body of at most 1 MB into v, or answers why not.
func body(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "application/json" {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, controlBody))
		if err == nil && json.Unmarshal(raw, v) == nil {
			return true
		}
	}
	respond(w, nil, errs.New("validation_error", "the request is not usable", "send a JSON object of at most 1 MB as application/json"))
	return false
}

// state is what can be read: a damaged file is a problem in it, and the rest still shows.
func (h *Hub) state() State {
	s := State{Agents: []AgentState{}, Connections: []Connected{}, Requests: []Waiting{}, Pending: []PendingLink{},
		Reach: []Reachable{}, Events: h.activity.Last(eventsShown), Problems: []Problem{}}
	s.Door, s.Checked = h.doorState()
	s.Sessions, s.Talks = h.talks.Snapshot()
	s.Hold = h.talks.OnHold()
	s.Remote = h.talks.People()
	s.PendingSends = h.pendingSendsSnapshot()
	s.Storage = h.storageProfilesRedacted()
	for i, k := range s.Talks {
		s.Talks[i].Messages = lastShown(k.Messages)
	}
	problem := func(e *errs.Error) { s.Problems = append(s.Problems, Problem{e.Code, e.Message, e.Fix}) }
	if s.Events == nil {
		s.Events = []Event{}
	}
	for _, a := range h.agents.List() {
		actions := []ActionState{}
		for _, o := range a.Actions {
			actions = append(actions, ActionState{o.Action, o.Description})
		}
		s.Agents = append(s.Agents, AgentState{a.Name, a.File, a.Status, append([]*errs.Error{}, a.Problems...), actions})
	}
	conns, requests, used := h.book.Snapshot()
	for _, c := range conns {
		s.Connections = append(s.Connections, Connected{c.Name, c.Address, c.Other, append([]string{}, c.Allowed...), c.PerHour, used[c.Name], c.Paused, c.Since, !c.Other && (c.SessionHash == "" || h.changed(c.Name))})
	}
	for _, r := range requests {
		if r.State == "waiting" {
			s.Requests = append(s.Requests, Waiting{r.ID, r.Name, r.SaidName, r.Address, r.BackInvite != "", r.Asked, r.Check})
		}
	}
	asked, e := h.Pending()
	if e != nil {
		problem(e)
	}
	for _, p := range asked {
		s.Pending = append(s.Pending, PendingLink{p.Name, p.URL, p.State, p.Asked, p.Check})
	}
	reach, err := peers.List(h.dir)
	if err != nil {
		problem(asError(err))
		reach = nil
	}
	for _, r := range reach {
		s.Reach = append(s.Reach, Reachable{r.Name, r.URL, h.clockOf(r.Name), r.SessionKey == "" || h.changed(r.Name)})
	}
	return s
}

func asError(err error) *errs.Error {
	var e *errs.Error
	if errors.As(err, &e) {
		return e
	}
	return errs.New("internal_error", err.Error(), "check that the hub folder can be written, then try again")
}

// change is PATCH of a connection. A tick it has already may stay: a broken file offers nothing, and its owner
// would lose the ticks with the first other change.
func (h *Hub) change(name string, f Change) *errs.Error {
	h.agents.offering.Lock()
	defer h.agents.offering.Unlock()
	if f.Allowed != nil {
		var have []string
		conns, _, _ := h.book.Snapshot()
		for _, c := range conns {
			if c.Name == name {
				have = c.Allowed
			}
		}
		if e := h.offered(*f.Allowed, have); e != nil {
			return e
		}
	}
	return h.book.Update(name, f.Allowed, f.PerHour, f.Paused)
}

// offered refuses a tick for an action that no agent offers, unless it is in have. The caller holds
// agents.offering until the ticks are saved.
func (h *Hub) offered(ticks, have []string) *errs.Error {
	agents := h.agents.List()
	for _, t := range ticks {
		if !slices.Contains(have, t) && !slices.ContainsFunc(agents, func(a Agent) bool {
			return slices.ContainsFunc(a.Actions, func(o Offer) bool { return o.Agent+"/"+o.Action == t })
		}) {
			return errs.New("validation_error", "no agent offers "+strconv.Quote(t), "reload the list of agents and choose from their actions")
		}
	}
	return nil
}

func (h *Hub) invite(f inviteForm) (Invitation, *errs.Error) {
	h.agents.offering.Lock()
	defer h.agents.offering.Unlock()
	if e := h.offered(f.Actions, nil); e != nil {
		return Invitation{}, e
	}
	// someone who is connected gets a link for our changed address, whether or not we reach them too
	if conns, _, _ := h.book.Snapshot(); !f.Other && slices.ContainsFunc(conns, func(c Connection) bool { return c.Name == f.Name && !c.Other }) {
		if len(f.Actions) > 0 {
			return Invitation{}, errs.New("validation_error", "a link carries no actions", "change what they may use in their connection")
		}
		i := slices.IndexFunc(conns, func(c Connection) bool { return c.Name == f.Name })
		if conns[i].SessionHash == "" || h.changed(f.Name) { // a link for a changed address would not help them
			return Invitation{}, errs.New("duplicate_name", "the connection to "+strconv.Quote(f.Name)+" has to be made again", "remove "+f.Name+" first, then invite again")
		}
		code, e := h.book.InviteMoved(f.Name)
		if e != nil {
			return Invitation{}, e
		}
		return Invitation{Link: h.link(code), Moved: true}, nil
	}
	// a new person under a name that we reach would share what the old one can do
	_, unreached := peers.Find(h.dir, f.Name)
	if unreached == nil {
		return Invitation{}, errs.New("duplicate_name", "you still reach someone named "+strconv.Quote(f.Name), "forget them first, or choose another name")
	}
	if unreached.Code != "unknown_peer" {
		return Invitation{}, unreached
	}
	if !f.Other {
		if len(f.Actions) > 0 {
			return Invitation{}, errs.New("validation_error", "a link carries no actions", "choose them when you confirm their request")
		}
		code, e := h.book.Invite(f.Name)
		if e != nil {
			return Invitation{}, e
		}
		return Invitation{Link: h.link(code)}, nil
	}
	key, e := h.book.AddOther(f.Name)
	if e != nil {
		return Invitation{}, e
	}
	if e := h.talks.DropPerson(f.Name); e != nil { // before the key is given out
		_ = h.book.Remove(f.Name)
		return Invitation{}, e
	}
	if e := h.book.Update(f.Name, &f.Actions, nil, nil); e != nil {
		_ = h.book.Remove(f.Name) // its key was never shown; the first error says why
		return Invitation{}, e
	}
	got := Invitation{Key: key}
	for _, t := range f.Actions {
		agent, action, _ := strings.Cut(t, "/")
		got.Addresses = append(got.Addresses, Address{agent, action, h.doorAddress() + "/agents/" + agent + "/" + action})
	}
	return got, nil
}

// remoteOffers asks the hub of name what we may call there. It is not trusted: only three fields are taken,
// cleaned and cut, and none of its error texts.
func (h *Hub) remoteOffers(ctx context.Context, name string) ([]RemoteOffer, *errs.Error) {
	r, e := peers.Find(h.dir, name)
	if e != nil {
		return nil, e
	}
	var got struct{ Actions []RemoteOffer }
	status, err := toHub(ctx, "GET", r.URL+"/offers", r.Key, nil, http.StatusOK, offersBody, &got)
	switch {
	case status == 0:
		return nil, unreachable()
	case status == http.StatusUnauthorized:
		return nil, errs.New("a2a_error", name+" no longer accepts our key", "forget them, then ask for a new link and connect again")
	case status != http.StatusOK || err != nil:
		return nil, errs.New("a2a_error", name+" does not answer as a hub (status "+strconv.Itoa(status)+")", "check that both hubs are up to date")
	}
	out := []RemoteOffer{}
	for _, o := range got.Actions {
		if len(out) < offersMost && errs.Snake.MatchString(o.Agent) && errs.Snake.MatchString(o.Action) && len(o.Agent) <= 100 && len(o.Action) <= 100 {
			words := strings.Join(strings.FieldsFunc(o.Description, unicode.IsSpace), " ")
			if r.Key != "" { // they could echo our key back to us
				words = strings.ReplaceAll(words, r.Key, "***")
			}
			out = append(out, RemoteOffer{o.Agent, o.Action, plain(words, descMost)})
		}
	}
	return out, nil
}
