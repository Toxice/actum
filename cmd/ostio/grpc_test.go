package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/toxice/ostio-cli/internal/host/grpctest"
)

func TestTypesGRPC(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	dir := t.TempDir()
	prog := filepath.Join(dir, "p.act")
	src := "action \"a\" {\n  description = \"d\"\n  output = any\n  do { GRPC(\"grpc://" + s.Addr + "/payments.v1.Payments/GetInvoice\", {ident: 1}) }\n}\n"
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PAY=sekret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url := "grpc://" + s.Addr
	out, errOut, code := run(t, nil, "types", prog, "--grpc", url, "--auth", "PAY")
	want := url + "/payments.v1.Payments/GetInvoice({id: str, amount_cents: int}) -> {id: str, amount_cents: int, status: \"OPEN\" | \"PAID\" | \"VOID\", customer: str}"
	if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "-> list<{") || !strings.Contains(out, "Upload: client streaming") {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if s.ReflectionAuth() != "Bearer sekret-token" {
		t.Fatalf("auth %q", s.ReflectionAuth())
	}
	cache := filepath.Join(dir, ".ostio", "grpc", strings.ReplaceAll(s.Addr, ":", "_")+".binpb")
	if b, err := os.ReadFile(cache); err != nil || strings.Contains(string(b), "sekret-token") {
		t.Fatal(err)
	}
	// check reads the cache it just wrote
	if out, errOut, code := run(t, nil, "check", prog); code != 1 || !strings.Contains(out+errOut, "has no field ident") {
		t.Fatalf("check exit %d %s%s", code, out, errOut)
	}
	s.Stop()
	if out, errOut, code := run(t, nil, "types", prog, "--grpc", url); code != 0 || !strings.Contains(out, want) {
		t.Fatalf("from the cache: exit %d\n%s%s", code, out, errOut)
	}
	if out, errOut, code := run(t, nil, "types", prog, "--grpc", url, "--refresh", "--auth", "PAY"); code != 1 || !strings.Contains(errOut, "grpc_error") || strings.Contains(out+errOut, "sekret-token") {
		t.Fatalf("refresh: exit %d\n%s%s", code, out, errOut)
	}
	if _, errOut, code := run(t, nil, "types", prog, "--grpc", "grpc://pay.example:443", "--auth", "PAY"); code != 1 || !strings.Contains(errOut, "permission_denied") {
		t.Fatalf("a token in plain text: exit %d %s", code, errOut)
	}
	if _, errOut, code := run(t, nil, "types", "--grpc", "https://x"); code != 1 || !strings.Contains(errOut, "validation_error") {
		t.Fatalf("bad address: exit %d %s", code, errOut)
	}
	if _, errOut, code := run(t, nil, "types", prog, "--grpc", url, "--auth", "NOPE", "--refresh"); code != 1 || !strings.Contains(errOut, "missing_secret") {
		t.Fatalf("missing secret: exit %d %s", code, errOut)
	}
}

// TestCheckNeverConnects: design 5.11, with a server that counts who knocks.
func TestCheckNeverConnects(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var knocks atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			knocks.Add(1)
			c.Close()
		}
	}()
	f := write(t, "action \"a\" {\n  description = \"d\"\n  output = any\n  do { GRPC(\"grpc://"+l.Addr().String()+"/p.S/M\", {}) }\n}\n")
	out, errOut, code := run(t, nil, "check", f)
	if code != 0 || !strings.Contains(out+errOut, "grpc_schema_missing") || knocks.Load() != 0 {
		t.Fatalf("exit %d, %d connections, %s", code, knocks.Load(), errOut)
	}
}
