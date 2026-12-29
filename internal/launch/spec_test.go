package launch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

const boxID = "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11"

type fixture struct {
	root, proj, state, run, work string
}

func newFixture(t *testing.T) fixture {
	root := t.TempDir()
	f := fixture{root: root, proj: filepath.Join(root, "proj"), state: filepath.Join(root, "data", "state"),
		run: filepath.Join(root, "run"), work: filepath.Join(root, "data", "work")}
	for _, d := range []string{f.proj, f.state, f.work} {
		os.MkdirAll(d, 0o755)
	}
	return f
}

func profile(t *testing.T, tomlText string) *config.Resolved {
	t.Helper()
	c, err := config.Parse([]byte(tomlText), "/cfg")
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Resolve("p")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f fixture) input(t *testing.T, pol policy.Policy, tomlText string) Input {
	t.Helper()
	b := &box.Box{ID: boxID, Harness: "claude", Profile: "p",
		Primary: box.Mount{Host: f.proj, Box: "/work/proj", Mode: "rw"}}
	if pol.Blank {
		b.Primary = box.Mount{Host: f.work, Box: "/work/blank", Mode: "rw"}
	}
	prof := profile(t, tomlText)
	ms, err := mount.Plan(mount.Input{
		Box: b, Profile: prof, Policy: pol, RunDir: f.run, StateDir: f.state,
		Adapter: []mount.Mount{
			{Host: filepath.Join(f.state, ".claude"), Box: "/home/user/.claude", Mode: "rw", Kind: mount.KindState},
			{Host: "/Users/test/.claude/settings.json", Box: "/home/user/.claude/settings.json", Mode: "ro", Kind: mount.KindConfig},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return Input{
		Box: b, Profile: prof, Policy: pol, Image: "ai-box-profile-p:abc123", Mounts: ms,
		Command: []string{"claude", "--dangerously-skip-permissions"}, TTY: true,
		HostEnv: map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8", "LC_ALL": "C",
			"ANTHROPIC_BASE_URL": "http://host", "AWS_SECRET_ACCESS_KEY": "not-forwarded", "HOMEBREW_X": "no"},
		Secrets: map[string]string{"ANTHROPIC_API_KEY": "key-value"},
		UID:     501, GID: 20,
	}
}

func render(s LaunchSpec) string {
	var sb strings.Builder
	args := s.RunArgs()
	sb.WriteString("docker")
	for _, a := range args {
		fmt.Fprintf(&sb, " \\\n  %s", a)
	}
	sb.WriteString("\n\nprocess env:\n")
	for _, e := range s.ProcessEnv() {
		sb.WriteString("  " + e + "\n")
	}
	return sb.String()
}

func profileToml(top string) string {
	return `
[profiles.p]
harness = "claude"
forward_env = ["ANTHROPIC_BASE_URL"]
` + top + `
[profiles.p.env]
ANTHROPIC_API_KEY = { command = "echo unused" }
MY_FLAG = "1"
`
}

var baseProfile = profileToml("")

func TestRunArgsGoldens(t *testing.T) {
	for _, tc := range []struct {
		name string
		pol  policy.Policy
		toml string
	}{
		{"normal", policy.Policy{}, baseProfile},
		{"blank", policy.Policy{Blank: true}, baseProfile},
		{"stealth", policy.Policy{Stealth: true}, baseProfile},
		{"privileged", policy.Policy{}, profileToml("privileged = true\ndocker_run_args = [\"--device\", \"/dev/fuse\"]")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			spec, err := BuildSpec(f.input(t, tc.pol, tc.toml))
			if err != nil {
				t.Fatal(err)
			}
			testutil.Golden(t, "launch/"+tc.name+".txt", render(spec), map[string]string{f.root: "$ROOT"})
		})
	}
}

func TestEnvOnlyForwardedAndProfileVariables(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PROCESS_ONLY_VAR", "leak")
	in := f.input(t, policy.Policy{}, baseProfile)
	in.HostEnv["PROCESS_ONLY_VAR"] = "leak"
	spec, err := BuildSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"TERM": true, "LANG": true, "LC_ALL": true, "ANTHROPIC_BASE_URL": true,
		"ANTHROPIC_API_KEY": true, "MY_FLAG": true,
		"HOME": true, "AI_BOX_ID": true, "AI_BOX_PROFILE": true, "AI_BOX_HARNESS": true,
		"AI_BOX_UID": true, "AI_BOX_GID": true,
	}
	for _, e := range spec.Env {
		if !allowed[e.Key] {
			t.Errorf("unexpected variable %s", e.Key)
		}
	}
	for _, arg := range spec.RunArgs() {
		if strings.Contains(arg, "key-value") || strings.Contains(arg, "leak") {
			t.Errorf("value in argument list: %s", arg)
		}
	}
}

func TestAdapterEnvOverridesProfile(t *testing.T) {
	f := newFixture(t)
	in := f.input(t, policy.Policy{Stealth: true}, baseProfile)
	in.Profile.Env["DISABLE_TELEMETRY"] = config.Entry{Literal: ptr("0")}
	in.AdapterEnv = map[string]string{"DISABLE_TELEMETRY": "1"}
	spec, _ := BuildSpec(in)
	for _, e := range spec.Env {
		if e.Key == "DISABLE_TELEMETRY" && e.Value != "1" {
			t.Fatalf("profile weakened adapter env: %v", e)
		}
	}
}

func ptr(s string) *string { return &s }

func TestMissingSecretIsAnError(t *testing.T) {
	f := newFixture(t)
	in := f.input(t, policy.Policy{}, baseProfile)
	delete(in.Secrets, "ANTHROPIC_API_KEY")
	if _, err := BuildSpec(in); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %v", err)
	}
	in.Profile.Env["ANTHROPIC_API_KEY"] = config.Entry{Source: in.Profile.Env["ANTHROPIC_API_KEY"].Source, Optional: true}
	if _, err := BuildSpec(in); err != nil {
		t.Fatalf("optional entry should be skipped: %v", err)
	}
}

func TestMountArgQuoting(t *testing.T) {
	got := mountArg(mount.Mount{Host: `/a,b/"c"`, Box: "/t", Mode: "ro"})
	want := `type=bind,"source=/a,b/""c""",target=/t,readonly`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
