package host_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/ostiofile"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

type sealedHandlerFunc func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error)

func (f sealedHandlerFunc) HandleSealed(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
	return f(ctx, route, envelope)
}

func TestAskPeerResolvesProjectScopeAndCallsSealedRelayRPC(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	t.Setenv("OSTIO_HUB_DIR", hubDir)

	// Start a blind relay server.
	var rSrv *relay.Server
	relayTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rSrv.Handler().ServeHTTP(w, r)
	}))
	var e *errs.Error
	rSrv, e = relay.NewServer(relay.ServerConfig{
		PublicURL:   relayTS.URL,
		PollTimeout: time.Second,
		SendTimeout: 3 * time.Second,
		OnlineGrace: time.Second,
		RatePerMin:  1000,
	})
	if e != nil {
		relayTS.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		rSrv.Close()
		relayTS.Close()
	})

	// Bob's hub key + mailbox answering sealed POST /rpc (card + send).
	bobKey, err := seal.LoadKey(filepath.Join(t.TempDir(), "bob_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	secretActionKey := "super_secret_action_key_for_project_a_123456"

	connected := make(chan struct{}, 1)
	mb, e := relay.NewMailbox(relay.MailboxConfig{
		RelayURL:   relayTS.URL,
		Key:        bobKey,
		MinBackoff: 20 * time.Millisecond,
		MaxBackoff: 100 * time.Millisecond,
		OnStatus: func(st relay.Status) {
			if st.State == relay.StateConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		},
		Handler: sealedHandlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
			if route != "/rpc" {
				t.Errorf("unexpected route %q", route)
			}
			r := bytes.NewReader(envelope)
			op, err := bobKey.Open(route, r)
			if err != nil {
				return nil, errs.New("unauthorized", err.Error(), "")
			}
			body, err := op.Body(r, 1<<20)
			if err != nil {
				return nil, errs.New("bad_request", err.Error(), "")
			}
			if op.Head.Key != secretActionKey {
				ans, _ := json.Marshal(map[string]any{"status": 401, "body": map[string]any{"error": map[string]string{"code": "unauthorized"}}})
				return seal.Answer(op.AnswerKey, ans), nil
			}
			var req struct {
				Op      string          `json:"op"`
				Agent   string          `json:"agent"`
				Action  string          `json:"action"`
				Request json.RawMessage `json:"request"`
			}
			_ = json.Unmarshal(body, &req)
			switch req.Op {
			case "card":
				card := map[string]any{
					"name": req.Agent + "/" + req.Action,
					"supportedInterfaces": []map[string]any{{
						"url":             "https://ostio.invalid/agents/" + req.Agent + "/" + req.Action,
						"protocolBinding": "JSONRPC",
						"protocolVersion": "1.0",
					}},
				}
				ans, _ := json.Marshal(map[string]any{"status": 200, "body": card})
				return seal.Answer(op.AnswerKey, ans), nil
			case "send":
				// Echo a completed A2A task result that deliberately includes the secret key so we verify scrubbing!
				rpcResp := map[string]any{
					"jsonrpc": "2.0",
					"id":      1,
					"result": map[string]any{
						"task": map[string]any{
							"id": "t1",
							"status": map[string]any{
								"state": "TASK_STATE_COMPLETED",
							},
							"artifacts": []map[string]any{{
								"parts": []map[string]any{{"text": "ok from bob (leaked:" + secretActionKey + ")"}},
							}},
						},
					},
				}
				ans, _ := json.Marshal(map[string]any{"status": 200, "body": rpcResp})
				return seal.Answer(op.AnswerKey, ans), nil
			}
			ans, _ := json.Marshal(map[string]any{"status": 400})
			return seal.Answer(op.AnswerKey, ans), nil
		}),
	})
	if e != nil {
		t.Fatal(e)
	}
	mbCtx, mbCancel := context.WithCancel(context.Background())
	go func() { _ = mb.Run(mbCtx) }()
	t.Cleanup(mbCancel)
	<-connected

	// Create approved Project A root and store approval in projects.json.
	projRoot := t.TempDir()
	realRoot, _ := filepath.EvalSymlinks(projRoot)
	toolsDir := filepath.Join(realRoot, "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if e := ostiofile.NewFileStore(hubDir).Put(ostiofile.Approval{
		ProjectID: "proj_a_id_123456",
		Name:      "proj-a",
		Root:      realRoot,
		Digest:    "sha256:abc",
	}); e != nil {
		t.Fatal(e)
	}

	// Put BOTH a legacy global "bob" (pointing to dead URL) AND Project A's "bob" (pointing to relayTS).
	if err := peers.Put(hubDir, peers.Reach{Name: "bob", URL: "http://127.0.0.1:1", Key: "wrong_global_key"}); err != nil {
		t.Fatal(err)
	}
	if err := peers.Put(hubDir, peers.Reach{
		Name:    "bob",
		Project: "proj_a_id_123456",
		Relay:   relayTS.URL,
		HubKey:  bobKey.Public(),
		Key:     secretActionKey,
	}); err != nil {
		t.Fatal(err)
	}

	// Host created for toolsDir (inside projRoot) must resolve Project A's bob and call over sealed relay RPC!
	h, _, err := host.ForDir(toolsDir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.Ask(context.Background(), host.AskRequest{
		Peer: "bob/repo/search",
		Text: "hello",
	})
	if err != nil {
		t.Fatalf("Ask over sealed relay: %v", err)
	}
	text, _ := got.(string)
	if !strings.Contains(text, "ok from bob") {
		t.Fatalf("Ask result = %#v", got)
	}
	if strings.Contains(text, secretActionKey) || !strings.Contains(text, "***") {
		t.Fatalf("action key was not scrubbed from result: %q", text)
	}

	// Cross-project isolation: an approved Project B without "bob" must NOT fall back to Project A or global bob.
	projBRoot := t.TempDir()
	realB, _ := filepath.EvalSymlinks(projBRoot)
	if e := ostiofile.NewFileStore(hubDir).Put(ostiofile.Approval{
		ProjectID: "proj_b_id_999999",
		Name:      "proj-b",
		Root:      realB,
		Digest:    "sha256:def",
	}); e != nil {
		t.Fatal(e)
	}
	hB, _, err := host.ForDir(realB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hB.Ask(context.Background(), host.AskRequest{Peer: "bob/repo/search", Text: "hi"}); err == nil {
		t.Fatal("Project B leaked Project A or global peer bob!")
	}
}
