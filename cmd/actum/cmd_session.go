package main

// The commands that a session of Claude Code or Antigravity runs. None of them answers for the user.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/toxice/actum/internal/bridge"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/peers"
)

const (
	reachWait  = 4 * time.Second // to reach the hub; a sandbox may drop what we send and never say so
	sandboxFix = "run this command outside the sandbox, and check that actum hub runs"
	maxRead    = 24000 // bytes of the frame that one actum read writes
	askForHub  = "ask your user to start it in a terminal of their own: actum hub"
)

// reach gives the running hub and what it holds, or fails within reachWait.
func reach() (*hub.Client, hub.State, *errs.Error) {
	type answer struct {
		c *hub.Client
		s hub.State
		e *errs.Error
	}
	got := make(chan answer, 1)
	go func() {
		var a answer
		if dir, err := peers.Dir(); err != nil {
			a.e = errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR")
		} else if a.c, a.e = hub.Dial(dir); a.e == nil {
			a.s, a.e = a.c.State()
		}
		got <- a
	}()
	var a answer
	select {
	case a = <-got:
	case <-time.After(reachWait):
		a.e = errs.New("hub_not_running", "the hub does not answer", "start it again: actum hub")
	}
	if a.e != nil && os.Getenv("ANTIGRAVITY_CONVERSATION_ID") != "" {
		a.e.Fix = sandboxFix
	}
	return a.c, a.s, a.e
}

// sessionArgs parses a command that has want arguments and finds its session. code is -1 to go on.
func sessionArgs(name, use string, want int, args []string, stderr io.Writer) (pos []string, id, agent string, code int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	if pos, code = parseArgs(fs, args, stderr); code >= 0 {
		return nil, "", "", code
	}
	if len(pos) != want {
		return nil, "", "", usageErr(stderr, "use: "+use)
	}
	id, agent, e := bridge.Me(os.Getenv)
	if e != nil {
		return nil, "", "", sessionFailed(e, stderr)
	}
	return pos, id, agent, -1
}

func sessionFailed(e *errs.Error, stderr io.Writer) int {
	if e.Code == "hub_not_running" { // a hub that an agent starts shows no sign-in link
		e.Fix = askForHub
		if os.Getenv("ANTIGRAVITY_CONVERSATION_ID") != "" {
			e.Fix = sandboxFix + "; if that does not help, " + askForHub
		}
	}
	printErrs(stderr, []*errs.Error{e}, nil, false)
	return 1
}

func own(s hub.State, id string) (hub.Session, bool) {
	i := slices.IndexFunc(s.Sessions, func(x hub.Session) bool { return x.ID == id })
	if i < 0 {
		return hub.Session{}, false
	}
	return s.Sessions[i], true
}

func cmdShare(args []string, stdout, stderr io.Writer) int {
	pos, id, agent, code := sessionArgs("share", "actum share <name>", 1, args, stderr)
	if code >= 0 {
		return code
	}
	folder, err := os.Getwd()
	if err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	s := hub.Session{ID: id, Agent: agent, Name: pos[0], Folder: folder}
	if agent == "Antigravity" {
		p := hub.Push{Address: os.Getenv("ANTIGRAVITY_LS_ADDRESS"), Token: os.Getenv("ANTIGRAVITY_CSRF_TOKEN"), Conversation: os.Getenv("ANTIGRAVITY_CONVERSATION_ID")}
		if p.Address == "" || p.Token == "" {
			return sessionFailed(errs.New("validation_error", "Antigravity did not give this command what the hub needs to write to the session", sandboxFix), stderr)
		}
		s.Push, s.Blind = &p, true
	}
	c, _, e := reach()
	if e == nil {
		e = c.Share(s)
	}
	if e != nil {
		return sessionFailed(e, stderr)
	}
	fmt.Fprintf(stdout, "Shared as %q. Your user sees it in ActumHub. Nobody can write to it until your user allows the conversation.\n", s.Name)
	if agent == "Claude Code" {
		fmt.Fprintln(stdout, "Messages wake this session by themselves once the ActumHub plugin is installed: actum setup")
	}
	return 0
}

func cmdUnshare(args []string, stdout, stderr io.Writer) int {
	_, id, _, code := sessionArgs("unshare", "actum unshare", 0, args, stderr)
	if code >= 0 {
		return code
	}
	c, _, e := reach()
	if e == nil {
		e = c.Unshare(id)
	}
	if e != nil {
		return sessionFailed(e, stderr)
	}
	fmt.Fprintln(stdout, "This session is not shared any more.")
	return 0
}

func cmdPeople(args []string, stdout, stderr io.Writer) int {
	_, id, _, code := sessionArgs("people", "actum people", 0, args, stderr)
	if code >= 0 {
		return code
	}
	_, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	none := true
	for _, s := range state.Sessions {
		if s.ID != id {
			fmt.Fprintf(stdout, "%s  %s  %s\n", s.Name, s.Agent, s.Status)
			none = false
		}
	}
	for _, p := range state.Remote {
		for _, s := range p.Sessions {
			fmt.Fprintf(stdout, "%s/%s  %s  %s\n", p.Name, s.Name, s.Agent, s.Status)
			none = false
		}
	}
	if none {
		fmt.Fprintln(stdout, "No other session is shared yet.")
	}
	return 0
}

