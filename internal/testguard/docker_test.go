package testguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// script writes an executable shell script and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeDaemon is a docker client whose daemon reports the given labels.
func fakeDaemon(t *testing.T, labels string) string {
	return script(t, `case "$1" in info) printf '%s\n' `+labels+`;; *) exit 1;; esac`)
}

func TestCheckDockerRefusals(t *testing.T) {
	const host = "tcp://127.0.0.1:23750"
	good := fakeDaemon(t, "'"+DaemonLabel+"'")
	cases := []struct {
		name    string
		bin     string
		host    string
		want    string
		context string
		refused string // substring of the error, empty when allowed
	}{
		{"test daemon", good, host, host, "", ""},
		{"no test host", good, host, "", "", EnvTestDockerHost},
		{"default socket", good, "", host, "", "isn't the test daemon"},
		{"other host", good, "unix:///var/run/docker.sock", host, "", "isn't the test daemon"},
		{"same real socket", good, "unix:///var/run/docker.sock", "unix:///var/run/docker.sock", "", "tcp://127.0.0.1"},
		{"remote host", good, "tcp://10.0.0.5:2375", "tcp://10.0.0.5:2375", "", "tcp://127.0.0.1"},
		{"docker context", good, host, host, "orbstack", "DOCKER_CONTEXT"},
		{"daemon without the label", fakeDaemon(t, "'other=1'"), host, host, "", "label"},
		{"unreachable daemon", script(t, "exit 1"), host, host, "", "cannot ask"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", c.host)
			t.Setenv(EnvTestDockerHost, c.want)
			t.Setenv("DOCKER_CONTEXT", c.context)
			err := CheckDocker(c.bin)
			if c.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Fatalf("error = %v, want one mentioning %q", err, c.refused)
			}
		})
	}
}

func TestFakeDockerNeedsNoDaemon(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv(EnvTestDockerHost, "")
	bin := script(t, `[ "$1" = `+FakeFlag+` ] && echo `+FakeHandshake)
	if err := CheckDocker(bin); err != nil {
		t.Fatal(err)
	}
}
