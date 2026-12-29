package launch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/github"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/prompt"
	"github.com/johanrosenkilde/ai-box/internal/repo"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

// BoxStatusDir is where the status folder appears in the container.
const BoxStatusDir = "/run/ai-box/status"

// StatusOptions configures the status poll of the launcher.
type StatusOptions struct {
	// Interval is the time between polls. The default is five seconds.
	Interval time.Duration
	// Now is the clock of the poll. The default is time.Now.
	Now func() time.Time
	// Tick replaces the ticker, so tests can drive the poll by hand. The
	// returned function stops it.
	Tick func(interval time.Duration) (<-chan time.Time, func())
}

func (o StatusOptions) interval() time.Duration {
	if o.Interval > 0 {
		return o.Interval
	}
	return 5 * time.Second
}

func (o StatusOptions) ticker() (<-chan time.Time, func()) {
	if o.Tick != nil {
		return o.Tick(o.interval())
	}
	t := time.NewTicker(o.interval())
	return t.C, t.Stop
}

// prepareRunFolder writes the generated files of a launch to the run folder
// and returns the mounts and environment variables that go with them.
func (l *Launcher) prepareRunFolder(ctx context.Context, ln *launch, lc harness.LaunchContext, plan []mount.Mount) ([]mount.Mount, map[string]string, error) {
	env := map[string]string{"AI_BOX_SESSION": lc.SessionID}
	statusDir := l.Store.StatusDir(ln.b.ID)
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		return nil, nil, err
	}
	mounts := []mount.Mount{{Host: statusDir, Box: BoxStatusDir, Mode: mount.RW, Kind: mount.KindRun}}

	contrib, err := ln.adapter.StatusHooks(lc)
	if err != nil {
		return nil, nil, err
	}
	ln.contrib = contrib
	if len(contrib.Files) > 0 {
		dir := filepath.Join(lc.RunDir, "harness")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, err
		}
		for name, data := range contrib.Files {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
				return nil, nil, err
			}
		}
		mounts = append(mounts, mount.Mount{Host: dir, Box: harness.BoxHookDir, Mode: mount.RO, Kind: mount.KindRun})
	}
	gm, genv, err := l.githubFiles(ctx, ln, lc, plan)
	if err != nil {
		return nil, nil, err
	}
	mounts = append(mounts, gm...)
	for k, v := range genv {
		env[k] = v
	}
	for k, v := range l.gitIdentity(ctx) {
		env[k] = v
	}
	pm, err := l.promptMounts(ln, lc, plan)
	if err != nil {
		return nil, nil, err
	}
	return append(mounts, pm...), env, nil
}

// withHookArgs inserts the status hook arguments after the command name.
func withHookArgs(command, args []string) []string {
	if len(args) == 0 || len(command) == 0 {
		return command
	}
	out := append([]string{command[0]}, args...)
	return append(out, command[1:]...)
}

// startStatus writes the first status, starts the poll and returns the
// function that stops the poll.
func (l *Launcher) startStatus(ctx context.Context, ln *launch, lc harness.LaunchContext) func() {
	p := l.poller(ln, lc.SessionID)
	ln.poller = p
	if err := p.Start(); err != nil {
		l.warnf("writing the status file: %v", err)
		return func() {}
	}
	tick, stopTick := l.Status.ticker()
	pctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-pctx.Done():
				return
			case <-tick:
				if err := p.Poll(); err != nil {
					l.warnf("status poll: %v", err)
				}
				l.syncTitle(ln)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		stopTick()
	}
}

func (l *Launcher) poller(ln *launch, session string) *status.Poller {
	return &status.Poller{
		Dir:      l.Store.StatusDir(ln.b.ID),
		StateDir: l.boxes(ln).StateDir(ln.b.ID),
		Session:  session,
		Source:   ln.adapter,
		Now:      l.Status.Now,
		OnChange: func(string, time.Time) {
			at := time.Now().UTC()
			if l.Status.Now != nil {
				at = l.Status.Now().UTC()
			}
			if _, err := l.boxes(ln).Update(ln.b.ID, func(b *box.Box) { b.LastActiveAt = at }); err != nil {
				l.warnf("saving box: %v", err)
			}
		},
	}
}

// syncTitle copies the harness's title into box.json while the box runs.
func (l *Launcher) syncTitle(ln *launch) {
	s, ok, err := ln.adapter.Session(l.boxes(ln).StateDir(ln.b.ID))
	if err != nil || !ok {
		return
	}
	t, err := ln.adapter.Title(s)
	if err != nil || t == "" {
		return
	}
	_, err = l.boxes(ln).Update(ln.b.ID, func(b *box.Box) {
		if b.TitleSource == box.TitleFromHarness {
			b.Title = t
		}
	})
	if err != nil {
		l.warnf("saving box: %v", err)
	}
}

// finishStatus writes the stopped state.
func (l *Launcher) finishStatus(ln *launch) {
	p := ln.poller
	if p == nil {
		p = l.poller(ln, ln.b.SessionID)
	}
	if err := p.Stop(); err != nil {
		l.warnf("writing the status file: %v", err)
	}
}

