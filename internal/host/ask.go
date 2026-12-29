package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
	"github.com/toxice/ostio-cli/internal/value"
)

func (r *Real) Ask(ctx context.Context, q AskRequest) (any, error) {
	if q.Peer == "" {
		return a2a.Ask(ctx, client, q)
	}
	return r.askPeer(ctx, q)
}

// askPeer asks an agent the hub is connected to, with the hub's stored key. The runtime does not know that key,
// so it is hidden here in everything that comes back.
func (r *Real) askPeer(ctx context.Context, q AskRequest) (any, error) {
	name, agent, action, ok := peers.Split(q.Peer)
	if !ok {
		return nil, peers.BadTarget(q.Peer)
	}
	dir, err := peers.Dir()
	if err != nil {
		return nil, errs.New("internal_error", "cannot find the hub folder: "+err.Error(), "set OSTIO_HUB_DIR to the hub's folder")
	}

	// Project-scoped lookup: if the .act file lives inside an approved Ostiofile root, look up strictly in
	// that project's peers (never leaking peers from another project). Fall back to global only outside any project.
	projectID := projectForDir(dir, r.progDir)
	peer, missing := peers.FindProject(dir, projectID, name)
	if missing != nil {
		return nil, missing
	}

	var do *retryAfter
	var relayDoer *relayA2ADoer

	if peer.Relay != "" {
		if !seal.ValidPublic(peer.HubKey) {
			return nil, errs.New("internal_error", "the stored hub_key of "+name+" is not valid", "pair again with: ostio pair")
		}
		sender := r.relaySender
		if sender == nil {
			sender = relay.NewClient()
		}
		relayDoer = &relayA2ADoer{
			sender: sender,
			peer:   peer,
			agent:  agent,
			action: action,
			now:    r.Now,
		}
		q.URL = "https://ostio.invalid/agents/" + agent + "/" + action
		q.Token, q.Basic, q.Now = peer.Key, "", true
		q.Allow = func(h string) bool { return strings.EqualFold(h, "ostio.invalid") }
		do = &retryAfter{Doer: relayDoer}
	} else {
		q.URL = peer.URL + "/agents/" + agent + "/" + action
		home, err := url.Parse(q.URL)
		if err != nil {
			return nil, errs.New("internal_error", "the stored address of "+name+" is not a URL", "connect to it again in the hub: ostio hub")
		}
		q.Token, q.Basic, q.Now = peer.Key, "", true
		q.Allow = func(h string) bool { return strings.EqualFold(h, home.Hostname()) }
		do = &retryAfter{Doer: client}
	}

	v, err := a2a.Ask(ctx, do, q)
	if err != nil && relayDoer != nil && relayDoer.lastErr != nil {
		c := *relayDoer.lastErr
		c.Message = hide(c.Message, peer.Key).(string)
		return nil, &c
	}
	var e *errs.Error
	if errors.As(err, &e) {
		c := *e
		switch c.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			c.Code, c.Fix = "peer_refused", "ask "+name+" to allow this action in their hub, or connect again: ostio hub"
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

// relayA2ADoer implements a2a.Doer by wrapping A2A card/JSON-RPC requests into HPKE-sealed POST /rpc envelopes
// forwarded through the peer's blind relay.
type relayA2ADoer struct {
	sender  relay.Sender
	peer    peers.Reach
	agent   string
	action  string
	now     func() time.Time
	lastErr *errs.Error
}

type sealedRPCReply struct {
	Status int             `json:"status"`
	Retry  int             `json:"retry,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

func (d *relayA2ADoer) Do(req *http.Request) (*http.Response, error) {
	d.lastErr = nil
	payload := map[string]any{
		"agent":  d.agent,
		"action": d.action,
	}
	if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/.well-known/agent-card.json") {
		payload["op"] = "card"
	} else {
		var raw []byte
		if req.Body != nil {
			var err error
			raw, err = io.ReadAll(io.LimitReader(req.Body, MaxBody+1))
			if err != nil {
				return nil, err
			}
		}
		var m struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &m)
		switch m.Method {
		case "SendMessage", "message/send":
			payload["op"] = "send"
		case "GetTask", "tasks/get":
			payload["op"] = "get_task"
		case "CancelTask", "tasks/cancel":
			payload["op"] = "cancel_task"
		default:
			payload["op"] = "send"
		}
		payload["request"] = json.RawMessage(raw)
	}

	plainReq, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	head := seal.Head{
		Key:     d.peer.Key,
		Time:    d.now().Unix(),
		Version: req.Header.Get("A2A-Version"),
	}
	env, answerKey, err := seal.Request(d.peer.HubKey, "/rpc", head, plainReq)
	if err != nil {
		return nil, err
	}
	rawAns, re := d.sender.Send(req.Context(), d.peer.Relay, d.peer.HubKey, "/rpc", env)
	if re != nil {
		d.lastErr = re
		return nil, re
	}
	plainAns, err := seal.OpenAnswer(answerKey, rawAns)
	if err != nil {
		e := errs.New("bad_response", "sealed reply from "+d.peer.Name+" failed verification", "check that both hubs are paired cleanly")
		d.lastErr = e
		return nil, e
	}
	var rep sealedRPCReply
	if err := json.Unmarshal(plainAns, &rep); err != nil || rep.Status == 0 {
		e := errs.New("bad_response", "sealed reply from "+d.peer.Name+" was malformed", "update Ostio on both computers")
		d.lastErr = e
		return nil, e
	}

	hdr := http.Header{"Content-Type": []string{"application/json"}}
	if rep.Retry > 0 {
		hdr.Set("Retry-After", strconv.Itoa(rep.Retry))
	}
	body := rep.Body
	if body == nil {
		body = []byte("{}")
	}
	return &http.Response{
		StatusCode: rep.Status,
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}, nil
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

// projectForDir reads hubDir/projects.json and returns the project_id whose approved canonical root contains dir
// (longest matching root wins), or "" when outside any approved Ostiofile project.
func projectForDir(hubDir, dir string) string {
	if hubDir == "" || dir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(hubDir, "projects.json"))
	if errors.Is(err, fs.ErrNotExist) || err != nil {
		return ""
	}
	var entries map[string]struct {
		ProjectID string `json:"project_id"`
		Root      string `json:"root"`
	}
	if json.Unmarshal(b, &entries) != nil {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	abs = filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	bestID := ""
	bestLen := -1
	for id, entry := range entries {
		if entry.Root == "" {
			continue
		}
		root := filepath.Clean(entry.Root)
		if runtime.GOOS == "windows" {
			root = strings.ToLower(root)
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(root) > bestLen {
			bestLen = len(root)
			if entry.ProjectID != "" {
				bestID = entry.ProjectID
			} else {
				bestID = id
			}
		}
	}
	return bestID
}
