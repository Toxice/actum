package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/toxice/ostio-cli/internal/guide"
)

func cmdGuide(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("guide", flag.ContinueOnError)
	full := fs.Bool("full", false, "print the full language reference")
	agents := fs.Bool("agents", false, "print the guide for programs that offer actions to other agents")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: ostio guide [--full | --agents]")
	}
	if *full && *agents {
		return usageErr(stderr, "usage: ostio guide [--full | --agents] (choose one)")
	}
	switch {
	case *full:
		fmt.Fprint(stdout, guide.Full())
	case *agents:
		fmt.Fprint(stdout, guide.Agents())
	default:
		fmt.Fprint(stdout, guide.Short())
	}
	return 0
}
