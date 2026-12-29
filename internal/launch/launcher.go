package launch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/cred"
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

	// Creds holds the credentials that `ai-box login` obtained. When nil,
	// there are none.
	Creds cred.Store

	// Prompter asks about missing mounts on resume. When nil, a missing
	// mount is an error.
	Prompter MountPrompter

	// Hooks for the parts of a launch that run alongside the container.
	Status StatusOptions

	// StartUpdate starts a detached background update of a harness. When
	// nil, no background update starts.
	StartUpdate func(harness string) error
	// Clock is the time source of the update checks. The default is time.Now.
	Clock func() time.Time

	// ProxyListen is the address of the credential proxies. The default is
	// 127.0.0.1:0.
	ProxyListen string
	// ProxyHost is the name under which a container reaches the host. The
	// default is host.docker.internal.
	ProxyHost string

	// NewFrontend makes the frontend that runs the containers of a box. When
	// nil, docker runs in the launcher's own terminal.
	NewFrontend func(boxID string) Frontend
}

// NewRequest is `ai-box new`.
type NewRequest struct {
	Profile     string
	Mounts      []string // -m arguments
	Blank       bool
	Stealth     bool
	Title       string
	HarnessArgs []string
	// Update checks for a new harness version in the foreground first.
	Update bool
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

	// store holds the full box of a stealth launch, in the cache folder.
	// It is nil for other boxes, which live in the Launcher's Store.
	store *box.Store
	// volumeReady is set once the stealth volume exists and is filled.
	volumeReady bool
	// active is set once the conversation of a stealth box has started, so
	// that a restart resumes it.
	active bool
	// cred is the credential proxy of this launch. It is nil when the box has
	// no proxy.
	cred *credState
	// refused is set when the provider refused a stored credential.
	refused atomic.Bool
	// credWarned holds the credential messages that the launch printed.
	credWarned map[string]bool
	// host is the name under which containers reach the host.
	host string
}

