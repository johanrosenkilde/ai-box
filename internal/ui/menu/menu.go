// Package menu is the F1 menu that runs in a tmux popup. It changes the
// mounts, the profile and the title of a running box and asks the launcher to
// restart the container.
package menu

import (
	"fmt"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/ui/lineedit"
)

// Change is what the user staged: the full list of extra mounts, and a new
// profile name when it differs from the box's.
type Change struct {
	Mounts  []box.Mount
	Profile string
}

// Env is everything the menu needs from outside, so that tests can replace
// it.
type Env struct {
	Home string
	// Profiles are the names of the profiles that the box may switch to.
	Profiles []string
	// Check reports why a host path can't be mounted. It defaults to a stat.
	Check func(host string) error
	// SetTitle stores a title at once. An empty title clears the user's
	// title, so that the harness's title applies again.
	SetTitle func(title string) error
	// Transcript writes the transcript and returns the file's path.
	Transcript func() (string, error)
	// Apply stores the staged changes and restarts the box.
	Apply func(Change) error
}

type mode int

const (
	modeList mode = iota
	modeAdd
	modeTitle
	modeProfile
)

const (
	red   = "\x1b[31m"
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	reset = "\x1b[0m"
)

// Model is the bubbletea model of the menu.
type Model struct {
	b   *box.Box
	env Env

	mounts  []box.Mount // staged extra mounts
	removed []box.Mount // extra mounts that were removed
	profile string      // staged profile

	cursor  int // 0 is the primary folder
	mode    mode
	input   []rune
	profIdx int
	msg     string
	msgErr  bool

	// Done is set when the menu should close, and Applied when it closes
	// because the changes were applied.
	Done, Applied bool
}

// New makes a menu for a snapshot of the box.
func New(b *box.Box, env Env) *Model {
	if env.Check == nil {
		env.Check = func(host string) error { _, err := os.Stat(host); return err }
	}
	m := &Model{b: b, env: env, profile: b.Profile}
	m.mounts = append(m.mounts, b.Mounts...)
	return m
}

// Staged returns the staged change.
func (m *Model) Staged() Change {
	c := Change{Mounts: append([]box.Mount(nil), m.mounts...)}
	if m.profile != m.b.Profile {
		c.Profile = m.profile
	}
	return c
}

// Dirty reports whether anything is staged.
func (m *Model) Dirty() bool {
	if m.profile != m.b.Profile || len(m.mounts) != len(m.b.Mounts) {
		return true
	}
	for i := range m.mounts {
		if m.mounts[i] != m.b.Mounts[i] {
			return true
		}
	}
	return false
}

// Cursor is the selected row, where 0 is the primary folder.
func (m *Model) Cursor() int { return m.cursor }

// Message is the last message, and whether it is an error.
func (m *Model) Message() (string, bool) { return m.msg, m.msgErr }

// Mounts are the staged extra mounts.
func (m *Model) Mounts() []box.Mount { return m.mounts }

// Input is the text of the line being edited.
func (m *Model) Input() string { return string(m.input) }

// Title is the title that the menu shows.
func (m *Model) Title() string { return m.b.Title }

func (m *Model) Init() tea.Cmd { return nil }

func (m *Model) say(msg string)  { m.msg, m.msgErr = msg, false }
func (m *Model) fail(msg string) { m.msg, m.msgErr = msg, true }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch m.mode {
	case modeAdd, modeTitle:
		m.updateInput(k)
	case modeProfile:
		m.updateProfile(k)
	default:
		m.updateList(k)
	}
	if m.Done {
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) updateList(k tea.KeyMsg) {
	switch k.String() {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(m.mounts) {
			m.cursor++
		}
	case "a", "A":
		m.mode, m.input, m.msg = modeAdd, nil, ""
	case "d", "D":
		m.remove()
	case "r", "R":
		m.toggle()
	case "p", "P":
		m.startProfile()
	case "n", "N":
		m.mode, m.input, m.msg = modeTitle, []rune(m.b.Title), ""
	case "t", "T":
		if m.env.Transcript == nil {
			return
		}
		p, err := m.env.Transcript()
		if err != nil {
			m.fail(err.Error())
			return
		}
		m.say("wrote " + p)
	case "enter":
		m.apply()
	case "esc", "f1", "q", "Q", "ctrl+c":
		m.Done = true
	}
}

