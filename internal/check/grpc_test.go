package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/grpcschema"
	"github.com/toxice/ostio-cli/internal/host/grpctest"
	"github.com/toxice/ostio-cli/internal/program"
)

func TestGRPCTargetRule(t *testing.T) {
	act := func(target string) string {
		return `action "a" { description = "d", output = any, do { GRPC("` + target + `", {}) } }`
	}
	runRules(t, []rule{
		{"no port", act("grpcs://h/p.S/M"), "validation_error", "host:port"},
		{"not grpc", act("https://h:1/p.S/M"), "validation_error", "host:port"},
		{"no method", act("grpcs://h:1/p.S"), "validation_error", "Method"},
	})
}

// TestGRPCSchemaRules: the body and the result are checked against a .proto file or the cache.
func TestGRPCSchemaRules(t *testing.T) {
	dir := t.TempDir()
	if err := grpcschema.Save(filepath.Join(dir, ".ostio", "grpc"), "h:1", grpctest.Set()); err != nil {
		t.Fatal(err)
	}
	proto := `syntax = "proto3"; package p; enum K { A = 0; B = 1; } message In { K kind = 1; repeated In more = 2; map<string, int64> m = 3; } message Out { int64 n = 1; }
service S { rpc Get(In) returns (Out); rpc All(In) returns (stream Out); rpc Up(stream In) returns (Out); }`
	if err := os.WriteFile(filepath.Join(dir, "s.proto"), []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(body string) []string {
		path := filepath.Join(dir, "t.act")
		src := "action \"a\" {\n  description = \"d\"\n  input { id: str \"id\", n: int \"n\" }\n  output = any\n  do { " + body + " }\n}\n"
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		p, errs := program.Load(path)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		var out []string
		for _, e := range Check(p) {
			out = append(out, e.Code+": "+e.Message)
		}
		return out
	}
	cached := func(body string) string {
		return `GRPC("grpcs://h:1/payments.v1.Payments/GetInvoice", ` + body + `)`
	}
	local := func(method, body string) string {
		return `GRPC("grpcs://h:2/p.S/` + method + `", ` + body + `).proto("./s.proto")`
	}
	for _, row := range []struct{ src, want string }{
		{cached(`{id: input.id, amount_cents: input.n}`), ""},
		{cached(`{amountCents: 1}`), ""},
		{cached(`{id: null}`), ""},
		{cached(`input`), "type_error: payments.v1.GetInvoiceRequest has no field n"},
		{cached(`{ident: "x"}`), "type_error: payments.v1.GetInvoiceRequest has no field ident"},
		{cached(`{id: 1}`), "type_error"},
		{cached(`{amount_cents: input.id}`), "type_error"},
		{cached(`{amount_cents: 1, amountCents: 2}`), "type_error"},
		{cached(`"text"`), "type_error"},
		{cached(`{}`) + `.then(_.status).as(s).then(s + 1)`, "type_error"},
		{`GRPC("grpcs://h:1/payments.v1.Payments/Gone", {})`, "grpc_error: payments.v1.Payments has no method Gone"},
		{`GRPC("grpcs://h:9/p.S/Get", {})`, "grpc_schema_missing"},
		{`"grpcs://h:1/p.S/Get".as(u).GRPC(u, {}).then(1)`, "grpc_schema_missing"},
		{local("Get", `{kind: "B", more: [{kind: "A"}], m: {x: 1}}`), ""},
		{local("Get", `{kind: "C"}`), "type_error"},
		{local("Get", `{more: [{knd: "A"}]}`), "type_error: p.In has no field knd"},
		{local("Get", `{m: {x: "1"}}`), "type_error"},
		{local("All", `{}`) + `.map(_.n + 1)`, ""},
		{local("All", `{}`) + `.then(_ + 1)`, "type_error"},
		{local("Up", `{}`), "grpc_error: p.S/Up uses client streaming"},
		{`GRPC("grpcs://h:2/p.S/Get", {}).proto(input.id)`, "type_error"},
		{`GRPC("grpcs://h:2/p.S/Get", {}).proto("../s.proto")`, "validation_error"},
		{`GRPC("grpcs://h:2/p.S/Get", {}).proto("nothing.proto")`, "grpc_error"},
	} {
		got := strings.Join(check(row.src), "\n")
		if row.want == "" && got != "" || row.want != "" && !strings.HasPrefix(got, row.want) {
			t.Errorf("%s\n  want %q\n  got  %q", row.src, row.want, got)
		}
	}
}

// TestBillingAgainstItsSchema: the example fits the schema it is written for, with nothing to report.
func TestBillingAgainstItsSchema(t *testing.T) {
	dir := t.TempDir()
	b, err := os.ReadFile("../../examples/billing.act")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "billing.act")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := grpcschema.Save(grpcschema.CacheDir(dir), "pay.internal:443", grpctest.Set()); err != nil {
		t.Fatal(err)
	}
	p, errs := program.Load(path)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, e := range Check(p) {
		if e.Code != "missing_secret" {
			t.Error(e)
		}
	}
}
