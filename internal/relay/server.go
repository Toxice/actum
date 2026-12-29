package relay

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
)

var allowedRoutes = map[string]bool{
	"/pair/propose": true,
	"/pair/commit":  true,
	"/pair/status":  true,
	"/sessions":     true,
	"/rpc":          true,
	"/files":        true,
}

const (
	maxTickets   = 4096
	maxAuthBody  = 16 << 10
	maxBatchSize = 16
)

type authTicket struct {
	hubKey    string
	nonce     string
	answerKey []byte
	expiresAt time.Time
}

type mailboxToken struct {
	hubKey    string
	expiresAt time.Time
}

type pendingReq struct {
	id      string
	hubKey  string
	route   string
	body    []byte
	replyCh chan []byte
	abortCh chan struct{}
	once    sync.Once
}

func (p *pendingReq) abort() {
	p.once.Do(func() { close(p.abortCh) })
}

type activeBox struct {
	hubKey     string
	token      string
	queue      chan *pendingReq
	superseded chan struct{}
	closed     bool
	polling    bool
	lastSeen   time.Time
	inFlight   int
	pending    map[string]*pendingReq
	pollCancel chan struct{}
}

type ipWindow struct {
	windowStart time.Time
	count       int
}

type serverImpl struct {
	cfg       ServerConfig
	publicURL string
	allowSet  map[string]bool
	now       func() time.Time

	mu      sync.Mutex
	closed  bool
	tickets map[string]authTicket
	tokens  map[string]mailboxToken
	boxes   map[string]*activeBox
	pending map[string]*pendingReq
	rates   map[string]*ipWindow

	mux *http.ServeMux
}

func normalizeOrigin(raw string) (string, *errs.Error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errs.New("bad_relay", "public URL "+raw+" is not a valid origin", `pass an origin like "https://relay.example.com"`)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errs.New("bad_relay", "public URL scheme "+scheme+" is not supported", `use https:// or http://`)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errs.New("bad_relay", "public URL must be a bare origin with no path, query, fragment, or userinfo",
			`use an origin like "https://`+strings.ToLower(u.Host)+`"`)
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func newServer(cfg ServerConfig) (*Server, *errs.Error) {
	pub, e := normalizeOrigin(cfg.PublicURL)
	if e != nil {
		return nil, e
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = DefaultMaxBody
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = DefaultPollTimeout
	}
	if cfg.SendTimeout <= 0 {
		cfg.SendTimeout = DefaultSendTimeout
	}
	if cfg.TokenTTL <= 0 {
		cfg.TokenTTL = DefaultTokenTTL
	}
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = DefaultTicketTTL
	}
	if cfg.OnlineGrace <= 0 {
		cfg.OnlineGrace = DefaultOnlineGrace
	}
	if cfg.RatePerMin <= 0 {
		cfg.RatePerMin = DefaultRatePerMin
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var allowSet map[string]bool
	if len(cfg.AllowKeys) > 0 {
		allowSet = make(map[string]bool, len(cfg.AllowKeys))
		for _, k := range cfg.AllowKeys {
			k = strings.TrimSpace(k)
			if !seal.ValidPublic(k) {
				return nil, errs.New("validation_error", "invalid public key in allowlist: "+k, "provide valid 43-character X25519 hub public keys")
			}
			allowSet[k] = true
		}
	}

	impl := &serverImpl{
		cfg:       cfg,
		publicURL: pub,
		allowSet:  allowSet,
		now:       nowFn,
		tickets:   map[string]authTicket{},
		tokens:    map[string]mailboxToken{},
		boxes:     map[string]*activeBox{},
		pending:   map[string]*pendingReq{},
		rates:     map[string]*ipWindow{},
		mux:       http.NewServeMux(),
	}
	impl.mux.HandleFunc("/relay/v1/health", impl.handleHealth)
	impl.mux.HandleFunc("/relay/v1/auth/start", impl.handleAuthStart)
	impl.mux.HandleFunc("/relay/v1/auth/finish", impl.handleAuthFinish)
	impl.mux.HandleFunc("/relay/v1/inbox", impl.handleInbox)
	impl.mux.HandleFunc("/relay/v1/send/", impl.handleSend)
	impl.mux.HandleFunc("/relay/v1/reply/", impl.handleReply)

	return &Server{cfg: cfg, impl: impl}, nil
}

func (s *Server) handler() http.Handler { return s.impl.mux }

func (s *Server) close() {
	s.impl.mu.Lock()
	defer s.impl.mu.Unlock()
	if s.impl.closed {
		return
	}
	s.impl.closed = true
	for _, box := range s.impl.boxes {
		box.closed = true
		close(box.superseded)
		for _, pr := range box.pending {
			pr.abort()
		}
	}
	s.impl.boxes = map[string]*activeBox{}
	s.impl.pending = map[string]*pendingReq{}
}

func loadAllowKeys(path string) ([]string, *errs.Error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errs.New("not_found", "cannot read allow-keys file "+path+": "+err.Error(), "check the file path and permissions")
	}
	var out []string
	seen := map[string]bool{}
	for i, line := range strings.Split(string(data), "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		k := strings.TrimSpace(line)
		if k == "" {
			continue
		}
		if !seal.ValidPublic(k) {
			return nil, errs.New("validation_error", fmt.Sprintf("%s:%d: invalid hub public key", path, i+1),
				"list one 43-character X25519 hub public key per line")
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}

// --- wire types ---

type wireError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	var out wireError
	out.Error.Code = code
	out.Error.Message = msg
	_ = json.NewEncoder(w).Encode(out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *serverImpl) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return strings.TrimSpace(xff)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *serverImpl) checkRate(r *http.Request) bool {
	ip := s.clientIP(r)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rates) > 8192 {
		for k, w := range s.rates {
			if now.Sub(w.windowStart) >= time.Minute {
				delete(s.rates, k)
			}
		}
	}
	w, ok := s.rates[ip]
	if !ok || now.Sub(w.windowStart) >= time.Minute {
		s.rates[ip] = &ipWindow{windowStart: now, count: 1}
		return true
	}
	if w.count >= s.cfg.RatePerMin {
		return false
	}
	w.count++
	return true
}

