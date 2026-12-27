package secret

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, table map[string]any) Source {
	t.Helper()
	s, err := Parse(table)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnvSource(t *testing.T) {
	t.Setenv("AIBOX_TEST_VAR", "SECRET123")
	v, ok, err := parse(t, map[string]any{"env": "AIBOX_TEST_VAR"}).Resolve(context.Background())
	if err != nil || !ok || string(v) != "SECRET123" {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	_, ok, err = parse(t, map[string]any{"env": "AIBOX_UNSET_VAR"}).Resolve(context.Background())
	if err != nil || ok {
		t.Fatalf("unset var: ok=%v err=%v", ok, err)
	}
}

func TestFileSource(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("SECRET123\n"), 0o600)
	s := parse(t, map[string]any{"file": p})
	v, ok, err := s.Resolve(context.Background())
	if err != nil || !ok || string(v) != "SECRET123" {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	if ps, isPath := s.(PathSource); !isPath || ps.Path() != p {
		t.Fatalf("file source should expose its path")
	}
	_, ok, err = parse(t, map[string]any{"file": p + ".missing"}).Resolve(context.Background())
	if err != nil || ok {
		t.Fatalf("missing file: ok=%v err=%v", ok, err)
	}
}

func TestFileHomeExpansion(t *testing.T) {
	s := parse(t, map[string]any{"file": "~/x"}).(PathSource)
	home, _ := os.UserHomeDir()
	if s.Path() != filepath.Join(home, "x") {
		t.Fatalf("path = %s", s.Path())
	}
}

func TestCommandSource(t *testing.T) {
	ctx := context.Background()
	v, ok, err := parse(t, map[string]any{"command": "echo SECRET123"}).Resolve(ctx)
	if err != nil || !ok || string(v) != "SECRET123" {
		t.Fatalf("got %q %v %v", v, ok, err)
	}

	// A failing command reports an error without the command's output.
	_, ok, err = parse(t, map[string]any{"command": "echo SECRET123 >&2; echo SECRET123; exit 3"}).Resolve(ctx)
	if err == nil || ok {
		t.Fatalf("failing command: ok=%v err=%v", ok, err)
	}
	if strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("error leaks the value: %v", err)
	}

	// No output means unavailable.
	_, ok, err = parse(t, map[string]any{"command": "true"}).Resolve(ctx)
	if err != nil || ok {
		t.Fatalf("empty output: ok=%v err=%v", ok, err)
	}
}

func TestCommandTimeout(t *testing.T) {
	c := &Command{Line: "sleep 5", Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, ok, err := c.Resolve(context.Background())
	if err == nil || ok || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took too long")
	}
}

func TestDescribeNeverContainsArguments(t *testing.T) {
	s := parse(t, map[string]any{"command": "pass show SECRET123"})
	if strings.Contains(s.Describe(), "SECRET123") {
		t.Fatalf("Describe leaks: %s", s.Describe())
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"none":       {},
		"two":        {"env": "A", "file": "b"},
		"unknown":    {"env": "A", "bogus": 1},
		"wrong type": {"env": 3},
	}
	for name, table := range cases {
		if _, err := Parse(table); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

type fakeKind struct{}

func (fakeKind) Name() string { return "fake" }
func (fakeKind) Parse(map[string]any) (Source, error) {
	return &Env{Name: "X"}, nil
}

func TestRegisterNewKind(t *testing.T) {
	Register(fakeKind{})
	if _, err := Parse(map[string]any{"fake": true}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Fatalf("duplicate registration should panic")
		}
	}()
	Register(fakeKind{})
}
