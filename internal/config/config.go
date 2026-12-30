// Package config parses config.toml and resolves profiles.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/johanrosenkilde/ai-box/internal/secret"
)

// Harnesses lists the supported harness names.
var Harnesses = []string{"claude", "pi"}

// BoxHome is the home folder of the container user.
const BoxHome = "/home/user"

// DefaultUpdateInterval is the harness update check interval.
const DefaultUpdateInterval = 168 * time.Hour

// BuiltinForward lists the host variables that are always forwarded. A
// trailing * matches a prefix.
var BuiltinForward = []string{"TERM", "COLORTERM", "LANG", "LC_*", "TZ"}

// Entry is an env or mount entry.
type Entry struct {
	Literal  *string       // env entries only
	Source   secret.Source // set when the entry is a source table
	Optional bool
	Mode     string // mounts only: "ro" or "rw"
	// User is true for entries written in the config file.
	User bool
}

// Prompt collects the prompt fragments of a resolved profile.
type Prompt struct {
	Texts []string
	Files []string
	Omit  []string
}

// Resolved is a profile with its chain flattened.
type Resolved struct {
	Name             string
	Chain            []string // root parent first, ends with Name
	Harness          string
	Env              map[string]Entry
	Forward          []string
	Mounts           map[string]Entry // by absolute box target
	Prompt           Prompt
	CustomDockerfile string
	Privileged       bool
	// Credential is "auto", "none", or the ID of one of the harness's
	// credential kinds. The launcher checks the kind against the harness.
	Credential     string
	DockerRunArgs  []string
	UpdateInterval time.Duration
}

// Config is a parsed config file. Profiles are validated when resolved.
type Config struct {
	DefaultProfile string
	UpdateInterval time.Duration
	BaseDockerfile string
	Warnings       []string

	top      layer
	profiles map[string]map[string]any
	dir      string // config folder, for relative paths
}

// layer is the parsed content common to the top level and a profile.
type layer struct {
	env     map[string]envItem
	forward []string
	mounts  map[string]envItem
	prompt  Prompt
}

// envItem is a parsed entry or a removal marker.
type envItem struct {
	remove bool
	entry  Entry
}

var topKeys = map[string]bool{
	"default_profile": true, "update_interval": true, "base_dockerfile": true,
	"env": true, "forward_env": true, "mounts": true, "prompt": true, "profiles": true,
}

var profileKeys = map[string]bool{
	"extends": true, "harness": true, "env": true, "forward_env": true,
	"mounts": true, "prompt": true, "custom_dockerfile": true,
	"privileged": true, "docker_run_args": true, "update_interval": true,
	"credential": true,
}

// DefaultProfileName is the profile used when the config names none.
const DefaultProfileName = "default"

// Load reads the config file in the folder dir. A missing file gives an empty
// config.
func Load(dir string) (*Config, error) {
	path := filepath.Join(dir, "config.toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Parse(nil, dir)
	}
	if err != nil {
		return nil, err
	}
	c, err := Parse(data, dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o044 != 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%s can be read by other users", path))
	}
	return c, nil
}

// Parse parses config.toml content. Relative paths in the file are relative to
// dir.
func Parse(data []byte, dir string) (*Config, error) {
	raw := map[string]any{}
	if len(data) > 0 {
		if _, err := toml.Decode(string(data), &raw); err != nil {
			return nil, err
		}
	}
	for k := range raw {
		if !topKeys[k] {
			return nil, fmt.Errorf("unknown top-level key %q", k)
		}
	}
	c := &Config{
		DefaultProfile: DefaultProfileName,
		UpdateInterval: DefaultUpdateInterval,
		profiles:       map[string]map[string]any{},
		dir:            dir,
	}
	var err error
	if v, ok := raw["default_profile"]; ok {
		if c.DefaultProfile, err = asString(v, "default_profile"); err != nil {
			return nil, err
		}
	}
	if v, ok := raw["update_interval"]; ok {
		if c.UpdateInterval, err = asDuration(v, "update_interval"); err != nil {
			return nil, err
		}
	}
	if v, ok := raw["base_dockerfile"]; ok {
		s, err := asString(v, "base_dockerfile")
		if err != nil {
			return nil, err
		}
		c.BaseDockerfile = c.path(s)
	}
	if c.top, err = parseLayer(raw, "top level"); err != nil {
		return nil, err
	}
	if v, ok := raw["profiles"]; ok {
		tbl, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New(`"profiles" must be a table`)
		}
		for name, p := range tbl {
			pt, ok := p.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("profile %q must be a table", name)
			}
			c.profiles[name] = pt
		}
	}
	return c, nil
}

