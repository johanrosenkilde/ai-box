package lineedit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// ErrAborted is returned when the user presses Ctrl-C or Ctrl-D on an empty line.
var ErrAborted = errors.New("aborted")

// Read puts the terminal in raw mode and reads one line from f. Tab completes
// paths relative to the folders in home.
func Read(f *os.File, out io.Writer, prompt, initial, home string) (string, error) {
	old, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return "", err
	}
	defer term.Restore(int(f.Fd()), old)
	return ReadFrom(f, out, prompt, initial, home)
}

// ReadFrom runs the editor on a byte stream. Supported keys: Tab, Backspace,
// Ctrl-A, Ctrl-E, Ctrl-U, Ctrl-W, Enter and Ctrl-C. Newlines are written as
// carriage return and line feed, since the terminal is in raw mode.
func ReadFrom(in io.Reader, out io.Writer, prompt, initial, home string) (string, error) {
	r := bufio.NewReader(in)
	line := []rune(initial)
	pos := len(line)
	redraw := func() {
		fmt.Fprintf(out, "\r\x1b[K%s%s", prompt, string(line))
		if back := len(line) - pos; back > 0 {
			fmt.Fprintf(out, "\x1b[%dD", back)
		}
	}
	redraw()
	for {
		c, _, err := r.ReadRune()
		if err != nil {
			return "", err
		}
		switch c {
		case '\r', '\n':
			fmt.Fprint(out, "\r\n")
			return string(line), nil
		case 3:
			fmt.Fprint(out, "\r\n")
			return "", ErrAborted
		case 4:
			if len(line) == 0 {
				fmt.Fprint(out, "\r\n")
				return "", ErrAborted
			}
		case 1:
			pos = 0
		case 5:
			pos = len(line)
		case 21:
			line, pos = line[pos:], 0
		case 23:
			start := pos
			for start > 0 && line[start-1] == ' ' {
				start--
			}
			for start > 0 && line[start-1] != ' ' && line[start-1] != '/' {
				start--
			}
			line = append(line[:start:start], line[pos:]...)
			pos = start
		case 127, 8:
			if pos > 0 {
				line = append(line[:pos-1:pos-1], line[pos:]...)
				pos--
			}
		case '\t':
			done, cands := Complete(string(line[:pos]), home)
			if len(cands) > 1 {
				fmt.Fprintf(out, "\r\n%s\r\n", strings.Join(cands, "  "))
			}
			line = append([]rune(done), line[pos:]...)
			pos = len([]rune(done))
		case 27:
			// Arrow keys and other escape sequences: left and right move the cursor.
			b1, _, _ := r.ReadRune()
			if b1 != '[' {
				break
			}
			b2, _, _ := r.ReadRune()
			switch b2 {
			case 'C':
				if pos < len(line) {
					pos++
				}
			case 'D':
				if pos > 0 {
					pos--
				}
			}
		default:
			if c >= 32 {
				line = append(line[:pos], append([]rune{c}, line[pos:]...)...)
				pos++
			}
		}
		redraw()
	}
}
