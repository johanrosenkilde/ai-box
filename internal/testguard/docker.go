package testguard

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// fakeHandshake is what internal/fakedocker prints for FakeFlag.
const (
	FakeFlag      = "--ai-box-fake-docker"
	FakeHandshake = "ai-box-fake-docker"
)

var (
	verifyMu sync.Mutex
	verified = map[string]error{}
)

// CheckDocker returns an error when the guard is active and binary would talk
// to a Docker daemon other than the test daemon. A fake docker binary, which
// talks to no daemon, is always allowed. A real one needs DOCKER_HOST to be
// the address in AI_BOX_TEST_DOCKER_HOST, no Docker context, mutual TLS
// (DOCKER_TLS_VERIFY=1 with DOCKER_CERT_PATH inside the temp folder), and a
// daemon that reports the test label.
func CheckDocker(binary string) error {
	if !Active() {
		return nil
	}
	verifyMu.Lock()
	defer verifyMu.Unlock()
	key := strings.Join([]string{binary, os.Getenv("DOCKER_HOST"), os.Getenv(EnvTestDockerHost), os.Getenv("DOCKER_CONTEXT"), os.Getenv("DOCKER_TLS_VERIFY"), os.Getenv("DOCKER_CERT_PATH")}, "\x00")
	if err, ok := verified[key]; ok {
		return err
	}
	err := checkDocker(binary)
	verified[key] = err
	return err
}

func checkDocker(binary string) error {
	if isFake(binary) {
		return nil
	}
	host := os.Getenv("DOCKER_HOST")
	want := os.Getenv(EnvTestDockerHost)
	switch {
	case want == "":
		return fmt.Errorf("refusing to use Docker: the test guard is active and %s isn't set; run Docker tests through scripts/test-docker.sh", EnvTestDockerHost)
	case host != want:
		return fmt.Errorf("refusing to use Docker: DOCKER_HOST (%q) isn't the test daemon %q", host, want)
	case os.Getenv("DOCKER_CONTEXT") != "":
		return fmt.Errorf("refusing to use Docker: DOCKER_CONTEXT is set")
	}
	if os.Getenv("DOCKER_TLS_VERIFY") != "1" {
		return fmt.Errorf("refusing to use Docker: DOCKER_TLS_VERIFY must be 1; the test daemon requires a client certificate")
	}
	if certs := os.Getenv("DOCKER_CERT_PATH"); certs == "" || !InTempDir(certs) {
		return fmt.Errorf("refusing to use Docker: DOCKER_CERT_PATH (%q) must be inside the test folder %s", certs, os.TempDir())
	}
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "tcp" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return fmt.Errorf("refusing to use Docker: the test daemon must be a tcp://127.0.0.1 address, not %q", host)
	}
	out, err := exec.Command(binary, "info", "--format", "{{range .Labels}}{{println .}}{{end}}").Output()
	if err != nil {
		return fmt.Errorf("refusing to use Docker: cannot ask the daemon at %s for its labels: %w", host, err)
	}
	for _, l := range strings.Fields(string(out)) {
		if l == DaemonLabel {
			return nil
		}
	}
	return fmt.Errorf("refusing to use Docker: the daemon at %s isn't the test daemon (label %s is missing)", host, DaemonLabel)
}

// isFake runs the binary with FakeFlag. A real docker binary rejects the flag
// without contacting a daemon.
func isFake(binary string) bool {
	cmd := exec.Command(binary, FakeFlag)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == FakeHandshake
}
