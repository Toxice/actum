package relay_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

func genKey(t *testing.T) *seal.Key {
	t.Helper()
	k, err := seal.LoadKey(filepath.Join(t.TempDir(), "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// startRelay spins up an httptest server wired to relay.Server with PublicURL set to ts.URL.
func startRelay(t *testing.T, mutate func(*relay.ServerConfig)) (*relay.Server, *httptest.Server) {
	t.Helper()
	var srv *relay.Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.Handler().ServeHTTP(w, r)
	}))
	cfg := relay.ServerConfig{
		PublicURL:   ts.URL,
		PollTimeout: 2 * time.Second,
		SendTimeout: 3 * time.Second,
		OnlineGrace: 500 * time.Millisecond,
		RatePerMin:  1000,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	var e *errs.Error
	srv, e = relay.NewServer(cfg)
	if e != nil {
		ts.Close()
		t.Fatalf("NewServer: %v", e)
	}
	t.Cleanup(func() {
		srv.Close()
		ts.Close()
	})
	return srv, ts
}

type handlerFunc func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error)

func (f handlerFunc) HandleSealed(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
	return f(ctx, route, envelope)
}

func startMailbox(t *testing.T, relayURL string, key *seal.Key, h relay.EnvelopeHandler) (*relay.Mailbox, context.CancelFunc) {
	t.Helper()
	connected := make(chan struct{}, 1)
	mb, e := relay.NewMailbox(relay.MailboxConfig{
		RelayURL:   relayURL,
		Key:        key,
		Handler:    h,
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
	})
	if e != nil {
		t.Fatalf("NewMailbox: %v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mb.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Errorf("mailbox did not stop after cancel")
		}
	})
	select {
	case <-connected:
	case <-time.After(3 * time.Second):
		t.Fatalf("mailbox never connected; status=%+v", mb.Status())
	}
	return mb, cancel
}

func TestRelayRoundTripSealedEndToEnd(t *testing.T) {
	_, ts := startRelay(t, nil)
	bobKey := genKey(t)

	var seenRoute string
	var seenBody []byte
	var mu sync.Mutex

	startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		r := bytes.NewReader(envelope)
		opened, err := bobKey.Open(route, r)
		if err != nil {
			t.Errorf("bob open: %v", err)
			return nil, errs.New("unauthorized", err.Error(), "")
		}
		body, err := opened.Body(r, 1<<20)
		if err != nil {
			return nil, errs.New("bad_request", err.Error(), "")
		}
		mu.Lock()
		seenRoute = route
		seenBody = body
		mu.Unlock()
		return seal.Answer(opened.AnswerKey, []byte(`{"ok":true,"echo":"`+string(body)+`"}`)), nil
	}))

	client := relay.NewClient()
	plain := []byte(`{"op":"offers"}`)
	env, answerKey, err := seal.Request(bobKey.Public(), "/rpc", seal.Head{Key: "action_secret", Time: time.Now().Unix()}, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(env, plain) || bytes.Contains(env, []byte("action_secret")) {
		t.Fatal("envelope leaks plaintext")
	}

	rawAns, e := client.Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
	if e != nil {
		t.Fatalf("Send: %v", e)
	}
	ans, err := seal.OpenAnswer(answerKey, rawAns)
	if err != nil {
		t.Fatalf("OpenAnswer: %v", err)
	}
	if !bytes.Contains(ans, []byte(`"ok":true`)) {
		t.Errorf("answer = %s", ans)
	}
	mu.Lock()
	if seenRoute != "/rpc" || !bytes.Equal(seenBody, plain) {
		t.Errorf("bob saw route=%q body=%q", seenRoute, seenBody)
	}
	mu.Unlock()
}

