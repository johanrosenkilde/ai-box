// Package github supplies the box with a GitHub token and the git credential
// configuration that uses it.
package github

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// BoxDir is where the GitHub files appear in the container.
const BoxDir = "/run/ai-box/github"

// TokenRequest says what the token is for.
type TokenRequest struct {
	BoxID string
	// Repos holds owner/name of the origin remotes found in rw mounts.
	Repos  []string
	Resume bool
}

// Token is a GitHub token.
type Token struct {
	Value  string
	Expiry time.Time // zero when unknown
}

// TokenProvider hands out tokens. A later provider can broker short-lived,
// repo-scoped tokens.
type TokenProvider interface {
	// Token returns ok=false when the provider has no token, for example
	// when the user isn't logged in.
	Token(ctx context.Context, req TokenRequest) (tok Token, ok bool, err error)
}

// GH is a TokenProvider that runs `gh auth token` on the host.
type GH struct {
	// Run returns the output of `gh auth token`. The default runs gh.
	Run func(ctx context.Context) (string, error)
}

// Token implements TokenProvider.
func (g GH) Token(ctx context.Context, _ TokenRequest) (Token, bool, error) {
	run := g.Run
	if run == nil {
		run = runGH
	}
	out, err := run(ctx)
	if err != nil {
		return Token{}, false, nil
	}
	v := strings.TrimSpace(out)
	if v == "" {
		return Token{}, false, nil
	}
	return Token{Value: v}, true, nil
}

func runGH(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	return string(out), err
}

// gitConfig configures git to read the token file for github.com only.
const gitConfig = `[credential "https://github.com"]
	helper = "!f() { test \"$1\" = get || exit 0; echo username=x-access-token; echo \"password=$(cat ` + BoxDir + `/token)\"; }; f"
`

// GitConfigPath is where git finds the configuration in the container.
const GitConfigPath = BoxDir + "/gitconfig"

// WriteFiles writes the token file and the git configuration to dir. The
// token file is replaced atomically, so a provider can refresh it while the
// box runs.
func WriteFiles(dir string, tok Token) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "gitconfig"), []byte(gitConfig), 0o644); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".token-*")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(tok.Value); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	// The container user has the host's UID, but a mounted file may be read
	// by other users on the host, so the token stays private to the owner.
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "token"))
}

var remoteRe = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([^/]+)/([^/]+?)(?:\.git)?/?$`)

// RepoFromRemote returns owner/name for a GitHub remote URL.
func RepoFromRemote(url string) (string, bool) {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return "", false
	}
	return m[1] + "/" + m[2], true
}
