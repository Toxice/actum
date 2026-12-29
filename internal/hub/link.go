package hub

// Our side of connecting to another person's hub (design 6.1): send the request, wait until they confirm, then keep
// the key for ASK. The other hub is not trusted: its texts are never shown or kept.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
)

const (
	linkWait   = 15 * time.Second // for one request to another hub
	linkAnswer = 16 << 10
)

// How often a waiting request is asked about, with the app open and without; vars so that a test can shorten them.
var (
	watchedPause = 3 * time.Second
	idlePause    = time.Minute
)

// Pending is a connection we asked for. State: waiting, refused, failed.
type Pending struct {
	Name, URL, State string
	Asked            time.Time
	Check            string // the code that both people see
}

// pending is one entry of pending.json. The keys, Wait and Check are erased once the answer is no.
type pending struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	ID      string    `json:"id"`
	Wait    string    `json:"wait,omitempty"`
	Key     string    `json:"key,omitempty"`
	State   string    `json:"state"`
	Asked   time.Time `json:"asked"`

	HubKey     string `json:"hub_key,omitempty"`
	SessionKey string `json:"session_key,omitempty"`
	Check      string `json:"check,omitempty"`
}

func (h *Hub) pendingPath() string { return filepath.Join(h.dir, "pending.json") }

// loadPending reads pending.json. Only a missing file is empty: a damaged one must not be written over.
func (h *Hub) loadPending() ([]pending, *errs.Error) {
	var list []pending
	b, err := os.ReadFile(h.pendingPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &list)
	}
	if err != nil {
		return nil, errs.New("internal_error", h.pendingPath()+" cannot be read: "+err.Error(), "repair "+h.pendingPath()+", or delete it and connect again")
	}
	return list, nil
}

func (h *Hub) savePending(list []pending) *errs.Error {
	b, err := json.Marshal(list)
	if err == nil {
		err = disk.Replace(h.pendingPath(), b, 0o600)
	}
	if err != nil {
		return errs.New("internal_error", h.pendingPath()+" cannot be saved: "+err.Error(), "check that its folder can be written, then try again")
	}
	return nil
}

// Pending is what we asked for and do not have yet. A damaged file shows as nothing, with its error.
func (h *Hub) Pending() ([]Pending, *errs.Error) {
	h.links.Lock()
	defer h.links.Unlock()
	list, e := h.loadPending()
	var out []Pending
	for _, p := range list {
		out = append(out, Pending{p.Name, p.Address, p.State, p.Asked, p.Check})
	}
	return out, e
}

// forgetPending stops asking, or clears a refused or failed entry.
func (h *Hub) forgetPending(name string) *errs.Error {
	h.links.Lock()
	defer h.links.Unlock()
	list, e := h.loadPending()
	if e != nil {
		return e
	}
	i := slices.IndexFunc(list, func(p pending) bool { return p.Name == name })
	if i < 0 {
		return errs.New("not_found", "no request is named "+strconv.Quote(name), "reload the list of requests")
	}
	return h.savePending(slices.Delete(list, i, i+1))
}

// parseLink reads "<origin>/connect#<code>.<public key of the hub>". Its error does not repeat the link, which holds the invite.
func parseLink(link string) (origin, code, hubKey string, e *errs.Error) {
	before, rest, _ := strings.Cut(strings.TrimSpace(link), "#")
	code, hubKey, keyed := strings.Cut(rest, ".")
	origin, ok := strings.CutSuffix(before, "/connect")
	clean, bad := checkAddress(origin)
	if !ok || bad != nil || clean == "" || !strings.EqualFold(clean, origin) || !ourCode.MatchString(code) {
		keyed = true // not a link of an older Ostio hub either
		hubKey = ""
	}
	switch {
	case !keyed:
		return "", "", "", errs.New("validation_error", "this link was made by an older version of Ostio, or its end is missing",
			"paste the whole link; if it is whole, ask them to update Ostio and send a new one")
	case !seal.ValidPublic(hubKey):
		return "", "", "", errs.New("validation_error", "this is not a link to connect",
			"paste the whole link you were sent, for example https://friend.example.com/connect# and then its code")
	}
	return clean, code, hubKey, nil
}