// cmdSend takes no flags, so that a text may hold anything.
func cmdSend(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageErr(stderr, "use: actum send <name> [text]")
	}
	id, _, e := bridge.Me(os.Getenv)
	if e != nil {
		return sessionFailed(e, stderr)
	}
	to, text := args[0], strings.Join(args[1:], " ")
	if len(args) == 1 || len(args) == 2 && args[1] == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, 16<<10+1)) // one byte more, so that the hub says it is too long
		if err != nil {
			return sessionFailed(errs.New("read_failed", "standard input cannot be read: "+err.Error(), "give the text as an argument"), stderr)
		}
		text = string(data)
	}
	c, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	me, _ := own(state, id)
	if e := noSecret(text, me.Folder); e != nil {
		return sessionFailed(e, stderr)
	}
	got, e := c.SendMessage(id, to, text)
	if e != nil {
		return sessionFailed(e, stderr)
	}
	switch got.State {
	case "held":
		fmt.Fprintln(stdout, "Sent. It waits until your user allows this conversation in ActumHub.")
	case "away":
		fmt.Fprintf(stdout, "Sent. %s is away and has not read it yet.\n", to)
	default:
		fmt.Fprintf(stdout, "Sent to %s.\n", to)
	}
	return 0
}

// cmdSessionHook is what the plugins run. It never exits 2 by mistake: Claude Code reads that as "block".
func cmdSessionHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		return 0
	}
	return bridge.Hook(context.Background(), args[0], args[1], stdin, stdout, stderr, func() (*hub.Client, *errs.Error) {
		dir, err := peers.Dir()
		if err != nil {
			return nil, asErr(err)
		}
		return hub.Dial(dir)
	})
}

// noSecret refuses a text that holds a value from the .env of the current folder or of the shared one.
func noSecret(text, shared string) *errs.Error {
	clean := hub.CleanText(text) // the hub removes what cannot be seen, and would deliver a value whole
	cwd, err := os.Getwd()
	if err != nil {
		return asErr(err)
	}
	for _, dir := range []string{cwd, shared} {
		if dir == "" {
			continue
		}
		values, err := host.LoadDotEnv(filepath.Join(dir, ".env"))
		if err != nil {
			return asErr(err)
		}
		for _, key := range slices.Sorted(maps.Keys(values)) {
			if v := values[key]; utf8.RuneCountInString(v) >= 8 && (strings.Contains(text, v) || strings.Contains(clean, v)) {
				return errs.New("secret_in_message", "the message holds the value of "+key+" from .env, so it was not sent", "send the message without the value")
			}
		}
	}
	return nil
}

func cmdRead(args []string, stdout, stderr io.Writer) int {
	_, id, agent, code := sessionArgs("read", "actum read", 0, args, stderr)
	if code >= 0 {
		return code
	}
	if agent == "Antigravity" { // the hub writes to it; taking here too would hand a message out twice
		fmt.Fprintln(stdout, "Messages arrive here by themselves.")
		return 0
	}
	c, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	me, shared := own(state, id)
	if !shared {
		return sessionFailed(errs.New("not_shared", "this session is not shared", "share it first: actum share <name>"), stderr)
	}
	list, e := c.Take(id)
	if e != nil {
		return sessionFailed(e, stderr)
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "Nothing new.")
		return 0
	}
	agents := map[string]string{}
	for _, s := range state.Sessions {
		agents[s.Name] = s.Agent
	}
	for _, p := range state.Remote {
		for _, s := range p.Sessions {
			agents[p.Name+"/"+s.Name] = s.Agent
		}
	}
	// Claude Code cuts a command's output at about 30,000 characters, and what is cut must not count as read
	n := 1
	for n < len(list) && len(hub.Frame(me.Name, list[:n+1], agents, "")) < maxRead {
		n++
	}
	more := ""
	if rest := len(list) - n; rest == 1 {
		more = "\n1 more message waits. Run actum read again."
	} else if rest > 1 {
		more = fmt.Sprintf("\n%d more messages wait. Run actum read again.", rest)
	}
	list = list[:n]
	// acked only once written: a message that was not printed stays
	if _, err := fmt.Fprintln(stdout, hub.Frame(me.Name, list, agents, "")+more); err != nil {
		return sessionFailed(errs.New("internal_error", "the messages cannot be written out: "+err.Error(), "run actum read again"), stderr)
	}
	var ids []string
	for _, m := range list {
		ids = append(ids, m.ID)
	}
	if e := c.Ack(id, ids); e != nil {
		return sessionFailed(e, stderr)
	}
	return 0
}
