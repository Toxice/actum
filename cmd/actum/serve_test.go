package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serveProg = `server "notes" { description = "Notes" }

action "ping" {
  description = "Say hi."
  input { who: str "Who" }
  output { msg: str }
  do { LOG("noise on stderr").then({msg: "שלום {input.who}"}) }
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
	client := write(t, "mcp \"notes\" { stdio = \""+slash(bin)+" serve "+slash(srv)+"\" }\n")
	out, stderr, code := run(t, nil, "types", client, "--mcp", "notes")
	if code != 0 || !strings.Contains(out, "ping(who: str)  // Say hi.") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestTypesMCPJSONAgainstServe(t *testing.T) {
	srv := write(t, serveProg)
	client := write(t, "mcp \"notes\" { stdio = \""+slash(bin)+" serve "+slash(srv)+"\" }\n")
	out, stderr, code := run(t, nil, "types", client, "--mcp", "notes", "--json")
	var tools []struct {
		Name, Description string
		InputSchema       map[string]any
	}
	if code != 0 || json.Unmarshal([]byte(out), &tools) != nil || len(tools) == 0 || tools[0].Name != "ping" || tools[0].Description != "Say hi." || tools[0].InputSchema["type"] != "object" {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func slash(p string) string { return strings.ReplaceAll(p, `\`, `/`) }

const httpProg = `server "hooks" { description = "Hooks" }

secret HOOK_TOKEN

action "tick" {
  description = "Tick."
  output = int
  do { 1 }
}

action "hi" {
  description = "Say hi."
  input { who: str "Who" }
  output { msg: str }
  do { {msg: "hi {input.who}"} }
}

schedule "tick" { every = 1s, action = tick }
webhook "/hi" { token = HOOK_TOKEN, action = hi }
`

// TestStdioStopsOnMissingSetting: a server must not start half configured.
func TestStdioStopsOnMissingSetting(t *testing.T) {
	f := write(t, "setting ACTUM_TEST_SKU\n")
	stdout, stderr, code := run(t, nil, "serve", f)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "missing_setting") {
		t.Fatalf("exit %d out %q err %q", code, stdout, stderr)
	}
}

const stdioProg = `server "hooks" { description = "Hooks" }

action "tick" {
  description = "Tick."
  output = int
  do { 1 }
}

schedule "tick" { every = 1s, action = tick }
`

// TestStdioHasNoScheduler: a stdio server is started once per client, so it must never run the schedules.
func TestStdioHasNoScheduler(t *testing.T) {
	f, data := write(t, stdioProg), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.Command(bin, "serve", f)
	cmd.Env = append(os.Environ(), "ACTUM_DATA_DIR="+data)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	time.Sleep(2200 * time.Millisecond) // long enough for `every 1s` to fire twice
	if _, err := os.Stat(filepath.Join(data, "runs.jsonl")); err == nil {
		t.Fatal("stdio mode ran a schedule")
	}
}

// TestHTTPProcess starts `actum serve --http` for real: health, a webhook, and a schedule that writes runs.jsonl.
func TestHTTPProcess(t *testing.T) {
	f, data := write(t, httpProg), t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cmd := exec.Command(bin, "serve", f, "--http", addr)
	cmd.Env = append(os.Environ(), "ACTUM_DATA_DIR="+data, "HOOK_TOKEN=tok")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	base := "http://" + addr
	for i := 0; ; i++ {
		if res, err := http.Get(base + "/healthz"); err == nil {
			res.Body.Close()
			break
		}
		if i > 100 {
			t.Fatal("server did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	req, _ := http.NewRequest("POST", base+"/hooks/hi", strings.NewReader(`{"who":"x"}`))
	req.Header.Set("Authorization", "Bearer tok")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != `{"msg":"hi x"}` {
		t.Fatalf("webhook: %d %s", res.StatusCode, body)
	}
	for i := 0; ; i++ {
		if b, _ := os.ReadFile(filepath.Join(data, "runs.jsonl")); strings.Contains(string(b), `"ok":true`) {
			break
		}
		if i > 80 {
			t.Fatal("the schedule never wrote runs.jsonl")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
