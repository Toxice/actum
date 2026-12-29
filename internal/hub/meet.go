package hub

// Two hubs that meet (sessions design 5 and 6). The one that connected with a link posts its messages to the other
// and fetches what the other has for it, with a request that is held. Whatever either side says is hostile.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
	"github.com/toxice/ostio-cli/internal/serve"
)

const (
	maxParcels = 1000    // messages, or receipts, taken from one request
	meetAnswer = 8 << 20 // bytes of an answer of the other hub
	hourRetry  = time.Minute
)

// Vars so that the tests can shorten them; they are set before a server starts.
var (
	fetchWait  = 25 * time.Second // how long a fetch is held
	meetScan   = 3 * time.Second  // how often reach.json is read
	meetGap    = 500 * time.Millisecond
	meetStep   = time.Second // after an error: then twice as long each time, up to meetMax
	meetMax    = time.Minute
	meetDenied = time.Minute // after 401
)

// receipt says what became of a parcel: code "" means it is stored.
type receipt struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

// final says whether code is the last word about a message. After any other it is tried again.
func final(code string) bool {
	return code == "talk_refused" || code == "not_found" || code == "validation_error"
}

type fetchForm struct {
	Got      []receipt       `json:"got"`
	Known    string          `json:"known"`
	Sessions []RemoteSession `json:"sessions"`
}

type fetched struct {
	Messages []wireMessage   `json:"messages"`
	Sessions []RemoteSession `json:"sessions"`
	Digest   string          `json:"digest"`
}

// sessions is POST /sessions, sealed. Reading the body takes a place among the requests in progress; a held fetch
// takes none.
func (d *door) sessions(r *http.Request, c *sealedCall) sealedReply {
	var f struct {
		Version string `json:"jsonrpc"`

		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if !json.Valid(c.body) {
		return a2aRefuse(nil, -32700, "PARSE_ERROR", "the body is too large or not JSON")
	}
	if !a2a.OneReading(c.body) || json.Unmarshal(c.body, &f) != nil || f.Version != "2.0" || f.Method == "" {
		return a2aRefuse(nil, -32600, "INVALID_REQUEST", "not a JSON-RPC 2.0 request, or one that can be read in two ways")
	}
	// the body may take long to arrive, so the key is looked at again
	if !d.stillHolds(c) {
		return sayError(http.StatusUnauthorized, "unauthorized")
	}
	if no, bad := notAsked(c.head, f.ID); bad {
		return no
	}
	switch f.Method {
	case "SendMessage":
		return d.message(c.conn, f.ID, f.Params)
	case fetchMethod:
		return d.fetch(r, c, f.ID, f.Params)
	default:
		return otherMethod(f.Method, f.ID)
	}
}

func (d *door) stillHolds(c *sealedCall) bool {
	now, ok := d.whoSession(c.head)
	return ok && now.Project == c.conn.Project && now.Name == c.conn.Name
}

// message takes one message, and one call of the hour.
func (d *door) message(c Connection, id, params json.RawMessage) sealedReply {
	var f messageForm
	conn, ours := c.Name, d.seal.Public()
	err := json.Unmarshal(params, &f)
	if f.Message.TaskID != "" {
		return otherMethod("GetTask", id)
	}
	if err == nil && len(f.Message.Parts) > 0 && !validWireParts(f.Message.Parts) {
		return a2aRefuse(id, -32005, "CONTENT_TYPE_NOT_SUPPORTED", "send one part of text, optionally followed by file pointers")
	}
	p, ok, fits := f.Message.parcel(ours, c.HubKey)
	if err != nil || !ok {
		return rpcRefuse(http.StatusOK, id, "validation_error")
	}
	d.setChanged(conn, !fits)
	if !fits {
		return rpcRefuse(http.StatusOK, id, keyChanged)
	}
	busy := func(retry time.Duration) sealedReply {
		r := rpcRefuse(http.StatusTooManyRequests, id, "too_many_requests")
		r.Retry = serve.Seconds(retry)
		return r
	}
	if _, retry, ok := d.book.TakeProject(c.Project, conn); !ok {
		if retry <= 0 { // removed or paused a moment ago
			return sayError(http.StatusUnauthorized, "unauthorized")
		}
		return busy(retry)
	}
	e := d.talks.Receive(conn, p)
	switch {
	case e == nil:
		return rpcAnswer(http.StatusOK, id, "result", messageForm{wireMessage{ID: token()[:16], ContextID: f.Message.ContextID,
			Role: "ROLE_AGENT", Parts: []wirePart{{Text: "received"}}}})
	case final(e.Code):
		return rpcRefuse(http.StatusOK, id, e.Code)
	case e.Code == "too_many_requests": // of the conversation: its retries must not use up the hour
		d.book.GiveBackProject(c.Project, conn)
		return busy(hourRetry)
	default:
		d.book.GiveBackProject(c.Project, conn)
		return rpcRefuse(http.StatusInternalServerError, id, "internal_error")
	}
}

// fetch takes what they stored and what they share, then holds until there is something for them.
func (d *door) fetch(r *http.Request, c *sealedCall, id, params json.RawMessage) sealedReply {
	conn := c.conn.Name
	var f fetchForm
	if len(params) > 0 && json.Unmarshal(params, &f) != nil {
		return rpcRefuse(http.StatusOK, id, "validation_error")
	}
	d.talks.SetRemote(conn, f.Sessions)
	got := slices.DeleteFunc(f.Got[:min(len(f.Got), maxParcels)], func(g receipt) bool { return g.Code != "" && !final(g.Code) })
	if len(got) > 0 {
		_ = d.talks.Delivered(conn, got) // not saved: they are handed out again, and the other hub drops the copies
	}
	c.leave() // the held request takes no place
	ctx, cancel := context.WithTimeout(r.Context(), fetchWait)
	defer cancel()
	out, offered, sum := d.talks.Fetch(ctx, conn, f.Known)
	if d.stopping.Load() {
		return sayError(http.StatusServiceUnavailable, "hub_stopping")
	}
	if !d.stillHolds(c) { // paused or removed while it was held
		return sayError(http.StatusUnauthorized, "unauthorized")
	}
	messages, ours := []wireMessage{}, d.seal.Public()
	for _, p := range out {
		messages = append(messages, messageOf(p, "ROLE_AGENT", contextID(ours, p.From, c.conn.HubKey, p.To)))
	}
	return rpcAnswer(http.StatusOK, id, "result", fetched{messages, offered, sum})
}

// meet keeps one loop for each active entry of reach.json (legacy global + mounted project), until ctx ends.
func (h *Hub) meet(ctx context.Context) {
	h.meetWakeOnce.Do(func() { h.meetWake = make(chan struct{}, 1) })
	type loop struct {
		reach peers.Reach
		stop  context.CancelFunc
	}
	running := map[string]loop{}
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		if list, err := peers.ListActive(h.dir, h.activeProjectID()); err == nil { // a damaged file shows as a problem in State
			for k, l := range running {
				if !slices.Contains(list, l.reach) {
					l.stop()
					delete(running, k)
				}
			}
			for _, r := range list {
				k := callKey(r.Project, r.Name)
				if _, ok := running[k]; !ok && goodName(r.Name) && r.SessionKey != "" { // without one it is from before 0.4
					child, stop := context.WithCancel(ctx)
					running[k] = loop{r, stop}
					wg.Go(func() { h.fetching(child, r) })
					wg.Go(func() { h.posting(child, r) })
				}
			}
		}
		select {
		case <-ctx.Done():
			return // which ended the children too
		case <-h.meetWake:
		case <-time.After(meetScan):
		}
	}
}

