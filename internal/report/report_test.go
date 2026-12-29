package report

import (
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/docker"
)

func TestLine(t *testing.T) {
	st := func(s docker.ContainerState) *docker.ContainerState { return &s }
	tests := []struct {
		name string
		in   Exit
		want string
	}{
		{"normal", Exit{Code: 0, State: st(docker.ContainerState{})}, "harness exited normally (code 0)"},
		{"error", Exit{Code: 3, State: st(docker.ContainerState{ExitCode: 3})}, "harness exited with code 3"},
		{"oom", Exit{Code: 137, State: st(docker.ContainerState{OOMKilled: true})}, "container was OOM-killed (exit 137)"},
		{"killed", Exit{Code: 137, State: st(docker.ContainerState{})}, "container got SIGKILL from outside the box (exit 137)"},
		{"term", Exit{Code: 143, State: st(docker.ContainerState{})}, "container got SIGTERM from outside the box (exit 143)"},
		{"docker failed", Exit{Code: 125}, "docker failed to run the container (code 125)"},
	}
	for _, tt := range tests {
		if got := Line(tt.in); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
