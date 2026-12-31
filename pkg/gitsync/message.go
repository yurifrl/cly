package gitsync

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SubmoduleMessage uses Git's shortlog for the exact staged revisions. Read
// modes and subjects together so a regular file's patch can never become the
// commit message, even if the index changes during planning.
func SubmoduleMessage(root string, paths []string) (title, body string, err error) {
	r := repo{dir: root, name: filepath.Base(root)}
	out, err := r.git("diff", "--cached", "--ignore-submodules=none", "--submodule=log",
		"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--raw", "-z", "--patch")
	if err != nil {
		return "", "", err
	}
	raw, log, ok := strings.Cut(out, "\x00\x00")
	fields := strings.Split(raw, "\x00")
	if !ok || len(fields) != 2*len(paths) {
		return "", "", fmt.Errorf("staged changes no longer match the submodule updates")
	}
	expected := make(map[string]bool, len(paths))
	for _, path := range paths {
		expected[path] = true
	}
	var names []string
	for i := 0; i < len(fields); i += 2 {
		meta, path := fields[i], fields[i+1]
		if !strings.HasPrefix(meta, ":160000 160000 ") || !strings.HasSuffix(meta, " M") || !expected[path] {
			return "", "", fmt.Errorf("unexpected staged change while summarizing submodules: %q", path)
		}
		delete(expected, path)
		names = append(names, strings.Join(strings.Fields(filepath.Base(path)), " "))
	}
	title = "chore(submodules): update " + strings.Join(names, ", ")
	if len(title) > 72 {
		title = "chore: update submodule revisions"
	}
	// A large upstream jump can produce a shortlog bigger than the OS
	// argument limit for git commit -m. Keep complete lines only.
	const maxBody = 8192
	if len(log) > maxBody {
		end := strings.LastIndexByte(log[:maxBody], '\n')
		log = log[:max(0, end)] + "\n… additional revisions omitted"
	}
	return title, log, nil
}
