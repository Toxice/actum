package main

// actum setup: it writes the two plugins and has each agent's own command install them.

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/toxice/actum/internal/bridge"
	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/hub/look"
)

type agentSetup struct {
	id, name, program string
	dir               string     // of its plugin, under ~/.actum/plugins
	install, remove   [][]string // the program's arguments
	check             func() error
	after             string
	path              string // of the program
}

// cmdSetup is given this program's path and whether stdin is a terminal.
func cmdSetup(args []string, self string, stdin io.Reader, tty bool, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	agentFilter := fs.String("agent", "", "only set up or remove one harness (e.g. claude, antigravity, codex, gemini, opencode, cursor)")
	remove := fs.Bool("remove", false, "remove the plugins")
	yes := fs.Bool("yes", false, "do not ask")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum setup [--agent <id>] [--remove] [--yes]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	el, eprint, estyled := look.Of(stderr)
	if !*remove { // the skills call actum by name, so the name must lead here
		if problem := onPath(self); problem != "" {
			if estyled {
				eprint(el.Bad.Bold(true).Render("✗ No changes made: ") + problem + ".\n" +
					el.Dim.Render("Put "+filepath.Dir(self)+" first on PATH, or replace the old actum binary, then run setup again.") + "\n")
			} else {
				fmt.Fprintf(stderr, "No changes made: %s.\nPut %s first on PATH, or replace the old actum binary, then run setup again.\n", problem, filepath.Dir(self))
			}
			return 1
		}
	}
	root := filepath.Join(home, ".actum", "plugins")
	var candidates []agentSetup
	var validIDs []string
	for _, ad := range bridge.Adapters() {
		spec := ad.Setup()
		if spec == nil {
			continue
		}
		validIDs = append(validIDs, ad.ID())
		if *agentFilter != "" && ad.ID() != *agentFilter {
			continue
		}
		dir := filepath.Join(root, spec.Dir)
		var installCmds, removeCmds [][]string
		if spec.Install != nil {
			installCmds = spec.Install(dir)
		}
		if spec.Remove != nil {
			removeCmds = spec.Remove(dir)
		}
		candidates = append(candidates, agentSetup{
			id:      ad.ID(),
			name:    ad.DisplayName(),
			program: spec.Program,
			dir:     dir,
			install: installCmds,
			remove:  removeCmds,
			check:   spec.Check,
			after:   spec.After,
		})
	}
	if *agentFilter != "" && len(candidates) == 0 {
		return usageErr(stderr, "unknown --agent "+*agentFilter+"; choose one of: "+strings.Join(validIDs, ", "))
	}

	var agents []agentSetup
	for _, a := range candidates {
		if a.path, err = exec.LookPath(a.program); err != nil {
			fmt.Fprintf(stdout, "%s is not installed (no %s on the PATH): skipped.\n", a.name, a.program)
			continue
		}
		if a.check != nil {
			if err := a.check(); err != nil {
				if estyled {
					eprint(el.Dim.Render("· ") + el.Bold.Render(a.name) + el.Dim.Render(" is skipped: "+err.Error()+".") + "\n")
				} else {
					fmt.Fprintf(stderr, "%s is skipped: %v.\n", a.name, err)
				}
				code = 1
				continue
			}
		}
		agents = append(agents, a)
	}
	if len(agents) == 0 {
		fmt.Fprintln(stdout, "Nothing to do.")
		return max(code, 0)
	}

	l, print, styled := look.Of(stdout)
	section := func(title string) {
		if styled {
			print(l.Dim.Render(title) + "\n")
		} else {
			fmt.Fprintln(stdout, title)
		}
	}
	files := bridge.PluginFiles(self)
	names := slices.Sorted(maps.Keys(files))
	if *remove {
		section("This removes these folders:")
		for _, a := range agents {
			fmt.Fprintln(stdout, "  "+a.dir)
		}
	} else {
		section("This writes these files:")
		for _, a := range agents {
			for _, name := range names {
				if path := filepath.Join(root, filepath.FromSlash(name)); strings.HasPrefix(path, a.dir+string(filepath.Separator)) {
					fmt.Fprintln(stdout, "  "+path)
				}
			}
		}
	}
	hasCmds := false
	for _, a := range agents {
		if len(a.commands(*remove)) > 0 {
			hasCmds = true
			break
		}
	}
	if hasCmds {
		section("and runs these commands:")
		for _, a := range agents {
			for _, c := range a.commands(*remove) {
				fmt.Fprintln(stdout, "  "+commandLine(a.program, c))
			}
		}
	}
	if !*yes {
		if !tty {
			fmt.Fprintln(stderr, "No changes made: stdin is not a terminal. Run actum setup --yes to continue non-interactively.")
			return 1
		}
		fmt.Fprint(stdout, "Continue? [y/N] ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n') // no line is a no
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "Cancelled; no changes made.")
			return 0
		}
	}

	code = max(code, 0)
	var next []string
next:
	for _, a := range agents {
		if !*remove {
			for _, name := range names {
				path := filepath.Join(root, filepath.FromSlash(name))
				if !strings.HasPrefix(path, a.dir+string(filepath.Separator)) {
					continue
				}
				err := os.MkdirAll(filepath.Dir(path), 0o700)
				if err == nil {
					err = disk.Replace(path, files[name], 0o600)
				}
				if err != nil {
					fmt.Fprintf(stderr, "%s cannot be written: %v\n", path, err)
					code = 1
					continue next
				}
			}
		}
		failed := false
		for _, c := range a.commands(*remove) {
			cmd := exec.Command(a.path, c...)
			cmd.Stdout, cmd.Stderr = stdout, stderr
			if err := cmd.Run(); err != nil {
				if estyled {
					eprint(el.Bad.Bold(true).Render("✗ failed: ") + commandLine(a.program, c) + " " + el.Dim.Render("("+err.Error()+")") + "\n")
				} else {
					fmt.Fprintf(stderr, "failed: %s (%v)\n", commandLine(a.program, c), err)
				}
				code, failed = 1, true
				if !*remove { // the next command needs this one; a removal tries them all
					break
				}
			}
		}
		if failed {
			continue
		}
		if *remove {
			if err := os.RemoveAll(a.dir); err != nil {
				fmt.Fprintf(stderr, "%s cannot be removed: %v\n", a.dir, err)
				code = 1
			}
		}
		next = append(next, a.after)
	}
	if len(next) > 0 {
		if styled {
			print(l.Good.Bold(true).Render("✓ Done.") + " " + l.Dim.Render("What you do next:") + "\n")
		} else {
			fmt.Fprintln(stdout, "Done. What you do next:")
		}
		for _, line := range next {
			fmt.Fprintln(stdout, "  "+line)
		}
	}
	return code
}

func (a agentSetup) commands(remove bool) [][]string {
	if remove {
		return a.remove
	}
	return a.install
}

// commandLine is a command as the user would type it.
func commandLine(program string, args []string) string {
	for _, a := range args {
		if strings.ContainsRune(a, ' ') {
			a = `"` + a + `"`
		}
		program += " " + a
	}
	return program
}

// onPath says why the actum that a command by name runs is not self, or nothing.
func onPath(self string) string {
	found, err := exec.LookPath("actum")
	if err != nil {
		return "there is no actum on the PATH"
	}
	a, errA := os.Stat(found)
	b, errB := os.Stat(self)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return "actum on the PATH is another program (" + found + ")"
	}
	return ""
}
