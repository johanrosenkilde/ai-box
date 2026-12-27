package mount

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

const boxID = "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11"

type env struct {
	root, proj, lib, state, run, work string
}

func newEnv(t *testing.T) env {
	t.Helper()
	root := t.TempDir()
	e := env{
		root: root, proj: filepath.Join(root, "proj"), lib: filepath.Join(root, "lib"),
		state: filepath.Join(root, "data", "state"), run: filepath.Join(root, "run"),
		work: filepath.Join(root, "data", "work"),
	}
	for _, d := range []string{e.proj, e.lib, e.state, e.work} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(e.root, "npmrc"), []byte("x"), 0o600)
	return e
}

func (e env) box(blank bool) *box.Box {
	b := &box.Box{ID: boxID, Primary: box.Mount{Host: e.proj, Box: "/work/proj", Mode: "rw"},
		Mounts: []box.Mount{{Host: e.lib, Box: "/work/lib", Mode: "ro"}}}
	if blank {
		b.Blank = true
		b.Primary = box.Mount{Host: e.work, Box: "/work/blank", Mode: "rw"}
	}
	return b
}

func (e env) adapter() []Mount {
	return []Mount{
		{Host: filepath.Join(e.state, ".claude"), Box: "/home/user/.claude", Mode: RW, Kind: KindState},
		{Host: "/Users/test/.claude/settings.json", Box: "/home/user/.claude/settings.json", Mode: RO, Kind: KindConfig},
	}
}

func profile(t *testing.T, toml string) *config.Resolved {
	t.Helper()
	c, err := config.Parse([]byte(toml), "/cfg")
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Resolve("p")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func render(ms []Mount) string {
	var sb strings.Builder
	for _, m := range ms {
		src := m.Host
		if m.Volume != "" {
			src = "volume:" + m.Volume + "/" + m.Subpath
		}
		gen := ""
		if m.Generate != nil {
			gen = " generated"
		}
		fmt.Fprintf(&sb, "%-8s %s -> %s %s%s\n", m.Kind, src, m.Box, m.Mode, gen)
	}
	return sb.String()
}

func (e env) golden(t *testing.T, name string, ms []Mount) {
	testutil.Golden(t, "mount/"+name+".txt", render(ms), map[string]string{
		e.root: "$ROOT",
	})
}

func (e env) input(t *testing.T, blank, stealth bool, profToml string) Input {
	return Input{
		Box: e.box(blank), Profile: profile(t, profToml), Adapter: e.adapter(),
		Policy: policy.Policy{Blank: blank, Stealth: stealth}, RunDir: e.run, StateDir: e.state,
	}
}

func (e env) profileToml() string {
	return `
[profiles.p]
harness = "claude"
[profiles.p.mounts]
"~/.npmrc" = { file = "` + filepath.Join(e.root, "npmrc") + `" }
"~/.token" = { command = "echo hi" }
`
}

func TestPolicyCombinations(t *testing.T) {
	// Blank boxes can't have profile file mounts, so they use a profile with
	// only generated mounts.
	for _, tc := range []struct {
		name           string
		blank, stealth bool
		fileMounts     bool
	}{
		{"normal", false, false, true},
		{"stealth", false, true, true},
		{"blank", true, false, false},
		{"blank-stealth", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			prof := e.profileToml()
			if !tc.fileMounts {
				prof = "[profiles.p]\nharness = \"claude\"\n[profiles.p.mounts]\n\"~/.token\" = { command = \"echo hi\" }\n"
			}
			ms, err := Plan(e.input(t, tc.blank, tc.stealth, prof))
			if err != nil {
				t.Fatal(err)
			}
			e.golden(t, tc.name, ms)
		})
	}
}

func TestBlankRefusesProfileFileMount(t *testing.T) {
	e := newEnv(t)
	_, err := Plan(e.input(t, true, false, e.profileToml()))
	if err == nil || !strings.Contains(err.Error(), `profile "p"`) || !strings.Contains(err.Error(), "/home/user/.npmrc") {
		t.Fatalf("err = %v", err)
	}
}

func TestBlankAllowsExplicitMounts(t *testing.T) {
	e := newEnv(t)
	in := e.input(t, true, false, "[profiles.p]\nharness=\"claude\"\n")
	ms, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	if !has(ms, e.lib, "ro") {
		t.Fatalf("explicit mount missing: %s", render(ms))
	}
}

func has(ms []Mount, host, mode string) bool {
	for _, m := range ms {
		if m.Host == host && m.Mode == mode {
			return true
		}
	}
	return false
}

func TestStealthRefusesProfileRWMount(t *testing.T) {
	e := newEnv(t)
	prof := `
[profiles.p]
harness = "claude"
[profiles.p.mounts]
"~/.npmrc" = { file = "` + filepath.Join(e.root, "npmrc") + `", mode = "rw" }
`
	_, err := Plan(e.input(t, false, true, prof))
	if err == nil || !strings.Contains(err.Error(), "stealth") || !strings.Contains(err.Error(), "/home/user/.npmrc") {
		t.Fatalf("err = %v", err)
	}
	// The same mount is fine outside stealth.
	if _, err := Plan(e.input(t, false, false, prof)); err != nil {
		t.Fatal(err)
	}
}

