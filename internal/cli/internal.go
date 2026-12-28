package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// newInternalCmd groups the commands that ai-box runs on itself. They are
// hidden from the help.
func newInternalCmd() *cobra.Command {
	c := &cobra.Command{
		Use:    "internal",
		Short:  "Commands that ai-box runs on itself",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	c.AddCommand(&cobra.Command{
		Use:   "harnesses",
		Short: "List the harness adapters registered in this binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, n := range harness.Names() {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return nil
		},
	})
	return c
}
