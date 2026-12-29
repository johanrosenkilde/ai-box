package mount

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/secret"
)

// Input is everything the plan depends on.
type Input struct {
	Box     *box.Box
	Profile *config.Resolved
	// Adapter holds the harness mounts, of kind state or config.
	Adapter []Mount
	Policy  policy.Policy
	// RunDir receives generated files for profile mounts.
	RunDir string
	// StateDir is the box's harness state folder on the host. Mounts of kind
	// state below it move into the stealth volume.
	StateDir string
}

// depFolders maps a dependency folder to the project files that indicate it.
var depFolders = []struct {
	name  string
	files []string
}{
	{"node_modules", []string{"package.json"}},
	{".venv", []string{"pyproject.toml", "requirements.txt", "setup.py", "setup.cfg", "Pipfile"}},
}

// Plan returns the full mount list of a box.
//
// Mounts the user gives explicitly (stored in box.json) and the adapter's
// harness config mounts are exempt from the blank and stealth checks. Profile
// mounts are checked: a file source reads from the host and is refused in a
// blank box, and a read-write mount writes to the host and is refused in a
// stealth box.
func Plan(in Input) ([]Mount, error) {
	var out []Mount
	pol := in.Policy
	b := in.Box

	primary := Mount{Host: b.Primary.Host, Box: b.Primary.Box, Mode: RW, Kind: KindPrimary}
	switch {
	case pol.Blank && pol.Stealth:
		primary = Mount{Volume: policy.StealthVolume(b.ID), Subpath: "work", Box: b.Primary.Box, Mode: RW, Kind: KindPrimary}
	case pol.Blank:
		primary.Create = true
	default:
		if err := mustExist(primary.Host, "primary folder"); err != nil {
			return nil, err
		}
		if pol.Stealth {
			primary.Mode = RO
		}
	}
	out = append(out, primary)

	for _, m := range b.Mounts {
		if err := mustExist(m.Host, "mount"); err != nil {
			return nil, err
		}
		mode := m.Mode
		if mode != RW {
			mode = RO
		}
		out = append(out, Mount{Host: m.Host, Box: m.Box, Mode: mode, Kind: KindUser})
	}

	// Dependency folders go right after the mounts they cover.
	if in.StateDir != "" && !pol.Stealth {
		var deps []Mount
		for _, m := range out {
			if m.Mode != RW || m.Host == "" {
				continue
			}
			deps = append(deps, depMounts(m, in.StateDir)...)
		}
		out = append(out, deps...)
	}

	prof, err := profileMounts(in)
	if err != nil {
		return nil, err
	}
	out = append(out, prof...)

	for _, m := range in.Adapter {
		if m.Kind == KindState && pol.Stealth && in.StateDir != "" {
			rel, err := filepath.Rel(in.StateDir, m.Host)
			if err == nil && !strings.HasPrefix(rel, "..") {
				m.Volume = policy.StealthVolume(b.ID)
				m.Subpath = filepath.ToSlash(filepath.Join("state", rel))
				m.Host = ""
			}
		}
		out = append(out, m)
	}

	return out, validate(out)
}

func mustExist(p, what string) error {
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s %s does not exist", what, p)
		}
		return fmt.Errorf("%s %s: %w", what, p, err)
	}
	return nil
}

func depMounts(m Mount, stateDir string) []Mount {
	var out []Mount
	for _, d := range depFolders {
		_, err := os.Stat(filepath.Join(m.Host, d.name))
		found := err == nil
		for _, f := range d.files {
			if _, err := os.Stat(filepath.Join(m.Host, f)); err == nil {
				found = true
			}
		}
		if !found {
			continue
		}
		key := strings.TrimPrefix(m.Box, BoxRoot+"/")
		out = append(out, Mount{
			Host:   filepath.Join(stateDir, "deps", strings.ReplaceAll(key, "/", "-"), d.name),
			Box:    path.Join(m.Box, d.name),
			Mode:   RW,
			Kind:   KindDeps,
			Create: true,
		})
	}
	return out
}

func profileMounts(in Input) ([]Mount, error) {
	if in.Profile == nil {
		return nil, nil
	}
	targets := make([]string, 0, len(in.Profile.Mounts))
	for t := range in.Profile.Mounts {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	var out []Mount
	for i, target := range targets {
		e := in.Profile.Mounts[target]
		mode := e.Mode
		if mode == "" {
			mode = RO
		}
		label := fmt.Sprintf("profile %q mount %s", in.Profile.Name, target)
		m := Mount{Box: target, Mode: mode, Kind: KindProfile, Optional: e.Optional, Entry: target}
		if ps, ok := e.Source.(secret.PathSource); ok {
			if in.Policy.Blank {
				return nil, fmt.Errorf("%s reads %s from the host, which a blank box doesn't allow; "+
					"remove the mount, or pass it with -m", label, ps.Path())
			}
			m.Host = ps.Path()
			if in.Policy.Stealth && mode == RW {
				return nil, fmt.Errorf("%s is read-write, which writes to the host, which a stealth box doesn't allow; "+
					"make it read-only, or pass it with -m %s:rw", label, ps.Path())
			}
			if _, err := os.Stat(m.Host); err != nil {
				if os.IsNotExist(err) && e.Optional {
					continue
				}
				return nil, fmt.Errorf("%s: %s does not exist", label, m.Host)
			}
		} else {
			// A generated private file, so the host isn't exposed.
			m.Generate = e.Source
			m.Host = filepath.Join(in.RunDir, "mounts", fmt.Sprintf("%02d", i))
		}
		out = append(out, m)
	}
	return out, nil
}

// validate rejects duplicate box targets and duplicate host paths among
// the user-visible mounts.
func validate(ms []Mount) error {
	targets := map[string]Kind{}
	hosts := map[string]Mount{}
	for _, m := range ms {
		if prev, dup := targets[m.Box]; dup {
			return fmt.Errorf("two mounts at %s (%s and %s)", m.Box, prev, m.Kind)
		}
		targets[m.Box] = m.Kind
		switch m.Kind {
		case KindPrimary, KindUser, KindProfile:
			if m.Host == "" || m.Generate != nil {
				continue
			}
			if prev, dup := hosts[m.Host]; dup {
				return fmt.Errorf("%s is mounted twice (at %s and %s)", m.Host, prev.Box, m.Box)
			}
			hosts[m.Host] = m
		}
	}
	return nil
}
