package git

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/yurifrl/cly/pkg/gitsync"
)

func Register(parent *cobra.Command) {
	git := &cobra.Command{Use: "git", Short: "Synchronize managed Git workspaces"}
	var probe, dry bool
	sync := &cobra.Command{
		Use: "sync", Short: "Fetch and reconcile an allowlisted main checkout without pushing",
		SilenceUsage: true,
		// The wrapper's capability check must work without secrets or AI.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, args []string) error {
			if probe {
				fmt.Fprintln(cmd.OutOrStdout(), "1")
				return nil
			}
			if len(args) > 0 && (cmd.ArgsLenAtDash() != 0 || !gitsync.PullArgs(args)) {
				return fmt.Errorf("expected git sync or git sync -- [origin [main]] [--rebase]")
			}
			w, err := gitsync.Open(".")
			if err != nil {
				return err
			}
			if w == nil {
				return fmt.Errorf("origin is not allowlisted in modules.git.sync.repositories")
			}
			if dry {
				return w.Preview(cmd.OutOrStdout())
			}
			if err := w.Prepare(); err != nil {
				return err
			}
			if err := w.Sync(false); err != nil {
				return fmt.Errorf("synchronization failed: %w", err)
			}
			fmt.Fprintln(os.Stderr, "[cly] synchronized locally, nothing pushed")
			return nil
		},
	}
	sync.Flags().BoolVar(&dry, "dry-run", false, "Inspect local checkout and cached upstream revisions without fetching or changing files")
	sync.Flags().BoolVar(&probe, "wrapper-version", false, "Report wrapper protocol support")
	_ = sync.Flags().MarkHidden("wrapper-version")
	git.AddCommand(sync)
	parent.AddCommand(git)
}
