package gitsync

import (
	"fmt"
	"io"
	"strings"
)

// Preview intentionally uses only local refs, which can lag the actual remote.
func (w *Workspace) Preview(out io.Writer) error {
	fmt.Fprintln(out, "[cly] Local preview against cached origin/main (no fetch, changes or pushes)")
	for _, r := range append([]repo{w.root}, w.children...) {
		status, err := r.git("status", "--short", "--branch", "--untracked-files=no")
		if err != nil {
			return err
		}
		count, err := r.git("rev-list", "--left-right", "--count", "HEAD..."+upstream)
		if err != nil {
			return err
		}
		ahead, behind, _ := strings.Cut(count, "\t")
		fmt.Fprintf(out, "%s: %s ahead, %s behind\n%s\n", r.name, ahead, behind, status)
	}
	return nil
}