// path expands ~ and makes a relative path absolute using the config folder.
func (c *Config) path(p string) string {
	p = secret.ExpandHome(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.dir, p)
	}
	return p
}

func asString(v any, key string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%q must be a string", key)
	}
	return s, nil
}

func asDuration(v any, key string) (time.Duration, error) {
	s, err := asString(v, key)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q must be a positive duration such as \"168h\"", key)
	}
	return d, nil
}

func asStringList(v any, key string) ([]string, error) {
	list, ok := v.([]any)
	if !ok {
		if sl, ok := v.([]string); ok {
			return sl, nil
		}
		return nil, fmt.Errorf("%q must be a list of strings", key)
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("%q must be a list of strings", key)
		}
		out = append(out, s)
	}
	return out, nil
}

// parseLayer parses the env, forward_env, mounts and prompt keys of the top
// level or of a profile.
func parseLayer(raw map[string]any, where string) (layer, error) {
	l := layer{env: map[string]envItem{}, mounts: map[string]envItem{}}
	if v, ok := raw["env"]; ok {
		tbl, ok := v.(map[string]any)
		if !ok {
			return l, fmt.Errorf(`%s: "env" must be a table`, where)
		}
		for name, e := range tbl {
			item, err := parseEntry(e, false)
			if err != nil {
				return l, fmt.Errorf("%s: env %s: %w", where, name, err)
			}
			l.env[name] = item
		}
	}
	if v, ok := raw["mounts"]; ok {
		tbl, ok := v.(map[string]any)
		if !ok {
			return l, fmt.Errorf(`%s: "mounts" must be a table`, where)
		}
		for target, e := range tbl {
			item, err := parseEntry(e, true)
			if err != nil {
				return l, fmt.Errorf("%s: mount %s: %w", where, target, err)
			}
			l.mounts[NormalizeTarget(target)] = item
		}
	}
	if v, ok := raw["forward_env"]; ok {
		list, err := asStringList(v, "forward_env")
		if err != nil {
			return l, fmt.Errorf("%s: %w", where, err)
		}
		l.forward = list
	}
	if v, ok := raw["prompt"]; ok {
		tbl, ok := v.(map[string]any)
		if !ok {
			return l, fmt.Errorf(`%s: "prompt" must be a table`, where)
		}
		for k, pv := range tbl {
			switch k {
			case "text":
				s, err := asString(pv, "prompt.text")
				if err != nil {
					return l, fmt.Errorf("%s: %w", where, err)
				}
				l.prompt.Texts = []string{s}
			case "files":
				list, err := asStringList(pv, "prompt.files")
				if err != nil {
					return l, fmt.Errorf("%s: %w", where, err)
				}
				for _, f := range list {
					l.prompt.Files = append(l.prompt.Files, secret.ExpandHome(f))
				}
			case "omit":
				list, err := asStringList(pv, "prompt.omit")
				if err != nil {
					return l, fmt.Errorf("%s: %w", where, err)
				}
				for _, o := range list {
					if o != "base" && o != "harness" && o != "host" {
						return l, fmt.Errorf(`%s: prompt.omit has unknown layer %q (use "base", "harness" or "host")`, where, o)
					}
				}
				l.prompt.Omit = list
			default:
				return l, fmt.Errorf("%s: unknown key %q in prompt", where, k)
			}
		}
	}
	return l, nil
}

