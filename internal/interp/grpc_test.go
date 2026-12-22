package interp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/host/grpctest"
)

func grpcAct(addr, tail string) string {
	return `secret TOKEN
action "t" {
  description = "d"
  do { GRPC("grpc://` + addr + `/payments.v1.Payments/GetInvoice", {id: "i"})` + tail + ` }
}
`
}

func TestGRPCStep(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	rt := realRT(t, grpcAct(s.Addr, `.auth(TOKEN).header("X-Trace", "a").header("x-trace", "b")`), map[string]string{"TOKEN": "sekret"})
	v, err := rt.Call(context.Background(), "t", nil)
	if got := result(t, v, err); got != `{"id":"inv_1","amount_cents":9007199254740993,"status":"OPEN","customer":"c9"}` {
		t.Fatal(got)
	}
	m := s.Calls()[0].Meta
	if m.Get("authorization")[0] != "Bearer sekret" || strings.Join(m.Get("x-trace"), ",") != "b" {
		t.Fatal(m)
	}
}

func TestGRPCRetry(t *testing.T) {
	for _, row := range []struct {
		code  codes.Code
		calls int
	}{{codes.Unavailable, 3}, {codes.DeadlineExceeded, 3}, {codes.ResourceExhausted, 3}, {codes.NotFound, 1}} {
		s := grpctest.Start(t, grpctest.Options{Handle: func(context.Context, string, string, func(proto.Message) error) error {
			return status.Error(row.code, "told sekret")
		}})
		rt := realRT(t, grpcAct(s.Addr, `.auth(TOKEN).retry(2, safe)`), map[string]string{"TOKEN": "sekret"})
		rt.retrySleep = func(time.Duration) {}
		e := callErr(t, rt)
		if e.Code != "grpc_error" || len(s.Calls()) != row.calls {
			t.Errorf("%s: %s after %d calls", row.code, e.Code, len(s.Calls()))
		}
		if strings.Contains(e.Message, "sekret") {
			t.Errorf("the token is in %q", e.Message)
		}
	}
}

func TestGRPCPermissions(t *testing.T) {
	remote := func(scheme, extra string) string {
		return `action "t" {
  description = "d"
  ` + extra + `
  do { GRPC("` + scheme + `://pay.example:1/p.S/M", {}).timeout(200ms) }
}
`
	}
	// plaintext to another machine needs an allow that names the host
	for _, extra := range []string{"", `allow { net = ["*.example"] }`} {
		e := callErr(t, realRT(t, remote("grpc", extra), nil))
		if e.Code != "permission_denied" || !strings.Contains(e.Fix, `net = ["pay.example"]`) {
			t.Fatalf("%q: %v", extra, e)
		}
	}
	h := &grpcRecorder{fakeHost: fakeHost{}}
	for _, src := range []string{remote("grpc", `allow { net = ["PAY.example"] }`), remote("grpcs", "")} {
		if _, err := newRT(t, src, h).Call(context.Background(), "t", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.got) != 2 || h.got[0].TLS || !h.got[1].TLS || h.got[0].Addr != "pay.example:1" {
		t.Fatalf("%+v", h.got)
	}
	// a target built at run time is checked before anything is dialled
	dyn := `action "t" {
  description = "d"
  do { "grpcs://evil.example:1/p.S/M".as(u).GRPC(u, {}) }
}
`
	if e := callErr(t, newRT(t, dyn, h)); e.Code != "permission_denied" || len(h.got) != 2 {
		t.Fatal(e)
	}
	bad := `action "t" {
  description = "d"
  do { "grpc://nohost".as(u).GRPC(u, {}) }
}
`
	if e := callErr(t, newRT(t, bad, h)); e.Code != "validation_error" {
		t.Fatal(e)
	}
}

type grpcRecorder struct {
	fakeHost
	got []host.GRPCRequest
}

func (h *grpcRecorder) GRPC(_ context.Context, r host.GRPCRequest) (any, error) {
	h.got = append(h.got, r)
	return nil, nil
}

// TestBillingEndToEnd calls the billing example's action against the local server; only the address is changed.
func TestBillingEndToEnd(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	b, err := os.ReadFile("../../examples/billing.act")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Replace(string(b), "grpcs://pay.internal:443", "grpc://"+s.Addr, 1)
	rt := realRT(t, src, map[string]string{"PAY_TOKEN": "tok"})
	v, cerr := rt.Call(context.Background(), "get_invoice", obj(t, `{"id":"inv_1"}`))
	if got := result(t, v, cerr); got != `{"id":"inv_1","amount_cents":9007199254740993,"status":"OPEN"}` {
		t.Fatal(got)
	}
	if c := s.Calls()[0]; c.Meta.Get("authorization")[0] != "Bearer tok" || c.Body != `{"id":"inv_1"}` {
		t.Fatalf("%+v", c)
	}
	s.Stop()
	if _, cerr = rt.Call(context.Background(), "get_invoice", obj(t, `{"id":"inv_1"}`)); cerr == nil || cerr.Code != "invoice_unavailable" {
		t.Fatal(cerr)
	}
}

func TestGRPCProtoOption(t *testing.T) {
	h := &grpcRecorder{fakeHost: fakeHost{}}
	rt := newRT(t, `action "t" {
  description = "d"
  do { GRPC("grpcs://h.example:1/p.S/M", {}).proto("./p.proto") }
}
`, h)
	if _, err := rt.Call(context.Background(), "t", nil); err != nil {
		t.Fatal(err)
	}
	if q := h.got[0]; q.Proto != "./p.proto" || q.Dir != rt.Prog.Dir || q.CacheDir != filepath.Join(rt.Prog.Dir, ".actum", "grpc") {
		t.Fatalf("%+v", q)
	}
}
