package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
	"github.com/toxice/ostio-cli/internal/ostiofile"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
)

func failErr(e *errs.Error, stderr io.Writer) int {
	printErrs(stderr, []*errs.Error{e}, nil, false)
	return 1
}

// cmdUp validates and mounts an Ostiofile project in the foreground until Ctrl+C.
func cmdUp(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	file := fs.String("f", "Ostiofile", "path to the Ostiofile")
	port := fs.Int("port", 0, "hub control port if starting an in-process hub (default 7717)")
	allowLocal := fs.Bool("allow-insecure-local-relay", false, "allow http:// loopback relay URLs for local dev/testing")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: ostio up [-f Ostiofile] [--port N]")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "ostio up cannot run inside a coding-agent session", "run ostio up from a terminal of your own"), stderr)
	}

	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set OSTIO_HUB_DIR"), stderr)
	}
	opt := ostiofile.Options{AllowInsecureLocalRelay: *allowLocal}
	m, ok, exitCode := ensureApproved(*file, dir, opt, false, stdin, stdout, stderr)
	if !ok {
		return exitCode
	}

	ctx, stop := signal.NotifyContext(context.Background(), openSignals...)
	defer stop()

	c, stopHub, e := dialOrStartHub(ctx, dir, *port)
	if e != nil {
		return failErr(e, stderr)
	}
	if stopHub != nil {
		defer func() { _ = stopHub() }()
	}

	st, e := c.MountProject(m.Path, *allowLocal)
	if e != nil {
		return failErr(e, stderr)
	}
	defer func() { _ = c.UnmountProject() }()

	// Wait briefly (up to 2s) for relay handshake so the startup line shows live status when ready.
	if st.Mode == ostiofile.ModeRelay {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if ov, oe := c.ProjectStatus(); oe == nil && ov.RelayState == relay.StateConnected {
				st = ov.ProjectStatus
				break
			}
			select {
			case <-ctx.Done():
				return 0
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	ov, _ := c.ProjectStatus()
	printUpBanner(stdout, st, ov.Peers)

	<-ctx.Done()
	fmt.Fprintln(stdout, "Stopping "+st.Name+"...")
	return 0
}

// cmdApprove reviews and records human approval for an Ostiofile and its .act files.
func cmdApprove(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	file := fs.String("f", "Ostiofile", "path to the Ostiofile")
	allowLocal := fs.Bool("allow-insecure-local-relay", false, "allow http:// loopback relay URLs for local dev/testing")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: ostio approve [-f Ostiofile]")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "ostio approve cannot run inside a coding-agent session", "review and approve from a terminal of your own: ostio approve"), stderr)
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set OSTIO_HUB_DIR"), stderr)
	}
	opt := ostiofile.Options{AllowInsecureLocalRelay: *allowLocal}
	_, ok, exitCode := ensureApproved(*file, dir, opt, true, stdin, stdout, stderr)
	if !ok {
		return exitCode
	}
	return 0
}

// cmdStatus prints the active Ostiofile project, relay state, paired teammates, tools, and shared sessions.
// Read-only: permitted inside coding-agent sessions.
func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: ostio status")
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set OSTIO_HUB_DIR"), stderr)
	}
	c, e := hub.Dial(dir)
	if e != nil {
		return failErr(e, stderr)
	}
	ov, e := c.ProjectStatus()
	if e != nil {
		return failErr(e, stderr)
	}
	printProjectOverview(stdout, ov)
	return 0
}

