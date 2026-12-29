package main

import (
	"fmt"
	"io"

	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hook"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

// cmdHook runs one hook on the event on stdin. Every way out but an answer goes through hook.FailCode, so a
// broken guard blocks and a broken stop hook does not. stdout holds only the reply.
func cmdHook(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		printCmdHelp(stdout, "hook")
		return 0
	}
	in, readErr := io.ReadAll(io.LimitReader(stdin, hook.MaxInput+1))
	if hook.Active(in) {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(stderr, "ostio hook: internal panic:", r)
			code = hook.FailCode(in)
		}
	}()
	fail := func(list ...*errs.Error) int {
		printErrs(stderr, list, nil, false)
		return hook.FailCode(in)
	}
	if readErr != nil {
		return fail(errs.New("internal_error", "cannot read the event: "+readErr.Error(), "run ostio hook from the harness"))
	}
	if len(args) != 2 {
		return fail(errs.New("validation_error", "hook needs a file and the name of a hook", "ostio hook file.act name"))
	}
	p, lerrs := program.Load(args[0])
	if len(lerrs) > 0 {
		return fail(lerrs...)
	}
	failCode := hook.FailCodeFor(p.Actions[args[1]], in)
	list := check.Check(p)
	if len(list) > 0 {
		printErrs(stderr, list, nil, false)
		if hasErrors(list) {
			return failCode
		}
	}
	h, _, ok := realHost(p.Dir, false, stderr)
	if !ok {
		return failCode
	}
	rt := interp.New(p, h)
	rt.Log = stderr
	out, code, line := hook.Run(rt, args[1], in)
	if line != "" {
		fmt.Fprintln(stderr, line)
	} else {
		defer rt.Close() // not after a failure: a stuck call could keep Close waiting past the harness's limit
	}
	if len(out) > 0 {
		fmt.Fprintln(stdout, string(out))
	}
	return code
}
