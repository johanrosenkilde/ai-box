package tmux

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

const maxTitle = 60

// StatusLine is the text of the status bar: the title, the primary folder's
// name, the profile and the harness state. `#` is doubled, so that tmux
// doesn't read a title as a style.
func StatusLine(b *box.Box, state string) string {
	parts := []string{Title(b), filepath.Base(b.Primary.Host), b.Profile}
	if state != "" {
		parts = append(parts, state)
	}
	return escape(strings.Join(parts, " | "))
}

// Title is the box title as shown in the status bar and the window title.
func Title(b *box.Box) string {
	t := strings.Join(strings.Fields(b.Title), " ")
	if t == "" {
		return "(no title yet)"
	}
	if utf8.RuneCountInString(t) > maxTitle {
		r := []rune(t)
		t = string(r[:maxTitle-1]) + "…"
	}
	return t
}

// EscapeText doubles `#` for text that tmux formats.
func EscapeText(s string) string { return escape(s) }

func escape(s string) string { return strings.ReplaceAll(s, "#", "##") }
