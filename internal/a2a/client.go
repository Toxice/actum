package a2a

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/value"
)

const (
	maxBody   = 10 << 20 // as for HTTP
	pollFails = 5        // checks on a task that may fail in a row
)

// The pauses between checks on a task; vars so that a test can shorten them.
var (
	firstPoll = 500 * time.Millisecond
	maxPoll   = 5 * time.Second
)

// Doer sends one request. It must not follow redirects, so no host is called that was not checked.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// NoRedirect is the Doer for real calls.
var NoRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Request is one ASK.
type Request struct {
	URL, Text     string
	Peer          string          // "name/agent/action" of a connected agent; "" is a web address
	Data          json.RawMessage // a record, sent as one data part instead of Text
	Now           bool            // ask for the task at once, then check on it
	Token, Basic  string          // a bearer token, or basic auth's encoded user:password
	WantData, Raw bool
	Allow         func(host string) bool // whether the action may call host; asked before every request
	Named         func(host string) bool // whether its allow writes this very host: needed to take credentials elsewhere
}

func fail(msg, fix string) *errs.Error { return errs.New("a2a_error", msg, fix) }

// FetchCard reads the agent card of the server at agentURL. A URL with a path is asked for the card under that path, with auth; else, or when no card is there, the host's
// root is asked, without it.
func FetchCard(ctx context.Context, do Doer, agentURL, auth string) (*Card, error) {
	u, err := webURL(agentURL)
	if err != nil {
		return nil, err
	}
	if strings.Trim(u.Path, "/") != "" {
		c, answered, err := card(ctx, do, under(u), auth)
		if err == nil && (c.URL != "" || len(c.SupportedInterfaces) > 0) || err != nil && !answered {
			return c, err
		}
	}
	c, _, err := card(ctx, do, u.ResolveReference(&url.URL{Path: cardPath}), "")
	return c, err
}

// under is where the card of the agent at u's own path is. The query is not sent: it is the endpoint's.
func under(u *url.URL) *url.URL {
	c := u.JoinPath(cardPath)
	c.RawQuery = ""
	return c
}

// card reads one agent card. answered reports that the server replied, so asking elsewhere makes sense.
func card(ctx context.Context, do Doer, u *url.URL, auth string) (_ *Card, answered bool, _ error) {
	b, err := send(ctx, do, http.MethodGet, u, "", auth, "1.0", nil)
	if err != nil {
		var e *errs.Error
		return nil, errors.As(err, &e) && e.Status != 0, err
	}
	var c Card
	if json.Unmarshal(b, &c) != nil {
		return nil, true, fail("the agent card of "+u.Host+" is not a JSON agent card", "check that the URL is an A2A agent's")
	}
	if c.URL != "" { // a 0.3 card names its interfaces its own way
		version, transport := c.ProtocolVersion, c.PreferredTransport
		if version == "" {
			version = "0.3.0"
		}
		if transport == "" {
			transport = jsonrpc
		}
		c.SupportedInterfaces = append(c.SupportedInterfaces, Interface{URL: c.URL, ProtocolBinding: transport, ProtocolVersion: version})
		for _, a := range c.AdditionalInterfaces {
			c.SupportedInterfaces = append(c.SupportedInterfaces, Interface{URL: a.URL, ProtocolBinding: a.Transport, ProtocolVersion: version})
		}
	}
	return &c, true, nil
}

// origin is scheme, host and port: another port of a host is another program.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

func webURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return nil, fail("an agent's address must be an http or https URL", `write the full URL, such as "https://agent.example.com"`)
	}
	return u, nil
}

func allowed(r Request, u *url.URL) error {
	if h := u.Hostname(); !r.Allow(h) {
		return errs.New("permission_denied", "the action may not call "+h, `add: allow { net = ["`+h+`"] }`)
	}
	return nil
}

// session is one card's chosen interface.
type session struct {
	do    Doer
	auth  string
	iface Interface
	url   *url.URL
	old   bool // it speaks 0.3
}

func (s *session) version() string {
	if s.old {
		return "0.3"
	}
	return "1.0"
}

// choose is the first usable 1.x interface, else the first usable 0.3 one.
func choose(list []Interface) (Interface, bool, bool) {
	for _, old := range []bool{false, true} {
		for _, f := range list {
			v := f.ProtocolVersion
			speaks := v == "" || strings.HasPrefix(v, "1.")
			if old {
				speaks = v == "0.3" || strings.HasPrefix(v, "0.3.")
			}
			if speaks && (f.ProtocolBinding == jsonrpc || f.ProtocolBinding == httpJSON) {
				return f, old, true
			}
		}
	}
	return Interface{}, false, false
}

