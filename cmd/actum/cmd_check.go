package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/toxice/actum/internal/check"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/program"
)

// toolInfo is what a person reviews before trusting a file: what each tool may touch and what it calls.
type toolInfo struct {
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	Calls       []string `json:"calls"`
}

func cmdCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON record of the errors and the tools")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum check <file.act> [--json]")
	}
	p, list := program.Load(pos[0])
	tools := []toolInfo{}
	if len(list) == 0 {
		list = check.Check(p)
		for _, a := range p.Tools() {
			tools = append(tools, toolInfo{a.Name, append([]string{}, p.PermissionList(a)...), append([]string{}, p.Calls(a)...)})
		}
	}
	if *asJSON {
		b, _ := json.Marshal(struct {
			Errors []*errs.Error `json:"errors"`
			Tools  []toolInfo    `json:"tools"`
		}{append([]*errs.Error{}, list...), tools})
		fmt.Fprintln(stdout, string(b))
	} else {
		printErrs(stdout, list, nil, false)
		if len(list) == 0 {
			if l, print, ok := look.Of(stdout); ok {
				print(l.Good.Bold(true).Render("✓ ok") + "\n")
			} else {
				fmt.Fprintln(stdout, "ok")
			}
		}
	}
	if hasErrors(list) {
		return 1
	}
	return 0
}