// pause waits for d, and says whether ctx is still alive.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// pausedByUs says whether the user paused the connection of (project, name): then nothing goes there or comes from there.
func (h *Hub) pausedByUs(project, name string) bool {
	conns, _, _ := h.book.Snapshot()
	return slices.ContainsFunc(conns, func(c Connection) bool { return c.Project == project && c.Name == name && c.Paused })
}

// heardBack is what the other hub did with one request. ok: it gave a result. code: its last word about a message.
type heardBack struct {
	ok     bool
	status int
	code   string
	retry  time.Duration
}

// ask sends one sealed request to the hub of r. What that hub did not seal itself says nothing: not that a message
// came or was refused, and not that we are unknown there. Its texts are never shown or kept.
func (h *Hub) ask(ctx context.Context, r peers.Reach, method string, params any, wait time.Duration, out any) (s heardBack) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return s
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	reply, sealed, err := h.toSealedPeer(ctx, a2a.NoRedirect, r, "/sessions", seal.Head{Key: r.SessionKey, Version: a2aVersion, Extensions: sessionsURI}, body, meetAnswer)
	if err != nil {
		return s
	}
	retry, most := reply.Retry, 3600
	if !sealed {
		most = 60
	}
	if reply.Status == http.StatusTooManyRequests {
		s.retry = time.Duration(min(max(retry, 0), most)) * time.Second
	}
	if !sealed {
		return s
	}
	s.status = reply.Status
	minutes, _ := h.clockOff(reply)
	h.setClock(r.Name, minutes)
	var got struct {
		Result json.RawMessage
		Error  *rpcError
	}
	if s.status != http.StatusOK || json.Unmarshal(reply.Body, &got) != nil {
		return s
	}
	switch {
	case got.Error != nil:
		if d := got.Error.Data; len(d) == 1 && d[0].Domain == ourDomain {
			if final(d[0].Reason) {
				s.code = d[0].Reason
			}
			if d[0].Reason == keyChanged {
				h.setChanged(r.Name, true)
			}
		}
	case len(got.Result) > 0 && string(got.Result) != "null":
		s.ok = json.Unmarshal(got.Result, out) == nil
	}
	return s
}

// setClock remembers by how many minutes the clock of name's hub differs from ours; 0 is well.
func (h *Hub) setClock(name string, minutes int) {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	if minutes == 0 {
		delete(h.clocks, name)
		return
	}
	if h.clocks == nil {
		h.clocks = map[string]int{}
	}
	h.clocks[name] = minutes
}

