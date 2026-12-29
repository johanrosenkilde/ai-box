package menu

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/ui/style"
)

const (
	defaultWidth  = 80
	defaultHeight = 24
	indent        = "  "
	margins       = 2 * len(indent)
)

// helpRow is one line of the key help. The group is empty on all but the
// first row of a group.
type helpRow struct{ group, key, action string }

var fullHelp = []helpRow{
	{"Navigate", "↑ ↓  j k", "select a mount"},
	{"Mounts", "A", "add a mount"},
	{"", "D", "remove the selected mount"},
	{"", "R", "toggle read-only and read-write"},
	{"Box", "P", "choose another profile"},
	{"", "N", "set or clear the title"},
	{"", "T", "write a transcript"},
	{"Apply", "Enter", "apply staged changes and restart"},
	{"", "Esc  F1  Q", "discard staged changes and close"},
}

var compactHelp = []helpRow{
	{"Keys", "↑ ↓", "select a mount"},
	{"", "A  D  R", "add, remove, toggle read-only"},
	{"", "Enter", "apply and restart"},
	{"", "Esc", "discard and close   (? shows all keys)"},
}

type rowKind int

const (
	kindPlain rowKind = iota
	kindPrimary
	kindAdded
	kindChanged
	kindRemoved
)

// mountRow is one line of the mount table. Index is the cursor position of
// the row, or -1 for a removed mount, which can't be selected.
type mountRow struct {
	m     box.Mount
	kind  rowKind
	index int
}

// rows lists the primary folder, the staged mounts and the removed mounts.
func (m *Model) rows() []mountRow {
	orig := map[string]box.Mount{}
	for _, x := range m.b.Mounts {
		orig[x.Host] = x
	}
	rows := []mountRow{{m: m.b.Primary, kind: kindPrimary, index: 0}}
	staged := map[string]bool{}
	for i, x := range m.mounts {
		staged[x.Host] = true
		kind := kindPlain
		if o, ok := orig[x.Host]; !ok {
			kind = kindAdded
		} else if o.Mode != x.Mode {
			kind = kindChanged
		}
		rows = append(rows, mountRow{m: x, kind: kind, index: i + 1})
	}
	for _, x := range m.b.Mounts {
		if !staged[x.Host] {
			rows = append(rows, mountRow{m: x, kind: kindRemoved, index: -1})
		}
	}
	return rows
}

