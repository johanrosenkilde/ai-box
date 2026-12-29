// Package picker is the box picker used by resume, search, show, rm and
// transcribe.
package picker

import (
	"errors"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/johanrosenkilde/ai-box/internal/testguard"
	"github.com/johanrosenkilde/ai-box/internal/ui/style"
)

// ErrCancelled is returned when the user leaves the picker without choosing.
var ErrCancelled = errors.New("cancelled")

// Item is one box in the picker.
type Item struct {
	ID      string
	Short   string // short ID
	When    string // age, or the harness state of a running box
	Running bool   // the box is running, and When is its state
	Harness string
	Repo    string // short form of the repo
	RepoID  string // full repo ID, compared with Options.ThisRepo
	Folder  string
	Title   string
	Snippet string // the matching text of a search, when there is one
}

// Options controls the picker.
type Options struct {
	// ThisRepo is the ID of the current folder's repo. When it is set, Tab
	// switches between the boxes of this repo and all boxes.
	ThisRepo string
	// Prompt is the title of the screen, such as "Resume a box".
	Prompt string
	// Home is shortened to "~" in folders.
	Home string
}

// View selects which boxes are listed.
type View int

// Views.
const (
	ThisRepo View = iota
	AllBoxes
)

// Model is the bubbletea model of the picker.
type Model struct {
	items  []Item
	opts   Options
	view   View
	query  string
	cursor int
	chosen *Item
	done   bool

	theme         *style.Theme
	width, height int
	top           int // index of the first visible item
}

// New makes a picker. It starts with the boxes of this repo when there are
// any, and with all boxes otherwise.
func New(items []Item, opts Options) *Model {
	m := &Model{items: items, opts: opts, view: AllBoxes, theme: style.New(termenv.Ascii, true)}
	if opts.ThisRepo != "" {
		for _, it := range items {
			if it.RepoID == opts.ThisRepo {
				m.view = ThisRepo
				break
			}
		}
	}
	return m
}

// CurrentView is the view that is showing.
func (m *Model) CurrentView() View { return m.view }

// Chosen is the item that the user picked, or nil.
func (m *Model) Chosen() *Item { return m.chosen }

// Visible returns the items that the view and the query let through.
func (m *Model) Visible() []Item {
	var out []Item
	q := strings.ToLower(m.query)
	for _, it := range m.items {
		if m.view == ThisRepo && it.RepoID != m.opts.ThisRepo {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(strings.Join([]string{it.Short, it.Repo, it.Folder, it.Title, it.Snippet, it.Harness}, "\x00")), q) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// SetTheme sets the colours. A new model has no colours.
func (m *Model) SetTheme(t *style.Theme) { m.theme = t }

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if w, ok := msg.(tea.WindowSizeMsg); ok {
		m.width, m.height = w.Width, w.Height
		return m, nil
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.Type {
	case tea.KeyCtrlC, tea.KeyEsc:
		m.done = true
		return m, tea.Quit
	case tea.KeyEnter:
		if vis := m.Visible(); m.cursor < len(vis) {
			it := vis[m.cursor]
			m.chosen = &it
			m.done = true
			return m, tea.Quit
		}
	case tea.KeyTab:
		if m.opts.ThisRepo != "" {
			m.view = 1 - m.view
			m.cursor = 0
		}
	case tea.KeyUp, tea.KeyCtrlP:
		if m.cursor > 0 {
			m.cursor--
		}
	case tea.KeyDown, tea.KeyCtrlN:
		if m.cursor+1 < len(m.Visible()) {
			m.cursor++
		}
	case tea.KeyBackspace:
		if r := []rune(m.query); len(r) > 0 {
			m.query = string(r[:len(r)-1])
			m.cursor = 0
		}
	case tea.KeySpace:
		m.query += " "
		m.cursor = 0
	case tea.KeyRunes:
		m.query += string(key.Runes)
		m.cursor = 0
	}
	return m, nil
}

// Run shows the picker on the terminal in and out, and returns the chosen
// item.
func Run(in *os.File, out io.Writer, items []Item, opts Options) (*Item, error) {
	m := New(items, opts)
	m.SetTheme(style.For(out))
	if m.opts.Home == "" {
		m.opts.Home, _ = testguard.UserHomeDir()
	}
	final, err := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return nil, err
	}
	if c := final.(*Model).Chosen(); c != nil {
		return c, nil
	}
	return nil, ErrCancelled
}
