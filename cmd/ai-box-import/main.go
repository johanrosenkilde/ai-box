// Command ai-box-import migrates claude-box sessions into ai-box boxes. It is
// a one-time tool that sits outside the ai-box core.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/importer"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/repo"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

type mapFlag map[string]string

func (m mapFlag) String() string { return "" }
func (m mapFlag) Set(v string) error {
	name, p, ok := strings.Cut(v, "=")
	if !ok || name == "" || !filepath.IsAbs(p) {
		return fmt.Errorf("want NAME=ABSOLUTE_HOST_PATH, got %q", v)
	}
	m[name] = filepath.Clean(p)
	return nil
}

func main() {
	home, err := testguard.UserHomeDir()
	if err != nil {
		fatal(err)
	}
	maps := mapFlag{}
	history := flag.String("history", filepath.Join(home, ".local/share/claude-box/history.json"), "claude-box history.json")
	projects := flag.String("projects", filepath.Join(home, ".claude/projects"), "Claude Code projects folder")
	dry := flag.Bool("dry-run", false, "print the plan and write nothing")
	rewrite := flag.Bool("rewrite-existing", false, "rewrite already imported boxes so that they resume under a new account")
	flag.Var(maps, "map", "NAME=HOSTPATH for transcripts in -work-NAME without a history entry (repeatable)")
	flag.Parse()

	p, err := paths.FromEnv()
	if err != nil {
		fatal(err)
	}
	adapter, err := harness.Get("claude")
	if err != nil {
		fatal(err)
	}
	opts := importer.Options{
		HistoryFile: *history, ProjectsDir: *projects, Maps: maps, DryRun: *dry,
		Store: box.NewStore(p.BoxesDir()), Adapter: adapter,
		Host: harness.HostInfo{Home: home, UID: os.Getuid(), GID: os.Getgid()},
		Git:  repo.ExecGit,
	}
	if *rewrite {
		items, err := importer.RewriteExisting(opts)
		if err != nil {
			fatal(err)
		}
		importer.PrintRewrite(os.Stdout, items, *dry)
		for _, it := range items {
			if it.Action == importer.RwFailed {
				os.Exit(1)
			}
		}
		return
	}
	res, err := importer.Run(context.Background(), opts)
	if err != nil {
		fatal(err)
	}
	importer.Print(os.Stdout, res, *dry)
	if res.Count(importer.ActFailed) > 0 {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ai-box-import:", err)
	os.Exit(1)
}
