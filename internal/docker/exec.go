package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// EnvBinary names the variable that overrides the docker binary.
const EnvBinary = "AI_BOX_DOCKER"

// Exec implements Runner by calling the docker command line client.
type Exec struct {
	// Binary is the docker executable. It defaults to AI_BOX_DOCKER, then
	// "docker".
	Binary string
}

// NewExec returns a Runner that calls the docker binary.
func NewExec() *Exec { return &Exec{} }

func (e *Exec) binary() string {
	if e.Binary != "" {
		return e.Binary
	}
	if b := os.Getenv(EnvBinary); b != "" {
		return b
	}
	return "docker"
}

// output runs docker and returns its stdout. A failing command gives an error
// that contains the trimmed stderr.
func (e *Exec) output(ctx context.Context, args ...string) (string, string, error) {
	if err := testguard.CheckDocker(e.binary()); err != nil {
		return "", "", err
	}
	cmd := exec.CommandContext(ctx, e.binary(), args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.String(), errb.String(), fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(errb.String()))
		}
		return "", "", fmt.Errorf("running docker: %w", err)
	}
	return out.String(), errb.String(), nil
}

func (e *Exec) ImageExists(ctx context.Context, tag string) (bool, error) {
	_, stderr, err := e.output(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
	if err == nil {
		return true, nil
	}
	if strings.Contains(stderr, "No such image") || strings.Contains(stderr, "no such image") {
		return false, nil
	}
	return false, err
}

func (e *Exec) Build(ctx context.Context, b BuildSpec) error {
	if err := testguard.CheckDocker(e.binary()); err != nil {
		return err
	}
	args := []string{"build", "-t", b.Tag}
	if b.Dockerfile != "" {
		args = append(args, "-f", b.Dockerfile)
	}
	for _, k := range sortedKeys(b.Args) {
		args = append(args, "--build-arg", k+"="+b.Args[k])
	}
	for _, k := range sortedKeys(b.Labels) {
		args = append(args, "--label", k+"="+b.Labels[k])
	}
	args = append(args, b.ContextDir)
	cmd := exec.CommandContext(ctx, e.binary(), args...)
	var errb bytes.Buffer
	cmd.Stdout = b.Out
	cmd.Stderr = &errb
	if b.Out != nil {
		cmd.Stderr = b.Out
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker build %s failed: %w\n%s", b.Tag, err, tail(errb.String(), 2000))
	}
	return nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func (e *Exec) RemoveImage(ctx context.Context, tag string) error {
	_, stderr, err := e.output(ctx, "rmi", tag)
	if err != nil && strings.Contains(stderr, "No such image") {
		return nil
	}
	return err
}

func (e *Exec) Run(ctx context.Context, s RunSpec, io IO) (int, error) {
	return e.stream(ctx, s.Args, s.Env, io)
}

func (e *Exec) stream(ctx context.Context, args, env []string, io IO) (int, error) {
	if err := testguard.CheckDocker(e.binary()); err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, e.binary(), args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = io.In, io.Out, io.Err
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, fmt.Errorf("running docker: %w", err)
}

func (e *Exec) Inspect(ctx context.Context, container string) (ContainerState, error) {
	out, _, err := e.output(ctx, "inspect", "--format", "{{json .State}}", container)
	if err != nil {
		return ContainerState{}, err
	}
	var raw struct {
		Status     string
		Running    bool
		ExitCode   int
		OOMKilled  bool
		Error      string
		FinishedAt time.Time
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &raw); err != nil {
		return ContainerState{}, fmt.Errorf("parsing docker inspect output: %w", err)
	}
	return ContainerState(raw), nil
}

func (e *Exec) Stop(ctx context.Context, container string) error {
	_, stderr, err := e.output(ctx, "stop", "--time", "10", container)
	if err != nil && strings.Contains(stderr, "No such container") {
		return nil
	}
	return err
}

// Path is the docker executable that Exec runs.
func (e *Exec) Path() string { return e.binary() }

func (e *Exec) Remove(ctx context.Context, container string) error {
	_, stderr, err := e.output(ctx, "rm", "-f", container)
	if err != nil && strings.Contains(stderr, "No such container") {
		return nil
	}
	return err
}

func (e *Exec) Exec(ctx context.Context, container string, cmd []string, io IO) (int, error) {
	args := append([]string{"exec", "-i"}, container)
	if f, ok := io.In.(*os.File); ok && isTerminal(f) {
		args = []string{"exec", "-it", container}
	}
	return e.stream(ctx, append(args, cmd...), nil, io)
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func labelFilters(labels map[string]string) []string {
	var args []string
	for _, k := range sortedKeys(labels) {
		v := k
		if labels[k] != "" {
			v = k + "=" + labels[k]
		}
		args = append(args, "--filter", "label="+v)
	}
	return args
}

func (e *Exec) List(ctx context.Context, labels map[string]string) ([]Container, error) {
	args := append([]string{"ps", "-a", "--no-trunc", "--format", "{{json .}}"}, labelFilters(labels)...)
	out, _, err := e.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var res []Container
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var raw struct {
			ID     string
			Names  string
			State  string
			Labels string
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return nil, fmt.Errorf("parsing docker ps output: %w", err)
		}
		res = append(res, Container{ID: raw.ID, Name: raw.Names, State: raw.State, Labels: parseLabels(raw.Labels)})
	}
	return res, nil
}

func parseLabels(s string) map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func (e *Exec) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	args := []string{"volume", "create"}
	for _, k := range sortedKeys(labels) {
		args = append(args, "--label", k+"="+labels[k])
	}
	_, _, err := e.output(ctx, append(args, name)...)
	return err
}

func (e *Exec) RemoveVolume(ctx context.Context, name string) error {
	_, stderr, err := e.output(ctx, "volume", "rm", "-f", name)
	if err != nil && strings.Contains(stderr, "No such volume") {
		return nil
	}
	return err
}

func (e *Exec) ListVolumes(ctx context.Context, labels map[string]string) ([]string, error) {
	args := append([]string{"volume", "ls", "-q"}, labelFilters(labels)...)
	out, _, err := e.output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
