package menu

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "f1":
		return tea.KeyMsg{Type: tea.KeyF1}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func press(m *Model, keys ...string) {
	for _, k := range keys {
		m.Update(key(k))
	}
}

func typeText(m *Model, s string) {
	for _, r := range s {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

type fixture struct {
	m       *Model
	home    string
	applied []Change
	titles  []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home, err := os.MkdirTemp("", "menu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	for _, d := range []string{"lib", "docs", "other/lib"} {
		os.MkdirAll(home+"/"+d, 0o755)
	}
	b := &box.Box{
		ID: "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11", Profile: "default", Title: "old",
		Primary: box.Mount{Host: home + "/proj", Box: "/work/proj", Mode: box.ModeRW},
		Mounts:  []box.Mount{{Host: home + "/docs", Box: "/work/docs", Mode: box.ModeRO}},
	}
	f := &fixture{home: home}
	f.m = New(b, Env{
		Home: home, Profiles: []string{"default", "other"},
		SetTitle:   func(s string) error { f.titles = append(f.titles, s); return nil },
		Transcript: func() (string, error) { return "/tmp/t.md", nil },
		Apply:      func(c Change) error { f.applied = append(f.applied, c); return nil },
	})
	return f
}

func TestSelectionMovesAndStaysInRange(t *testing.T) {
	f := newFixture(t)
	press(f.m, "k", "j", "j", "j", "down")
	if f.m.Cursor() != 1 {
		t.Errorf("cursor = %d", f.m.Cursor())
	}
	press(f.m, "up", "up", "k")
	if f.m.Cursor() != 0 {
		t.Errorf("cursor = %d", f.m.Cursor())
	}
}

func TestAddMountChecksAndStagesIt(t *testing.T) {
	f := newFixture(t)
	press(f.m, "a")
	typeText(f.m, f.home+"/missing")
	press(f.m, "enter")
	if msg, isErr := f.m.Message(); !isErr || !strings.Contains(msg, "missing") || len(f.m.Mounts()) != 1 {
		t.Fatalf("message %q, mounts %v", msg, f.m.Mounts())
	}
	// Tab completes the unique prefix, and :rw makes it read-write.
	f.m.Update(key("ctrl+u"))
	typeText(f.m, f.home+"/li")
	press(f.m, "tab")
	if f.m.Input() != f.home+"/lib/" {
		t.Fatalf("input after tab = %q", f.m.Input())
	}
	f.m.input = []rune(strings.TrimSuffix(f.m.Input(), "/") + ":rw")
	press(f.m, "enter")
	ms := f.m.Mounts()
	if len(ms) != 2 || ms[1].Host != f.home+"/lib" || ms[1].Box != "/work/lib" || ms[1].Mode != box.ModeRW {
		t.Fatalf("mounts = %+v", ms)
	}
	if !f.m.Dirty() {
		t.Error("not dirty")
	}
}

func TestAddRefusesDuplicatesAndKeepsBoxPathsUnique(t *testing.T) {
	f := newFixture(t)
	press(f.m, "a")
	typeText(f.m, f.home+"/docs")
	press(f.m, "enter")
	if msg, isErr := f.m.Message(); !isErr || !strings.Contains(msg, "already mounted") {
		t.Errorf("duplicate: %q", msg)
	}
	f.m.input = []rune(f.home + "/lib")
	press(f.m, "enter")
	press(f.m, "a")
	typeText(f.m, f.home+"/other/lib")
	press(f.m, "enter")
	ms := f.m.Mounts()
	if len(ms) != 3 || ms[1].Box == ms[2].Box {
		t.Errorf("mounts = %+v", ms)
	}
}

func TestRemoveAndToggle(t *testing.T) {
	f := newFixture(t)
	press(f.m, "d")
	if msg, isErr := f.m.Message(); !isErr || !strings.Contains(msg, "primary") {
		t.Errorf("remove primary: %q", msg)
	}
	press(f.m, "r")
	if msg, isErr := f.m.Message(); !isErr || !strings.Contains(msg, "read-write") {
		t.Errorf("toggle primary: %q", msg)
	}
	press(f.m, "down", "r")
	if f.m.Mounts()[0].Mode != box.ModeRW {
		t.Errorf("mode = %v", f.m.Mounts())
	}
	press(f.m, "r")
	if f.m.Mounts()[0].Mode != box.ModeRO || f.m.Dirty() {
		t.Errorf("toggled back: %v dirty=%v", f.m.Mounts(), f.m.Dirty())
	}
	press(f.m, "d")
	if len(f.m.Mounts()) != 0 || f.m.Cursor() != 0 || !f.m.Dirty() {
		t.Errorf("after remove: %v cursor %d", f.m.Mounts(), f.m.Cursor())
	}
	if v := f.m.View(); !strings.Contains(v, "removed") {
		t.Errorf("view does not show the removal:\n%s", v)
	}
}

func TestProfileChoice(t *testing.T) {
	f := newFixture(t)
	press(f.m, "p", "down", "enter")
	if c := f.m.Staged(); c.Profile != "other" {
		t.Fatalf("staged = %+v", c)
	}
	press(f.m, "p", "up", "enter")
	if f.m.Staged().Profile != "" || f.m.Dirty() {
		t.Errorf("back to the box's profile: %+v", f.m.Staged())
	}
	f.m.env.Profiles = []string{"default"}
	press(f.m, "p")
	if _, isErr := f.m.Message(); !isErr {
		t.Error("no message when there is no other profile")
	}
}

func TestTitleAppliesAtOnce(t *testing.T) {
	f := newFixture(t)
	press(f.m, "n")
	if f.m.Input() != "old" {
		t.Fatalf("input = %q", f.m.Input())
	}
	press(f.m, "backspace", "backspace", "backspace")
	typeText(f.m, "new title")
	press(f.m, "enter")
	if len(f.titles) != 1 || f.titles[0] != "new title" || f.m.Title() != "new title" || f.m.Dirty() {
		t.Errorf("titles %v, title %q", f.titles, f.m.Title())
	}
	press(f.m, "n", "ctrl+u")
	f.m.Update(key("ctrl+u"))
	press(f.m, "enter")
	if len(f.titles) != 2 || f.titles[1] != "" || f.m.b.TitleSource != box.TitleFromHarness {
		t.Errorf("clearing: %v source %q", f.titles, f.m.b.TitleSource)
	}
}

func TestEnterAppliesStagedChangesOnly(t *testing.T) {
	f := newFixture(t)
	press(f.m, "enter")
	if !f.m.Done || f.m.Applied || len(f.applied) != 0 {
		t.Fatalf("enter without changes: done=%v applied=%v", f.m.Done, f.m.Applied)
	}
	f = newFixture(t)
	press(f.m, "down", "r", "enter")
	if !f.m.Done || !f.m.Applied || len(f.applied) != 1 || f.applied[0].Mounts[0].Mode != box.ModeRW {
		t.Fatalf("applied = %+v", f.applied)
	}
}

func TestApplyErrorKeepsTheMenuOpen(t *testing.T) {
	f := newFixture(t)
	f.m.env.Apply = func(Change) error { return errors.New("box is not running") }
	press(f.m, "down", "r", "enter")
	if f.m.Done {
		t.Error("closed on error")
	}
	if msg, isErr := f.m.Message(); !isErr || msg != "box is not running" {
		t.Errorf("message %q", msg)
	}
}

func TestApplyChecksTheMountsAgain(t *testing.T) {
	f := newFixture(t)
	f.m.env.Check = func(string) error { return errors.New("gone") }
	press(f.m, "down", "r", "enter")
	if f.m.Done || len(f.applied) != 0 {
		t.Error("applied a mount that no longer exists")
	}
}

func TestEscF1AndQDiscard(t *testing.T) {
	for _, k := range []string{"esc", "f1", "q"} {
		f := newFixture(t)
		press(f.m, "down", "r", k)
		if !f.m.Done || f.m.Applied || len(f.applied) != 0 {
			t.Errorf("%s: done=%v applied=%v", k, f.m.Done, f.m.Applied)
		}
	}
}

func TestEscInInputReturnsToTheList(t *testing.T) {
	f := newFixture(t)
	press(f.m, "a", "esc")
	if f.m.Done || f.m.mode != modeList {
		t.Errorf("done=%v mode=%v", f.m.Done, f.m.mode)
	}
}

func TestViewShowsIDAndMarksStagedChanges(t *testing.T) {
	f := newFixture(t)
	v := f.m.View()
	if !strings.Contains(v, f.m.b.ID[:8]) || strings.Contains(v, "staged —") || !strings.Contains(v, "No changes staged") {
		t.Errorf("clean view:\n%s", v)
	}
	press(f.m, "down", "r")
	v = f.m.View()
	for _, want := range []string{"~", "changed", "1 change staged", "/tmp"} {
		if !strings.Contains(v, want) {
			t.Errorf("view with a change lacks %q:\n%s", want, v)
		}
	}
}

func TestStealthTranscriptNeedsAcceptedWarning(t *testing.T) {
	f := newFixture(t)
	f.m.b.Stealth = true
	wrote := 0
	f.m.env.Transcript = func() (string, error) { wrote++; return "/h/proj/transcript-x.md", nil }
	f.m.env.TranscriptDest = func() string { return "/h/proj/transcript-x.md" }

	press(f.m, "t")
	v := f.m.View()
	if wrote != 0 || !strings.Contains(v, "stealth box") || !strings.Contains(v, "/h/proj/transcript-x.md") || !strings.Contains(v, "trace") {
		t.Fatalf("wrote %d, view:\n%s", wrote, v)
	}
	// Keys other than y don't accept it, and Esc leaves it.
	press(f.m, "enter", "x", "esc")
	if wrote != 0 || f.m.mode != modeList || f.m.Done {
		t.Fatalf("wrote %d, mode %v, done %v", wrote, f.m.mode, f.m.Done)
	}
	press(f.m, "t", "y")
	if msg, isErr := f.m.Message(); wrote != 1 || isErr || !strings.Contains(msg, "wrote /h/proj/transcript-x.md") {
		t.Fatalf("wrote %d, message %q", wrote, msg)
	}
}

func TestTranscriptOfAnOrdinaryBoxNeedsNoWarning(t *testing.T) {
	f := newFixture(t)
	press(f.m, "t")
	if msg, _ := f.m.Message(); msg != "wrote /tmp/t.md" {
		t.Errorf("message %q", msg)
	}
}
