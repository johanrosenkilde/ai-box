package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/launch"
)

func newMoveCmd() *cobra.Command {
	var keepOld bool
	cmd := &cobra.Command{
		Use:   "move [flags] BOX PATH",
		Short: "Change the primary folder of a stopped box",
		Long: "Change the primary folder of a stopped box to PATH, for example from one clone to another.\n" +
			"When the folder name changes, the box path changes with it and the harness's session moves too.\n" +
			"With --keep-old, the old folder stays mounted read-write.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			b, err := resolveBox(cmd, store, args[0])
			if err != nil {
				return err
			}
			l, err := newLauncher(cmd, true)
			if err != nil {
				return err
			}
			if !keepOld && interactive(cmd) {
				fmt.Fprintf(cmd.ErrOrStderr(), "Keep the old folder %s mounted read-write? [y/N] ", b.Primary.Host)
				answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				a := strings.ToLower(strings.TrimSpace(answer))
				keepOld = a == "y" || a == "yes"
			}
			res, err := l.Move(cmd.Context(), launch.MoveRequest{Box: b.ID, Path: args[1], KeepOld: keepOld})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "ai-box: moved box %s from %s to %s\n", launch.ShortID(b.ID), res.OldHost, res.Box.Primary.Host)
			if res.Box.Primary.Box != res.OldBox {
				fmt.Fprintf(cmd.ErrOrStderr(), "ai-box: the box path changed from %s to %s\n", res.OldBox, res.Box.Primary.Box)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&keepOld, "keep-old", false, "keep the old folder mounted read-write")
	return cmd
}
