package main

import (
	"fmt"
	"io"
	"strings"
)

type helpSpec struct {
	Name     string
	Summary  string
	Usage    string
	Flags    [][2]string
	Examples []string
}

var cmdHelps = map[string]helpSpec{
	"hub": {
		Name:    "hub",
		Summary: "run the local Ostio hub for sessions and peers",
		Usage:   "ostio hub [--port N]",
		Flags: [][2]string{
			{"--port <N>", "Control port (default 7717); the door for other hubs uses the next port"},
		},
		Examples: []string{
			"ostio hub",
			"ostio hub --port 17717",
		},
	},
	"open": {
		Name:    "open",
		Summary: "expose the running hub to peers over HTTPS until Ctrl+C",
		Usage:   "ostio open [--url https://...]",
		Flags: [][2]string{
			{"--url <https://...>", "Use an existing HTTPS address pointing to this hub instead of cloudflared"},
		},
		Examples: []string{
			"ostio open",
			"ostio open --url https://hub.example.com",
		},
	},
	"connect": {
		Name:    "connect",
		Summary: "request a connection to a peer's hub using their invite link",
		Usage:   "ostio connect <link> --as <name>",
		Flags: [][2]string{
			{"--as <name>", "Local name for this peer (lowercase letters, digits, underscores)"},
		},
		Examples: []string{
			"ostio connect https://example.trycloudflare.com/connect#... --as alice",
		},
	},
	"setup": {
		Name:    "setup",
		Summary: "install or remove Ostio plugins and skills for coding agents",
		Usage:   "ostio setup [--agent <id>] [--status | --remove] [--yes]",
		Flags: [][2]string{
			{"--agent <id>", "Only configure one harness (e.g. claude, antigravity, codex, gemini, opencode, cursor)"},
			{"--status", "Say which agents are connected, as JSON; changes nothing"},
			{"--remove", "Remove installed Ostio plugins and skills"},
			{"--yes", "Apply changes without interactive confirmation"},
		},
		Examples: []string{
			"ostio setup",
			"ostio setup --agent claude --yes",
			"ostio setup --remove",
		},
	},
	"share": {
		Name:    "share",
		Summary: "share the current coding-agent session with the local Ostio hub",
		Usage:   "ostio share [--tmux [--target <pane>]] <name>",
		Flags: [][2]string{
			{"--tmux", "Share a tmux pane as a universal terminal agent"},
			{"--target <pane>", "With --tmux: tmux pane or target (defaults to $TMUX_PANE)"},
		},
		Examples: []string{
			"ostio share login_form",
			"ostio share --tmux --target %3 backend",
		},
	},
	"unshare": {
		Name:    "unshare",
		Summary: "stop sharing the current coding-agent session",
		Usage:   "ostio unshare",
		Examples: []string{
			"ostio unshare",
		},
	},
	"people": {
		Name:    "people",
		Summary: "list other shared sessions on this hub and connected peers as JSON",
		Usage:   "ostio people",
		Examples: []string{
			"ostio people",
		},
	},
	"talks": {
		Name:    "talks",
		Summary: "list this session's conversations and message counts as JSON",
		Usage:   "ostio talks",
		Examples: []string{
			"ostio talks",
		},
	},
	"send": {
		Name:    "send",
		Summary: "send a message (and optional files) to another shared session",
		Usage:   "ostio send [--file <path>]... [--via <store>] <name> [text | -]",
		Flags: [][2]string{
			{"--file <path>", "Attach a local file (repeatable, up to 10 files per message)"},
			{"--via <store>", "Preferred Shared Space profile hint (e.g. github or s3 profile name)"},
		},
		Examples: []string{
			"ostio send landing_page \"Which color is the sign-in button?\"",
			"ostio send alice/reviewer --file report.pdf \"Please check section 2\"",
			"ostio send alice/api - < question.txt",
		},
	},
	"read": {
		Name:    "read",
		Summary: "print and acknowledge unread messages for the current session",
		Usage:   "ostio read",
		Examples: []string{
			"ostio read",
		},
	},
	"up": {
		Name:    "up",
		Summary: "mount an Ostiofile project and its blind E2E relay until Ctrl+C",
		Usage:   "ostio up [-f Ostiofile] [--port N]",
		Flags: [][2]string{
			{"-f <path>", "Path to the Ostiofile (default: Ostiofile)"},
			{"--port <N>", "Control port if starting an in-process hub (default 7717)"},
			{"--allow-insecure-local-relay", "Allow http:// loopback relay URLs for local development"},
		},
		Examples: []string{
			"ostio up",
			"ostio up -f ./Ostiofile",
		},
	},
	"approve": {
		Name:    "approve",
		Summary: "review and approve an Ostiofile after initial clone or drift",
		Usage:   "ostio approve [-f Ostiofile]",
		Flags: [][2]string{
			{"-f <path>", "Path to the Ostiofile (default: Ostiofile)"},
			{"--allow-insecure-local-relay", "Allow http:// loopback relay URLs for local development"},
		},
		Examples: []string{
			"ostio approve",
			"ostio approve -f ./Ostiofile",
		},
	},
	"pair": {
		Name:    "pair",
		Summary: "mutually pair two Ostio hubs for the active project with a 12-char check code",
		Usage:   "ostio pair --role <role> [--as <name>]\n  ostio pair <code> --as <name> --role <role>",
		Flags: [][2]string{
			{"--role <role>", "Role declared in Ostiofile to assign to this teammate"},
			{"--as <name>", "Local snake_case name for this teammate"},
		},
		Examples: []string{
			"ostio pair --role teammate --as bob",
			"ostio pair ostio-pair://v1/... --as alice --role teammate",
		},
	},
	"unpair": {
		Name:    "unpair",
		Summary: "revoke a teammate's access for the active Ostiofile project",
		Usage:   "ostio unpair <name>",
		Examples: []string{
			"ostio unpair bob",
		},
	},
	"status": {
		Name:    "status",
		Summary: "show the active Ostiofile project, relay connectivity, paired teammates, and sessions",
		Usage:   "ostio status",
		Examples: []string{
			"ostio status",
		},
	},
	"relay": {
		Name:    "relay",
		Summary: "run a standalone, stateless blind E2E relay server for Ostio hubs",
		Usage:   "ostio relay [--listen :8443] [--public-url https://...] [--allow-key <key>] [--allow-keys-file <path>]",
		Flags: [][2]string{
			{"--listen <addr>", "Address to listen on (default :8443)"},
			{"--public-url <url>", "Canonical origin bound into HPKE auth challenges (e.g. https://relay.example.com)"},
			{"--allow-key <key>", "Restrict relay usage to listed 43-char hub public keys (repeatable)"},
			{"--allow-keys-file <path>", "File of newline-separated allowed hub public keys"},
			{"--max-body <bytes>", "Maximum sealed envelope size in bytes (default 2 MiB)"},
			{"--rate-per-min <N>", "Per-IP rate limit on /auth/start and /send (default 240)"},
			{"--trust-proxy", "Honour X-Forwarded-For when behind a reverse proxy"},
		},
		Examples: []string{
			"ostio relay --listen :8443 --public-url https://relay.example.com",
			"ostio relay --listen 127.0.0.1:8443",
		},
	},
	"storage": {
		Name:    "storage",
		Summary: "configure encrypted Shared Space backends (GitHub Releases or S3/R2) for large file sharing",
		Usage:   "ostio storage list\n  ostio storage add github [--name <n>] [--repo <owner/repo>] [--create] [--private=true|false]\n  ostio storage add s3 --name <n> --endpoint <url> --bucket <name> --access-key <k> --secret-key <s>\n  ostio storage remove <name>",
		Flags: [][2]string{
			{"--repo <owner/repo>", "Existing GitHub repo or new repo name (with --create)"},
			{"--create", "Create a new GitHub repository for E2E-encrypted Ostio drops"},
			{"--private", "For GitHub: true for private repo (default), false for public encrypted-only"},
			{"--collaborator <user>", "Optional GitHub username to invite when creating a private repo"},
			{"--token <pat>", "GitHub token (auto-detects `gh auth token` when omitted)"},
			{"--default", "Mark this profile as the default Shared Space"},
		},
		Examples: []string{
			"ostio storage list",
			"ostio storage add github --create --repo ostio-drops",
			"ostio storage add github --repo alice/team-drops --default",
			"ostio storage remove github_ostio_drops",
		},
	},
}

func printCmdHelp(w io.Writer, name string) {
	spec, ok := cmdHelps[name]
	if !ok {
		printUsage(w)
		return
	}
	flagWidth := 0
	for _, f := range spec.Flags {
		if len(f[0]) > flagWidth {
			flagWidth = len(f[0])
		}
	}
	padW := max(18, flagWidth+2)
	var b strings.Builder
	fmt.Fprintf(&b, "ostio %s - %s\n\nUsage:\n  %s\n", spec.Name, spec.Summary, spec.Usage)
	if len(spec.Flags) > 0 {
		b.WriteString("\nFlags:\n")
		for _, f := range spec.Flags {
			fmt.Fprintf(&b, "  %-*s%s\n", padW, f[0], f[1])
		}
	}
	if len(spec.Examples) > 0 {
		b.WriteString("\nExamples:\n")
		for _, ex := range spec.Examples {
			fmt.Fprintf(&b, "  %s\n", ex)
		}
	}
	fmt.Fprint(w, b.String())
}
