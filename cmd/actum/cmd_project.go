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

	"github.com/toxice/actum/internal/actumfile"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/relay"
)

func failErr(e *errs.Error, stderr io.Writer) int {
	printErrs(stderr, []*errs.Error{e}, nil, false)
	return 1
}

// cmdUp validates and mounts an Actumfile project in the foreground until Ctrl+C.
func cmdUp(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	file := fs.String("f", "Actumfile", "path to the Actumfile")
	port := fs.Int("port", 0, "hub control port if starting an in-process hub (default 7717)")
	noBrowser := fs.Bool("no-browser", true, "do not open a browser window")
	allowLocal := fs.Bool("allow-insecure-local-relay", false, "allow http:// loopback relay URLs for local dev/testing")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum up [-f Actumfile] [--port N] [--no-browser]")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum up cannot run inside a coding-agent session", "run actum up from a terminal of your own"), stderr)
	}

	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	opt := actumfile.Options{AllowInsecureLocalRelay: *allowLocal}
	m, ok, exitCode := ensureApproved(*file, dir, opt, false, stdin, stdout, stderr)
	if !ok {
		return exitCode
	}

	ctx, stop := signal.NotifyContext(context.Background(), openSignals...)
	defer stop()

	c, stopHub, e := dialOrStartHub(ctx, dir, *port, !*noBrowser)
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
	if st.Mode == actumfile.ModeRelay {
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
	if l, print, styled := look.Of(stdout); styled {
		print(l.Dim.Render("Stopping "+st.Name+"...") + "\n")
	} else {
		fmt.Fprintln(stdout, "Stopping "+st.Name+"...")
	}
	return 0
}

// cmdApprove reviews and records human approval for an Actumfile and its .act files.
func cmdApprove(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	file := fs.String("f", "Actumfile", "path to the Actumfile")
	allowLocal := fs.Bool("allow-insecure-local-relay", false, "allow http:// loopback relay URLs for local dev/testing")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum approve [-f Actumfile]")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum approve cannot run inside a coding-agent session", "review and approve from a terminal of your own: actum approve"), stderr)
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	opt := actumfile.Options{AllowInsecureLocalRelay: *allowLocal}
	_, ok, exitCode := ensureApproved(*file, dir, opt, true, stdin, stdout, stderr)
	if !ok {
		return exitCode
	}
	return 0
}

// cmdStatus prints the active Actumfile project, relay state, paired teammates, tools, and shared sessions.
// Read-only: permitted inside coding-agent sessions.
func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum status")
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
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

func ensureApproved(filePath, hubDir string, opt actumfile.Options, explicit bool, stdin io.Reader, stdout, stderr io.Writer) (*actumfile.Manifest, bool, int) {
	m, es := actumfile.Load(filePath, opt)
	if len(es) > 0 {
		printErrs(stderr, es, nil, false)
		return nil, false, 1
	}
	store := actumfile.NewFileStore(hubDir)
	gate := actumfile.NewGate(store, time.Now)
	v, e := gate.Verify(m)
	if e != nil {
		return nil, false, failErr(e, stderr)
	}
	if v.State == actumfile.Unchanged {
		if explicit {
			if l, print, styled := look.Of(stdout); styled {
				print(l.Good.Render("✓ ") + l.Bold.Render(m.File.Project.Name) + l.Dim.Render(" is already approved (no changes).") + "\n")
			} else {
				fmt.Fprintln(stdout, m.File.Project.Name+" is already approved (no changes).")
			}
		}
		return m, true, 0
	}

	// Open book (read-only/best-effort) to show affected paired teammates on role drift.
	var book *hub.Book
	if b, err := hub.OpenBook(hubDir, time.Now); err == nil {
		book = b
	}

	if v.State == actumfile.Unapproved {
		printManifestSummary(stdout, m)
	} else {
		printManifestDiff(stdout, m, v.Diff, book)
	}

	prompt := "Approve this Actumfile and its .act files? [y/N]: "
	if v.State == actumfile.Drifted {
		prompt = "Approve these changes? [y/N]: "
	}
	if !promptYesNo(stdin, stdout, prompt) {
		if l, print, styled := look.Of(stdout); styled {
			print(l.Dim.Render("Cancelled. Nothing was approved.") + "\n")
		} else {
			fmt.Fprintln(stdout, "Cancelled. Nothing was approved.")
		}
		return nil, false, 1
	}

	// Re-load before approving so any file modified while the human read the prompt is refused (stale-digest guard).
	again, es := actumfile.Load(filePath, opt)
	if len(es) > 0 {
		printErrs(stderr, es, nil, false)
		return nil, false, 1
	}
	if e := gate.Approve(again, m.Digest); e != nil {
		return nil, false, failErr(e, stderr)
	}
	if book != nil && v.State == actumfile.Drifted && len(v.Diff.Roles) > 0 {
		for _, role := range again.File.Roles {
			if slices.Contains(v.Diff.Roles, role.Name) {
				_, _ = book.SyncRole(again.ID, role.Name, role.Allow, role.PerHour)
			}
		}
	}
	if explicit {
		if l, print, styled := look.Of(stdout); styled {
			print(l.Good.Render("✓ ") + "Approved " + l.Bold.Render(again.File.Project.Name) + "\n")
		} else {
			fmt.Fprintln(stdout, "Approved "+again.File.Project.Name+".")
		}
	}
	return again, true, 0
}

