package picker

import (
	"fmt"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/ui/style"
)

const (
	defaultWidth  = 80
	defaultHeight = 24
	indent        = "  "
	margins       = 2 * len(indent)
	gap           = "  "
	whenW         = 8
	idW           = 8
	minTitleW     = 20
	headerLines   = 4 // title, scope, filter and a blank line
	footerLines   = 2 // a blank line and the key help
)

// visibleIn is Visible for another view.
func (m *Model) visibleIn(v View) []Item {
	saved := m.view
	m.view = v
	defer func() { m.view = saved }()
	return m.Visible()
}

func (m *Model) scopeName() string {
	for _, it := range m.items {
		if it.RepoID == m.opts.ThisRepo && it.Repo != "" {
			return it.Repo
		}
	}
	parts := strings.Split(m.opts.ThisRepo, "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (m *Model) size() (int, int) {
	w, h := m.width, m.height
	if w <= 0 {
		w = defaultWidth
	}
	if h <= 0 {
		h = defaultHeight
	}
	return w, h
}

// columns are the widths of the optional columns; a width of 0 hides the
// column.
type columns struct{ title, repo, folder, harness int }

func (m *Model) columns(vis []Item, w int) columns {
	var c columns
	for _, it := range vis {
		c.repo = max(c.repo, style.Width(it.Repo))
		c.folder = max(c.folder, style.Width(style.Tilde(it.Folder, m.opts.Home)))
		c.harness = max(c.harness, style.Width(it.Harness))
	}
	c.repo = max(len("REPO"), min(c.repo, 20))
	c.folder = max(len("FOLDER"), min(c.folder, 28))
	c.harness = max(len("HARNESS"), min(c.harness, 10))
	titleNat := len("TITLE")
	for _, it := range vis {
		titleNat = max(titleNat, style.Width(it.Title))
	}
	// Marker, when, id and the gap after each column.
	fixed := margins + 2 + whenW + len(gap) + idW + len(gap)
	rest := func() int {
		r := w - fixed
		for _, x := range []int{c.repo, c.folder, c.harness} {
			if x > 0 {
				r -= x + len(gap)
			}
		}
		return r
	}
	for _, drop := range []*int{&c.harness, &c.folder, &c.repo} {
		if rest() >= min(titleNat, minTitleW) {
			break
		}
		*drop = 0
	}
	c.title = max(5, min(titleNat, rest()))
	return c
}

// View implements tea.Model.
func (m *Model) View() string {
	if m.done {
		return ""
	}
	t := m.theme
	w, h := m.size()
	vis := m.Visible()

	title := m.opts.Prompt
	if title == "" {
		title = "Boxes"
	}
	lines := []string{indent + t.Title.Render(title)}

	scope := "all boxes"
	hint := ""
	if m.opts.ThisRepo != "" {
		if m.view == ThisRepo {
			scope = "this repo: " + m.scopeName()
			hint = fmt.Sprintf("Tab: all boxes (%d)", len(m.visibleIn(AllBoxes)))
		} else {
			hint = fmt.Sprintf("Tab: this repo (%d)", len(m.visibleIn(ThisRepo)))
		}
	}
	scopeLine := indent + t.Muted.Render("Scope  ") + t.Strong.Render(scope) + t.Muted.Render(" · "+plural(len(vis), "box", "boxes"))
	if hint != "" {
		scopeLine += t.Muted.Render("   ") + t.Accent.Render(hint)
	}
	lines = append(lines, scopeLine)

	filter := t.Muted.Render("type to filter")
	if m.query != "" {
		filter = m.query
	}
	lines = append(lines, indent+t.Muted.Render("Filter ")+t.Accent.Render("▸ ")+filter+"_", "")

	avail := max(1, h-len(lines)-footerLines)
	shown := ""
	if len(vis) == 0 {
		lines = append(lines, m.emptyLines(w)...)
	} else {
		cols := m.columns(vis, w)
		lines = append(lines, m.heading(cols))
		avail--
		end := m.window(vis, avail)
		for i := m.top; i < end; i++ {
			lines = append(lines, m.itemLines(vis[i], i == m.cursor, cols, w)...)
		}
		if m.top > 0 || end < len(vis) {
			shown = fmt.Sprintf("%d–%d of %d", m.top+1, end, len(vis))
		}
	}

	lines = append(lines, "", m.keyHelp(w, shown))
	return style.Fit(strings.Join(lines, "\n"), w) + "\n"
}

// window sets m.top so that the cursor row is visible within avail lines and
// returns the index after the last visible item.
func (m *Model) window(vis []Item, avail int) int {
	height := func(i int) int {
		if vis[i].Snippet != "" {
			return 2
		}
		return 1
	}
	m.top = min(m.top, max(0, len(vis)-1))
	if m.cursor < m.top {
		m.top = m.cursor
	}
	for {
		used := 0
		for i := m.top; i <= m.cursor && i < len(vis); i++ {
			used += height(i)
		}
		if used <= avail || m.top >= m.cursor {
			break
		}
		m.top++
	}
	used, end := 0, m.top
	for end < len(vis) && used+height(end) <= avail {
		used += height(end)
		end++
	}
	return max(end, min(m.top+1, len(vis)))
}

func (m *Model) emptyLines(w int) []string {
	t := m.theme
	var msg string
	switch {
	case len(m.items) == 0:
		msg = "There are no boxes yet."
	case m.query != "":
		msg = fmt.Sprintf("No box matches %q.", m.query)
		if m.opts.ThisRepo != "" && m.view == ThisRepo {
			if n := len(m.visibleIn(AllBoxes)); n > 0 {
				msg += fmt.Sprintf(" %s in all boxes: press Tab.", plural(n, "match", "matches"))
			}
		}
	case m.opts.ThisRepo != "" && m.view == ThisRepo:
		msg = fmt.Sprintf("There are no boxes in this repo. Press Tab to see all %d boxes.", len(m.visibleIn(AllBoxes)))
	default:
		msg = "There are no boxes."
	}
	return []string{indent + t.Muted.Render(style.Truncate(msg, w-margins))}
}

func (m *Model) heading(c columns) string {
	var sb strings.Builder
	sb.WriteString("  " + style.Pad("WHEN", whenW) + gap + style.Pad("ID", idW) + gap + style.Pad("TITLE", c.title))
	if c.repo > 0 {
		sb.WriteString(gap + style.Pad("REPO", c.repo))
	}
	if c.folder > 0 {
		sb.WriteString(gap + style.Pad("FOLDER", c.folder))
	}
	if c.harness > 0 {
		sb.WriteString(gap + style.Pad("HARNESS", c.harness))
	}
	return indent + m.theme.Muted.Render(strings.TrimRight(sb.String(), " "))
}

func (m *Model) itemLines(it Item, selected bool, c columns, w int) []string {
	t := m.theme
	when := it.When
	if it.Running {
		when = "● " + it.When
	}
	plain := style.Pad(when, whenW)
	build := func(whenCell string) string {
		var sb strings.Builder
		sb.WriteString(whenCell + gap + style.Pad(it.Short, idW) + gap + style.Pad(it.Title, c.title))
		if c.repo > 0 {
			sb.WriteString(gap + style.Pad(it.Repo, c.repo))
		}
		if c.folder > 0 {
			sb.WriteString(gap + style.Pad(style.TruncateLeft(style.Tilde(it.Folder, m.opts.Home), c.folder), c.folder))
		}
		if c.harness > 0 {
			sb.WriteString(gap + style.Pad(it.Harness, c.harness))
		}
		return sb.String()
	}
	var line string
	if selected {
		line = indent + t.Fill("▸ "+build(plain), w-margins)
	} else {
		cell := plain
		if it.Running {
			if it.When == "busy" {
				cell = t.Added.Render(plain)
			} else {
				cell = t.Strong.Render(plain)
			}
		}
		line = strings.TrimRight(indent+"  "+build(cell), " ")
	}
	out := []string{line}
	if it.Snippet != "" {
		out = append(out, indent+t.Muted.Render(style.Truncate("    ↳ "+it.Snippet, w-margins)))
	}
	return out
}

func (m *Model) keyHelp(w int, shown string) string {
	t := m.theme
	type kv struct{ k, v string }
	keys := []kv{{"↑ ↓", "move"}, {"Enter", "choose"}}
	if m.opts.ThisRepo != "" {
		keys = append(keys, kv{"Tab", "scope"})
	}
	keys = append(keys, kv{"Esc", "cancel"})
	var parts []string
	for _, x := range keys {
		parts = append(parts, t.Accent.Render(x.k)+" "+t.Muted.Render(x.v))
	}
	line := strings.Join(parts, t.Muted.Render("  ·  "))
	if style.Width(line) > w-margins {
		line = strings.Join(parts, "  ")
	}
	if shown != "" {
		line += t.Muted.Render("   " + shown)
	}
	return indent + line
}
