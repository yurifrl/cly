package agentstree

import (
	"encoding/json"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
)

// NewCmd returns the `tree` command (registered under `cly agents`).
func NewCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "tree",
		Short: "Show Tern or Rex sessions, tabs and the claude/omp/pi sessions running in them",
		Long: "Print every Tern or Rex session in sidebar order with its tabs, and under each tab\n" +
			"the coding agents (claude, omp, pi) running in it with their session name and id.\n" +
			"Reads the multiplexer this terminal runs in; outside both, the one that is running.\n" +
			"--json prints the same data, down to blocks, as JSON.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := Scan(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(t)
			}
			_, err = lipgloss.Fprintln(out, render(t))
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tree as JSON")
	return cmd
}
