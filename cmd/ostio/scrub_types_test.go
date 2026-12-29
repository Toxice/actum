package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host/grpctest"
)

func TestScrubberHidesEscapedSpellings(t *testing.T) {
	const secret = `zz9&<>"\9qq`
	b, _ := json.Marshal([]string{"invalid: " + secret})
	if out := scrubber([]string{secret})(string(b)); strings.Contains(out, "zz9") || strings.Contains(out, "9qq") {
		t.Errorf("got %s", out)
	}
}

// types --mcp prints nothing of the secret, wherever the server echoes it.
func TestTypesMCPHidesSecretsEverywhere(t *testing.T) {
	const secret = "zz9&9qq"
	srv := write(t, strings.Replace(serveProg, `who: str "Who"`, `who: str "Who `+secret+`"`, 1))
	client := write(t, "secret KEY\nmcp \"notes\" { stdio = \""+slash(bin)+" serve "+slash(srv)+"\", auth = KEY }\n")
	for _, flags := range [][]string{{"--json"}, nil} {
		out, stderr, code := run(t, []string{"KEY=" + secret}, append([]string{"types", client, "--mcp", "notes"}, flags...)...)
		if code != 0 || strings.Contains(out, "zz9") || strings.Contains(out, "9qq") {
			t.Errorf("%v: exit %d out %q err %q", flags, code, out, stderr)
		}
	}
}

// types --grpc prints nothing of the secret, even when the server's own names hold it.
func TestTypesGRPCHidesSecrets(t *testing.T) {
	s := grpctest.Start(t, grpctest.Options{})
	dir := t.TempDir()
	prog := filepath.Join(dir, "p.act")
	os.WriteFile(prog, []byte("secret PAY\n"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("PAY=amount_cents\n"), 0o600)
	for _, flags := range [][]string{{"--json"}, nil} {
		out, stderr, code := run(t, nil, append([]string{"types", prog, "--grpc", "grpc://" + s.Addr, "--auth", "PAY", "--refresh"}, flags...)...)
		if code != 0 || strings.Contains(out, "amount_cents") || !strings.Contains(out, "***") {
			t.Errorf("%v: exit %d out %q err %q", flags, code, out, stderr)
		}
	}
}
