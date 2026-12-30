package cred

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FileStore keeps each credential in a file of mode 0600 below Dir. It is for
// tests and for hosts without a Keychain.
type FileStore struct{ Dir string }

func (f FileStore) path(r Ref) string {
	clean := func(s string) string {
		return strings.Map(func(c rune) rune {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
				return c
			}
			return '_'
		}, s)
	}
	return filepath.Join(f.Dir, clean(r.Harness)+"-"+clean(r.Kind)+"-"+clean(r.Login))
}

func (f FileStore) Get(r Ref) (Secret, bool, error) {
	data, err := os.ReadFile(f.path(r))
	if errors.Is(err, fs.ErrNotExist) {
		return Secret{}, false, nil
	}
	if err != nil {
		return Secret{}, false, err
	}
	s, err := decode(string(data))
	if err != nil {
		return Secret{}, false, err
	}
	return s, true, nil
}

func (f FileStore) Put(r Ref, s Secret) error {
	if !safeValue(s.Value) {
		return errors.New("the credential has characters that can't be stored")
	}
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	tmp := f.path(r) + ".tmp"
	if err := os.WriteFile(tmp, []byte(encode(s)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path(r))
}

func (f FileStore) Delete(r Ref) error {
	err := os.Remove(f.path(r))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
