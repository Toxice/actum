// Package relay implements Ostio's stateless blind E2E relay protocol (relay/v1) and Go clients.
// It forwards HPKE-sealed envelopes between hubs without decrypting payloads, holding peer keys,
// logging envelope contents, or persisting state to disk.
package relay

import (
	"context"
	"net/http"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/seal"
)

const (
	DefaultMaxBody     = 2 << 20 // 2 MiB max sealed envelope
	DefaultMaxInFlight = 64      // max concurrent /send per target hub_key
	DefaultPollTimeout = 25 * time.Second
	DefaultSendTimeout = 35 * time.Second
	DefaultTokenTTL    = time.Hour
	DefaultTicketTTL   = 30 * time.Second
	DefaultOnlineGrace = 5 * time.Second
	DefaultRatePerMin  = 240
	ClockSlack         = 10 * time.Minute
)

// ServerConfig configures a stateless blind relay Server.
type ServerConfig struct {
	PublicURL   string        // canonical origin bound into HPKE auth challenges (required)
	AllowKeys   []string      // optional allowlist of permitted hub_keys; empty = open
	MaxBody     int64         // default DefaultMaxBody
	MaxInFlight int           // default DefaultMaxInFlight
	PollTimeout time.Duration // default DefaultPollTimeout
	SendTimeout time.Duration // default DefaultSendTimeout
	TokenTTL    time.Duration // default DefaultTokenTTL
	TicketTTL   time.Duration // default DefaultTicketTTL
	OnlineGrace time.Duration // default DefaultOnlineGrace
	RatePerMin  int           // per-IP rate limit on /auth/start and /send; default DefaultRatePerMin
	TrustProxy  bool          // honour X-Forwarded-For when behind a reverse proxy
	Now         func() time.Time
}

// Server is the stateless blind relay HTTP handler.
type Server struct {
	cfg ServerConfig
	// unexported runtime state added by server implementation
	impl *serverImpl
}

// NewServer validates cfg and constructs a blind relay Server.
func NewServer(cfg ServerConfig) (*Server, *errs.Error) { return newServer(cfg) }

// Handler returns the http.Handler serving /relay/v1/... endpoints.
func (s *Server) Handler() http.Handler { return s.handler() }

// Close cleanly detaches waiting pollers and releases pending sends.
func (s *Server) Close() { s.close() }

// LoadAllowKeys reads newline-separated hub public keys from path (# comments and blank lines ignored).
func LoadAllowKeys(path string) ([]string, *errs.Error) { return loadAllowKeys(path) }

// Sender forwards one HPKE-sealed envelope through a relay to targetHubKey.
type Sender interface {
	Send(ctx context.Context, relayURL, targetHubKey, route string, envelope []byte) ([]byte, *errs.Error)
}

// EnvelopeHandler processes one sealed request delivered to a hub's mailbox and returns the sealed answer bytes.
type EnvelopeHandler interface {
	HandleSealed(ctx context.Context, route string, envelope []byte) ([]byte, *errs.Error)
}

// Client sends sealed envelopes via any relay over HTTP(S).
type Client struct {
	http *http.Client
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithHTTPClient injects a custom *http.Client into Client.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		if hc != nil {
			c.http = hc
		}
	}
}

// NewClient constructs a relay Sender client.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{http: &http.Client{Timeout: DefaultSendTimeout + 10*time.Second}}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Send posts a sealed envelope to <relayURL>/relay/v1/send/<targetHubKey>?route=<route> and returns the sealed answer.
func (c *Client) Send(ctx context.Context, relayURL, targetHubKey, route string, envelope []byte) ([]byte, *errs.Error) {
	return c.send(ctx, relayURL, targetHubKey, route, envelope)
}

// State reports a Mailbox's live connectivity.
type State string

const (
	StateDisconnected State = "disconnected"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
)

// Status is a snapshot of a Mailbox's connectivity state.
type Status struct {
	State     State
	RelayURL  string
	LastError string
	UpdatedAt time.Time
}

// MailboxConfig configures an outbound hub mailbox receiver.
type MailboxConfig struct {
	RelayURL   string
	Key        *seal.Key
	Handler    EnvelopeHandler
	HTTPClient *http.Client
	Now        func() time.Time
	MinBackoff time.Duration // default 1s
	MaxBackoff time.Duration // default 30s
	MaxWorkers int           // default 64
	OnStatus   func(Status)  // optional callback on state transitions
}

// Mailbox authenticates with a relay using the hub's seal.Key, holds the long-poll inbox loop,
// dispatches sealed requests to Handler, and posts sealed replies.
type Mailbox struct {
	impl *mailboxImpl
}

// NewMailbox validates cfg and constructs a Mailbox.
func NewMailbox(cfg MailboxConfig) (*Mailbox, *errs.Error) { return newMailbox(cfg) }

// Run connects to the relay and serves incoming sealed envelopes until ctx is cancelled, then detaches cleanly.
func (m *Mailbox) Run(ctx context.Context) error { return m.run(ctx) }

// Status returns the current connectivity snapshot.
func (m *Mailbox) Status() Status { return m.status() }
