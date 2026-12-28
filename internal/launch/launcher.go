package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/github"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/report"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

// ErrUsage marks launch errors that are caused by the request itself.
var ErrUsage = errors.New("usage")

// Launcher runs boxes. Everything it touches outside the process is behind a
// field, so tests can replace it.
type Launcher struct {
	Paths  paths.Paths
	Store  *box.Store
	Docker docker.Runner
	Config *config.Config
	Images *image.Builder

	Host    harness.HostInfo
	HostEnv map[string]string // the host environment; only forwarded names are used
	Cwd     string

	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// TTY is true when the container should get a terminal.
	TTY bool

	// GitHub provides tokens. When nil, no token is given.
	GitHub github.TokenProvider
	// Git runs git on the host in dir and returns its output. The default
	// runs the git command.
	Git func(ctx context.Context, dir string, args ...string) (string, error)

	// Prompter asks about missing mounts on resume. When nil, a missing
	// mount is an error.
	Prompter MountPrompter

	// Hooks for the parts of a launch that run alongside the container.
	Status StatusOptions
}

// NewRequest is `ai-box new`.
type NewRequest struct {
	Profile     string
	Mounts      []string // -m arguments
	Blank       bool
	Stealth     bool
	Title       string
	HarnessArgs []string
}

// ResumeRequest is `ai-box resume`.
type ResumeRequest struct {
	Box     string // ID prefix or exact title
	Profile string
}

// ShortID is the form of a box ID that is shown to people.
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (l *Launcher) infof(format string, args ...any) {
	fmt.Fprintf(l.Stderr, "ai-box: "+format+"\n", args...)
}

func (l *Launcher) warnf(format string, args ...any) {
	fmt.Fprintf(l.Stderr, "warn: "+format+"\n", args...)
}

// launch is the state of one box launch.
type launch struct {
	b       *box.Box
	prof    *config.Resolved
	adapter harness.Adapter
	pol     policy.Policy
	secrets map[string]string
	isNew   bool
	started bool
	contrib harness.Contribution
	poller  *status.Poller
}

func (l *Launcher) profile(flag string) (*config.Resolved, harness.Adapter, error) {
	name := l.Config.ChooseProfile(flag, l.HostEnv["AI_BOX_PROFILE"])
	prof, err := l.Config.Resolve(name)
	if err != nil {
		return nil, nil, err
	}
	a, err := harness.Get(prof.Harness)
	if err != nil {
		return nil, nil, err
	}
	return prof, a, nil
}

// New creates a box and runs it. It returns the harness's exit code.
func (l *Launcher) New(ctx context.Context, req NewRequest) (int, error) {
	if req.Stealth {
		return 0, fmt.Errorf("%w: stealth boxes are not available yet", ErrUsage)
	}
	prof, adapter, err := l.profile(req.Profile)
	if err != nil {
		return 0, err
	}
	l.sweepContainers(ctx)
	secrets, err := l.resolveSecrets(ctx, prof)
	if err != nil {
		return 0, err
	}

	id := uuid.NewString()
	b := box.Box{
		ID:          id,
		Harness:     prof.Harness,
		Profile:     prof.Name,
		Title:       req.Title,
		TitleSource: box.TitleFromHarness,
		Blank:       req.Blank,
		SessionID:   uuid.NewString(),
		HarnessArgs: req.HarnessArgs,
	}
	if req.Title != "" {
		b.TitleSource = box.TitleFromUser
	}
	taken := map[string]bool{}
	if req.Blank {
		b.Primary = box.Mount{Host: l.Store.WorkDir(id), Box: path(mount.BoxRoot, mount.BlankName), Mode: box.ModeRW}
	} else {
		host := l.Cwd
		b.Primary = box.Mount{Host: host, Box: mount.BoxPath(host, taken), Mode: box.ModeRW}
	}
	taken[b.Primary.Box] = true
	for _, arg := range req.Mounts {
		host, mode, err := mount.ParseSpec(arg, l.Cwd)
		if err != nil {
			return 0, fmt.Errorf("%w: -m %s: %v", ErrUsage, arg, err)
		}
		bp := mount.BoxPath(host, taken)
		taken[bp] = true
		b.Mounts = append(b.Mounts, box.Mount{Host: host, Box: bp, Mode: mode})
	}

	created, err := l.Store.Create(b)
	if err != nil {
		return 0, err
	}
	lock, err := l.Store.Lock(id)
	if err != nil {
		return 0, err
	}
	ln := &launch{b: created, prof: prof, adapter: adapter, pol: policy.Policy{Blank: req.Blank}, secrets: secrets, isNew: true}
	defer func() {
		lock.Release()
		if !ln.started {
			l.Store.Delete(id)
		}
	}()
	if req.Blank {
		if err := os.MkdirAll(created.Primary.Host, 0o755); err != nil {
			return 0, err
		}
		l.infof("blank box: the working folder is %s", created.Primary.Host)
	}
	host := l.Host
	host.APIKey = l.apiKey(prof, secrets)
	if err := adapter.InitState(l.Store.StateDir(id), created, host); err != nil {
		return 0, fmt.Errorf("preparing %s state: %w", adapter.Name(), err)
	}
	return l.run(ctx, ln)
}