// boxes is the store that holds the full box of a launch.
func (l *Launcher) boxes(ln *launch) *box.Store {
	if ln.store != nil {
		return ln.store
	}
	return l.Store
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
	if err := l.Host.Check(); err != nil {
		return 0, err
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
	l.updateHarness(ctx, prof, adapter, req.Update)

	id := uuid.NewString()
	b := box.Box{
		ID:          id,
		Harness:     prof.Harness,
		Profile:     prof.Name,
		Title:       req.Title,
		TitleSource: box.TitleFromHarness,
		Blank:       req.Blank,
		Stealth:     req.Stealth,
		SessionID:   uuid.NewString(),
		HarnessArgs: req.HarnessArgs,
	}
	if req.Title != "" {
		b.TitleSource = box.TitleFromUser
	}
	taken := map[string]bool{}
	switch {
	case req.Blank && req.Stealth:
		// The working folder is in the stealth volume.
		b.Primary = box.Mount{Box: path(mount.BoxRoot, mount.BlankName), Mode: box.ModeRW}
	case req.Blank:
		b.Primary = box.Mount{Host: l.Store.WorkDir(id), Box: path(mount.BoxRoot, mount.BlankName), Mode: box.ModeRW}
	default:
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

	if req.Stealth {
		return l.newStealth(ctx, prof, adapter, secrets, b)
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
	if err := adapter.InitState(l.Store.StateDir(id), created, l.Host); err != nil {
		return 0, fmt.Errorf("preparing %s state: %w", adapter.Name(), err)
	}
	return l.run(ctx, ln)
}

// Resume runs an existing box again.
func (l *Launcher) Resume(ctx context.Context, req ResumeRequest) (int, error) {
	if err := l.Host.Check(); err != nil {
		return 0, err
	}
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
	l.updateHarness(ctx, prof, adapter, false)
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

// Scope identifies this launcher's data folder in the labels of its
// containers and volumes.
func (l *Launcher) Scope() string {
	sum := sha256.Sum256([]byte(filepath.Clean(l.Paths.Data)))
	return hex.EncodeToString(sum[:6])
}

// sweepContainers removes the containers, and the stealth volumes, of boxes
// that no launcher holds. It only looks at objects with this data folder's
// scope label.
func (l *Launcher) sweepContainers(ctx context.Context) {
	if err := status.Sweep(l.Store, time.Now()); err != nil {
		l.warnf("cleaning stale status files: %v", err)
	}
	scope := map[string]string{LabelScope: l.Scope()}
	cs, err := l.Docker.List(ctx, map[string]string{LabelBox: "", LabelScope: l.Scope()})
	if err != nil {
		l.warnf("listing containers: %v", err)
		return
	}
	for _, c := range cs {
		if l.Store.IsRunning(c.Labels[LabelBox]) {
			continue
		}
		if err := l.Docker.Remove(ctx, c.ID); err != nil {
			l.warnf("removing leftover container %s: %v", c.Name, err)
		}
		if c.Labels[LabelStealth] == "1" {
			l.removeStealthFiles(c.Labels[LabelBox])
		}
	}
	l.sweepStealthVolumes(ctx, scope)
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

// Frontend runs a container where the user sees it. The plain frontend
// connects docker to the launcher's own terminal, and the tmux frontend runs
// it in a private tmux server.
type Frontend interface {
	// Run runs the container to its end and returns its exit code. It can
	// be called again after it returns, which restarts the container in the
	// same terminal.
	Run(ctx context.Context, spec docker.RunSpec) (int, error)
	// Close releases the terminal and returns text to print afterwards,
	// such as the last screen of a failed harness.
	Close() string
}

type plainFrontend struct{ l *Launcher }

func (f plainFrontend) Run(ctx context.Context, spec docker.RunSpec) (int, error) {
	return f.l.Docker.Run(ctx, spec, docker.IO{In: f.l.Stdin, Out: f.l.Stdout, Err: f.l.Stderr})
}

func (plainFrontend) Close() string { return "" }

func (l *Launcher) frontend(id string) Frontend {
	if l.NewFrontend != nil {
		return l.NewFrontend(id)
	}
	return plainFrontend{l}
}

// RestartFile is the request file that the F1 menu writes in the run folder
// to ask the launcher for a restart.
func RestartFile(runDir string) string { return filepath.Join(runDir, "restart") }

// RequestRestart asks the launcher of a running box to restart its
// container, and stops the container. The launcher then builds a new spec
// from box.json and resumes the same conversation.
func RequestRestart(ctx context.Context, d docker.Runner, p paths.Paths, id string) error {
	runDir := p.RunDir(id)
	if _, err := os.Stat(runDir); err != nil {
		return fmt.Errorf("box %s is not running", ShortID(id))
	}
	if err := os.WriteFile(RestartFile(runDir), nil, 0o600); err != nil {
		return err
	}
	return d.Stop(ctx, ContainerName(id))
}

// run is the launch sequence from the run folder to the exit report. It
// starts the container again for as long as the F1 menu asks for restarts.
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
	defer ln.closeCredentials()

	fe := l.frontend(b.ID)
	closed := false
	closeFrontend := func() {
		if !closed {
			closed = true
			if screen := fe.Close(); screen != "" {
				fmt.Fprint(l.Stderr, screen)
			}
		}
	}
	defer closeFrontend()

	started := false
	for {
		spec, lc, err := l.prepare(ctx, ln, runDir)
		if err != nil {
			return 0, err
		}
		ln.started = true
		if err := l.markRunning(ln, spec.Name, lc.SessionID); err != nil {
			return 0, err
		}
		if !started {
			started = true
			if !ln.pol.Stealth {
				defer l.Store.ClearRunning(b.ID)
			}
		}

		stop := l.startStatus(ctx, ln, lc)
		code, runErr := fe.Run(ctx, spec.RunSpec())
		stop()
		if ln.poller != nil && ln.poller.Active() {
			ln.active = true
		}

		if runErr == nil && ctx.Err() == nil && l.takeRestartRequest(runDir) {
			l.releaseContainer(spec.Name)
			if err := l.reload(ln); err != nil {
				return 0, err
			}
			if err := l.reprofile(ctx, ln); err != nil {
				return 0, err
			}
			ln.isNew = false
			l.infof("restarting with the changes from the menu")
			continue
		}
		closeFrontend()
		ln.reportRefusal(l)
		l.finish(ln, spec.Name, code, runErr)
		if runErr != nil {
			return 0, runErr
		}
		return code, nil
	}
}

// prepare builds the launch spec for one run of the container.
func (l *Launcher) prepare(ctx context.Context, ln *launch, runDir string) (LaunchSpec, harness.LaunchContext, error) {
	b := ln.b
	stateDir := l.boxes(ln).StateDir(b.ID)
	lc := harness.LaunchContext{
		Box: b, StateDir: stateDir, RunDir: runDir, Policy: ln.pol, Host: l.Host,
		SessionID: b.SessionID,
	}
	res, err := l.Images.Ensure(ctx, image.Request{Adapter: ln.adapter, Profile: ln.prof, BaseDockerfile: l.Config.BaseDockerfile})
	if err != nil {
		return LaunchSpec{}, lc, err
	}
	if err := os.WriteFile(filepath.Join(runDir, ImageFile), []byte(res.Tag), 0o600); err != nil {
		return LaunchSpec{}, lc, err
	}
	if ln.pol.Stealth {
		// The conversation lives in the volume, so the host can't look for it.
		lc.Resume = !ln.isNew && ln.active
		if ln.volumeReady {
			if err := l.pullStealthFiles(ctx, ln, res.Tag, stateDir); err != nil {
				return LaunchSpec{}, lc, err
			}
		}
	} else if !ln.isNew {
		if s, ok, err := ln.adapter.Session(stateDir); err != nil {
			return LaunchSpec{}, lc, fmt.Errorf("finding the session: %w", err)
		} else if ok {
			lc.Resume, lc.SessionID = true, s.ID
		}
	}
	if err := l.startCredentials(ctx, ln); err != nil {
		return LaunchSpec{}, lc, err
	}
	lc.CredentialKind, lc.BoxToken = ln.boxCredential()
	l.RefreshRepo(ctx, b)
	if err := ln.adapter.PrepareLaunch(lc); err != nil {
		return LaunchSpec{}, lc, fmt.Errorf("preparing the harness state: %w", err)
	}

	adapterMounts, err := ln.adapter.Mounts(lc)
	if err != nil {
		return LaunchSpec{}, lc, err
	}
	plan, err := mount.Plan(mount.Input{
		Box: b, Profile: ln.prof, Adapter: adapterMounts, Policy: ln.pol, RunDir: runDir, StateDir: stateDir,
	})
	if err != nil {
		return LaunchSpec{}, lc, err
	}
	extra, extraEnv, err := l.prepareRunFolder(ctx, ln, lc, plan)
	if err != nil {
		return LaunchSpec{}, lc, err
	}
	plan = append(plan, extra...)
	mounts, err := l.materialize(ctx, plan)
	if err != nil {
		return LaunchSpec{}, lc, err
	}
	if ln.pol.Stealth {
		if err := l.syncStealthVolume(ctx, ln, res.Tag, stateDir); err != nil {
			return LaunchSpec{}, lc, err
		}
	}

	adapterEnv := ln.adapter.Env(lc)
	for k, v := range ln.credentialEnv() {
		adapterEnv[k] = v
	}
	for k, v := range ln.contrib.Env {
		adapterEnv[k] = v
	}
	command := withHookArgs(ln.adapter.Command(lc), ln.contrib.Args)
	unset := ln.credentialUnset()

	spec, err := BuildSpec(Input{
		Box: b, Profile: ln.prof, Policy: ln.pol, Image: res.Tag, Mounts: mounts,
		Command: command, TTY: l.TTY, HostEnv: l.HostEnv, Secrets: ln.secrets,
		AdapterEnv: adapterEnv, Unset: unset, Extra: extraEnv, UID: l.Host.UID, GID: l.Host.GID,
		Scope: l.Scope(),
	})
	return spec, lc, err
}

// markRunning records the start of a run in box.json and running.json.
func (l *Launcher) markRunning(ln *launch, container, session string) error {
	b := ln.b
	b.LastActiveAt = time.Now().UTC()
	b.SessionID = session
	if err := l.boxes(ln).Save(b); err != nil {
		return err
	}
	if ln.pol.Stealth {
		return nil
	}
	return l.Store.WriteRunning(b.ID, box.Running{
		PID: os.Getpid(), Container: container, StartedAt: time.Now().UTC(), Profile: ln.prof.Name,
	})
}

func (l *Launcher) takeRestartRequest(runDir string) bool {
	if err := os.Remove(RestartFile(runDir)); err != nil {
		return false
	}
	return true
}

// reload replaces the box in memory with box.json, which the F1 menu and the
// status poll change while the box runs.
func (l *Launcher) reload(ln *launch) error {
	fresh, err := l.boxes(ln).Load(ln.b.ID)
	if err != nil {
		return err
	}
	*ln.b = *fresh
	return nil
}

// reprofile resolves the profile of the box again after a restart, because
// the menu can change it.
func (l *Launcher) reprofile(ctx context.Context, ln *launch) error {
	if ln.prof.Name == ln.b.Profile {
		return nil
	}
	prof, adapter, err := l.profile(ln.b.Profile)
	if err != nil {
		return err
	}
	if prof.Harness != ln.b.Harness {
		return fmt.Errorf("profile %q uses the %s harness, but the box uses %s", prof.Name, prof.Harness, ln.b.Harness)
	}
	secrets, err := l.resolveSecrets(ctx, prof)
	if err != nil {
		return err
	}
	ln.prof, ln.adapter, ln.secrets = prof, adapter, secrets
	return nil
}

// releaseContainer inspects the container of a finished run and removes it.
func (l *Launcher) releaseContainer(container string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := l.Docker.Remove(ctx, container); err != nil {
		l.warnf("removing container %s: %v", container, err)
	}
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
	if ln.pol.Stealth {
		return
	}
	if err := l.reload(ln); err != nil {
		l.warnf("reading box: %v", err)
	}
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
