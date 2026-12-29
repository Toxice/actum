package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/toxice/actum/internal/hub/look"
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
		Summary: "run the local Actum hub for sessions, peers, and .act agents",
		Usage:   "actum hub [file.act | folder ...] [--port N] [--no-browser] [--terminal]\n  actum hub --install [--desktop] [--at-login] [files] | --uninstall",
		Flags: [][2]string{
			{"--port <N>", "Control page port (default 7717); agents' door uses the next port"},
			{"--no-browser", "Do not open the control page in a browser"},
			{"--terminal", "Show the hub in this terminal instead of the browser"},
			{"--install", "Create an application launcher icon for these .act files or folders"},
			{"--desktop", "With --install: also create a desktop icon"},
			{"--at-login", "With --install: start the hub when you log in"},
			{"--uninstall", "Remove launcher icons created by --install"},
		},
		Examples: []string{
			"actum hub --terminal",
			"actum hub agents/ --no-browser",
			"actum hub --install --at-login agents/",
		},
	},
	"open": {
		Name:    "open",
		Summary: "expose the running hub to peers over HTTPS until Ctrl+C",
		Usage:   "actum open [--url https://...]",
		Flags: [][2]string{
			{"--url <https://...>", "Use an existing HTTPS address pointing to this hub instead of cloudflared"},
		},
		Examples: []string{
			"actum open",
			"actum open --url https://hub.example.com",
		},
	},
	"connect": {
		Name:    "connect",
		Summary: "request a connection to a peer's hub using their invite link",
		Usage:   "actum connect <link> --as <name>",
		Flags: [][2]string{
			{"--as <name>", "Local name for this peer (lowercase letters, digits, underscores)"},
		},
		Examples: []string{
			"actum connect https://example.trycloudflare.com/connect#... --as alice",
		},
	},
	"setup": {
		Name:    "setup",
		Summary: "install or remove Actum plugins and skills for coding agents",
		Usage:   "actum setup [--agent <id>] [--remove] [--yes]",
		Flags: [][2]string{
			{"--agent <id>", "Only configure one harness (e.g. claude, antigravity, codex, gemini, opencode, cursor)"},
			{"--remove", "Remove installed Actum plugins and skills"},
			{"--yes", "Apply changes without interactive confirmation"},
		},
		Examples: []string{
			"actum setup",
			"actum setup --agent claude --yes",
			"actum setup --remove",
		},
	},
	"share": {
		Name:    "share",
		Summary: "share the current coding-agent session with the local Actum hub",
		Usage:   "actum share [--tmux [--target <pane>]] <name>",
		Flags: [][2]string{
			{"--tmux", "Share a tmux pane as a universal terminal agent"},
			{"--target <pane>", "With --tmux: tmux pane or target (defaults to $TMUX_PANE)"},
		},
		Examples: []string{
			"actum share login_form",
			"actum share --tmux --target %3 backend",
		},
	},
	"unshare": {
		Name:    "unshare",
		Summary: "stop sharing the current coding-agent session",
		Usage:   "actum unshare",
		Examples: []string{
			"actum unshare",
		},
	},
	"people": {
		Name:    "people",
		Summary: "list other shared sessions on this hub and connected peers as JSON",
		Usage:   "actum people",
		Examples: []string{
			"actum people",
		},
	},
	"talks": {
		Name:    "talks",
		Summary: "list this session's conversations and message counts as JSON",
		Usage:   "actum talks",
		Examples: []string{
			"actum talks",
		},
	},
	"send": {
		Name:    "send",
		Summary: "send a message (and optional files) to another shared session",
		Usage:   "actum send [--file <path>]... [--via <store>] <name> [text | -]",
		Flags: [][2]string{
			{"--file <path>", "Attach a local file (repeatable, up to 10 files per message)"},
			{"--via <store>", "Preferred Shared Space profile hint (e.g. github or s3 profile name)"},
		},
		Examples: []string{
			"actum send landing_page \"Which color is the sign-in button?\"",
			"actum send alice/reviewer --file report.pdf \"Please check section 2\"",
			"actum send alice/api - < question.txt",
		},
	},
	"read": {
		Name:    "read",
		Summary: "print and acknowledge unread messages for the current session",
		Usage:   "actum read",
		Examples: []string{
			"actum read",
		},
	},
	"check": {
		Name:    "check",
		Summary: "validate syntax, types, permissions, and secrets of a .act file",
		Usage:   "actum check <file.act> [--json]",
		Flags: [][2]string{
			{"--json", "Print a single JSON record of errors and tools"},
		},
		Examples: []string{
			"actum check agents/notes.act",
			"actum check agents/notes.act --json",
		},
	},
	"test": {
		Name:    "test",
		Summary: "run inline mock tests in a .act file",
		Usage:   "actum test <file.act> [--json]",
		Flags: [][2]string{
			{"--json", "Print a single JSON record of results (and load errors)"},
		},
		Examples: []string{
			"actum test agents/notes.act",
			"actum test agents/notes.act --json",
		},
	},
	"run": {
		Name:    "run",
		Summary: "run an action or script in a .act file and print its JSON result",
		Usage:   "actum run <file.act> <name> [--args '{json}'] [key=value ...] [--json]",
		Flags: [][2]string{
			{"--args <json>", "Action arguments as a JSON object"},
			{"--json", "Print errors and warnings as JSON on stderr"},
		},
		Examples: []string{
			"actum run examples/notes.act preview_note title=Hi body=there",
			"actum run examples/notes.act preview_note --args '{\"title\":\"Hi\"}'",
		},
	},
	"serve": {
		Name:    "serve",
		Summary: "serve a .act file as an MCP server over stdio or HTTP",
		Usage:   "actum serve <file.act> [--http <addr>] [--json]",
		Flags: [][2]string{
			{"--http <addr>", "Serve over HTTP (with webhooks and schedules), e.g. :8080"},
			{"--json", "Print errors as JSON on stderr"},
		},
		Examples: []string{
			"actum serve examples/notes.act",
			"actum serve examples/notes.act --http :8080",
		},
	},
	"deploy": {
		Name:    "deploy",
		Summary: "generate Dockerfile and Railway deploy files for a .act program",
		Usage:   "actum deploy <file.act> [--json]",
		Flags: [][2]string{
			{"--json", "Print a single JSON record of generated files and variables"},
		},
		Examples: []string{
			"actum deploy examples/notes.act",
			"actum deploy examples/notes.act --json",
		},
	},
	"types": {
		Name:    "types",
		Summary: "inspect tool signatures or remote MCP, A2A, and gRPC schemas",
		Usage:   "actum types <file.act> [--mcp <name>] [--json]\n  actum types --a2a <url> [--json]\n  actum types [file.act] --grpc <grpcs://host:port> [--auth <SECRET>] [--refresh] [--json]",
		Flags: [][2]string{
			{"--mcp <name>", "List tools of a declared MCP server in <file.act>"},
			{"--a2a <url>", "List skills from an A2A agent card URL"},
			{"--grpc <url>", "Fetch and cache reflection schema for a gRPC server"},
			{"--auth <SECRET>", "With --grpc: send this secret env var as bearer token"},
			{"--refresh", "With --grpc: bypass local cache and fetch again"},
			{"--json", "Print schemas and errors as JSON"},
		},
		Examples: []string{
			"actum types examples/notes.act",
			"actum types --a2a https://partner.example",
		},
	},
	"hooks": {
		Name:    "hooks",
		Summary: "print harness hook configuration JSON for a .act file",
		Usage:   "actum hooks print <file.act> [--target <harness>]",
		Flags: [][2]string{
			{"--target <harness>", "Target harness: claude-code (default), gemini-cli, codex, cursor, antigravity"},
		},
		Examples: []string{
			"actum hooks print examples/guard.act --target claude-code",
		},
	},
	"hook": {
		Name:    "hook",
		Summary: "run a single .act hook against a harness JSON event read from stdin",
		Usage:   "actum hook <file.act> <name>",
		Examples: []string{
			"echo '{\"hook_event_name\":\"Stop\"}' | actum hook examples/guard.act block_danger",
		},
	},
	"guide": {
		Name:    "guide",
		Summary: "print the Actum language reference",
		Usage:   "actum guide [--full | --agents]",
		Flags: [][2]string{
			{"--full", "Print the full language reference"},
			{"--agents", "Print the guide for programs offering actions to other agents"},
		},
		Examples: []string{
			"actum guide",
			"actum guide --full",
		},
	},
	"up": {
		Name:    "up",
		Summary: "mount an Actumfile project, its .act tools, and blind E2E relay until Ctrl+C",
		Usage:   "actum up [-f Actumfile] [--port N] [--no-browser]",
		Flags: [][2]string{
			{"-f <path>", "Path to the Actumfile (default: Actumfile)"},
			{"--port <N>", "Control port if starting an in-process hub (default 7717)"},
			{"--no-browser", "Do not open the hub control page in a browser"},
			{"--allow-insecure-local-relay", "Allow http:// loopback relay URLs for local development"},
		},
		Examples: []string{
			"actum up",
			"actum up -f ./Actumfile",
		},
	},
	"approve": {
		Name:    "approve",
		Summary: "review and approve an Actumfile and its .act files after initial clone or drift",
		Usage:   "actum approve [-f Actumfile]",
		Flags: [][2]string{
			{"-f <path>", "Path to the Actumfile (default: Actumfile)"},
			{"--allow-insecure-local-relay", "Allow http:// loopback relay URLs for local development"},
		},
		Examples: []string{
			"actum approve",
			"actum approve -f ./Actumfile",
		},
	},
	"pair": {
		Name:    "pair",
		Summary: "mutually pair two Actum hubs for the active project with a 12-char check code",
		Usage:   "actum pair --role <role> [--as <name>]\n  actum pair <code> --as <name> --role <role>",
		Flags: [][2]string{
			{"--role <role>", "Role declared in Actumfile to assign to this teammate"},
			{"--as <name>", "Local snake_case name for this teammate"},
		},
		Examples: []string{
			"actum pair --role teammate --as bob",
			"actum pair actum-pair://v1/... --as alice --role teammate",
		},
	},
	"unpair": {
		Name:    "unpair",
		Summary: "revoke a teammate's access for the active Actumfile project",
		Usage:   "actum unpair <name>",
		Examples: []string{
			"actum unpair bob",
		},
	},
	"status": {
		Name:    "status",
		Summary: "show the active Actumfile project, relay connectivity, paired teammates, tools, and sessions",
		Usage:   "actum status",
		Examples: []string{
			"actum status",
		},
	},
	"relay": {
		Name:    "relay",
		Summary: "run a standalone, stateless blind E2E relay server for Actum hubs",
		Usage:   "actum relay [--listen :8443] [--public-url https://...] [--allow-key <key>] [--allow-keys-file <path>]",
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
			"actum relay --listen :8443 --public-url https://relay.example.com",
			"actum relay --listen 127.0.0.1:8443",
		},
	},
	"storage": {
		Name:    "storage",
		Summary: "configure encrypted Shared Space backends (GitHub Releases or S3/R2) for large file sharing",
		Usage:   "actum storage list\n  actum storage add github [--name <n>] [--repo <owner/repo>] [--create] [--private=true|false]\n  actum storage add s3 --name <n> --endpoint <url> --bucket <name> --access-key <k> --secret-key <s>\n  actum storage remove <name>",
		Flags: [][2]string{
			{"--repo <owner/repo>", "Existing GitHub repo or new repo name (with --create)"},
			{"--create", "Create a new GitHub repository for E2E-encrypted Actum drops"},
			{"--private", "For GitHub: true for private repo (default), false for public encrypted-only"},
			{"--collaborator <user>", "Optional GitHub username to invite when creating a private repo"},
			{"--token <pat>", "GitHub token (auto-detects `gh auth token` when omitted)"},
			{"--default", "Mark this profile as the default Shared Space"},
		},
		Examples: []string{
			"actum storage list",
			"actum storage add github --create --repo actum-drops",
			"actum storage add github --repo alice/team-drops --default",
			"actum storage remove github_actum_drops",
		},
	},
}

