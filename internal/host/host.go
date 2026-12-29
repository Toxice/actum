// Package host is the one interface through which every outside effect goes (spec 7). Tests swap in a mock.
package host

import (
	"context"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
)

// MaxBody is the read limit for HTTP bodies, run output and READ; beyond it the call raises too_large.
const MaxBody = 10 << 20

type HTTPRequest struct {
	Method, URL string
	Headers     map[string]string
	Body        []byte
}

// HTTPResponse header names are lower-case. A real host never follows redirects: the caller does, so it
// can check the permission of every hop.
type HTTPResponse struct {
	Status      int
	Headers     map[string]string
	Body        []byte
	ContentType string
}

type RunRequest struct {
	Cmd   string
	Args  []string
	Stdin []byte
	Env   map[string]string // added to the process environment
	Hide  []string          // variables of the process environment the child does not get
	Cwd   string
}

type RunResult struct {
	Code     int
	Out, Err []byte
}

// AskRequest is one ASK of another agent over A2A.
type AskRequest = a2a.Request

// Store is the key-value store. Values are Ostio values (JSON-able).
type Store interface {
	Get(k string) (any, bool, error)
	Set(k string, v any) error
	// Lock holds k against every other Lock of it, in this process and in others, until unlock is called
	// (design 5.9). It does not stop Get or Set. It gives up after 5 s or when ctx ends.
	Lock(ctx context.Context, k string) (unlock func(), err error)
}

// Host methods return *errs.Error for failures the language knows (too_large, http_error, run_failed),
// and the context's own error when a deadline or cancel ended the call.
type Host interface {
	HTTP(ctx context.Context, r HTTPRequest) (*HTTPResponse, error)
	Run(ctx context.Context, r RunRequest) (*RunResult, error)
	LLM(ctx context.Context, r LLMRequest) (string, error)
	MCP(ctx context.Context, server, tool string, args any) (any, error)
	GRPC(ctx context.Context, r GRPCRequest) (any, error)
	Ask(ctx context.Context, r AskRequest) (any, error)
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, b []byte) error
	Store() Store
	Now() time.Time
	UUID() string
	Getenv(name string) (string, bool)
}
