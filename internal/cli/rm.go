package cli

import (
	"bufio"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/termutil"
)

// stdinIsTerminal reports whether the command reads from a terminal. Tests
// replace it.
var stdinIsTerminal = func(cmd *cobra.Command) bool {
	return termutil.IsTerminal(cmd.InOrStdin())
}

func newRmCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "rm BOX...",
		Short: "Delete stopped boxes, with their state and working folder",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			var boxes []*box.Box
			seen := map[string]bool{}
			for _, ref := range args {
				b, err := resolveBox(cmd, store, ref)
				if err != nil {
					return err
				}
				if store.IsRunning(b.ID) {
					return fmt.Errorf("box %s is running", launch.ShortID(b.ID))
				}
				if !seen[b.ID] {
					seen[b.ID] = true
					boxes = append(boxes, b)
				}
			}
			if !yes {
				if !stdinIsTerminal(cmd) {
					return errors.New("refusing to delete without a terminal to confirm; use --yes")
				}
				var names []string
				for _, b := range boxes {
					names = append(names, launch.ShortID(b.ID)+" "+quoteTitle(b.Title))
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Delete %d box(es), with their state and working folder?\n  %s\n[y/N] ", len(boxes), strings.Join(names, "\n  "))
				answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
					return errors.New("not deleted")
				}
			}
			for _, b := range boxes {
				if err := store.Delete(b.ID); err != nil {
					return fmt.Errorf("deleting %s: %w", launch.ShortID(b.ID), err)
				}
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "ai-box: deleted %d box(es)\n", len(boxes))
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "delete without asking")
	return c
}

func quoteTitle(t string) string {
	if t == "" {
		return "(no title)"
	}
	return fmt.Sprintf("%q", t)
}
