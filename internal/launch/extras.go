package launch

import (
	"context"

	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
)

// StatusOptions configures the status poll of the launcher.
type StatusOptions struct{}

// prepareRunFolder writes the generated files of a launch to the run folder
// and returns the mounts and environment variables that go with them.
func (l *Launcher) prepareRunFolder(ctx context.Context, ln *launch, lc harness.LaunchContext) ([]mount.Mount, map[string]string, error) {
	return nil, map[string]string{}, nil
}

// startStatus starts the status poll and returns the function that stops it.
func (l *Launcher) startStatus(ctx context.Context, ln *launch, lc harness.LaunchContext) func() {
	return func() {}
}

func (l *Launcher) finishStatus(ln *launch) {}
