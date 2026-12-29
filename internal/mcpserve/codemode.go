package mcpserve

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/guide"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/parser"
	"github.com/toxice/ostio-cli/internal/value"
)

const maxResult = 1 << 20

var scriptTimeout = 30 * time.Second // a var so a test can shorten it

const codeModeIntro = `Run one Ostio chain that calls this server's actions. The code is exactly a do body: head.step().step(), with no blocks around it. Actions are steps, next to the lowercase steps (map, filter, then, as ...); map calls several at once. There are no effect steps and no secrets: the outside world is reached only through the actions. The value of the chain is the result. Actions:`

func addRunScript(srv *mcp.Server, rt *interp.Runtime) {
	var sigs []string
	for _, a := range rt.Prog.Tools() {
		sigs = append(sigs, rt.Prog.Signature(a))
	}
	srv.AddTool(&mcp.Tool{
		Name:        "run_script",
		Description: codeModeIntro + "\n\n" + strings.Join(sigs, "\n") + "\n\n" + guide.Short(),
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"code": map[string]any{"type": "string", "description": "One Ostio chain"}},
			"required":   []string{"code"},
		},
		Annotations: &mcp.ToolAnnotations{},
	}, handler(rt, func(ctx context.Context, args *value.Object) (any, *errs.Error) {
		src, _ := args.Get("code")
		s, ok := src.(string)
		if !ok {
			return nil, errs.New("validation_error", "run_script needs code: str", "pass the script text as code")
		}
		return runScript(ctx, rt, s)
	}, true))
}

// runScript parses and runs a model-written chain under the Code Mode limits.
func runScript(ctx context.Context, rt *interp.Runtime, src string) (any, *errs.Error) {
	if len(src) > maxResult {
		return nil, errs.New("too_large", "the script is larger than 1 MB", "send a shorter script: loop over data instead of writing it out")
	}
	c, err := parser.ParseChain("run_script", []byte(src))
	if err != nil {
		if e := wholeBlock(src); e != nil {
			return nil, e
		}
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	v, rerr := rt.RunCodeMode(cctx, c)
	if rerr != nil {
		return nil, rerr
	}
	if b, merr := value.Marshal(v); merr == value.ErrTooLarge || (merr == nil && len(b) > maxResult) {
		return nil, errs.New("too_large", "the script result is larger than 1 MB", "return less data: filter or summarize inside the script")
	}
	return v, nil
}

var blockWords = []string{"use", "server", "secret", "setting", "type", "api", "mcp", "llm", "action", "script", "hook", "schedule", "webhook", "test"}

// wholeBlock says why a script that starts like a file was refused; a parse error would not help there.
func wholeBlock(src string) *errs.Error {
	for {
		src = strings.TrimSpace(src)
		if !strings.HasPrefix(src, "//") {
			break
		}
		_, src, _ = strings.Cut(src, "\n")
	}
	word := src
	if i := strings.IndexFunc(src, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) }); i >= 0 {
		word = src[:i]
	}
	switch {
	case word == "allow":
		return errs.New("permission_denied", "a Code Mode script may not use allow", "scripts in Code Mode can only call this server's actions")
	case slices.Contains(blockWords, word):
		return errs.New("validation_error", "a Code Mode script holds statements only, as one chain, not a "+word+" block", "write the chain of a do body and call this server's actions")
	}
	return nil
}
