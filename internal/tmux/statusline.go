package tmux

import (
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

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
// A box without a title shows its short ID.
func Title(b *box.Box) string {
	if t := box.DisplayTitle(b.Title); t != "" {
		return t
	}
	if len(b.ID) > 8 {
		return b.ID[:8]
	}
	return b.ID
}

// EscapeText doubles `#` for text that tmux formats.
func EscapeText(s string) string { return escape(s) }

func escape(s string) string { return strings.ReplaceAll(s, "#", "##") }
