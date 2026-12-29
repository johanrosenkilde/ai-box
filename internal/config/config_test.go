package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, toml string) *Config {
	t.Helper()
	c, err := Parse([]byte(toml), "/cfg")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func resolve(t *testing.T, toml, name string) *Resolved {
	t.Helper()
	r, err := parse(t, toml).Resolve(name)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func literal(e Entry) string {
	if e.Literal == nil {
		return "<source>"
	}
	return *e.Literal
}

const layered = `
forward_env = ["TOP"]
[env]
A = "top"
B = "top"
C = "top"
[mounts]
"~/.npmrc" = { file = "/a" }
"~/.gitconfig" = { file = "/b" }

[profiles.root]
harness = "claude"
forward_env = ["ROOT", "TOP"]
[profiles.root.env]
B = "root"
C = "root"
[profiles.root.prompt]
text = "root text"

[profiles.child]
extends = "root"
[profiles.child.env]
C = "child"
D = "child"
[profiles.child.prompt]
text = "child text"
files = ["/p.md"]
omit = ["host"]
[profiles.child.mounts]
"~/.npmrc" = false
`

func TestLayeringOrder(t *testing.T) {
	r := resolve(t, layered, "child")
	got := map[string]string{}
	for k, e := range r.Env {
		got[k] = literal(e)
	}
	want := map[string]string{"A": "top", "B": "root", "C": "child", "D": "child"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(r.Chain, []string{"root", "child"}) || r.Harness != "claude" {
		t.Fatalf("chain %v harness %s", r.Chain, r.Harness)
	}
	wantFwd := append(append([]string{}, BuiltinForward...), "TOP", "ROOT")
	if !reflect.DeepEqual(r.Forward, wantFwd) {
		t.Fatalf("forward = %v, want %v", r.Forward, wantFwd)
	}
	if !reflect.DeepEqual(r.Prompt.Texts, []string{"root text", "child text"}) {
		t.Fatalf("prompt texts = %v", r.Prompt.Texts)
	}
	if !reflect.DeepEqual(r.Prompt.Omit, []string{"host"}) || !reflect.DeepEqual(r.Prompt.Files, []string{"/p.md"}) {
		t.Fatalf("prompt = %+v", r.Prompt)
	}
}

func TestFalseRemovesEntries(t *testing.T) {
	r := resolve(t, layered, "child")
	if _, ok := r.Mounts[BoxHome+"/.npmrc"]; ok {
		t.Fatalf("mount should be removed")
	}
	if e, ok := r.Mounts[BoxHome+"/.gitconfig"]; !ok || e.Mode != "ro" {
		t.Fatalf("gitconfig mount = %+v %v", e, ok)
	}

	r = resolve(t, `
[env]
GITHUB_TOKEN = "x"
[profiles.p]
harness = "claude"
[profiles.p.env]
GITHUB_TOKEN = false
`, "p")
	if _, ok := r.Env["GITHUB_TOKEN"]; ok {
		t.Fatalf("env var should be unset")
	}
}

func TestTrueIsRejected(t *testing.T) {
	c := parse(t, "[profiles.p]\nharness=\"claude\"\n[profiles.p.env]\nX = true\n")
	if _, err := c.Resolve("p"); err == nil {
		t.Fatalf("expected an error")
	}
}

func TestChainErrors(t *testing.T) {
	c := parse(t, `
[profiles.a]
extends = "b"
[profiles.b]
extends = "a"
[profiles.orphan]
extends = "nope"
harness = "claude"
[profiles.noharness]
`)
	for name, want := range map[string]string{
		"a":         "cycle",
		"orphan":    "missing profile",
		"noharness": "no harness",
		"zzz":       "no such profile",
	} {
		_, err := c.Resolve(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
}

func TestUnknownKeys(t *testing.T) {
	c := parse(t, `
[profiles.good]
harness = "claude"
[profiles.bad]
harness = "claude"
bogus = 1
[profiles.child]
extends = "bad"
`)
	if _, err := c.Resolve("good"); err != nil {
		t.Fatalf("good profile must stay valid: %v", err)
	}
	for _, n := range []string{"bad", "child"} {
		if _, err := c.Resolve(n); err == nil || !strings.Contains(err.Error(), "bogus") {
			t.Errorf("%s: err = %v", n, err)
		}
	}
	if _, err := Parse([]byte("nonsense = 1"), "/cfg"); err == nil {
		t.Fatalf("unknown top-level key must be an error")
	}
}

func TestProfileSettings(t *testing.T) {
	r := resolve(t, `
update_interval = "24h"
base_dockerfile = "base.Dockerfile"
[profiles.docker]
harness = "claude"
privileged = true
docker_run_args = ["--device", "/dev/fuse"]
custom_dockerfile = "Dockerfile.dind"
update_interval = "1h"
`, "docker")
	if !r.Privileged || !reflect.DeepEqual(r.DockerRunArgs, []string{"--device", "/dev/fuse"}) {
		t.Fatalf("%+v", r)
	}
	if r.CustomDockerfile != "/cfg/Dockerfile.dind" || r.UpdateInterval != time.Hour {
		t.Fatalf("dockerfile %s interval %s", r.CustomDockerfile, r.UpdateInterval)
	}
	c := parse(t, `base_dockerfile = "base.Dockerfile"`)
	if c.BaseDockerfile != "/cfg/base.Dockerfile" {
		t.Fatalf("base = %s", c.BaseDockerfile)
	}
}

func TestMountTargetsAndSources(t *testing.T) {
	r := resolve(t, `
[profiles.p]
harness = "claude"
[profiles.p.mounts]
"~/.npmrc" = { file = "~/.npmrc", optional = true }
"rel/x" = { command = "echo hi", mode = "rw" }
"/abs/y" = { env = "FOO" }
`, "p")
	for _, target := range []string{BoxHome + "/.npmrc", BoxHome + "/rel/x", "/abs/y"} {
		if _, ok := r.Mounts[target]; !ok {
			t.Errorf("missing target %s in %v", target, r.Mounts)
		}
	}
	if !r.Mounts[BoxHome+"/.npmrc"].Optional || r.Mounts[BoxHome+"/rel/x"].Mode != "rw" {
		t.Fatalf("options lost: %+v", r.Mounts)
	}
}

func TestEntryErrorsDoNotContainValues(t *testing.T) {
	c := parse(t, "[profiles.p]\nharness=\"claude\"\n[profiles.p.env]\nX = { env = \"A\", file = \"SECRET123\" }\n")
	_, err := c.Resolve("p")
	if err == nil {
		t.Fatalf("expected an error for two source keys")
	}
}

func TestDefaultProfileBuiltin(t *testing.T) {
	c := parse(t, "")
	r, err := c.Resolve("default")
	if err != nil || r.Harness != "claude" {
		t.Fatalf("builtin default: %v %+v", err, r)
	}
	if got := c.ChooseProfile("", ""); got != "default" {
		t.Fatalf("choose = %s", got)
	}
}

func TestChooseProfile(t *testing.T) {
	c := parse(t, `default_profile = "x"`)
	for _, tc := range []struct{ flag, env, want string }{
		{"", "", "x"}, {"", "e", "e"}, {"f", "e", "f"},
	} {
		if got := c.ChooseProfile(tc.flag, tc.env); got != tc.want {
			t.Errorf("%+v -> %s", tc, got)
		}
	}
}

func TestLoadWarnsOnWorldReadable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	os.WriteFile(p, []byte(""), 0o644)
	c, err := Load(dir)
	if err != nil || len(c.Warnings) != 1 {
		t.Fatalf("warnings = %v err = %v", c, err)
	}
	os.Chmod(p, 0o600)
	c, _ = Load(dir)
	if len(c.Warnings) != 0 {
		t.Fatalf("unexpected warnings %v", c.Warnings)
	}
	c, err = Load(t.TempDir())
	if err != nil || c == nil {
		t.Fatalf("missing file should give an empty config: %v", err)
	}
}
