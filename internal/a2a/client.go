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

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/value"
)

const (
	maxBody   = 10 << 20 // as for HTTP
	maxQuoted = 64 << 10 // of an agent's text in an error; the runtime scrubs it, then cuts it shorter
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
	Token, Basic  string // a bearer token, or basic auth's encoded user:password
	WantData, Raw bool
	Allow         func(host string) bool // whether the action may call host; asked before every request
}

func fail(msg, fix string) *errs.Error { return errs.New("a2a_error", msg, fix) }

// FetchCard reads the agent card of the server at agentURL.
func FetchCard(ctx context.Context, do Doer, agentURL string) (*Card, error) {
	u, err := webURL(agentURL)
	if err != nil {
		return nil, err
	}
	b, err := send(ctx, do, http.MethodGet, u.ResolveReference(&url.URL{Path: cardPath}), "", "", nil)
	if err != nil {
		return nil, err
	}
	var c Card
	if json.Unmarshal(b, &c) != nil {
		return nil, fail("the agent card of "+u.Host+" is not a JSON agent card", "check that the URL is an A2A agent's")
	}
	return &c, nil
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
}

// Ask sends r.Text to the agent and waits for its answer. SendMessage goes out once: A2A does not promise
// that a second one is not a second task.
func Ask(ctx context.Context, do Doer, r Request) (any, error) {
	home, err := webURL(r.URL)
	if err != nil {
		return nil, err
	}
	if err := allowed(r, home); err != nil {
		return nil, err
	}
	card, err := FetchCard(ctx, do, r.URL)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(card.SupportedInterfaces, func(f Interface) bool {
		return (f.ProtocolBinding == jsonrpc || f.ProtocolBinding == httpJSON) && (f.ProtocolVersion == "" || strings.HasPrefix(f.ProtocolVersion, "1."))
	})
	if i < 0 {
		return nil, fail(home.Host+" offers no interface that speaks A2A 1.x over JSON-RPC or HTTP+JSON", "ask the agent's owner for one of those bindings")
	}
	s := &session{do: do, iface: card.SupportedInterfaces[i]}
	if s.url, err = webURL(s.iface.URL); err != nil {
		return nil, err
	}
	if err := allowed(r, s.url); err != nil { // the card may name any host
		return nil, err
	}
	if home.Scheme == "https" && s.url.Scheme != "https" {
		return nil, fail("the card of "+home.Host+" points to plain http", "ask the agent's owner for an https interface")
	}
	switch {
	case r.Token != "":
		s.auth = "Bearer " + r.Token
	case r.Basic != "":
		s.auth = "Basic " + r.Basic
	}

	msg := Message{MessageID: rand.Text(), Role: "ROLE_USER", Parts: []Part{{Text: &r.Text}}}
	result, err := s.sendMessage(ctx, msg)
	if err != nil {
		return nil, err
	}
	var one struct{ Task, Message json.RawMessage }
	if json.Unmarshal(result, &one) != nil || present(one.Task) == present(one.Message) {
		return nil, odd(home.Host)
	}
	if present(one.Message) {
		var m Message
		if json.Unmarshal(one.Message, &m) != nil {
			return nil, odd(home.Host)
		}
		return output(r, one.Message, m.Parts)
	}
	raw := one.Task
	for wait := firstPoll; ; wait = min(wait*2, maxPoll) {
		var t Task
		if json.Unmarshal(raw, &t) != nil {
			return nil, odd(home.Host)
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
			return nil, odd(home.Host)
		}
		if t.ID == "" {
			return nil, odd(home.Host)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		if raw, err = s.getTask(ctx, t.ID); err != nil {
			return nil, err
		}
	}
}

func present(b json.RawMessage) bool { return len(b) > 0 && string(b) != "null" }

func odd(host string) *errs.Error {
	return fail(host+" gave an answer that is not A2A 1.0", "check that the agent speaks A2A 1.0")
}

func quote(s string) string {
	return strings.ToValidUTF8(s[:min(len(s), maxQuoted)], "?")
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

func (s *session) sendMessage(ctx context.Context, m Message) ([]byte, error) {
	params := map[string]any{"message": m}
	if s.iface.ProtocolBinding == jsonrpc {
		return s.rpc(ctx, "SendMessage", params)
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return send(ctx, s.do, http.MethodPost, s.rest("message:send"), "application/a2a+json", s.auth, b)
}

// getTask returns the task itself in both bindings.
func (s *session) getTask(ctx context.Context, id string) (json.RawMessage, error) {
	if s.iface.ProtocolBinding == jsonrpc {
		return s.rpc(ctx, "GetTask", map[string]any{"id": id})
	}
	return send(ctx, s.do, http.MethodGet, s.rest("tasks", id), "", s.auth, nil)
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
	reply, err := send(ctx, s.do, http.MethodPost, s.url, "application/json", s.auth, b)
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
		return nil, odd(s.url.Host)
	case r.Error != nil:
		return nil, fail(s.url.Host+" refused "+method+": "+strconv.Itoa(r.Error.Code)+" "+quote(r.Error.Message), "read the agent's message; check the request and the auth")
	case !present(r.Result):
		return nil, odd(s.url.Host)
	}
	return r.Result, nil
}

// send makes one request. Its errors never hold the URL, whose query may hold a secret.
func send(ctx context.Context, do Doer, method string, u *url.URL, contentType, auth string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fail("cannot build the request to "+u.Host, "check the agent's URL")
	}
	req.Header.Set("A2A-Version", "1.0")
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
