package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

func rmFixture(t *testing.T) (*box.Store, string) {
	t.Helper()
	t.Setenv("AI_BOX_DATA", t.TempDir())
	t.Setenv("AI_BOX_CONFIG", t.TempDir())
	t.Setenv("AI_BOX_CACHE", t.TempDir())
	store, err := openStore(&cobra.Command{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.Create(box.Box{Harness: "fake", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return store, b.ID
}

func runRm(t *testing.T, tty bool, stdin string, args ...string) (int, string) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func(*cobra.Command) bool { return tty }
	defer func() { stdinIsTerminal = old }()
	var out, errb bytes.Buffer
	code := Execute(append([]string{"rm"}, args...), strings.NewReader(stdin), &out, &errb)
	return code, errb.String()
}

func TestRmConfirmation(t *testing.T) {
	store, id := rmFixture(t)
	exists := func() bool { _, err := store.Load(id); return err == nil }

	if code, msg := runRm(t, false, "y\n", id[:8]); code == 0 || !strings.Contains(msg, "--yes") || !exists() {
		t.Fatalf("no terminal: code %d, %q, exists %v", code, msg, exists())
	}
	if code, _ := runRm(t, true, "n\n", id[:8]); code == 0 || !exists() {
		t.Fatalf("terminal, answer n: code %d, exists %v", code, exists())
	}
	if code, msg := runRm(t, true, "y\n", id[:8]); code != 0 || exists() {
		t.Fatalf("terminal, answer y: code %d, %q", code, msg)
	}
}

func TestRmYesSkipsQuestion(t *testing.T) {
	for _, tty := range []bool{false, true} {
		store, id := rmFixture(t)
		if code, msg := runRm(t, tty, "", "-y", id[:8]); code != 0 {
			t.Fatalf("tty %v: code %d, %q", tty, code, msg)
		}
		if _, err := store.Load(id); err == nil {
			t.Fatalf("tty %v: box still exists", tty)
		}
	}
}
