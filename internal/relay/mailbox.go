package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
)

type mailboxImpl struct {
	cfg     MailboxConfig
	baseURL string
	http    *http.Client
	now     func() time.Time
	sem     chan struct{}

	mu     sync.Mutex
	status Status
}

func newMailbox(cfg MailboxConfig) (*Mailbox, *errs.Error) {
	base, e := normalizeOrigin(cfg.RelayURL)
	if e != nil {
		return nil, e
	}
	if cfg.Key == nil {
		return nil, errs.New("validation_error", "mailbox requires a hub seal.Key", "load hub_key.json first")
	}
	if cfg.Handler == nil {
		return nil, errs.New("validation_error", "mailbox requires an EnvelopeHandler", "provide a handler for sealed requests")
	}
	if cfg.MinBackoff <= 0 {
		cfg.MinBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = DefaultMaxInFlight
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: DefaultPollTimeout + 15*time.Second}
	}
	impl := &mailboxImpl{
		cfg:     cfg,
		baseURL: base,
		http:    hc,
		now:     nowFn,
		sem:     make(chan struct{}, cfg.MaxWorkers),
		status: Status{
			State:     StateDisconnected,
			RelayURL:  base,
			UpdatedAt: nowFn(),
		},
	}
	return &Mailbox{impl: impl}, nil
}

func (m *Mailbox) status() Status {
	m.impl.mu.Lock()
	defer m.impl.mu.Unlock()
	return m.impl.status
}

func (m *mailboxImpl) setStatus(state State, errMsg string) {
	m.mu.Lock()
	changed := m.status.State != state || m.status.LastError != errMsg
	st := Status{
		State:     state,
		RelayURL:  m.baseURL,
		LastError: errMsg,
		UpdatedAt: m.now(),
	}
	m.status = st
	m.mu.Unlock()
	if changed && m.cfg.OnStatus != nil {
		m.cfg.OnStatus(st)
	}
}

func (m *Mailbox) run(ctx context.Context) error {
	impl := m.impl
	backoff := impl.cfg.MinBackoff
	var token string
	var tokenExpiry time.Time
	var wg sync.WaitGroup

	defer func() {
		if token != "" {
			// Best-effort clean detach with a short independent timeout so senders see peer_offline immediately.
			dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			impl.detach(dctx, token)
			cancel()
		}
		wg.Wait()
		impl.setStatus(StateDisconnected, "")
	}()

	impl.setStatus(StateConnecting, "")
	everConnected := false

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Authenticate or refresh token if missing or expiring within 2 minutes.
		if token == "" || impl.now().After(tokenExpiry.Add(-2*time.Minute)) {
			if everConnected {
				impl.setStatus(StateReconnecting, "")
			} else {
				impl.setStatus(StateConnecting, "")
			}
			tok, ttl, err := impl.authenticate(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				state := StateReconnecting
				if !everConnected {
					state = StateConnecting
				}
				impl.setStatus(state, err.Error())
				if !sleepContext(ctx, backoff) {
					return ctx.Err()
				}
				backoff = min(backoff*2, impl.cfg.MaxBackoff)
				continue
			}
			token = tok
			tokenExpiry = impl.now().Add(ttl)
			backoff = impl.cfg.MinBackoff
			everConnected = true
			impl.setStatus(StateConnected, "")
		}

		reqs, status, err := impl.poll(ctx, token)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if status == http.StatusUnauthorized || status == http.StatusConflict {
				token = ""
			}
			impl.setStatus(StateReconnecting, err.Error())
			if !sleepContext(ctx, backoff) {
				return ctx.Err()
			}
			backoff = min(backoff*2, impl.cfg.MaxBackoff)
			continue
		}

		// Successful poll (200 or 204): reset backoff and stay connected.
		backoff = impl.cfg.MinBackoff
		impl.setStatus(StateConnected, "")

		for _, item := range reqs {
			raw, err := base64.RawURLEncoding.DecodeString(item.BodyB64)
			if err != nil {
				continue
			}
			reqID, route, curToken := item.ReqID, item.Route, token
			select {
			case impl.sem <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-impl.sem }()
				ans, he := impl.cfg.Handler.HandleSealed(ctx, route, raw)
				if he != nil || len(ans) == 0 {
					return
				}
				_ = impl.reply(ctx, curToken, reqID, ans)
			}()
		}
	}
}

