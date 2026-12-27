// Package mount builds the list of mounts of a box from the box, its profile,
// the harness adapter and the storage policy.
package mount

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/secret"
)

// Mode values.
const (
	RO = "ro"
	RW = "rw"
)

// Kind says where a mount comes from.
type Kind string

const (
	KindPrimary Kind = "primary" // the primary folder, or the work folder of a blank box
	KindUser    Kind = "user"    // -m or F1 mounts, stored in box.json
	KindProfile Kind = "profile" // from the profile's mounts table
	KindState   Kind = "state"   // private harness state
	KindConfig  Kind = "config"  // read-only host harness config
	KindDeps    Kind = "deps"    // per-platform dependency folder
)

// Mount is one mount of the container. A mount either has a Host path or a
// Volume.
type Mount struct {
	Host string
	Box  string
	Mode string
	Kind Kind

	// Volume and Subpath name a Docker volume source instead of a host path.
	Volume  string
	Subpath string

	// Generate is set for profile mounts whose source is a command or a
	// variable. The launcher writes the value to Host before starting.
	Generate secret.Source
	// Optional skips the mount when the source has no value.
	Optional bool
	// Create asks the launcher to create the host folder first.
	Create bool
	// Profile names the profile entry for messages.
	Entry string
}

// BoxRoot is the folder in the box that holds the work mounts.
const BoxRoot = "/work"

// BlankName is the folder name of a blank box's primary folder.
const BlankName = "blank"

// BoxPath returns the box path for a host folder. The path is /work/<name>.
// When that is taken, parent components are prepended, joined by dashes,
// until the path is unique.
func BoxPath(host string, taken map[string]bool) string {
	parts := splitPath(host)
	if len(parts) == 0 {
		parts = []string{"root"}
	}
	for n := 1; n <= len(parts); n++ {
		name := strings.Join(parts[len(parts)-n:], "-")
		p := path.Join(BoxRoot, name)
		if !taken[p] {
			return p
		}
	}
	// Every combination is taken: add a numeric suffix.
	base := path.Join(BoxRoot, strings.Join(parts, "-"))
	for i := 2; ; i++ {
		p := fmt.Sprintf("%s-%d", base, i)
		if !taken[p] {
			return p
		}
	}
}

func splitPath(p string) []string {
	var parts []string
	for _, c := range strings.Split(filepath.Clean(p), string(filepath.Separator)) {
		if c != "" && c != "." {
			parts = append(parts, c)
		}
	}
	return parts
}

// ParseSpec parses a -m argument: PATH or PATH:rw or PATH:ro. A relative PATH
// is relative to cwd and ~ is the user's home. The default mode is read-only.
func ParseSpec(arg, cwd string) (host, mode string, err error) {
	mode = RO
	switch {
	case strings.HasSuffix(arg, ":rw"):
		mode, arg = RW, strings.TrimSuffix(arg, ":rw")
	case strings.HasSuffix(arg, ":ro"):
		arg = strings.TrimSuffix(arg, ":ro")
	}
	if arg == "" {
		return "", "", fmt.Errorf("empty mount path")
	}
	arg = secret.ExpandHome(arg)
	if !filepath.IsAbs(arg) {
		arg = filepath.Join(cwd, arg)
	}
	return filepath.Clean(arg), mode, nil
}
