package mcpserve

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/guide"
	"github.com/toxice/actum/internal/v1/interp"
	"github.com/toxice/actum/internal/v1/parser"
	"github.com/toxice/actum/internal/value"
)

const maxResult = 1 << 20

var scriptTimeout = 30 * time.Second // a var so a test can shorten it

const codeModeIntro = `Run an Actum script that calls this server's actions. The script has no direct I/O: it reaches the outside world only through the actions below. Use par(list, fn) to call several at once, and return the final value. Actions:`

func addRunScript(srv *mcp.Server, rt *interp.Runtime) {
	var sigs []string
	for _, n := range sortedActions(rt) {
		sigs = append(sigs, rt.Prog.Signature(rt.Prog.Actions[n]))
	}
	srv.AddTool(&mcp.Tool{
		Name:        "run_script",
		Description: codeModeIntro + "\n\n" + strings.Join(sigs, "\n") + "\n\n" + guide.Short(),
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"source": map[string]any{"type": "string", "description": "Actum script source"}},
			"required":   []string{"source"},
		},
		Annotations: &mcp.ToolAnnotations{},
	}, handler(rt, func(ctx context.Context, args *value.Object) (any, *errs.Error) {
		src, _ := args.Get("source")
		s, ok := src.(string)
		if !ok {
			return nil, errs.New("validation_error", "run_script needs source: str", "pass the script text as source")
		}
		return runScript(ctx, rt, s)
	}, true))
}

// runScript parses and runs a model-written script with no permissions of its own, under the Code Mode limits.
func runScript(ctx context.Context, rt *interp.Runtime, src string) (any, *errs.Error) {
	if len(src) > maxResult {
		return nil, errs.New("too_large", "the script is larger than 1 MB", "send a shorter script: loop over data instead of writing it out")
	}
	f, err := parser.Parse("run_script", []byte(src))
	if err != nil {
		return nil, err
	}
	if f.Server != nil || len(f.Uses)+len(f.Types)+len(f.Secrets)+len(f.MCPs)+len(f.Consts)+len(f.Fns)+len(f.Actions)+len(f.Schedules)+len(f.Webhooks)+len(f.Tests) > 0 {
		return nil, errs.New("validation_error", "a Code Mode script may hold statements only, not declarations", "write statements only (let, if, for, return) and call this server's actions; declarations such as fn, type, use and action are not allowed")
	}
	if len(f.Allows) > 0 {
		return nil, errs.New("permission_denied", "a Code Mode script may not use allow", "scripts in Code Mode can only call this server's actions")
	}
	cctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	v, rerr := rt.RunCodeModeScript(cctx, f)
	if rerr != nil {
		return nil, rerr
	}
	if b, merr := value.Marshal(v); merr == value.ErrTooLarge || (merr == nil && len(b) > maxResult) {
		return nil, errs.New("too_large", "the script result is larger than 1 MB", "return less data: filter or summarize inside the script")
	}
	return v, nil
}

func sortedActions(rt *interp.Runtime) []string {
	names := make([]string, 0, len(rt.Prog.Actions))
	for n := range rt.Prog.Actions {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
