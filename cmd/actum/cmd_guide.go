package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/toxice/actum/internal/guide"
)

func cmdGuide(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("guide", flag.ContinueOnError)
	full := fs.Bool("full", false, "print the full language reference")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "guide takes no file")
	}
	if *full {
		fmt.Fprint(stdout, guide.Full())
	} else {
		fmt.Fprint(stdout, guide.Short())
	}
	return 0
}
