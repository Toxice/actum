package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/files"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
)

func cmdStorage(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		printCmdHelp(stdout, "storage")
		return 0
	}
	switch args[0] {
	case "list":
		return cmdStorageList(args[1:], stdout, stderr)
	case "add":
		return cmdStorageAdd(args[1:], stdout, stderr)
	case "remove":
		return cmdStorageRemove(args[1:], stdout, stderr)
	default:
		return usageErr(stderr, "usage: actum storage <list | add <github|s3> ... | remove <name>>")
	}
}

func cmdStorageList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("storage", flag.ContinueOnError)
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum storage list")
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	cwd, _ := os.Getwd()
	var ov hub.StorageOverview
	if c, e := hub.Dial(dir); e == nil {
		ov, e = c.StorageList(cwd)
		if e != nil {
			return failErr(e, stderr)
		}
	} else {
		st := files.NewStorageStore(dir)
		list, se := st.List()
		if se != nil {
			return failErr(se, stderr)
		}
		for _, p := range list {
			ov.Profiles = append(ov.Profiles, p.Redacted())
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, ov.HasGHCLI = files.DetectGHCLIToken(ctx)
		if cwd != "" {
			ov.SuggestedRepo, _ = files.DetectGitHubRemote(cwd)
		}
	}
	printStorageList(stdout, ov)
	return 0
}

func printStorageList(w io.Writer, ov hub.StorageOverview) {
	l, print, styled := look.Of(w)
	if len(ov.Profiles) == 0 {
		if styled {
			print(l.Dim.Render("No Shared Space storage profiles configured yet.") + "\n")
			if ov.HasGHCLI {
				print("  " + l.Good.Render("✓ ") + "GitHub CLI (`gh`) token detected.\n")
			}
			if ov.SuggestedRepo != "" {
				print("  " + l.Dim.Render("Current git repo: ") + l.Bold.Render(ov.SuggestedRepo) + "\n")
			}
			return
		}
		fmt.Fprintln(w, "No Shared Space storage profiles configured yet.")
		if ov.HasGHCLI {
			fmt.Fprintln(w, "GitHub CLI (gh) token detected.")
		}
		if ov.SuggestedRepo != "" {
			fmt.Fprintf(w, "Current git repo: %s\n", ov.SuggestedRepo)
		}
		return
	}
	for _, p := range ov.Profiles {
		target := p.Repo
		extra := "public encrypted-only"
		if p.Kind == "github" && p.Private {
			extra = "private"
		}
		if p.Kind == "s3" {
			target = p.Endpoint + "/" + p.Bucket
			extra = p.Region
		}
		def := ""
		if p.Default {
			def = " (default)"
		}
		if styled {
			print("  " + l.Bold.Render(p.Name) + "  " + l.Accent.Render(p.Kind) + "  " + target + "  " + l.Dim.Render(extra+def) + "\n")
		} else {
			fmt.Fprintf(w, "%s  %s  %s  %s%s\n", p.Name, p.Kind, target, extra, def)
		}
	}
}

func cmdStorageAdd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		printCmdHelp(stdout, "storage")
		return 0
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum storage add cannot run inside a coding-agent session", "configure Shared Space storage from a terminal of your own"), stderr)
	}
	kind := strings.ToLower(args[0])
	switch kind {
	case "github":
		return cmdStorageAddGitHub(args[1:], stdout, stderr)
	case "s3":
		return cmdStorageAddS3(args[1:], stdout, stderr)
	default:
		return usageErr(stderr, "usage: actum storage add <github | s3> [flags]")
	}
}

func cmdStorageAddGitHub(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("storage", flag.ContinueOnError)
	name := fs.String("name", "", "profile name (snake_case)")
	repo := fs.String("repo", "", "GitHub repository (owner/repo, or new repo name with --create)")
	create := fs.Bool("create", false, "create a new GitHub repository for encrypted Actum drops")
	private := fs.Bool("private", true, "whether the repository is private (false = public encrypted-only)")
	collab := fs.String("collaborator", "", "optional GitHub username to invite as collaborator on a new private repo")
	tok := fs.String("token", "", "GitHub personal access token (auto-detects `gh auth token` if omitted)")
	tag := fs.String("tag", "", "release tag (default actum-drops)")
	def := fs.Bool("default", false, "set as default Shared Space profile")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum storage add github [--name <n>] [--repo <owner/repo>] [--create] [--private=true|false]")
	}
	req := hub.StorageAddRequest{
		Profile: files.StorageProfile{
			Name:    strings.TrimSpace(*name),
			Kind:    "github",
			Default: *def,
			Repo:    strings.TrimSpace(*repo),
			Tag:     strings.TrimSpace(*tag),
			Private: *private,
			Token:   strings.TrimSpace(*tok),
		},
		CreateRepo:   *create,
		Collaborator: strings.TrimSpace(*collab),
		Verify:       !*create,
	}
	if req.Profile.Name == "" && req.Profile.Repo != "" {
		req.Profile.Name = defaultProfileName("github", req.Profile.Repo)
	}
	return execStorageAdd(req, stdout, stderr)
}