func ensureApproved(filePath, hubDir string, opt ostiofile.Options, explicit bool, stdin io.Reader, stdout, stderr io.Writer) (*ostiofile.Manifest, bool, int) {
	m, es := ostiofile.Load(filePath, opt)
	if len(es) > 0 {
		printErrs(stderr, es, nil, false)
		return nil, false, 1
	}
	store := ostiofile.NewFileStore(hubDir)
	gate := ostiofile.NewGate(store, time.Now)
	v, e := gate.Verify(m)
	if e != nil {
		return nil, false, failErr(e, stderr)
	}
	if v.State == ostiofile.Unchanged {
		if explicit {
			fmt.Fprintln(stdout, m.File.Project.Name+" is already approved (no changes).")
		}
		return m, true, 0
	}

	// Open book (read-only/best-effort) to show affected paired teammates on role drift.
	var book *hub.Book
	if b, err := hub.OpenBook(hubDir, time.Now); err == nil {
		book = b
	}

	if v.State == ostiofile.Unapproved {
		printManifestSummary(stdout, m)
	} else {
		printManifestDiff(stdout, m, v.Diff, book)
	}

	prompt := "Approve this Ostiofile and its .act files? [y/N]: "
	if v.State == ostiofile.Drifted {
		prompt = "Approve these changes? [y/N]: "
	}
	if !promptYesNo(stdin, stdout, prompt) {
		fmt.Fprintln(stdout, "Cancelled. Nothing was approved.")
		return nil, false, 1
	}

	// Re-load before approving so any file modified while the human read the prompt is refused (stale-digest guard).
	again, es := ostiofile.Load(filePath, opt)
	if len(es) > 0 {
		printErrs(stderr, es, nil, false)
		return nil, false, 1
	}
	if e := gate.Approve(again, m.Digest); e != nil {
		return nil, false, failErr(e, stderr)
	}
	if book != nil && v.State == ostiofile.Drifted && len(v.Diff.Roles) > 0 {
		for _, role := range again.File.Roles {
			if slices.Contains(v.Diff.Roles, role.Name) {
				_, _ = book.SyncRole(again.ID, role.Name, role.Allow, role.PerHour)
			}
		}
	}
	if explicit {
		fmt.Fprintln(stdout, "Approved "+again.File.Project.Name+".")
	}
	return again, true, 0
}

