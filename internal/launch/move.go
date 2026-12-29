package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/secret"
)

// MoveRequest is `ai-box move`.
type MoveRequest struct {
	Box  string // ID prefix or exact title
	Path string // the new primary folder, absolute or relative to Cwd
	// KeepOld keeps the old primary folder as an extra read-write mount.
	KeepOld bool
}

// MoveResult describes a finished move.
type MoveResult struct {
	Box     *box.Box
	OldHost string
	OldBox  string
}

// Move changes the primary folder of a stopped box. When the folder's name
// changes, the box path changes with it, and the adapter relocates the
// session so that the harness finds it at the next resume. The repo is
// detected again for the new folder. Trust for the new box paths is set at
// the next launch.
func (l *Launcher) Move(ctx context.Context, req MoveRequest) (MoveResult, error) {
	b, err := l.FindBox(req.Box)
	if err != nil {
		return MoveResult{}, err
	}
	lock, err := l.Store.Lock(b.ID)
	if errors.Is(err, box.ErrLocked) {
		return MoveResult{}, fmt.Errorf("box %s is running and can't be moved", ShortID(b.ID))
	}
	if err != nil {
		return MoveResult{}, err
	}
	defer lock.Release()
	// The box may have changed since it was found.
	b, err = l.Store.Load(b.ID)
	if err != nil {
		return MoveResult{}, err
	}
	if b.Blank {
		return MoveResult{}, fmt.Errorf("box %s is blank and has no folder to move", ShortID(b.ID))
	}

	host := secret.ExpandHome(req.Path)
	if !filepath.IsAbs(host) {
		host = filepath.Join(l.Cwd, host)
	}
	host = filepath.Clean(host)
	if info, err := os.Stat(host); err != nil || !info.IsDir() {
		return MoveResult{}, fmt.Errorf("%s is not a folder", host)
	}
	if host == b.Primary.Host {
		return MoveResult{}, fmt.Errorf("%s is already the primary folder of box %s", host, ShortID(b.ID))
	}
	taken := map[string]bool{}
	for _, m := range b.Mounts {
		if m.Host == host {
			return MoveResult{}, fmt.Errorf("%s is mounted in box %s at %s already; remove that mount first", host, ShortID(b.ID), m.Box)
		}
		taken[m.Box] = true
	}
	oldPrimary := b.Primary
	newBoxPath := mount.BoxPath(host, taken)
	taken[newBoxPath] = true

	var kept *box.Mount
	if req.KeepOld {
		kept = &box.Mount{Host: oldPrimary.Host, Box: mount.BoxPath(oldPrimary.Host, taken), Mode: box.ModeRW}
	}

	if newBoxPath != oldPrimary.Box {
		a, err := harness.Get(b.Harness)
		if err != nil {
			return MoveResult{}, err
		}
		if err := a.Relocate(l.Store.StateDir(b.ID), oldPrimary.Box, newBoxPath); err != nil {
			return MoveResult{}, fmt.Errorf("moving the session: %w", err)
		}
	}
	moved, err := l.Store.Update(b.ID, func(nb *box.Box) {
		nb.Primary = box.Mount{Host: host, Box: newBoxPath, Mode: box.ModeRW}
		if kept != nil {
			nb.Mounts = append(nb.Mounts, *kept)
		}
		l.RefreshRepo(ctx, nb)
	})
	if err != nil {
		return MoveResult{}, err
	}
	return MoveResult{Box: moved, OldHost: oldPrimary.Host, OldBox: oldPrimary.Box}, nil
}
