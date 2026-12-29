package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
)

func newShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show [flags] [BOX]",
		Short: "Show the properties of a box",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}
			b, err := resolveBox(cmd, store, ref)
			if err != nil {
				return err
			}
			rows, err := loadRows(cmd, store)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if r.ID == b.ID {
					return writeShow(cmd.OutOrStdout(), r, asJSON)
				}
			}
			return fmt.Errorf("box %s disappeared", b.ID)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the box as ls --json does")
	return cmd
}

func writeShow(w io.Writer, r Row, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05Z") }
	line := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	line("ID", r.ID)
	line("Title", r.Title)
	state := r.State
	if r.Running {
		state += " (running)"
	}
	line("State", state)
	line("Harness", r.Harness)
	line("Profile", r.Profile)
	if r.Repo != nil {
		line("Repo", fmt.Sprintf("%s (%s)", r.Repo.Short(), r.Repo.ID))
	}
	if r.Blank {
		line("Blank", "yes")
	}
	line("Folder", fmt.Sprintf("%s -> %s (%s)", r.Primary.Host, r.Primary.Box, r.Primary.Mode))
	for _, m := range r.Mounts {
		line("Mount", fmt.Sprintf("%s -> %s (%s)", m.Host, m.Box, m.Mode))
	}
	if len(r.HarnessArgs) > 0 {
		line("Harness args", fmt.Sprint(r.HarnessArgs))
	}
	line("Session", r.SessionID)
	line("Created", ts(r.CreatedAt))
	line("Last active", ts(r.LastActiveAt))
	return nil
}
