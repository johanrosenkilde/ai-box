// Package harness defines the interface between ai-box and a coding agent
// harness. The core never reads a harness's files directly: everything it
// needs goes through an Adapter.
package harness

import (
	"context"
	"fmt"
	"io/fs"
	"iter"
	"sort"
	"sync"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// HostInfo describes the host the launcher runs on.
type HostInfo struct {
	Home     string // the host user's home folder
	UID, GID int
	Platform string // for example "darwin/arm64"
	// APIKey is the Anthropic API key that the box will use, when there is
	// one. It is used to pre-approve the key and is never stored in full.
	APIKey string
}

// Check returns an error when the test guard is active and the home folder is
// outside the temp folder, so that no test reads the real ~/.claude.
func (h HostInfo) Check() error { return testguard.CheckPath("host home", h.Home) }

// ImageLayer describes the Dockerfile layer that installs a harness.
type ImageLayer struct {
	// Dockerfile is the path of the Dockerfile, relative to FS, or to the
	// embedded assets when FS is nil.
	Dockerfile string
	// FS holds the layer's own files. It is nil for layers that live in the
	// embedded assets.
	FS fs.FS
	// Args are the build arguments, for example the harness version.
	Args map[string]string
}

// LaunchContext is what an adapter needs to prepare one launch.
type LaunchContext struct {
	Box      *box.Box
	StateDir string
	RunDir   string
	Policy   policy.Policy
	// SessionID is the harness session to start or resume. For a new box it
	// is a fresh UUID chosen by the launcher.
	SessionID string
	// Resume is true when a session exists and should be continued.
	Resume bool
	Host   HostInfo
}

// BoxHookDir is where the generated files of a Contribution appear in the
// container, read-only.
const BoxHookDir = "/run/ai-box/harness"

// Contribution is what a harness adds to a launch so that it reports its
// status.
type Contribution struct {
	// Args are inserted after the harness command name.
	Args []string
	Env  map[string]string
	// Files are written to the run folder and mounted read-only at
	// BoxHookDir. The key is the file name.
	Files map[string][]byte
}

// Session identifies the conversation of a box.
type Session struct {
	ID    string
	Files []string // host paths of the transcript and its sidecar folder
}

// Message is one entry of a conversation.
type Message struct {
	Role string // "user", "assistant" or "tool"
	Text string // for tools: the tool name and a short hint
	Time time.Time
}

// Status is a harness's live status.
type Status struct {
	State   string // "busy", "idle" or "unknown"
	Updated time.Time
}

// Adapter knows everything that is specific to one harness.
type Adapter interface {
	Name() string

	// Image
	Layer() ImageLayer
	LatestVersion(ctx context.Context) (string, error)

	// State
	InitState(stateDir string, b *box.Box, host HostInfo) error
	// PrepareLaunch updates the state before every container start, which
	// includes resumes and F1 restarts, so it sees the box's current mounts.
	PrepareLaunch(lc LaunchContext) error
	Mounts(lc LaunchContext) ([]mount.Mount, error)
	PromptPath() string
	// HostPrompt returns the host's global instructions file, which is part
	// of the composed prompt. imports is true when the file can pull in
	// other files with @ and those files should be mounted too.
	HostPrompt(host HostInfo) (path string, imports bool)

	// Launch
	Command(lc LaunchContext) []string
	Env(lc LaunchContext) map[string]string

	// StatusHooks adds what the harness needs to call ai-box-status when it
	// starts and stops working.
	StatusHooks(lc LaunchContext) (Contribution, error)

	// Sessions. Session returns ok=false when the box has no conversation yet.
	Session(stateDir string) (Session, bool, error)
	Title(s Session) (string, error)
	Messages(s Session) iter.Seq2[Message, error]
	Status(stateDir string) (Status, error)

	// Relocate moves the session so that the harness finds it after the
	// primary folder's box path changes from oldBox to newBox.
	Relocate(stateDir, oldBox, newBox string) error
}

var (
	mu       sync.RWMutex
	registry = map[string]Adapter{}
)

// Register adds an adapter under its name. It panics on duplicates.
func Register(a Adapter) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[a.Name()]; dup {
		panic("harness: duplicate adapter " + a.Name())
	}
	registry[a.Name()] = a
}

// Get returns the adapter registered under name.
func Get(name string) (Adapter, error) {
	mu.RLock()
	defer mu.RUnlock()
	a, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown harness %q", name)
	}
	return a, nil
}

// Names returns the registered harness names, sorted.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