// Resume runs an existing box again.
func (l *Launcher) Resume(ctx context.Context, req ResumeRequest) (int, error) {
	b, err := l.FindBox(req.Box)
	if err != nil {
		return 0, err
	}
	lock, err := l.Store.Lock(b.ID)
	if errors.Is(err, box.ErrLocked) {
		return 0, fmt.Errorf("box %s is already running", ShortID(b.ID))
	}
	if err != nil {
		return 0, err
	}
	defer lock.Release()

	changed, err := ResolveMissingMounts(b, l.Prompter, l.Host.Home, l.Cwd)
	if err != nil {
		return 0, err
	}
	if changed {
		if err := l.Store.Save(b); err != nil {
			return 0, err
		}
	}

	name := req.Profile
	if name == "" {
		name = b.Profile
	}
	prof, adapter, err := l.profile(name)
	if err != nil {
		return 0, err
	}
	if prof.Harness != b.Harness {
		return 0, fmt.Errorf("profile %q uses the %s harness, but box %s uses %s", prof.Name, prof.Harness, ShortID(b.ID), b.Harness)
	}
	if prof.Name != b.Profile {
		b.Profile = prof.Name
	}
	l.sweepContainers(ctx)
	secrets, err := l.resolveSecrets(ctx, prof)
	if err != nil {
		return 0, err
	}
	ln := &launch{b: b, prof: prof, adapter: adapter, pol: policy.Policy{Blank: b.Blank}, secrets: secrets}
	return l.run(ctx, ln)
}

// FindBox resolves an ID prefix or an exact title to a box.
func (l *Launcher) FindBox(ref string) (*box.Box, error) { return FindBox(l.Store, ref) }

// AmbiguousRefError is returned when a reference matches several boxes.
type AmbiguousRefError struct {
	Ref string
	IDs []string // full IDs of the matches
	Msg string
}

func (e *AmbiguousRefError) Error() string { return e.Msg }

// FindBox resolves an ID prefix or an exact title to a box.
func FindBox(store *box.Store, ref string) (*box.Box, error) {
	if ref == "" {
		return nil, fmt.Errorf("%w: a box ID or title is needed", ErrUsage)
	}
	b, err := store.FindByPrefix(ref)
	if err == nil {
		return b, nil
	}
	var amb *box.AmbiguousError
	if errors.As(err, &amb) {
		return nil, &AmbiguousRefError{Ref: ref, IDs: amb.Matches,
			Msg: fmt.Sprintf("%q matches several boxes: %s", ref, strings.Join(shortAll(amb.Matches), ", "))}
	}
	if !errors.Is(err, box.ErrNotFound) && !errors.Is(err, box.ErrPrefixShort) {
		return nil, err
	}
	all, lerr := store.List()
	if lerr != nil {
		return nil, lerr
	}
	var ids []string
	var match *box.Box
	for _, c := range all {
		if c.Title == ref {
			match = c
			ids = append(ids, c.ID)
		}
	}
	switch len(ids) {
	case 0:
		return nil, fmt.Errorf("no box matches %q", ref)
	case 1:
		return match, nil
	}
	return nil, &AmbiguousRefError{Ref: ref, IDs: ids,
		Msg: fmt.Sprintf("the title %q matches several boxes: %s", ref, strings.Join(shortAll(ids), ", "))}
}

