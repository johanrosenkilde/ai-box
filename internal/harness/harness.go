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
}

// RouteMode is how a harness is pointed at the credential proxy.
type RouteMode int

const (
	// RouteBaseURL sets two environment variables: the proxy's address and
	// the token in place of the key.
	RouteBaseURL RouteMode = iota
	// RouteIntercept resolves the provider's hostname to the proxy and
	// trusts a per-box CA. It is designed (docs/design.md section 4.5) and
	// not implemented.
	RouteIntercept
)

// Route says how a harness is pointed at the proxy.
type Route struct {
	Mode RouteMode
	// BaseURLEnv and KeyEnv are the variables of base-URL mode.
	BaseURLEnv string
	KeyEnv     string
	// Hostname is the provider's hostname in intercept mode.
	Hostname string
}

// Credential is a secret that a harness needs to reach its model provider.
// The launcher keeps the value and serves a proxy that adds it to requests.
type Credential struct {
	// Name is the host variable and the profile entry that hold the key.
	Name string
	// Upstream is the provider's base URL. When UpstreamEnv is set and the
	// host environment has that variable, its value replaces Upstream.
	Upstream    string
	UpstreamEnv string
	// Header carries the key: "x-api-key", or "Authorization", which gets
	// the value "Bearer <key>".
	Header string
	Route  Route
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
	// BoxKeys holds the placeholder that the box gets for each credential,
	// by Credential.Name. A credential without a key has no entry.
	BoxKeys map[string]string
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
	// Credentials lists the secrets that the harness needs to reach its
	// model provider. The launcher serves them through a proxy.
	Credentials() []Credential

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
