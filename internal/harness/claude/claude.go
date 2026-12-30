// Package claude is the harness adapter for Claude Code.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// Name is the harness name used in profiles and box.json.
const Name = "claude"

// Package is the npm package that provides Claude Code.
const Package = "@anthropic-ai/claude-code"

// BoxHome is the home folder of the container user.
const BoxHome = "/home/user"

// Adapter implements harness.Adapter for Claude Code.
type Adapter struct {
	// RegistryURL is the npm registry base URL.
	RegistryURL string
	// HTTP is the client used for version lookups.
	HTTP *http.Client
}

func init() { harness.Register(&Adapter{}) }

var _ harness.Adapter = (*Adapter)(nil)

func (*Adapter) Name() string { return Name }

// Layer names the harness Dockerfile. The version is filled in by the image
// builder.
func (*Adapter) Layer() harness.ImageLayer {
	return harness.ImageLayer{Dockerfile: "docker/claude.Dockerfile", Args: map[string]string{"CLAUDE_VERSION": ""}}
}

// LatestVersion asks the npm registry for the newest Claude Code version.
func (a *Adapter) LatestVersion(ctx context.Context) (string, error) {
	base := a.RegistryURL
	if base == "" {
		base = "https://registry.npmjs.org"
	}
	client := a.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	url := strings.TrimSuffix(base, "/") + "/" + strings.Replace(Package, "/", "%2f", 1) + "/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npm registry answered %s", resp.Status)
	}
	var body struct{ Version string }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.Version == "" {
		return "", errors.New("npm registry gave no version")
	}
	return body.Version, nil
}

// PromptPath is where Claude Code reads its global prompt in the box.
func (*Adapter) PromptPath() string { return BoxHome + "/.claude/CLAUDE.md" }

// HostPrompt is ~/.claude/CLAUDE.md, whose @ imports are followed.
func (*Adapter) HostPrompt(host harness.HostInfo) (string, bool) {
	if host.Check() != nil {
		return "", false
	}
	return filepath.Join(host.Home, ".claude", "CLAUDE.md"), true
}

// Command is the container command. A new box names its session with
// --session-id so that ai-box knows the ID from the start.
func (*Adapter) Command(lc harness.LaunchContext) []string {
	argv := []string{"claude", "--dangerously-skip-permissions"}
	switch {
	case lc.Resume && lc.SessionID != "":
		argv = append(argv, "--resume", lc.SessionID)
	case lc.Resume:
		argv = append(argv, "--continue")
	case lc.SessionID != "":
		argv = append(argv, "--session-id", lc.SessionID)
	}
	if lc.Box != nil {
		argv = append(argv, lc.Box.HarnessArgs...)
	}
	return argv
}

// KeyEnv is the variable that holds the Anthropic API key.
const KeyEnv = "ANTHROPIC_API_KEY"

// OAuthTokenEnv is the variable that holds a subscription token.
const OAuthTokenEnv = "CLAUDE_CODE_OAUTH_TOKEN"

// Credential kinds.
const (
	KindSubscription = "subscription"
	KindAPIKey       = "api-key"
)

// SubscriptionLifetime is how long a token of `claude setup-token` lasts.
const SubscriptionLifetime = 365 * 24 * time.Hour

