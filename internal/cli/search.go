package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/search"
	"github.com/johanrosenkilde/ai-box/internal/ui/picker"
)

func newSearchCmd() *cobra.Command {
	var asJSON bool
	var harnessName, since string
	var ff filterFlags
	cmd := &cobra.Command{
		Use:   "search [flags] QUERY",
		Short: "Search the conversations of all boxes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			f, err := ff.resolve(cmd.Context(), cwd)
			if err != nil {
				return err
			}
			opt := search.Options{Now: timeNow()}
			if since != "" {
				if opt.Since, err = search.ParseSince(since); err != nil {
					return &UsageError{Msg: fmt.Sprintf("--since: %v", err)}
				}
			}
			rows, err := loadRows(cmd, store)
			if err != nil {
				return err
			}
			var boxes []*box.Box
			for _, r := range rows {
				if r.Stealth || (harnessName != "" && r.Harness != harnessName) || (f.active() && !f.match(r.Box)) {
					continue
				}
				boxes = append(boxes, r.Box)
			}
			matches := map[string][]search.Match{}
			var order []string
			for _, b := range boxes {
				a, err := harness.Get(b.Harness)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "warn: box %s: %v\n", launch.ShortID(b.ID), err)
					continue
				}
				ms, err := search.InBox(a, b, store.StateDir(b.ID), args[0], opt)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "warn: box %s: %v\n", launch.ShortID(b.ID), err)
				}
				if len(ms) > 0 {
					matches[b.ID] = ms
					order = append(order, b.ID)
				}
			}
			if asJSON || !interactive(cmd) {
				enc := json.NewEncoder(cmd.OutOrStdout())
				for _, id := range order {
					for _, m := range matches[id] {
						if err := enc.Encode(m); err != nil {
							return err
						}
					}
				}
				return nil
			}
			if len(order) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "ai-box: no matches")
				return nil
			}
			return searchPicker(cmd, rows, matches, order, f)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per match")
	cmd.Flags().StringVar(&harnessName, "harness", "", "only boxes of this harness")
	cmd.Flags().StringVar(&since, "since", "", "only messages from the last DURATION, such as 90m, 36h or 7d")
	ff.add(cmd)
	return cmd
}

// searchPicker lets the user choose among the boxes with matches and resumes
// the chosen one. The picker starts with the current repo unless a filter was
// given.
func searchPicker(cmd *cobra.Command, rows []Row, matches map[string][]search.Match, order []string, f boxFilter) error {
	in, ok := cmd.InOrStdin().(*os.File)
	if !ok {
		return fmt.Errorf("no terminal for the box picker")
	}
	byID := map[string]Row{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	var items []picker.Item
	for _, id := range order {
		ms := matches[id]
		snip := ms[0].Snippet
		if len(ms) > 1 {
			snip = fmt.Sprintf("(%d matches) %s", len(ms), snip)
		}
		items = append(items, rowItem(byID[id], strings.TrimSpace(snip)))
	}
	thisRepo := ""
	if !f.active() {
		cur, err := currentRepo(cmd.Context())
		if err != nil {
			return err
		}
		thisRepo = cur.ID
	}
	it, err := picker.Run(in, cmd.ErrOrStderr(), items, picker.Options{ThisRepo: thisRepo})
	if err != nil {
		return err
	}
	return resumeBox(cmd, it.ID, "", false)
}
