package picker

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

var items = []Item{
	{ID: "a", Short: "aaaaaaaa", Repo: "o/n", RepoID: "github.com/o/n", Title: "fix tmux", Folder: "/w/n"},
	{ID: "b", Short: "bbbbbbbb", Repo: "o/other", RepoID: "github.com/o/other", Title: "write docs", Folder: "/w/other"},
	{ID: "c", Short: "cccccccc", Repo: "o/n", RepoID: "github.com/o/n", Title: "tmux again", Folder: "/w/n2", Snippet: "found paste"},
}

func press(m *Model, keys ...tea.KeyMsg) {
	for _, k := range keys {
		m.Update(k)
	}
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func ids(m *Model) string {
	var out []string
	for _, it := range m.Visible() {
		out = append(out, it.ID)
	}
	return strings.Join(out, "")
}

func TestStartsWithThisRepoWhenItHasBoxes(t *testing.T) {
	m := New(items, Options{ThisRepo: "github.com/o/n"})
	if m.CurrentView() != ThisRepo || ids(m) != "ac" {
		t.Fatalf("view=%v visible=%s", m.CurrentView(), ids(m))
	}
}

func TestStartsWithAllBoxesWhenThisRepoHasNone(t *testing.T) {
	for _, repo := range []string{"", "github.com/o/none"} {
		m := New(items, Options{ThisRepo: repo})
		if m.CurrentView() != AllBoxes || ids(m) != "abc" {
			t.Fatalf("repo %q: view=%v visible=%s", repo, m.CurrentView(), ids(m))
		}
	}
}

func TestTabSwitchesBetweenThisRepoAndAll(t *testing.T) {
	m := New(items, Options{ThisRepo: "github.com/o/n"})
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if ids(m) != "abc" {
		t.Fatalf("after Tab: %s", ids(m))
	}
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if ids(m) != "ac" {
		t.Fatalf("after second Tab: %s", ids(m))
	}
	// Without a current repo, Tab does nothing.
	m = New(items, Options{})
	press(m, tea.KeyMsg{Type: tea.KeyTab})
	if ids(m) != "abc" {
		t.Fatalf("no repo: %s", ids(m))
	}
}

func TestTypingFiltersAndEnterChooses(t *testing.T) {
	m := New(items, Options{})
	press(m, runes("tmux"))
	if ids(m) != "ac" {
		t.Fatalf("filter: %s", ids(m))
	}
	bs := tea.KeyMsg{Type: tea.KeyBackspace}
	press(m, bs, bs, bs, bs, runes("paste"))
	if ids(m) != "c" {
		t.Fatalf("snippet filter: %s", ids(m))
	}
	press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if c := m.Chosen(); c == nil || c.ID != "c" {
		t.Fatalf("chosen = %v", c)
	}
}

func TestArrowsMoveAndEscCancels(t *testing.T) {
	m := New(items, Options{})
	press(m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyEnter})
	if c := m.Chosen(); c == nil || c.ID != "b" {
		t.Fatalf("chosen = %v", c)
	}
	m = New(items, Options{})
	press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.Chosen() != nil {
		t.Fatal("Esc chose a box")
	}
}

func TestViewMentionsTheView(t *testing.T) {
	m := New(items, Options{ThisRepo: "github.com/o/n"})
	if v := m.View(); !strings.Contains(v, "this repo") || strings.Contains(v, "write docs") {
		t.Fatalf("view:\n%s", v)
	}
}
