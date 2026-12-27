package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hook"
	"github.com/toxice/actum/internal/hub/look"
)

// cmdHooks prints the settings snippet. It writes no file: the user pastes it.
func cmdHooks(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hooks", flag.ContinueOnError)
	target := fs.String("target", "claude-code", "the harness the snippet is for")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 2 || pos[0] != "print" {
		return usageErr(stderr, "usage: actum hooks print <file.act> [--target claude-code|gemini-cli|codex|cursor|antigravity]")
	}
	p, ok := loadChecked(pos[1], true, false, stderr)
	if !ok {
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, false)
		return 1
	}
	file, err := filepath.Abs(pos[1])
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, false)
		return 1
	}
	snippet, note, err := hook.SnippetFor(*target, p, exe, file)
	if err != nil {
		return usageErr(stderr, err.Error())
	}
	stdout.Write(snippet)
	if l, print, styled := look.Of(stderr); styled {
		print(l.Dim.Render(note) + "\n")
	} else {
		fmt.Fprintln(stderr, note)
	}
	return 0
}
