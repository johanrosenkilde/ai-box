package launch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/policy"
)

// StealthStore is the store that holds the full box of a running stealth box.
// It is in the cache folder and is removed when the box ends. The data
// folder only has the minimal entry of design section 3.4.
func StealthStore(p paths.Paths) *box.Store { return box.NewStore(p.StealthDir()) }

// LoadBox finds a box by reference. A running stealth box has only its
// minimal entry in the store, so its full box is read from the stealth store.
func LoadBox(store *box.Store, p paths.Paths, ref string) (*box.Box, error) {
	b, err := FindBox(store, ref)
	if err != nil || !b.Stealth {
		return b, err
	}
	full, err := StealthStore(p).Load(b.ID)
	if err != nil {
		return b, nil
	}
	return full, nil
}

// newStealth runs a new stealth box. It takes the box lock before it creates
// the entry, so that the sweep of another ai-box doesn't remove the entry.
func (l *Launcher) newStealth(ctx context.Context, prof *config.Resolved, adapter harness.Adapter, secrets map[string]string, b box.Box) (int, error) {
	id := b.ID
	lock, err := l.Store.Lock(id)
	if err != nil {
		return 0, err
	}
	defer lock.Release()
	defer l.stealthCleanup(id)
	if err := l.Store.CreateStealthEntry(id, b.Harness); err != nil {
		return 0, err
	}
	shadow := StealthStore(l.Paths)
	created, err := shadow.Create(b)
	if err != nil {
		return 0, err
	}
	pol := policy.Policy{Blank: b.Blank, Stealth: true}
	ln := &launch{b: created, prof: prof, adapter: adapter, pol: pol, secrets: secrets, isNew: true, store: shadow}
	host := l.Host
	host.APIKey = l.apiKey(prof, secrets)
	if err := adapter.InitState(shadow.StateDir(id), created, host); err != nil {
		return 0, fmt.Errorf("preparing %s state: %w", adapter.Name(), err)
	}
	if b.Blank {
		l.infof("stealth blank box: the working folder is only in the Docker volume %s", policy.StealthVolume(id))
	}
	return l.run(ctx, ln)
}

// stealthCleanup removes everything that a stealth box left, however it
// ended: the container, the volume, the entry and the working copy.
func (l *Launcher) stealthCleanup(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	l.removeStealthObjects(ctx, id)
}

// removeStealthObjects removes the container, the volume and the files of a
// stealth box. The box must not be running.
func (l *Launcher) removeStealthObjects(ctx context.Context, id string) {
	if err := l.Docker.Remove(ctx, ContainerName(id)); err != nil {
		l.warnf("removing the container of stealth box %s: %v", ShortID(id), err)
	}
	if err := l.Docker.RemoveVolume(ctx, policy.StealthVolume(id)); err != nil {
		l.warnf("removing the volume of stealth box %s: %v; the next ai-box start removes it", ShortID(id), err)
	}
	l.removeStealthFiles(id)
}

func (l *Launcher) removeStealthFiles(id string) {
	if err := l.Store.RemoveStealthEntry(id); err != nil {
		l.warnf("removing the entry of stealth box %s: %v", ShortID(id), err)
	}
	StealthStore(l.Paths).RemoveStealthEntry(id)
}

// sweepStealthVolumes removes the stealth volumes, with their entries, whose
// launcher is gone. A volume belongs to a live launcher when it holds the
// box lock.
func (l *Launcher) sweepStealthVolumes(ctx context.Context, scope map[string]string) {
	labels := map[string]string{LabelStealth: "1", LabelScope: scope[LabelScope]}
	names, err := l.Docker.ListVolumes(ctx, labels)
	if err != nil {
		l.warnf("listing stealth volumes: %v", err)
		return
	}
	for _, name := range names {
		id, ok := strings.CutPrefix(name, policy.StealthVolumePrefix)
		if !ok || l.Store.IsRunning(id) {
			continue
		}
		l.removeStealthObjects(ctx, id)
	}
}

// stealthLabels are the labels of a stealth volume.
func (l *Launcher) stealthLabels(id string) map[string]string {
	return map[string]string{
		LabelBox:         id,
		LabelStealth:     "1",
		LabelScope:       l.Scope(),
		LabelLauncherPID: fmt.Sprint(os.Getpid()),
	}
}

// syncStealthVolume makes the volume hold the state that PrepareLaunch left
// in the state folder. The first run creates the volume and copies the whole
// state in. A restart only copies back the files at the top of the state
// folder, such as the harness's config file, which PrepareLaunch changes. The
// conversation stays in the volume.
func (l *Launcher) syncStealthVolume(ctx context.Context, ln *launch, img, stateDir string) error {
	vol := policy.StealthVolume(ln.b.ID)
	if ln.volumeReady {
		return l.volumeCopy(ctx, img, vol, stateDir, false, `set -e
for f in /host/* /host/.[!.]*; do
  [ -f "$f" ] || continue
  cp "$f" /vol/state/
  chown `+l.owner()+` "/vol/state/${f##*/}"
done`)
	}
	if err := l.Docker.CreateVolume(ctx, vol, l.stealthLabels(ln.b.ID)); err != nil {
		return fmt.Errorf("creating the stealth volume: %w", err)
	}
	err := l.volumeCopy(ctx, img, vol, stateDir, false, `set -e
mkdir -p /vol/state /vol/work
cp -a /host/. /vol/state/
chown -R `+l.owner()+` /vol`)
	if err != nil {
		return err
	}
	ln.volumeReady = true
	return nil
}

// pullStealthFiles copies the files at the top of the stealth volume's state
// into the state folder, so that PrepareLaunch changes the live versions.
func (l *Launcher) pullStealthFiles(ctx context.Context, ln *launch, img, stateDir string) error {
	return l.volumeCopy(ctx, img, policy.StealthVolume(ln.b.ID), stateDir, true, `set -e
for f in /vol/state/* /vol/state/.[!.]*; do
  [ -f "$f" ] || continue
  cp "$f" /host/
done`)
}

func (l *Launcher) owner() string { return fmt.Sprintf("%d:%d", l.Host.UID, l.Host.GID) }

// volumeCopy runs a short container as root that has the stealth volume at
// /vol and the state folder at /host, and runs script in it. The folder is
// writable when writable is set.
func (l *Launcher) volumeCopy(ctx context.Context, img, vol, hostDir string, writable bool, script string) error {
	hostMount := "type=bind,source=" + hostDir + ",target=/host"
	if !writable {
		hostMount += ",readonly"
	}
	args := []string{
		"run", "--rm", "--user", "0", "--entrypoint", "sh",
		"--label", LabelScope + "=" + l.Scope(),
		"--mount", "type=volume,source=" + vol + ",target=/vol",
		"--mount", hostMount,
		img, "-c", script,
	}
	var out bytes.Buffer
	code, err := l.Docker.Run(ctx, docker.RunSpec{Name: "volume-copy", Args: args}, docker.IO{Out: &out, Err: &out})
	if err != nil {
		return fmt.Errorf("filling the stealth volume: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("filling the stealth volume failed (exit %d): %s", code, strings.TrimSpace(out.String()))
	}
	return nil
}
