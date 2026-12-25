// Package look is how ActumHub looks in a terminal: colors, the logo and a few shapes. The colors and characters
// are those of the approved mockup. Every width is in cells; what is too long is cut, never wrapped. A text of
// someone else goes through Clean first.
package look

import (
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

// Look holds the styles. Amber (Waits) means "waits for you" and nothing else, but for the logo's stroke.
type Look struct {
	Bold, Dim, Faint, Accent, Good, Bad, Waits, Selected lipgloss.Style

	line lipgloss.Style
	logo [4]lipgloss.Style // one for each line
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
		Dim:      pick("#a1a0ab", "#5d5a6b"),
		Faint:    pick("#868593", "#6f6c7d"),
		Accent:   pick("#b07cec", "#6f2dbd"),
		Good:     pick("#4fb286", "#1c7450"),
		Bad:      pick("#ff8a94", "#b3263a"),
		Waits:    pick("#f5a524", "#8f5200"),
		Selected: lipgloss.NewStyle(),
		line:     pick("#33323e", "#d5d2de"),
		logo:     [4]lipgloss.Style{pick("#853bce", "#853bce"), pick("#a667e4", "#a667e4"), pick("#c9a3f2", "#7d4bb8"), pick("#f7f7f8", "#1b1926")},
	}
	if color {
		bg := "#24222e"
		if !dark {
			bg = "#ece7f5"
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

// two rows of dots for each line of text; o is the arrow, x the amber stroke
var bitmap = [8]string{"ooo...........", ".ooo..........", "..ooo.........", "...ooo........", "...ooo.....xx.", "..ooo.....xx..", ".ooo..xxxxx...", "ooo...xxxx...."}

// Logo is the block logo: 4 lines of 14 cells.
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
			style := l.logo[i]
			if top[c] == 'x' || bottom[c] == 'x' {
				style = l.Waits
			}
			out[i] += style.Render(cell)
		}
	}
	return out
}

// Mark is the logo on one line, for a small window.
func (l Look) Mark() string {
	return l.Accent.Bold(true).Render("❯") + l.Waits.Bold(true).Render("_") + " " + l.Bold.Render("ActumHub")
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

// Keys is the line of key hints; each pair is a key and what it does.
func (l Look) Keys(width int, pairs ...[2]string) string {
	hints := make([]string, len(pairs))
	for i, p := range pairs {
		hints[i] = l.Bold.Render(p[0]) + l.Dim.Render(" "+p[1])
	}
	return fit(strings.Join(hints, "  "), width)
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
