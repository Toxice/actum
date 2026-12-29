// Package serve runs an Ostio program over HTTP: MCP at /mcp, A2A at /a2a, webhooks, /healthz and the scheduler (design 5.6).
package serve

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/mcpserve"
)

const (
	tokenEnv    = "OSTIO_TOKEN"
	a2aTokenEnv = "OSTIO_A2A_TOKEN" // when set, /a2a takes it and not OSTIO_TOKEN
)

var shutdownLimit = 5 * time.Second // a var so a test can shorten it

// isLocal reports whether addr listens on this machine only. An empty host (":8080") counts as local, as the spec says.
func isLocal(addr string) (bool, *errs.Error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, errs.New("bad_address", fmt.Sprintf("cannot read the address %q: %v", addr, err), "write it as host:port, for example :8080 or 127.0.0.1:8080")
	}
	if ip := net.ParseIP(host); host == "" || strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback() {
		return true, nil
	}
	return false, nil
}

// listenAddr is where to bind. An empty host means this machine only, so ":8080" listens on 127.0.0.1, not on every interface.
func listenAddr(addr string) string {
	if host, port, err := net.SplitHostPort(addr); err == nil && host == "" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

// build checks the start-up conditions and returns the HTTP handler and the scheduler (not yet started).
func build(_ context.Context, rt *interp.Runtime, addr, dataDir string) (http.Handler, *scheduler, *errs.Error) {
	local, e := isLocal(addr)
	if e != nil {
		return nil, nil, e
	}
	token, _ := rt.Host.Getenv(tokenEnv)
	if token == "" && !local {
		return nil, nil, errs.New("missing_secret", tokenEnv+" is not set, and "+addr+" is not a local address", "set "+tokenEnv+" in the environment or in .env, or listen on localhost: --http 127.0.0.1:8080")
	}
	a2aToken, _ := rt.Host.Getenv(a2aTokenEnv)
	for name, v := range map[string]string{tokenEnv: token, a2aTokenEnv: a2aToken} {
		if v != "" {
			rt.Secrets[name] = v // so every response and log hides it
		}
	}
	if s := rt.Prog.Server; s != nil && s.A2A != nil && len(s.A2A.Actions) > 1 {
		return nil, nil, errs.At(s.A2A.Pos, "needs_hub", "a2a lists several actions, and serve offers only one", "run: ostio hub <file>")
	}
	if e := rt.CheckSettings(); e != nil {
		return nil, nil, e
	}
	for _, w := range rt.Prog.Webhooks {
		if rt.Secrets[w.Token] == "" {
			return nil, nil, errs.At(w.Pos, "missing_secret", "the token secret "+w.Token+" of webhook "+w.Path+" has no value", "set "+w.Token+" in the environment or in .env")
		}
	}
	sc := newScheduler(rt, dataDir)
	sc.calls = newCalls(rt)
	if e := sc.add(sc.calls.quit, rt.Prog.Schedules); e != nil { // a schedule is cancelled only as other calls are
		return nil, nil, e
	}
	mux := http.NewServeMux()
	// guard is for the routes with no token of their own; webhooks have one
	guard := func(h http.Handler, name, token string) http.Handler {
		if token == "" {
			return requireLoopbackHost(rt, h)
		}
		return requireToken(rt, name, token, h)
	}
	mux.Handle("/mcp", guard(mcpserve.HTTPHandler(mcpserve.Build(rt), token != ""), tokenEnv, token))
	mux.Handle("/hooks/", hooks(sc.calls, rt.Prog.Webhooks))
	if s := rt.Prog.Server; s != nil && s.A2A != nil && len(s.A2A.Actions) == 1 && rt.Prog.Actions[s.A2A.Actions[0]] != nil {
		name, own := a2aTokenEnv, a2aToken
		if own == "" {
			name, own = tokenEnv, token
		}
		var card http.Handler = agentCard(rt, own != "") // public when there is a token: clients read it first
		if own == "" {
			card = requireLoopbackHost(rt, card)
		}
		mux.Handle("GET /.well-known/agent-card.json", card)
		mux.Handle("/a2a", guard(A2AHandler(rt, newMemBackend(sc.calls), maxBody), name, own))
	}
	var health http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	if token == "" {
		health = requireLoopbackHost(rt, health)
	}
	mux.Handle("/healthz", health)
	return mux, sc, nil
}

// requireToken demands the bearer token; name is the variable that holds it, for the fix text.
func requireToken(rt *interp.Runtime, name, token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tokenOK(bearer(r, false), token) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeErr(rt, w, http.StatusUnauthorized, errs.New("unauthorized", "missing or wrong token", "send Authorization: Bearer $"+name))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireLoopbackHost stops DNS rebinding: a web page whose name is made to point at this machine sends that
// name as Host. Without a token nothing else tells it apart from a local client.
func requireLoopbackHost(rt *interp.Runtime, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil { // no port
			host = strings.Trim(r.Host, "[]")
		}
		if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			writeErr(rt, w, http.StatusForbidden, errs.New("forbidden_host", "without "+tokenEnv+" this server answers only to a local Host, not "+r.Host, "call it as localhost or 127.0.0.1, or set "+tokenEnv))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Run serves rt's program on addr until ctx ends, then shuts down and waits for running schedules. It returns nil on a clean stop.
func Run(ctx context.Context, rt *interp.Runtime, addr string, dataDir string) error {
	h, sc, e := build(ctx, rt, addr, dataDir)
	if e != nil {
		return e
	}
	if len(rt.Prog.Schedules) > 0 {
		unlock, e := lockSchedules(rt, dataDir)
		if e != nil {
			return e
		}
		defer unlock()
	}
	ln, err := net.Listen("tcp", listenAddr(addr))
	if err != nil {
		return errs.New("listen_failed", rt.ScrubText(err.Error()), "pick another port with --http, or stop the program that uses this one")
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	sc.start()
	sc.logJSON(map[string]any{"event": "listening", "addr": ln.Addr().String(), "schedules": len(rt.Prog.Schedules), "webhooks": len(rt.Prog.Webhooks)})
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		sc.stop()
		return errs.New("serve_failed", rt.ScrubText(err.Error()), "restart the server")
	case <-ctx.Done():
	}
	running := sc.cron.Stop() // first, so no schedule starts while the server drains; done when the running ones are
	shut, cancel := context.WithTimeout(context.Background(), shutdownLimit)
	defer cancel()
	if err := srv.Shutdown(shut); err != nil { // a client holding an MCP stream open can outlast the timeout
		srv.Close()
		sc.calls.stop()
	}
	select {
	case <-running.Done():
	case <-shut.Done():
		sc.calls.stop()
		select {
		case <-running.Done(): // cancelled, and recorded in runs.jsonl
		case <-time.After(3 * time.Second): // a program it runs may take this long to die
		}
	}
	return nil
}
