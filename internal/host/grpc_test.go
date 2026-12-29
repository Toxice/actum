package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/host/grpctest"
	"github.com/toxice/ostio-cli/internal/value"
)

func grpcReq(addr, method, body string) GRPCRequest {
	var b any
	if body != "" {
		v, err := value.Unmarshal([]byte(body))
		if err != nil {
			panic(err)
		}
		b = v
	}
	return GRPCRequest{Addr: addr, Service: grpctest.Service, Method: method, Body: b}
}

func realGRPC(t *testing.T) *Real {
	r := NewReal(t.TempDir(), nil).(*Real)
	t.Cleanup(func() { r.Close() })
	return r
}

func js(t *testing.T, v any) string {
	t.Helper()
	b, err := value.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantErr(t *testing.T, err error, code, text string) *errs.Error {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != code || !strings.Contains(e.Message, text) || e.Fix == "" {
		t.Fatalf("want %s with %q and a fix, got %#v", code, text, err)
	}
	return e
}

func TestGRPCUnaryAndStream(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	r := realGRPC(t)
	ctx := context.Background()

	q := grpcReq(s.Addr, "GetInvoice", `{"id":"inv_1","amountCents":9007199254740993}`)
	q.Meta = map[string]string{"authorization": "Bearer tok", "x-trace": "7"}
	v, err := r.GRPC(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// the zero enum is present, the int64 keeps every digit
	if got := js(t, v); got != `{"id":"inv_1","amount_cents":9007199254740993,"status":"OPEN","customer":"c9"}` {
		t.Fatal(got)
	}
	if n, _ := v.(*value.Object).Get("amount_cents"); n != int64(9007199254740993) {
		t.Fatalf("%T %v", n, n)
	}
	c := s.Calls()[0]
	if c.Meta.Get("authorization")[0] != "Bearer tok" || c.Meta.Get("x-trace")[0] != "7" || !strings.Contains(c.Body, `"9007199254740993"`) {
		t.Fatalf("%+v", c)
	}

	v, err = r.GRPC(ctx, grpcReq(s.Addr, "ListInvoices", `{"amount_cents":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := v.([]any); len(got) != 2 || !strings.Contains(js(t, got[1]), `"id":"inv_2","amount_cents":9007199254740993,"status":"PAID","customer":""`) {
		t.Fatal(js(t, v))
	}
	// one connection and one reflection serve both calls
	if s.Reflections() != 1 {
		t.Fatalf("reflected %d times", s.Reflections())
	}

	_, err = r.GRPC(ctx, grpcReq(s.Addr, "Upload", `{}`))
	wantErr(t, err, "grpc_error", "client streaming")
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "Nope", `{}`))
	wantErr(t, err, "grpc_error", "Nope")
	q = grpcReq(s.Addr, "GetInvoice", `{}`)
	q.Service = "payments.v1.Other"
	_, err = r.GRPC(ctx, q)
	wantErr(t, err, "grpc_error", "payments.v1.Other")
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{"idd":"x"}`))
	wantErr(t, err, "validation_error", "idd")
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{"amount_cents":"many"}`))
	wantErr(t, err, "validation_error", "amount")
}

// TestGRPCTypes is how each protobuf shape reaches a program.
func TestGRPCTypes(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	r := realGRPC(t)
	body := `{"big":"-9007199254740993","ubig":"18446744073709551615","raw":"aGk=","counts":{"a":"9007199254740993"},"iban":"IL1",` +
		`"at":"2026-01-02T03:04:05Z","wait":"1.500s","maybe":"5","extra":{"n":1.5,"m":2},"child":{"big":"1"},"status":7,"ratio":2,"ids":["1","2"]}`
	v, err := r.GRPC(context.Background(), grpcReq(s.Addr, "Echo", body))
	if err != nil {
		t.Fatal(err)
	}
	got := v.(*value.Object)
	for k, want := range map[string]string{
		"big": `-9007199254740993`, "ubig": `"18446744073709551615"`, "raw": `"aGk="`, "counts": `{"a":9007199254740993}`,
		"iban": `"IL1"`, "at": `"2026-01-02T03:04:05Z"`, "wait": `"1.500s"`, "maybe": `5`, "status": `7`, "ids": `[1,2]`, "small": `0`,
	} {
		x, ok := got.Get(k)
		if !ok || js(t, x) != want {
			t.Errorf("%s = %s, want %s", k, js(t, x), want)
		}
	}
	if x, _ := got.Get("ratio"); x != float64(2) {
		t.Errorf("ratio is %T %v", x, x)
	}
	if _, ok := got.Get("card"); ok {
		t.Error("the unset side of a oneof is there")
	}
	child, _ := got.Get("child")
	if inner := child.(*value.Object); true {
		if x, ok := inner.Get("child"); !ok || x != nil {
			t.Errorf("an unset message is %v", x)
		}
		if x, _ := inner.Get("big"); x != int64(1) {
			t.Errorf("nested big is %v", x)
		}
	}
	if x, _ := got.Get("extra"); !strings.Contains(js(t, x), `"m":2`) {
		t.Errorf("struct %s", js(t, x))
	}
}

// lateTimer is a context whose deadline has passed but whose timer has not yet ended it.
type lateTimer struct {
	context.Context
	deadline time.Time
	done     chan struct{}
}

func (c lateTimer) Deadline() (time.Time, bool) { return c.deadline, true }
func (c lateTimer) Done() <-chan struct{}       { return c.done }
func (c lateTimer) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestGRPCDeadlineBeforeTimer(t *testing.T) {
	reset := status.Error(codes.DeadlineExceeded, "stream terminated by RST_STREAM")
	ctx := lateTimer{context.Background(), time.Now().Add(-time.Millisecond), make(chan struct{})}
	time.AfterFunc(5*time.Millisecond, func() { close(ctx.done) })
	if err := grpcError(ctx, "Get", reset); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != context.DeadlineExceeded {
		t.Errorf("err = %v, ctx.Err() = %v", err, ctx.Err())
	}

	// the server's own DEADLINE_EXCEEDED, with time still left, is the service's error
	early := lateTimer{context.Background(), time.Now().Add(time.Hour), make(chan struct{})}
	var e *errs.Error
	if err := grpcError(early, "Get", reset); !errors.As(err, &e) || e.Code != "grpc_error" || !e.Retryable {
		t.Errorf("server deadline: %v", err)
	}
}

func TestGRPCStatusAndLimits(t *testing.T) {
	big := strings.Repeat("x", 6<<20)
	s := grpctest.Start(t, grpctest.Options{Handle: func(ctx context.Context, method, body string, send func(proto.Message) error) error {
		for _, c := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.NotFound, codes.Unauthenticated} {
			if strings.Contains(body, `"`+c.String()+`"`) {
				return status.Error(c, "no luck")
			}
		}
		if strings.Contains(body, `"huge"`) {
			return send(grpctest.Message("Invoice", `{"id":"`+big+big+`"}`))
		}
		for {
			msg := `{}`
			if strings.Contains(body, `"big"`) {
				msg = `{"id":"` + big + `"}`
			}
			if err := send(grpctest.Message("Invoice", msg)); err != nil {
				return err
			}
			if strings.Contains(body, `"slow"`) {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}})
	r := realGRPC(t)
	ctx := context.Background()
	for code, row := range map[string]struct {
		name  string
		retry bool
	}{"Unavailable": {"UNAVAILABLE", true}, "DeadlineExceeded": {"DEADLINE_EXCEEDED", true}, "ResourceExhausted": {"RESOURCE_EXHAUSTED", true},
		"NotFound": {"NOT_FOUND", false}, "Unauthenticated": {"UNAUTHENTICATED", false}} {
		_, err := r.GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{"id":"`+code+`"}`))
		if e := wantErr(t, err, "grpc_error", row.name); e.Retryable != row.retry {
			t.Errorf("%s: retryable = %v", code, e.Retryable)
		}
	}
	_, err := r.GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{"id":"huge"}`))
	if e := wantErr(t, err, "too_large", "10 MB"); e.Retryable {
		t.Error("too_large is retryable")
	}
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "ListInvoices", `{"id":"big"}`))
	wantErr(t, err, "too_large", "10 MB")
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "ListInvoices", `{"id":"empty"}`)) // endless empty messages
	wantErr(t, err, "too_large", "10 MB")
	_, err = r.GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{"id":"`+big+big+`"}`))
	wantErr(t, err, "too_large", "request")

	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, err := r.GRPC(short, grpcReq(s.Addr, "ListInvoices", `{"id":"slow"}`)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an endless stream ended with %v", err)
	}
	cancelled, stop := context.WithCancel(ctx)
	time.AfterFunc(100*time.Millisecond, stop)
	if _, err := r.GRPC(cancelled, grpcReq(s.Addr, "ListInvoices", `{"id":"slow"}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel gave %v", err)
	}
}

func TestGRPCReflectionVersionsAndTransport(t *testing.T) {
	ctx := context.Background()
	s := grpctest.Start(t, grpctest.Options{Alpha: true})
	if _, err := realGRPC(t).GRPC(ctx, grpcReq(s.Addr, "GetInvoice", `{}`)); err != nil {
		t.Fatalf("v1alpha: %v", err)
	}
	none := grpctest.Start(t, grpctest.Options{NoRefl: true})
	_, err := realGRPC(t).GRPC(ctx, grpcReq(none.Addr, "GetInvoice", `{}`))
	wantErr(t, err, "grpc_error", "reflection")

	// grpcs must speak TLS: a plaintext server is refused, and the token is not in the error
	q := grpcReq(s.Addr, "GetInvoice", `{}`)
	q.TLS, q.Meta = true, map[string]string{"authorization": "Bearer sekret-token"}
	_, err = realGRPC(t).GRPC(ctx, q)
	if e := wantErr(t, err, "grpc_error", "UNAVAILABLE"); strings.Contains(e.Message+e.Fix, "sekret-token") {
		t.Fatal(e)
	}
	if len(s.Calls()) != 1 {
		t.Fatalf("calls %d", len(s.Calls()))
	}

	// Close leaves nothing running
	before := runtime.NumGoroutine()
	r := NewReal(t.TempDir(), nil).(*Real)
	if _, err := r.GRPC(ctx, grpcReq(s.Addr, "ListInvoices", `{}`)); err != nil {
		t.Fatal(err)
	}
	r.Close()
	for i := 0; runtime.NumGoroutine() > before; i++ {
		if i > 200 {
			t.Fatalf("%d goroutines before, %d after Close", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestGRPCSchemaSources: the .proto file first, then the cache, then reflection.
func TestGRPCSchemaSources(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{NoRefl: true})
	dir := t.TempDir()
	proto := `syntax = "proto3"; package payments.v1; message Q { string id = 1; } message R { string id = 1; int64 amount_cents = 2; }
service Payments { rpc GetInvoice(Q) returns (R); }`
	if err := os.WriteFile(filepath.Join(dir, "p.proto"), []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	q := grpcReq(s.Addr, "GetInvoice", `{"id":"i"}`)
	q.Dir, q.Proto = dir, "./p.proto"
	v, err := realGRPC(t).GRPC(context.Background(), q)
	if err != nil || js(t, v) != `{"id":"inv_1","amount_cents":9007199254740993}` {
		t.Fatal(err, js(t, v))
	}
	q = grpcReq(s.Addr, "GetInvoice", `{"id":"i"}`)
	q.CacheDir = filepath.Join(dir, "cache")
	if err := grpcschema.Save(q.CacheDir, s.Addr, grpctest.Set()); err != nil {
		t.Fatal(err)
	}
	if v, err = realGRPC(t).GRPC(context.Background(), q); err != nil || !strings.Contains(js(t, v), `"status":"OPEN"`) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(q.CacheDir, strings.ReplaceAll(s.Addr, ":", "_")+".binpb"), []byte{0xff, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = realGRPC(t).GRPC(context.Background(), q)
	wantErr(t, err, "grpc_error", "cache")
}