// CredentialKinds are the Claude subscription and the API key, in that order.
//
// With a subscription, Claude Code reads the token from CLAUDE_CODE_OAUTH_TOKEN
// and sends it as a Bearer token, together with the anthropic-beta list that
// it chooses itself, to ANTHROPIC_BASE_URL. The variables that rank above that
// token are not passed to the box.
//
// With an API key, Claude Code sends the key in x-api-key.
func (*Adapter) CredentialKinds() []harness.CredentialKind {
	route := func(keyEnv string) harness.Route {
		return harness.Route{Mode: harness.RouteBaseURL, BaseURLEnv: "ANTHROPIC_BASE_URL", KeyEnv: keyEnv}
	}
	return []harness.CredentialKind{{
		ID: KindSubscription, Label: "Claude subscription", Stored: true, Lifetime: SubscriptionLifetime,
		Upstream: "https://api.anthropic.com", UpstreamEnv: "ANTHROPIC_BASE_URL", Header: "Authorization",
		Route: route(OAuthTokenEnv),
		Unset: []string{KeyEnv, "ANTHROPIC_AUTH_TOKEN"},
		Login: &harness.Login{
			Command: []string{"claude", "setup-token"},
			Instructions: "Claude Code's own login runs in a throwaway container now. Complete the sign-in in your browser;\n" +
				"when Claude Code prints a token, copy it. You paste it into ai-box afterwards.",
			Prompt: "Paste the token (nothing is shown as you type)",
			Check:  checkSubscriptionToken,
		},
	}, {
		ID: KindAPIKey, Label: "Anthropic API key", Env: KeyEnv,
		Upstream: "https://api.anthropic.com", UpstreamEnv: "ANTHROPIC_BASE_URL", Header: "x-api-key",
		Route: route(KeyEnv),
		Unset: []string{OAuthTokenEnv, "ANTHROPIC_AUTH_TOKEN"},
	}}
}

// checkSubscriptionToken accepts what looks like a token of setup-token: one
// word of at least 40 characters from the alphabet of such tokens.
func checkSubscriptionToken(v string) error {
	if len(v) < 40 {
		return errors.New("that is too short to be a token of `claude setup-token`")
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.' || r == '~' || r == '+' || r == '/' || r == '=':
		default:
			return errors.New("that contains characters that a token of `claude setup-token` doesn't have; paste only the token")
		}
	}
	return nil
}

// Env turns off telemetry and error reporting in stealth boxes.
func (*Adapter) Env(lc harness.LaunchContext) map[string]string {
	env := map[string]string{}
	if lc.Policy.Stealth {
		env["DISABLE_TELEMETRY"] = "1"
		env["DISABLE_ERROR_REPORTING"] = "1"
		env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	}
	return env
}

// Relocate moves the project folder of the old box path to the one of the
// new box path under .claude/projects. That folder holds the transcripts,
// their sidecar folders and the memory folder. It refuses when the new
// folder already has an entry of the same name, so a transcript with the same
// session ID is never overwritten.
func (*Adapter) Relocate(stateDir, oldBox, newBox string) error {
	if oldBox == newBox {
		return nil
	}
	projects := filepath.Join(stateDir, ".claude", "projects")
	from := filepath.Join(projects, EncodePath(oldBox))
	to := filepath.Join(projects, EncodePath(newBox))
	entries, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if from == to {
		return nil
	}
	for _, e := range entries {
		if _, err := os.Lstat(filepath.Join(to, e.Name())); err == nil {
			return fmt.Errorf("claude: %s already has %s, which the move would overwrite", to, e.Name())
		}
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return os.Remove(from)
}

// StatusHooks generates a settings file whose hooks call ai-box-status. The
// file is passed with --settings, because the host's settings.json is mounted
// read-only. It also skips the bypass-permissions warning, since every box
// runs with --dangerously-skip-permissions.
func (*Adapter) StatusHooks(lc harness.LaunchContext) (harness.Contribution, error) {
	hook := func(state string) []any {
		return []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "ai-box-status " + state}}}}
	}
	settings := map[string]any{
		"skipDangerousModePermissionPrompt": true,
		"hooks": map[string]any{
			"UserPromptSubmit": hook("busy"),
			"Stop":             hook("idle"),
			"SessionStart":     hook("idle"),
		},
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return harness.Contribution{}, err
	}
	return harness.Contribution{
		Args:  []string{"--settings", harness.BoxHookDir + "/settings.json"},
		Files: map[string][]byte{"settings.json": append(data, '\n')},
	}, nil
}