// changeCount is the number of staged changes: added, removed and changed
// mounts, and a new profile.
func (m *Model) changeCount() int {
	n := 0
	for _, r := range m.rows() {
		if r.kind >= kindAdded {
			n++
		}
	}
	if m.profile != m.b.Profile {
		n++
	}
	return n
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

// View implements tea.Model.
func (m *Model) View() string {
	w, h := m.size()
	lines := append(m.header(w), "")
	if m.helpPage {
		lines = append(lines, m.helpLines(fullHelp)...)
		lines = append(lines, "", indent+m.theme.Muted.Render("Esc or ? goes back"))
		return style.Fit(strings.Join(lines, "\n"), w) + "\n"
	}

	panel := m.panel(w)
	status := m.statusLines(w)
	var help []string
	if m.mode == modeList {
		help = m.helpLines(fullHelp)
	}
	// Two lines for the table heading, and a blank line and the message.
	need := func(help []string) int {
		n := len(lines) + 2 + len(panel) + 2 + len(status)
		if len(help) > 0 {
			n += 1 + len(help)
		}
		return n
	}
	if m.mode == modeList && need(help)+len(m.rows()) > h {
		help = m.helpLines(compactHelp)
	}
	lines = append(lines, m.mountTable(w, h-need(help))...)
	lines = append(lines, panel...)
	lines = append(lines, "", m.messageLine(w))
	lines = append(lines, status...)
	if len(help) > 0 {
		lines = append(lines, "")
		lines = append(lines, help...)
	}
	return style.Fit(strings.Join(lines, "\n"), w) + "\n"
}

func (m *Model) header(w int) []string {
	t := m.theme
	id := "box " + shortID(m.b.ID)
	l1 := indent + t.Title.Render("ai-box menu")
	if gap := w - margins - style.Width("ai-box menu") - len(id); gap > 0 {
		l1 += strings.Repeat(" ", gap) + t.Muted.Render(id)
	}
	l2 := t.Muted.Render("(no title yet)")
	if title := box.DisplayTitle(m.b.Title); title != "" {
		l2 = t.Strong.Render(style.Truncate(title, w-margins))
	}
	l3 := t.Muted.Render("profile ") + m.profile
	if m.profile != m.b.Profile {
		l3 = t.Muted.Render("profile ") + t.Changed.Render(m.b.Profile+" → "+m.profile+"  ~ changed")
	}
	if m.b.Repo != nil {
		l3 += t.Muted.Render("   repo ") + m.b.Repo.Short()
	}
	return []string{l1, indent + l2, indent + l3}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// tableCols are the column widths of the mount table.
type tableCols struct{ host, box int }

const (
	accessW = 6
	noteW   = 8
	gap     = "  "
)

// mountTable renders the mount section in at most limit lines, scrolling
// around the cursor when there are more rows.
func (m *Model) mountTable(w, limit int) []string {
	t := m.theme
	rows := m.rows()
	// The marker and the change symbol take four columns, and three gaps
	// separate the other four columns.
	avail := max(12, w-len(indent)-4-accessW-noteW-3*len(gap))
	hostNat, boxNat := len("HOST"), len("BOX PATH")
	hosts := make([]string, len(rows))
	for i, r := range rows {
		hosts[i] = style.Tilde(r.m.Host, m.env.Home)
		hostNat = max(hostNat, style.Width(hosts[i]))
		boxNat = max(boxNat, style.Width(r.m.Box))
	}
	var c tableCols
	c.box = min(boxNat, avail*35/100)
	c.host = min(hostNat, avail-c.box)
	c.box = min(boxNat, avail-c.host)

	out := []string{
		indent + t.Muted.Render("MOUNTS"),
		indent + t.Muted.Render("    "+style.Pad("HOST", c.host)+gap+style.Pad("BOX PATH", c.box)+gap+"ACCESS"),
	}
	limit -= len(out)
	start, end := 0, len(rows)
	if limit < len(rows) {
		limit = max(limit, 3)
		start = max(0, min(m.cursor-limit/2, len(rows)-limit))
		end = min(len(rows), start+limit)
	}
	for i := start; i < end; i++ {
		out = append(out, m.mountLine(rows[i], hosts[i], c, w))
	}
	if start > 0 || end < len(rows) {
		out[len(out)-1] = indent + t.Muted.Render(fmt.Sprintf("    … %d of %d rows shown, ↑ ↓ scrolls", end-start, len(rows)))
	}
	return out
}

func (m *Model) mountLine(r mountRow, host string, c tableCols, w int) string {
	t := m.theme
	sym, note := " ", ""
	paint := func(s string) string { return s }
	use := func(st lipgloss.Style) func(string) string { return func(s string) string { return st.Render(s) } }
	switch r.kind {
	case kindPrimary:
		note, paint = "primary", use(t.Muted)
	case kindAdded:
		sym, note, paint = "+", "added", use(t.Added)
	case kindChanged:
		sym, note, paint = "~", "changed", use(t.Changed)
	case kindRemoved:
		sym, note, paint = "−", "removed", use(t.Removed)
	}
	hostCell := style.Pad(style.TruncateLeft(host, c.host), c.host)
	boxCell := style.Pad(style.TruncateLeft(r.m.Box, c.box), c.box)
	access := r.m.Mode
	if note != "" {
		access = style.Pad(access, accessW)
	}

	if m.mode == modeList && r.index == m.cursor {
		row := "▸ " + sym + " " + hostCell + gap + boxCell + gap + access
		if note != "" {
			row += gap + note
		}
		return indent + t.Fill(row, w-margins)
	}
	if r.kind == kindRemoved {
		return indent + "  " + paint(sym+" "+hostCell+gap+boxCell+gap+access+gap+note)
	}
	line := indent + "  " + paint(sym) + " " + hostCell + gap + boxCell + gap + access
	if note != "" {
		line += gap + paint(note)
	}
	return line
}

// panel is the input area of the add, title and profile modes.
func (m *Model) panel(w int) []string {
	t := m.theme
	switch m.mode {
	case modeAdd:
		return []string{"",
			indent + t.Accent.Render("Add mount ▸ ") + string(m.input) + "_",
			indent + t.Muted.Render("Tab completes · end with :rw for read-write · Enter adds · Esc cancels")}
	case modeTitle:
		return []string{"",
			indent + t.Accent.Render("Title ▸ ") + string(m.input) + "_",
			indent + t.Muted.Render("An empty title clears it · Enter saves · Esc cancels")}
	case modeStealthWarn:
		dest := ""
		if m.env.TranscriptDest != nil {
			dest = m.env.TranscriptDest()
		}
		return []string{"",
			indent + t.Warn.Render("! This is a stealth box. A transcript leaves a trace on the host."),
			indent + "The conversation will be written to this file, and stays there",
			indent + "after the box ends:",
			indent + "  " + t.Strong.Render(style.TruncateLeft(dest, max(10, w-margins-2))),
			indent + t.Muted.Render("y writes the transcript · Esc cancels")}
	case modeProfile:
		out := []string{"", indent + t.Accent.Render("Profile")}
		for i, p := range m.env.Profiles {
			if i == m.profIdx {
				out = append(out, indent+t.Fill("▸ "+p, w-margins))
			} else {
				out = append(out, indent+"  "+p)
			}
		}
		return append(out, indent+t.Muted.Render("↑ ↓ choose · Enter selects · Esc goes back"))
	}
	return nil
}

// messageLine is always one line, so that the layout doesn't jump.
func (m *Model) messageLine(w int) string {
	if m.msg == "" {
		return ""
	}
	text := style.Truncate(m.msg, w-margins-2)
	if m.msgErr {
		return indent + m.theme.Warn.Render("! "+text)
	}
	return indent + m.theme.OK.Render("› ") + text
}

func (m *Model) statusLines(w int) []string {
	t := m.theme
	n := m.changeCount()
	if n == 0 {
		return []string{indent + t.Muted.Render("No changes staged")}
	}
	word := "changes"
	if n == 1 {
		word = "change"
	}
	return []string{
		indent + t.Accent.Render(fmt.Sprintf("%d %s staged — Enter to apply and restart", n, word)),
		indent + t.Warn.Render(style.Truncate("! Restarting loses packages installed in the box and files in /tmp.", w-margins)),
	}
}

// helpLines renders help rows as an aligned table of group, key and action.
func (m *Model) helpLines(rows []helpRow) []string {
	t := m.theme
	gw, kw := 0, 0
	for _, r := range rows {
		gw = max(gw, style.Width(r.group))
		kw = max(kw, style.Width(r.key))
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, indent+t.Muted.Render(style.Pad(r.group, gw))+gap+t.Accent.Render(style.Pad(r.key, kw))+gap+r.action)
	}
	return out
}
