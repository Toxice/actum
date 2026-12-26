package hub

// Two hubs that meet (sessions design 5 and 6). The one that connected with a link posts its messages to the other
// and fetches what the other has for it, with a request that is held. Whatever either side says is hostile.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/serve"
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
	meetDenied = time.Minute // after 401 or 404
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

type wireMessage struct {
	ID    string     `json:"messageId"`
	Role  string     `json:"role"`
	Parts []wirePart `json:"parts"`
	Meta  *wireMeta  `json:"metadata,omitempty"`
}

type wirePart struct {
	Text string `json:"text"`
}

type wireMeta struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Person bool   `json:"person"`
}

type messageForm struct {
	Message wireMessage `json:"message"`
}

type fetchForm struct {
	Got      []receipt       `json:"got"`
	Known    string          `json:"known"`
	Sessions []RemoteSession `json:"sessions"`
}

type fetched struct {
	Messages []Parcel        `json:"messages"`
	Sessions []RemoteSession `json:"sessions"`
	Digest   string          `json:"digest"`
}

func rpcAnswer(w http.ResponseWriter, status int, id json.RawMessage, key string, v any) {
	answer(w, status, map[string]any{"jsonrpc": "2.0", "id": id, key: v})
}

// rpcRefuse sends one of our codes and nothing else.
func rpcRefuse(w http.ResponseWriter, status int, id json.RawMessage, code string) {
	rpcAnswer(w, status, id, "error", map[string]any{"code": -32000, "message": code})
}

// sessions is POST /sessions. Reading the body takes a place among the requests in progress; a held fetch takes none.
func (d *door) sessions(w http.ResponseWriter, r *http.Request) {
	key := serve.Bearer(r)
	c, ok := d.book.Who(key)
	if !ok {
		d.badKeyGiven(key)
		unauthorized(w)
		return
	}
	if c.Other { // not a person's hub: it has actions, and no sessions
		notFound(w)
		return
	}
	if !d.enter(c.Name) {
		tooMany(w, busyRetry, "too many requests are in progress")
		return
	}
	leave := sync.OnceFunc(func() { d.leave(c.Name) })
	defer leave()
	var f struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, callBody))
	if ct != "application/json" || err != nil || !json.Valid(raw) || !a2a.OneReading(raw) || json.Unmarshal(raw, &f) != nil {
		rpcRefuse(w, http.StatusBadRequest, nil, "validation_error")
		return
	}
	// the body may take long to arrive, so the key is looked at again
	if !d.stillHolds(key, c.Name) {
		unauthorized(w)
		return
	}
	switch f.Method {
	case "SendMessage":
		d.message(w, c.Name, f.ID, f.Params)
	case "actum/fetch":
		d.fetch(w, r, c.Name, key, f.ID, f.Params, leave)
	default:
		rpcRefuse(w, http.StatusOK, f.ID, "validation_error")
	}
}

func (d *door) stillHolds(key, conn string) bool {
	now, ok := d.book.Who(key)
	return ok && now.Name == conn
}

// message takes one message, and one call of the hour.
func (d *door) message(w http.ResponseWriter, conn string, id, params json.RawMessage) {
	var f messageForm
	if json.Unmarshal(params, &f) != nil || len(f.Message.Parts) != 1 || f.Message.Meta == nil {
		rpcRefuse(w, http.StatusOK, id, "validation_error")
		return
	}
	if _, retry, ok := d.book.Take(conn); !ok {
		if retry <= 0 { // removed or paused a moment ago
			unauthorized(w)
			return
		}
		serve.SetRetryAfter(w, retry)
		rpcRefuse(w, http.StatusTooManyRequests, id, "too_many_requests")
		return
	}
	m := f.Message
	e := d.talks.Receive(conn, Parcel{ID: m.ID, From: m.Meta.From, To: m.Meta.To, Text: m.Parts[0].Text, Person: m.Meta.Person})
	switch {
	case e == nil:
		rpcAnswer(w, http.StatusOK, id, "result", messageForm{wireMessage{ID: m.ID, Role: "ROLE_AGENT", Parts: []wirePart{{"received"}}}})
	case final(e.Code):
		rpcRefuse(w, http.StatusOK, id, e.Code)
	case e.Code == "too_many_requests": // of the conversation: its retries must not use up the hour
		d.book.GiveBack(conn)
		serve.SetRetryAfter(w, hourRetry)
		rpcRefuse(w, http.StatusTooManyRequests, id, e.Code)
	default:
		d.book.GiveBack(conn)
		rpcRefuse(w, http.StatusInternalServerError, id, "internal_error")
	}
}

