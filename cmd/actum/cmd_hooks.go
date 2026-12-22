package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/toxice/actum/internal/hook"
)

// cmdHooks prints the settings snippet. It writes no file: the user pastes it.
func cmdHooks(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hooks", flag.ContinueOnError)
	target := fs.String("target", "claude-code", "the harness the snippet is for")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 2 || pos[0] != "print" {
		return usageErr(stderr, "write: actum hooks print file.act --target claude-code")
	}
	if *target != "claude-code" {
		return usageErr(stderr, "the only target is claude-code")
	}
	p, ok := loadChecked(pos[1], true, false, stderr)
	if !ok {
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, humanErr(asErr(err)))
		return 1
	}
	file, err := filepath.Abs(pos[1])
	if err != nil {
		fmt.Fprintln(stderr, humanErr(asErr(err)))
		return 1
	}
	stdout.Write(hook.Snippet(p, exe, file))
	fmt.Fprintln(stderr, `Paste "hooks" into your Claude Code settings.json. "onFailure": "block" needs Claude Code v2.1.295 or later.`)
	return 0
}
