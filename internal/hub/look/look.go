// Package look is how Actum looks in a terminal: colors, the Dialogue mark and a few shapes. Every width is in cells;
// what is too long is cut, never wrapped. A text of someone else goes through Clean first.
package look

import (
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

// Look holds the styles. Amber (Waits) means pending human approval and nothing else, plus the Dialogue mark's second chevron.
type Look struct {
	Bold, Dim, Faint, Accent, Good, Bad, Waits, Selected lipgloss.Style

	line  lipgloss.Style
	mark  lipgloss.Style
	color bool
}

// New is the look with or without color, on a dark or a light background. Without color only bold and underline
// are left.
func New(color, dark bool) Look {
	pick := func(onDark, onLight string) lipgloss.Style {
		s := lipgloss.NewStyle()
		switch {
		case !color:
			return s
		case dark:
			return s.Foreground(lipgloss.Color(onDark))
		}
		return s.Foreground(lipgloss.Color(onLight))
	}
	l := Look{
		Bold:     lipgloss.NewStyle().Bold(true),
		Dim:      pick("#9ca3bf", "#545b7a"),
		Faint:    pick("#636a87", "#686f91"),
		Accent:   pick("#7c93f5", "#3b4ba8"),
		Good:     pick("#4fb286", "#1c7450"),
		Bad:      pick("#ff7a88", "#b3263a"),
		Waits:    pick("#f5a524", "#9a5b00"),
		Selected: lipgloss.NewStyle(),
		line:     pick("#2e3454", "#cdd3e6"),
		mark:     pick("#f7f8fc", "#1b1f3b"),
		color:    color,
	}
	if color {
		bg := "#1b1f3b"
		if !dark {
			bg = "#e8ecf8"
		}
		l.Selected = l.Selected.Background(lipgloss.Color(bg))
	}
	return l
}

// Of gives the look for w and the way to print on it; ok is false when w is not a terminal that takes styles,
// and then w gets plain text. It asks the terminal whether it is dark, and takes dark when it does not say (Lip
// Gloss waits 2 seconds at most). A variable so that a test can give a terminal.
var Of = func(w io.Writer) (l Look, print func(string), ok bool) {
	f, isFile := w.(*os.File)
	if !isFile || !term.IsTerminal(f.Fd()) || !escapesOn(f.Fd()) {
		return Look{}, nil, false
	}
	color := os.Getenv("NO_COLOR") == ""
	// asking sets the terminal to raw mode, and the system stops a background job that does that
	dark := !color || !foreground(os.Stdin.Fd()) || lipgloss.HasDarkBackground(os.Stdin, f)
	// lipgloss.Fprint brings the colors down to what the terminal has
	return New(color, dark), func(s string) { _, _ = lipgloss.Fprint(f, s) }, true
}

// two rows of dots for each line of text; o is the upper-left chevron (>), x the amber lower-right chevron (<)
var bitmap = [8]string{
	"..oo..........",
	"...oo.........",
	"....oo....xx..",
	"....oo...xx...",
	"...oo...xx....",
	"..oo....xx....",
	".........xx...",
	"..........xx..",
}

// Logo is the Dialogue block logo: 4 lines of 14 cells.
func (l Look) Logo() []string {
	out := make([]string, 4)
	for i := range out {
		top, bottom := bitmap[2*i], bitmap[2*i+1]
		for c := range top {
			cell := "█"
			switch a, b := top[c] != '.', bottom[c] != '.'; {
			case !a && !b:
				out[i] += " "
				continue
			case !b:
				cell = "▀"
			case !a:
				cell = "▄"
			}
			style := l.mark
			if top[c] == 'x' || bottom[c] == 'x' {
				style = l.Waits
			}
			out[i] += style.Render(cell)
		}
	}
	return out
}

// Mark is the Dialogue logo on one line.
func (l Look) Mark() string {
	return l.mark.Bold(true).Render("❯") + l.Waits.Bold(true).Render("❮") + " " + l.Bold.Render("Actum")
}

// Cut ends a text that is wider than width with an ellipsis.
func Cut(s string, width int) string { return ansi.Truncate(s, max(width, 0), "…") }

// fit is s in exactly width cells.
func fit(s string, width int) string {
	s = Cut(s, width)
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

// Rule is a line across, with a title at its start and a tail at its end.
func (l Look) Rule(width int, title, tail string) string {
	if tail != "" {
		tail = " " + Cut(tail, width-2)
	}
	if title != "" {
		title = Cut(title, width-ansi.StringWidth(tail)-1) + " "
	}
	dashes := max(width-ansi.StringWidth(title)-ansi.StringWidth(tail), 0)
	return l.Bold.Render(title) + l.line.Render(strings.Repeat("─", dashes)) + l.Dim.Render(tail)
}

// Hairline draws a full-width muted horizontal rule with optional right-aligned embedded metadata
// (e.g. "────────── 4 of 60 this hour ──"). Always exactly width cells wide.
func (l Look) Hairline(width int, meta string) string {
	if width <= 0 {
		return ""
	}
	if meta == "" || width < 8 {
		return l.line.Render(strings.Repeat("─", width))
	}
	const capW = 2
	// Reserve at least 1 leading dash + " " + meta + " " + 2 trailing dashes = 5 + metaW.
	meta = Cut(meta, width-capW-3)
	metaW := ansi.StringWidth(meta)
	left := max(0, width-metaW-2-capW)
	return l.line.Render(strings.Repeat("─", left)) + " " + l.Dim.Render(meta) + " " + l.line.Render(strings.Repeat("─", capW))
}

var spinFrames = []string{"·", "✢", "✳", "✶", "✻", "✽"}

// Spin returns a calm single-character progress glyph for frame; falls back to "…" when color is off.
func (l Look) Spin(frame int) string {
	if !l.color {
		return "…"
	}
	if frame < 0 {
		frame = -frame
	}
	return l.Accent.Render(spinFrames[frame%len(spinFrames)])
}

// Dot shows a session's status: working, idle, or else away.
func (l Look) Dot(status string) string {
	switch status {
	case "working":
		return l.Good.Render("●")
	case "idle":
		return l.Faint.Render("○")
	}
	return l.Faint.Render("·")
}

// Wire joins two sessions: "wait" waits for you, "live" is the chosen or busy one, anything else is quiet.
func (l Look) Wire(width int, kind string) string {
	style := l.Faint
	switch kind {
	case "wait":
		style = l.Waits
	case "live":
		style = l.Accent
	}
	return style.Render(strings.Repeat("╌", width))
}

// Keys is the line of key hints; each pair is a key and what it does. When width is tight, lower-priority hints drop
// cleanly instead of slicing a shortcut mid-word, while trailing "?" and "q" hints stay pinned if they fit.
func (l Look) Keys(width int, pairs ...[2]string) string {
	if width <= 0 || len(pairs) == 0 {
		return strings.Repeat(" ", max(width, 0))
	}
	render := func(p [2]string) (string, int) {
		s := l.Bold.Render(p[0])
		if p[1] != "" {
			s += l.Dim.Render(" " + p[1])
		}
		return s, ansi.StringWidth(s)
	}
	hints := make([]string, len(pairs))
	widths := make([]int, len(pairs))
	total := 0
	for i, p := range pairs {
		hints[i], widths[i] = render(p)
		if i > 0 {
			total += 2
		}
		total += widths[i]
	}
	if total <= width {
		joined := strings.Join(hints, "  ")
		return joined + strings.Repeat(" ", width-total)
	}

	// Pin trailing "?" and "q" hints so navigation/exit stay reachable when narrowing.
	split := len(pairs)
	for split > 0 && (pairs[split-1][0] == "q" || pairs[split-1][0] == "?") {
		split--
	}
	var tail []string
	tailW := 0
	for i := split; i < len(pairs); i++ {
		add := widths[i]
		if len(tail) > 0 {
			add += 2
		}
		if tailW+add <= width {
			tail = append(tail, hints[i])
			tailW += add
		}
	}
	budget := width
	if len(tail) > 0 {
		budget = width - tailW - 2
	}
	var head []string
	headW := 0
	for i := 0; i < split; i++ {
		add := widths[i]
		if len(head) > 0 {
			add += 2
		}
		if headW+add > budget {
			break
		}
		head = append(head, hints[i])
		headW += add
	}
	chosen := append(head, tail...)
	if len(chosen) == 0 {
		return fit(hints[0], width)
	}
	joined := strings.Join(chosen, "  ")
	used := ansi.StringWidth(joined)
	return joined + strings.Repeat(" ", max(width-used, 0))
}

// Box puts lines in a frame with a title; amber when it waits for you.
func (l Look) Box(width int, title string, lines []string, waits bool) string {
	edge := l.Accent
	if waits {
		edge = l.Waits
	}
	title = Cut(title, width-5)
	out := []string{edge.Render("╭─ ") + edge.Bold(true).Render(title+" ") + edge.Render(strings.Repeat("─", max(width-5-ansi.StringWidth(title), 0))+"╮")}
	side := edge.Render("│")
	for _, line := range lines {
		out = append(out, side+"  "+fit(line, width-4)+side)
	}
	return strings.Join(append(out, edge.Render("╰"+strings.Repeat("─", max(width-2, 0))+"╯")), "\n")
}

// Callout draws a left-accented callout with a titled top rule; amber when it waits for you.
func (l Look) Callout(width int, title string, lines []string, waits bool) string {
	edge := l.Accent
	if waits {
		edge = l.Waits
	}
	title = Cut(title, width-4)
	dashes := max(width-3-ansi.StringWidth(title), 0)
	out := []string{edge.Render("┃ ") + edge.Bold(true).Render(title+" ") + l.line.Render(strings.Repeat("─", dashes))}
	rail := edge.Render("┃")
	for _, line := range lines {
		out = append(out, rail+" "+fit(line, width-2))
	}
	return strings.Join(out, "\n")
}
