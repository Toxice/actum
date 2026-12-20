package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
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
	file, rest := pos[0], pos[1:]
	action := ""
	if len(rest) > 0 && !strings.Contains(rest[0], "=") {
		action, rest = rest[0], rest[1:]
	}
	if action == "" && (*argsJSON != "" || len(rest) > 0) {
		return usageErr(stderr, "arguments need an action name: actum run file.act action --args '{...}'")
	}
	callArgs, err := buildArgs(*argsJSON, rest)
	if err != nil {
		return usageErr(stderr, err.Error())
	}

	p, ok := loadChecked(file, true, *asJSON, stderr)
	if !ok {
		return 1
	}
	dotenv, derr := host.LoadDotEnv(filepath.Join(p.Dir, ".env"))
	if derr != nil {
		fmt.Fprintln(stderr, derr)
		return 1
	}
	dataDir := os.Getenv("ACTUM_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(p.Dir, ".actum")
	}
	rt := interp.New(p, host.NewReal(dataDir, dotenv))
	defer rt.Close() // also closes the host, so stdio MCP children end with the command
	var secrets []string
	for _, v := range rt.Secrets {
		secrets = append(secrets, v)
	}
	sort.Strings(secrets)

	var res any
	var rerr *errs.Error
	if action == "" {
		res, rerr = rt.RunScript(context.Background(), p.Entry)
	} else {
		res, rerr = rt.CallAction(context.Background(), action, callArgs)
	}
	if rerr != nil {
		printErrs(stderr, []*errs.Error{rerr}, secrets, *asJSON)
		return 1
	}
	if res != nil {
		b, merr := value.Marshal(res)
		if merr != nil {
			printErrs(stderr, []*errs.Error{errs.New("internal_error", "cannot print the result: "+merr.Error(), "return plain values (str, int, list, record)")}, secrets, *asJSON)
			return 1
		}
		fmt.Fprintln(stdout, scrubText(string(b), secrets))
	}
	return 0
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
