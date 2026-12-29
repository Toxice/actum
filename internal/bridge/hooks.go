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

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
)

const (
	shortWait  = 150 * time.Millisecond // for a hook that the session waits for
	retryEvery = 5 * time.Second        // to look for a hub that went away
	listenFor  = 23 * time.Hour         // under the timeout of the hook in Claude Code, which is 24
)

// Hook runs one hook of a registered agent adapter and gives its exit code. It is silent about every failure, as
// it runs in sessions that are not shared too. Exit 2 wakes a pull-based session (e.g. Claude Code).
func Hook(ctx context.Context, agent, event string, in io.Reader, out, errOut io.Writer, dial func() (*hub.Client, *errs.Error)) (exit int) {
	a := AdapterByID(agent)
	if a == nil {
		return 0
	}
	raw, err := io.ReadAll(io.LimitReader(in, 16<<20))
	res := HookResult{}
	if err == nil {
		res = a.ParseHook(event, raw)
	}
	stdout := res.Stdout
	defer func() {
		if stdout != "" {
			fmt.Fprint(out, stdout)
		}
	}()
	if err != nil || res.IsSubagent || res.SessionID == "" || res.Status == "" {
		return 0
	}
	id := a.ID() + ":" + res.SessionID
	if res.WaitWake {
		return listen(ctx, id, res.Asks, errOut, dial)
	}
	if res.PollMidTask {
		if formatted := pollMidTask(ctx, a, event, id, res.Status, res.Asks, out, dial); formatted {
			stdout = "" // already printed to out before Ack
		}
		return 0
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if c, e := dial(); e == nil {
			_ = c.Mark(id, res.Status, res.Asks)
		}
	}()
	select {
	case <-done:
	case <-time.After(shortWait): // a request that was sent is still carried out
	}
	return 0
}

// pollMidTask marks status, claims waiting messages under a strict shortWait budget, prints the framed
// harness-formatted injection to out first, and then Acks so a crash repeats rather than loses messages.
func pollMidTask(ctx context.Context, a Adapter, event, id, status string, asks bool, out io.Writer, dial func() (*hub.Client, *errs.Error)) bool {
	pollCtx, cancel := context.WithTimeout(ctx, shortWait)
	defer cancel()
	type outcome struct {
		client *hub.Client
		claim  hub.ClaimResult
	}
	ch := make(chan outcome, 1)
	go func() {
		c, e := dial()
		if e != nil {
			ch <- outcome{}
			return
		}
		// Mark before Claim so a loose permission mode (e.g. bypassPermissions) holds messages before claiming.
		_ = c.Mark(id, status, asks)
		claimed, e := c.Claim(pollCtx, id, a.MidTaskLimit(), true)
		if e != nil {
			ch <- outcome{}
			return
		}
		ch <- outcome{client: c, claim: claimed}
	}()
	var got outcome
	select {
	case got = <-ch:
	case <-pollCtx.Done():
		return false
	}
	if got.client == nil || len(got.claim.Messages) == 0 {
		return false
	}
	framed := hub.Frame(got.claim.Session, got.claim.Messages, got.claim.Agents, "")
	formatted := a.FormatMidTask(event, framed)
	if formatted == "" {
		return false
	}
	if _, err := fmt.Fprint(out, formatted); err != nil {
		return false
	}
	ids := make([]string, len(got.claim.Messages))
	for i, m := range got.claim.Messages {
		ids[i] = m.ID
	}
	acked := make(chan struct{})
	go func() {
		defer close(acked)
		_ = got.client.Ack(id, ids)
	}()
	select {
	case <-acked:
	case <-time.After(shortWait):
	}
	return true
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
				fmt.Fprintf(errOut, "You have %d %s in Ostio. Read %s with: ostio read\n", n, noun, them)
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
// absolute path of ostio that their hooks run.
func PluginFiles(program string) map[string][]byte {
	quoted, _ := json.Marshal(program)        // a string cannot fail
	path := string(quoted[1 : len(quoted)-1]) // not Trim: a path may end in a quote
	files := map[string][]byte{}
	_ = fs.WalkDir(plugins, "plugins", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := plugins.ReadFile(name) // embedded: it is there
			files[strings.TrimPrefix(name, "plugins/")] = []byte(strings.ReplaceAll(string(data), "{{OSTIO}}", path))
		}
		return err
	})
	return files
}
