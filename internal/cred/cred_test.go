package cred

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ref = Ref{Harness: "claude", Kind: "subscription", Login: "default"}

func TestFileStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "creds")
	var s Store = FileStore{Dir: dir}
	if _, ok, err := s.Get(ref); ok || err != nil {
		t.Fatalf("empty store gave ok=%v err=%v", ok, err)
	}
	created := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if err := s.Put(ref, Secret{Value: "tok-ABC_123.x", Created: created}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ref)
	if err != nil || !ok || got.Value != "tok-ABC_123.x" || !got.Created.Equal(created) {
		t.Fatalf("got %+v ok=%v err=%v", got, ok, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		info, _ := e.Info()
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", e.Name(), info.Mode().Perm())
		}
	}
	if err := s.Put(ref, Secret{Value: "second", Created: created}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ref); got.Value != "second" {
		t.Errorf("Put did not replace: %q", got.Value)
	}
	if err := s.Delete(ref); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ref); err != nil {
		t.Errorf("deleting twice: %v", err)
	}
	if _, ok, _ := s.Get(ref); ok {
		t.Error("still stored after Delete")
	}
}

func TestFileStoreSeparatesLogins(t *testing.T) {
	s := FileStore{Dir: t.TempDir()}
	other := ref
	other.Login = "second"
	s.Put(ref, Secret{Value: "one", Created: time.Now()})
	s.Put(other, Secret{Value: "two", Created: time.Now()})
	if a, _, _ := s.Get(ref); a.Value != "one" {
		t.Errorf("default login got %q", a.Value)
	}
	if b, _, _ := s.Get(other); b.Value != "two" {
		t.Errorf("second login got %q", b.Value)
	}
}

func TestPutRefusesUnquotableValues(t *testing.T) {
	for _, v := range []string{"", "a b", "a\"b", "a\nb", "a\\b"} {
		if err := (FileStore{Dir: t.TempDir()}).Put(ref, Secret{Value: v}); err == nil {
			t.Errorf("%q was accepted", v)
		}
		if err := (Keychain{Tool: "/nonexistent"}).Put(ref, Secret{Value: v}); err == nil || strings.Contains(err.Error(), v) && v != "" {
			t.Errorf("keychain %q: %v", v, err)
		}
	}
}

func TestMask(t *testing.T) {
	if got := Mask("tok-abcdefghijklmnopqr-wxyz"); got != "tok-abc…wxyz" {
		t.Errorf("Mask = %q", got)
	}
	if got := Mask("abc"); got != "…bc" {
		t.Errorf("short Mask = %q", got)
	}
}

// TestKeychainRoundTrip runs against a throwaway Keychain file that the
// caller made, named by AI_BOX_TEST_KEYCHAIN. It never uses the default
// Keychain.
func TestKeychainRoundTrip(t *testing.T) {
	file := os.Getenv("AI_BOX_TEST_KEYCHAIN")
	if file == "" {
		t.Skip("AI_BOX_TEST_KEYCHAIN is not set")
	}
	k := Keychain{File: file}
	r := Ref{Harness: "test", Kind: "subscription", Login: "default"}
	t.Cleanup(func() { k.Delete(r) })
	created := time.Unix(1_800_000_000, 0).UTC()
	if err := k.Put(r, Secret{Value: "tok-ABC_123.x", Created: created}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := k.Get(r)
	if err != nil || !ok || got.Value != "tok-ABC_123.x" || !got.Created.Equal(created) {
		t.Fatalf("got %+v ok=%v err=%v", got, ok, err)
	}
	if err := k.Delete(r); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := k.Get(r); ok {
		t.Error("still stored")
	}
}
