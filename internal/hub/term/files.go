package term

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/files"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
)

type pendingFileUI struct {
	id       string
	step     string // "" (top choice) | "github" (existing vs create)
	remember bool
	private  bool
}

func (m *model) uiForPending(ps *hub.PendingSend) *pendingFileUI {
	if m.fileUI == nil || m.fileUI.id != ps.ID {
		m.fileUI = &pendingFileUI{id: ps.ID, private: true}
	}
	return m.fileUI
}

func (m *model) pendingSendByID(id string) *hub.PendingSend {
	if m.state == nil {
		return nil
	}
	for i := range m.state.PendingSends {
		if m.state.PendingSends[i].ID == id {
			return &m.state.PendingSends[i]
		}
	}
	return nil
}

func (m *model) defaultGitHubRepo(ps *hub.PendingSend) string {
	if m.state != nil {
		for _, p := range m.state.Storage {
			if p.Kind == "github" && p.Default && p.Repo != "" {
				return p.Repo
			}
		}
		for _, p := range m.state.Storage {
			if p.Kind == "github" && p.Repo != "" {
				return p.Repo
			}
		}
	}
	return ps.SuggestedRepo
}

func formatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}

func (m *model) pendingSendKey(ps *hub.PendingSend, k string) tea.Cmd {
	if m.busy {
		return nil
	}
	ui := m.uiForPending(ps)
	switch ui.step {
	case "github":
		switch k {
		case "esc":
			ui.step = ""
			return nil
		case "p":
			ui.private = !ui.private
			return nil
		case "e":
			if m.draft == nil {
				m.draft = map[string][]rune{}
			}
			m.draft["@gh-existing"] = []rune(m.defaultGitHubRepo(ps))
			m.writing, m.cur = "@gh-existing", len(m.draft["@gh-existing"])
			return nil
		case "o":
			if m.draft == nil {
				m.draft = map[string][]rune{}
			}
			m.draft["@gh-create"] = []rune("actum-drops")
			m.writing, m.cur = "@gh-create", len(m.draft["@gh-create"])
			return nil
		case "c":
			return m.runPendingChoice(ps.ID, hub.SendChoice{Mode: "cancel"}, "Cancelling...", "File send cancelled.")
		}
		return nil
	}

	switch k {
	case "n":
		if !ps.CanNative {
			m.setNote("File exceeds 25 MiB native relay limit; press g to send via GitHub repo.", alertHint)
			return nil
		}
		remember := ui.remember && !ps.HasWarning
		return m.runPendingChoice(ps.ID, hub.SendChoice{Mode: "native", Remember: remember}, "Staging file for Actum relay...", "File ready for recipient.")
	case "g":
		ui.step = "github"
		return nil
	case "r":
		if !ps.HasWarning {
			ui.remember = !ui.remember
		} else {
			m.setNote("Tier 2 files (binaries/scripts/archives) always require confirmation.", alertHint)
		}
		return nil
	case "c":
		return m.runPendingChoice(ps.ID, hub.SendChoice{Mode: "cancel"}, "Cancelling...", "File send cancelled.")
	}
	return nil
}

func (m *model) submitGitHubSend(id, kind, value string) tea.Cmd {
	ps := m.pendingSendByID(id)
	if ps == nil {
		m.writing = ""
		m.setNote("That pending file send is gone.", alertError)
		return nil
	}
	ui := m.uiForPending(ps)
	repo := strings.TrimSpace(value)
	if kind == "@gh-existing" && repo == "" {
		m.setNote("Enter an existing GitHub repo as owner/repo.", alertHint)
		return nil
	}
	if kind == "@gh-create" && repo == "" {
		repo = "actum-drops"
	}
	choice := hub.SendChoice{
		Mode:       "github",
		Repo:       repo,
		CreateRepo: kind == "@gh-create",
		Private:    ui.private,
		Remember:   ui.remember && !ps.HasWarning,
	}
	delete(m.draft, kind)
	m.writing = ""
	ui.step = ""
	running := "Encrypting & uploading to GitHub..."
	if choice.CreateRepo {
		running = "Creating GitHub repo & uploading..."
	}
	return m.runPendingChoice(ps.ID, choice, running, "Encrypted file uploaded and sent.")
}

func (m *model) runPendingChoice(id string, choice hub.SendChoice, running, ran string) tea.Cmd {
	c := m.c
	return m.do(running, ran, func() *errs.Error {
		_, e := c.ChoosePendingSend(context.Background(), id, choice)
		return e
	})
}

