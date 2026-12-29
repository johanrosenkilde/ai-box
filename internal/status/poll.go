package status

import (
	"context"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// Source is the part of a harness adapter that the poll needs.
type Source interface {
	Status(stateDir string) (harness.Status, error)
}

// Poller keeps the status file fresh while a box runs.
type Poller struct {
	Dir      string // status folder
	StateDir string // harness state folder
	Session  string
	Source   Source
	Now      func() time.Time
	// OnChange is called when the state differs from the previous poll.
	OnChange func(state string, at time.Time)

	last  string
	since time.Time
}

func (p *Poller) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// Start writes the first status file, which says that the harness waits.
func (p *Poller) Start() error {
	now := p.now()
	p.last = Idle
	p.since = now
	return Write(p.Dir, Status{State: Idle, Since: now, Checked: now, Session: p.Session})
}

// Poll reads the status file and the harness's own status, corrects a
// transition that the hooks missed, and refreshes the heartbeat. The harness
// status only wins when it is newer than the file's last change, so a hook
// that fired a moment ago isn't undone by a stale harness file.
func (p *Poller) Poll() error {
	now := p.now()
	cur, ok, err := Read(p.Dir)
	if err != nil {
		return err
	}
	if !ok {
		cur = Status{State: Idle, Since: now}
	}
	if hs, err := p.Source.Status(p.StateDir); err == nil &&
		(hs.State == Busy || hs.State == Idle) && hs.State != cur.State && hs.Updated.After(cur.Since) {
		cur.State, cur.Since = hs.State, hs.Updated.UTC()
	}
	cur.Checked = now
	if p.Session != "" {
		cur.Session = p.Session
	}
	if err := Write(p.Dir, cur); err != nil {
		return err
	}
	if cur.State != p.last {
		p.last = cur.State
		if p.OnChange != nil {
			p.OnChange(cur.State, now)
		}
	}
	return nil
}

// Active reports whether the harness has worked since Start: the file's
// state changed after Start, or it says busy. A launcher uses it to find out
// whether a conversation exists that a restart should resume.
func (p *Poller) Active() bool {
	cur, ok, err := Read(p.Dir)
	if err != nil || !ok {
		return false
	}
	return cur.State == Busy || !cur.Since.Equal(p.since)
}

// Stop writes the stopped state.
func (p *Poller) Stop() error {
	now := p.now()
	cur, _, _ := Read(p.Dir)
	cur.State, cur.Since, cur.Checked = Stopped, now, now
	if cur.Session == "" {
		cur.Session = p.Session
	}
	return Write(p.Dir, cur)
}

// Run polls on every tick until ctx ends.
func (p *Poller) Run(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			p.Poll()
		}
	}
}
