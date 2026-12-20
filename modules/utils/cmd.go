package utils

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/yurifrl/cly/internal/jsonmerge"
	pkgconfig "github.com/yurifrl/cly/pkg/config"
)

// Register adds the utils command group to parent.
func Register(parent *cobra.Command) {
	cmd := &cobra.Command{
		Use:   "utils",
		Short: "Small file utilities",
	}
	cmd.AddCommand(newJSONMergeCmd())
	parent.AddCommand(cmd)
}

func newJSONMergeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "json-merge <overlay> <target>",
		Short: "Deep-merge a JSON/JSONC overlay into an existing file in place",
		Long: `Deep-merges <overlay> into <target> in place.

Objects merge recursively: keys in the overlay win, keys present only in the
target are preserved, and arrays or scalars in the overlay replace the target
value. Both files accept JSONC (comments, trailing commas, ${VAR} expansion).

When <target> does not exist it is created from the overlay. When the merge
changes nothing the file is left untouched.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed, err := jsonmerge.MergeFiles(pkgconfig.ExpandPath(args[0]), pkgconfig.ExpandPath(args[1]))
			if err != nil {
				return err
			}
			if changed {
				fmt.Printf("merged %s -> %s\n", args[0], args[1])
			} else {
				fmt.Printf("%s unchanged\n", args[1])
			}
			return nil
		},
	}
}