// setChanged remembers that the messages of name's hub and ours do not fit each other, until one does.
func (h *Hub) setChanged(name string, is bool) {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	if !is {
		delete(h.strange, name)
		return
	}
	if h.strange == nil {
		h.strange = map[string]bool{}
	}
	h.strange[name] = true
}

func (h *Hub) changed(name string) bool {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.strange[name]
}

func (h *Hub) clockOf(name string) int {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.clocks[name]
}

// backoff is how long the last pause after an error was.
type backoff time.Duration

func (b *backoff) after(s heardBack) time.Duration {
	switch {
	case s.status == http.StatusUnauthorized: // removed or paused
		return meetDenied
	case s.retry > 0:
		return s.retry
	}
	*b = backoff(min(max(2*time.Duration(*b), meetStep), meetMax))
	return time.Duration(*b)
}

// fetching holds one fetch at the hub of r, again and again.
func (h *Hub) fetching(ctx context.Context, r peers.Reach) {
	var got []receipt // what we stored of the last answer; kept until a request with it is answered
	var known string
	var b backoff
	for ctx.Err() == nil {
		if h.pausedByUs(r.Project, r.Name) {
			h.talks.Lost(r.Name, h.now())
			pause(ctx, meetScan)
			continue
		}
		start, asked := time.Now(), h.now()
		offer := h.talks.Offered(r.Name)
		changed, _, done := h.talks.listen("offer:" + r.Name)
		held, cancel := context.WithCancel(ctx)
		go func() { // a change in what we offer ends the held request, and the next one tells it
			for digest(h.talks.Offered(r.Name)) == digest(offer) {
				select {
				case <-changed:
				case <-held.Done():
					return
				}
			}
			cancel()
		}()
		var f fetched
		s := h.ask(held, r, fetchMethod, fetchForm{got, known, offer}, fetchWait+linkWait, &f)
		ours := !s.ok && held.Err() != nil
		cancel()
		done()
		switch now, e := peers.FindProject(h.dir, r.Project, r.Name); {
		case ours:
			pause(ctx, meetGap)
		case !s.ok:
			if e == nil && now == r { // or a forgotten one would be listed again
				h.talks.Lost(r.Name, asked)
			}
			pause(ctx, b.after(s))
		case e != nil || now != r || h.pausedByUs(r.Project, r.Name): // forgotten or paused while it was held
			pause(ctx, meetGap)
		default:
			var left bool
			got, left = h.take(ctx, r, f)
			known = ""
			if len(f.Digest) <= 64 {
				known = f.Digest
			}
			if left {
				pause(ctx, b.after(heardBack{}))
			} else {
				b = 0
				pause(ctx, meetGap-time.Since(start)) // a hub that always answers at once must not make us spin
			}
		}
	}
}

// take stores a fetch's answer. left says that a message could not be stored now.
func (h *Hub) take(ctx context.Context, r peers.Reach, f fetched) (got []receipt, left bool) {
	person, ours := r.Name, h.seal.Public()
	h.talks.SetRemote(person, f.Sessions)
	for _, m := range f.Messages[:min(len(f.Messages), maxParcels)] {
		if ctx.Err() != nil { // the hub stops: what is not reported is given out again
			return got, true
		}
		var code string
		p, ok, fits := m.parcel(ours, r.HubKey)
		if ok {
			h.setChanged(person, !fits)
		}
		if ok && !fits { // it is not lost: they give it out again
			left = true
			continue
		}
		if !ok {
			code = "validation_error"
		} else if e := h.talks.Receive(person, p); e != nil {
			if !final(e.Code) {
				left = true
				continue
			}
			code = e.Code
		}
		if parcelID.MatchString(p.ID) {
			got = append(got, receipt{p.ID, code})
		}
	}
	return got, left
}

// posting sends what waits for the hub of r, one message at a time.
// shortcut: a message that cannot be taken now holds back the ones after it; queue by conversation if that is felt.
func (h *Hub) posting(ctx context.Context, r peers.Reach) {
	changed, _, done := h.talks.listen("post:" + r.Name)
	defer done()
	var b backoff
	for ctx.Err() == nil {
		var list []Parcel
		if !h.pausedByUs(r.Project, r.Name) {
			list = h.talks.Outgoing(r.Name)
		}
		if len(list) == 0 {
			select {
			case <-changed:
			case <-ctx.Done():
			case <-time.After(meetScan): // the end of a pause changes nothing in the store
			}
			continue
		}
		// reach.json is read again only now and then by meet: a forgotten or changed entry gets nothing
		if now, e := peers.FindProject(h.dir, r.Project, r.Name); e != nil || now != r {
			pause(ctx, meetScan)
			continue
		}
		p := list[0]
		var result json.RawMessage
		s := h.ask(ctx, r, "SendMessage", messageForm{messageOf(p, "ROLE_USER", contextID(h.seal.Public(), p.From, r.HubKey, p.To))}, linkWait, &result)
		var e *errs.Error
		if s.ok || s.code != "" {
			e = h.talks.Delivered(r.Name, []receipt{{p.ID, s.code}})
		}
		if !s.ok && s.code == "" || e != nil {
			pause(ctx, b.after(s))
			continue
		}
		b = 0
	}
}
