package testrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/toxice/ostio-cli/internal/grpcschema"
)

const jobsProto = `syntax = "proto3";
package jobs.v1;
import "google/protobuf/duration.proto";
message CreateReq { string id = 1; google.protobuf.Duration ttl = 2; }
message CreateResp { string id = 1; }
service Jobs {
  rpc Create(CreateReq) returns (CreateResp);
  rpc Upload(stream CreateReq) returns (CreateResp);
}
`

// jobs is a program that sends body to method, with a mock and a test that expects its answer.
func jobs(method, body, option string) string {
	return `action "create" { description = "d", output = any, do { GRPC("grpcs://jobs.internal:443/jobs.v1.Jobs/` + method + `", ` + body + `)` + option + ` } }
test "t" {
  mock GRPC "jobs.internal/jobs.v1.Jobs/` + method + `" = {id: "j1"}
  expect create().get("id") == "j1"
}
`
}

// A mocked gRPC call checks the request against the .proto file or the cache, as the real call does.
func TestMockGRPCChecksTheRequest(t *testing.T) {
	dir := t.TempDir()
	run := func(text string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "t.act"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		r := Run(load(t, filepath.Join(dir, "t.act")))
		if e := r.Results[0].Err; e != nil {
			return e.Code + ": " + e.Message
		}
		return ""
	}
	want := func(name, got, part string) {
		t.Helper()
		if (part == "") != (got == "") || !strings.Contains(got, part) {
			t.Errorf("%s: got %q, want %q", name, got, part)
		}
	}
	bad := `{id: "a", ttl: "5m"}`
	want("no schema", run(jobs("Create", bad, "")), "")
	if err := os.WriteFile(filepath.Join(dir, "jobs.proto"), []byte(jobsProto), 0o644); err != nil {
		t.Fatal(err)
	}
	with := `.proto("./jobs.proto")`
	want("good body", run(jobs("Create", `{id: "a", ttl: "300s"}`, with)), "")
	want("bad duration", run(jobs("Create", bad, with)), "validation_error: the body does not fit jobs.v1.CreateReq")
	want("unknown field", run(jobs("Create", `{id: "a", colour: "red"}`, with)), "validation_error")
	want("client streaming", run(jobs("Upload", `{id: "a"}`, with)), "client streaming")
	want("unknown method", run(jobs("Delete", `{id: "a"}`, with)), "has no method Delete")

	files, perr := grpcschema.LoadProto(dir, "jobs.proto")
	if perr != nil {
		t.Fatal(perr)
	}
	set := &descriptorpb.FileDescriptorSet{}
	for _, name := range []string{"google/protobuf/duration.proto", "jobs.proto"} {
		f, err := files.FindFileByPath(name)
		if err != nil {
			t.Fatal(err)
		}
		set.File = append(set.File, proto.Clone(protodesc.ToFileDescriptorProto(f)).(*descriptorpb.FileDescriptorProto))
	}
	if err := grpcschema.Save(grpcschema.CacheDir(dir), "jobs.internal:443", set); err != nil {
		t.Fatal(err)
	}
	want("cache, good body", run(jobs("Create", `{id: "a", ttl: "300s"}`, "")), "")
	want("cache, bad body", run(jobs("Create", bad, "")), "validation_error")
}
