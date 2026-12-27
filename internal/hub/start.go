package hub

// What `actum hub` prints in a terminal (the mockup's "What commands print"). Elsewhere it prints plain lines.

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/toxice/actum/internal/hub/look"
)

// screenWidth returns the terminal width for w, falling back to 80 when unavailable.
// Variable so tests can verify dynamic width behavior.
var screenWidth = func(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		if width, _, err := term.GetSize(f.Fd()); err == nil && width > 0 {
			return width
		}
	}
	return 80
}

// startScreen prints the start of a hub and opens the page. running says that another process runs the hub;
// s is what that hub says, with no agents when it did not say.
func startScreen(o Options, l look.Look, print func(string), link string, s State, running bool) {
	agents := s.Agents
	opened := o.Open && openBrowser(link) == nil
	address, _, _ := strings.Cut(link, "#")
	page, own := l.Accent.Underline(true).Render(strings.TrimSuffix(address, "/")), ""
	switch {
	case opened:
		page += l.Faint.Render("  opened in your browser")
	case !o.NoLink:
		page, own = "sign in with the link below", link // on its own line, so that it can be copied whole
	}
	width := max(40, screenWidth(o.Out))
	var names []string
	var broken strings.Builder
	for _, a := range agents {
		if a.Status != "broken" {
			names = append(names, look.Clean(a.Name))
			continue
		}
		broken.WriteString("\n  " + l.Bad.Render("✗ ") + l.Bold.Render(look.Cut(look.Clean(filepath.Base(a.File)), max(20, width-22))) + " failed to start\n")
		if len(a.Problems) > 0 { // never cut: the fix must be readable
			p := a.Problems[0]
			message := look.Clean(p.Message)
			if at := strings.Split(p.Where, ":"); len(at) >= 3 { // file:line:column
				message = "Line " + at[len(at)-2] + ": " + message
			}
			broken.WriteString("    " + message + "\n    " + l.Dim.Render("Fix: ") + look.Clean(p.Fix) + "\n")
		}
	}
	list := strings.Join(names, ", ")
	switch {
	case agents == nil:
		list = "not known"
	case list == "" && broken.Len() == 0:
		list = "none"
	case list == "":
		list = "none started"
	}

	outside, public := "Closed.", ""
	if strings.HasPrefix(s.Door, "https://") { // the door on this computer is not "outside"
		outside, public = "Open, at the address below.", look.Clean(s.Door)
	}
	out := "\n"
	if running {
		out += "  Actum hub is already running.\n\n"
	}
	logo := l.Logo()
	for i, text := range []string{
		l.Bold.Render("Actum") + " " + l.Dim.Render(o.Version),
		l.Dim.Render("Page      ") + page,
		l.Dim.Render("Outside   ") + outside,
		l.Dim.Render("Agents    ") + look.Cut(list, max(10, width-30)),
	} {
		out += "  " + logo[i] + "    " + text + "\n"
	}
	if public != "" {
		out += "\n  " + public + "\n" // on its own line, as it is long
		if !s.Checked {
			out += "  " + l.Dim.Render("A new address can take a minute to work.") + "\n"
		}
	}
	if own != "" {
		out += "\n  " + l.Accent.Underline(true).Render(own) + "\n"
	}
	if o.NoLink {
		out += "\n  The sign-in link is not shown inside an agent's session.\n  Open Actum from a terminal of your own: actum hub\n"
	}
	if o.Open && !opened {
		advice := ". Open the link manually."
		if o.NoLink {
			advice = "."
		}
		out += "\n  Couldn't open a browser" + advice + "\n"
	}
	out += broken.String()
	if running && len(o.Files) > 0 {
		out += "\n  Skipped the files you named because Actum hub is already running.\n  To add them, stop the running hub and start it with them.\n"
	}
	out += "\n  " + l.Dim.Render("Run ") + l.Bold.Render("actum setup") + l.Dim.Render(" once, then ") + l.Bold.Render("/share") +
		l.Dim.Render(" in your coding agent (or ") + l.Bold.Render("actum share --tmux <name>") + l.Dim.Render(")") + "\n  " + l.Dim.Render("to add a session.") + "\n"
	if !running {
		out += "  " + l.Faint.Render("Press Ctrl+C to stop the hub.") + "\n"
	}
	print(out)
}
