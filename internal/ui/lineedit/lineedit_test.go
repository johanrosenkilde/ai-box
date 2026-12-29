package lineedit

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func tree(t *testing.T) (root string) {
	root = t.TempDir()
	for _, d := range []string{"code/alpha", "code/alpine", "code/beta", "home/docs", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "code/beta.txt"), nil, 0o644)
	return root
}

func TestComplete(t *testing.T) {
	root := tree(t)
	home := filepath.Join(root, "home")
	cases := []struct {
		in, want string
		cands    []string
	}{
		{root + "/code/be", root + "/code/beta", []string{"beta.txt", "beta/"}},
		{root + "/code/bet", root + "/code/beta", []string{"beta.txt", "beta/"}},
		{root + "/code/alph", root + "/code/alpha/", []string{"alpha/"}},
		{root + "/code/al", root + "/code/alp", []string{"alpha/", "alpine/"}},
		{root + "/code/", root + "/code/", []string{"alpha/", "alpine/", "beta.txt", "beta/"}},
		{root + "/code/zzz", root + "/code/zzz", nil},
		{"~/do", "~/docs/", []string{"docs/"}},
		{"~", "~/", []string{"~/"}},
		{root + "/.hid", root + "/.hidden/", []string{".hidden/"}},
	}
	for _, c := range cases {
		got, cands := Complete(c.in, home)
		if got != c.want || !reflect.DeepEqual(cands, c.cands) {
			t.Errorf("Complete(%q) = %q, %v; want %q, %v", strings.TrimPrefix(c.in, root), got, cands, c.want, c.cands)
		}
	}
}

func TestHiddenFoldersAreSkippedWithoutDotPrefix(t *testing.T) {
	root := tree(t)
	_, cands := Complete(root+"/", "")
	for _, c := range cands {
		if strings.HasPrefix(c, ".") {
			t.Errorf("hidden candidate %q", c)
		}
	}
}

func TestReadFrom(t *testing.T) {
	root := tree(t)
	cases := []struct {
		name, keys, want string
		err              error
	}{
		{"typing", "abc\r", "abc", nil},
		{"backspace", "abx\x7fc\r", "abc", nil},
		{"tab", root + "/code/alph\t\r", root + "/code/alpha/", nil},
		{"cursor", "ac\x1b[Db\r", "abc", nil},
		{"kill line", "abc\x15xy\r", "xy", nil},
		{"abort", "abc\x03", "", ErrAborted},
	}
	for _, c := range cases {
		got, err := ReadFrom(strings.NewReader(c.keys), &bytes.Buffer{}, "> ", "", "")
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: got %q, %v", c.name, got, err)
		}
	}
}
