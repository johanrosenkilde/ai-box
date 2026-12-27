package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGHProvider(t *testing.T) {
	tok, ok, err := GH{Run: func(context.Context) (string, error) { return "ghp_x\n", nil }}.Token(context.Background(), TokenRequest{})
	if err != nil || !ok || tok.Value != "ghp_x" {
		t.Fatalf("tok=%+v ok=%v err=%v", tok, ok, err)
	}
	for name, run := range map[string]func(context.Context) (string, error){
		"not logged in": func(context.Context) (string, error) { return "", errors.New("exit status 1") },
		"empty":         func(context.Context) (string, error) { return "\n", nil },
	} {
		if _, ok, err := (GH{Run: run}).Token(context.Background(), TokenRequest{}); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", name, ok, err)
		}
	}
}

func TestWriteFilesReplacesTheTokenAtomically(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFiles(dir, Token{Value: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFiles(dir, Token{Value: "two"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "token"))
	if string(data) != "two" {
		t.Errorf("token = %q", data)
	}
	info, _ := os.Stat(filepath.Join(dir, "token"))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
}

func TestRepoFromRemote(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/owner/repo.git": "owner/repo",
		"git@github.com:owner/repo.git":     "owner/repo",
		"https://github.com/owner/repo":     "owner/repo",
		"https://gitlab.com/owner/repo.git": "",
	} {
		got, ok := RepoFromRemote(url)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", url, got, ok)
		}
	}
}
