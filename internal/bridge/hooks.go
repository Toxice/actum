package bridge

// The hooks of the two agents, and the plugins that call them.

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
)

const (
	shortWait  = 150 * time.Millisecond // for a hook that the session waits for
	retryEvery = 5 * time.Second        // to look for a hub that went away
	listenFor  = 23 * time.Hour         // under the timeout of the hook in Claude Code, which is 24
)

// Hook runs one hook of agent (claude or antigravity) and gives its exit code. It is silent about every failure, as
// it runs in sessions that are not shared too. Exit 2 wakes a Claude Code session.
func Hook(ctx context.Context, agent, event string, in io.Reader, out, errOut io.Writer, dial func() (*hub.Client, *errs.Error)) (exit int) {
	var f struct {
		Session      string `json:"session_id"`
		Mode         string `json:"permission_mode"`
		Conversation string `json:"conversationId"`
	}
	err := json.NewDecoder(io.LimitReader(in, 16<<20)).Decode(&f)
	id, asks := f.Session, false
	switch agent {
	case "claude": // only these two ask before they act; a mode that is new or not said may not
		asks = f.Mode != "default" && f.Mode != "plan"
	case "antigravity":
		defer fmt.Fprintln(out, "{}")
		id = f.Conversation
	default:
		return 0
	}
	status := ""
	switch agent + " " + event {
	case "claude UserPromptSubmit", "antigravity PreInvocation":
		status = "working"
	case "claude Stop", "claude Interrupt", "antigravity Stop": // Stop does not run when the user presses Esc
		status = "idle"
	case "claude StopFailure": // an API error ends a turn without a Stop; its input says no permission mode
		status = "failed"
	case "claude SessionEnd":
		status = "away"
	}
	if err != nil || id == "" || status == "" {
		return 0
	}
	id = agent + ":" + id
	if agent == "claude" && event == "Stop" {
		return listen(ctx, id, asks, errOut, dial)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if c, e := dial(); e == nil {
			_ = c.Mark(id, status, asks)
		}
	}()
	select {
	case <-done:
	case <-time.After(shortWait): // a request that was sent is still carried out
	}
	return 0
}

// listen is Claude Code's Stop hook. It runs in the background, so it may wait.
func listen(ctx context.Context, id string, asks bool, errOut io.Writer, dial func() (*hub.Client, *errs.Error)) int {
	ctx, cancel := context.WithTimeout(ctx, listenFor)
	defer cancel()
	c, e := dial()
	if e != nil {
		return 0
	}
	// once, never after a reconnect: a later turn may have said otherwise by then
	e = c.Mark(id, "idle", asks)
	for {
		if e == nil {
			var n int
			var again bool
			if n, again, e = c.WaitMessage(ctx, id); e == nil {
				if again || n == 0 {
					return 0
				}
				noun, them := "message", "it"
				if n > 1 {
					noun, them = "messages", "them"
				}
				fmt.Fprintf(errOut, "You have %d %s in ActumHub. Read %s with: actum read\n", n, noun, them)
				return 2
			}
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(retryEvery):
		}
		c, e = dial()
	}
}

//go:embed all:plugins
var plugins embed.FS

// PluginFiles is the files of both plugins by their path, which starts with claude/ or antigravity/. program is the
// absolute path of actum that their hooks run.
func PluginFiles(program string) map[string][]byte {
	quoted, _ := json.Marshal(program)        // a string cannot fail
	path := string(quoted[1 : len(quoted)-1]) // not Trim: a path may end in a quote
	files := map[string][]byte{}
	_ = fs.WalkDir(plugins, "plugins", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := plugins.ReadFile(name) // embedded: it is there
			files[strings.TrimPrefix(name, "plugins/")] = []byte(strings.ReplaceAll(string(data), "{{ACTUM}}", path))
		}
		return err
	})
	return files
}