func (m *Model) remove() {
	if m.cursor == 0 {
		m.fail("the primary folder can't be removed")
		return
	}
	i := m.cursor - 1
	m.removed = append(m.removed, m.mounts[i])
	m.mounts = append(m.mounts[:i:i], m.mounts[i+1:]...)
	if m.cursor > len(m.mounts) {
		m.cursor = len(m.mounts)
	}
	m.msg = ""
}

func (m *Model) toggle() {
	if m.cursor == 0 {
		if m.b.Stealth {
			m.fail("stealth boxes mount the primary folder read-only")
		} else {
			m.fail("the primary folder is always read-write")
		}
		return
	}
	mt := &m.mounts[m.cursor-1]
	if mt.Mode == box.ModeRW {
		mt.Mode = box.ModeRO
	} else {
		mt.Mode = box.ModeRW
	}
	m.msg = ""
}

func (m *Model) startProfile() {
	if len(m.env.Profiles) < 2 {
		m.fail("there is no other profile for this harness")
		return
	}
	m.mode, m.msg = modeProfile, ""
	m.profIdx = 0
	for i, p := range m.env.Profiles {
		if p == m.profile {
			m.profIdx = i
		}
	}
}

func (m *Model) updateProfile(k tea.KeyMsg) {
	switch k.String() {
	case "up", "k":
		if m.profIdx > 0 {
			m.profIdx--
		}
	case "down", "j":
		if m.profIdx < len(m.env.Profiles)-1 {
			m.profIdx++
		}
	case "enter":
		m.profile = m.env.Profiles[m.profIdx]
		m.mode = modeList
	case "esc", "f1", "q":
		m.mode = modeList
	}
}

func (m *Model) updateInput(k tea.KeyMsg) {
	switch k.String() {
	case "esc", "f1", "ctrl+c":
		m.mode, m.input, m.msg = modeList, nil, ""
	case "enter":
		if m.mode == modeAdd {
			m.addMount(string(m.input))
		} else {
			m.setTitle(strings.TrimSpace(string(m.input)))
		}
	case "backspace":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	case "ctrl+u":
		m.input = nil
	case "tab":
		if m.mode != modeAdd {
			return
		}
		done, cands := lineedit.Complete(string(m.input), m.env.Home)
		m.input = []rune(done)
		if len(cands) > 1 {
			m.say(strings.Join(cands, "  "))
		} else {
			m.msg = ""
		}
	case "space":
		m.input = append(m.input, ' ')
	default:
		if k.Type == tea.KeyRunes {
			m.input = append(m.input, k.Runes...)
		}
	}
}

func (m *Model) addMount(arg string) {
	host, md, err := mount.ParseSpec(strings.TrimSpace(arg), m.b.Primary.Host)
	if err != nil {
		m.fail(err.Error())
		return
	}
	if err := m.env.Check(host); err != nil {
		m.fail(fmt.Sprintf("%s: %v", host, err))
		return
	}
	taken := map[string]bool{m.b.Primary.Box: true}
	if m.b.Primary.Host == host {
		m.fail("that is the primary folder")
		return
	}
	for _, x := range m.mounts {
		taken[x.Box] = true
		if x.Host == host {
			m.fail(host + " is already mounted")
			return
		}
	}
	m.mounts = append(m.mounts, box.Mount{Host: host, Box: mount.BoxPath(host, taken), Mode: md})
	m.cursor = len(m.mounts)
	m.mode, m.input = modeList, nil
	m.say("added " + host)
}

