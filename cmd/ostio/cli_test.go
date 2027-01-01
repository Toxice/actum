package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/bridge"
	"github.com/toxice/ostio-cli/internal/errs"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ostiobin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "ostio.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	os.Setenv("OSTIO_HUB_DIR", filepath.Join(dir, "hub")) // never the real one
	// the tests may run inside an agent's session, where the hub shows no link
	for _, k := range bridge.AllEnvVars() {
		os.Unsetenv(k)
	}
	os.Unsetenv("TMUX_PANE")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// run starts the binary; extraEnv entries are KEY=value.
func run(t *testing.T, extraEnv []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func TestRootHelpAndVersion(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		out, errOut, code := run(t, nil, flag)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit %d stderr %q", flag, code, errOut)
		}
		for _, want := range []string{"Hub & Sessions:", "Inside an Agent Session:", "Projects & Relay (Ostiofile):", "ostio hub"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: stdout missing %q:\n%s", flag, want, out)
			}
		}
		if strings.Contains(out, "session-hook") {
			t.Errorf("%s: must not expose session-hook", flag)
		}
	}
	for _, flag := range []string{"--version", "-v"} {
		out, errOut, code := run(t, nil, flag)
		if code != 0 || errOut != "" || strings.TrimSpace(out) != "ostio "+version {
			t.Fatalf("%s: exit %d out %q err %q", flag, code, out, errOut)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"open", "extra"}, "usage: ostio open"},
		{[]string{"connect"}, "usage: ostio connect"},
	} {
		_, errOut, code := run(t, nil, tc.args...)
		if code != 2 || !strings.HasPrefix(errOut, tc.want) || strings.Contains(errOut, "Hub & Sessions:") {
			t.Errorf("%v: exit %d stderr %q, want concise prefix %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestSubcommandHelpAllCommands(t *testing.T) {
	cmds := []string{
		"hub", "open", "connect", "setup",
		"share", "unshare", "people", "talks", "send", "read",
		"storage", "up", "approve", "pair", "unpair", "status", "relay",
	}
	for _, cmd := range cmds {
		for _, args := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			var o, e bytes.Buffer
			code := realMain(args, &o, &e)
			out, errOut := o.String(), e.String()
			if code != 0 || errOut != "" {
				t.Fatalf("%v: exit %d stderr %q", args, code, errOut)
			}
			if !strings.Contains(out, "ostio "+cmd+" - ") || !strings.Contains(out, "Usage:") || strings.Contains(out, "\x1b[") {
				t.Errorf("%v: bad plain help stdout:\n%s", args, out)
			}
		}
	}
	// Subprocess smoke check for send (must not hang on stdin) and help <cmd>.
	for _, args := range [][]string{{"send", "--help"}, {"help", "hub"}} {
		out, errOut, code := run(t, nil, args...)
		if code != 0 || errOut != "" || !strings.Contains(out, "Usage:") {
			t.Fatalf("subprocess %v: exit %d out=%q err=%q", args, code, out, errOut)
		}
	}
}

func TestErrorsArePlainLines(t *testing.T) {
	var e bytes.Buffer
	printErrs(&e, []*errs.Error{
		{Code: "bad_syntax", Message: "boom", Where: "a.act:1:1", Fix: "fix it"},
		{Code: "unused", Message: "note", Warning: true},
	})
	if e.String() != "a.act:1:1 error bad_syntax: boom (fix: fix it)\nwarning unused: note\n" {
		t.Fatalf("printErrs: %q", e.String())
	}
}