func printCmdHelp(w io.Writer, name string) {
	spec, ok := cmdHelps[name]
	if !ok {
		printUsage(w)
		return
	}
	l, print, styled := look.Of(w)
	flagWidth := 0
	for _, f := range spec.Flags {
		if len(f[0]) > flagWidth {
			flagWidth = len(f[0])
		}
	}
	padW := max(18, flagWidth+2)
	if !styled {
		var b strings.Builder
		fmt.Fprintf(&b, "actum %s - %s\n\nUsage:\n  %s\n", spec.Name, spec.Summary, spec.Usage)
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
		return
	}
	var b strings.Builder
	b.WriteString(l.Mark() + " " + l.Bold.Render(spec.Name) + " " + l.Dim.Render("— "+spec.Summary) + "\n\n")
	b.WriteString(l.Accent.Bold(true).Render("Usage:") + "\n")
	for _, u := range strings.Split(spec.Usage, "\n") {
		b.WriteString("  " + l.Bold.Render(strings.TrimLeft(u, " ")) + "\n")
	}
	if len(spec.Flags) > 0 {
		b.WriteString("\n" + l.Accent.Bold(true).Render("Flags:") + "\n")
		for _, f := range spec.Flags {
			pad := strings.Repeat(" ", max(1, padW-len(f[0])))
			b.WriteString("  " + l.Bold.Render(f[0]) + pad + l.Dim.Render(f[1]) + "\n")
		}
	}
	if len(spec.Examples) > 0 {
		b.WriteString("\n" + l.Accent.Bold(true).Render("Examples:") + "\n")
		for _, ex := range spec.Examples {
			b.WriteString("  " + l.Dim.Render(ex) + "\n")
		}
	}
	print(b.String())
}
