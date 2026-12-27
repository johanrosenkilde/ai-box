// Package box defines the Box type, its box.json schema and the Store that
// keeps boxes in the data folder. It is the only package that reads or writes
// box.json.
package box

import (
	"time"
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
	File   string `json:"file,omitempty"`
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