// Ask sends r.Text, or r.Data, to the agent and waits for its answer. SendMessage goes out once: A2A does not
// promise that a second one is not a second task.
func Ask(ctx context.Context, do Doer, r Request) (any, error) {
	home, err := webURL(r.URL)
	if err != nil {
		return nil, err
	}
	if err := allowed(r, home); err != nil {
		return nil, err
	}
	auth := ""
	switch {
	case r.Token != "":
		auth = "Bearer " + r.Token
	case r.Basic != "":
		auth = "Basic " + r.Basic
	}
	var found *Card
	if r.Peer != "" { // a peer's card is under its own path, nowhere else
		found, _, err = card(ctx, do, under(home), auth)
	} else {
		found, err = FetchCard(ctx, do, r.URL, auth)
	}
	if err != nil {
		return nil, err
	}
	iface, old, ok := choose(found.SupportedInterfaces)
	if !ok {
		return nil, fail(home.Host+" offers no interface that speaks A2A 1.x or 0.3 over JSON-RPC or HTTP+JSON", "ask the agent's owner for one of those")
	}
	s := &session{do: do, auth: auth, iface: iface, old: old}
	if s.url, err = webURL(s.iface.URL); err != nil {
		return nil, err
	}
	if r.Peer != "" && origin(s.url) != origin(home) { // the key goes to the stored address only
		return nil, fail("the card of "+home.Host+" points to another address, "+s.url.Host, "connect to it again in the hub: ostio hub")
	}
	if err := allowed(r, s.url); err != nil { // the card may name any host
		return nil, err
	}
	if home.Scheme == "https" && s.url.Scheme != "https" {
		return nil, fail("the card of "+home.Host+" points to plain http", "ask the agent's owner for an https interface")
	}
	// the card may name any host, so another host takes the credentials only when allow names it
	if h := s.url.Hostname(); s.auth != "" && !strings.EqualFold(h, home.Hostname()) && (r.Named == nil || !r.Named(h)) {
		return nil, errs.New("permission_denied", "the card of "+home.Host+" sends the credentials to another host, "+h, `add: allow { net = ["`+h+`"] }`)
	}

	part := Part{Text: &r.Text}
	if r.Data != nil {
		part = Part{Data: r.Data}
	}
	var msg any = Message{MessageID: rand.Text(), Role: "ROLE_USER", Parts: []Part{part}}
	if s.old {
		msg = message03(rand.Text(), part, s.iface.ProtocolBinding == jsonrpc)
	}
	result, err := s.sendMessage(ctx, msg, r.Now)
	if err != nil {
		return nil, err
	}
	var one struct{ Task, Message json.RawMessage }
	if json.Unmarshal(result, &one) != nil || present(one.Task) == present(one.Message) {
		return nil, s.odd()
	}
	if present(one.Message) {
		var m Message
		if json.Unmarshal(one.Message, &m) != nil {
			return nil, s.odd()
		}
		return output(r, one.Message, m.Parts)
	}
	raw := one.Task
	last := &lastTry{Doer: s.do}
	s.do = last // from here a request that fails may be sent again: it only reads
	for wait := firstPoll; ; wait = min(wait*2, maxPoll) {
		var t Task
		if json.Unmarshal(raw, &t) != nil {
			return nil, s.odd()
		}
		switch state := strings.TrimPrefix(t.Status.State, "TASK_STATE_"); state {
		case "COMPLETED":
			return output(r, raw, t.parts())
		case "FAILED", "REJECTED", "CANCELED", "INPUT_REQUIRED", "AUTH_REQUIRED":
			why := ""
			if m := t.Status.Message; m != nil {
				why = ": " + quote(joinText(m.Parts))
			}
			return nil, fail("the agent's task ended in the state TASK_STATE_"+state+why, "change the request, or handle it with .catch(\"a2a_error\", ...)")
		case "SUBMITTED", "WORKING":
		default:
			return nil, s.odd()
		}
		if t.ID == "" {
			return nil, s.odd()
		}
		pause := wait
		for failed := 1; ; failed++ {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(pause):
			}
			if raw, err = s.getTask(ctx, t.ID); err == nil {
				break
			}
			if ctx.Err() != nil { // whatever the last answer was
				return nil, ctx.Err()
			}
			if !last.passing || failed == pollFails {
				return nil, err
			}
			wait = min(wait*2, maxPoll)
			pause = max(wait, last.after)
		}
	}
}

// lastTry notes whether the last request failed in a way that may pass: the network, or a status that says so.
type lastTry struct {
	Doer
	passing bool
	after   time.Duration // the Retry-After of that answer, at most maxPoll
}

func (l *lastTry) Do(req *http.Request) (*http.Response, error) {
	resp, err := l.Doer.Do(req)
	l.passing, l.after = err != nil, 0
	if err != nil {
		return resp, err
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		l.passing = true
		n, _ := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 64) // too long a number gives the largest
		l.after = min(time.Duration(min(n, 3600))*time.Second, maxPoll)
	case http.StatusOK:
		resp.Body = &tryBody{resp.Body, l} // it can still break off on the way
	}
	return resp, nil
}

type tryBody struct {
	io.ReadCloser
	of *lastTry
}

func (b *tryBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.of.passing = true
	}
	return n, err
}

func present(b json.RawMessage) bool { return len(b) > 0 && string(b) != "null" }

func (s *session) odd() *errs.Error {
	return fail(s.url.Host+" gave an answer that is not A2A "+s.version(), "check that the agent speaks A2A "+s.version())
}

