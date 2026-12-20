package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/testrun"
)

// Named cmd_testcmd.go because Go reads any *_test.go file as test-only code.
func cmdTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print load errors as JSON")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "test needs one file")
	}
	p, ok := loadChecked(pos[0], false, *asJSON, stderr)
	if !ok {
		return 1
	}
	// Test secrets are placeholders ("test-NAME") unless the environment has real ones; hide both.
	dotenv, _ := host.LoadDotEnv(filepath.Join(p.Dir, ".env"))
	var secrets []string
	for name := range p.Secrets {
		secrets = append(secrets, "test-"+name)
		if v, ok := os.LookupEnv(name); ok {
			secrets = append(secrets, v)
		} else if v, ok := dotenv[name]; ok {
			secrets = append(secrets, v)
		}
	}
	scrub := scrubber(secrets)
	rep := testrun.Run(p)
	for _, r := range rep.Results {
		if r.OK {
			fmt.Fprintln(stdout, "PASS "+r.Name)
			continue
		}
		e := r.Err
		if e == nil {
			e = errs.New("expect_failed", "the test failed", "")
		}
		fmt.Fprintln(stdout, scrub("FAIL "+r.Name+": "+e.Code+": "+e.Message+fixSuffix(e)))
	}
	fmt.Fprintf(stdout, "%d passed, %d failed\n", rep.Passed, rep.Failed)
	if rep.Failed > 0 {
		return 1
	}
	return 0
}

func fixSuffix(e *errs.Error) string {
	if e.Fix == "" {
		return ""
	}
	return " (fix: " + e.Fix + ")"
}
