// Package login implements `ai-box login`, `ai-box login --status` and
// `ai-box logout`: it obtains a credential through the harness's own login in
// a throwaway container and keeps it in the credential store.
package login

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/cred"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
)

// SecretPrompter asks for a value without showing it.
type SecretPrompter interface {
	ReadSecret(prompt string) (string, error)
}

// TerminalPrompter reads a secret from a terminal without echo.
type TerminalPrompter struct {
	In  *os.File
	Out io.Writer
}

func (t TerminalPrompter) ReadSecret(prompt string) (string, error) {
	fmt.Fprintf(t.Out, "%s: ", prompt)
	b, err := term.ReadPassword(int(t.In.Fd()))
	fmt.Fprintln(t.Out)
	return string(b), err
}

// Login holds what the login commands need. Everything outside the process is
// a field, so tests can replace it.
type Login struct {
	Docker   docker.Runner
	Images   *image.Builder
	Config   *config.Config
	Store    cred.Store
	Prompter SecretPrompter

	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// TTY is true when standard input and output are a terminal.
	TTY      bool
	UID, GID int
	Now      func() time.Time
}

func (l *Login) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// kind finds the stored kind of the adapter to log in to. An empty id picks
// the only kind that has a login.
func kind(a harness.Adapter, id string) (harness.CredentialKind, error) {
	var loginable []harness.CredentialKind
	for _, k := range a.CredentialKinds() {
		if k.Stored && k.Login != nil {
			loginable = append(loginable, k)
		}
	}
	for _, k := range loginable {
		if id == "" || k.ID == id {
			return k, nil
		}
	}
	if len(loginable) == 0 {
		return harness.CredentialKind{}, fmt.Errorf("the %s harness has no login; it uses a key from the environment or the profile", a.Name())
	}
	return harness.CredentialKind{}, fmt.Errorf("the %s harness has no login for %q", a.Name(), id)
}

// Login runs the harness's login in a throwaway container, asks for the
// resulting value in a hidden prompt, and stores it.
func (l *Login) Login(ctx context.Context, a harness.Adapter, kindID, name string) error {
	k, err := kind(a, kindID)
	if err != nil {
		return err
	}
	if !l.TTY {
		return fmt.Errorf("login needs a terminal on standard input and output")
	}
	ref := cred.Ref{Harness: a.Name(), Kind: k.ID, Login: name}.WithDefaults()
	res, err := l.Images.Ensure(ctx, image.Request{Adapter: a, Profile: &config.Resolved{Name: "login", Harness: a.Name()}, BaseDockerfile: l.Config.BaseDockerfile})
	if err != nil {
		return err
	}
	fmt.Fprintf(l.Stderr, "ai-box: %s\n\n", k.Login.Instructions)
	rnd := make([]byte, 4)
	rand.Read(rnd)
	spec := docker.RunSpec{
		Name: "ai-box-login-" + hex.EncodeToString(rnd),
		Args: append([]string{
			"run", "--rm", "-it", "--name", "ai-box-login-" + hex.EncodeToString(rnd),
			"-e", "AI_BOX_UID", "-e", "AI_BOX_GID", res.Tag,
		}, k.Login.Command...),
		Env: []string{fmt.Sprintf("AI_BOX_UID=%d", l.UID), fmt.Sprintf("AI_BOX_GID=%d", l.GID)},
	}
	code, err := l.Docker.Run(ctx, spec, docker.IO{In: l.Stdin, Out: l.Stdout, Err: l.Stderr})
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s exited with code %d", strings.Join(k.Login.Command, " "), code)
	}
	fmt.Fprintln(l.Stderr)
	value, err := l.Prompter.ReadSecret(k.Login.Prompt)
	if err != nil {
		return fmt.Errorf("reading the token: %w", err)
	}
	value = strings.TrimSpace(value)
	if err := k.Login.Check(value); err != nil {
		return err
	}
	_, replacing, err := l.Store.Get(ref)
	if err != nil {
		return err
	}
	if err := l.Store.Put(ref, cred.Secret{Value: value, Created: l.now()}); err != nil {
		return fmt.Errorf("storing the %s: %w", k.Label, err)
	}
	verb := "stored"
	if replacing {
		verb = "replaced"
	}
	fmt.Fprintf(l.Stderr, "ai-box: %s the %s token %s (login %q). Boxes that are running pick it up on their next request.\n",
		verb, k.Label, cred.Mask(value), ref.Login)
	return nil
}

// Status prints whether a credential is stored, and returns false when not.
func (l *Login) Status(a harness.Adapter, kindID, name string) (bool, error) {
	k, err := kind(a, kindID)
	if err != nil {
		return false, err
	}
	ref := cred.Ref{Harness: a.Name(), Kind: k.ID, Login: name}.WithDefaults()
	s, ok, err := l.Store.Get(ref)
	if err != nil {
		return false, err
	}
	if !ok {
		fmt.Fprintf(l.Stdout, "%s: not logged in; run \"ai-box login %s\"\n", k.Label, a.Name())
		return false, nil
	}
	line := fmt.Sprintf("%s: logged in (login %q, token %s, created %s", k.Label, ref.Login, cred.Mask(s.Value), s.Created.Format("2006-01-02"))
	if k.Lifetime > 0 {
		end := s.Created.Add(k.Lifetime)
		left := end.Sub(l.now())
		switch {
		case left <= 0:
			line += fmt.Sprintf(", ended %s", end.Format("2006-01-02"))
		default:
			line += fmt.Sprintf(", ends about %s, in %d days", end.Format("2006-01-02"), int((left+24*time.Hour-1)/(24*time.Hour)))
		}
	}
	fmt.Fprintln(l.Stdout, line+")")
	return true, nil
}

// Logout removes the stored credential.
func (l *Login) Logout(a harness.Adapter, kindID, name string) error {
	k, err := kind(a, kindID)
	if err != nil {
		return err
	}
	ref := cred.Ref{Harness: a.Name(), Kind: k.ID, Login: name}.WithDefaults()
	_, ok, err := l.Store.Get(ref)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintf(l.Stdout, "%s: not logged in\n", k.Label)
		return nil
	}
	if err := l.Store.Delete(ref); err != nil {
		return err
	}
	fmt.Fprintf(l.Stdout, "ai-box: removed the %s token (login %q). The token itself stays valid until it ends; revoke it in your Claude account settings if it may have leaked.\n", k.Label, ref.Login)
	return nil
}