func TestRelayPeerOfflineAndCleanDetach(t *testing.T) {
	_, ts := startRelay(t, nil)
	bobKey := genKey(t)
	client := relay.NewClient()

	env, _, err := seal.Request(bobKey.Public(), "/sessions", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}

	// Before Bob attaches -> peer_offline (503).
	_, e := client.Send(context.Background(), ts.URL, bobKey.Public(), "/sessions", env)
	if e == nil || e.Code != "peer_offline" || e.Status != http.StatusServiceUnavailable {
		t.Fatalf("before attach: got %+v", e)
	}

	// Attach Bob, verify online, then cancel (clean detach).
	_, cancel := startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		r := bytes.NewReader(envelope)
		op, err := bobKey.Open(route, r)
		if err != nil {
			return nil, errs.New("unauthorized", err.Error(), "")
		}
		_, _ = op.Body(r, 1<<20)
		return seal.Answer(op.AnswerKey, []byte(`{"ok":true}`)), nil
	}))
	if _, e := client.Send(context.Background(), ts.URL, bobKey.Public(), "/sessions", env); e != nil {
		t.Fatalf("while online: %v", e)
	}

	cancel()
	// Wait briefly for DELETE /relay/v1/inbox to process; should become offline immediately (well before OnlineGrace).
	deadline := time.Now().Add(1 * time.Second)
	for {
		_, e = client.Send(context.Background(), ts.URL, bobKey.Public(), "/sessions", env)
		if e != nil && e.Code == "peer_offline" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected peer_offline after clean detach, got %+v", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAuthProofOfPossessionSecurity(t *testing.T) {
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
		cfg.Now = clock
		cfg.TicketTTL = 30 * time.Second
	})

	aliceKey := genKey(t)
	eveKey := genKey(t)

	startAuth := func(hubKey string) (int, string, string) {
		body, _ := json.Marshal(map[string]string{"hub_key": hubKey})
		resp, err := http.Post(ts.URL+"/relay/v1/auth/start", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			TicketID  string `json:"ticket_id"`
			Challenge string `json:"challenge"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.TicketID, out.Challenge
	}

	finishAuth := func(ticketID, answerB64 string) (int, string) {
		body, _ := json.Marshal(map[string]string{"ticket_id": ticketID, "answer": answerB64})
		resp, err := http.Post(ts.URL+"/relay/v1/auth/finish", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Token
	}

	// Invalid hub_key rejected.
	if st, _, _ := startAuth("not-a-key"); st != http.StatusBadRequest {
		t.Errorf("invalid key status = %d", st)
	}

	// Eve cannot open Alice's HPKE challenge.
	st, ticket, chalB64 := startAuth(aliceKey.Public())
	if st != http.StatusOK || ticket == "" || chalB64 == "" {
		t.Fatalf("startAuth failed: %d %q %q", st, ticket, chalB64)
	}
	chalRaw, err := base64.RawURLEncoding.DecodeString(chalB64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eveKey.Open("/relay/v1/auth", bytes.NewReader(chalRaw)); err == nil {
		t.Fatal("Eve opened Alice's challenge")
	}

	// Alice opens challenge, verifies relay URL & time, tries tampered nonce -> fails.
	r := bytes.NewReader(chalRaw)
	opened, err := aliceKey.Open("/relay/v1/auth", r)
	if err != nil {
		t.Fatalf("Alice open: %v", err)
	}
	plain, err := opened.Body(r, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var ch struct {
		Nonce string `json:"nonce"`
		Relay string `json:"relay"`
		Time  int64  `json:"time"`
	}
	if err := json.Unmarshal(plain, &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Relay != ts.URL || ch.Nonce == "" {
		t.Fatalf("challenge = %+v", ch)
	}

	badAns := seal.Answer(opened.AnswerKey, []byte(`{"nonce":"wrong"}`))
	if st, _ := finishAuth(ticket, base64.RawURLEncoding.EncodeToString(badAns)); st != http.StatusUnauthorized {
		t.Errorf("wrong nonce status = %d, want 401", st)
	}

	// Ticket was consumed/deleted on first attempt (or replay after valid finish must fail).
	st, ticket2, chalB64_2 := startAuth(aliceKey.Public())
	if st != http.StatusOK {
		t.Fatalf("startAuth 2: %d", st)
	}
	chalRaw2, _ := base64.RawURLEncoding.DecodeString(chalB64_2)
	r2 := bytes.NewReader(chalRaw2)
	op2, _ := aliceKey.Open("/relay/v1/auth", r2)
	plain2, _ := op2.Body(r2, 4096)
	var ch2 struct {
		Nonce string `json:"nonce"`
	}
	_ = json.Unmarshal(plain2, &ch2)
	goodAns, _ := json.Marshal(map[string]string{"nonce": ch2.Nonce})
	sealedGood := base64.RawURLEncoding.EncodeToString(seal.Answer(op2.AnswerKey, goodAns))

	if st, tok := finishAuth(ticket2, sealedGood); st != http.StatusOK || tok == "" {
		t.Fatalf("valid finish failed: %d %q", st, tok)
	}
	// Replay same ticket2 -> must fail.
	if st, _ := finishAuth(ticket2, sealedGood); st != http.StatusUnauthorized {
		t.Errorf("ticket replay status = %d, want 401", st)
	}

	// Expired ticket -> must fail.
	_, ticket3, chalB64_3 := startAuth(aliceKey.Public())
	chalRaw3, _ := base64.RawURLEncoding.DecodeString(chalB64_3)
	r3 := bytes.NewReader(chalRaw3)
	op3, _ := aliceKey.Open("/relay/v1/auth", r3)
	plain3, _ := op3.Body(r3, 4096)
	var ch3 struct {
		Nonce string `json:"nonce"`
	}
	_ = json.Unmarshal(plain3, &ch3)
	ans3, _ := json.Marshal(map[string]string{"nonce": ch3.Nonce})
	sealed3 := base64.RawURLEncoding.EncodeToString(seal.Answer(op3.AnswerKey, ans3))

	mu.Lock()
	now = now.Add(31 * time.Second)
	mu.Unlock()
	if st, _ := finishAuth(ticket3, sealed3); st != http.StatusUnauthorized {
		t.Errorf("expired ticket status = %d, want 401", st)
	}
}

func TestMailboxRejectsBadChallengeOriginOrClockSkew(t *testing.T) {
	aliceKey := genKey(t)
	now := time.Now()

	cases := []struct {
		name      string
		publicURL string
		skew      time.Duration
	}{
		{"wrong origin", "https://evil.example.com", 0},
		{"clock skew", "", 15 * time.Minute},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *relay.Server
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				srv.Handler().ServeHTTP(w, r)
			}))
			t.Cleanup(ts.Close)
			pub := tc.publicURL
			if pub == "" {
				pub = ts.URL
			}
			var e *errs.Error
			srv, e = relay.NewServer(relay.ServerConfig{
				PublicURL: pub,
				Now:       func() time.Time { return now.Add(tc.skew) },
			})
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(srv.Close)

			errCh := make(chan relay.Status, 4)
			mb, e := relay.NewMailbox(relay.MailboxConfig{
				RelayURL:   ts.URL,
				Key:        aliceKey,
				Handler:    handlerFunc(func(context.Context, string, []byte) ([]byte, *errs.Error) { return nil, nil }),
				Now:        func() time.Time { return now },
				MinBackoff: 50 * time.Millisecond,
				MaxBackoff: 100 * time.Millisecond,
				OnStatus: func(st relay.Status) {
					if st.LastError != "" || st.State == relay.StateConnected {
						select {
						case errCh <- st:
						default:
						}
					}
				},
			})
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			go func() { _ = mb.Run(ctx) }()

			select {
			case st := <-errCh:
				if st.State == relay.StateConnected {
					t.Fatalf("mailbox connected despite %s", tc.name)
				}
				if st.LastError == "" {
					t.Fatalf("expected error in status, got %+v", st)
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for auth rejection; status=%+v", mb.Status())
			}
		})
	}
}

func TestAllowKeysRestriction(t *testing.T) {
	aliceKey := genKey(t)
	bobKey := genKey(t)

	_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
		cfg.AllowKeys = []string{aliceKey.Public()}
	})

	// Bob cannot start auth (403).
	body, _ := json.Marshal(map[string]string{"hub_key": bobKey.Public()})
	resp, err := http.Post(ts.URL+"/relay/v1/auth/start", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("disallowed auth/start = %d, want 403", resp.StatusCode)
	}

	// Send to disallowed Bob returns forbidden (403).
	env, _, _ := seal.Request(bobKey.Public(), "/rpc", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
	_, e := relay.NewClient().Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
	if e == nil || e.Code != "forbidden" || e.Status != http.StatusForbidden {
		t.Errorf("send to disallowed key = %+v", e)
	}

	// Alice is allowed and connects fine.
	startMailbox(t, ts.URL, aliceKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		r := bytes.NewReader(envelope)
		op, _ := aliceKey.Open(route, r)
		_, _ = op.Body(r, 1<<20)
		return seal.Answer(op.AnswerKey, []byte(`{"ok":true}`)), nil
	}))
}

func TestReplyIsolationAndRouteValidation(t *testing.T) {
	_, ts := startRelay(t, nil)
	bobKey := genKey(t)
	eveKey := genKey(t)

	// Attach Eve and grab her token directly via raw auth so we can attempt cross-mailbox reply.
	body, _ := json.Marshal(map[string]string{"hub_key": eveKey.Public()})
	r1, err := http.Post(ts.URL+"/relay/v1/auth/start", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var s1 struct {
		TicketID  string `json:"ticket_id"`
		Challenge string `json:"challenge"`
	}
	_ = json.NewDecoder(r1.Body).Decode(&s1)
	r1.Body.Close()
	chalRaw, _ := base64.RawURLEncoding.DecodeString(s1.Challenge)
	rr := bytes.NewReader(chalRaw)
	op, err := eveKey.Open("/relay/v1/auth", rr)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := op.Body(rr, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var ch struct {
		Nonce string `json:"nonce"`
	}
	_ = json.Unmarshal(pl, &ch)
	ans, _ := json.Marshal(map[string]string{"nonce": ch.Nonce})
	finBody, _ := json.Marshal(map[string]string{"ticket_id": s1.TicketID, "answer": base64.RawURLEncoding.EncodeToString(seal.Answer(op.AnswerKey, ans))})
	r2, err := http.Post(ts.URL+"/relay/v1/auth/finish", "application/json", bytes.NewReader(finBody))
	if err != nil {
		t.Fatal(err)
	}
	var s2 struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(r2.Body).Decode(&s2)
	r2.Body.Close()
	eveToken := s2.Token
	if eveToken == "" {
		t.Fatal("failed to obtain eve token")
	}

	// Disallowed route -> 400.
	env, _, _ := seal.Request(bobKey.Public(), "/rpc", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/relay/v1/send/"+bobKey.Public()+"?route=/admin", bytes.NewReader(env))
	req.Header.Set("Content-Type", seal.ContentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad route status = %d, want 400", resp.StatusCode)
	}

	// Wrong Content-Type -> 415.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/relay/v1/send/"+bobKey.Public()+"?route=/rpc", bytes.NewReader(env))
	req.Header.Set("Content-Type", "application/json")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("wrong content-type status = %d, want 415", resp.StatusCode)
	}

	// Eve replying to nonexistent/other req_id -> 404 or 403.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/relay/v1/reply/nonexistent", bytes.NewReader([]byte("x")))
	req.Header.Set("Authorization", "Bearer "+eveToken)
	req.Header.Set("Content-Type", seal.ContentType)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("reply unknown req_id = %d, want 404", resp.StatusCode)
	}
}

func TestRelayAbuseLimits(t *testing.T) {
	t.Run("max body", func(t *testing.T) {
		_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
			cfg.MaxBody = 128
		})
		bobKey := genKey(t)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/relay/v1/send/"+bobKey.Public()+"?route=/rpc", bytes.NewReader(bytes.Repeat([]byte("a"), 200)))
		req.Header.Set("Content-Type", seal.ContentType)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("oversize status = %d, want 413", resp.StatusCode)
		}
	})

	t.Run("max in-flight returns peer_busy", func(t *testing.T) {
		_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
			cfg.MaxInFlight = 2
			cfg.SendTimeout = 2 * time.Second
		})
		bobKey := genKey(t)
		gate := make(chan struct{})
		var active atomic.Int32
		started := make(chan struct{}, 2)

		startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
			active.Add(1)
			started <- struct{}{}
			<-gate
			r := bytes.NewReader(envelope)
			op, _ := bobKey.Open(route, r)
			_, _ = op.Body(r, 1<<20)
			return seal.Answer(op.AnswerKey, []byte(`{"ok":true}`)), nil
		}))

		client := relay.NewClient()
		env, _, _ := seal.Request(bobKey.Public(), "/rpc", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = client.Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
			}()
		}
		<-started
		<-started

		// 3rd concurrent send should fail with 429 peer_busy.
		_, e := client.Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
		close(gate)
		wg.Wait()
		if e == nil || e.Code != "peer_busy" || e.Status != http.StatusTooManyRequests {
			t.Fatalf("3rd concurrent send = %+v, want 429 peer_busy", e)
		}
	})

	t.Run("per-IP rate limit", func(t *testing.T) {
		_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
			cfg.RatePerMin = 3
		})
		bobKey := genKey(t)
		var got429 bool
		for range 6 {
			body, _ := json.Marshal(map[string]string{"hub_key": bobKey.Public()})
			resp, err := http.Post(ts.URL+"/relay/v1/auth/start", "application/json", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				got429 = true
				break
			}
		}
		if !got429 {
			t.Fatal("expected 429 rate_limited")
		}
	})

	t.Run("send timeout returns 504", func(t *testing.T) {
		_, ts := startRelay(t, func(cfg *relay.ServerConfig) {
			cfg.SendTimeout = 150 * time.Millisecond
		})
		bobKey := genKey(t)
		startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
			select {
			case <-ctx.Done():
			case <-time.After(1 * time.Second):
			}
			return nil, errs.New("timeout", "slow", "")
		}))
		env, _, _ := seal.Request(bobKey.Public(), "/rpc", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
		_, e := relay.NewClient().Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
		if e == nil || e.Code != "gateway_timeout" || e.Status != http.StatusGatewayTimeout {
			t.Fatalf("timeout = %+v, want 504 gateway_timeout", e)
		}
	})
}

func TestFreshMailboxSupersedesStaleConnection(t *testing.T) {
	_, ts := startRelay(t, nil)
	bobKey := genKey(t)

	// Start first mailbox that replies "old".
	_, cancelOld := startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		r := bytes.NewReader(envelope)
		op, _ := bobKey.Open(route, r)
		_, _ = op.Body(r, 1<<20)
		return seal.Answer(op.AnswerKey, []byte("old")), nil
	}))
	defer cancelOld()

	// Start second mailbox for the SAME hub_key that replies "new" (simulating laptop wake).
	startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		r := bytes.NewReader(envelope)
		op, _ := bobKey.Open(route, r)
		_, _ = op.Body(r, 1<<20)
		return seal.Answer(op.AnswerKey, []byte("new")), nil
	}))
	// Cancel old so it doesn't reconnect and supersede new!
	cancelOld()
	time.Sleep(50 * time.Millisecond)

	env, ak, _ := seal.Request(bobKey.Public(), "/rpc", seal.Head{Time: time.Now().Unix()}, []byte(`{}`))
	raw, e := relay.NewClient().Send(context.Background(), ts.URL, bobKey.Public(), "/rpc", env)
	if e != nil {
		t.Fatalf("Send after supersede: %v", e)
	}
	ans, err := seal.OpenAnswer(ak, raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(ans) != "new" {
		t.Errorf("answer = %q, want %q", ans, "new")
	}
}

func TestLoadAllowKeys(t *testing.T) {
	k1 := genKey(t).Public()
	k2 := genKey(t).Public()

	p := filepath.Join(t.TempDir(), "keys.txt")
	content := "# allowed teammates\n\n" + k1 + "\n  " + k2 + "  # bob\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, e := relay.LoadAllowKeys(p)
	if e != nil {
		t.Fatalf("LoadAllowKeys: %v", e)
	}
	if len(got) != 2 || got[0] != k1 || got[1] != k2 {
		t.Errorf("got %v", got)
	}

	// Bad key rejected.
	bad := filepath.Join(t.TempDir(), "bad.txt")
	_ = os.WriteFile(bad, []byte(k1+"\nnot-a-valid-key\n"), 0o600)
	if _, e := relay.LoadAllowKeys(bad); e == nil || e.Fix == "" {
		t.Errorf("expected error for invalid key, got %v", e)
	}
}

func TestRelayFilesRouteAllowed(t *testing.T) {
	_, ts := startRelay(t, nil)
	bobKey := genKey(t)

	startMailbox(t, ts.URL, bobKey, handlerFunc(func(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error) {
		if route != "/files" {
			t.Errorf("route = %q, want /files", route)
		}
		r := bytes.NewReader(envelope)
		opened, err := bobKey.Open(route, r)
		if err != nil {
			t.Errorf("bob open: %v", err)
			return nil, errs.New("not_sealed", err.Error(), "")
		}
		body, err := opened.Body(r, 1<<20)
		if err != nil {
			t.Errorf("bob body: %v", err)
			return nil, errs.New("bad_request", err.Error(), "")
		}
		return seal.Answer(opened.AnswerKey, append([]byte("chunk:"), body...)), nil
	}))

	env, ak, err := seal.Request(bobKey.Public(), "/files", seal.Head{Time: time.Now().Unix()}, []byte(`{"op":"get_chunk","transfer_id":"t1","index":0}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, e := relay.NewClient().Send(context.Background(), ts.URL, bobKey.Public(), "/files", env)
	if e != nil {
		t.Fatalf("Send /files failed: %v", e)
	}
	plain, err := seal.OpenAnswer(ak, raw)
	if err != nil {
		t.Fatalf("OpenAnswer: %v", err)
	}
	if string(plain) != `chunk:{"op":"get_chunk","transfer_id":"t1","index":0}` {
		t.Fatalf("unexpected reply: %q", plain)
	}
}
