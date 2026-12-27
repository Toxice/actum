package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/signal"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/relay"
)

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// cmdRelay runs a standalone stateless blind E2E relay server until Ctrl+C.
func cmdRelay(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	listen := fs.String("listen", ":8443", "address to listen on (e.g. :8443 or 127.0.0.1:8443)")
	publicURL := fs.String("public-url", "", "canonical origin bound into HPKE auth challenges (e.g. https://relay.example.com)")
	allowKeysFile := fs.String("allow-keys-file", "", "path to newline-separated allowed hub public keys")
	maxBody := fs.Int64("max-body", relay.DefaultMaxBody, "maximum sealed envelope size in bytes")
	ratePerMin := fs.Int("rate-per-min", relay.DefaultRatePerMin, "per-IP requests per minute on /auth/start and /send")
	trustProxy := fs.Bool("trust-proxy", false, "honour X-Forwarded-For when behind a reverse proxy")
	var allowKeys stringListFlag
	fs.Var(&allowKeys, "allow-key", "permit this 43-char hub public key (repeatable)")

	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum relay [--listen :8443] [--public-url https://...] [--allow-key <key>] [--allow-keys-file <path>]")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum relay cannot run inside a coding-agent session", "start the relay from a terminal of your own: actum relay"), stderr)
	}

	keys := append([]string{}, allowKeys...)
	if *allowKeysFile != "" {
		fromFile, e := relay.LoadAllowKeys(*allowKeysFile)
		if e != nil {
			return failErr(e, stderr)
		}
		keys = append(keys, fromFile...)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return failErr(errs.New("internal_error", "cannot listen on "+*listen+": "+err.Error(), "choose a free address with --listen"), stderr)
	}
	defer ln.Close()

	pub := strings.TrimSpace(*publicURL)
	if pub == "" {
		host, port, _ := net.SplitHostPort(ln.Addr().String())
		if host == "127.0.0.1" || host == "::1" || host == "localhost" {
			pub = "http://" + net.JoinHostPort(host, port)
		} else {
			return failErr(errs.New("validation_error", "--public-url is required when listening on a non-loopback address", "pass --public-url https://relay.example.com"), stderr)
		}
	}

	srv, e := relay.NewServer(relay.ServerConfig{
		PublicURL:  pub,
		AllowKeys:  keys,
		MaxBody:    *maxBody,
		RatePerMin: *ratePerMin,
		TrustProxy: *trustProxy,
	})
	if e != nil {
		return failErr(e, stderr)
	}
	defer srv.Close()

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), openSignals...)
	defer stop()

	failed := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
		close(failed)
	}()

	if l, print, styled := look.Of(stdout); styled {
		print(l.Good.Render("✓ ") + l.Bold.Render("Actum relay") + " listening on " + l.Bold.Render(ln.Addr().String()) + " " + l.Dim.Render("("+pub+"). Ctrl+C to stop.") + "\n")
	} else {
		fmt.Fprintf(stdout, "Actum relay listening on %s (%s). Ctrl+C to stop.\n", ln.Addr().String(), pub)
	}

	select {
	case <-ctx.Done():
	case err := <-failed:
		if err != nil {
			return failErr(errs.New("internal_error", "relay stopped: "+err.Error(), "restart actum relay"), stderr)
		}
	}

	srv.Close()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	return 0
}
