package docker

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Call is one recorded call to the fake runner.
type Call struct {
	Method string
	Args   []string
}

func (c Call) String() string { return c.Method + " " + strings.Join(c.Args, " ") }

// Fake is a Runner that records its calls and returns scripted results. The
// zero value works: no images exist, runs exit with 0 and nothing is listed.
type Fake struct {
	mu sync.Mutex

	Calls []Call

	Images     map[string]bool // existing image tags; Build adds to it
	Volumes    map[string]map[string]string
	Containers map[string]Container

	// RunFunc replaces the default Run behaviour.
	RunFunc func(ctx context.Context, s RunSpec, io IO) (int, error)
	// RunExit is the exit code of Run when RunFunc is nil.
	RunExit int
	// States holds the result of Inspect by container name.
	States map[string]ContainerState
	// Errors maps a method name to an error that the method returns.
	Errors map[string]error
	// ExecExit is the exit code of Exec.
	ExecExit int
}

func (f *Fake) record(method string, args ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, Call{Method: method, Args: args})
	return f.Errors[method]
}

// CallsTo returns the recorded calls of one method.
func (f *Fake) CallsTo(method string) []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Call
	for _, c := range f.Calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *Fake) ImageExists(_ context.Context, tag string) (bool, error) {
	if err := f.record("ImageExists", tag); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Images[tag], nil
}

func (f *Fake) Build(_ context.Context, b BuildSpec) error {
	if err := f.record("Build", b.Tag, b.ContextDir, b.Dockerfile); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Images == nil {
		f.Images = map[string]bool{}
	}
	f.Images[b.Tag] = true
	return nil
}

func (f *Fake) RemoveImage(_ context.Context, tag string) error {
	if err := f.record("RemoveImage", tag); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Images, tag)
	return nil
}

func (f *Fake) Run(ctx context.Context, s RunSpec, io IO) (int, error) {
	if err := f.record("Run", s.Args...); err != nil {
		return -1, err
	}
	if f.RunFunc != nil {
		return f.RunFunc(ctx, s, io)
	}
	return f.RunExit, nil
}

func (f *Fake) Inspect(_ context.Context, container string) (ContainerState, error) {
	if err := f.record("Inspect", container); err != nil {
		return ContainerState{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.States[container]; ok {
		return st, nil
	}
	return ContainerState{Status: "exited", ExitCode: f.RunExit}, nil
}

func (f *Fake) Stop(_ context.Context, container string) error {
	return f.record("Stop", container)
}

func (f *Fake) Remove(_ context.Context, container string) error {
	if err := f.record("Remove", container); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Containers, container)
	return nil
}

func (f *Fake) Exec(_ context.Context, container string, cmd []string, _ IO) (int, error) {
	if err := f.record("Exec", append([]string{container}, cmd...)...); err != nil {
		return -1, err
	}
	return f.ExecExit, nil
}

func matches(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || (v != "" && got != v) {
			return false
		}
	}
	return true
}

func (f *Fake) List(_ context.Context, labels map[string]string) ([]Container, error) {
	if err := f.record("List", fmt.Sprint(labels)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Container
	for _, c := range f.Containers {
		if matches(c.Labels, labels) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *Fake) CreateVolume(_ context.Context, name string, labels map[string]string) error {
	if err := f.record("CreateVolume", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Volumes == nil {
		f.Volumes = map[string]map[string]string{}
	}
	f.Volumes[name] = labels
	return nil
}

func (f *Fake) RemoveVolume(_ context.Context, name string) error {
	if err := f.record("RemoveVolume", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Volumes, name)
	return nil
}

func (f *Fake) ListVolumes(_ context.Context, labels map[string]string) ([]string, error) {
	if err := f.record("ListVolumes", fmt.Sprint(labels)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n, l := range f.Volumes {
		if matches(l, labels) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

var _ Runner = (*Fake)(nil)
var _ Runner = (*Exec)(nil)
