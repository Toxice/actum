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
	"github.com/toxice/actum/internal/hub"
)

type agentSetup struct {
	name, program   string
	dir             string     // of its plugin, under ~/.actum/plugins
	install, remove [][]string // the program's arguments
	after           string
	path            string // of the program
}

// cmdSetup is given this program's path and whether stdin is a terminal.
func cmdSetup(args []string, self string, stdin io.Reader, tty bool, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	remove := fs.Bool("remove", false, "remove the plugins")
	yes := fs.Bool("yes", false, "do not ask")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "use: actum setup [--remove] [--yes]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	if !*remove { // the skills call actum by name, so the name must lead here
		if problem := onPath(self); problem != "" {
			fmt.Fprintf(stderr, "Nothing was changed: %s.\nPut the folder %s first on the PATH, or replace the old actum with this one, then run setup again.\n", problem, filepath.Dir(self))
			return 1
		}
	}
	root := filepath.Join(home, ".actum", "plugins")
	claude, antigravity := filepath.Join(root, "claude"), filepath.Join(root, "antigravity")
	var agents []agentSetup
	for _, a := range []agentSetup{
		{name: "Claude Code", program: "claude", dir: claude,
			install: [][]string{{"plugin", "marketplace", "add", claude}, {"plugin", "install", "actum@actum"}},
			remove:  [][]string{{"plugin", "uninstall", "actum@actum"}, {"plugin", "marketplace", "remove", "actum"}},
			after:   "Restart the Claude Code sessions that are open."},
		{name: "Antigravity", program: "agy", dir: antigravity,
			install: [][]string{{"plugin", "install", antigravity}},
			remove:  [][]string{{"plugin", "uninstall", "actum"}},
			after:   "Restart the Antigravity sessions that are open, and open /plugin there once to review the hooks."},
	} {
		if a.path, err = exec.LookPath(a.program); err != nil {
			fmt.Fprintf(stdout, "%s is not installed (no %s on the PATH): skipped.\n", a.name, a.program)
			continue
		}
		if a.program == "agy" {
			if _, err := hub.Agy(); err != nil {
				fmt.Fprintf(stderr, "%s is skipped: %v.\n", a.name, err)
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

	files := bridge.PluginFiles(self)
	names := slices.Sorted(maps.Keys(files))
	if *remove {
		fmt.Fprintln(stdout, "This removes these folders:")
		for _, a := range agents {
			fmt.Fprintln(stdout, "  "+a.dir)
		}
	} else {
		fmt.Fprintln(stdout, "This writes these files:")
		for _, a := range agents {
			for _, name := range names {
				if path := filepath.Join(root, filepath.FromSlash(name)); strings.HasPrefix(path, a.dir+string(filepath.Separator)) {
					fmt.Fprintln(stdout, "  "+path)
				}
			}
		}
	}
	fmt.Fprintln(stdout, "and runs these commands:")
	for _, a := range agents {
		for _, c := range a.commands(*remove) {
			fmt.Fprintln(stdout, "  "+commandLine(a.program, c))
		}
	}
	if !*yes {
		if !tty {
			fmt.Fprintln(stderr, "Nothing was changed: there is no terminal to ask in. To go on without asking: actum setup --yes")
			return 1
		}
		fmt.Fprint(stdout, "Continue? [y/N] ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n') // no line is a no
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "Nothing was changed.")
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
				fmt.Fprintf(stderr, "failed: %s (%v)\n", commandLine(a.program, c), err)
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
		fmt.Fprintln(stdout, "Done. What you do next:")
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