func quote(s string) string {
	return strings.ToValidUTF8(s, "?") // whole: the runtime scrubs it, then cuts it
}

// parts are what a finished task answers: its artifacts, else its closing message.
func (t Task) parts() []Part {
	var out []Part
	for _, a := range t.Artifacts {
		out = append(out, a.Parts...)
	}
	if out == nil && t.Status.Message != nil {
		out = t.Status.Message.Parts
	}
	return out
}

func joinText(parts []Part) string {
	var text []string
	for _, p := range parts {
		if p.Text != nil {
			text = append(text, *p.Text)
		}
	}
	return strings.Join(text, "\n")
}

// output is the whole answer for raw(), the first data part before .check(T), else the text parts joined.
func output(r Request, whole json.RawMessage, parts []Part) (any, error) {
	data := slices.IndexFunc(parts, func(p Part) bool { return present(p.Data) })
	switch {
	case r.Raw:
	case r.WantData && data >= 0:
		whole = parts[data].Data
	default:
		if data >= 0 && !slices.ContainsFunc(parts, func(p Part) bool { return p.Text != nil }) {
			return nil, fail("the agent answered with data and no text", "add .check(T) after ASK to read the data")
		}
		return joinText(parts), nil
	}
	v, err := value.Unmarshal(whole)
	if err != nil {
		return nil, fail("the agent's answer cannot be read: "+quote(err.Error()), "ask for a smaller, flatter answer")
	}
	return v, nil
}

func (s *session) sendMessage(ctx context.Context, m any, now bool) ([]byte, error) {
	params := map[string]any{"message": m}
	if now && s.old {
		params["configuration"] = map[string]any{"blocking": false}
	} else if now {
		params["configuration"] = map[string]any{"returnImmediately": true}
	}
	rpc, method, contentType := s.iface.ProtocolBinding == jsonrpc, "SendMessage", "application/a2a+json"
	path := []string{"message:send"}
	if s.old {
		method, contentType, path = "message/send", "application/json", []string{"v1", "message:send"}
	}
	var result []byte
	var err error
	if rpc {
		result, err = s.rpc(ctx, method, params)
	} else {
		var b []byte
		if b, err = json.Marshal(params); err == nil {
			result, err = send(ctx, s.do, http.MethodPost, s.rest(path...), contentType, s.auth, s.version(), b)
		}
	}
	if err == nil && s.old {
		result = sendResultFrom03(result, rpc)
	}
	return result, err
}

// getTask returns the task itself in both bindings, in the 1.0 shape.
func (s *session) getTask(ctx context.Context, id string) (json.RawMessage, error) {
	rpc, method, path := s.iface.ProtocolBinding == jsonrpc, "GetTask", []string{"tasks", id}
	if s.old {
		method, path = "tasks/get", []string{"v1", "tasks", id}
	}
	var task json.RawMessage
	var err error
	if rpc {
		task, err = s.rpc(ctx, method, map[string]any{"id": id})
	} else {
		task, err = send(ctx, s.do, http.MethodGet, s.rest(path...), "", s.auth, s.version(), nil)
	}
	if err == nil && s.old {
		task = taskFrom03(task, s.iface.ProtocolBinding == jsonrpc)
	}
	return task, err
}

func (s *session) rest(path ...string) *url.URL {
	if s.iface.Tenant != "" {
		path = append([]string{s.iface.Tenant}, path...)
	}
	for i, p := range path {
		path[i] = url.PathEscape(p)
	}
	return s.url.JoinPath(path...)
}

func (s *session) rpc(ctx context.Context, method string, params map[string]any) ([]byte, error) {
	if s.iface.Tenant != "" {
		params["tenant"] = s.iface.Tenant
	}
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	reply, err := send(ctx, s.do, http.MethodPost, s.url, "application/json", s.auth, s.version(), b)
	if err != nil {
		return nil, err
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	switch {
	case json.Unmarshal(reply, &r) != nil:
		return nil, s.odd()
	case r.Error != nil:
		return nil, fail(s.url.Host+" refused "+method+": "+strconv.Itoa(r.Error.Code)+" "+quote(r.Error.Message), "read the agent's message; check the request and the auth")
	case !present(r.Result):
		return nil, s.odd()
	}
	return r.Result, nil
}

// send makes one request. Its errors never hold the URL, whose query may hold a secret.
func send(ctx context.Context, do Doer, method string, u *url.URL, contentType, auth, version string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fail("cannot build the request to "+u.Host, "check the agent's URL")
	}
	req.Header.Set("A2A-Version", version)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := do.Do(req)
	var b []byte
	if err == nil {
		defer resp.Body.Close()
		b, err = io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fail("calling "+u.Host+" failed: "+err.Error(), "check the host name, the network and that the agent is running")
	}
	if len(b) > maxBody {
		return nil, errs.New("too_large", "the answer from "+u.Host+" is larger than 10 MB", "ask the agent for less")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := fail(u.Host+" returned "+strconv.Itoa(resp.StatusCode)+": "+quote(string(b)), "check the URL and the auth; redirects are not followed")
		e.Status = resp.StatusCode
		return nil, e
	}
	return b, nil
}
