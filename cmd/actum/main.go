package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/toxice/actum/internal/check"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/program"
)

const version = "0.5.1"

const usage = `Actum ` + version + ` - local hub for coding agents and sandboxed .act tools

Hub & Sessions:
  actum hub [file.act | folder ...] [--port N]
  actum setup [--remove] [--yes] [--agent <id>]    plugins and skills for coding agents
  actum open [--url https://...]                   expose this hub until Ctrl+C
  actum connect <link> --as <name>                 pair with a peer's hub
  actum storage <list | add | remove>              configure GitHub / S3 Shared Space for files

Projects & Relay (Actumfile):
  actum up [-f Actumfile] [--port N]               mount project, tools, and blind relay until Ctrl+C
  actum approve [-f Actumfile]                     review and approve Actumfile / .act changes
  actum pair --role <role> [--as <name>]           generate one-time pairing code (inviter)
  actum pair <code> --as <name> --role <role>      pair with teammate via mutual check code (joiner)
  actum unpair <name>                              revoke a teammate from the active project
  actum status                                     show active project, relay, peers, and sessions
  actum relay [--listen :8443] [--public-url URL]  run a stateless blind E2E relay server

Inside an Agent Session:
  actum share [--tmux [--target <pane>]] <name>    share the current session
  actum unshare                                    stop sharing the current session
  actum people                                     list shared sessions and peers as JSON
  actum talks                                      list this session's conversations as JSON
  actum send [--file <path>]... <name> [text]      send a message or files (reads stdin if omitted)
  actum read                                       print unread messages

Actum Language (.act files):
  actum check <file.act> [--json]                  validate syntax, types, permissions, secrets
  actum test <file.act> [--json]                   run inline mock tests
  actum run <file.act> <name> [--args '{json}'] [key=value ...] [--json]
  actum serve <file.act> [--json] [--http ADDR]    serve as an MCP server
  actum deploy <file.act> [--json]                 generate Railway deploy files
  actum types <file.act> [--mcp name] [--json]     inspect tool, A2A, or gRPC schemas
  actum types --a2a <url> [--json] | [file.act] --grpc <grpcs://host:port> [--auth SECRET] [--refresh]
  actum hook <file.act> <name>                     run a hook on a harness event from stdin
  actum hooks print <file.act> [--target claude-code|gemini-cli|codex|cursor|antigravity]
  actum guide [--full | --agents]                  print the Actum language reference

General:
  actum version                                    print version (--version, -v)
  actum help [command]                             show help (--help, -h)`

func printUsage(w io.Writer) { fmt.Fprintln(w, usage) }

// isTerminal is also true for the null device, which answers no question: setup then changes nothing.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func main() { os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr)) }

// realMain returns the exit code: 0 ok, 1 check/run/test errors, 2 usage. Commands never call os.Exit,
// so their deferred Close calls (stdio MCP child processes!) always run.
func realMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	rest := args[1:]
	switch args[0] {
	case "help", "-h", "--help":
		if args[0] == "help" && len(rest) == 1 && rest[0] != "help" && rest[0] != "version" && rest[0] != "session-hook" && !strings.HasPrefix(rest[0], "-") {
			return realMain([]string{rest[0], "--help"}, stdout, stderr)
		}
		printUsage(stdout)
		return 0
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
	case "hook":
		return cmdHook(rest, os.Stdin, stdout, stderr)
	case "hooks":
		return cmdHooks(rest, stdout, stderr)
	case "hub":
		return cmdHub(rest, stdout, stderr)
	case "connect":
		return cmdConnect(rest, stdout, stderr)
	case "open":
		return cmdOpen(rest, stdout, stderr)
	case "up":
		return cmdUp(rest, os.Stdin, stdout, stderr)
	case "approve":
		return cmdApprove(rest, os.Stdin, stdout, stderr)
	case "pair":
		return cmdPair(rest, os.Stdin, stdout, stderr)
	case "unpair":
		return cmdUnpair(rest, stdout, stderr)
	case "status":
		return cmdStatus(rest, stdout, stderr)
	case "relay":
		return cmdRelay(rest, stdout, stderr)
	case "storage":
		return cmdStorage(rest, stdout, stderr)
	case "session-hook": // run by the plugins, so it is not in the usage
		return cmdSessionHook(rest, os.Stdin, stdout, stderr)
	case "setup":
		self, err := os.Executable()
		if err != nil {
			return sessionFailed(asErr(err), stderr)
		}
		return cmdSetup(rest, self, os.Stdin, isTerminal(os.Stdin), stdout, stderr)
	case "share":
		return cmdShare(rest, stdout, stderr)
	case "unshare":
		return cmdUnshare(rest, stdout, stderr)
	case "people":
		return cmdPeople(rest, stdout, stderr)
	case "talks":
		return cmdTalks(rest, stdout, stderr)
	case "send":
		return cmdSend(rest, os.Stdin, stdout, stderr)
	case "read":
		return cmdRead(rest, stdout, stderr)
	case "guide":
		return cmdGuide(rest, stdout, stderr)
	case "version", "-v", "--version":
		fmt.Fprintln(stdout, "actum "+version)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
	printUsage(stderr)
	return 2
}

// parseArgs parses flags that may come before or after the positional arguments.
// --help / -h writes structured help to stdout and returns code 0.
func parseArgs(fs *flag.FlagSet, args []string, stdout, stderr io.Writer) (pos []string, code int) {
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	for {
		if err := fs.Parse(args); err != nil {
			if err == flag.ErrHelp {
				printCmdHelp(stdout, fs.Name())
				return nil, 0
			}
			if _, ok := cmdHelps[fs.Name()]; ok {
				fmt.Fprintf(stderr, "Run 'actum %s --help' for details.\n", fs.Name())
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
	hint := "Run 'actum --help' for details."
	if rest, ok := strings.CutPrefix(msg, "usage: actum "); ok {
		if cmd, _, _ := strings.Cut(rest, " "); cmd != "" {
			if _, known := cmdHelps[cmd]; known {
				hint = "Run 'actum " + cmd + " --help' for details."
			}
		}
	}

	fmt.Fprintf(stderr, "%s\n%s\n", msg, hint)
	return 2
}

// scrubber hides secret values for the commands that have no runtime, as the runtime does.
func scrubber(secrets []string) func(string) string {
	return func(s string) string { return interp.Hide(s, secrets) }
}

// short cuts an already scrubbed message.
func short(s string) string {
	if len(s) <= 2048 {
		return s
	}
	return strings.ToValidUTF8(s[:2048], "") + "...[trimmed]"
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
