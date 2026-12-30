// Package box defines the Box type, its box.json schema and the Store that
// keeps boxes in the data folder. It is the only package that reads or writes
// box.json.
package box

import (
	"strings"
	"time"
	"unicode/utf8"
)

// CurrentSchema is the box.json schema version this build reads and writes.
const CurrentSchema = 1

// Title sources.
const (
	TitleFromHarness = "harness"
	TitleFromUser    = "user"
)

// Mount modes.
const (
	ModeRO = "ro"
	ModeRW = "rw"
)

// Repo sources.
const (
	RepoRemote = "remote" // the normalised URL of a git remote
	RepoRoot   = "root"   // the name of a git repo's top-level folder
	RepoFolder = "folder" // the name of the primary folder, outside git
)

// Repo groups the boxes of one project across its checkouts.
type Repo struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

// Short is the form of the repo shown to people: owner/name for a remote
// and the whole ID otherwise.
func (r Repo) Short() string {
	if r.Source != RepoRemote {
		return r.ID
	}
	parts := strings.Split(r.ID, "/")
	if len(parts) <= 2 {
		return r.ID
	}
	return strings.Join(parts[len(parts)-2:], "/")
}

// Matches reports whether name is the full ID or the short form.
func (r Repo) Matches(name string) bool {
	return name != "" && (r.ID == name || r.Short() == name)
}

// Mount is a host folder or file mounted into the box.
type Mount struct {
	Host string `json:"host"`
	Box  string `json:"box"`
	Mode string `json:"mode"`
}

// ImportedFrom records the origin of a box created by the importer.
type ImportedFrom struct {
	Source string `json:"source"`
	OldID  string `json:"old_id,omitempty"`
	// Session is the source's session ID; the importer skips a session that a
	// box already records.
	Session string `json:"session,omitempty"`
	File    string `json:"file,omitempty"`
	// Rewrite is set once the session's files were rewritten to no longer
	// depend on the account that created them (section 6.1).
	Rewrite *Rewrite `json:"new_account_rewrite,omitempty"`
}

// Rewrite records that the adapter's rules of that version were applied.
type Rewrite struct {
	Rules int       `json:"rules"`
	At    time.Time `json:"at"`
}

// Box is a UUID plus its properties, as stored in box.json.
type Box struct {
	Schema       int           `json:"schema"`
	ID           string        `json:"id"`
	CreatedAt    time.Time     `json:"created_at"`
	LastActiveAt time.Time     `json:"last_active_at"`
	Harness      string        `json:"harness"`
	Profile      string        `json:"profile"`
	Title        string        `json:"title"`
	TitleSource  string        `json:"title_source"`
	Blank        bool          `json:"blank"`
	Primary      Mount         `json:"primary"`
	Repo         *Repo         `json:"repo,omitempty"`
	Mounts       []Mount       `json:"mounts"`
	HarnessArgs  []string      `json:"harness_args"`
	SessionID    string        `json:"session_id"`
	ImportedFrom *ImportedFrom `json:"imported_from"`
	// Stealth is set only in the minimal entry of a running stealth box.
	Stealth bool `json:"stealth,omitempty"`
}

// Running is the content of running.json.
type Running struct {
	PID       int       `json:"pid"`
	Container string    `json:"container"`
	StartedAt time.Time `json:"started_at"`
	Profile   string    `json:"profile"`
}

// MaxDisplayTitle is the longest title, in characters, that the status bar,
// the F1 menu and the terminal title show.
const MaxDisplayTitle = 40

// DisplayTitle is a title on one line, cut to MaxDisplayTitle characters
// with an ellipsis. The stored title isn't cut.
func DisplayTitle(title string) string {
	t := strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(t) > MaxDisplayTitle {
		t = string([]rune(t)[:MaxDisplayTitle-1]) + "…"
	}
	return t
}
