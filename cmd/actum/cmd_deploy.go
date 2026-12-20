package main

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/toxice/actum/internal/deploy"
	"github.com/toxice/actum/internal/errs"
)

// cmdDeploy checks the program, writes a Dockerfile if there is none, prints the Railway steps, and runs
// `railway up` when the Railway CLI is installed.
func cmdDeploy(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print errors as JSON")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "deploy needs one file")
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr)
	if !ok {
		return 1
	}
	// p.Dir is the entry file's folder, so the entry is its bare file name.
	wrote, err := deploy.WriteDockerfile(p.Dir, filepath.Base(pos[0]))
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	if wrote {
		fmt.Fprintln(stdout, "wrote Dockerfile")
	} else {
		fmt.Fprintln(stdout, "kept the existing Dockerfile")
	}
	ignored, err := deploy.WriteIgnoreFiles(p.Dir)
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	for _, name := range ignored {
		fmt.Fprintln(stdout, "wrote "+name)
	}
	fmt.Fprint(stdout, deploy.Instructions(p))
	found, err := deploy.Up(p.Dir, stdout, stderr)
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	if !found {
		fmt.Fprintln(stdout, "install the Railway CLI, then run: railway up")
	}
	return 0
}
