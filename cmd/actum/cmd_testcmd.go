package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/testrun"
)

// Named cmd_testcmd.go because Go reads any *_test.go file as test-only code.
// The runner scrubs mocked secrets itself, and a test never reads the machine's.
func cmdTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON record of the results; load errors as JSON too")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum test <file.act> [--json]")
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr) // a test must not pass on a program that cannot be served
	if !ok {
		return 1
	}
	rep := testrun.Run(p)
	if *asJSON {
		type result struct {
			Name  string      `json:"name"`
			OK    bool        `json:"ok"`
			Error *errs.Error `json:"error,omitempty"`
		}
		out := struct {
			Passed  int      `json:"passed"`
			Failed  int      `json:"failed"`
			Results []result `json:"results"`
		}{rep.Passed, rep.Failed, []result{}}
		for _, r := range rep.Results {
			out.Results = append(out.Results, result{r.Name, r.OK, r.Err})
		}
		b, _ := json.Marshal(out)
		fmt.Fprintln(stdout, string(b))
	} else if l, print, ok := look.Of(stdout); ok {
		for _, r := range rep.Results {
			if r.OK {
				print(l.Good.Bold(true).Render("PASS") + " " + r.Name + "\n")
				continue
			}
			fix := ""
			if r.Err.Fix != "" {
				fix = " " + l.Dim.Render("(fix: "+r.Err.Fix+")")
			}
			print(l.Bad.Bold(true).Render("FAIL") + " " + l.Bold.Render(r.Name) + ": " + r.Err.Code + ": " + r.Err.Message + fix + "\n")
		}
		summary := fmt.Sprintf("%d passed, %d failed", rep.Passed, rep.Failed)
		if rep.Failed > 0 {
			print(l.Bad.Bold(true).Render(summary) + "\n")
		} else {
			print(l.Good.Bold(true).Render(summary) + "\n")
		}
	} else {
		for _, r := range rep.Results {
			if r.OK {
				fmt.Fprintln(stdout, "PASS "+r.Name)
				continue
			}
			fix := ""
			if r.Err.Fix != "" {
				fix = " (fix: " + r.Err.Fix + ")"
			}
			fmt.Fprintln(stdout, "FAIL "+r.Name+": "+r.Err.Code+": "+r.Err.Message+fix)
		}
		fmt.Fprintf(stdout, "%d passed, %d failed\n", rep.Passed, rep.Failed)
	}
	if rep.Failed > 0 {
		return 1
	}
	return 0
}
