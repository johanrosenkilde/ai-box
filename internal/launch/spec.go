// Package launch turns a box, its profile and its mounts into a container
// launch specification, and runs the box.
package launch

import (
	"fmt"
	"sort"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/policy"
)

// Label keys put on every container.
const (
	LabelBox     = "ai-box.box"
	LabelHarness = "ai-box.harness"
	LabelStealth = "ai-box.stealth"
	// LabelScope marks the data folder that a container or volume belongs
	// to. The sweeps only touch objects of their own data folder.
	LabelScope = "ai-box.data"
	// LabelLauncherPID is on stealth volumes, for people who inspect them.
	LabelLauncherPID = "ai-box.launcher-pid"
)

// ContainerName is the name of the container of a box.
func ContainerName(boxID string) string { return "ai-box-" + boxID }

// EnvVar is one environment variable of the container.
type EnvVar struct{ Key, Value string }

// LaunchSpec is a plain value that describes a container to start.
type LaunchSpec struct {
	Name       string
	Image      string
	TTY        bool
	WorkDir    string
	Mounts     []mount.Mount
	Env        []EnvVar // sorted by key
	Command    []string
	Labels     map[string]string
	Privileged bool
	ExtraArgs  []string
}

// Input is everything BuildSpec needs. It contains resolved values, so the
// function itself does no I/O.
type Input struct {
	Box     *box.Box
	Profile *config.Resolved
	Policy  policy.Policy
	Image   string
	Mounts  []mount.Mount
	Command []string
	TTY     bool

	// HostEnv is the host's environment. Only names listed in the profile's
	// forwarding list are copied from it.
	HostEnv map[string]string
	// Secrets holds the resolved values of the profile's source entries by
	// variable name. An entry without a value is an error unless optional.
	Secrets map[string]string
	// AdapterEnv comes from the harness adapter and can't be overridden by
	// the profile.
	AdapterEnv map[string]string
	// Unset lists variables that the container doesn't get, whatever the
	// profile, the host environment or the adapter set.
	Unset []string
	// Extra holds variables that ai-box derives itself, such as the git
	// identity and the GitHub token.
	Extra map[string]string

	UID, GID int

	// Scope is the value of the scope label. Nothing is added when empty.
	Scope string
}

// BuildSpec assembles the launch specification.
func BuildSpec(in Input) (LaunchSpec, error) {
	env := map[string]string{}

	for _, name := range sortedKeys(in.HostEnv) {
		if forwarded(in.Profile.Forward, name) {
			env[name] = in.HostEnv[name]
		}
	}
	for _, name := range sortedEntryKeys(in.Profile.Env) {
		e := in.Profile.Env[name]
		switch {
		case e.Literal != nil:
			env[name] = *e.Literal
		default:
			v, ok := in.Secrets[name]
			if !ok {
				if e.Optional {
					continue
				}
				return LaunchSpec{}, fmt.Errorf("no value for %s (%s)", name, e.Source.Describe())
			}
			env[name] = v
		}
	}
	for k, v := range in.Extra {
		env[k] = v
	}
	for k, v := range in.AdapterEnv {
		env[k] = v
	}
	for _, k := range in.Unset {
		delete(env, k)
	}
	env["HOME"] = config.BoxHome
	env["AI_BOX_ID"] = in.Box.ID
	env["AI_BOX_PROFILE"] = in.Profile.Name
	env["AI_BOX_HARNESS"] = in.Box.Harness
	env["AI_BOX_UID"] = fmt.Sprint(in.UID)
	env["AI_BOX_GID"] = fmt.Sprint(in.GID)

	stealth := "0"
	if in.Policy.Stealth {
		stealth = "1"
	}
	spec := LaunchSpec{
		Name:    ContainerName(in.Box.ID),
		Image:   in.Image,
		TTY:     in.TTY,
		WorkDir: in.Box.Primary.Box,
		Mounts:  in.Mounts,
		Command: in.Command,
		Labels: map[string]string{
			LabelBox:     in.Box.ID,
			LabelHarness: in.Box.Harness,
			LabelStealth: stealth,
		},
		Privileged: in.Profile.Privileged,
		ExtraArgs:  in.Profile.DockerRunArgs,
	}
	if in.Scope != "" {
		spec.Labels[LabelScope] = in.Scope
	}
	for _, k := range sortedKeys(env) {
		spec.Env = append(spec.Env, EnvVar{k, env[k]})
	}
	return spec, nil
}

func forwarded(patterns []string, name string) bool {
	for _, p := range patterns {
		if p == name {
			return true
		}
		if prefix, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// RunArgs returns the `docker run` argument list, starting with "run".
// Variable values are not part of it: they are passed through the docker
// client's own environment (see ProcessEnv), so they don't show up in
// process listings.
func (s LaunchSpec) RunArgs() []string {
	args := []string{"run", "--name", s.Name, "-i"}
	if s.TTY {
		args = append(args, "-t")
	}
	args = append(args, "--workdir", s.WorkDir)
	if s.Privileged {
		args = append(args, "--privileged")
	}
	for _, k := range sortedKeys(s.Labels) {
		args = append(args, "--label", k+"="+s.Labels[k])
	}
	for _, m := range s.Mounts {
		args = append(args, "--mount", mountArg(m))
	}
	for _, e := range s.Env {
		args = append(args, "-e", e.Key)
	}
	args = append(args, s.ExtraArgs...)
	args = append(args, s.Image)
	return append(args, s.Command...)
}

// ProcessEnv returns the KEY=VALUE pairs that the docker client needs in its
// environment, matching the `-e KEY` arguments.
func (s LaunchSpec) ProcessEnv() []string {
	out := make([]string, len(s.Env))
	for i, e := range s.Env {
		out[i] = e.Key + "=" + e.Value
	}
	return out
}

// RunSpec converts the launch spec for a docker.Runner.
func (s LaunchSpec) RunSpec() docker.RunSpec {
	return docker.RunSpec{Name: s.Name, Args: s.RunArgs(), Env: s.ProcessEnv()}
}

func mountArg(m mount.Mount) string {
	var fields []string
	if m.Volume != "" {
		fields = []string{"type=volume", "source=" + m.Volume, "target=" + m.Box}
		if m.Subpath != "" {
			fields = append(fields, "volume-subpath="+m.Subpath)
		}
	} else {
		fields = []string{"type=bind", "source=" + m.Host, "target=" + m.Box}
	}
	if m.Mode != mount.RW {
		fields = append(fields, "readonly")
	}
	for i, f := range fields {
		fields[i] = csvQuote(f)
	}
	return strings.Join(fields, ",")
}

// csvQuote quotes a field the way docker's --mount parser expects when it
// contains a comma or a quote.
func csvQuote(f string) string {
	if strings.ContainsAny(f, `,"`) {
		return `"` + strings.ReplaceAll(f, `"`, `""`) + `"`
	}
	return f
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedEntryKeys(m map[string]config.Entry) []string { return sortedKeys(m) }
