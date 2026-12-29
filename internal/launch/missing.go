package launch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/secret"
	"github.com/johanrosenkilde/ai-box/internal/ui/lineedit"
)

// Choice is the answer to the missing-mount question.
type Choice int

const (
	ChoiceDrop    Choice = 1 // continue without the mount
	ChoiceReplace Choice = 2 // use another folder
	ChoiceAbort   Choice = 3
)

// ErrAbortedByUser is returned when the user answers "abort".
var ErrAbortedByUser = errors.New("aborted")

// MountPrompter asks the user what to do about a missing mount.
type MountPrompter interface {
	// Choose shows the question and returns the chosen option. When canDrop
	// is false, ChoiceDrop isn't offered.
	Choose(host, boxPath string, canDrop bool) (Choice, error)
	// Folder asks for a replacement path.
	Folder() (string, error)
}

// ResolveMissingMounts checks the host paths of b. For each missing path it
// asks p what to do and updates b. It reports whether b changed. With a nil
// prompter, a missing path is an error.
func ResolveMissingMounts(b *box.Box, p MountPrompter, home, cwd string) (changed bool, err error) {
	// A blank box's primary folder is inside its own data folder.
	if !b.Blank {
		for exists(b.Primary.Host) != nil {
			if p == nil {
				return changed, missingError(b.Primary)
			}
			c, err := p.Choose(b.Primary.Host, b.Primary.Box, false)
			if err != nil {
				return changed, err
			}
			switch c {
			case ChoiceReplace:
				host, err := askFolder(p, home, cwd)
				if err != nil {
					return changed, err
				}
				b.Primary.Host = host
				changed = true
			case ChoiceAbort:
				return changed, ErrAbortedByUser
			}
		}
	}
	var kept []box.Mount
mounts:
	for _, m := range b.Mounts {
		for exists(m.Host) != nil {
			if p == nil {
				return changed, missingError(m)
			}
			c, err := p.Choose(m.Host, m.Box, true)
			if err != nil {
				return changed, err
			}
			if c == ChoiceAbort {
				return changed, ErrAbortedByUser
			}
			if c == ChoiceDrop {
				changed = true
				continue mounts
			}
			host, err := askFolder(p, home, cwd)
			if err != nil {
				return changed, err
			}
			m.Host = host
			changed = true
		}
		kept = append(kept, m)
	}
	b.Mounts = kept
	return changed, nil
}

// askFolder asks for a folder until the answer exists.
func askFolder(p MountPrompter, home, cwd string) (string, error) {
	for {
		in, err := p.Folder()
		if err != nil {
			return "", err
		}
		in = strings.TrimSpace(in)
		if in == "" {
			continue
		}
		in = secret.ExpandHome(in)
		if !filepath.IsAbs(in) {
			in = filepath.Join(cwd, in)
		}
		in = filepath.Clean(in)
		if err := exists(in); err != nil {
			continue
		}
		return in, nil
	}
}

func exists(p string) error {
	_, err := os.Stat(p)
	return err
}

func missingError(m box.Mount) error {
	return fmt.Errorf("%s (mounted at %s) no longer exists; resume in a terminal to choose what to do", m.Host, m.Box)
}

// TerminalPrompter asks on a terminal. The choice is read in the terminal's
// normal mode and the folder with the line editor.
type TerminalPrompter struct {
	In   *os.File
	Out  io.Writer
	Home string
}

func (t *TerminalPrompter) Choose(host, boxPath string, canDrop bool) (Choice, error) {
	for {
		fmt.Fprintf(t.Out, "ai-box: %s (mounted at %s) no longer exists.\n", host, boxPath)
		if canDrop {
			fmt.Fprintln(t.Out, "  1) continue without it")
		}
		fmt.Fprintln(t.Out, "  2) use another folder")
		fmt.Fprintln(t.Out, "  3) abort")
		fmt.Fprint(t.Out, "> ")
		line, err := readLine(t.In)
		if err != nil {
			return 0, err
		}
		switch strings.TrimSpace(line) {
		case "1":
			if canDrop {
				return ChoiceDrop, nil
			}
		case "2":
			return ChoiceReplace, nil
		case "3":
			return ChoiceAbort, nil
		}
	}
}

func (t *TerminalPrompter) Folder() (string, error) {
	s, err := lineedit.Read(t.In, t.Out, "folder: ", "", t.Home)
	if errors.Is(err, lineedit.ErrAborted) {
		return "", ErrAbortedByUser
	}
	return s, err
}

// readLine reads up to a newline one byte at a time, so no input is buffered
// past the line.
func readLine(r io.Reader) (string, error) {
	var sb strings.Builder
	br := byteReader{r}
	for {
		c, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		if c == '\n' {
			return sb.String(), nil
		}
		sb.WriteByte(c)
	}
}

type byteReader struct{ io.Reader }

func (b byteReader) ReadByte() (byte, error) {
	var buf [1]byte
	_, err := io.ReadFull(b, buf[:])
	return buf[0], err
}
