package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serveProg = `server notes "Notes"

action ping(who: str "Who") -> {msg: str}
  "Say hi."
{
  log("noise on stderr")
  return {msg: "שלום " + who}
}
`

func TestStdioProcess(t *testing.T) {
	f := write(t, serveProg)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.Command(bin, "serve", f)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "ping", Arguments: map[string]any{"who": "x"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if m, _ := res.StructuredContent.(map[string]any); m["msg"] != "שלום x" {
		t.Fatalf("result: %+v", res.StructuredContent)
	}
}

// TestTypesMCPAgainstServe lists the tools of an `actum serve` subprocess through `actum types --mcp`.
func TestTypesMCPAgainstServe(t *testing.T) {
	srv := write(t, serveProg)
	client := write(t, "mcp notes = stdio \""+slash(bin)+" serve "+slash(srv)+"\"\naction a() -> null \"d\" { return null }\n")
	out, stderr, code := run(t, nil, "types", client, "--mcp", "notes")
	if code != 0 || !strings.Contains(out, "ping(who: str)  // Say hi.") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func slash(p string) string { return strings.ReplaceAll(p, `\`, `/`) }
