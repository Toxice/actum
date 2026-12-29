package main

// ostio setup --status: which agents are connected. It asks them and changes nothing.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/bridge"
)

var listWait = 10 * time.Second // for an agent to list its plugins

// agentStatus is one agent for a program that shows it, such as the desktop app.
type agentStatus struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	State    string   `json:"state"`  // missing, on, old, off, manual or unknown
	Folder   string   `json:"folder"` // that setup writes
	Commands []string `json:"commands"`
	Note     string   `json:"note"`    // to do in a new session
	After    string   `json:"after"`   // to do in the open ones
	Problem  string   `json:"problem"` // why the state is unknown, or why setup would skip it
}

func setupStatus(candidates []agentSetup, self string, stdout, stderr io.Writer) int {
	list := make([]agentStatus, len(candidates))
	var wg sync.WaitGroup
	for i, a := range candidates {
		wg.Go(func() { list[i] = a.status(self) })
	}
	wg.Wait()
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(list); err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	return 0
}

func (a agentSetup) status(self string) agentStatus {
	s := agentStatus{ID: a.id, Name: a.name, State: "manual", Folder: a.dir, Commands: []string{}, Note: a.note, After: a.after}
	for _, c := range a.install {
		s.Commands = append(s.Commands, commandLine(a.program, c))
	}
	path, err := exec.LookPath(a.program)
	if err != nil {
		s.State = "missing"
		return s
	}
	if len(a.install) == 0 {
		return s
	}
	if a.check != nil {
		if err := a.check(); err != nil {
			s.Problem = err.Error()
		}
	}
	a.path = path
	has, enabled, err := a.installed()
	_, unbroken := os.Stat(a.unfinished())
	switch {
	case err != nil:
		s.State, s.Problem = "unknown", err.Error()
	case unbroken == nil: // the file is there: an update broke off
		s.State = "old"
	case has == "" || !enabled:
		s.State = "off"
		if older(version, has) {
			s.Problem = a.newerIsOff(has)
		}
	case older(has, version) || !older(version, has) && !a.filesAreOurs(self):
		s.State = "old"
	default:
		s.State = "on"
	}
	return s
}

// installed asks the agent itself: a plugin can be removed there too. The version is "" when it has none of ours.
func (a agentSetup) installed() (version string, enabled bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), listWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.path, a.list...)
	cmd.WaitDelay = time.Second // a child of a script can keep the pipe open
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", false, fmt.Errorf("%s did not list its plugins in time", a.name)
	}
	if err != nil {
		return "", false, fmt.Errorf("%s could not list its plugins: %w", a.name, err)
	}
	if version, enabled, err = a.listed(out); err != nil {
		return "", false, fmt.Errorf("the plugins that %s lists cannot be read: %w", a.name, err)
	}
	return version, enabled, nil
}

// filesAreOurs says whether the plugin on the disk is the one that this program would write.
func (a agentSetup) filesAreOurs(self string) bool {
	root := filepath.Dir(a.dir)
	for name, want := range bridge.PluginFiles(self) {
		path := filepath.Join(root, filepath.FromSlash(name))
		if !strings.HasPrefix(path, a.dir+string(filepath.Separator)) {
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

// older compares two versions x.y.z; what follows a "-" does not count, and what is no version is the oldest.
func older(a, b string) bool {
	x, y := numbers(a), numbers(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func numbers(v string) (n [3]int) {
	v, _, _ = strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) != len(n) {
		return n
	}
	for i, p := range parts {
		n[i], _ = strconv.Atoi(p)
	}
	return n
}