func shortAll(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = ShortID(id)
	}
	return out
}

func path(parts ...string) string { return strings.Join(parts, "/") }

// sweepContainers removes containers of boxes that no launcher holds.
func (l *Launcher) sweepContainers(ctx context.Context) {
	if err := status.Sweep(l.Store, time.Now()); err != nil {
		l.warnf("cleaning stale status files: %v", err)
	}
	cs, err := l.Docker.List(ctx, map[string]string{LabelBox: ""})
	if err != nil {
		l.warnf("listing containers: %v", err)
		return
	}
	for _, c := range cs {
		id := c.Labels[LabelBox]
		if c.Labels[LabelStealth] == "1" || l.Store.IsRunning(id) {
			continue
		}
		if err := l.Docker.Remove(ctx, c.ID); err != nil {
			l.warnf("removing leftover container %s: %v", c.Name, err)
		}
	}
}

// resolveSecrets resolves the profile's source entries by variable name.
func (l *Launcher) resolveSecrets(ctx context.Context, prof *config.Resolved) (map[string]string, error) {
	out := map[string]string{}
	for name, e := range prof.Env {
		if e.Source == nil {
			continue
		}
		v, ok, err := e.Source.Resolve(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", name, e.Source.Describe(), err)
		}
		if !ok {
			if e.Optional && e.User {
				l.warnf("%s: %s has no value, leaving it unset", name, e.Source.Describe())
			}
			continue
		}
		out[name] = string(v)
	}
	return out, nil
}

// apiKey is the Anthropic key that the box will see, when there is one.
func (l *Launcher) apiKey(prof *config.Resolved, secrets map[string]string) string {
	const name = "ANTHROPIC_API_KEY"
	if e, ok := prof.Env[name]; ok {
		if e.Literal != nil {
			return *e.Literal
		}
		return secrets[name]
	}
	if forwarded(prof.Forward, name) {
		return l.HostEnv[name]
	}
	return ""
}

