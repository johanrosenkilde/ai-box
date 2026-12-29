package launch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/transcribe"
)

// ImageFile is the file in the run folder that holds the image tag of the
// running container. Helper containers use the same image.
const ImageFile = "image"

// StealthTranscript writes the conversation of a running stealth box as
// Markdown into destDir and returns the file's path. The conversation is only
// in the stealth volume, so a short helper container copies the box's state
// out of the volume into a temporary folder in the run folder, the adapter
// reads the session there, and the folder is removed afterwards. The caller
// has the user's consent to leave this trace on the host.
func StealthTranscript(ctx context.Context, d docker.Runner, p paths.Paths, host harness.HostInfo, b *box.Box, destDir string) (string, error) {
	a, err := harness.Get(b.Harness)
	if err != nil {
		return "", err
	}
	runDir := p.RunDir(b.ID)
	img, err := os.ReadFile(filepath.Join(runDir, ImageFile))
	if err != nil {
		return "", fmt.Errorf("box %s is not running", ShortID(b.ID))
	}
	tmp, err := os.MkdirTemp(runDir, "transcript-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	l := &Launcher{Paths: p, Docker: d, Host: host}
	err = l.volumeCopy(ctx, strings.TrimSpace(string(img)), policy.StealthVolume(b.ID), tmp, true, `set -e
cp -a /vol/state/. /host/
chown -R `+l.owner()+` /host`)
	if err != nil {
		return "", fmt.Errorf("reading the conversation from the stealth volume: %w", err)
	}
	s, ok, err := a.Session(tmp)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("no conversation yet")
	}
	md, err := transcribe.Markdown(a, b, s)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(destDir, transcribe.FileName(b, ShortID(b.ID)))
	if err := os.WriteFile(dest, []byte(md), 0o644); err != nil {
		return "", err
	}
	return filepath.Abs(dest)
}

// StealthTranscriptDir is the folder that receives the transcript of a
// stealth box: its primary folder on the host, or the current folder of the
// process for a blank box, which has none.
func StealthTranscriptDir(b *box.Box) (string, error) {
	if b.Primary.Host != "" {
		return b.Primary.Host, nil
	}
	return os.Getwd()
}

// StealthTranscriptPath is the file that StealthTranscript writes.
func StealthTranscriptPath(b *box.Box) (string, error) {
	dir, err := StealthTranscriptDir(b)
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(dir, transcribe.FileName(b, ShortID(b.ID))))
}
