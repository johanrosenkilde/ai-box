// Package paths locates the data, config, cache and run folders.
package paths

import (
	"os"
	"path/filepath"
)

// Environment variables that override the default folders.
const (
	EnvData   = "AI_BOX_DATA"
	EnvConfig = "AI_BOX_CONFIG"
	EnvCache  = "AI_BOX_CACHE"
)

// Paths holds the resolved base folders.
type Paths struct {
	Data   string
	Config string
	Cache  string
}

// Resolve returns the folders for the given home folder and environment
// lookup function.
func Resolve(home string, getenv func(string) string) Paths {
	pick := func(env, rel string) string {
		if v := getenv(env); v != "" {
			return v
		}
		return filepath.Join(home, rel)
	}
	return Paths{
		Data:   pick(EnvData, ".local/share/ai-box"),
		Config: pick(EnvConfig, ".config/ai-box"),
		Cache:  pick(EnvCache, ".cache/ai-box"),
	}
}

// FromEnv resolves the folders from the process environment.
func FromEnv() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return Resolve(home, os.Getenv), nil
}

// BoxesDir is the folder that holds one subfolder per box.
func (p Paths) BoxesDir() string { return filepath.Join(p.Data, "boxes") }

// BoxDir is the folder of one box.
func (p Paths) BoxDir(id string) string { return filepath.Join(p.BoxesDir(), id) }

// StealthDir holds the working data of running stealth boxes: a store with
// one folder per box. Nothing in it outlives the box.
func (p Paths) StealthDir() string { return filepath.Join(p.Cache, "stealth") }

// ImagesFile records harness versions and update checks.
func (p Paths) ImagesFile() string { return filepath.Join(p.Data, "images.json") }

// ConfigFile is the config.toml path.
func (p Paths) ConfigFile() string { return filepath.Join(p.Config, "config.toml") }

// RunDir holds generated files of a running box.
func (p Paths) RunDir(id string) string { return filepath.Join(p.Cache, "run", id) }

// BuildDir holds image build contexts.
func (p Paths) BuildDir() string { return filepath.Join(p.Cache, "build") }

// UpdateLog receives the output of background harness updates.
func (p Paths) UpdateLog() string { return filepath.Join(p.Cache, "update.log") }

// UpdateLock is held by a running background update.
func (p Paths) UpdateLock() string { return filepath.Join(p.Cache, "update.lock") }
