package main

// ostio setup: it writes the two plugins and has each agent's own command install them.

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/bridge"
	"github.com/toxice/ostio-cli/internal/disk"
)

type agentSetup struct {
	id, name, program string
	dir               string     // of its plugin, under ~/.ostio/plugins
	install, remove   [][]string // the program's arguments
	check             func() error
	after, note       string
	list              []string // its arguments to list the plugins
	listed            func(out []byte) (version string, enabled bool, err error)
	replace           bool   // it has our plugin already, and would keep that one
	path              string // of the program
	oldDir            string // of the plugin of the old name, when it is there
}

// cmdSetup is given this program's path and whether stdin is a terminal.
func cmdSetup(args []string, self string, stdin io.Reader, tty bool, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	agentFilter := flags.String("agent", "", "only set up or remove one harness (e.g. claude, antigravity, codex, gemini, opencode, cursor)")
	remove := flags.Bool("remove", false, "remove the plugins")
	yes := flags.Bool("yes", false, "do not ask")
	status := flags.Bool("status", false, "say which agents are connected, as JSON")
	pos, code := parseArgs(flags, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 || *status && *remove {
		return usageErr(stderr, "usage: ostio setup [--agent <id>] [--status | --remove] [--yes]")
	}
	// Agents run ostio from other folders, so only the PATH counts. Windows looks in this folder first, and in that of the
	// desktop app it finds Ostio.exe, the app.
	os.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
	home, err := os.UserHomeDir()
	if err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	if !*remove && !*status { // the skills call ostio by name, so the name must lead here
		if problem := onPath(self); problem != "" {
			fmt.Fprintf(stderr, "No changes made: %s.\nPut %s first on PATH, or replace the old ostio binary, then run setup again.\n", problem, filepath.Dir(self))
			return 1
		}
	}
	root := filepath.Join(home, ".ostio", "plugins")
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
			note:    spec.Note,
			list:    spec.List,
			listed:  spec.Listed,
			oldDir:  oldPlugin(home, spec.Dir),
		})
	}
	if *agentFilter != "" && len(candidates) == 0 {
		return usageErr(stderr, "unknown --agent "+*agentFilter+"; choose one of: "+strings.Join(validIDs, ", "))
	}
	if *status {
		return setupStatus(candidates, self, stdout, stderr)
	}

	var agents []agentSetup
	for _, a := range candidates {
		if a.path, err = exec.LookPath(a.program); err != nil {
			fmt.Fprintf(stdout, "%s is not installed (no %s on the PATH): skipped.\n", a.name, a.program)
			continue
		}
		if a.check != nil {
			if err := a.check(); err != nil {
				fmt.Fprintf(stderr, "%s is skipped: %v.\n", a.name, err)
				code = 1
				continue
			}
		}
		if !*remove && a.list != nil {
			has, enabled, _ := a.installed() // what cannot be asked counts as not installed
			if older(version, has) {
				if enabled {
					fmt.Fprintf(stdout, "%s has a newer Ostio plugin (%s): skipped.\n", a.name, has)
				} else {
					fmt.Fprintln(stderr, a.newerIsOff(has))
					code = 1
				}
				continue
			}
			a.replace = has != ""
		}
		agents = append(agents, a)
	}
	if len(agents) == 0 {
		fmt.Fprintln(stdout, "Nothing to do.")
		return max(code, 0)
	}

	section := func(title string) {
		fmt.Fprintln(stdout, title)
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
	for _, a := range agents {
		if a.oldDir != "" {
			fmt.Fprintln(stdout, "and removes the plugin of the old version: "+a.oldDir)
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
			fmt.Fprintln(stderr, "No changes made: stdin is not a terminal. Run ostio setup --yes to continue non-interactively.")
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
		if a.oldDir != "" { // both would answer the same session
			for _, c := range a.remove {
				old := slices.Clone(c)
				for i := range old {
					old[i] = strings.ReplaceAll(old[i], "ostio", disk.OldName)
				}
				_ = exec.Command(a.path, old...).Run() // it may not be installed any more
			}
			if err := os.RemoveAll(a.oldDir); err != nil {
				fmt.Fprintf(stderr, "%s cannot be removed: %v\n", a.oldDir, err)
				code = 1
			}
		}
		if a.replace {
			err := os.MkdirAll(root, 0o700)
			if err == nil {
				err = disk.Replace(a.unfinished(), nil, 0o600)
			}
			if err != nil {
				fmt.Fprintf(stderr, "%s cannot be written: %v\n", a.unfinished(), err)
				code = 1
				continue
			}
		}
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
		for i, c := range a.commands(*remove) {
			cmd := exec.Command(a.path, c...)
			if a.replace && i < len(a.remove) {
				_ = cmd.Run() // a part of it may be gone already
				continue
			}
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
		if err := os.Remove(a.unfinished()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "%s cannot be removed: %v\n", a.unfinished(), err)
			code = 1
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

// newerIsOff is for a plugin that a newer ostio installed and the user turned off: ours must not take its place.
func (a agentSetup) newerIsOff(has string) string {
	return fmt.Sprintf("%s has a newer Ostio plugin (%s) that is turned off. Turn it on in %s, or update Ostio.", a.name, has, a.name)
}

// unfinished is a file that is there from the start of an update to its good end. Without it an update that breaks off
// would look like an agent that the user never connected, or like one that is up to date.
func (a agentSetup) unfinished() string { return a.dir + ".unfinished" }

func (a agentSetup) commands(remove bool) [][]string {
	if remove {
		return a.remove
	}
	if a.replace {
		return slices.Concat(a.remove, a.install)
	}
	return a.install
}

// oldPlugin is the folder of the old version's plugin, or nothing.
func oldPlugin(home, name string) string {
	dir := filepath.Join(home, "."+disk.OldName, "plugins", name)
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return dir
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

// onPath says why the ostio that a command by name runs is not self, or nothing.
func onPath(self string) string {
	found, err := exec.LookPath("ostio")
	if err != nil {
		return "there is no ostio on the PATH"
	}
	a, errA := os.Stat(found)
	b, errB := os.Stat(self)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return "ostio on the PATH is another program (" + found + ")"
	}
	return ""
}
