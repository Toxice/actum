package grpcschema_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/host/grpctest"
)

func files(t *testing.T, m map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range m {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const payments = `syntax = "proto3";
package p.v1;
import "types/money.proto";
import "google/protobuf/timestamp.proto";
message Req { string id = 1; }
message Res { Money price = 1; google.protobuf.Timestamp at = 2; }
service S { rpc Get(Req) returns (Res); }
`

const money = `syntax = "proto3";
package p.v1;
message Money { int64 amount_cents = 1; }
`

func TestProtoFile(t *testing.T) {
	dir := files(t, map[string]string{"protos/pay.proto": payments, "protos/types/money.proto": money})
	m, ok, err := grpcschema.Find(dir, "./protos/pay.proto", dir, "h:1", "p.v1.S", "Get")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got := grpcschema.MessageType(m.Output()).String(); got != "{price: {amount_cents: int}?, at: str?}" {
		t.Fatal(got)
	}
	for name, row := range map[string]struct{ service, method, want string }{
		"service": {"p.v1.T", "Get", "no service"}, "method": {"p.v1.S", "Put", "no method"},
	} {
		if _, _, err := grpcschema.Find(dir, "protos/pay.proto", dir, "h:1", row.service, row.method); err == nil || !strings.Contains(err.Message, row.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestProtoIsContained: a .proto and its imports are read inside the program's folder only, and a bad file is
// an error, never a panic or a hang.
func TestProtoIsContained(t *testing.T) {
	root := files(t, map[string]string{
		"secret.proto":    `syntax = "proto3"; message Secret { string s = 1; }`,
		"app/bad.proto":   `syntax = "proto3"; message {`,
		"app/a.proto":     `syntax = "proto3"; import "b.proto";`,
		"app/b.proto":     `syntax = "proto3"; import "a.proto";`,
		"app/self.proto":  `syntax = "proto3"; import "self.proto";`,
		"app/out.proto":   `syntax = "proto3"; import "../secret.proto";`,
		"app/gone.proto":  `syntax = "proto3"; import "nothing.proto";`,
		"app/deep.proto":  `syntax = "proto3"; ` + strings.Repeat("message A {", 50000) + strings.Repeat("}", 50000),
		"app/big.proto":   `syntax = "proto3"; //` + strings.Repeat("x", 2<<20),
		"app/env.txt":     `TOKEN=sekret`,
		"app/empty.proto": "",
	})
	app := filepath.Join(root, "app")
	for _, name := range []string{"bad.proto", "a.proto", "self.proto", "out.proto", "gone.proto", "deep.proto", "big.proto",
		"env.txt", "../secret.proto", filepath.Join(root, "secret.proto"), "missing.proto", "empty.proto"} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _, err := grpcschema.Find(app, name, app, "h:1", "p.S", "M")
			if err == nil || err.Fix == "" || strings.Contains(err.Message, "sekret") {
				t.Errorf("%s: %v", name, err)
			}
		}()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s hangs", name)
		}
	}
}

func TestCache(t *testing.T) {
	dir := t.TempDir()
	if _, ok, err := grpcschema.Find(dir, "", dir, "127.0.0.1:5", grpctest.Service, "Echo"); ok || err != nil {
		t.Fatal("no source:", ok, err)
	}
	if err := grpcschema.Save(dir, "127.0.0.1:5", grpctest.Set()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "127.0.0.1_5.binpb")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := grpcschema.Find(dir, "", dir, "127.0.0.1:5", grpctest.Service, "Echo"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, ok, err := grpcschema.Find(dir, "", dir, "127.0.0.1:5", "other.Service", "M"); ok || err != nil {
		t.Fatal("unknown service:", ok, err)
	}
	if _, _, err := grpcschema.Find(dir, "", dir, "127.0.0.1:5", grpctest.Service, "Nope"); err == nil || !strings.Contains(err.Fix, "--refresh") {
		t.Fatal(err)
	}
	// an IPv6 address makes a legal file name
	if err := grpcschema.Save(dir, "[::1]:5", grpctest.Set()); err != nil {
		t.Fatal(err)
	}
	cycle := grpctest.Set()
	cycle.File[0].Dependency = []string{cycle.File[0].GetName()}
	broken := map[string][]byte{"junk": []byte("not a descriptor \xff\xff\xff"), "truncated": marshal(t, grpctest.Set())[:40], "cycle": marshal(t, cycle),
		"unresolved": marshal(t, &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{grpctest.File()}})}
	for name, b := range broken {
		if err := os.WriteFile(filepath.Join(dir, "h_1.binpb"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := grpcschema.Find(dir, "", dir, "h:1", grpctest.Service, "Echo"); ok || err == nil || !strings.Contains(err.Fix, "--refresh") {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
}

func marshal(t *testing.T, m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMessageTypeEnds(t *testing.T) {
	d, err := grpctest.Files().FindDescriptorByName("payments.v1.Everything")
	if err != nil {
		t.Fatal(err)
	}
	got := grpcschema.MessageType(d.(protoreflect.MessageDescriptor)).String()
	for _, want := range []string{"big: int", "ubig: int", "raw: str", "counts: map<int>", "card: str", "at: str?", "maybe: int?", "extra: map<any>?",
		"child: any", `status: "OPEN" | "PAID" | "VOID"`, "ids: list<int>", "ratio: float"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	// 30 messages that each hold the next one twice would be 2^30 types
	var src strings.Builder
	src.WriteString(`syntax = "proto3"; package p; message M30 {}` + "\n")
	for i := 29; i >= 0; i-- {
		n, m := strconv.Itoa(i), strconv.Itoa(i+1)
		src.WriteString("message M" + n + " { M" + m + " a = 1; M" + m + " b = 2; }\n")
	}
	src.WriteString("service S { rpc Get(M0) returns (M0); }")
	dir := files(t, map[string]string{"x.proto": src.String()})
	md, _, perr := grpcschema.Find(dir, "x.proto", dir, "h:1", "p.S", "Get")
	if perr != nil {
		t.Fatal(perr)
	}
	if n := len(grpcschema.MessageType(md.Input()).String()); n > 200_000 {
		t.Fatalf("the type is %d bytes of text", n)
	}
}

// Past the field budget a type is any, never a record that lacks some of its fields.
func TestMessageTypeHasNoShortRecords(t *testing.T) {
	var src strings.Builder
	src.WriteString(`syntax = "proto3"; package p; message M12 { string x = 1; }` + "\n")
	for i := 11; i >= 0; i-- {
		n, m := strconv.Itoa(i), strconv.Itoa(i+1)
		src.WriteString("message M" + n + " { M" + m + " a = 1; M" + m + " b = 2; }\n")
	}
	src.WriteString("message Resp { M0 first = 1; M0 second = 2; string request_id = 3; }\nservice S { rpc Get(Resp) returns (Resp); }")
	dir := files(t, map[string]string{"x.proto": src.String()})
	md, _, perr := grpcschema.Find(dir, "x.proto", dir, "h:1", "p.S", "Get")
	if perr != nil {
		t.Fatal(perr)
	}
	got := grpcschema.MessageType(md.Output()).String()
	if !strings.Contains(got, "request_id: str") || !strings.Contains(got, "second: ") {
		t.Errorf("a field of the response is missing: ...%s", got[max(0, len(got)-200):])
	}
	if a, b := strings.Count(got, "{a: "), strings.Count(got, ", b: "); a != b {
		t.Errorf("%d records with a, %d of them with b", a, b)
	}
}