// promptMounts composes the prompt file and returns the mount for it and for
// the files that the host's instructions import.
func (l *Launcher) promptMounts(ln *launch, lc harness.LaunchContext, plan []mount.Mount) ([]mount.Mount, error) {
	in := prompt.Input{Harness: ln.adapter.Name(), Omit: ln.prof.Prompt.Omit}
	for _, m := range plan {
		switch m.Kind {
		case mount.KindPrimary, mount.KindUser, mount.KindProfile:
			pm := prompt.Mount{Box: m.Box, Mode: m.Mode}
			if m.Generate == nil {
				pm.Host = m.Host
				if m.Volume != "" {
					pm.Host = ""
				}
			}
			in.Mounts = append(in.Mounts, pm)
		}
	}
	for _, t := range ln.prof.Prompt.Texts {
		in.ProfileParts = append(in.ProfileParts, t)
	}
	for _, f := range ln.prof.Prompt.Files {
		if !filepath.IsAbs(f) {
			f = filepath.Join(l.Paths.Config, f)
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("profile %q prompt file: %w", ln.prof.Name, err)
		}
		in.ProfileParts = append(in.ProfileParts, string(data))
	}

	var out []mount.Mount
	hostFile, imports := ln.adapter.HostPrompt(l.Host)
	if data, err := os.ReadFile(hostFile); err == nil && !contains(in.Omit, "host") {
		in.HostFile = string(data)
		if imports {
			imps, warns := prompt.ResolveImports(hostFile, l.Host.Home)
			for _, w := range warns {
				l.warnf("%s", w)
			}
			for _, im := range imps {
				if visible(plan, im) {
					continue
				}
				out = append(out, mount.Mount{Host: im.Host, Box: im.Box, Mode: mount.RO, Kind: mount.KindRun})
			}
		}
	}
	text, err := prompt.Compose(in)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(lc.RunDir, "prompt.md")
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		return nil, err
	}
	return append([]mount.Mount{{Host: file, Box: ln.adapter.PromptPath(), Mode: mount.RO, Kind: mount.KindRun}}, out...), nil
}

// visible reports whether an imported file already shows up in the box
// through one of the planned mounts.
func visible(plan []mount.Mount, im prompt.Import) bool {
	for _, m := range plan {
		if m.Host == "" {
			continue
		}
		if m.Box == im.Box {
			return true
		}
		rel, err := filepath.Rel(m.Box, im.Box)
		if err == nil && !strings.HasPrefix(rel, "..") && filepath.Join(m.Host, rel) == im.Host {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (l *Launcher) git(ctx context.Context, dir string, args ...string) (string, error) {
	if l.Git != nil {
		return l.Git(ctx, dir, args...)
	}
	return repo.ExecGit(ctx, dir, args...)
}

// RefreshRepo detects the repo of the box's primary folder again and stores
// it in b, without saving. A blank box has no repo, and a missing primary
// folder keeps the repo it has. The launcher calls it at launch, at resume
// and when the box exits; the restart after an F1 change calls it too.
func (l *Launcher) RefreshRepo(ctx context.Context, b *box.Box) {
	if b.Blank || b.Stealth {
		return
	}
	if _, err := os.Stat(b.Primary.Host); err != nil {
		return
	}
	r := repo.Detect(ctx, l.git, b.Primary.Host)
	b.Repo = &r
}

// gitIdentity returns the git author and committer variables from the host's
// git configuration.
func (l *Launcher) gitIdentity(ctx context.Context) map[string]string {
	env := map[string]string{}
	if name, err := l.git(ctx, "", "config", "--get", "user.name"); err == nil && name != "" {
		env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = name, name
	}
	if email, err := l.git(ctx, "", "config", "--get", "user.email"); err == nil && email != "" {
		env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = email, email
	}
	return env
}

// githubFiles writes the token file and the git credential configuration.
// A token comes from the profile's GITHUB_TOKEN when it sets one, and from
// the provider otherwise. Stealth boxes ask no provider.
func (l *Launcher) githubFiles(ctx context.Context, ln *launch, lc harness.LaunchContext, plan []mount.Mount) ([]mount.Mount, map[string]string, error) {
	env := map[string]string{}
	var tok github.Token
	if e, ok := ln.prof.Env["GITHUB_TOKEN"]; ok {
		if e.Literal != nil {
			tok.Value = *e.Literal
		} else {
			tok.Value = ln.secrets["GITHUB_TOKEN"]
		}
	} else if l.GitHub != nil && !ln.pol.Stealth {
		var repos []string
		for _, m := range plan {
			if m.Mode != mount.RW || m.Host == "" || m.Generate != nil {
				continue
			}
			if url, err := l.git(ctx, m.Host, "remote", "get-url", "origin"); err == nil {
				if r, ok := github.RepoFromRemote(url); ok {
					repos = append(repos, r)
				}
			}
		}
		t, ok, err := l.GitHub.Token(ctx, github.TokenRequest{BoxID: ln.b.ID, Repos: repos, Resume: lc.Resume})
		if err != nil {
			l.warnf("getting a GitHub token: %v", err)
		} else if ok {
			tok = t
			env["GITHUB_TOKEN"] = t.Value
		}
	}
	if tok.Value == "" {
		return nil, nil, nil
	}
	dir := filepath.Join(lc.RunDir, "github")
	if err := github.WriteFiles(dir, tok); err != nil {
		return nil, nil, err
	}
	env["GIT_CONFIG_GLOBAL"] = github.GitConfigPath
	return []mount.Mount{{Host: dir, Box: github.BoxDir, Mode: mount.RO, Kind: mount.KindRun}}, env, nil
}
