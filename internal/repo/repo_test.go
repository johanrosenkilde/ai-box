package repo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

func TestNormalize(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"git@github.com:owner/name.git", "github.com/owner/name"},
		{"git@github.com:owner/name", "github.com/owner/name"},
		{"github.com:owner/name.git", "github.com/owner/name"},
		{"ssh://git@github.com/owner/name.git", "github.com/owner/name"},
		{"ssh://git@github.com:2222/owner/name/", "github.com/owner/name"},
		{"https://github.com/owner/name", "github.com/owner/name"},
		{"https://github.com/owner/name.git/", "github.com/owner/name"},
		{"https://user:token@github.com/owner/name.git", "github.com/owner/name"},
		{"https://GitHub.com:443/owner/name.git", "github.com/owner/name"},
		{"git://example.org/owner/name.git", "example.org/owner/name"},
		{"git@gitlab.com:group/sub/name.git", "gitlab.com/group/sub/name"},
		{"https://gitlab.com/group/sub/name", "gitlab.com/group/sub/name"},
		{"git@bitbucket.org:team/name.git", "bitbucket.org/team/name"},
		{"ssh://git@[::1]:22/owner/name.git", "[::1]/owner/name"},
		{"file:///srv/git/name.git", "srv/git/name"},
		{"/srv/git/name.git", "srv/git/name"},
		{"../name.git", "../name"},
		{"  https://github.com/owner/name \n", "github.com/owner/name"},
		{"", ""},
	} {
		if got := Normalize(tc.url); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestOneRemoteInDifferentForms(t *testing.T) {
	forms := []string{
		"git@github.com:o/n.git", "ssh://git@github.com/o/n", "https://github.com/o/n.git/", "https://u@github.com/o/n",
	}
	for _, f := range forms[1:] {
		if Normalize(f) != Normalize(forms[0]) {
			t.Errorf("%q differs from %q", f, forms[0])
		}
	}
}

func TestShortAndMatches(t *testing.T) {
	for _, tc := range []struct {
		r     box.Repo
		short string
	}{
		{box.Repo{ID: "github.com/owner/name", Source: box.RepoRemote}, "owner/name"},
		{box.Repo{ID: "gitlab.com/group/sub/name", Source: box.RepoRemote}, "sub/name"},
		{box.Repo{ID: "myproj", Source: box.RepoRoot}, "myproj"},
		{box.Repo{ID: "a/b", Source: box.RepoFolder}, "a/b"},
	} {
		if got := tc.r.Short(); got != tc.short {
			t.Errorf("Short(%v) = %q, want %q", tc.r, got, tc.short)
		}
		if !tc.r.Matches(tc.r.ID) || !tc.r.Matches(tc.short) || tc.r.Matches("") || tc.r.Matches("nope") {
			t.Errorf("Matches wrong for %v", tc.r)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func newRepo(t *testing.T, name string, remotes ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	for i := 0; i+1 < len(remotes); i += 2 {
		git(t, dir, "remote", "add", remotes[i], remotes[i+1])
	}
	return dir
}

func detect(dir string) box.Repo {
	return Detect(context.Background(), ExecGit, dir)
}

func TestDetect(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	sub := func(dir string) string {
		d := filepath.Join(dir, "a", "b")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	remote := func(id string) box.Repo { return box.Repo{ID: id, Source: box.RepoRemote} }

	t.Run("origin", func(t *testing.T) {
		d := newRepo(t, "clone", "origin", "git@github.com:o/n.git")
		if got := detect(d); got != remote("github.com/o/n") {
			t.Errorf("got %v", got)
		}
	})
	t.Run("origin among several", func(t *testing.T) {
		d := newRepo(t, "clone", "alpha", "https://example.org/x/alpha", "origin", "https://github.com/o/n", "zed", "https://example.org/x/zed")
		if got := detect(d); got != remote("github.com/o/n") {
			t.Errorf("got %v", got)
		}
	})
	t.Run("first remote without origin", func(t *testing.T) {
		d := newRepo(t, "clone", "upstream", "https://example.org/x/up", "mine", "https://example.org/x/mine")
		// git lists remotes alphabetically, so the first is "mine".
		if got := detect(d); got != remote("example.org/x/mine") {
			t.Errorf("got %v", got)
		}
	})
	t.Run("subfolder with a remote", func(t *testing.T) {
		d := newRepo(t, "clone", "origin", "https://github.com/o/n")
		if got := detect(sub(d)); got != remote("github.com/o/n") {
			t.Errorf("got %v", got)
		}
	})
	t.Run("no remotes uses the top-level folder", func(t *testing.T) {
		d := newRepo(t, "toplevel")
		want := box.Repo{ID: "toplevel", Source: box.RepoRoot}
		if got := detect(d); got != want {
			t.Errorf("got %v", got)
		}
		if got := detect(sub(d)); got != want {
			t.Errorf("subfolder: got %v", got)
		}
	})
	t.Run("outside git uses the folder name", func(t *testing.T) {
		d := filepath.Join(t.TempDir(), "plain")
		os.MkdirAll(d, 0o755)
		want := box.Repo{ID: "plain", Source: box.RepoFolder}
		if got := detect(d); got != want {
			t.Errorf("got %v", got)
		}
	})
}
