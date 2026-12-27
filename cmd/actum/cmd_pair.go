package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
)

var pairPollInterval = 250 * time.Millisecond

// cmdPair runs the human-to-human mutual pairing ceremony (inviter or joiner side).
func cmdPair(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	role := fs.String("role", "", "role from Actumfile to assign to this teammate")
	as := fs.String("as", "", "local name for this teammate (snake_case)")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) > 1 || *role == "" || (len(pos) == 1 && *as == "") {
		return usageErr(stderr, "usage: actum pair --role <role> [--as <name>]\n       actum pair <code> --as <name> --role <role>")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum pair cannot run inside a coding-agent session", "pair from a terminal of your own: actum pair"), stderr)
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	c, e := hub.Dial(dir)
	if e != nil {
		return failErr(e, stderr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), openSignals...)
	defer stop()

	if len(pos) == 0 {
		return pairAsInviter(ctx, c, *role, *as, stdin, stdout, stderr)
	}
	return pairAsJoiner(ctx, c, pos[0], *as, *role, stdin, stdout, stderr)
}

func pairAsInviter(ctx context.Context, c *hub.Client, role, asName string, stdin io.Reader, stdout, stderr io.Writer) int {
	inv, e := c.PairCreate(role, asName)
	if e != nil {
		return failErr(e, stderr)
	}
	l, print, styled := look.Of(stdout)
	target := "your teammate"
	if asName != "" {
		target = asName
	}
	if styled {
		print("Send this one-time code to " + l.Bold.Render(target) + l.Dim.Render(" (expires in 15 minutes):") + "\n")
		print("  " + l.Bold.Render(inv.Code) + "\n")
		print(l.Dim.Render("Waiting for "+target+" to run `actum pair`...") + "\n")
	} else {
		fmt.Fprintf(stdout, "Send this one-time code to %s (expires in 15 minutes):\n  %s\nWaiting for %s to run `actum pair`...\n", target, inv.Code, target)
	}

	// Poll until joiner submits sealed /pair/propose.
	var view hub.PairView
	for {
		v, we := c.PairWatch(inv.ID)
		if we != nil {
			return failErr(we, stderr)
		}
		if v.State == "waiting_confirm" {
			view = v
			break
		}
		if v.State == "expired" || v.State == "refused" {
			return failErr(errs.New("pair_expired", "pairing code expired before teammate joined", "run actum pair --role "+role+" to create a new code"), stderr)
		}
		select {
		case <-ctx.Done():
			_, _ = c.PairConfirmInviter(inv.ID, "", false)
			return 1
		case <-time.After(pairPollInterval):
		}
	}

	peerLabel := look.Clean(view.SaidName)
	if peerLabel == "" {
		peerLabel = "teammate"
	}
	reader := bufio.NewReader(stdin)

	localName := asName
	if localName == "" {
		fmt.Fprintf(stdout, "Local name for %s (snake_case): ", peerLabel)
		line, _ := reader.ReadString('\n')
		localName = strings.TrimSpace(line)
		if localName == "" {
			_, _ = c.PairConfirmInviter(inv.ID, "", false)
			return failErr(errs.New("bad_name", "a local name is required", "pass --as <name> or enter a snake_case name"), stderr)
		}
	}

	summary := fmt.Sprintf("%s wants to pair for %s as %q (actions: %s; sessions: %s).",
		localName, view.Project, view.Role, listOrNone(view.Allowed), listOrNone(view.Sessions))
	if styled {
		print("\n" + summary + "\n")
		print("Check code: " + l.Waits.Bold(true).Render(view.Check) + "\n")
	} else {
		fmt.Fprintf(stdout, "\n%s\nCheck code: %s\n", summary, view.Check)
	}

	confirm := promptYesNoReader(reader, stdout, "Compare this code out of band. Confirm? [y/N]: ")
	res, ce := c.PairConfirmInviter(inv.ID, localName, confirm)
	if ce != nil {
		return failErr(ce, stderr)
	}
	if !confirm || res.State == "refused" {
		fmt.Fprintln(stdout, "Pairing cancelled. Nothing was saved.")
		return 1
	}

	if res.State == "waiting_other" {
		if styled {
			print(l.Dim.Render("Waiting for "+localName+" to confirm...") + "\n")
		} else {
			fmt.Fprintf(stdout, "Waiting for %s to confirm...\n", localName)
		}
		for res.State == "waiting_other" {
			select {
			case <-ctx.Done():
				_, _ = c.PairConfirmInviter(inv.ID, localName, false)
				return 1
			case <-time.After(pairPollInterval):
			}
			v, we := c.PairWatch(inv.ID)
			if we != nil {
				return failErr(we, stderr)
			}
			res = v
		}
	}

	if res.State != "committed" {
		fmt.Fprintln(stdout, "Pairing was not completed ("+res.State+"). Nothing was saved.")
		return 1
	}
	if styled {
		print(l.Good.Render("✓ ") + "Paired with " + l.Bold.Render(localName) + " for " + l.Bold.Render(res.Project) + "!\n")
	} else {
		fmt.Fprintf(stdout, "Paired with %s for %s.\n", localName, res.Project)
	}
	return 0
}

