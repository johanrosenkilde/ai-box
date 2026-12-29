// Package transcribe writes the conversation of a box as Markdown.
package transcribe

import (
	"fmt"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// Markdown renders the box's conversation, which the adapter reads from s.
func Markdown(a harness.Adapter, b *box.Box, s harness.Session) (string, error) {
	var sb strings.Builder
	title := b.Title
	if title == "" {
		title = "Untitled box"
	}
	fmt.Fprintf(&sb, "# %s\n\n", oneLine(title))
	fmt.Fprintf(&sb, "- Box: %s\n", b.ID)
	if b.Repo != nil {
		fmt.Fprintf(&sb, "- Repo: %s\n", b.Repo.ID)
	}
	if !b.Blank {
		fmt.Fprintf(&sb, "- Folder: %s\n", b.Primary.Host)
	}
	fmt.Fprintf(&sb, "- Harness: %s\n", b.Harness)
	fmt.Fprintf(&sb, "- Created: %s\n", b.CreatedAt.UTC().Format("2006-01-02 15:04"))
	for m, err := range a.Messages(s) {
		if err != nil {
			return "", err
		}
		when := ""
		if !m.Time.IsZero() {
			when = " (" + m.Time.UTC().Format("2006-01-02 15:04") + ")"
		}
		switch m.Role {
		case "tool":
			fmt.Fprintf(&sb, "\n*Tool%s:* `%s`\n", when, oneLine(m.Text))
		case "user":
			fmt.Fprintf(&sb, "\n## User%s\n\n%s\n", when, strings.TrimSpace(m.Text))
		case "assistant":
			fmt.Fprintf(&sb, "\n## Assistant%s\n\n%s\n", when, strings.TrimSpace(m.Text))
		default:
			fmt.Fprintf(&sb, "\n## %s%s\n\n%s\n", m.Role, when, strings.TrimSpace(m.Text))
		}
	}
	return sb.String(), nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// FileName is the default file name of a transcript: transcript-<title>-<short
// id>.md, with the title reduced to safe characters.
func FileName(b *box.Box, shortID string) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(b.Title) {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			sb.WriteRune(r)
			dash = false
		} else if !dash && sb.Len() > 0 {
			sb.WriteByte('-')
			dash = true
		}
	}
	t := strings.Trim(sb.String(), "-")
	if len(t) > 40 {
		t = strings.Trim(t[:40], "-")
	}
	if t == "" {
		return "transcript-" + shortID + ".md"
	}
	return "transcript-" + t + "-" + shortID + ".md"
}
