package secret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CommandTimeout bounds a command source.
const CommandTimeout = 2 * time.Minute

func init() {
	Register(envKind{})
	Register(fileKind{})
	Register(commandKind{})
}

func stringField(table map[string]any, key string) (string, error) {
	s, ok := table[key].(string)
	if !ok || s == "" {
		return "", fmt.Errorf("%q must be a non-empty string", key)
	}
	return s, nil
}

// ExpandHome replaces a leading "~" with the user's home folder.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// Env reads a host environment variable.
type Env struct {
	Name   string
	Lookup func(string) (string, bool) // defaults to os.LookupEnv
}

type envKind struct{}

func (envKind) Name() string { return "env" }
func (envKind) Parse(t map[string]any) (Source, error) {
	name, err := stringField(t, "env")
	if err != nil {
		return nil, err
	}
	return &Env{Name: name}, nil
}

func (e *Env) Resolve(context.Context) ([]byte, bool, error) {
	lookup := e.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	v, ok := lookup(e.Name)
	if !ok || v == "" {
		return nil, false, nil
	}
	return []byte(v), true, nil
}

func (e *Env) Describe() string { return "host variable " + e.Name }

// File reads a host file.
type File struct{ FilePath string }

type fileKind struct{}

func (fileKind) Name() string { return "file" }
func (fileKind) Parse(t map[string]any) (Source, error) {
	p, err := stringField(t, "file")
	if err != nil {
		return nil, err
	}
	return &File{FilePath: ExpandHome(p)}, nil
}

func (f *File) Path() string { return f.FilePath }

func (f *File) Resolve(context.Context) ([]byte, bool, error) {
	data, err := os.ReadFile(f.FilePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", f.FilePath, errors.Unwrap(err))
	}
	return bytes.TrimRight(data, "\n"), true, nil
}

func (f *File) Describe() string { return "file " + f.FilePath }

// Command runs a host shell command and uses its standard output.
type Command struct {
	Line    string
	Timeout time.Duration // defaults to CommandTimeout
}

type commandKind struct{}

func (commandKind) Name() string { return "command" }
func (commandKind) Parse(t map[string]any) (Source, error) {
	line, err := stringField(t, "command")
	if err != nil {
		return nil, err
	}
	return &Command{Line: line}, nil
}

func (c *Command) Resolve(ctx context.Context) ([]byte, bool, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = CommandTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.Line)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	// Standard error is dropped, because it may contain the secret.
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, false, fmt.Errorf("%s timed out after %s", c.Describe(), timeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, false, fmt.Errorf("%s failed with exit code %d", c.Describe(), ee.ExitCode())
		}
		return nil, false, fmt.Errorf("%s could not run", c.Describe())
	}
	v := bytes.TrimRight(out.Bytes(), "\n")
	if len(v) == 0 {
		return nil, false, nil
	}
	return v, true, nil
}

// Describe names the command by its first word only, so that arguments that
// embed a secret never reach a message.
func (c *Command) Describe() string {
	fields := strings.Fields(c.Line)
	if len(fields) == 0 {
		return "command"
	}
	return "command " + fields[0]
}
