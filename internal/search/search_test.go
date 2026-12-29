package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/harness/fake"
)

func TestSnippet(t *testing.T) {
	long := strings.Repeat("word ", 40) + "NEEDLE here " + strings.Repeat("tail ", 40)
	got, ok := Snippet(long, "needle")
	if !ok || !strings.HasPrefix(got, "...") || !strings.HasSuffix(got, "...") || !strings.Contains(got, "NEEDLE here") {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	if got, _ := Snippet("a\n  b NEEDLE", "needle"); got != "a b NEEDLE" {
		t.Errorf("got %q", got)
	}
	if _, ok := Snippet("nothing", "needle"); ok {
		t.Error("matched")
	}
	if _, ok := Snippet("anything", ""); ok {
		t.Error("empty query matched")
	}
}

func TestParseSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"90m": 90 * time.Minute, "36h": 36 * time.Hour, "7d": 7 * 24 * time.Hour} {
		if got, err := ParseSince(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	if _, err := ParseSince("soon"); err == nil {
		t.Error("no error")
	}
}

func TestInBoxFindsMessagesAndHonoursSince(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, ".fake")
	os.MkdirAll(dir, 0o755)
	body := `{"role":"user","text":"How do I paste in tmux?","time":"2026-12-01T10:00:00Z"}
{"role":"assistant","text":"Use the TMUX paste buffer.","time":"2026-12-27T10:00:00Z"}
{"role":"assistant","text":"unrelated","time":"2026-12-27T10:01:00Z"}
`
	os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(body), 0o644)
	a, _ := harness.Get(fake.Name)
	b := &box.Box{ID: "x", Title: "t"}
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	ms, err := InBox(a, b, state, "tmux", Options{Now: now})
	if err != nil || len(ms) != 2 || ms[0].Role != "user" || ms[1].Snippet != "Use the TMUX paste buffer." {
		t.Fatalf("%v %v", ms, err)
	}
	ms, _ = InBox(a, b, state, "tmux", Options{Now: now, Since: 7 * 24 * time.Hour})
	if len(ms) != 1 || ms[0].Role != "assistant" {
		t.Fatalf("since: %v", ms)
	}
	if ms, err := InBox(a, b, t.TempDir(), "tmux", Options{}); err != nil || len(ms) != 0 {
		t.Fatalf("no session: %v %v", ms, err)
	}
}