func (s *serverImpl) keyAllowed(hubKey string) bool {
	if s.allowSet == nil {
		return true
	}
	return s.allowSet[hubKey]
}

func (s *serverImpl) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *serverImpl) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}
	if !s.checkRate(r) {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many requests from this IP")
		return
	}
	var req struct {
		HubKey string `json:"hub_key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAuthBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if !seal.ValidPublic(req.HubKey) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid hub_key")
		return
	}
	if !s.keyAllowed(req.HubKey) {
		writeErr(w, http.StatusForbidden, "forbidden", "hub_key is not permitted on this relay")
		return
	}

	nonce, err := randToken(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "random failure")
		return
	}
	ticketID, err := randToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "random failure")
		return
	}
	now := s.now()
	plain, err := json.Marshal(struct {
		Nonce string `json:"nonce"`
		Relay string `json:"relay"`
		Time  int64  `json:"time"`
	}{Nonce: nonce, Relay: s.publicURL, Time: now.Unix()})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "encode failure")
		return
	}
	env, answerKey, err := seal.Request(req.HubKey, "/relay/v1/auth", seal.Head{Time: now.Unix()}, plain)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "cannot seal challenge to hub_key")
		return
	}

	s.mu.Lock()
	// Sweep expired tickets to bound memory.
	for id, tk := range s.tickets {
		if now.After(tk.expiresAt) {
			delete(s.tickets, id)
		}
	}
	if len(s.tickets) >= maxTickets {
		s.mu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "busy", "too many pending auth challenges")
		return
	}
	s.tickets[ticketID] = authTicket{
		hubKey:    req.HubKey,
		nonce:     nonce,
		answerKey: answerKey,
		expiresAt: now.Add(s.cfg.TicketTTL),
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]string{
		"ticket_id": ticketID,
		"challenge": base64.RawURLEncoding.EncodeToString(env),
	})
}

func (s *serverImpl) handleAuthFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}
	var req struct {
		TicketID string `json:"ticket_id"`
		Answer   string `json:"answer"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAuthBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if req.TicketID == "" || req.Answer == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "ticket_id and answer are required")
		return
	}

	now := s.now()
	s.mu.Lock()
	tk, ok := s.tickets[req.TicketID]
	delete(s.tickets, req.TicketID) // always single-use, even on failure
	s.mu.Unlock()

	if !ok || now.After(tk.expiresAt) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "ticket is unknown or expired")
		return
	}
	ansRaw, err := base64.RawURLEncoding.DecodeString(req.Answer)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid answer encoding")
		return
	}
	plain, err := seal.OpenAnswer(tk.answerKey, ansRaw)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "answer failed verification")
		return
	}
	var ans struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(plain, &ans); err != nil || subtle.ConstantTimeCompare([]byte(ans.Nonce), []byte(tk.nonce)) != 1 {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "nonce mismatch")
		return
	}

	tok, err := randToken(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "random failure")
		return
	}
	s.mu.Lock()
	// Sweep expired tokens opportunistically.
	for k, v := range s.tokens {
		if now.After(v.expiresAt) {
			delete(s.tokens, k)
		}
	}
	s.tokens[tok] = mailboxToken{hubKey: tk.hubKey, expiresAt: now.Add(s.cfg.TokenTTL)}
	// Pre-attach the mailbox (superseding any stale session) so senders can queue envelopes
	// immediately after auth completes without racing the first GET /relay/v1/inbox.
	if old := s.boxes[tk.hubKey]; old != nil && !old.closed {
		old.closed = true
		close(old.superseded)
		delete(s.tokens, old.token)
		for id, pr := range old.pending {
			pr.abort()
			delete(s.pending, id)
		}
	}
	s.boxes[tk.hubKey] = &activeBox{
		hubKey:     tk.hubKey,
		token:      tok,
		queue:      make(chan *pendingReq, s.cfg.MaxInFlight),
		superseded: make(chan struct{}),
		lastSeen:   now,
		pending:    map[string]*pendingReq{},
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"token":      tok,
		"expires_in": int(s.cfg.TokenTTL.Seconds()),
	})
}

