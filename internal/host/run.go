package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

// capBuf keeps at most MaxBody bytes. Past that it stops the process and remembers that it overflowed.
type capBuf struct {
	buf    bytes.Buffer
	over   bool
	cancel context.CancelFunc
}

func (c *capBuf) Write(p []byte) (int, error) {
	if room := MaxBody - c.buf.Len(); len(p) <= room {
		c.buf.Write(p)
	} else {
		if room > 0 {
			c.buf.Write(p[:room])
		}
		if !c.over {
			c.over = true
			c.cancel()
		}
	}
	return len(p), nil // keep draining so the process is never blocked on a full pipe
}

// ChildEnv is the environment a child process gets: this process's, without the variables named in hide. A
// secret reaches a child only when the program hands it over (design 5.6). Windows ignores case in names.
func ChildEnv(hide []string) []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(hide, func(h string) bool {
			return name == h || runtime.GOOS == "windows" && strings.EqualFold(name, h)
		}) {
			out = append(out, kv)
		}
	}
	return out
}

// Run starts the program directly (no shell). A non-zero exit is not an error here: it is in RunResult.
func (r *Real) Run(ctx context.Context, q RunRequest) (*RunResult, error) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, q.Cmd, q.Args...)
	cmd.Dir = q.Cwd
	cmd.Env = ChildEnv(q.Hide)
	for k, v := range q.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if q.Stdin != nil {
		cmd.Stdin = bytes.NewReader(q.Stdin)
	}
	out, errb := &capBuf{cancel: cancel}, &capBuf{cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, errb
	cmd.WaitDelay = 2 * time.Second // a grandchild holding the pipes open must not hang Wait
	if err := prepare(cmd, q.Cmd); err != nil {
		return nil, err
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if out.over || errb.over {
		return nil, tooLarge("the output of " + q.Cmd)
	}
	res := &RunResult{Out: out.buf.Bytes(), Err: errb.buf.Bytes()}
	// ErrWaitDelay: the program ended well, and only a child of its own still held the output
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return res, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		res.Code = ee.ExitCode()
		return res, nil
	}
	return nil, errs.New("run_failed", "cannot start "+q.Cmd+": "+err.Error(), "check that the program is installed and on PATH")
}