func pairAsJoiner(ctx context.Context, c *hub.Client, rawCode, asName, role string, stdin io.Reader, stdout, stderr io.Writer) int {
	view, e := c.PairPropose(ctx, rawCode, asName, role)
	if e != nil {
		return failErr(e, stderr)
	}
	l, print, styled := look.Of(stdout)
	if styled {
		print("Check code: " + l.Waits.Bold(true).Render(view.Check) + "\n")
	} else {
		fmt.Fprintf(stdout, "Check code: %s\n", view.Check)
	}

	reader := bufio.NewReader(stdin)
	confirm := promptYesNoReader(reader, stdout, fmt.Sprintf("Compare this code with %s out of band. Do they match? [y/N]: ", asName))
	res, ce := c.PairConfirmJoiner(ctx, view.ID, confirm)
	if ce != nil {
		return failErr(ce, stderr)
	}
	if !confirm || res.State == "refused" {
		fmt.Fprintln(stdout, "Pairing cancelled. Nothing was saved.")
		return 1
	}

	if res.State == "waiting_other" {
		if styled {
			print(l.Dim.Render("Waiting for "+asName+" to confirm...") + "\n")
		} else {
			fmt.Fprintf(stdout, "Waiting for %s to confirm...\n", asName)
		}
		for res.State == "waiting_other" {
			select {
			case <-ctx.Done():
				_, _ = c.PairConfirmJoiner(context.Background(), view.ID, false)
				return 1
			case <-time.After(pairPollInterval):
			}
			v, pe := c.PairPollJoiner(ctx, view.ID)
			if pe != nil {
				return failErr(pe, stderr)
			}
			res = v
		}
	}

	if res.State != "committed" {
		fmt.Fprintln(stdout, "Pairing was not completed ("+res.State+"). Nothing was saved.")
		return 1
	}
	if styled {
		print(l.Good.Render("✓ ") + "Paired with " + l.Bold.Render(asName) + " for " + l.Bold.Render(res.Project) + "!\n")
	} else {
		fmt.Fprintf(stdout, "Paired with %s for %s.\n", asName, res.Project)
	}
	return 0
}

// cmdUnpair revokes a teammate's access for the active Actumfile project.
func cmdUnpair(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("unpair", flag.ContinueOnError)
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum unpair <name>")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum unpair cannot run inside a coding-agent session", "run actum unpair from a terminal of your own"), stderr)
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	c, e := hub.Dial(dir)
	if e != nil {
		return failErr(e, stderr)
	}
	if e := c.UnpairProject(pos[0]); e != nil {
		return failErr(e, stderr)
	}
	if l, print, styled := look.Of(stdout); styled {
		print(l.Good.Render("✓ ") + "Unpaired " + l.Bold.Render(pos[0]) + " from the active project.\n")
	} else {
		fmt.Fprintf(stdout, "Unpaired %s from the active project.\n", pos[0])
	}
	return 0
}

func promptYesNoReader(r *bufio.Reader, stdout io.Writer, prompt string) bool {
	if l, print, styled := look.Of(stdout); styled {
		print(l.Waits.Bold(true).Render(prompt))
	} else {
		fmt.Fprint(stdout, prompt)
	}
	line, _ := r.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func listOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}
