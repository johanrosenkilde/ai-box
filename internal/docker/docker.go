// Package docker is the boundary to the Docker CLI. Everything else in
// ai-box talks to the Runner interface, and tests use the fake.
package docker

import (
	"context"
	"io"
	"time"
)

// IO connects a container's standard streams to the caller's.
type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// BuildSpec describes an image build.
type BuildSpec struct {
	Tag        string
	ContextDir string
	Dockerfile string // path of the Dockerfile, absolute or relative to ContextDir
	Args       map[string]string
	Labels     map[string]string
	Out        io.Writer // build output, discarded when nil
}

// RunSpec is a ready `docker run` call.
type RunSpec struct {
	// Name is the container name, for messages and tests.
	Name string
	// Args is the argument list after the docker binary, starting with "run".
	Args []string
	// Env holds KEY=VALUE pairs added to the docker process environment, so
	// that values don't appear in the argument list.
	Env []string
}

// ContainerState is the result of inspecting a container.
type ContainerState struct {
	Status     string // "running", "exited", ...
	Running    bool
	ExitCode   int
	OOMKilled  bool
	Error      string
	FinishedAt time.Time
}

// Container is an entry of List.
type Container struct {
	ID     string
	Name   string
	State  string
	Labels map[string]string
}

// Runner is everything ai-box needs from Docker.
type Runner interface {
	ImageExists(ctx context.Context, tag string) (bool, error)
	Build(ctx context.Context, b BuildSpec) error
	RemoveImage(ctx context.Context, tag string) error
	// Run starts the container and waits for it. A container that ran and
	// exited with a code gives that code and a nil error.
	Run(ctx context.Context, s RunSpec, io IO) (exitCode int, err error)
	Inspect(ctx context.Context, container string) (ContainerState, error)
	// Stop asks a running container to stop, and kills it after a grace
	// period. A missing or stopped container is not an error.
	Stop(ctx context.Context, container string) error
	Remove(ctx context.Context, container string) error
	Exec(ctx context.Context, container string, cmd []string, io IO) (int, error)
	List(ctx context.Context, labels map[string]string) ([]Container, error)
	CreateVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
	ListVolumes(ctx context.Context, labels map[string]string) ([]string, error)
}