// fetch takes what they stored and what they share, then holds until there is something for them.
func (d *door) fetch(w http.ResponseWriter, r *http.Request, conn, key string, id, params json.RawMessage, leave func()) {
	var f fetchForm
	if len(params) > 0 && json.Unmarshal(params, &f) != nil {
		rpcRefuse(w, http.StatusOK, id, "validation_error")
		return
	}
	d.talks.SetRemote(conn, f.Sessions)
	got := slices.DeleteFunc(f.Got[:min(len(f.Got), maxParcels)], func(g receipt) bool { return g.Code != "" && !final(g.Code) })
	if len(got) > 0 {
		_ = d.talks.Delivered(conn, got) // not saved: they are handed out again, and the other hub drops the copies
	}
	leave() // the held request takes no place
	ctx, cancel := context.WithTimeout(r.Context(), fetchWait)
	defer cancel()
	out, offered, sum := d.talks.Fetch(ctx, conn, f.Known)
	if d.stopping.Load() {
		refuse(w, http.StatusServiceUnavailable, "hub_stopping", "the hub is stopping", "try again later")
		return
	}
	if !d.stillHolds(key, conn) { // paused or removed while it was held
		unauthorized(w)
		return
	}
	if out == nil {
		out = []Parcel{}
	}
	rpcAnswer(w, http.StatusOK, id, "result", fetched{out, offered, sum})
}

// meet keeps one loop for each entry of reach.json, until ctx ends.
func (h *Hub) meet(ctx context.Context) {
	type loop struct {
		reach peers.Reach
		stop  context.CancelFunc
	}
	running := map[string]loop{}
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		if list, err := peers.List(h.dir); err == nil { // a damaged file shows as a problem in State
			for name, l := range running {
				if !slices.Contains(list, l.reach) {
					l.stop()
					delete(running, name)
				}
			}
			for _, r := range list {
				if _, ok := running[r.Name]; !ok && goodName(r.Name) {
					child, stop := context.WithCancel(ctx)
					running[r.Name] = loop{r, stop}
					wg.Go(func() { h.fetching(child, r) })
					wg.Go(func() { h.posting(child, r) })
				}
			}
		}
		if !pause(ctx, meetScan) {
			return // which ended the children too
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

// pausedByUs says whether the user paused the connection of name: then nothing goes there or comes from there.
func (h *Hub) pausedByUs(name string) bool {
	conns, _, _ := h.book.Snapshot()
	return slices.ContainsFunc(conns, func(c Connection) bool { return c.Name == name && c.Paused })
}

// heardBack is what the other hub did with one request. ok: it gave a result. code: its last word about a message.
type heardBack struct {
	ok     bool
	status int
	code   string
	retry  time.Duration
}

// ask sends one request to the hub of r. Its texts are never shown or kept.
func ask(ctx context.Context, r peers.Reach, method string, params any, wait time.Duration, out any) (s heardBack) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return s
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", r.URL+"/sessions", bytes.NewReader(body))
	if err != nil {
		return s
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Key)
	resp, err := a2a.NoRedirect.Do(req)
	if err != nil {
		return s
	}
	defer resp.Body.Close()
	s.status = resp.StatusCode
	if s.status == http.StatusTooManyRequests {
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		s.retry = time.Duration(min(max(seconds, 0), 3600)) * time.Second
	}
	var got struct {
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	if s.status != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, meetAnswer)).Decode(&got) != nil {
		return s
	}
	switch {
	case got.Error != nil:
		if final(got.Error.Message) {
			s.code = got.Error.Message
		}
	case len(got.Result) > 0 && string(got.Result) != "null":
		s.ok = json.Unmarshal(got.Result, out) == nil
	}
	return s
}

// backoff is how long the last pause after an error was.
type backoff time.Duration

func (b *backoff) after(s heardBack) time.Duration {
	switch {
	case s.status == http.StatusUnauthorized || s.status == http.StatusNotFound: // or they run an older ActumHub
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
		if h.pausedByUs(r.Name) {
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
		s := ask(held, r, "actum/fetch", fetchForm{got, known, offer}, fetchWait+linkWait, &f)
		ours := !s.ok && held.Err() != nil
		cancel()
		done()
		switch now, e := peers.Find(h.dir, r.Name); {
		case ours:
			pause(ctx, meetGap)
		case !s.ok:
			if e == nil && now == r { // or a forgotten one would be listed again
				h.talks.Lost(r.Name, asked)
			}
			pause(ctx, b.after(s))
		case e != nil || now != r || h.pausedByUs(r.Name): // forgotten or paused while it was held
			pause(ctx, meetGap)
		default:
			var left bool
			got, left = h.take(ctx, r.Name, f)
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
func (h *Hub) take(ctx context.Context, person string, f fetched) (got []receipt, left bool) {
	h.talks.SetRemote(person, f.Sessions)
	for _, p := range f.Messages[:min(len(f.Messages), maxParcels)] {
		if ctx.Err() != nil { // the hub stops: what is not reported is given out again
			return got, true
		}
		var code string
		if e := h.talks.Receive(person, p); e != nil {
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
		if !h.pausedByUs(r.Name) {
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
		if now, e := peers.Find(h.dir, r.Name); e != nil || now != r {
			pause(ctx, meetScan)
			continue
		}
		p := list[0]
		var result json.RawMessage
		s := ask(ctx, r, "SendMessage", messageForm{wireMessage{p.ID, "ROLE_USER", []wirePart{{p.Text}}, &wireMeta{p.From, p.To, p.Person}}}, linkWait, &result)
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