func cmdStorageAddS3(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("storage", flag.ContinueOnError)
	name := fs.String("name", "", "profile name (snake_case)")
	endpoint := fs.String("endpoint", "", "S3-compatible endpoint origin (https://...)")
	bucket := fs.String("bucket", "", "bucket name")
	region := fs.String("region", "auto", "bucket region")
	prefix := fs.String("prefix", "drops/", "object key prefix")
	access := fs.String("access-key", "", "access key ID")
	secret := fs.String("secret-key", "", "secret access key")
	def := fs.Bool("default", false, "set as default Shared Space profile")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum storage add s3 --name <n> --endpoint <url> --bucket <name> --access-key <k> --secret-key <s>")
	}
	req := hub.StorageAddRequest{
		Profile: files.StorageProfile{
			Name:      strings.TrimSpace(*name),
			Kind:      "s3",
			Default:   *def,
			Endpoint:  strings.TrimSpace(*endpoint),
			Bucket:    strings.TrimSpace(*bucket),
			Region:    strings.TrimSpace(*region),
			Prefix:    strings.TrimSpace(*prefix),
			AccessKey: strings.TrimSpace(*access),
			SecretKey: strings.TrimSpace(*secret),
		},
	}
	return execStorageAdd(req, stdout, stderr)
}

func execStorageAdd(req hub.StorageAddRequest, stdout, stderr io.Writer) int {
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var saved files.StorageProfile
	if c, e := hub.Dial(dir); e == nil {
		saved, e = c.StorageAdd(ctx, req)
		if e != nil {
			return failErr(e, stderr)
		}
	} else {
		saved, e = localStorageAdd(ctx, dir, req)
		if e != nil {
			return failErr(e, stderr)
		}
	}
	target := saved.Repo
	if saved.Kind == "s3" {
		target = saved.Endpoint + "/" + saved.Bucket
	}
	if l, print, styled := look.Of(stdout); styled {
		print(l.Good.Render("✓ ") + "Saved storage profile " + l.Bold.Render(saved.Name) + " " + l.Dim.Render("("+saved.Kind+": "+target+")") + "\n")
	} else {
		fmt.Fprintf(stdout, "Saved storage profile %s (%s: %s)\n", saved.Name, saved.Kind, target)
	}
	return 0
}

func localStorageAdd(ctx context.Context, dir string, req hub.StorageAddRequest) (files.StorageProfile, *errs.Error) {
	st := files.NewStorageStore(dir)
	p := req.Profile
	if p.Kind == "github" && p.Token == "" {
		p.Token, _ = files.DetectGHCLIToken(ctx)
	}
	if p.Kind == "github" && req.CreateRepo {
		repoName := strings.TrimSpace(p.Repo)
		if repoName == "" {
			repoName = "actum-drops"
		}
		if _, n, ok := strings.Cut(repoName, "/"); ok {
			repoName = n
		}
		gh, e := files.NewGitHubStore(files.GitHubConfig{Name: "setup", Private: p.Private, Token: p.Token})
		if e != nil {
			return files.StorageProfile{}, e
		}
		fullRepo, e := gh.CreateRepo(ctx, repoName, p.Private)
		if e != nil {
			return files.StorageProfile{}, e
		}
		if p.Private && strings.TrimSpace(req.Collaborator) != "" {
			if e := gh.AddCollaborator(ctx, req.Collaborator); e != nil {
				return files.StorageProfile{}, e
			}
		}
		p.Repo = fullRepo
		if p.Name == "" {
			p.Name = defaultProfileName("github", fullRepo)
		}
	} else if p.Kind == "github" && req.Verify {
		gh, e := files.NewGitHubStore(files.GitHubConfig{Name: p.Name, Repo: p.Repo, Tag: p.Tag, Private: p.Private, Token: p.Token})
		if e != nil {
			return files.StorageProfile{}, e
		}
		if e := gh.VerifyAccess(ctx); e != nil {
			return files.StorageProfile{}, e
		}
	}
	if e := st.Put(p); e != nil {
		return files.StorageProfile{}, e
	}
	return p.Redacted(), nil
}

func cmdStorageRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("storage", flag.ContinueOnError)
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: actum storage remove <name>")
	}
	if inAgent() {
		return failErr(errs.New("agent_session", "actum storage remove cannot run inside a coding-agent session", "remove storage profiles from a terminal of your own"), stderr)
	}
	dir, err := peers.Dir()
	if err != nil {
		return failErr(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"), stderr)
	}
	name := pos[0]
	if c, e := hub.Dial(dir); e == nil {
		if e := c.StorageRemove(name); e != nil {
			return failErr(e, stderr)
		}
	} else {
		if e := files.NewStorageStore(dir).Delete(name); e != nil {
			return failErr(e, stderr)
		}
	}
	if l, print, styled := look.Of(stdout); styled {
		print(l.Good.Render("✓ ") + "Removed storage profile " + l.Bold.Render(name) + ".\n")
	} else {
		fmt.Fprintf(stdout, "Removed storage profile %s.\n", name)
	}
	return 0
}

func defaultProfileName(prefix, raw string) string {
	var b strings.Builder
	b.WriteString(prefix)
	prevUnder := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if b.Len() == len(prefix) {
				b.WriteByte('_')
			}
			b.WriteRune(r)
			prevUnder = false
		} else if !prevUnder && b.Len() > len(prefix)+1 {
			b.WriteByte('_')
			prevUnder = true
		}
	}
	s := strings.Trim(b.String(), "_")
	if !errs.Snake.MatchString(s) {
		return prefix + "_drops"
	}
	return s
}
