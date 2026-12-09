package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"mihomo-king/internal/config"
	"mihomo-king/internal/mihomo"
)

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the selected core, listener, TUN, configuration and recent log",
		Args:  cobra.NoArgs,
		RunE: withSettings(func(cmd *cobra.Command, s *config.Settings, args []string) error {
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, s.ToolLabel(), "diagnostics")
			failed := false
			for _, check := range mihomo.Diagnose(s) {
				fmt.Fprintf(out, "[%s] %s: %s\n", check.Status, check.Label, fmt.Sprintf(check.Detail, check.Args...))
				failed = failed || check.Status == mihomo.DiagnosticFailed
			}
			if failed {
				return fmt.Errorf("diagnostic checks failed")
			}
			return nil
		}),
	}
}
