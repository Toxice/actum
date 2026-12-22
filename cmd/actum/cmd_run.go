package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/value"
)

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	argsJSON := fs.String("args", "", "action arguments as a JSON object")
	asJSON := fs.Bool("json", false, "print errors as JSON")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) == 0 {
		return usageErr(stderr, "run needs a file")
	}
	if len(pos) < 2 || strings.Contains(pos[1], "=") {
		return usageErr(stderr, "run needs a file and the name of an action or script: actum run file.act name key=value")
	}
	file, name := pos[0], pos[1]
	callArgs, err := buildArgs(*argsJSON, pos[2:])
	if err != nil {
		return usageErr(stderr, err.Error())
	}

	p, ok := loadChecked(file, true, *asJSON, stderr)
	if !ok {
		return 1
	}
	h, _, ok := realHost(p.Dir, *asJSON, stderr)
	if !ok {
		return 1
	}
	rt := interp.New(p, h)
	defer rt.Close() // also closes the host, so stdio MCP children end with the command
	scrub := rt.ScrubText
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, scrub, *asJSON)
		return 1
	}
	if a := p.Actions[name]; a != nil && a.Kind == "hook" {
		return fail(errs.New("validation_error", name+" is a hook, and run takes an action or a script", "check the hook with a test block and `actum test`"))
	}
	if e := rt.CheckSettings(); e != nil {
		return fail(e)
	}
	res, rerr := rt.Call(context.Background(), name, callArgs)
	if rerr != nil {
		return fail(rerr)
	}
	if res != nil {
		b, merr := value.Marshal(res)
		if merr != nil {
			return fail(value.AsErr(merr, errs.New("internal_error", "cannot print the result: "+merr.Error(), "return plain values (str, int, list, record)")))
		}
		fmt.Fprintln(stdout, scrub(string(b)))
	}
	return 0
}

// realHost is the host of a program in dir: its .env, and its store in ACTUM_DATA_DIR or .actum.
func realHost(dir string, asJSON bool, stderr io.Writer) (h host.Host, dataDir string, ok bool) {
	dotenv, err := host.LoadDotEnv(filepath.Join(dir, ".env"))
	if err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, asJSON)
		return nil, "", false
	}
	if dataDir = os.Getenv("ACTUM_DATA_DIR"); dataDir == "" {
		dataDir = filepath.Join(dir, ".actum")
	}
	return host.NewReal(dataDir, dotenv), dataDir, true
}

// buildArgs merges the --args JSON object with key=value pairs; a value that is valid JSON is parsed, else it is a string.
func buildArgs(argsJSON string, pairs []string) (*value.Object, error) {
	obj := value.NewObject()
	if argsJSON != "" {
		v, err := parseJSON(argsJSON)
		o, isObj := v.(*value.Object)
		if err != nil || !isObj {
			return nil, fmt.Errorf("--args must be a JSON object, for example --args '{\"title\":\"x\"}'")
		}
		obj = o
	}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("argument %q is not key=value", kv)
		}
		if pv, err := parseJSON(v); err == nil {
			obj.Set(k, pv)
		} else {
			obj.Set(k, v)
		}
	}
	return obj, nil
}

func parseJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	v, err := value.DecodeJSON(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("extra text after the first value")
	}
	return v, nil
}