// NormalizeTarget turns a mount target into an absolute box path. Targets
// that start with ~/ or are relative are under the container user's home.
func NormalizeTarget(t string) string {
	switch {
	case t == "~":
		return BoxHome
	case strings.HasPrefix(t, "~/"):
		return BoxHome + "/" + strings.TrimPrefix(t, "~/")
	case strings.HasPrefix(t, "/"):
		return filepath.Clean(t)
	default:
		return filepath.Join(BoxHome, t)
	}
}

func parseEntry(v any, mount bool) (envItem, error) {
	switch x := v.(type) {
	case bool:
		if x {
			return envItem{}, errors.New("use false to remove an entry, or a string or source table to set it")
		}
		return envItem{remove: true}, nil
	case string:
		if mount {
			return envItem{}, errors.New("a mount needs a source table, for example { file = \"...\" }")
		}
		s := x
		return envItem{entry: Entry{Literal: &s, User: true}}, nil
	case map[string]any:
		e := Entry{User: true}
		table := map[string]any{}
		for k, val := range x {
			switch k {
			case "optional":
				b, ok := val.(bool)
				if !ok {
					return envItem{}, errors.New(`"optional" must be true or false`)
				}
				e.Optional = b
			case "mode":
				s, ok := val.(string)
				if !ok || (s != "ro" && s != "rw") {
					return envItem{}, errors.New(`"mode" must be "ro" or "rw"`)
				}
				if !mount {
					return envItem{}, errors.New(`"mode" applies to mounts only`)
				}
				e.Mode = s
			default:
				table[k] = val
			}
		}
		src, err := secret.Parse(table)
		if err != nil {
			return envItem{}, err
		}
		e.Source = src
		if mount && e.Mode == "" {
			e.Mode = "ro"
		}
		return envItem{entry: e}, nil
	}
	return envItem{}, fmt.Errorf("unsupported value of type %T", v)
}

// ChooseProfile picks the profile name from the command line flag, the
// AI_BOX_PROFILE value and the config's default.
func (c *Config) ChooseProfile(flag, env string) string {
	switch {
	case flag != "":
		return flag
	case env != "":
		return env
	}
	return c.DefaultProfile
}

// ProfileNames returns all profile names, sorted. The built-in default
// profile is included when the file does not define it.
func (c *Config) ProfileNames() []string {
	seen := map[string]bool{}
	var names []string
	for n := range c.profiles {
		seen[n] = true
		names = append(names, n)
	}
	if !seen[DefaultProfileName] {
		names = append(names, DefaultProfileName)
	}
	sort.Strings(names)
	return names
}

// rawProfile returns the raw table of a profile. An undefined profile named
// "default" is the built-in one that runs claude.
func (c *Config) rawProfile(name string) (map[string]any, bool) {
	if p, ok := c.profiles[name]; ok {
		return p, true
	}
	if name == DefaultProfileName {
		return map[string]any{"harness": "claude"}, true
	}
	return nil, false
}

