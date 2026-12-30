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

// CredentialKind is one way in which a harness can authenticate to its model
// provider, for example an API key or a subscription login. The launcher
// keeps the value and serves a proxy that adds it to requests.
type CredentialKind struct {
	// ID is the value of a profile's credential key: "api-key" or
	// "subscription".
	ID string
	// Label is how messages call the kind, for example "Claude subscription".
	Label string
	// Env is the host variable and the profile entry that hold the value.
	// It is empty for a kind that only comes from the credential store.
	Env string
	// Stored is true when `ai-box login` obtains the value and the
	// credential store keeps it.
	Stored bool
	// Lifetime is how long a stored value lasts from its creation. It is
	// zero for a value that doesn't expire by itself.
	Lifetime time.Duration
	// Upstream is the provider's base URL. When UpstreamEnv is set and the
	// host environment has that variable, its value replaces Upstream.
	Upstream    string
	UpstreamEnv string
	// Header carries the value: "x-api-key", or "Authorization", which gets
	// the value "Bearer <value>".
	Header string
	Route  Route
	// Unset lists the variables that the box doesn't get, because the
	// harness would prefer them over the box's own key.
	Unset []string
	// Login describes how to obtain a stored value. It is nil for a kind
	// that has Env only.
	Login *Login
}

// Login is how a harness obtains a stored credential in a throwaway
// container, through the harness's own flow.
type Login struct {
	// Command runs in a container of the harness image, with a terminal
	// and without mounts.
	Command []string
	// Instructions are shown before the command starts.
	Instructions string
	// Prompt asks the user for the value, which is typed or pasted.
	Prompt string
	// Check returns an error when the value can't be a credential of this
	// kind. It must not put the value into the error.
	Check func(value string) error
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
	// CredentialKind is the ID of the credential kind that the proxy serves
	// in this launch. It is empty when the box has no proxy.
	CredentialKind string
	// BoxToken is the placeholder that the box gets in place of the
	// credential. It is empty when the box has no proxy.
	BoxToken string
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
	// CredentialKinds lists the ways in which the harness can authenticate,
	// in the order of preference for credential = "auto".
	CredentialKinds() []CredentialKind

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

	// NewAccountRules is the version of the rules that PrepareForNewAccount
	// applies. It increases when the rules change.
	NewAccountRules() int
	// PrepareForNewAccount rewrites the session's files so that they no
	// longer depend on the account or organization that created them.
	PrepareForNewAccount(s Session, o PrepareOptions) (Prepared, error)
}

// PrepareOptions are the inputs of Adapter.PrepareForNewAccount.
type PrepareOptions struct {
	// StateDir is the box's state folder; the session's files are inside it.
	StateDir string
	// OriginalsDir receives a copy of each file before it changes, at the
	// file's path relative to StateDir. An existing copy is never replaced.
	OriginalsDir string
	// DryRun reports what would change and writes nothing.
	DryRun bool
}

// Prepared reports what PrepareForNewAccount changed.
type Prepared struct {
	Files   int // files rewritten
	Removed int // blocks removed or neutralised
	Dropped int // records dropped
	Kept    int // content blocks kept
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