func promptYesNo(stdin io.Reader, stdout io.Writer, prompt string) bool {
	if l, print, styled := look.Of(stdout); styled {
		print(l.Waits.Bold(true).Render(prompt))
	} else {
		fmt.Fprint(stdout, prompt)
	}
	if stdin == nil {
		return false
	}
	line, _ := bufio.NewReader(stdin).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func dialOrStartHub(ctx context.Context, dir string, port int, openBrowser bool) (*hub.Client, func() *errs.Error, *errs.Error) {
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
			Port:    port,
			Open:    openBrowser,
			Out:     io.Discard,
			NoLink:  true,
			Version: version,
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
			return nil, nil, errs.New("internal_error", "in-process hub exited before becoming ready", "run actum hub to inspect")
		case <-ctx.Done():
			_ = stop()
			return nil, nil, errs.New("cancelled", "cancelled while starting hub", "run actum up again")
		case <-time.After(40 * time.Millisecond):
			if time.Now().After(deadline) {
				_ = stop()
				return nil, nil, errs.New("internal_error", "timed out waiting for local hub to start", "check that port is free or pass --port")
			}
		}
	}
}

func printManifestSummary(w io.Writer, m *actumfile.Manifest) {
	l, print, styled := look.Of(w)
	transport := "direct (" + m.File.Transport.URL + ")"
	if m.File.Transport.Mode == actumfile.ModeRelay {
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
	if !styled {
		fmt.Fprintf(w, "Project:   %s (%s)\n", m.File.Project.Name, m.Root)
		fmt.Fprintf(w, "Transport: %s\n", transport)
		fmt.Fprintf(w, "Tools:     %s\n", toolsLine)
		fmt.Fprintf(w, "Roles:     %s\n", strings.Join(roleParts, ", "))
		return
	}
	var b strings.Builder
	b.WriteString(l.Mark() + " " + l.Bold.Render(m.File.Project.Name) + " " + l.Dim.Render("("+m.Root+")") + "\n")
	b.WriteString("  " + l.Dim.Render("Transport: ") + transport + "\n")
	b.WriteString("  " + l.Dim.Render("Tools:     ") + toolsLine + "\n")
	b.WriteString("  " + l.Dim.Render("Roles:     ") + strings.Join(roleParts, ", ") + "\n")
	print(b.String())
}

func printManifestDiff(w io.Writer, m *actumfile.Manifest, d actumfile.Diff, book *hub.Book) {
	l, print, styled := look.Of(w)
	var b strings.Builder
	if styled {
		b.WriteString(l.Waits.Bold(true).Render("Actumfile or .act files changed since last approval") + " " + l.Dim.Render("("+m.File.Project.Name+")") + "\n")
	} else {
		fmt.Fprintf(&b, "Actumfile or .act files changed since last approval (%s):\n", m.File.Project.Name)
	}
	if len(d.Perms) > 0 {
		b.WriteString("  Permission changes:\n")
		for _, c := range d.Perms {
			fmt.Fprintf(&b, "    %s: [%s] -> [%s]\n", c.Field, c.Old, c.New)
		}
	}
	if len(d.Fields) > 0 {
		b.WriteString("  Actumfile changes:\n")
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
	if styled {
		print(b.String())
	} else {
		fmt.Fprint(w, b.String())
	}
}

func printUpBanner(w io.Writer, st hub.ProjectStatus, peersList []hub.ProjectPeer) {
	relayNote := "Direct transport (" + st.Mode + ")."
	if st.Mode == actumfile.ModeRelay {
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
	if l, print, styled := look.Of(w); styled {
		print(l.Good.Render("✓ ") + l.Bold.Render(st.Name) + " up. " + l.Dim.Render(relayNote+peerNote+" Ctrl+C to stop.") + "\n")
		return
	}
	fmt.Fprintf(w, "%s up. %s%s Ctrl+C to stop.\n", st.Name, relayNote, peerNote)
}

func printProjectOverview(w io.Writer, ov hub.ProjectOverview) {
	l, print, styled := look.Of(w)
	var b strings.Builder
	if !ov.Active {
		if styled {
			b.WriteString(l.Mark() + " " + l.Dim.Render("No active Actumfile project.") + "\n")
		} else {
			b.WriteString("No active Actumfile project.\n")
		}
	} else {
		if styled {
			b.WriteString(l.Mark() + " " + l.Bold.Render(ov.Name) + " " + l.Dim.Render("("+ov.Root+")") + "\n")
		} else {
			fmt.Fprintf(&b, "Project:  %s (%s)\n", ov.Name, ov.Root)
		}
		if ov.Mode == actumfile.ModeRelay {
			line := fmt.Sprintf("%s (%s)", ov.RelayState, ov.RelayURL)
			if ov.RelayError != "" && ov.RelayState != relay.StateConnected {
				line += " — " + ov.RelayError
			}
			fmt.Fprintf(&b, "Relay:    %s\n", line)
		} else {
			fmt.Fprintf(&b, "Mode:     %s\n", ov.Mode)
		}
		if len(ov.Peers) == 0 {
			b.WriteString("Peers:    none (run `actum pair --role <role>` to pair)\n")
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
	if styled {
		print(b.String())
	} else {
		fmt.Fprint(w, b.String())
	}
}