func promptYesNo(stdin io.Reader, stdout io.Writer, prompt string) bool {
	fmt.Fprint(stdout, prompt)
	if stdin == nil {
		return false
	}
	line, _ := bufio.NewReader(stdin).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func dialOrStartHub(ctx context.Context, dir string, port int) (*hub.Client, func() *errs.Error, *errs.Error) {
	c, e := hub.Dial(dir)
	if e == nil {
		return c, nil, nil
	}
	if e.Code != "hub_not_running" {
		return nil, nil, e
	}

	hubCtx, hubCancel := context.WithCancel(context.Background())
	ran := make(chan *errs.Error, 1)
	go func() {
		ran <- hub.Run(hubCtx, hub.Options{
			Port: port,
			Out:  io.Discard,
		})
	}()
	stop := func() *errs.Error {
		hubCancel()
		return <-ran
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		if c, de := hub.Dial(dir); de == nil {
			return c, stop, nil
		}
		select {
		case re := <-ran:
			hubCancel()
			if re != nil {
				return nil, nil, re
			}
			return nil, nil, errs.New("internal_error", "in-process hub exited before becoming ready", "run ostio hub to inspect")
		case <-ctx.Done():
			_ = stop()
			return nil, nil, errs.New("cancelled", "cancelled while starting hub", "run ostio up again")
		case <-time.After(40 * time.Millisecond):
			if time.Now().After(deadline) {
				_ = stop()
				return nil, nil, errs.New("internal_error", "timed out waiting for local hub to start", "check that port is free or pass --port")
			}
		}
	}
}

func printManifestSummary(w io.Writer, m *ostiofile.Manifest) {
	transport := "direct (" + m.File.Transport.URL + ")"
	if m.File.Transport.Mode == ostiofile.ModeRelay {
		transport = "blind E2E relay (" + m.File.Transport.Relay + ")"
	}
	var toolParts []string
	for _, a := range m.Acts {
		if len(a.Permissions) > 0 {
			toolParts = append(toolParts, "./"+a.Rel+" ("+strings.Join(a.Permissions, ", ")+")")
		} else {
			toolParts = append(toolParts, "./"+a.Rel)
		}
	}
	toolsLine := "none"
	if len(toolParts) > 0 {
		toolsLine = strings.Join(toolParts, ", ")
	}
	var roleParts []string
	for _, r := range m.File.Roles {
		roleParts = append(roleParts, fmt.Sprintf("%s (%d actions, %d sessions, %d/hr)", r.Name, len(r.Allow), len(r.Sessions), r.PerHour))
	}
	fmt.Fprintf(w, "Project:   %s (%s)\n", m.File.Project.Name, m.Root)
	fmt.Fprintf(w, "Transport: %s\n", transport)
	fmt.Fprintf(w, "Tools:     %s\n", toolsLine)
	fmt.Fprintf(w, "Roles:     %s\n", strings.Join(roleParts, ", "))
}

func printManifestDiff(w io.Writer, m *ostiofile.Manifest, d ostiofile.Diff, book *hub.Book) {
	var b strings.Builder
	fmt.Fprintf(&b, "Ostiofile or .act files changed since last approval (%s):\n", m.File.Project.Name)
	if len(d.Perms) > 0 {
		b.WriteString("  Permission changes:\n")
		for _, c := range d.Perms {
			fmt.Fprintf(&b, "    %s: [%s] -> [%s]\n", c.Field, c.Old, c.New)
		}
	}
	if len(d.Fields) > 0 {
		b.WriteString("  Ostiofile changes:\n")
		for _, c := range d.Fields {
			fmt.Fprintf(&b, "    %s: %q -> %q\n", c.Field, c.Old, c.New)
		}
	}
	if len(d.Added) > 0 {
		fmt.Fprintf(&b, "  Added .act files:    %s\n", strings.Join(d.Added, ", "))
	}
	if len(d.Removed) > 0 {
		fmt.Fprintf(&b, "  Removed .act files:  %s\n", strings.Join(d.Removed, ", "))
	}
	if len(d.Modified) > 0 {
		fmt.Fprintf(&b, "  Modified .act files: %s\n", strings.Join(d.Modified, ", "))
	}
	if book != nil && len(d.Roles) > 0 {
		var affected []string
		for _, c := range book.ConnectionsFor(m.ID) {
			if slices.Contains(d.Roles, c.Role) {
				affected = append(affected, c.Name+" ("+c.Role+")")
			}
		}
		if len(affected) > 0 {
			slices.Sort(affected)
			fmt.Fprintf(&b, "  Affected teammates:  %s\n", strings.Join(affected, ", "))
		}
	}
	fmt.Fprint(w, b.String())
}

func printUpBanner(w io.Writer, st hub.ProjectStatus, peersList []hub.ProjectPeer) {
	relayNote := "Direct transport (" + st.Mode + ")."
	if st.Mode == ostiofile.ModeRelay {
		relayNote = "Relay " + string(st.RelayState) + " (E2E encrypted)."
	}
	var peerParts []string
	for _, p := range peersList {
		state := "offline"
		if p.Online {
			state = "online"
		}
		peerParts = append(peerParts, fmt.Sprintf("%s (%s)", p.Name, state))
	}
	peerNote := ""
	if len(peerParts) > 0 {
		peerNote = " Paired: " + strings.Join(peerParts, ", ") + "."
	}

	fmt.Fprintf(w, "%s up. %s%s Ctrl+C to stop.\n", st.Name, relayNote, peerNote)
}

func printProjectOverview(w io.Writer, ov hub.ProjectOverview) {
	var b strings.Builder
	if !ov.Active {
		b.WriteString("No active Ostiofile project.\n")
	} else {
		fmt.Fprintf(&b, "Project:  %s (%s)\n", ov.Name, ov.Root)
		if ov.Mode == ostiofile.ModeRelay {
			line := fmt.Sprintf("%s (%s)", ov.RelayState, ov.RelayURL)
			if ov.RelayError != "" && ov.RelayState != relay.StateConnected {
				line += " — " + ov.RelayError
			}
			fmt.Fprintf(&b, "Relay:    %s\n", line)
		} else {
			fmt.Fprintf(&b, "Mode:     %s\n", ov.Mode)
		}
		if len(ov.Peers) == 0 {
			b.WriteString("Peers:    none (run `ostio pair --role <role>` to pair)\n")
		} else {
			b.WriteString("Peers:\n")
			for _, p := range ov.Peers {
				state := "offline"
				if p.Paused {
					state = "paused"
				} else if p.Online {
					state = "online"
				}
				fmt.Fprintf(&b, "  %-16s role=%-12s %s (%d actions, %d/hr)\n", p.Name, p.Role, state, p.Actions, p.PerHour)
			}
		}
		if len(ov.Agents) == 0 {
			b.WriteString("Tools:    none\n")
		} else {
			var names []string
			for _, a := range ov.Agents {
				names = append(names, a.Name+" ("+a.Status+")")
			}
			fmt.Fprintf(&b, "Tools:    %s\n", strings.Join(names, ", "))
		}
	}
	if len(ov.Sessions) == 0 {
		b.WriteString("Sessions: none\n")
	} else {
		b.WriteString("Sessions:\n")
		for _, s := range ov.Sessions {
			folder := s.Folder
			if folder != "" {
				folder = filepath.Base(folder)
			}
			fmt.Fprintf(&b, "  %-16s %-12s %-8s %s\n", s.Name, s.Agent, s.Status, folder)
		}
	}
	fmt.Fprint(w, b.String())
}