func TestStealthAllowsExplicitRW(t *testing.T) {
	e := newEnv(t)
	in := e.input(t, false, true, "[profiles.p]\nharness=\"claude\"\n")
	in.Box.Mounts = []box.Mount{{Host: e.lib, Box: "/work/lib", Mode: "rw"}}
	ms, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	if !has(ms, e.lib, "rw") || !has(ms, e.proj, "ro") {
		t.Fatalf("plan:\n%s", render(ms))
	}
}

func TestGeneratedMountsPassBothChecks(t *testing.T) {
	e := newEnv(t)
	prof := `
[profiles.p]
harness = "claude"
[profiles.p.mounts]
"~/.a" = { command = "echo a", mode = "rw" }
"~/.b" = { env = "FOO", mode = "rw" }
`
	for _, tc := range []struct{ blank, stealth bool }{{true, true}, {false, true}, {true, false}} {
		ms, err := Plan(e.input(t, tc.blank, tc.stealth, prof))
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		n := 0
		for _, m := range ms {
			if m.Generate != nil {
				n++
				if !strings.HasPrefix(m.Host, e.run) {
					t.Errorf("generated file outside run dir: %s", m.Host)
				}
			}
		}
		if n != 2 {
			t.Fatalf("%+v: generated mounts = %d", tc, n)
		}
	}
}

func TestHarnessConfigMountsStayInBlankAndStealth(t *testing.T) {
	e := newEnv(t)
	ms, err := Plan(e.input(t, true, true, "[profiles.p]\nharness=\"claude\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !has(ms, "/Users/test/.claude/settings.json", "ro") {
		t.Fatalf("config mount missing:\n%s", render(ms))
	}
	// State moves into the stealth volume.
	for _, m := range ms {
		if m.Kind == KindState && (m.Volume == "" || m.Host != "") {
			t.Fatalf("state mount should use the volume: %+v", m)
		}
	}
}

func TestDuplicateAndMissingPaths(t *testing.T) {
	e := newEnv(t)
	in := e.input(t, false, false, "[profiles.p]\nharness=\"claude\"\n")
	in.Box.Mounts = []box.Mount{{Host: e.proj, Box: "/work/other", Mode: "ro"}}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate host err = %v", err)
	}
	in = e.input(t, false, false, "[profiles.p]\nharness=\"claude\"\n")
	in.Box.Mounts = []box.Mount{{Host: e.lib, Box: "/work/proj", Mode: "ro"}}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "two mounts at /work/proj") {
		t.Fatalf("duplicate target err = %v", err)
	}
	in = e.input(t, false, false, "[profiles.p]\nharness=\"claude\"\n")
	in.Box.Mounts = []box.Mount{{Host: filepath.Join(e.root, "gone"), Box: "/work/gone", Mode: "ro"}}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing path err = %v", err)
	}
}

func TestOptionalMissingProfileFileMountIsSkipped(t *testing.T) {
	e := newEnv(t)
	prof := `
[profiles.p]
harness = "claude"
[profiles.p.mounts]
"~/.npmrc" = { file = "` + filepath.Join(e.root, "missing") + `", optional = true }
`
	ms, err := Plan(e.input(t, false, false, prof))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Kind == KindProfile {
			t.Fatalf("optional missing mount should be skipped: %s", render(ms))
		}
	}
	prof = strings.Replace(prof, ", optional = true", "", 1)
	if _, err := Plan(e.input(t, false, false, prof)); err == nil {
		t.Fatalf("required missing mount should fail")
	}
}

func TestDependencyFolders(t *testing.T) {
	e := newEnv(t)
	prof := "[profiles.p]\nharness=\"claude\"\n"

	// Nothing to detect.
	ms, _ := Plan(e.input(t, false, false, prof))
	if hasKind(ms, KindDeps) {
		t.Fatalf("no deps expected:\n%s", render(ms))
	}

	// package.json gives node_modules, an existing .venv gives .venv.
	os.WriteFile(filepath.Join(e.proj, "package.json"), []byte("{}"), 0o644)
	os.Mkdir(filepath.Join(e.proj, ".venv"), 0o755)
	// A read-only mount gets no overlay even with a project file.
	os.WriteFile(filepath.Join(e.lib, "package.json"), []byte("{}"), 0o644)

	ms, err := Plan(e.input(t, false, false, prof))
	if err != nil {
		t.Fatal(err)
	}
	e.golden(t, "deps", ms)

	// Not in stealth.
	ms, _ = Plan(e.input(t, false, true, prof))
	if hasKind(ms, KindDeps) {
		t.Fatalf("stealth should have no deps overlay")
	}
}

func hasKind(ms []Mount, k Kind) bool {
	for _, m := range ms {
		if m.Kind == k {
			return true
		}
	}
	return false
}
