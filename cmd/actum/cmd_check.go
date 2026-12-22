package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/toxice/actum/internal/v1/check"
	"github.com/toxice/actum/internal/v1/program"
)

func cmdCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print a JSON array of error records")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "check needs one file")
	}
	p, list := program.Load(pos[0])
	if len(list) == 0 {
		list = check.Check(p)
	}
	printErrs(stdout, list, nil, *asJSON)
	if hasErrors(list) {
		return 1
	}
	if len(list) == 0 && !*asJSON {
		fmt.Fprintln(stdout, "ok")
	}
	return 0
}
