package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

func newProfilesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "profiles",
		Short: "List the configured profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := paths.FromEnv()
			if err != nil {
				return err
			}
			cfg, err := config.Load(p.Config)
			if err != nil {
				return err
			}
			for _, w := range cfg.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "warn: %s\n", w)
			}
			writeProfiles(cmd.OutOrStdout(), cfg)
			return nil
		},
	}
}

// writeProfiles prints one line per profile with names but no values.
func writeProfiles(w io.Writer, cfg *config.Config) {
	for _, name := range cfg.ProfileNames() {
		in := cfg.Describe(name)
		fields := []string{name}
		if in.IsDefault {
			fields[0] += " (default)"
		}
		if in.Err != nil {
			fields = append(fields, "invalid: "+in.Err.Error())
			fmt.Fprintln(w, strings.Join(fields, "  "))
			continue
		}
		fields = append(fields, "harness="+in.Harness)
		if in.Parent != "" {
			fields = append(fields, "extends="+in.Parent)
		}
		if len(in.EnvNames) > 0 {
			fields = append(fields, "env="+strings.Join(in.EnvNames, ","))
		}
		if len(in.MountTargets) > 0 {
			fields = append(fields, "mounts="+strings.Join(in.MountTargets, ","))
		}
		if len(in.OtherKeys) > 0 {
			fields = append(fields, "keys="+strings.Join(in.OtherKeys, ","))
		}
		fmt.Fprintln(w, strings.Join(fields, "  "))
	}
}