// materialize creates the host folders of the plan and writes the generated
// files. Optional generated mounts without a value are dropped.
func (l *Launcher) materialize(ctx context.Context, plan []mount.Mount) ([]mount.Mount, error) {
	var out []mount.Mount
	for _, m := range plan {
		switch {
		case m.Generate != nil:
			v, ok, err := m.Generate.Resolve(ctx)
			if err != nil {
				return nil, fmt.Errorf("mount %s (%s): %w", m.Box, m.Generate.Describe(), err)
			}
			if !ok {
				if !m.Optional {
					return nil, fmt.Errorf("mount %s: %s has no value", m.Box, m.Generate.Describe())
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(m.Host), 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(m.Host, v, 0o600); err != nil {
				return nil, err
			}
		case m.Create && m.Volume == "":
			if err := os.MkdirAll(m.Host, 0o755); err != nil {
				return nil, err
			}
		}
		out = append(out, m)
	}
	return out, nil
}

// run is the launch sequence from the run folder to the exit report.
func (l *Launcher) run(ctx context.Context, ln *launch) (code int, err error) {
	b := ln.b
	runDir := l.Paths.RunDir(b.ID)
	if err := os.RemoveAll(runDir); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return 0, err
	}
	defer os.RemoveAll(runDir)

	stateDir := l.Store.StateDir(b.ID)
	lc := harness.LaunchContext{
		Box: b, StateDir: stateDir, RunDir: runDir, Policy: ln.pol, Host: l.Host,
		SessionID: b.SessionID,
	}
	if !ln.isNew {
		if s, ok, err := ln.adapter.Session(stateDir); err != nil {
			return 0, fmt.Errorf("finding the session: %w", err)
		} else if ok {
			lc.Resume, lc.SessionID = true, s.ID
		}
	}
	lc.Host.APIKey = l.apiKey(ln.prof, ln.secrets)
	l.RefreshRepo(ctx, b)

	adapterMounts, err := ln.adapter.Mounts(lc)
	if err != nil {
		return 0, err
	}
	plan, err := mount.Plan(mount.Input{
		Box: b, Profile: ln.prof, Adapter: adapterMounts, Policy: ln.pol, RunDir: runDir, StateDir: stateDir,
	})
	if err != nil {
		return 0, err
	}
	extra, extraEnv, err := l.prepareRunFolder(ctx, ln, lc, plan)
	if err != nil {
		return 0, err
	}
	plan = append(plan, extra...)
	mounts, err := l.materialize(ctx, plan)
	if err != nil {
		return 0, err
	}

	res, err := l.Images.Ensure(ctx, image.Request{Adapter: ln.adapter, Profile: ln.prof, BaseDockerfile: l.Config.BaseDockerfile})
	if err != nil {
		return 0, err
	}

	adapterEnv := ln.adapter.Env(lc)
	for k, v := range ln.contrib.Env {
		adapterEnv[k] = v
	}
	command := withHookArgs(ln.adapter.Command(lc), ln.contrib.Args)

	spec, err := BuildSpec(Input{
		Box: b, Profile: ln.prof, Policy: ln.pol, Image: res.Tag, Mounts: mounts,
		Command: command, TTY: l.TTY, HostEnv: l.HostEnv, Secrets: ln.secrets,
		AdapterEnv: adapterEnv, Extra: extraEnv, UID: l.Host.UID, GID: l.Host.GID,
	})
	if err != nil {
		return 0, err
	}

	ln.started = true
	b.LastActiveAt = time.Now().UTC()
	if lc.SessionID != b.SessionID {
		b.SessionID = lc.SessionID
	}
	if err := l.Store.Save(b); err != nil {
		return 0, err
	}
	if err := l.Store.WriteRunning(b.ID, box.Running{
		PID: os.Getpid(), Container: spec.Name, StartedAt: time.Now().UTC(), Profile: ln.prof.Name,
	}); err != nil {
		return 0, err
	}
	defer l.Store.ClearRunning(b.ID)

	stop := l.startStatus(ctx, ln, lc)
	code, runErr := l.Docker.Run(ctx, spec.RunSpec(), docker.IO{In: l.Stdin, Out: l.Stdout, Err: l.Stderr})
	stop()

	l.finish(ln, spec.Name, code, runErr)
	if runErr != nil {
		return 0, runErr
	}
	return code, nil
}

// finish inspects and removes the container, prints the exit report and
// records the box's last state.
func (l *Launcher) finish(ln *launch, container string, code int, runErr error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := ln.b
	exit := report.Exit{Code: code}
	if st, err := l.Docker.Inspect(ctx, container); err == nil {
		exit.State = &st
	}
	if err := l.Docker.Remove(ctx, container); err != nil {
		l.warnf("removing container %s: %v", container, err)
	}
	if runErr == nil {
		l.infof("%s", report.Line(exit))
	}

	l.finishStatus(ln)
	stateDir := l.Store.StateDir(b.ID)
	if s, ok, err := ln.adapter.Session(stateDir); err == nil && ok {
		if s.ID != "" {
			b.SessionID = s.ID
		}
		if b.TitleSource == box.TitleFromHarness {
			if t, err := ln.adapter.Title(s); err == nil && t != "" {
				b.Title = t
			}
		}
	}
	l.RefreshRepo(ctx, b)
	b.LastActiveAt = time.Now().UTC()
	if err := l.Store.Save(b); err != nil {
		l.warnf("saving box: %v", err)
	}
	l.infof("continue with: ai-box resume %s", ShortID(b.ID))
	if b.Blank {
		n, size := folderSize(b.Primary.Host)
		l.infof("the working folder %s holds %d files (%d bytes)", b.Primary.Host, n, size)
	}
}

func folderSize(dir string) (files int, bytes int64) {
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return
}
