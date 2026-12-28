package menu

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/johanrosenkilde/ai-box/internal/box"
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

// viewFixture is a menu over synthetic paths, sized w by h.
func viewFixture(w, h int) *Model {
	b := &box.Box{
		ID: "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11", Profile: "default", Title: "Refactor the parser",
		Repo:    &box.Repo{ID: "github.com/example/parser", Source: box.RepoRemote},
		Primary: box.Mount{Host: "/home/u/code/parser", Box: "/work/parser", Mode: box.ModeRW},
		Mounts: []box.Mount{
			{Host: "/home/u/code/shared-lib", Box: "/work/shared-lib", Mode: box.ModeRO},
			{Host: "/home/u/notes", Box: "/work/notes", Mode: box.ModeRO},
		},
	}
	m := New(b, Env{
		Home: "/home/u", Profiles: []string{"default", "gpu"},
		Check: func(string) error { return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func TestGoldenClean(t *testing.T) {
	golden(t, "clean_100x30", viewFixture(100, 30).View())
}

func TestGoldenStaged(t *testing.T) {
	m := viewFixture(100, 30)
	press(m, "down", "r") // shared-lib becomes rw
	press(m, "down", "d") // notes removed
	press(m, "a")
	typeText(m, "/home/u/data")
	press(m, "enter")
	press(m, "p", "down", "enter")
	m.fail("/home/u/missing: no such file or directory")
	golden(t, "staged_100x30", m.View())
	if !strings.Contains(m.View(), "3 changes staged") && !strings.Contains(m.View(), "4 changes staged") {
		t.Errorf("summary missing:\n%s", m.View())
	}
}

func TestGoldenNarrow80x24(t *testing.T) {
	m := viewFixture(80, 24)
	press(m, "down", "r")
	golden(t, "staged_80x24", m.View())
}

func TestGoldenSmallPopup(t *testing.T) {
	m := viewFixture(60, 20)
	press(m, "down", "r")
	golden(t, "staged_60x20", m.View())
}

func TestGoldenAddMode(t *testing.T) {
	m := viewFixture(100, 30)
	press(m, "a")
	typeText(m, "/home/u/da")
	golden(t, "add_100x30", m.View())
}

func TestGoldenNarrow72x21(t *testing.T) {
	m := viewFixture(72, 21)
	press(m, "down", "r", "down", "d")
	m.fail("/home/u/missing: no such file or directory")
	golden(t, "staged_72x21", m.View())
}

func TestGoldenHelpPage(t *testing.T) {
	m := viewFixture(60, 14)
	press(m, "?")
	golden(t, "help_60x14", m.View())
	press(m, "?")
	if m.helpPage {
		t.Error("? did not close the help page")
	}
}

func TestGoldenColour(t *testing.T) {
	for name, dark := range map[string]bool{"dark": true, "light": false} {
		m := viewFixture(100, 30)
		m.SetTheme(style.New(termenv.ANSI256, dark))
		press(m, "down", "r", "down", "d")
		m.fail("something went wrong")
		golden(t, "colour_"+name, m.View())
	}
}

func TestNoColourHasNoEscapes(t *testing.T) {
	m := viewFixture(100, 30)
	press(m, "down", "r")
	if strings.Contains(m.View(), "\x1b") {
		t.Error("escape sequences without colour")
	}
}

func TestEveryLineFitsTheWidth(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {72, 21}, {60, 20}, {40, 30}} {
		m := viewFixture(size[0], size[1])
		press(m, "down", "r", "down", "d")
		m.fail("a long message that goes on and on and on and on and on and on and on")
		for _, line := range strings.Split(m.View(), "\n") {
			if style.Width(line) > size[0] {
				t.Errorf("%dx%d: line is %d wide: %q", size[0], size[1], style.Width(line), line)
			}
		}
		if n := strings.Count(m.View(), "\n"); n > size[1] {
			t.Errorf("%dx%d: view has %d lines", size[0], size[1], n)
		}
	}
}

func TestLongPathsAreTruncatedWithAnEllipsis(t *testing.T) {
	m := viewFixture(60, 24)
	m.mounts[0].Host = "/home/u/a/very/long/path/to/some/deeply/nested/shared-library"
	v := m.View()
	if !strings.Contains(v, "…") || !strings.Contains(v, "shared-library") {
		t.Errorf("long path:\n%s", v)
	}
}