func (s *serverImpl) bearerAuth(r *http.Request) (token, hubKey string, ok bool) {
	h := r.Header.Get("Authorization")
	tok, found := strings.CutPrefix(h, "Bearer ")
	if !found || tok == "" {
		return "", "", false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	mt, exists := s.tokens[tok]
	if !exists || now.After(mt.expiresAt) {
		if exists {
			delete(s.tokens, tok)
		}
		return "", "", false
	}
	return tok, mt.hubKey, true
}

type wireInboxRequest struct {
	ReqID   string `json:"req_id"`
	Route   string `json:"route"`
	BodyB64 string `json:"body_b64"`
}

func (s *serverImpl) handleInbox(w http.ResponseWriter, r *http.Request) {
	tok, hubKey, ok := s.bearerAuth(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid or expired mailbox token")
		return
	}

	switch r.Method {
	case http.MethodDelete:
		s.mu.Lock()
		if box := s.boxes[hubKey]; box != nil && box.token == tok {
			box.closed = true
			close(box.superseded)
			for id, pr := range box.pending {
				pr.abort()
				delete(s.pending, id)
			}
			delete(s.boxes, hubKey)
		}
		delete(s.tokens, tok)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return

	case http.MethodGet:
		// Long-poll below.
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or DELETE")
		return
	}

	now := s.now()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "shutting_down", "relay is shutting down")
		return
	}
	box := s.boxes[hubKey]
	if box == nil || box.token != tok {
		// Supersede any stale mailbox for this hubKey.
		if box != nil && !box.closed {
			box.closed = true
			close(box.superseded)
			delete(s.tokens, box.token)
			for id, pr := range box.pending {
				pr.abort()
				delete(s.pending, id)
			}
		}
		box = &activeBox{
			hubKey:     hubKey,
			token:      tok,
			queue:      make(chan *pendingReq, s.cfg.MaxInFlight),
			superseded: make(chan struct{}),
			pending:    map[string]*pendingReq{},
		}
		s.boxes[hubKey] = box
	}
	// If the same token had an earlier poll in flight, release it so only one poller runs at a time.
	if box.pollCancel != nil {
		close(box.pollCancel)
	}
	pollCancel := make(chan struct{})
	box.pollCancel = pollCancel
	box.polling = true
	box.lastSeen = now
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if box.pollCancel == pollCancel {
			box.pollCancel = nil
			box.polling = false
			box.lastSeen = s.now()
		}
		s.mu.Unlock()
	}()

	// Wait for at least one queued request, or idle timeout / supersede / cancel.
	timer := time.NewTimer(s.cfg.PollTimeout)
	defer timer.Stop()

	var batch []*pendingReq
	select {
	case pr := <-box.queue:
		batch = append(batch, pr)
		// Drain any immediately ready items up to maxBatchSize.
		for len(batch) < maxBatchSize {
			select {
			case next := <-box.queue:
				batch = append(batch, next)
			default:
				goto sendBatch
			}
		}
	case <-box.superseded:
		writeErr(w, http.StatusConflict, "superseded", "mailbox was attached by a newer session")
		return
	case <-pollCancel:
		w.WriteHeader(http.StatusNoContent)
		return
	case <-timer.C:
		w.WriteHeader(http.StatusNoContent)
		return
	case <-r.Context().Done():
		return
	}

