package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

// DefaultListLimit is the number of boxes that ls shows without -a.
const DefaultListLimit = 50

// Row is one line of `ai-box ls`.
type Row struct {
	*box.Box
	Running bool   `json:"running"`
	State   string `json:"state"`
}

// ListRows combines the boxes of a store with their lock and status files.
// Running stealth boxes are listed, stopped ones never are.
func ListRows(store *box.Store, now time.Time) ([]Row, error) {
	all, err := store.List()
	if err != nil {
		return nil, err
	}
	var rows []Row
	for _, b := range all {
		running := store.IsRunning(b.ID)
		if b.Stealth && !running {
			continue
		}
		st, ok, err := status.Read(store.StatusDir(b.ID))
		if err != nil {
			ok = false
		}
		state := status.Effective(st, ok, running, now)
		rows = append(rows, Row{Box: b, Running: state != status.Stopped && running, State: state})
	}
	return rows, nil
}

func newLsCmd() *cobra.Command {
	var all, here, asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [flags]",
		Short: "List boxes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := paths.FromEnv()
			if err != nil {
				return err
			}
			store := box.NewStore(p.BoxesDir())
			now := time.Now()
			if err := status.Sweep(store, now); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warn: cleaning stale status files: %v\n", err)
			}
			rows, err := ListRows(store, now)
			if err != nil {
				return err
			}
			cwd := ""
			if here {
				if cwd, err = os.Getwd(); err != nil {
					return err
				}
			}
			rows = filterRows(rows, cwd, all)
			return writeLs(cmd.OutOrStdout(), rows, asJSON, now)
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "show all boxes, not only the last 50")
	cmd.Flags().BoolVar(&here, "here", false, "only boxes whose primary folder is the current folder")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per line")
	return cmd
}

func filterRows(rows []Row, here string, all bool) []Row {
	var out []Row
	for _, r := range rows {
		if here != "" && r.Primary.Host != here {
			continue
		}
		out = append(out, r)
	}
	if !all && len(out) > DefaultListLimit {
		out = out[:DefaultListLimit]
	}
	return out
}

func writeLs(w io.Writer, rows []Row, asJSON bool, now time.Time) error {
	if asJSON {
		enc := json.NewEncoder(w)
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		when := age(now.Sub(r.LastActiveAt))
		if r.Running {
			when = r.State
		}
		folder, title := r.Primary.Host, r.Title
		if r.Stealth {
			folder, title = "-", "(stealth)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", launch.ShortID(r.ID), when, r.Harness, r.Profile, folder, title)
	}
	return tw.Flush()
}

// age formats a duration the way ls shows it: 5m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
