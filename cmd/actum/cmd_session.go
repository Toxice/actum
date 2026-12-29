package main

// The commands that a session of Claude Code or Antigravity runs. None of them answers for the user.

import (
	"context"
	"encoding/json"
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
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
)

const (
	reachWait  = 4 * time.Second // to reach the hub; a sandbox may drop what we send and never say so
	sandboxFix = "run this command outside the sandbox, and check that actum hub runs"
	maxRead    = 24000 // bytes of the frame that one actum read writes
	askForHub  = "ask your user to start it in a terminal of their own: actum hub"
)

// needsSandboxFix reports whether the active harness runs commands in a sandbox that can block localhost.
func needsSandboxFix() bool {
	a, _, e := bridge.Detect(os.Getenv)
	return e == nil && a != nil && a.SandboxFix()
}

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
	if a.e != nil && needsSandboxFix() {
		a.e.Fix = sandboxFix
	}
	return a.c, a.s, a.e
}

// sessionArgs parses a command that has want arguments and finds its session. code is -1 to go on.
func sessionArgs(name, use string, want int, args []string, stdout, stderr io.Writer) (pos []string, a bridge.Adapter, id string, code int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	if pos, code = parseArgs(fs, args, stdout, stderr); code >= 0 {
		return nil, nil, "", code
	}
	if len(pos) != want {
		return nil, nil, "", usageErr(stderr, "usage: "+use)
	}
	a, id, e := bridge.Detect(os.Getenv)
	if e != nil {
		return nil, nil, "", sessionFailed(e, stderr)
	}
	return pos, a, id, -1
}

