package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/toxice/actum/internal/deploy"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
)

// cmdDeploy checks the program, writes a Dockerfile if there is none, prints the Railway steps, and runs
// `railway up` when the Railway CLI is installed.
func cmdDeploy(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON record instead of text; errors too")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum deploy <file.act> [--json]")
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr)
	if !ok {
		return 1
	}
	// p.Dir is the entry file's folder, so the entry is its bare file name.
	wroteDocker, err := deploy.WriteDockerfile(p.Dir, filepath.Base(pos[0]))
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	ignored, err := deploy.WriteIgnoreFiles(p.Dir)
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	wrote := ignored
	if wroteDocker {
		wrote = append([]string{"Dockerfile"}, ignored...)
	}
	upOut := stdout
	l, print, styled := look.Of(stdout)
	if *asJSON {
		upOut = stderr // stdout carries the JSON record only
	} else if styled {
		if wroteDocker {
			print(l.Good.Render("✓ ") + "wrote " + l.Bold.Render("Dockerfile") + "\n")
		} else {
			print(l.Faint.Render("· ") + l.Dim.Render("kept the existing Dockerfile") + "\n")
		}
		for _, name := range ignored {
			print(l.Good.Render("✓ ") + "wrote " + l.Bold.Render(name) + "\n")
		}
		print(l.Dim.Render(deploy.Instructions(p)))
	} else {
		if wroteDocker {
			fmt.Fprintln(stdout, "wrote Dockerfile")
		} else {
			fmt.Fprintln(stdout, "kept the existing Dockerfile")
		}
		for _, name := range ignored {
			fmt.Fprintln(stdout, "wrote "+name)
		}
		fmt.Fprint(stdout, deploy.Instructions(p))
	}
	found, err := deploy.Up(p.Dir, upOut, stderr, p.SecretEnv()...)
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
		return 1
	}
	if *asJSON {
		railway := "ran"
		if !found {
			railway = "not_found"
		}
		b, _ := json.Marshal(map[string]any{"wrote": wrote, "variables": deploy.Variables(p), "volume": deploy.VolumeCommand, "railway": railway})
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	if !found {
		if styled {
			print(l.Dim.Render("install the Railway CLI, then run: ") + l.Bold.Render("railway up") + "\n")
		} else {
			fmt.Fprintln(stdout, "install the Railway CLI, then run: railway up")
		}
	}
	return 0
}
