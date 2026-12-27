package launch

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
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
func (l *Launcher) prepareRunFolder(ctx context.Context, ln *launch, lc harness.LaunchContext) ([]mount.Mount, map[string]string, error) {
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
	return mounts, env, nil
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
		StateDir: l.Store.StateDir(ln.b.ID),
		Session:  session,
		Source:   ln.adapter,
		Now:      l.Status.Now,
		OnChange: func(string, time.Time) {
			ln.b.LastActiveAt = time.Now().UTC()
			if l.Status.Now != nil {
				ln.b.LastActiveAt = l.Status.Now().UTC()
			}
			if err := l.Store.Save(ln.b); err != nil {
				l.warnf("saving box: %v", err)
			}
		},
	}
}

// syncTitle copies the harness's title into box.json while the box runs.
func (l *Launcher) syncTitle(ln *launch) {
	if ln.b.TitleSource != box.TitleFromHarness {
		return
	}
	s, ok, err := ln.adapter.Session(l.Store.StateDir(ln.b.ID))
	if err != nil || !ok {
		return
	}
	t, err := ln.adapter.Title(s)
	if err != nil || t == "" || t == ln.b.Title {
		return
	}
	ln.b.Title = t
	if err := l.Store.Save(ln.b); err != nil {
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