func sessionFailed(e *errs.Error, stderr io.Writer) int {
	if e.Code == "hub_not_running" { // a hub that an agent starts shows no sign-in link
		e.Fix = askForHub
		if needsSandboxFix() {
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
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	useTmux := fs.Bool("tmux", false, "share a tmux pane as a universal terminal agent")
	tmuxTarget := fs.String("target", "", "with --tmux: tmux pane or target (defaults to $TMUX_PANE)")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 || (*tmuxTarget != "" && !*useTmux) {
		return usageErr(stderr, "usage: actum share [--tmux [--target <pane>]] <name>")
	}
	folder, err := os.Getwd()
	if err != nil {
		return sessionFailed(asErr(err), stderr)
	}
	var s hub.Session
	var shareNote string
	if *useTmux {
		target := *tmuxTarget
		if target == "" {
			target = os.Getenv("TMUX_PANE")
		}
		if target == "" {
			return sessionFailed(errs.New("validation_error",
				"no tmux target was given and TMUX_PANE is not set",
				"run inside tmux, or pass: actum share --tmux --target <pane> <name>"), stderr)
		}
		s = hub.Session{
			ID:     "tmux:" + target,
			Agent:  "tmux",
			Name:   pos[0],
			Folder: folder,
			Blind:  true,
			Push:   &hub.Push{Driver: "tmux", Target: target},
		}
		if a := bridge.AdapterByID("tmux"); a != nil {
			shareNote = a.ShareNote()
		}
	} else {
		a, id, e := bridge.Detect(os.Getenv)
		if e != nil {
			return sessionFailed(e, stderr)
		}
		s = hub.Session{ID: id, Agent: a.DisplayName(), Name: pos[0], Folder: folder, Blind: a.DefaultBlind()}
		if a.Delivery() == bridge.DeliveryPush {
			p, e := a.BuildPush(os.Getenv)
			if e != nil {
				return sessionFailed(e, stderr)
			}
			s.Push = p
		}
		shareNote = a.ShareNote()
	}
	c, _, e := reach()
	if e == nil {
		e = c.Share(s)
	}
	if e != nil {
		return sessionFailed(e, stderr)
	}
	printShareOutcome(stdout, s.Name, shareNote)
	if strings.HasPrefix(s.ID, "claude:") && claudeHookBypass(os.Getenv) {
		if l, print, styled := look.Of(stderr); styled {
			print(l.Waits.Bold(true).Render("warning:") + " Claude Code appears to be running in a hook-bypass mode (--bare or -p); Actum status and auto-wake hooks will not fire automatically.\n")
		} else {
			fmt.Fprintln(stderr, "warning: Claude Code appears to be running in a hook-bypass mode (--bare or -p); Actum status and auto-wake hooks will not fire automatically.")
		}
	}
	return 0
}

// claudeHookBypass detects environment flags indicating Claude Code skips interactive hooks (--bare / -p).
func claudeHookBypass(env func(string) string) bool {
	return env("CLAUDE_CODE_BARE") != "" || env("CLAUDE_CODE_DISABLE_HOOKS") != "" || env("CLAUDE_CODE_ENTRYPOINT") == "sdk-cli"
}

func cmdUnshare(args []string, stdout, stderr io.Writer) int {
	_, _, id, code := sessionArgs("unshare", "actum unshare", 0, args, stdout, stderr)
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
	printUnshareOutcome(stdout)
	return 0
}

type peopleRow struct {
	Name   string `json:"name"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
	Folder string `json:"folder,omitempty"`
	Remote bool   `json:"remote"`
}

type talkRow struct {
	ID            string `json:"id"`
	Peer          string `json:"peer"`
	State         string `json:"state"`
	AfterTurnOnly bool   `json:"after_turn_only"`
	HeldOut       int    `json:"held_out"`
	WaitingOut    int    `json:"waiting_out"`
	UnreadIn      int    `json:"unread_in"`
}

func printShareOutcome(w io.Writer, name, note string) {
	if l, print, styled := look.Of(w); styled {
		print(l.Good.Render("✓ ") + "Shared as " + l.Bold.Render(fmt.Sprintf("%q", name)) + ". " +
			l.Dim.Render("Your user sees it in Actum. Nobody can write to it until your user allows the conversation.") + "\n")
		if note != "" {
			print("  " + l.Dim.Render(note) + "\n")
		}
		return
	}
	fmt.Fprintf(w, "Shared as %q. Your user sees it in Actum. Nobody can write to it until your user allows the conversation.\n", name)
	if note != "" {
		fmt.Fprintln(w, note)
	}
}

func printUnshareOutcome(w io.Writer) {
	if l, print, styled := look.Of(w); styled {
		print(l.Good.Render("✓ ") + "Session unshared.\n")
		return
	}
	fmt.Fprintln(w, "Session unshared.")
}

func printPeople(w io.Writer, rows []peopleRow) {
	if rows == nil {
		rows = []peopleRow{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(rows)
}

func printSendOutcome(w io.Writer, to, state string) {
	l, print, styled := look.Of(w)
	if !styled {
		switch state {
		case "choose_transport":
			fmt.Fprintln(w, "Pending. Choose how to send this file (Actum native or GitHub repo) in Actum.")
		case "held":
			fmt.Fprintln(w, "Sent. Waiting for your user to allow this conversation in Actum.")
		case "away":
			fmt.Fprintf(w, "Sent. %s is away and has not read it yet.\n", to)
		default:
			fmt.Fprintf(w, "Sent to %s.\n", to)
		}
		return
	}
	switch state {
	case "choose_transport":
		print(l.Waits.Bold(true).Render("◆ ") + "Pending. " + l.Dim.Render("Choose how to send this file (Actum native or GitHub repo) in Actum.") + "\n")
	case "held":
		print(l.Waits.Bold(true).Render("◆ ") + "Sent. " + l.Dim.Render("Waiting for your user to allow this conversation in Actum.") + "\n")
	case "away":
		print(l.Dim.Render("○ ") + "Sent. " + l.Dim.Render(to+" is away and has not read it yet.") + "\n")
	default:
		print(l.Good.Render("✓ ") + "Sent to " + l.Bold.Render(to) + ".\n")
	}
}

func cmdPeople(args []string, stdout, stderr io.Writer) int {
	_, _, id, code := sessionArgs("people", "actum people", 0, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	_, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	rows := make([]peopleRow, 0, len(state.Sessions))
	for _, s := range state.Sessions {
		if s.ID != id {
			rows = append(rows, peopleRow{Name: s.Name, Agent: s.Agent, Status: s.Status, Folder: s.Folder, Remote: false})
		}
	}
	for _, p := range state.Remote {
		for _, s := range p.Sessions {
			rows = append(rows, peopleRow{Name: p.Name + "/" + s.Name, Agent: s.Agent, Status: s.Status, Remote: true})
		}
	}
	printPeople(stdout, rows)
	return 0
}

func cmdTalks(args []string, stdout, stderr io.Writer) int {
	_, _, id, code := sessionArgs("talks", "actum talks", 0, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	_, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	me, shared := own(state, id)
	if !shared {
		return sessionFailed(errs.New("not_shared", "this session is not shared", "share it first: actum share <name>"), stderr)
	}
	rows := make([]talkRow, 0)
	for _, k := range state.Talks {
		var peer string
		switch me.Name {
		case k.A:
			peer = k.B
		case k.B:
			peer = k.A
		default:
			continue
		}
		var heldOut, waitingOut, unreadIn int
		for _, m := range k.Messages {
			if m.From == me.Name {
				switch m.State {
				case "held":
					heldOut++
				case "waiting":
					waitingOut++
				}
			} else if m.State == "waiting" {
				unreadIn++
			}
		}
		rows = append(rows, talkRow{
			ID:            k.ID,
			Peer:          peer,
			State:         k.State,
			AfterTurnOnly: k.AfterTurnOnly,
			HeldOut:       heldOut,
			WaitingOut:    waitingOut,
			UnreadIn:      unreadIn,
		})
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(rows)
	return 0
}

type sendParsed struct {
	to        string
	text      string
	files     []string
	via       string
	readStdin bool
}

// parseSendArgs parses repeatable --file and optional --via flags while keeping unknown
// dash-prefixed tokens as literal message text once a target is present.
func parseSendArgs(args []string) (out sendParsed, showHelp bool, usageError string) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return out, true, ""
	}
	var pos []string
	endFlags := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endFlags {
			if a == "--" {
				endFlags = true
				continue
			}
			if a == "--help" || a == "-h" {
				if len(pos) == 0 {
					return out, true, ""
				}
			}
			if a == "--file" {
				if i+1 >= len(args) {
					return out, false, "usage: actum send [--file <path>]... [--via <store>] <name> [text | -]"
				}
				out.files = append(out.files, args[i+1])
				i++
				continue
			}
			if val, ok := strings.CutPrefix(a, "--file="); ok {
				if val == "" {
					return out, false, "usage: actum send [--file <path>]... [--via <store>] <name> [text | -]"
				}
				out.files = append(out.files, val)
				continue
			}
			if a == "--via" {
				if i+1 >= len(args) {
					return out, false, "usage: actum send [--file <path>]... [--via <store>] <name> [text | -]"
				}
				out.via = args[i+1]
				i++
				continue
			}
			if val, ok := strings.CutPrefix(a, "--via="); ok {
				out.via = val
				continue
			}
			if len(pos) == 0 && strings.HasPrefix(a, "-") {
				return out, false, "usage: actum send [--file <path>]... [--via <store>] <name> [text | -]"
			}
		}
		pos = append(pos, a)
	}
	if len(pos) == 0 {
		return out, false, "usage: actum send [--file <path>]... [--via <store>] <name> [text | -]"
	}
	out.to = pos[0]
	if len(pos) == 2 && pos[1] == "-" {
		out.readStdin = true
		return out, false, ""
	}
	if len(pos) == 1 {
		out.readStdin = len(out.files) == 0
		return out, false, ""
	}
	out.text = strings.Join(pos[1:], " ")
	return out, false, ""
}

// cmdSend sends a message (and optional --file attachments) to another shared session.
func cmdSend(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	parsed, showHelp, usageError := parseSendArgs(args)
	if showHelp {
		printCmdHelp(stdout, "send")
		return 0
	}
	if usageError != "" {
		return usageErr(stderr, usageError)
	}
	id, _, e := bridge.Me(os.Getenv)
	if e != nil {
		return sessionFailed(e, stderr)
	}
	text := parsed.text
	if parsed.readStdin {
		data, err := io.ReadAll(io.LimitReader(stdin, 16<<10+1)) // one byte more, so that the hub says it is too long
		if err != nil {
			return sessionFailed(errs.New("read_failed", "standard input cannot be read: "+err.Error(), "give the text as an argument"), stderr)
		}
		text = string(data)
	}
	var absFiles []string
	for _, f := range parsed.files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return sessionFailed(errs.New("validation_error", "cannot resolve file path "+f+": "+err.Error(), "pass a valid file path"), stderr)
		}
		absFiles = append(absFiles, abs)
	}
	c, state, e := reach()
	if e != nil {
		return sessionFailed(e, stderr)
	}
	me, _ := own(state, id)
	if text != "" {
		if e := noSecret(text, me.Folder); e != nil {
			return sessionFailed(e, stderr)
		}
	}
	got, e := c.SendMessageWithFiles(id, parsed.to, text, absFiles, parsed.via)
	if e != nil {
		return sessionFailed(e, stderr)
	}
	printSendOutcome(stdout, parsed.to, got.State)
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
	_, a, id, code := sessionArgs("read", "actum read", 0, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if a.Delivery() == bridge.DeliveryPush { // the hub writes to it; taking here too would hand a message out twice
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
		more = "\n1 unread message left. Run actum read again."
	} else if rest > 1 {
		more = fmt.Sprintf("\n%d unread messages left. Run actum read again.", rest)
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
