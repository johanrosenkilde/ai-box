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
	var all, asJSON bool
	var ff filterFlags
	cmd := &cobra.Command{
		Use:   "ls [flags]",
		Short: "List boxes",
		Args:  cobra.NoArgs,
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
			rows, err := loadRows(cmd, store)
			if err != nil {
				return err
			}
			return writeLs(cmd.OutOrStdout(), filterRows(rows, f, all), asJSON, timeNow())
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "show all boxes, not only the last 50")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per line")
	ff.add(cmd)
	return cmd
}

func filterRows(rows []Row, f boxFilter, all bool) []Row {
	var out []Row
	for _, r := range rows {
		if f.active() && !f.match(r.Box) {
			continue
		}
		out = append(out, r)
	}
	if !all && len(out) > DefaultListLimit {
		out = out[:DefaultListLimit]
	}
	return out
}

// rowWhen is the age of a box, or its status while it runs.
func rowWhen(r Row, now time.Time) string {
	if r.Running {
		return r.State
	}
	return age(now.Sub(r.LastActiveAt))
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
		folder, title, rp := r.Primary.Host, r.Title, "-"
		if r.Repo != nil {
			rp = r.Repo.Short()
		}
		if r.Stealth {
			folder, title = "-", "(stealth)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", launch.ShortID(r.ID), rowWhen(r, now), r.Harness, r.Profile, rp, folder, title)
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
