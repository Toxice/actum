package main

import (
	"bytes"
	"context"
	"log"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/hub"
)

func TestHubCommandLines(t *testing.T) {
	t.Setenv("ACTUM_HUB_DIR", t.TempDir())
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"connect"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x", "--as", "dana"}, 1, "hub_not_running"},
		{[]string{"hub", "nothing.act", "--no-browser"}, 1, "not_found"},
		{[]string{"hub", "--port", "65535", "--no-browser"}, 1, "--port"},
		{[]string{"hub", "--terminal"}, 1, "or use the page: actum hub"}, // the output is not a terminal
	} {
		var out, err bytes.Buffer
		if code := realMain(c.args, &out, &err); code != c.code || !strings.Contains(err.String(), c.want) {
			t.Error(c.args, code, err.String())
		}
	}
}

// freePorts is a port with a free one after it.
func freePorts(t *testing.T) int {
	t.Helper()
	for range 200 {
		p := 10000 + 2*rand.IntN(4000)
		a, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		b, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p+1))
		a.Close()
		if err == nil {
			b.Close()
			return p
		}
	}
	t.Fatal("no free ports")
	return 0
}

// The hub of `--terminal`: its output goes to hub.log, and a second screen opens on it and leaves it running.
func TestHostHub(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", dir)
	agent := filepath.Join(t.TempDir(), "notes.act")
	src := "server \"notes\" {\n}\n"
	if err := os.WriteFile(agent, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hub.log"), []byte("of last time"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, logs := os.Stdout, os.Stderr, log.Writer()

	o := hub.Options{Files: []string{agent}, Port: freePorts(t)}
	c, stop, e := hostHub(context.Background(), o)
	if e != nil || stop == nil {
		t.Fatal(e)
	}
	log.Print("a line of the hub")
	if os.Stdout == stdout || os.Stderr == stderr {
		t.Error("the hub may still write to the terminal")
	}
	if s, e := c.State(); e != nil || len(s.Agents) != 1 || s.Agents[0].Status != "running" {
		t.Error(s.Agents, e)
	}
	second, secondStop, e := hostHub(context.Background(), o)
	if second == nil || secondStop != nil || e != nil {
		t.Error("the running hub is not used:", e)
	}
	if e := stop(); e != nil {
		t.Error(e)
	}
	if os.Stdout != stdout || os.Stderr != stderr || log.Writer() != logs {
		t.Error("the terminal was not given back")
	}
	text, err := os.ReadFile(filepath.Join(dir, "hub.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Agents: ", "a line of the hub"} {
		if strings.Contains(string(text), "login=") {
			t.Error("hub.log holds a sign-in link, which an agent could read")
		}
		if !strings.Contains(string(text), want) || strings.Contains(string(text), "of last time") {
			t.Errorf("hub.log: %q", text)
		}
	}
	if _, e := c.State(); e == nil {
		t.Error("the hub still runs")
	}
}
