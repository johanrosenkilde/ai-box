// Package policy holds the storage policy switches of a box.
package policy

// Policy is set by the --blank and --stealth switches, which are independent.
type Policy struct {
	Blank   bool
	Stealth bool
}

// Persistent reports whether the box is recorded on disk and can be resumed.
func (p Policy) Persistent() bool { return !p.Stealth }

// StealthVolumePrefix starts the name of every stealth volume.
const StealthVolumePrefix = "ai-box-stealth-"

// StealthVolume is the Docker volume that holds the state of a stealth box.
func StealthVolume(boxID string) string { return StealthVolumePrefix + boxID }
