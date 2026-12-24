package host

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/toxice/actum/internal/a2a"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/value"
)

func (r *Real) Ask(ctx context.Context, q AskRequest) (any, error) {
	if q.Peer == "" {
		return a2a.Ask(ctx, client, q)
	}
	return askPeer(ctx, q)
}

// askPeer asks an agent the hub is connected to, with the hub's stored key. The runtime does not know that key,
// so it is hidden here in everything that comes back.
func askPeer(ctx context.Context, q AskRequest) (any, error) {
	name, agent, action, ok := peers.Split(q.Peer)
	if !ok {
		return nil, peers.BadTarget(q.Peer)
	}
	dir, err := peers.Dir()
	if err != nil {
		return nil, errs.New("internal_error", "cannot find the hub folder: "+err.Error(), "set ACTUM_HUB_DIR to the hub's folder")
	}
	peer, missing := peers.Find(dir, name)
	if missing != nil {
		return nil, missing
	}
	q.URL = peer.URL + "/agents/" + agent + "/" + action
	home, err := url.Parse(q.URL)
	if err != nil {
		return nil, errs.New("internal_error", "the stored address of "+name+" is not a URL", "connect to it again in the hub: actum hub")
	}
	q.Token, q.Basic, q.Now = peer.Key, "", true
	q.Allow = func(h string) bool { return strings.EqualFold(h, home.Hostname()) }
	do := &retryAfter{Doer: client}
	v, err := a2a.Ask(ctx, do, q)
	var e *errs.Error
	if errors.As(err, &e) {
		c := *e
		switch c.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			c.Code, c.Fix = "peer_refused", "ask "+name+" to allow this action in their hub, or connect again: actum hub"
			c.Message = name + " does not let you use " + agent + "/" + action + ", or it is not running there"
		case http.StatusTooManyRequests:
			c.Code, c.Fix = "peer_refused", "wait a little and try again"
			c.Message = name + " takes no more calls right now"
			if do.seconds != "" {
				c.Fix = "wait " + do.seconds + " seconds and try again"
			}
		}
		c.Message = hide(c.Message, peer.Key).(string)
		return nil, &c
	}
	return hide(v, peer.Key), err
}

var digits = regexp.MustCompile(`^[0-9]{1,6}$`) // the other header form, a date, is left out

// retryAfter keeps the seconds of a 429. One ASK sends its requests one at a time.
type retryAfter struct {
	a2a.Doer
	seconds string
}

func (d *retryAfter) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.Doer.Do(req)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests {
		d.seconds = digits.FindString(resp.Header.Get("Retry-After"))
	}
	return resp, err
}

// hide replaces key with *** in every text of v, the names of record fields included.
func hide(v any, key string) any {
	if key == "" {
		return v
	}
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, key, "***")
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = hide(item, key)
		}
		return out
	case *value.Object:
		out := value.NewObject()
		keys, vals := x.Entries()
		for i, k := range keys {
			out.Set(hide(k, key).(string), hide(vals[i], key))
		}
		return out
	}
	return v
}
