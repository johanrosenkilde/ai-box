package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/repo"
	"github.com/johanrosenkilde/ai-box/internal/status"
	"github.com/johanrosenkilde/ai-box/internal/termutil"
	"github.com/johanrosenkilde/ai-box/internal/ui/picker"
)

// filterFlags are --repo and --folder, which limit ls, search and the picker.
type filterFlags struct{ repo, folder string }

func (f *filterFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.repo, "repo", "", "only boxes of this repo (full ID or short form); . is the current folder's repo")
	cmd.Flags().StringVar(&f.folder, "folder", "", "only boxes whose primary folder is PATH; . is the current folder")
}

var timeNow = time.Now

// boxFilter is a resolved filter. The zero value lets every box through.
type boxFilter struct {
	repo   string
	folder string
}

func (f boxFilter) active() bool { return f.repo != "" || f.folder != "" }

// resolve turns the flags into a filter, expanding . and relative paths.
func (f *filterFlags) resolve(ctx context.Context, cwd string) (boxFilter, error) {
	out := boxFilter{repo: f.repo}
	if f.repo == "." {
		out.repo = repo.Detect(ctx, repo.ExecGit, cwd).ID
	}
	if f.folder != "" {
		p := f.folder
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		out.folder = filepath.Clean(p)
	}
	return out, nil
}

// match reports whether the box passes the filter. A box without a repo or
// folder, such as a stealth entry, never passes an active filter.
func (f boxFilter) match(b *box.Box) bool {
	if f.repo != "" && (b.Repo == nil || !b.Repo.Matches(f.repo)) {
		return false
	}
	if f.folder != "" && (b.Stealth || b.Primary.Host != f.folder) {
		return false
	}
	return true
}

// interactive reports whether stdin and stdout are both terminals.
func interactive(cmd *cobra.Command) bool {
	return termutil.IsTerminal(cmd.InOrStdin()) && termutil.IsTerminal(cmd.OutOrStdout())
}

func openStore(cmd *cobra.Command) (*box.Store, error) {
	p, err := paths.FromEnv()
	if err != nil {
		return nil, err
	}
	return box.NewStore(p.BoxesDir()), nil
}

// pick opens the picker over the rows and returns the chosen box. thisRepo is
// the repo that Tab switches to, or "" for no such view.
func pick(cmd *cobra.Command, rows []Row, thisRepo, prompt string) (*box.Box, error) {
	in, ok := cmd.InOrStdin().(*os.File)
	if !ok || !interactive(cmd) {
		return nil, errors.New("no terminal for the box picker")
	}
	items := make([]picker.Item, 0, len(rows))
	byID := map[string]*box.Box{}
	for _, r := range rows {
		if r.Stealth {
			continue
		}
		items = append(items, rowItem(r, ""))
		byID[r.ID] = r.Box
	}
	if len(items) == 0 {
		return nil, errors.New("there are no boxes to choose from")
	}
	it, err := picker.Run(in, cmd.ErrOrStderr(), items, picker.Options{ThisRepo: thisRepo, Prompt: prompt})
	if err != nil {
		return nil, err
	}
	return byID[it.ID], nil
}

func rowItem(r Row, snippet string) picker.Item {
	it := picker.Item{
		ID: r.ID, Short: launch.ShortID(r.ID), When: rowWhen(r, timeNow()), Harness: r.Harness,
		Folder: r.Primary.Host, Title: r.Title, Snippet: snippet, Running: r.Running,
	}
	if r.Repo != nil {
		it.Repo, it.RepoID = r.Repo.Short(), r.Repo.ID
	}
	return it
}

// loadRows sweeps stale status files and lists all boxes.
func loadRows(cmd *cobra.Command, store *box.Store) ([]Row, error) {
	now := timeNow()
	if err := status.Sweep(store, now); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warn: cleaning stale status files: %v\n", err)
	}
	return ListRows(store, now)
}

// currentRepo is the repo of the current folder.
func currentRepo(ctx context.Context) (box.Repo, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return box.Repo{}, err
	}
	return repo.Detect(ctx, repo.ExecGit, cwd), nil
}

// resolveBox finds the box that ref refers to. Without ref, or when ref
// matches several boxes, it opens the picker when a terminal is attached.
func resolveBox(cmd *cobra.Command, store *box.Store, ref string) (*box.Box, error) {
	if ref != "" {
		b, err := launch.FindBox(store, ref)
		var amb *launch.AmbiguousRefError
		if !errors.As(err, &amb) || !interactive(cmd) {
			return b, err
		}
		rows, lerr := loadRows(cmd, store)
		if lerr != nil {
			return nil, lerr
		}
		var some []Row
		for _, r := range rows {
			for _, id := range amb.IDs {
				if r.ID == id {
					some = append(some, r)
				}
			}
		}
		return pick(cmd, some, "", fmt.Sprintf("%q matches several boxes", ref))
	}
	if !interactive(cmd) {
		return nil, &UsageError{Msg: "a box ID or title is needed when there is no terminal"}
	}
	rows, err := loadRows(cmd, store)
	if err != nil {
		return nil, err
	}
	cur, err := currentRepo(cmd.Context())
	if err != nil {
		return nil, err
	}
	return pick(cmd, rows, cur.ID, "")
}

// resolveRepoBox is resume without a box: the picker over the boxes of the
// current repo. It fails without opening the picker when the repo has none.
func resolveRepoBox(cmd *cobra.Command, store *box.Store) (*box.Box, error) {
	rows, err := loadRows(cmd, store)
	if err != nil {
		return nil, err
	}
	cur, err := currentRepo(cmd.Context())
	if err != nil {
		return nil, err
	}
	found := false
	for _, r := range rows {
		if !r.Stealth && r.Repo != nil && r.Repo.ID == cur.ID {
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("No boxes to resume for %s.", cur.Short())
	}
	if !interactive(cmd) {
		return nil, &UsageError{Msg: "a box ID or title is needed when there is no terminal"}
	}
	return pick(cmd, rows, cur.ID, "")
}

// pickAny opens the picker on all boxes.
func pickAny(cmd *cobra.Command, store *box.Store) (*box.Box, error) {
	rows, err := loadRows(cmd, store)
	if err != nil {
		return nil, err
	}
	return pick(cmd, rows, "", "")
}
