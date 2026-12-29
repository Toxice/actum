package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
	"github.com/toxice/ostio-cli/internal/serve"
)

// rpcForm is the sealed JSON request inside POST /rpc.
type rpcForm struct {
	Op      string          `json:"op"`
	Agent   string          `json:"agent,omitempty"`
	Action  string          `json:"action,omitempty"`
	Request json.RawMessage `json:"request,omitempty"`
}

func (d *door) projectAllowed(c Connection) bool {
	if c.Project == "" {
		return true
	}
	return c.Project == d.activeProjectID()
}

func (d *door) whoAction(head seal.Head) (Connection, bool) {
	c, ok := d.book.Who(head.Key)
	if !ok || !d.projectAllowed(c) {
		return Connection{}, false
	}
	return c, true
}

func (d *door) whoSession(head seal.Head) (Connection, bool) {
	c, ok := d.book.WhoSession(head.Key)
	if !ok || !d.projectAllowed(c) {
		return Connection{}, false
	}
	return c, true
}

// HandleSealed implements relay.EnvelopeHandler, feeding sealed envelopes from a blind relay
// directly into the door's HPKE pipeline without touching plaintext on the relay.
func (d *door) HandleSealed(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
	sr, ok := d.sealedRouteFor(route)
	if !ok {
		return nil, errs.New("bad_route", "unsupported sealed route "+route, "update Ostio on both computers")
	}
	r := bytes.NewReader(envelope)
	o, err := d.seal.Open(route, r)
	if err != nil {
		return nil, errs.New("not_sealed", "envelope is not sealed for this hub", "verify the peer hub key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://relay.local"+route, r)
	if err != nil {
		return nil, errs.New("internal_error", err.Error(), "")
	}
	req.Header.Set("Content-Type", seal.ContentType)
	plain, err := json.Marshal(d.opened(req, o, sr))
	if err != nil {
		plain = []byte(`{"status":500}`)
	}
	return seal.Answer(o.AnswerKey, plain), nil
}

func (d *door) sealedRouteFor(route string) (sealedRoute, bool) {
	switch route {
	case "/sessions":
		return sealedRoute{most: callBody, once: true, who: d.whoSession, serve: d.sessions}, true
	case "/rpc":
		return sealedRoute{most: callBody, once: true, who: d.whoAction, serve: d.rpc}, true
	case "/files":
		return sealedRoute{most: connectBody, once: true, who: d.whoSession, serve: d.files}, true
	case "/pair/propose":
		return sealedRoute{most: connectBody, serve: d.pairPropose}, true
	case "/pair/commit":
		return sealedRoute{most: connectBody, serve: d.pairCommit}, true
	case "/pair/status":
		return sealedRoute{most: connectBody, serve: d.pairStatus}, true
	}
	return sealedRoute{}, false
}

// rpc serves sealed POST /rpc for offers, agent cards, and A2A JSON-RPC tool calls over a blind relay.
func (d *door) rpc(r *http.Request, c *sealedCall) sealedReply {
	if !json.Valid(c.body) {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	var f rpcForm
	if err := json.Unmarshal(c.body, &f); err != nil {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	// Re-check connection & active project before executing.
	nowConn, ok := d.whoAction(c.head)
	if !ok || nowConn.Project != c.conn.Project || nowConn.Name != c.conn.Name {
		return sayError(http.StatusUnauthorized, "unauthorized")
	}
	c.conn = nowConn

	switch f.Op {
	case "offers":
		return say(http.StatusOK, map[string]any{"actions": d.offersList(c.conn)})

	case "card":
		if !errs.Snake.MatchString(f.Agent) || !errs.Snake.MatchString(f.Action) {
			return sayError(http.StatusNotFound, "not_found")
		}
		rt, ok := d.may(c.conn, f.Agent, f.Action)
		if !ok {
			return sayError(http.StatusNotFound, "not_found")
		}
		cardURL := "https://ostio.invalid/agents/" + f.Agent + "/" + f.Action
		b, err := json.Marshal(a2a.BuildCard(rt.Prog, f.Action, cardURL, true))
		if err != nil {
			return sayError(http.StatusInternalServerError, "internal_error")
		}
		scrubbed := []byte(rt.ScrubText(string(b)))
		if !json.Valid(scrubbed) {
			return sayError(http.StatusInternalServerError, "internal_error")
		}
		return sealedReply{Status: http.StatusOK, Body: scrubbed}

	case "send", "get_task", "cancel_task":
		if !errs.Snake.MatchString(f.Agent) || !errs.Snake.MatchString(f.Action) {
			return sayError(http.StatusNotFound, "not_found")
		}
		if len(f.Request) == 0 || !json.Valid(f.Request) {
			return sayError(http.StatusBadRequest, "bad_request")
		}
		if !rpcOpMatchesMethod(f.Op, f.Request) {
			return sayError(http.StatusBadRequest, "bad_request")
		}
		rt, ok := d.may(c.conn, f.Agent, f.Action)
		if !ok {
			return sayError(http.StatusNotFound, "not_found")
		}
		key := c.head.Key
		allowed := func() bool {
			cur, ok := d.whoAction(c.head)
			if !ok || cur.Project != c.conn.Project || cur.Name != c.conn.Name {
				return false
			}
			again, ok := d.may(cur, f.Agent, f.Action)
			return ok && again == rt
		}
		done := func(e Event) {
			if len(key) >= ownKeyLength {
				e.Text = strings.ReplaceAll(e.Text, key, "***")
			}
			d.activity.Add(e)
		}
		backend := counted{
			Backend: d.tasks.For(rt, f.Agent, f.Action, c.conn.Name, allowed, done),
			book:    d.book,
			project: c.conn.Project,
			conn:    c.conn.Name,
		}
		synReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://relay.local/agents/"+f.Agent+"/"+f.Action, bytes.NewReader(f.Request))
		if err != nil {
			return sayError(http.StatusInternalServerError, "internal_error")
		}
		synReq.Header.Set("Content-Type", "application/json")
		if c.head.Version != "" {
			synReq.Header.Set("A2A-Version", c.head.Version)
		}
		rec := newMemResponse()
		serve.A2AHandler(rt, backend, callBody).ServeHTTP(rec, synReq)
		rep := sealedReply{Status: rec.status, Body: rec.body.Bytes()}
		if retry := rec.header.Get("Retry-After"); retry != "" {
			rep.Retry, _ = strconv.Atoi(retry)
		}
		return rep

	default:
		return sayError(http.StatusBadRequest, "bad_request")
	}
}

func rpcOpMatchesMethod(op string, raw json.RawMessage) bool {
	var m struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	switch op {
	case "send":
		return m.Method == "SendMessage" || m.Method == "message/send"
	case "get_task":
		return m.Method == "GetTask" || m.Method == "tasks/get"
	case "cancel_task":
		return m.Method == "CancelTask" || m.Method == "tasks/cancel"
	}
	return false
}

// memResponse captures an http.Handler response in memory for sealed /rpc replies.
type memResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newMemResponse() *memResponse {
	return &memResponse{header: http.Header{}, status: http.StatusOK}
}

func (m *memResponse) Header() http.Header         { return m.header }
func (m *memResponse) WriteHeader(status int)      { m.status = status }
func (m *memResponse) Write(b []byte) (int, error) { return m.body.Write(b) }

// toSealedPeer sends a sealed request to r via its blind relay when r.Relay is set,
// or directly to r.URL otherwise.
func (h *Hub) toSealedPeer(ctx context.Context, client *http.Client, r peers.Reach, route string, head seal.Head, body []byte, most int64) (sealedReply, bool, error) {
	if r.Relay == "" {
		return h.toSealed(ctx, client, r.URL, route, r.HubKey, head, body, most)
	}
	return h.toSealedViaRelay(ctx, r.Relay, route, r.HubKey, head, body)
}

func (h *Hub) toSealedViaRelay(ctx context.Context, relayURL, route, hubKey string, head seal.Head, body []byte) (reply sealedReply, sealed bool, err error) {
	head.Time = h.now().Unix()
	data, answerKey, err := seal.Request(hubKey, route, head, body)
	if err != nil {
		return reply, false, err
	}
	rawAns, re := h.relaySenderClient().Send(ctx, relayURL, hubKey, route, data)
	if re != nil {
		reply.Status = re.Status
		if re.Status == 0 {
			return reply, false, re
		}
		return reply, false, nil
	}
	var inside sealedReply
	if plain, err := seal.OpenAnswer(answerKey, rawAns); err != nil || json.Unmarshal(plain, &inside) != nil || inside.Status == 0 {
		return sealedReply{Status: http.StatusOK}, false, nil
	}
	return inside, true, nil
}

func (h *Hub) relaySenderClient() relay.Sender {
	h.projMu.Lock()
	s := h.relaySender
	h.projMu.Unlock()
	if s != nil {
		return s
	}
	return relay.NewClient()
}
