package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/transcribe"
)

func newTranscribeCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "transcribe [flags] [BOX]",
		Short: "Write the conversation of a box as Markdown",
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
			a, err := harness.Get(b.Harness)
			if err != nil {
				return err
			}
			s, ok, err := a.Session(store.StateDir(b.ID))
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("box %s has no conversation yet", launch.ShortID(b.ID))
			}
			md, err := transcribe.Markdown(a, b, s)
			if err != nil {
				return err
			}
			if out == "-" {
				_, err = fmt.Fprint(cmd.OutOrStdout(), md)
				return err
			}
			if out == "" {
				out = transcribe.FileName(b, launch.ShortID(b.ID))
			}
			if err := os.WriteFile(out, []byte(md), 0o644); err != nil {
				return err
			}
			abs, _ := filepath.Abs(out)
			fmt.Fprintf(cmd.ErrOrStderr(), "ai-box: wrote %s\n", abs)
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to FILE, or to standard output with -")
	return cmd
}
