package launch

import (
	"context"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
)

func (l *Launcher) clock() time.Time {
	if l.Clock != nil {
		return l.Clock()
	}
	return time.Now()
}

// updateHarness handles the harness update of a launch. With force it checks
// and builds in the foreground, and when that fails it warns once and
// launches on the recorded version. Otherwise it starts a detached update
// when the last check is older than the update interval, and the launch
// doesn't wait for it. A harness without a recorded version is built by the
// image step, which needs the network anyway.
func (l *Launcher) updateHarness(ctx context.Context, prof *config.Resolved, adapter harness.Adapter, force bool) {
	st, err := image.LoadState(l.Paths.ImagesFile())
	if err != nil {
		l.warnf("reading images.json: %v", err)
		return
	}
	name := adapter.Name()
	rec, ok := st.Harnesses[name]
	if !ok || rec.Version == "" {
		return
	}
	if force {
		l.infof("checking for a new %s version", name)
		up := &image.Updater{Builder: l.Images, Now: l.Clock}
		out, err := up.Update(ctx, adapter, l.Config.BaseDockerfile, l.profilesOf(name))
		switch {
		case err != nil:
			l.warnf("couldn't update %s (%v); using version %s", name, err, rec.Version)
		case out.Version != rec.Version:
			l.infof("updated %s from %s to %s", name, rec.Version, out.Version)
		}
		return
	}
	if l.StartUpdate != nil && st.UpdateDue(name, l.clock(), prof.UpdateInterval) {
		if err := l.StartUpdate(name); err != nil {
			l.warnf("starting the background update of %s: %v", name, err)
		}
	}
}

// profilesOf resolves the valid profiles that use a harness, so that an
// update can build their profile layers too.
func (l *Launcher) profilesOf(harnessName string) []*config.Resolved {
	var out []*config.Resolved
	for _, n := range l.Config.ProfileNames() {
		if r, err := l.Config.Resolve(n); err == nil && r.Harness == harnessName {
			out = append(out, r)
		}
	}
	return out
}
