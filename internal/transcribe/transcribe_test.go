package transcribe

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/harness/contract"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

func TestMarkdownGoldenPerFixture(t *testing.T) {
	a := &claude.Adapter{}
	dir := filepath.Join(testutil.RepoRoot(t), "testdata", "claude")
	for _, f := range contract.LoadFixtures(t, dir) {
		t.Run(f.Name, func(t *testing.T) {
			s, ok, err := a.Session(f.StateDir)
			if err != nil || !ok {
				t.Fatalf("session: %v %v", ok, err)
			}
			b := &box.Box{
				ID: "11111111-1111-4111-8111-111111111111", Title: f.Title, Harness: "claude",
				CreatedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
				Primary:   box.Mount{Host: "/Users/test/code/x"},
				Repo:      &box.Repo{ID: "github.com/o/x", Source: box.RepoRemote},
			}
			md, err := Markdown(a, b, s)
			if err != nil {
				t.Fatal(err)
			}
			testutil.Golden(t, "transcribe/"+f.Name+".md", md, nil)
		})
	}
}

func TestFileName(t *testing.T) {
	for title, want := range map[string]string{
		"Fix tmux paste on Wayland!": "transcript-fix-tmux-paste-on-wayland-abcd1234.md",
		"":                           "transcript-abcd1234.md",
		"  æøå ":                     "transcript-abcd1234.md",
	} {
		if got := FileName(&box.Box{Title: title}, "abcd1234"); got != want {
			t.Errorf("%q: %s", title, got)
		}
	}
}
