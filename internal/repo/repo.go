// Package repo finds the repo of a box: the project that its primary folder
// belongs to, shared by all checkouts of that project.
package repo

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

// Git runs git in dir and returns its trimmed standard output.
type Git func(ctx context.Context, dir string, args ...string) (string, error)

// ExecGit runs the git command on the host.
func ExecGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Detect returns the repo of the folder dir: the normalised URL of the
// origin remote (or of the first remote), else the name of the git work
// tree's top-level folder, else the name of dir.
func Detect(ctx context.Context, git Git, dir string) box.Repo {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return box.Repo{ID: filepath.Base(filepath.Clean(dir)), Source: box.RepoFolder}
	}
	if id := remoteID(ctx, git, dir); id != "" {
		return box.Repo{ID: id, Source: box.RepoRemote}
	}
	return box.Repo{ID: filepath.Base(top), Source: box.RepoRoot}
}

func remoteID(ctx context.Context, git Git, dir string) string {
	out, err := git(ctx, dir, "remote")
	if err != nil {
		return ""
	}
	names := strings.Fields(out)
	if len(names) == 0 {
		return ""
	}
	pick := names[0]
	for _, n := range names {
		if n == "origin" {
			pick = n
		}
	}
	url, err := git(ctx, dir, "remote", "get-url", pick)
	if err != nil {
		return ""
	}
	return Normalize(url)
}

// Normalize turns a remote URL into host/path, so that the different URL
// forms of one remote compare equal. It returns "" for an empty URL.
func Normalize(url string) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ""
	}
	var host, path string
	if _, rest, ok := strings.Cut(url, "://"); ok {
		scheme := url[:len(url)-len(rest)-3]
		hostPart, p, _ := strings.Cut(rest, "/")
		if scheme == "file" {
			return cleanPath("/" + p)
		}
		host, path = hostPart, p
	} else if i := strings.Index(url, ":"); i > 0 && !strings.Contains(url[:i], "/") {
		// The scp-like form user@host:path.
		host, path = url[:i], url[i+1:]
	} else {
		return cleanPath(url)
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	host = strings.ToLower(host)
	path = cleanPath(path)
	path = strings.TrimPrefix(path, "~")
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return host
	}
	return host + "/" + path
}

func cleanPath(p string) string {
	p = strings.Trim(p, "/ ")
	p = strings.TrimSuffix(p, ".git")
	return strings.Trim(p, "/")
}
