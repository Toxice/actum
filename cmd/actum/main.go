package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/toxice/actum/internal/check"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/program"
	v1check "github.com/toxice/actum/internal/v1/check"
	v1program "github.com/toxice/actum/internal/v1/program"
)

const version = "0.1.0"

const usage = `usage: actum <command> [args]
  check file.act [--json]
  run file.act name [--args '{json}'] [key=value ...] [--json]
  test file.act [--json]
  types file.act [--mcp name] [--json]
  serve file.act [--json] [--http ADDR]
  deploy file.act [--json]
  guide [--full]
  version`

func main() { os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr)) }

// realMain returns the exit code: 0 ok, 1 check/run/test errors, 2 usage. Commands never call os.Exit,
// so their deferred Close calls (stdio MCP child processes!) always run.
func realMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	rest := args[1:]
	switch args[0] {
	case "check":
		return cmdCheck(rest, stdout, stderr)
	case "run":
		return cmdRun(rest, stdout, stderr)
	case "test":
		return cmdTest(rest, stdout, stderr)
	case "types":
		return cmdTypes(rest, stdout, stderr)
	case "serve":
		return cmdServe(rest, stdout, stderr)
	case "deploy":
		return cmdDeploy(rest, stdout, stderr)
	case "guide":
		return cmdGuide(rest, stdout, stderr)
	case "version":
		fmt.Fprintln(stdout, "actum "+version)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n%s\n", args[0], usage)
	return 2
}

// parseArgs parses flags that may come before or after the positional arguments.
func parseArgs(fs *flag.FlagSet, args []string, stderr io.Writer) (pos []string, code int) {
	fs.SetOutput(stderr)
	for {
		if err := fs.Parse(args); err != nil {
			if err == flag.ErrHelp {
				return nil, 0
			}
			return nil, 2
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, -1
		}
		pos, args = append(pos, args[0]), args[1:]
	}
}

func usageErr(stderr io.Writer, msg string) int {
	fmt.Fprintln(stderr, msg+"\n"+usage)
	return 2
}

// scrubber hides secret values, longest first so "abcdef" is not left as "***def". The run path uses the
// runtime scrubber instead; this one serves commands that have no runtime.
func scrubber(secrets []string) func(string) string {
	ss := append([]string(nil), secrets...)
	sort.Slice(ss, func(i, j int) bool { return len(ss[i]) > len(ss[j]) })
	return func(s string) string {
		for _, v := range ss {
			if v != "" {
				s = strings.ReplaceAll(s, v, "***")
			}
		}
		return s
	}
}

// asErr turns an error from a helper into an error record.
func asErr(err error) *errs.Error {
	if e, ok := err.(*errs.Error); ok {
		return e
	}
	return errs.New("internal_error", err.Error(), "check the file is readable")
}

func humanErr(e *errs.Error) string {
	sev := "error"
	if e.Warning {
		sev = "warning"
	}
	line := sev + " " + e.Code + ": " + e.Message
	if e.Where != "" {
		line = e.Where + " " + line
	}
	if e.Fix != "" {
		line += " (fix: " + e.Fix + ")"
	}
	return line
}

// printErrs writes errors through scrub (nil means no secrets): a JSON array when asJSON, else one line each.
func printErrs(w io.Writer, list []*errs.Error, scrub func(string) string, asJSON bool) {
	if scrub == nil {
		scrub = func(s string) string { return s }
	}
	if asJSON {
		b, _ := json.Marshal(append([]*errs.Error{}, list...))
		fmt.Fprintln(w, scrub(string(b)))
		return
	}
	for _, e := range list {
		fmt.Fprintln(w, scrub(humanErr(e)))
	}
}

// loadCheckedV1 is loadChecked for the commands still on v1: serve, types and deploy.
func loadCheckedV1(file string, withCheck, asJSON bool, stderr io.Writer) (*v1program.Program, bool) {
	p, lerrs := v1program.Load(file)
	if len(lerrs) == 0 && withCheck {
		lerrs = v1check.Check(p)
	}
	if len(lerrs) > 0 {
		printErrs(stderr, lerrs, nil, asJSON)
	}
	return p, !hasErrors(lerrs)
}

// loadChecked loads and checks a program. It prints warnings to stderr and returns ok=false (after printing)
// when there are errors.
func loadChecked(file string, withCheck, asJSON bool, stderr io.Writer) (*program.Program, bool) {
	p, lerrs := program.Load(file)
	if len(lerrs) > 0 {
		printErrs(stderr, lerrs, nil, asJSON)
		return p, false
	}
	if !withCheck {
		return p, true
	}
	list := check.Check(p)
	if hasErrors(list) {
		printErrs(stderr, list, nil, asJSON)
		return p, false
	}
	if len(list) > 0 {
		printErrs(stderr, list, nil, asJSON)
	}
	return p, true
}

func hasErrors(list []*errs.Error) bool {
	for _, e := range list {
		if !e.Warning {
			return true
		}
	}
	return false
}
