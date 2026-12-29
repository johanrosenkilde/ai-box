// Package prompt composes the global prompt file of a box.
package prompt

import (
	"fmt"
	"path"
	"strings"

	"github.com/johanrosenkilde/ai-box/assets"
)

// Mount is one line of the mount list in the prompt.
type Mount struct {
	Box  string
	Host string // empty for mounts that don't come from a host folder
	Mode string
}

// Input is everything the prompt depends on.
type Input struct {
	Mounts  []Mount
	Harness string
	// HostFile is the content of the host's global instructions file, or
	// empty when there is none.
	HostFile string
	// ProfileParts are the profile's prompt texts and file contents, root
	// parent first.
	ProfileParts []string
	// Omit lists the layers to drop: "base", "harness" or "host".
	Omit []string
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// mountList is the "Mounts" section. It is part of the prompt even when the
// base layer is omitted, because the agent can't work out its mounts
// otherwise.
func mountList(ms []Mount) string {
	var sb strings.Builder
	sb.WriteString("## Mounts\n\n")
	if len(ms) == 0 {
		sb.WriteString("No folders are mounted.\n")
		return sb.String()
	}
	for _, m := range ms {
		access := "read-only"
		if m.Mode == "rw" {
			access = "read-write"
		}
		if m.Host != "" {
			fmt.Fprintf(&sb, "- `%s` (%s) is the host folder `%s`\n", m.Box, access, m.Host)
		} else {
			fmt.Fprintf(&sb, "- `%s` (%s) is a file or folder that the profile provides\n", m.Box, access)
		}
	}
	return sb.String()
}

// Compose returns the prompt file: the base, the harness part, the host
// file and the profile parts, in this order.
func Compose(in Input) (string, error) {
	var parts []string
	list := mountList(in.Mounts)
	if !contains(in.Omit, "base") {
		base, err := assets.FS.ReadFile("prompt/base.md")
		if err != nil {
			return "", err
		}
		text := string(base)
		if strings.Contains(text, "{{mounts}}") {
			text = strings.Replace(text, "{{mounts}}", strings.TrimRight(list, "\n"), 1)
		} else {
			text += "\n" + list
		}
		parts = append(parts, text)
	} else {
		parts = append(parts, list)
	}
	if !contains(in.Omit, "harness") {
		if data, err := assets.FS.ReadFile(path.Join("prompt", in.Harness+".md")); err == nil {
			parts = append(parts, string(data))
		}
	}
	if !contains(in.Omit, "host") && strings.TrimSpace(in.HostFile) != "" {
		parts = append(parts, in.HostFile)
	}
	for _, p := range in.ProfileParts {
		if strings.TrimSpace(p) != "" {
			parts = append(parts, p)
		}
	}
	for i, p := range parts {
		parts[i] = strings.TrimRight(p, "\n") + "\n"
	}
	return strings.Join(parts, "\n"), nil
}