func (m *model) pendingSendBox(ps *hub.PendingSend, room int) []string {
	l := m.look()
	w := min(70, m.w)
	tw := max(1, w-6)
	if w < 20 {
		return wrap([]string{"Widen the terminal to choose file transport."}, m.w)
	}
	ui := m.uiForPending(ps)

	var body []string
	intro := l.Bold.Render("Your session ") + l.Bold.Render(whose(ps.From)) + " wants to send " +
		strconv.Itoa(len(ps.Files)) + " file(s) to " + l.Bold.Render(whose(ps.To)) + "."
	body = append(body, wrap([]string{intro}, tw)...)
	body = append(body, "")

	for _, f := range ps.Files {
		shortHash := f.SHA256
		if len(shortHash) > 12 {
			shortHash = shortHash[:12]
		}
		line := fmt.Sprintf("• %s (%s, %s, sha256:%s)", tidy(f.Name), tidy(f.MediaType), formatSize(f.Size), shortHash)
		body = append(body, wrap([]string{line}, tw)...)
		if f.Tier == files.TierWarning && f.Warning != "" {
			for _, wl := range wrap([]string{"! " + tidy(f.Warning)}, tw) {
				body = append(body, l.Waits.Bold(true).Render(wl))
			}
		}
	}
	body = append(body, "")

	if ui.step == "github" {
		vis := "private (default)"
		if !ui.private {
			vis = "public encrypted-only (no token needed for recipient)"
		}
		body = append(body, wrap([]string{"Choose GitHub Shared Space (files are AES-256-GCM encrypted before upload):"}, tw)...)
		if repo := m.defaultGitHubRepo(ps); repo != "" {
			body = append(body, l.Dim.Render("  Detected/configured repo: "+tidy(repo)))
		}
		body = append(body, l.Dim.Render("  New repo visibility: "+vis+" (press p to toggle)"))
		body = append(body, "")
		no := l.Selected.Bold(true)
		btns := m.filled(l.Waits).Bold(true).Render(" e ") + " Existing repo   " +
			no.Render(" o ") + " Create new repo   " + no.Render(" p ") + " Visibility   " + no.Render(" Esc ") + " Back"
		body = append(body, btns)
		return m.callout("Send file via GitHub", body, true)
	}

	if ps.CanNative {
		body = append(body, l.Dim.Render("Actum native: HPKE-sealed chunks through relay (<= 25 MiB)."))
	} else {
		body = append(body, l.Waits.Render("Exceeds 25 MiB native relay limit — use GitHub Shared Space."))
	}
	body = append(body, l.Dim.Render("GitHub repo: client-side AES-256-GCM encrypted chunks (up to 500 MiB)."))
	if !ps.HasWarning {
		state := "off"
		if ui.remember {
			state = "on"
		}
		body = append(body, l.Dim.Render("Remember for this conversation: "+state+" (r to toggle)"))
	}
	body = append(body, "")

	no := l.Selected.Bold(true)
	nativeBtn := m.filled(l.Waits).Bold(true).Render(" n ") + " Actum native"
	if !ps.CanNative {
		nativeBtn = l.Dim.Render(" n  Actum native (>25 MiB)")
	}
	btns := nativeBtn + "   " + no.Render(" g ") + " GitHub repo   " + no.Render(" c ") + " Cancel"
	body = append(body, btns)
	return m.callout("Send file — choose transport", body, true)
}

func renderAttachmentLines(atts []files.FileRef, tw int, l look.Look) []string {
	var out []string
	for _, a := range atts {
		shortHash := a.SHA256
		if len(shortHash) > 12 {
			shortHash = shortHash[:12]
		}
		via := "local"
		switch a.Transport {
		case "relay":
			via = "Actum native — downloads on allow"
		case "blob":
			via = tidy(a.StoreHint) + " encrypted — downloads on allow"
		}
		line := fmt.Sprintf("[file] %s (%s, %s, sha256:%s) [%s]", tidy(a.Name), tidy(a.MediaType), formatSize(a.Size), shortHash, via)
		for _, ln := range wrap([]string{line}, tw) {
			out = append(out, l.Accent.Render(ln))
		}
		if a.Tier == files.TierWarning && a.Warning != "" {
			for _, wl := range wrap([]string{"[warning] " + tidy(a.Warning)}, tw) {
				out = append(out, l.Waits.Bold(true).Render(wl))
			}
		}
	}
	return out
}
