package image

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// Updater checks for a newer harness version and builds it. It is used by
// the detached `ai-box internal update` process and by `--update`.
type Updater struct {
	Builder *Builder
	Now     func() time.Time
}

// Outcome says what an update did.
type Outcome struct {
	// Version is the harness version that is recorded after the update.
	Version string
	// Built is set when a new version was built.
	Built bool
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now().UTC()
	}
	return time.Now().UTC()
}

// Update asks the adapter for the newest version. A newer one is built for
// the harness layer and for the profile layers of the given profiles, and
// only after every build succeeded is it recorded in images.json, so the next
// launch uses it. A failure leaves the recorded version and tags as they were
// and notes the attempt.
func (u *Updater) Update(ctx context.Context, adapter harness.Adapter, baseDockerfile string, profiles []*config.Resolved) (Outcome, error) {
	name := adapter.Name()
	path := u.Builder.Paths.ImagesFile()
	st, err := LoadState(path)
	if err != nil {
		return Outcome{}, err
	}
	rec := st.Harnesses[name]
	fail := func(err error) (Outcome, error) {
		now := u.now()
		if serr := UpdateState(path, func(cur *State) {
			r := cur.Harnesses[name]
			r.Attempted = now
			cur.Harnesses[name] = r
		}); serr != nil {
			err = errors.Join(err, serr)
		}
		return Outcome{Version: rec.Version}, err
	}

	latest, err := adapter.LatestVersion(ctx)
	if err != nil {
		return fail(fmt.Errorf("finding the newest %s version: %w", name, err))
	}
	out := Outcome{Version: latest}
	if latest != rec.Version {
		build := func(p *config.Resolved) error {
			res, err := u.Builder.Ensure(ctx, Request{Adapter: adapter, Profile: p, BaseDockerfile: baseDockerfile, Version: latest})
			out.Built = out.Built || len(res.Built) > 0
			return err
		}
		if err := build(nil); err != nil {
			return fail(fmt.Errorf("building %s %s: %w", name, latest, err))
		}
		for _, p := range profiles {
			if p.Harness != name || p.CustomDockerfile == "" {
				continue
			}
			if err := build(p); err != nil {
				return fail(fmt.Errorf("building %s %s for profile %q: %w", name, latest, p.Name, err))
			}
		}
	}
	now := u.now()
	err = UpdateState(path, func(cur *State) {
		cur.Harnesses[name] = HarnessRecord{Version: latest, Checked: now}
	})
	return out, err
}

// TryLock takes the lock that keeps two background updates from running at
// once. ok is false when another process holds it.
func TryLock(path string) (release func(), ok bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { f.Close() }, true, nil
}
