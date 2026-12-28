package picker

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/johanrosenkilde/ai-box/internal/ui/style"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (run with -update):\n%s", name, got)
	}
}

var viewItems = []Item{
	{ID: "1", Short: "6f1c2b0e", When: "busy", Running: true, Harness: "claude", Repo: "example/parser", RepoID: "github.com/example/parser", Folder: "/home/u/code/parser", Title: "Refactor the parser"},
	{ID: "2", Short: "a93d41c7", When: "2h", Harness: "claude", Repo: "example/parser", RepoID: "github.com/example/parser", Folder: "/home/u/code/parser-fork", Title: "A very long title that has to be cut with an ellipsis because it does not fit in the column"},
	{ID: "3", Short: "0b5e8f2d", When: "idle", Running: true, Harness: "pi", Repo: "example/site", RepoID: "github.com/example/site", Folder: "/home/u/code/a/deeply/nested/folder/for/the/site", Title: "Fix the layout", Snippet: "matched text from the session"},
	{ID: "4", Short: "c27e90ab", When: "3d", Harness: "claude", Repo: "example/site", RepoID: "github.com/example/site", Folder: "/home/u/code/site", Title: "Write the docs"},
}

func viewModel(w, h int, opts Options) *Model {
	opts.Home = "/home/u"
	m := New(viewItems, opts)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func TestGoldenThisRepo(t *testing.T) {
	m := viewModel(100, 30, Options{Prompt: "Resume a box", ThisRepo: "github.com/example/parser"})
	press(m, tea.KeyMsg{Type: tea.KeyDown})
	golden(t, "this_repo_100x30", m.View())
}

func TestGoldenAllBoxesWithSnippet(t *testing.T) {
	m := viewModel(100, 30, Options{ThisRepo: "github.com/example/none"})
	press(m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown})
	golden(t, "all_100x30", m.View())
}

func TestGoldenNarrow80x24(t *testing.T) {
	m := viewModel(80, 24, Options{Prompt: "Resume a box", ThisRepo: "github.com/example/parser"})
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	golden(t, "all_80x24", m.View())
}

func TestGoldenSmallPopup(t *testing.T) {
	m := viewModel(56, 10, Options{ThisRepo: "github.com/example/parser"})
	press(m, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown})
	golden(t, "small_56x10", m.View())
}

func TestGoldenEmptyStates(t *testing.T) {
	m := viewModel(80, 24, Options{ThisRepo: "github.com/example/parser"})
	press(m, runes("zzz"))
	golden(t, "no_match_80x24", m.View())

	m = New(viewItems[2:], Options{ThisRepo: "github.com/example/parser"})
	press(m, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyTab})
	golden(t, "empty_repo_80x24", m.View())

	golden(t, "no_boxes_80x24", New(nil, Options{}).View())
}

func TestGoldenColour(t *testing.T) {
	for name, dark := range map[string]bool{"dark": true, "light": false} {
		m := viewModel(100, 30, Options{Prompt: "Resume a box", ThisRepo: "github.com/example/site"})
		m.SetTheme(style.New(termenv.ANSI256, dark))
		golden(t, "colour_"+name, m.View())
	}
}

func TestNoColourHasNoEscapes(t *testing.T) {
	if v := viewModel(100, 30, Options{}).View(); strings.Contains(v, "\x1b") {
		t.Error("escape sequences without colour")
	}
}

func TestLinesFitAndLongTitlesAreCut(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {80, 24}, {56, 10}, {40, 10}} {
		m := viewModel(size[0], size[1], Options{ThisRepo: "github.com/example/parser"})
		press(m, tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown})
		v := m.View()
		for _, line := range strings.Split(v, "\n") {
			if style.Width(line) > size[0] {
				t.Errorf("%dx%d: %d wide: %q", size[0], size[1], style.Width(line), line)
			}
		}
		if n := strings.Count(v, "\n"); n > size[1] {
			t.Errorf("%dx%d: %d lines", size[0], size[1], n)
		}
		if !strings.Contains(v, "▸") {
			t.Errorf("%dx%d: the selected row isn't visible:\n%s", size[0], size[1], v)
		}
	}
	m := viewModel(80, 24, Options{})
	if v := m.View(); !strings.Contains(v, "…") || strings.Contains(v, "does not fit in the column") {
		t.Errorf("long title:\n%s", v)
	}
}

func TestScrollingKeepsTheCursorVisible(t *testing.T) {
	var many []Item
	for i := 0; i < 40; i++ {
		many = append(many, Item{ID: "x", Short: string(rune('a'+i%26)) + "0000000", Title: "box", When: "1d"})
	}
	m := New(many, Options{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	for i := 0; i < 30; i++ {
		press(m, tea.KeyMsg{Type: tea.KeyDown})
		if !strings.Contains(m.View(), "▸") {
			t.Fatalf("cursor %d not visible:\n%s", i, m.View())
		}
	}
	if !strings.Contains(m.View(), "of 40") {
		t.Errorf("no position indicator:\n%s", m.View())
	}
}