// Resolve flattens the chain of the named profile. Unknown keys anywhere in
// the chain are errors.
func (c *Config) Resolve(name string) (*Resolved, error) {
	// Collect the chain, child first.
	var chain []string
	seen := map[string]bool{}
	for cur := name; ; {
		if seen[cur] {
			return nil, fmt.Errorf("profile %q: extends cycle through %q", name, cur)
		}
		seen[cur] = true
		raw, ok := c.rawProfile(cur)
		if !ok {
			if cur == name {
				return nil, fmt.Errorf("no such profile %q", name)
			}
			return nil, fmt.Errorf("profile %q extends missing profile %q", chain[len(chain)-1], cur)
		}
		chain = append(chain, cur)
		parent, has := raw["extends"]
		if !has {
			break
		}
		p, err := asString(parent, "extends")
		if err != nil {
			return nil, fmt.Errorf("profile %q: %w", cur, err)
		}
		cur = p
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	r := &Resolved{
		Name:           name,
		Chain:          chain,
		Env:            map[string]Entry{},
		Mounts:         map[string]Entry{},
		UpdateInterval: c.UpdateInterval,
		Credential:     "auto",
	}
	r.Forward = appendUnique(nil, BuiltinForward...)
	apply := func(l layer) {
		for k, it := range l.env {
			if it.remove {
				delete(r.Env, k)
			} else {
				r.Env[k] = it.entry
			}
		}
		for k, it := range l.mounts {
			if it.remove {
				delete(r.Mounts, k)
			} else {
				r.Mounts[k] = it.entry
			}
		}
		r.Forward = appendUnique(r.Forward, l.forward...)
		r.Prompt.Texts = append(r.Prompt.Texts, l.prompt.Texts...)
		r.Prompt.Files = append(r.Prompt.Files, l.prompt.Files...)
		r.Prompt.Omit = appendUnique(r.Prompt.Omit, l.prompt.Omit...)
	}
	apply(c.top)

	for _, pn := range chain {
		raw, _ := c.rawProfile(pn)
		where := fmt.Sprintf("profile %q", pn)
		for k := range raw {
			if !profileKeys[k] {
				return nil, fmt.Errorf("%s: unknown key %q", where, k)
			}
		}
		l, err := parseLayer(raw, where)
		if err != nil {
			return nil, err
		}
		apply(l)
		if v, ok := raw["harness"]; ok {
			h, err := asString(v, "harness")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			if !contains(Harnesses, h) {
				return nil, fmt.Errorf("%s: unknown harness %q (use %s)", where, h, strings.Join(Harnesses, " or "))
			}
			r.Harness = h
		}
		if v, ok := raw["custom_dockerfile"]; ok {
			s, err := asString(v, "custom_dockerfile")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			r.CustomDockerfile = c.path(s)
		}
		if v, ok := raw["credential"]; ok {
			s, err := asString(v, "credential")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			if s == "" || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz-") != "" {
				return nil, fmt.Errorf(`%s: "credential" must be "auto", "none" or a credential kind such as "api-key" or "subscription"`, where)
			}
			r.Credential = s
		}
		if v, ok := raw["privileged"]; ok {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf(`%s: "privileged" must be true or false`, where)
			}
			r.Privileged = b
		}
		if v, ok := raw["docker_run_args"]; ok {
			list, err := asStringList(v, "docker_run_args")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			r.DockerRunArgs = list
		}
		if v, ok := raw["update_interval"]; ok {
			d, err := asDuration(v, "update_interval")
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			r.UpdateInterval = d
		}
	}
	if r.Harness == "" {
		return nil, fmt.Errorf("profile %q has no harness (set harness = \"claude\" or \"pi\" in it or a parent)", name)
	}
	return r, nil
}

// Info summarises what a single profile sets itself, without values.
type Info struct {
	Name         string
	IsDefault    bool
	Parent       string
	Harness      string // of the resolved chain, empty when invalid
	EnvNames     []string
	MountTargets []string
	OtherKeys    []string
	Err          error // non-nil when the profile cannot be resolved
}

// Describe summarises the profile for `ai-box profiles`.
func (c *Config) Describe(name string) Info {
	info := Info{Name: name, IsDefault: name == c.DefaultProfile}
	raw, ok := c.rawProfile(name)
	if !ok {
		info.Err = fmt.Errorf("no such profile %q", name)
		return info
	}
	if p, ok := raw["extends"].(string); ok {
		info.Parent = p
	}
	for k, v := range raw {
		switch k {
		case "extends", "harness":
		case "env":
			if t, ok := v.(map[string]any); ok {
				for n := range t {
					info.EnvNames = append(info.EnvNames, n)
				}
			}
		case "mounts":
			if t, ok := v.(map[string]any); ok {
				for n := range t {
					info.MountTargets = append(info.MountTargets, NormalizeTarget(n))
				}
			}
		default:
			info.OtherKeys = append(info.OtherKeys, k)
		}
	}
	sort.Strings(info.EnvNames)
	sort.Strings(info.MountTargets)
	sort.Strings(info.OtherKeys)
	r, err := c.Resolve(name)
	if err != nil {
		info.Err = err
		return info
	}
	info.Harness = r.Harness
	return info
}

func appendUnique(list []string, add ...string) []string {
	for _, a := range add {
		if !contains(list, a) {
			list = append(list, a)
		}
	}
	return list
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}
