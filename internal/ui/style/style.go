// Package style holds the colours and text helpers shared by the picker and
// the F1 menu. Every colour pairs with a symbol or a word, so the screens
// read the same without colour.
package style

import (
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// Theme is the set of styles for one output. The zero value is not usable;
// make one with For or New.
type Theme struct {
	Title    lipgloss.Style // screen title
	Strong   lipgloss.Style // emphasised text such as a box title
	Muted    lipgloss.Style // secondary text and column headings
	Accent   lipgloss.Style // keys and the filter prompt
	Added    lipgloss.Style
	Removed  lipgloss.Style
	Changed  lipgloss.Style
	Warn     lipgloss.Style // warnings and errors, after a "!"
	OK       lipgloss.Style
	Selected lipgloss.Style // the selected row
	// Colour is false when the output has no colours; the selected row then
	// needs no padding to fill its background.
	Colour bool
}

type pair struct{ light, dark string }

func (p pair) color() lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: p.light, Dark: p.dark}
}

// The colours have moderate contrast against both light and dark
// backgrounds.
var (
	cAccent  = pair{"#0b6e99", "#6cb6e6"}
	cMuted   = pair{"#5b6470", "#98a1ad"}
	cAdded   = pair{"#17783a", "#6fcf8f"}
	cRemoved = pair{"#a8322d", "#f08a84"}
	cChanged = pair{"#8a5a00", "#e3b341"}
	cWarn    = pair{"#8a5a00", "#f0b840"}
	cSelFg   = pair{"#0b1f33", "#f3f4f6"}
	cSelBg   = pair{"#cfe3f5", "#2f4358"}
)

// New makes a theme for a colour profile and a background.
func New(profile termenv.Profile, dark bool) *Theme {
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(profile)
	r.SetHasDarkBackground(dark)
	fg := func(p pair) lipgloss.Style { return r.NewStyle().Foreground(p.color()) }
	return &Theme{
		Colour:   profile != termenv.Ascii,
		Title:    fg(cAccent).Bold(true),
		Strong:   r.NewStyle().Bold(true),
		Muted:    fg(cMuted),
		Accent:   fg(cAccent).Bold(true),
		Added:    fg(cAdded),
		Removed:  fg(cRemoved),
		Changed:  fg(cChanged),
		Warn:     fg(cWarn).Bold(true),
		OK:       fg(cAdded),
		Selected: r.NewStyle().Foreground(cSelFg.color()).Background(cSelBg.color()).Bold(true),
	}
}

// For makes the theme for output w. Colours are off when w isn't a terminal
// or NO_COLOR is set. The background is read from COLORFGBG and assumed
// dark otherwise; the terminal is never queried, because the query can stall
// inside a tmux popup.
func For(w io.Writer) *Theme {
	r := lipgloss.NewRenderer(w)
	return New(r.ColorProfile(), darkBackground(os.Getenv("COLORFGBG")))
}

// darkBackground reads the background colour index from a COLORFGBG value
// such as "15;0".
func darkBackground(v string) bool {
	i := strings.LastIndex(v, ";")
	if i < 0 {
		return true
	}
	n, err := strconv.Atoi(v[i+1:])
	if err != nil {
		return true
	}
	return n < 7 || n == 8
}

// Width is the display width of s.
func Width(s string) int { return ansi.StringWidth(s) }

// Truncate cuts s to w columns and ends it with an ellipsis when it was
// longer.
func Truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// TruncateLeft cuts the start of s, which suits paths whose end matters
// most.
func TruncateLeft(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if Width(s) <= w {
		return s
	}
	return "…" + ansi.TruncateLeft(s, Width(s)-w+1, "")
}

// Pad fills s with spaces on the right up to w columns, after truncating it
// when it is longer.
func Pad(s string, w int) string {
	s = Truncate(s, w)
	if n := w - Width(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// Tilde replaces a leading home folder with "~".
func Tilde(path, home string) string {
	home = strings.TrimRight(home, "/")
	if home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+"/") {
		return "~" + path[len(home):]
	}
	return path
}

// Fill pads the selected row s to w columns when the theme has colours, so
// that its background fills the line.
func (t *Theme) Fill(s string, w int) string {
	if !t.Colour {
		return strings.TrimRight(s, " ")
	}
	return t.Selected.Render(Pad(s, w))
}

// Fit cuts every line of s to w columns.
func Fit(s string, w int) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = Truncate(l, w)
	}
	return strings.Join(lines, "\n")
}
