package prompt

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

var mounts = []Mount{
	{Box: "/work/proj", Host: "/Users/test/code/proj", Mode: "rw"},
	{Box: "/work/lib", Host: "/Users/test/code/lib", Mode: "ro"},
	{Box: "/home/user/.npmrc", Mode: "ro"},
}

func TestComposeGolden(t *testing.T) {
	tests := []struct {
		name string
		in   Input
	}{
		{"default", Input{Mounts: mounts, Harness: "claude", HostFile: "Be brief.\n"}},
		{"no-host-file", Input{Mounts: mounts, Harness: "claude"}},
		{"profile-parts", Input{Mounts: mounts, Harness: "claude", HostFile: "Be brief.\n",
			ProfileParts: []string{"Parent part.", "Child part.\n", "  \n"}}},
		{"omit-base", Input{Mounts: mounts, Harness: "claude", HostFile: "Be brief.\n", Omit: []string{"base"}}},
		{"omit-all", Input{Mounts: mounts, Harness: "claude", HostFile: "Be brief.\n",
			ProfileParts: []string{"Only this."}, Omit: []string{"base", "harness", "host"}}},
		{"no-mounts", Input{Harness: "claude", Omit: []string{"base"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Compose(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			testutil.Golden(t, "prompt/"+tt.name+".md", got, nil)
		})
	}
}

func TestMountListSurvivesOmit(t *testing.T) {
	got, err := Compose(Input{Mounts: mounts, Harness: "claude", Omit: []string{"base", "harness", "host"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mounts {
		if !strings.Contains(got, m.Box) {
			t.Errorf("mount %s missing from %q", m.Box, got)
		}
	}
}

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveImports(t *testing.T) {
	home := t.TempDir()
	claudeMd := filepath.Join(home, ".claude", "CLAUDE.md")
	write(t, claudeMd, "Intro\n@~/notes/style.md\nSee @rules/go.md and @missing/file.md, mail me@example.com\n```\n@in/code.md\n```\n")
	write(t, filepath.Join(home, "notes", "style.md"), "Style.\n@../.claude/CLAUDE.md\n")
	write(t, filepath.Join(home, ".claude", "rules", "go.md"), "Go rules.\n@nested.md\n")
	write(t, filepath.Join(home, ".claude", "rules", "nested.md"), "Nested.\n")
	write(t, filepath.Join(home, "in", "code.md"), "never imported\n")

	imps, warns := ResolveImports(claudeMd, home)
	var got []string
	for _, i := range imps {
		got = append(got, i.Box)
	}
	want := []string{
		"/home/user/notes/style.md",
		"/home/user/.claude/rules/go.md",
		"/home/user/.claude/rules/nested.md",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("imports = %v, want %v", got, want)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "missing/file.md") {
		t.Errorf("warnings = %v", warns)
	}
	for _, i := range imps {
		if !strings.HasPrefix(i.Host, home) && !strings.Contains(i.Host, filepath.Base(home)) {
			t.Errorf("host path %s is outside the home", i.Host)
		}
	}
}

func TestImportCycleTerminates(t *testing.T) {
	home := t.TempDir()
	a := filepath.Join(home, "a.md")
	write(t, a, "@b.md\n")
	write(t, filepath.Join(home, "b.md"), "@a.md\n@b.md\n")
	imps, _ := ResolveImports(a, home)
	if len(imps) != 1 || imps[0].Box != "/home/user/b.md" {
		t.Fatalf("imports = %v", imps)
	}
}

func TestBoxPathOutsideHome(t *testing.T) {
	if got := BoxPathOf("/etc/shared/x.md", "/Users/test"); got != "/etc/shared/x.md" {
		t.Errorf("got %s", got)
	}
}
