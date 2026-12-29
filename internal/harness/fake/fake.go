// Package fake is a test-only harness adapter. It drives a scripted shell
// script in a test image and keeps its transcript as JSON lines. It is
// registered only in binaries that import this package.
package fake

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
)

// Name is the harness name of the fake adapter.
const Name = "fake"

//go:embed layer
var layerFS embed.FS

// Adapter implements harness.Adapter for the fake harness.
type Adapter struct{}

func init() {
	harness.Register(&Adapter{})
	config.Harnesses = append(config.Harnesses, Name)
}

var _ harness.Adapter = (*Adapter)(nil)

func (*Adapter) Name() string { return Name }

func (*Adapter) Layer() harness.ImageLayer {
	sub, err := fs.Sub(layerFS, "layer")
	if err != nil {
		panic(err)
	}
	return harness.ImageLayer{Dockerfile: "Dockerfile", FS: sub, Args: map[string]string{}}
}

func (*Adapter) LatestVersion(context.Context) (string, error) { return "1", nil }

func (*Adapter) InitState(stateDir string, b *box.Box, host harness.HostInfo) error {
	return os.MkdirAll(filepath.Join(stateDir, ".fake"), 0o755)
}

func (*Adapter) PrepareLaunch(harness.LaunchContext) error { return nil }

func (*Adapter) Mounts(lc harness.LaunchContext) ([]mount.Mount, error) {
	return []mount.Mount{{
		Host: filepath.Join(lc.StateDir, ".fake"), Box: "/home/user/.fake", Mode: mount.RW, Kind: mount.KindState,
	}}, nil
}

func (*Adapter) PromptPath() string { return "/home/user/.fake/prompt.md" }

// HostPrompt is a file in the host's home, so tests can control it.
func (*Adapter) HostPrompt(host harness.HostInfo) (string, bool) {
	return filepath.Join(host.Home, ".fake-instructions.md"), true
}

func (*Adapter) Command(lc harness.LaunchContext) []string {
	argv := []string{"fake-harness"}
	switch {
	case lc.Resume:
		argv = append(argv, "--resume", lc.SessionID)
	default:
		argv = append(argv, "--session-id", lc.SessionID)
	}
	if lc.Box != nil {
		argv = append(argv, lc.Box.HarnessArgs...)
	}
	return argv
}

// FakeKeyEnv is the API-key variable of the fake harness, and FakeTokenEnv the
// variable of its stored subscription token. The upstream comes from
// FAKE_UPSTREAM in the host environment, so tests can point the proxy at a
// local server.
const (
	FakeKeyEnv   = "FAKE_API_KEY"
	FakeTokenEnv = "FAKE_OAUTH_TOKEN"
)

// FakeLifetime is how long a stored fake token lasts.
const FakeLifetime = 100 * 24 * time.Hour

// CredentialKinds declares a key only when the host sets it, which no test
// does by accident, and a stored token that exists only when a test stores
// one.
func (*Adapter) CredentialKinds() []harness.CredentialKind {
	route := func(keyEnv string) harness.Route {
		return harness.Route{Mode: harness.RouteBaseURL, BaseURLEnv: "FAKE_BASE_URL", KeyEnv: keyEnv}
	}
	return []harness.CredentialKind{{
		ID: "subscription", Label: "fake subscription", Stored: true, Lifetime: FakeLifetime,
		Upstream: "https://fake.invalid", UpstreamEnv: "FAKE_UPSTREAM", Header: "Authorization",
		Route: route(FakeTokenEnv), Unset: []string{FakeKeyEnv},
		Login: &harness.Login{
			Command: []string{"fake-login"}, Instructions: "fake login", Prompt: "token",
			Check: func(v string) error {
				if len(v) < 10 {
					return errors.New("too short")
				}
				return nil
			},
		},
	}, {
		ID: "api-key", Label: "fake API key", Env: FakeKeyEnv,
		Upstream: "https://fake.invalid", UpstreamEnv: "FAKE_UPSTREAM", Header: "x-api-key",
		Route: route(FakeKeyEnv), Unset: []string{FakeTokenEnv},
	}}
}

func (*Adapter) Env(lc harness.LaunchContext) map[string]string {
	env := map[string]string{}
	if lc.Policy.Stealth {
		env["FAKE_TELEMETRY"] = "off"
	}
	return env
}

func (*Adapter) Session(stateDir string) (harness.Session, bool, error) {
	files, err := filepath.Glob(filepath.Join(stateDir, ".fake", "*.jsonl"))
	if err != nil || len(files) == 0 {
		return harness.Session{}, false, err
	}
	var best string
	var bestTime time.Time
	for _, f := range files {
		if info, err := os.Stat(f); err == nil && (best == "" || info.ModTime().After(bestTime)) {
			best, bestTime = f, info.ModTime()
		}
	}
	return harness.Session{ID: strings.TrimSuffix(filepath.Base(best), ".jsonl"), Files: []string{best}}, true, nil
}

type line struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
}

func (a *Adapter) Title(s harness.Session) (string, error) {
	for m, err := range a.Messages(s) {
		if err != nil {
			return "", err
		}
		if m.Role == "user" {
			return m.Text, nil
		}
	}
	return "", nil
}

func (*Adapter) Messages(s harness.Session) iter.Seq2[harness.Message, error] {
	return func(yield func(harness.Message, error) bool) {
		if len(s.Files) == 0 {
			return
		}
		f, err := os.Open(s.Files[0])
		if err != nil {
			yield(harness.Message{}, err)
			return
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var l line
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			if !yield(harness.Message{Role: l.Role, Text: l.Text, Time: l.Time}, nil) {
				return
			}
		}
	}
}

// Status reads the file that the fake harness script keeps.
func (*Adapter) Status(stateDir string) (harness.Status, error) {
	p := filepath.Join(stateDir, ".fake", "status")
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return harness.Status{State: "unknown"}, nil
	}
	if err != nil {
		return harness.Status{}, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return harness.Status{}, err
	}
	st := harness.Status{State: "unknown", Updated: info.ModTime().UTC()}
	if s := strings.TrimSpace(string(data)); s == "busy" || s == "idle" {
		st.State = s
	}
	return st, nil
}

// Relocate only records the move, because the fake's transcripts don't depend
// on the box path.
func (*Adapter) Relocate(stateDir, oldBox, newBox string) error {
	f, err := os.OpenFile(filepath.Join(stateDir, ".fake", "relocations"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s %s\n", oldBox, newBox)
	return err
}

// NewAccountRules is the version of the fake's rules, which change nothing.
func (*Adapter) NewAccountRules() int { return 1 }

// PrepareForNewAccount does nothing, because the fake's transcripts don't
// depend on an account.
func (*Adapter) PrepareForNewAccount(harness.Session, harness.PrepareOptions) (harness.Prepared, error) {
	return harness.Prepared{}, nil
}

// StatusHooks makes the fake harness script call ai-box-status.
func (*Adapter) StatusHooks(harness.LaunchContext) (harness.Contribution, error) {
	return harness.Contribution{Env: map[string]string{"FAKE_STATUS_HOOKS": "1"}}, nil
}