func (m *mailboxImpl) authenticate(ctx context.Context) (string, time.Duration, error) {
	// Step 1: POST /relay/v1/auth/start
	startBody, err := json.Marshal(map[string]string{"hub_key": m.cfg.Key.Public()})
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/relay/v1/auth/start", bytes.NewReader(startBody))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, parseRelayError(resp, m.baseURL)
	}
	var startResp struct {
		TicketID  string `json:"ticket_id"`
		Challenge string `json:"challenge"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAuthBody)).Decode(&startResp); err != nil {
		return "", 0, fmt.Errorf("invalid auth/start response: %w", err)
	}

	// Step 2: Open HPKE challenge and verify relay origin + clock skew.
	chalRaw, err := base64.RawURLEncoding.DecodeString(startResp.Challenge)
	if err != nil {
		return "", 0, errors.New("invalid challenge encoding")
	}
	cr := bytes.NewReader(chalRaw)
	opened, err := m.cfg.Key.Open("/relay/v1/auth", cr)
	if err != nil {
		return "", 0, fmt.Errorf("cannot open auth challenge: %w", err)
	}
	plain, err := opened.Body(cr, maxAuthBody)
	if err != nil {
		return "", 0, fmt.Errorf("cannot read auth challenge body: %w", err)
	}
	var ch struct {
		Nonce string `json:"nonce"`
		Relay string `json:"relay"`
		Time  int64  `json:"time"`
	}
	if err := json.Unmarshal(plain, &ch); err != nil {
		return "", 0, fmt.Errorf("invalid auth challenge JSON: %w", err)
	}
	chRelay, e := normalizeOrigin(ch.Relay)
	if e != nil || chRelay != m.baseURL {
		return "", 0, fmt.Errorf("relay challenge origin mismatch: got %q, want %q", ch.Relay, m.baseURL)
	}
	skew := m.now().Sub(time.Unix(ch.Time, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > ClockSlack {
		return "", 0, fmt.Errorf("relay challenge timestamp outside clock slack (%s)", skew)
	}
	if ch.Nonce == "" {
		return "", 0, errors.New("relay challenge missing nonce")
	}

	// Step 3: Seal answer with nonce and POST /relay/v1/auth/finish.
	ansPlain, err := json.Marshal(map[string]string{"nonce": ch.Nonce})
	if err != nil {
		return "", 0, err
	}
	sealedAns := seal.Answer(opened.AnswerKey, ansPlain)
	finBody, err := json.Marshal(map[string]string{
		"ticket_id": startResp.TicketID,
		"answer":    base64.RawURLEncoding.EncodeToString(sealedAns),
	})
	if err != nil {
		return "", 0, err
	}
	finReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/relay/v1/auth/finish", bytes.NewReader(finBody))
	if err != nil {
		return "", 0, err
	}
	finReq.Header.Set("Content-Type", "application/json")
	finResp, err := m.http.Do(finReq)
	if err != nil {
		return "", 0, err
	}
	defer finResp.Body.Close()
	if finResp.StatusCode != http.StatusOK {
		return "", 0, parseRelayError(finResp, m.baseURL)
	}
	var finOut struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(finResp.Body, maxAuthBody)).Decode(&finOut); err != nil {
		return "", 0, fmt.Errorf("invalid auth/finish response: %w", err)
	}
	if finOut.Token == "" {
		return "", 0, errors.New("relay returned empty mailbox token")
	}
	ttl := time.Duration(finOut.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = DefaultTokenTTL
	}
	return finOut.Token, ttl, nil
}

func (m *mailboxImpl) poll(ctx context.Context, token string) ([]wireInboxRequest, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.baseURL+"/relay/v1/inbox", nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return nil, http.StatusNoContent, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, parseRelayError(resp, m.baseURL)
	}
	var out struct {
		Requests []wireInboxRequest `json:"requests"`
	}
	// Limit response to maxBatchSize * (base64 overhead * DefaultMaxBody) + framing.
	if err := json.NewDecoder(io.LimitReader(resp.Body, int64(maxBatchSize)*(DefaultMaxBody*4/3+1024))).Decode(&out); err != nil {
		return nil, http.StatusOK, fmt.Errorf("invalid inbox response: %w", err)
	}
	return out.Requests, http.StatusOK, nil
}

func (m *mailboxImpl) reply(ctx context.Context, token, reqID string, sealedAnswer []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/relay/v1/reply/"+url.PathEscape(reqID), bytes.NewReader(sealedAnswer))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", seal.ContentType)
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reply HTTP %d", resp.StatusCode)
	}
	return nil
}

func (m *mailboxImpl) detach(ctx context.Context, token string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, m.baseURL+"/relay/v1/inbox", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.http.Do(req)
	if err != nil {
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