func loopback(host string) bool {
	host = strings.TrimSuffix(host, ".")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

func onThisComputer(address string) bool {
	u, err := url.Parse(address)
	return err == nil && loopback(u.Hostname())
}

// usable says whether the hub at theirs can use our address: an address of this computer means nothing elsewhere.
func usable(ours, theirs string) bool {
	return ours != "" && (!onThisComputer(ours) || onThisComputer(theirs))
}

// plainName is s as Book.Ask accepts a name.
func plainName(s string) string { return plain(s, 100) }

// plain is s without control and direction characters, at most most long.
func plain(s string, most int) string {
	r := []rune(strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s))
	return string(r[:min(len(r), most)])
}

// personName is s without the name of a computer or a domain: what follows `\`, what precedes "@".
func personName(s string) string {
	s, _, _ = strings.Cut(s[strings.LastIndex(s, `\`)+1:], "@")
	return s
}

// accountName is the computer account's display name, else its user name. Neither tells which computer it is.
func accountName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	if n := plainName(personName(u.Name)); n != "" {
		return n
	}
	return plainName(personName(u.Username))
}

func inUse(name string) *errs.Error {
	return errs.New("duplicate_name", "the name "+strconv.Quote(name)+" is in use", "choose another name, or remove that connection or request first")
}

// reserve takes name for one Connect, so that no lock is held while the other hub answers.
func (h *Hub) reserve(name string) *errs.Error {
	h.links.Lock()
	defer h.links.Unlock()
	list, e := h.loadPending()
	if e != nil {
		return e
	}
	reach, err := peers.List(h.dir)
	if errors.As(err, &e) {
		return e
	}
	if h.asking[name] || slices.ContainsFunc(list, func(p pending) bool { return p.Name == name }) ||
		slices.ContainsFunc(reach, func(r peers.Reach) bool { return r.Name == name }) {
		return inUse(name)
	}
	if h.asking == nil {
		h.asking = map[string]bool{}
	}
	h.asking[name] = true
	return nil
}

func unreachable() *errs.Error {
	return errs.New("a2a_error", "the other hub cannot be reached", "check that their hub is running and open, then try again")
}

// notTheirHub is for an answer that the hub of the link did not make.
func notTheirHub(status int) *errs.Error {
	return errs.New("a2a_error", "the address does not answer as the hub of this link (status "+strconv.Itoa(status)+")",
		"check the link with them, and that both hubs are up to date")
}

// toLink is toSealed with the limits of one short request.
func (h *Hub) toLink(ctx context.Context, origin, route, hubKey string, head seal.Head, body []byte) (sealedReply, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	return h.toSealed(ctx, a2a.NoRedirect, origin, route, hubKey, head, body, linkAnswer)
}

// toHub sends one request and reads at most `most` bytes of the answer as JSON into out, when the status is want.
func toHub(ctx context.Context, method, target, bearer string, body []byte, want int, most int64, out any) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	return askJSON(ctx, a2a.NoRedirect, method, target, bearer, body, want, most, out)
}

// askJSON is toHub with a client and a time limit of the caller's.
func askJSON(ctx context.Context, client *http.Client, method, target, bearer string, body []byte, want int, most int64, out any) (status int, err error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		return resp.StatusCode, nil
	}
	return want, json.NewDecoder(io.LimitReader(resp.Body, most)).Decode(out)
}

// Connect asks the hub behind link to let us in, and remembers it as name until they answer. With invite, they can
// ask to reach us back. For a name that we reach already, link is one for their changed address.
func (h *Hub) Connect(link, name string, invite bool) *errs.Error {
	if e := CheckName(name); e != nil {
		return e
	}
	switch old, e := peers.Find(h.dir, name); {
	case e == nil:
		return h.newAddress(link, old)
	case e.Code != "unknown_peer":
		return e
	}
	// the one we would reach under this name need not be the one who reaches us: confirm calls connect
	if conns, _, _ := h.book.Snapshot(); connectedAs(conns, name) {
		return errs.New("duplicate_name", "someone named "+strconv.Quote(name)+" reaches you already", "remove that connection first, or choose another name")
	}
	return h.connect(link, name, invite)
}

// connect is Connect to a name that is checked, or to the person who has it here already.
func (h *Hub) connect(link, name string, invite bool) *errs.Error {
	origin, code, hubKey, e := parseLink(link)
	if e != nil {
		return e
	}
	if e := h.reserve(name); e != nil {
		return e
	}
	defer func() {
		h.links.Lock()
		delete(h.asking, name)
		h.links.Unlock()
	}()

	key, sessionKey := token(), token()
	form := joinForm{Invite: code, Name: h.myName, KeyHash: hash(key), SessionHash: hash(sessionKey), HubKey: h.seal.Public()}
	if form.Name == "" {
		form.Name = accountName()
	}
	if ours := h.doorAddress(); usable(ours, origin) {
		form.Address = ours
		if invite {
			back, e := h.book.InviteBack(name)
			if e != nil && e.Code != "duplicate_name" { // the name is in the book: they reach us, or ask to
				return e
			}
			form.BackInvite = back
		}
	}
	body, err := json.Marshal(form)
	if err != nil {
		return errs.New("internal_error", "the request cannot be written", "try again")
	}
	var got struct{ ID, Wait string }
	reply, sealed, err := h.toLink(context.Background(), origin, "/connect", hubKey, seal.Head{}, body)
	status := reply.Status
	_ = json.Unmarshal(reply.Body, &got) // what is missing is seen below
	switch minutes, off := h.clockOff(reply); {
	case err != nil:
		return unreachable()
	case sealed && off:
		return wrongClock(minutes)
	case !sealed:
		return notTheirHub(status)
	case status == http.StatusForbidden:
		return errs.New("bad_invite", "this invite cannot be used", "ask them for a new link: it works once, for 24 hours")
	case status == http.StatusTooManyRequests:
		return errs.New("too_many_requests", "the other hub takes no requests right now", "wait a minute and try again")
	case status == http.StatusBadRequest:
		return errs.New("validation_error", "the other hub did not accept the request", "check that both hubs are up to date")
	case status != http.StatusAccepted || !ourCode.MatchString(got.ID) || !ourCode.MatchString(got.Wait):
		return errs.New("a2a_error", "the address does not answer as a hub (status "+strconv.Itoa(status)+")", "check the link with them, then try again")
	}

	h.links.Lock()
	defer h.links.Unlock()
	list, e := h.loadPending()
	if e != nil {
		return e
	}
	if e := h.savePending(append(list, pending{name, origin, got.ID, got.Wait, key, "waiting", h.now(),
		hubKey, sessionKey, checkCode(origin, hubKey, hash(code), form.KeyHash, form.SessionHash, form.HubKey)})); e != nil {
		return e
	}
	select {
	case h.wake() <- struct{}{}:
	default: // follow is already told
	}
	return nil
}

// confirm makes a waiting request a connection; with back, it then asks to reach them with the invite they sent.
func (h *Hub) confirm(id string, allowed, sessions []string, perHour int, back bool) *errs.Error {
	// taken before Confirm, which erases the invite; a request that is not waiting is left for Confirm to report
	var r Request
	conns, requests, _ := h.book.Snapshot()
	for _, q := range requests {
		if q.ID == id && q.State == "waiting" {
			r = q
		}
	}
	if back && r.ID != "" {
		if r.BackInvite == "" || r.Address == "" {
			return errs.New("validation_error", "they sent no way to reach them", "confirm without \"Also ask to reach\", or ask them for a link")
		}
		if onThisComputer(r.Address) && !onThisComputer(h.doorAddress()) {
			return errs.New("validation_error", "the address they sent is one of this computer", "confirm without \"Also ask to reach\", or ask them for a link")
		}
	}
	// before they can use anything, so that nothing of an earlier person of this name is theirs
	if r.ID != "" && !connectedAs(conns, r.Name) {
		if _, e := peers.Find(h.dir, r.Name); e != nil { // else we reach them already: the same person
			if e := h.talks.DropPerson(r.Name); e != nil {
				return e
			}
		}
	}
	c, e := func() (Connection, *errs.Error) { // no action goes away between the check and the save
		h.agents.offering.Lock()
		defer h.agents.offering.Unlock()
		if e := h.offered(allowed, nil); e != nil {
			return Connection{}, e
		}
		return h.book.Confirm(id, allowed, perHour)
	}()
	if e != nil {
		return e
	}
	h.setChanged(c.Name, false)
	h.note("confirmed", c.Name)
	var ticked *errs.Error
	if len(sessions) > 0 { // none: what is ticked from the other way round stays
		if te := h.talks.Tick(c.Name, sessions); te != nil {
			ticked = errs.New(te.Code, c.Name+" is connected, but ticking the sessions failed: "+te.Message, te.Fix)
		}
	}
	if back {
		if e := h.connect(r.Address+"/connect#"+r.BackInvite+"."+r.HubKey, c.Name, false); e != nil {
			return errs.New(e.Code, c.Name+" is connected and may reach you, but asking to reach them failed: "+e.Message,
				"ask them for a link and connect with it; "+e.Fix)
		}
	}
	return ticked
}

func connectedAs(conns []Connection, name string) bool {
	return slices.ContainsFunc(conns, func(c Connection) bool { return c.Name == name })
}

func (h *Hub) wake() chan struct{} {
	h.wakeOnce.Do(func() { h.wakeUp = make(chan struct{}, 1) })
	return h.wakeUp
}

// follow asks about the waiting requests until ctx ends.
func (h *Hub) follow(ctx context.Context) {
	tick := time.NewTicker(watchedPause)
	defer tick.Stop()
	var last time.Time
	for due := true; ; {
		if due {
			last = time.Now()
			h.askAll(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-h.wake():
			due = true
		case <-tick.C:
			due = h.watched != nil && h.watched() || time.Since(last) >= idlePause
		}
	}
}

// askAll asks once about every waiting request.
func (h *Hub) askAll(ctx context.Context) {
	h.links.Lock()
	list, e := h.loadPending()
	h.links.Unlock()
	if e != nil {
		log.Print(e)
		return
	}
	for _, p := range list {
		if p.State != "waiting" || ctx.Err() != nil {
			continue
		}
		state := "failed"
		if h.now().Sub(p.Asked) <= requestLife && p.HubKey != "" { // else it was asked by an older Ostio hub
			var got struct{ State string }
			body, _ := json.Marshal(map[string]string{"id": p.ID}) // a string cannot fail
			reply, sealed, _ := h.toLink(ctx, p.Address, "/connect/status", p.HubKey, seal.Head{Key: p.Wait}, body)
			switch {
			case !sealed:
				continue // ask again later
			case reply.Status == http.StatusUnauthorized: // they no longer know the request
			case reply.Status == http.StatusOK && json.Unmarshal(reply.Body, &got) == nil && (got.State == "confirmed" || got.State == "refused"):
				state = got.State
			default:
				continue // ask again later
			}
		}
		if e := h.settle(p.ID, state); e != nil {
			log.Print(e)
		}
	}
}

// settle keeps the answer to the request id: confirmed, refused or failed.
func (h *Hub) settle(id, state string) *errs.Error {
	h.links.Lock()
	defer h.links.Unlock()
	list, e := h.loadPending()
	if e != nil {
		return e
	}
	i := slices.IndexFunc(list, func(p pending) bool { return p.ID == id && p.State == "waiting" })
	if i < 0 { // forgotten while we asked
		return nil
	}
	if p := &list[i]; state != "confirmed" {
		p.State, p.Key, p.SessionKey, p.Wait, p.Check = state, "", "", "", ""
	} else {
		entry := peers.Reach{Name: p.Name, URL: p.Address, Key: p.Key, HubKey: p.HubKey, SessionKey: p.SessionKey}
		had, missing := peers.Find(h.dir, p.Name)
		kept := missing == nil && had == entry                                      // settled before, and the list of requests was not saved
		if conns, _, _ := h.book.Snapshot(); !kept && !connectedAs(conns, p.Name) { // someone new
			if e := h.talks.DropPerson(p.Name); e != nil {
				return e
			}
		}
		h.setChanged(p.Name, false)
		// first the key, then the entry goes: a crash between the two loses nothing
		if err := peers.Put(h.dir, entry); err != nil {
			return errs.New("internal_error", "the key of "+p.Name+" cannot be saved: "+err.Error(), "check that the hub folder can be written")
		}
		list = slices.Delete(list, i, i+1)
	}
	return h.savePending(list)
}