func (m *Model) setTitle(title string) {
	if err := m.env.SetTitle(title); err != nil {
		m.fail(err.Error())
		return
	}
	m.b.Title = title
	if title == "" {
		m.b.TitleSource = box.TitleFromHarness
	} else {
		m.b.TitleSource = box.TitleFromUser
	}
	m.mode, m.input = modeList, nil
	m.say("title set")
}

func (m *Model) apply() {
	if !m.Dirty() {
		m.Done = true
		return
	}
	for _, x := range m.mounts {
		if err := m.env.Check(x.Host); err != nil {
			m.fail(fmt.Sprintf("%s: %v", x.Host, err))
			return
		}
	}
	if err := m.env.Apply(m.Staged()); err != nil {
		m.fail(err.Error())
		return
	}
	m.Applied, m.Done = true, true
}

func (m *Model) View() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%sai-box menu%s  box %s\n", bold, reset, m.b.ID)
	title := box.DisplayTitle(m.b.Title)
	if title == "" {
		title = "(no title yet)"
	}
	fmt.Fprintf(&sb, "title: %s   profile: ", title)
	if m.profile != m.b.Profile {
		fmt.Fprintf(&sb, "%s%s -> %s%s", red, m.b.Profile, m.profile, reset)
	} else {
		sb.WriteString(m.profile)
	}
	sb.WriteString("\n\nMounts\n")
	m.row(&sb, 0, m.b.Primary, "", "primary")
	orig := map[string]box.Mount{}
	for _, x := range m.b.Mounts {
		orig[x.Host] = x
	}
	for i, x := range m.mounts {
		note := ""
		if o, ok := orig[x.Host]; !ok {
			note = "added"
		} else if o.Mode != x.Mode {
			note = "changed"
		}
		m.row(&sb, i+1, x, note, "")
	}
	for _, x := range m.removed {
		if _, still := orig[x.Host]; still && !m.has(x.Host) {
			fmt.Fprintf(&sb, "  %s- %s (removed)%s\n", red, x.Host, reset)
		}
	}
	sb.WriteString("\n")
	switch m.mode {
	case modeAdd:
		fmt.Fprintf(&sb, "Add mount (Tab completes, :rw for read-write): %s_\n", string(m.input))
	case modeTitle:
		fmt.Fprintf(&sb, "Title (empty clears): %s_\n", string(m.input))
	case modeProfile:
		sb.WriteString("Profile:\n")
		for i, p := range m.env.Profiles {
			cur := "  "
			if i == m.profIdx {
				cur = "> "
			}
			fmt.Fprintf(&sb, "%s%s\n", cur, p)
		}
	}
	if m.msg != "" {
		if m.msgErr {
			fmt.Fprintf(&sb, "%s%s%s\n", red, m.msg, reset)
		} else {
			fmt.Fprintf(&sb, "%s\n", m.msg)
		}
	}
	if m.Dirty() {
		fmt.Fprintf(&sb, "%sRestarting loses packages installed in the box and files in /tmp.%s\n", red, reset)
	}
	fmt.Fprintf(&sb, "%s↑↓ select  A add  D remove  R read-only/read-write  P profile  N title  T transcript\n", dim)
	fmt.Fprintf(&sb, "Enter apply and restart  Esc, F1, Q discard%s\n", reset)
	return sb.String()
}

func (m *Model) has(host string) bool {
	for _, x := range m.mounts {
		if x.Host == host {
			return true
		}
	}
	return false
}

func (m *Model) row(sb *strings.Builder, i int, x box.Mount, note, label string) {
	cur := "  "
	if m.mode == modeList && i == m.cursor {
		cur = "> "
	}
	line := fmt.Sprintf("%s%s -> %s (%s)", cur, x.Host, x.Box, x.Mode)
	if label != "" {
		line += " " + dim + label + reset
	}
	if note != "" {
		fmt.Fprintf(sb, "%s%s %s%s\n", red, line, note, reset)
		return
	}
	fmt.Fprintln(sb, line)
}

// Run shows the menu on the terminal and returns the final model.
func Run(in *os.File, out io.Writer, m *Model) error {
	_, err := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out)).Run()
	return err
}
