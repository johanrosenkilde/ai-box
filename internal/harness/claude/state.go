package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/credproxy"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/mount"
)

// SharedItems are the entries of the host's ~/.claude that the box sees
// read-only on top of its private folder.
var SharedItems = []string{
	"settings.json", "skills", "agents", "commands", "output-styles",
	"keybindings.json", "plugins",
}

// mcpKeys are the per-project settings copied from the host project entry.
var mcpKeys = []string{"mcpServers", "enabledMcpjsonServers", "disabledMcpjsonServers", "mcpContextUris"}

// EncodePath turns a folder path into the name Claude Code uses for the
// folder of that project's transcripts.
func EncodePath(p string) string {
	var sb strings.Builder
	for _, r := range p {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	return sb.String()
}

// InitState creates the private .claude folder and .claude.json of a new box.
// The .claude.json is a copy of the host's file in which the /work folders
// are trusted (see trustMounts) and the MCP settings of the host project
// folders are copied to their box paths.
func (*Adapter) InitState(stateDir string, b *box.Box, host harness.HostInfo) error {
	if err := host.Check(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(stateDir, ".claude"), 0o755); err != nil {
		return err
	}
	cfg := map[string]any{}
	data, err := os.ReadFile(filepath.Join(host.Home, ".claude.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("reading the host's .claude.json: %w", err)
		}
	case errors.Is(err, fs.ErrNotExist):
		cfg["hasCompletedOnboarding"] = true
	default:
		return err
	}
	cfg["bypassPermissionsModeAccepted"] = true
	// A subscription-style key would move the box off API billing.
	delete(cfg, "primaryApiKey")

	hostProjects, _ := cfg["projects"].(map[string]any)
	delete(cfg, "projects")
	trustMounts(cfg, b, hostProjects)

	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, ".claude.json"), out, 0o600)
}

// trustMounts sets hasTrustDialogAccepted for /work and for the box path of
// every mount of the box. Every mounted folder is trusted: the mounts decide
// what the box can reach, and that replaces Claude Code's own trust prompts.
// When hostProjects is not nil, the MCP settings of a mount's host folder are
// copied to its box path.
func trustMounts(cfg map[string]any, b *box.Box, hostProjects map[string]any) {
	projects, _ := cfg["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
	}
	trust := func(boxPath string) map[string]any {
		p, _ := projects[boxPath].(map[string]any)
		if p == nil {
			p = map[string]any{}
			projects[boxPath] = p
		}
		p["hasTrustDialogAccepted"] = true
		return p
	}
	trust("/work")
	mounts := append([]box.Mount{b.Primary}, b.Mounts...)
	for _, m := range mounts {
		p := trust(m.Box)
		if hp, ok := hostProjects[m.Host].(map[string]any); ok {
			for _, k := range mcpKeys {
				if v, ok := hp[k]; ok {
					p[k] = v
				}
			}
		}
	}
	cfg["projects"] = projects
}

// PrepareLaunch trusts the box paths of the current mounts in the box's
// .claude.json. With an API key it approves the box's proxy token as the key,
// and with a subscription it marks the onboarding as done, so that no login
// screen appears. It runs at every container start, so that mounts added in
// the F1 menu are trusted after the restart.
func (*Adapter) PrepareLaunch(lc harness.LaunchContext) error {
	path := filepath.Join(lc.StateDir, ".claude.json")
	cfg := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("reading the box's .claude.json: %w", err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	trustMounts(cfg, lc.Box, nil)
	switch lc.CredentialKind {
	case KindAPIKey:
		approveKey(cfg, lc.BoxToken)
	case KindSubscription:
		approveKey(cfg, "")
		cfg["hasCompletedOnboarding"] = true
	default:
		approveKey(cfg, "")
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

// approveKey records the last 20 characters of the box's proxy token as
// approved, which is how Claude Code remembers the answer to "use this API
// key?". Approved entries of earlier ai-box tokens are removed. An empty key
// only removes them.
func approveKey(cfg map[string]any, key string) {
	suffix := key
	if len(suffix) > 20 {
		suffix = suffix[len(suffix)-20:]
	}
	resp, _ := cfg["customApiKeyResponses"].(map[string]any)
	if resp == nil {
		if suffix == "" {
			return
		}
		resp = map[string]any{"rejected": []any{}}
	}
	approved := []any{}
	have := false
	old, _ := resp["approved"].([]any)
	for _, a := range old {
		s, _ := a.(string)
		if s == suffix && suffix != "" {
			have = true
		} else if credproxy.IsTokenSuffix(s) {
			continue
		}
		approved = append(approved, a)
	}
	if !have && suffix != "" {
		approved = append(approved, suffix)
	}
	resp["approved"] = approved
	cfg["customApiKeyResponses"] = resp
}

// Mounts returns the private state mounts, then the host's shared config
// mounts, read-only. Symlinks are replaced by their targets, so skills linked
// from a dotfiles repository work in the box.
func (*Adapter) Mounts(lc harness.LaunchContext) ([]mount.Mount, error) {
	if err := lc.Host.Check(); err != nil {
		return nil, err
	}
	boxClaude := BoxHome + "/.claude"
	out := []mount.Mount{
		{Host: filepath.Join(lc.StateDir, ".claude"), Box: boxClaude, Mode: mount.RW, Kind: mount.KindState},
		{Host: filepath.Join(lc.StateDir, ".claude.json"), Box: BoxHome + "/.claude.json", Mode: mount.RW, Kind: mount.KindState},
	}
	hostClaude := filepath.Join(lc.Host.Home, ".claude")
	for _, item := range SharedItems {
		src := filepath.Join(hostClaude, item)
		target, err := filepath.EvalSymlinks(src)
		if err != nil {
			continue // missing or dangling
		}
		out = append(out, mount.Mount{Host: target, Box: boxClaude + "/" + item, Mode: mount.RO, Kind: mount.KindConfig})
		info, err := os.Stat(target)
		if err != nil || !info.IsDir() {
			continue
		}
		out = append(out, nestedLinks(target, boxClaude+"/"+item)...)
		if item == "plugins" {
			// Plugin metadata records absolute host paths.
			out = append(out, mount.Mount{Host: target, Box: src, Mode: mount.RO, Kind: mount.KindConfig})
		}
	}
	return out, nil
}

// nestedLinks finds symlinks below dir and returns read-only mounts of their
// targets at the matching box paths.
func nestedLinks(dir, boxDir string) []mount.Mount {
	var out []mount.Mount
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, mount.Mount{Host: target, Box: boxDir + "/" + filepath.ToSlash(rel), Mode: mount.RO, Kind: mount.KindConfig})
		return nil
	})
	return out
}
