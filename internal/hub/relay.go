package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

func (d *door) projectAllowed(c Connection) bool {
	if c.Project == "" {
		return true
	}
	return c.Project == d.activeProjectID()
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
