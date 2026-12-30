package cred

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// SecurityTool is the macOS tool that reads and writes the Keychain.
const SecurityTool = "/usr/bin/security"

// Keychain keeps credentials as generic passwords in the macOS Keychain, in
// items that ai-box owns. The item's service is Ref.Service and its account is
// Ref.Login.
//
// Reads use `security find-generic-password -w`, which prints the password to
// a pipe. Writes feed the command `add-generic-password ... -w <value>` to
// `security -i` on standard input, because `-w` with a value on the command
// line would show the value in the process list, and `-w` without a value
// reads from the terminal. The value only appears in the pipe.
type Keychain struct {
	// Tool replaces SecurityTool.
	Tool string
	// File is a Keychain file to use instead of the default search list.
	File string
}

func (k Keychain) tool() string {
	if k.Tool != "" {
		return k.Tool
	}
	return SecurityTool
}

func (k Keychain) run(stdin string, args ...string) (stdout, stderr string, code int, err error) {
	if k.File == "" && testguard.Active() {
		return "", "", 0, errors.New("refusing the default Keychain: the test guard is active")
	}
	cmd := exec.CommandContext(context.Background(), k.tool(), args...)
	cmd.Stdin = strings.NewReader(stdin)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return so.String(), se.String(), ee.ExitCode(), nil
	}
	return so.String(), se.String(), 0, err
}

const exitNotFound = 44

func (k Keychain) failure(what, stderr string, code int) error {
	msg := strings.TrimSpace(stderr)
	if strings.Contains(msg, "User interaction is not allowed") {
		return fmt.Errorf("%s: %w", what, ErrLocked)
	}
	return fmt.Errorf("%s: security exited with %d: %s", what, code, msg)
}

func (k Keychain) Get(r Ref) (Secret, bool, error) {
	r = r.WithDefaults()
	args := []string{"find-generic-password", "-s", r.Service(), "-a", r.Login, "-w"}
	if k.File != "" {
		args = append(args, k.File)
	}
	out, errOut, code, err := k.run("", args...)
	if err != nil {
		return Secret{}, false, err
	}
	switch code {
	case 0:
	case exitNotFound:
		return Secret{}, false, nil
	default:
		return Secret{}, false, k.failure("reading the Keychain", errOut, code)
	}
	s, err := decode(out)
	if err != nil {
		return Secret{}, false, fmt.Errorf("the Keychain item %q: %w", r.Service(), err)
	}
	return s, true, nil
}

func (k Keychain) Put(r Ref, s Secret) error {
	r = r.WithDefaults()
	if !safeValue(s.Value) {
		return errors.New("the credential has characters that can't be stored")
	}
	for _, v := range []string{r.Service(), r.Login} {
		if strings.ContainsAny(v, "\"\\\n") {
			return errors.New("the credential name has characters that can't be stored")
		}
	}
	line := fmt.Sprintf("add-generic-password -U -s %q -a %q -w %q", r.Service(), r.Login, encode(s))
	if k.File != "" {
		line += fmt.Sprintf(" %q", k.File)
	}
	_, errOut, code, err := k.run(line+"\n", "-i")
	if err != nil {
		return err
	}
	if code != 0 {
		return k.failure("writing the Keychain", errOut, code)
	}
	return nil
}

func (k Keychain) Delete(r Ref) error {
	r = r.WithDefaults()
	args := []string{"delete-generic-password", "-s", r.Service(), "-a", r.Login}
	if k.File != "" {
		args = append(args, k.File)
	}
	_, errOut, code, err := k.run("", args...)
	if err != nil {
		return err
	}
	switch code {
	case 0, exitNotFound:
		return nil
	}
	return k.failure("deleting from the Keychain", errOut, code)
}
