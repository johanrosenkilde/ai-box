// Package cred stores the credentials that ai-box obtained itself, such as the
// subscription token of `ai-box login`. Credentials that the user keeps
// elsewhere are read through internal/secret instead.
package cred

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Ref identifies one stored credential.
type Ref struct {
	Harness string // "claude"
	Kind    string // "subscription"
	Login   string // "default", or a name for a second account
}

// DefaultLogin is the name of the only login there is for now.
const DefaultLogin = "default"

// WithDefaults returns r with an empty login replaced by DefaultLogin.
func (r Ref) WithDefaults() Ref {
	if r.Login == "" {
		r.Login = DefaultLogin
	}
	return r
}

// Service is the name under which the credential is kept, for example
// "ai-box: claude subscription".
func (r Ref) Service() string { return "ai-box: " + r.Harness + " " + r.Kind }

// Secret is a stored credential.
type Secret struct {
	// Value is what the proxy injects. It never appears in messages.
	Value string
	// Created is when the credential was obtained.
	Created time.Time
}

// Store keeps credentials. Get reports ok=false for a missing credential.
type Store interface {
	Get(r Ref) (s Secret, ok bool, err error)
	Put(r Ref, s Secret) error
	// Delete removes the credential. A missing one is not an error.
	Delete(r Ref) error
}

// ErrLocked means that the store can't be read right now, for example because
// the Keychain is locked.
var ErrLocked = errors.New("the Keychain is locked or needs the user's interaction")

// encode is the stored form of a secret: "v1:<created unix seconds>:<value>".
func encode(s Secret) string {
	return fmt.Sprintf("v1:%d:%s", s.Created.Unix(), s.Value)
}

func decode(data string) (Secret, error) {
	data = strings.TrimRight(data, "\r\n")
	rest, ok := strings.CutPrefix(data, "v1:")
	if !ok {
		return Secret{}, errors.New("unknown format of the stored credential")
	}
	ts, value, ok := strings.Cut(rest, ":")
	if !ok || value == "" {
		return Secret{}, errors.New("malformed stored credential")
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return Secret{}, errors.New("malformed stored credential")
	}
	return Secret{Value: value, Created: time.Unix(n, 0).UTC()}, nil
}

// Mask shows the start and the end of a value, so that a person can recognise
// it without learning it.
func Mask(v string) string {
	if len(v) < 16 {
		return "…" + v[len(v)-min(len(v), 2):]
	}
	return v[:7] + "…" + v[len(v)-4:]
}

// safeValue reports whether v has only characters that need no quoting in the
// command language of `security -i` and the stored form.
func safeValue(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_.~+/=", r):
		default:
			return false
		}
	}
	return true
}
