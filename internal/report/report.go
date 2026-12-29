// Package report words the line that ai-box prints when a box ends.
package report

import (
	"fmt"
	"syscall"

	"github.com/johanrosenkilde/ai-box/internal/docker"
)

// Exit describes how a container ended.
type Exit struct {
	// Code is the exit code of the container, or of docker run when the
	// container could not be inspected.
	Code int
	// State is the inspected container state. It is nil when the container
	// does not exist, which means that docker could not run it.
	State *docker.ContainerState
}

// Line returns the one-line cause of the exit.
func Line(e Exit) string {
	switch {
	case e.State == nil && e.Code == 125:
		return "docker failed to run the container (code 125)"
	case e.State != nil && e.State.OOMKilled:
		return "container was OOM-killed (exit 137)"
	case e.Code == 0:
		return "harness exited normally (code 0)"
	case e.Code == 125 && e.State != nil && e.State.Error != "":
		return "docker failed to run the container (code 125)"
	case e.Code > 128 && e.Code < 128+65:
		return fmt.Sprintf("container got %s from outside the box (exit %d)", signalName(e.Code-128), e.Code)
	}
	return fmt.Sprintf("harness exited with code %d", e.Code)
}

func signalName(n int) string {
	switch syscall.Signal(n) {
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	}
	return fmt.Sprintf("signal %d", n)
}