sendBatch:
	out := make([]wireInboxRequest, 0, len(batch))
	for _, pr := range batch {
		out = append(out, wireInboxRequest{
			ReqID:   pr.id,
			Route:   pr.route,
			BodyB64: base64.RawURLEncoding.EncodeToString(pr.body),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out})
}

func (s *serverImpl) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}
	if !s.checkRate(r) {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many requests from this IP")
		return
	}
	hubKey := strings.TrimPrefix(r.URL.Path, "/relay/v1/send/")
	if hubKey == "" || strings.Contains(hubKey, "/") || !seal.ValidPublic(hubKey) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid target hub_key")
		return
	}
	route := r.URL.Query().Get("route")
	if !allowedRoutes[route] {
		writeErr(w, http.StatusBadRequest, "bad_route", "unsupported sealed route")
		return
	}
	if !s.keyAllowed(hubKey) {
		writeErr(w, http.StatusForbidden, "forbidden", "target hub_key is not permitted on this relay")
		return
	}
	if !isSealedContentType(r.Header.Get("Content-Type")) {
		writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be "+seal.ContentType)
		return
	}

	body, err := readLimited(r.Body, s.cfg.MaxBody)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "sealed envelope exceeds relay limit")
			return
		}
		writeErr(w, http.StatusBadRequest, "bad_request", "failed to read request body")
		return
	}
	if len(body) == 0 {
		writeErr(w, http.StatusBadRequest, "bad_request", "empty envelope")
		return
	}

	reqID, err := randToken(16)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "random failure")
		return
	}
	pr := &pendingReq{
		id:      reqID,
		hubKey:  hubKey,
		route:   route,
		body:    body,
		replyCh: make(chan []byte, 1),
		abortCh: make(chan struct{}),
	}

	now := s.now()
	s.mu.Lock()
	box := s.boxes[hubKey]
	online := box != nil && !box.closed && (box.polling || now.Sub(box.lastSeen) <= s.cfg.OnlineGrace)
	if !online {
		s.mu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "peer_offline", "peer mailbox is offline")
		return
	}
	if box.inFlight >= s.cfg.MaxInFlight {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "peer_busy", "peer has too many in-flight requests")
		return
	}
	box.inFlight++
	box.pending[reqID] = pr
	s.pending[reqID] = pr
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, reqID)
		if _, exists := box.pending[reqID]; exists {
			delete(box.pending, reqID)
		}
		box.inFlight--
		s.mu.Unlock()
	}()

	select {
	case box.queue <- pr:
	default:
		writeErr(w, http.StatusTooManyRequests, "peer_busy", "peer mailbox queue is full")
		return
	}

	timer := time.NewTimer(s.cfg.SendTimeout)
	defer timer.Stop()

	select {
	case ans := <-pr.replyCh:
		w.Header().Set("Content-Type", seal.ContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ans)
	case <-pr.abortCh:
		writeErr(w, http.StatusServiceUnavailable, "peer_offline", "peer mailbox disconnected")
	case <-timer.C:
		writeErr(w, http.StatusGatewayTimeout, "gateway_timeout", "peer did not reply in time")
	case <-r.Context().Done():
		return
	}
}

func (s *serverImpl) handleReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}
	_, hubKey, ok := s.bearerAuth(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid or expired mailbox token")
		return
	}
	reqID := strings.TrimPrefix(r.URL.Path, "/relay/v1/reply/")
	if reqID == "" || strings.Contains(reqID, "/") {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid req_id")
		return
	}
	if !isSealedContentType(r.Header.Get("Content-Type")) {
		writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be "+seal.ContentType)
		return
	}
	body, err := readLimited(r.Body, s.cfg.MaxBody)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "sealed reply exceeds relay limit")
			return
		}
		writeErr(w, http.StatusBadRequest, "bad_request", "failed to read reply body")
		return
	}

	s.mu.Lock()
	pr, exists := s.pending[reqID]
	if !exists || pr.hubKey != hubKey {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "not_found", "request not found or expired")
		return
	}
	delete(s.pending, reqID)
	s.mu.Unlock()

	select {
	case pr.replyCh <- body:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}

func isSealedContentType(ct string) bool {
	media, _, _ := strings.Cut(ct, ";")
	return strings.EqualFold(strings.TrimSpace(media), seal.ContentType)
}

var errTooLarge = errors.New("body exceeds limit")

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	return b, nil
}
