package gitcommits

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yurifrl/cly/pkg/style"
)

// FileStatus represents the type of change to a file.
type FileStatus string

const (
	StatusAdded    FileStatus = "A"
	StatusModified FileStatus = "M"
	StatusDeleted  FileStatus = "D"
	StatusRenamed  FileStatus = "R"
)

// Hunk represents a change block within a file diff.
type Hunk struct {
	ID         string
	OldStart   int
	NewStart   int
	OldLines   int
	NewLines   int
	RangeLabel string
	Content    string
}

// FileChange represents a single file's changes in the changeset.
type FileChange struct {
	Path    string
	OldPath string // Only set for renames
	Status  FileStatus
	Hunks   []Hunk
	Diff    string // Raw diff text for this file
}

// Changeset represents the full set of changes to be committed.
type Changeset struct {
	Files []FileChange
}

// In a short submodule diff only a pointer update has an index header
// ending in mode 160000. Additions, deletions and type changes stay on the
// regular planner. SubmoduleMessage verifies the actual staged modes too.
func (cs *Changeset) onlySubmoduleUpdates() bool {
	for _, f := range cs.Files {
		_, headers, _ := strings.Cut(f.Diff, "\n")
		index, _, _ := strings.Cut(headers, "\n")
		if f.Status != StatusModified || !strings.HasPrefix(index, "index ") || !strings.HasSuffix(index, " 160000") {
			return false
		}
	}
	return len(cs.Files) > 0
}

var errNoStagedChanges = errors.New("no staged changes found")

// Preview may need git add to include untracked files. Use a private index
// after the child invocations so each repository can preview independently.
func usePreviewIndex() (func(), error) {
	index, err := gitOutput("rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(index)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "cly-gc-preview-*")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "index")
	if data != nil {
		if err := os.WriteFile(path, data, 0600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	prev, set := os.LookupEnv("GIT_INDEX_FILE")
	if err := os.Setenv("GIT_INDEX_FILE", path); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return func() {
		if set {
			os.Setenv("GIT_INDEX_FILE", prev)
		} else {
			os.Unsetenv("GIT_INDEX_FILE")
		}
		os.RemoveAll(dir)
	}, nil
}

// GetChangeset collects the current git changes.
// If all is true, stages all files (including untracked) first.
func GetChangeset(all bool) (*Changeset, error) {
	return collectChangeset(all, false)
}

func collectChangeset(all, skipGitlinks bool) (*Changeset, error) {
	// Verify git is available
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("git not found in PATH: %w", err)
	}

	if all {
		args := []string{"add", "--", "."}
		if skipGitlinks {
			paths, err := gitlinkPaths()
			if err != nil {
				return nil, err
			}
			for _, path := range paths {
				args = append(args, ":(exclude,literal)"+path)
			}
		}
		if out, err := gitExec(args...); err != nil {
			return nil, fmt.Errorf("git add failed: %s: %w", out, err)
		}
	}

	if skipGitlinks {
		// Also refuse staged additions/deletions (including a previously
		// untracked embedded repository discovered by git add).
		raw, err := gitRawOutput("diff", "--cached", "--raw", "--no-renames", "--ignore-submodules=none")
		if err != nil {
			return nil, fmt.Errorf("inspect staged submodules: %w", err)
		}
		for line := range strings.SplitSeq(raw, "\n") {
			meta, _, _ := strings.Cut(line, "\t")
			if strings.HasPrefix(meta, ":160000 ") || strings.Contains(meta, " 160000 ") {
				return nil, fmt.Errorf("staged submodule change requires manual review: %s", line)
			}
		}
	}

	// Get staged diff with rename detection and binary support
	diffOutput, err := gitRawOutput("-c", "diff.submodule=short", "diff", "--cached", "-M", "--no-color", "--binary")
	if err != nil {
		return nil, fmt.Errorf("git diff failed: %w", err)
	}

	if strings.TrimSpace(diffOutput) == "" {
		return nil, errNoStagedChanges
	}

	cs := ParseDiff(diffOutput)

	// Only the legacy path re-adds working files during execution. Managed
	// runs preserve the index, including staged content missing from disk.
	if !skipGitlinks {
		pruneStaleStaged(cs)
	}

	if len(cs.Files) == 0 {
		return nil, errNoStagedChanges
	}

	return cs, nil
}

// pruneStaleStaged drops new-file index entries that no longer reflect a
// commit-able change: files staged earlier but since deleted from the
// worktree, and files the worktree's ignore rules now exclude (e.g. tool
// cache dirs carrying their own "*" ignore file). Both are stale: the
// executor unstages everything before re-adding per group, and re-adding a
// deleted or ignored path fails mid-run and rolls back the whole plan.
// Dropped paths are unstaged so the index matches the worktree and the run
// starts clean. Returns the pruned paths.
func pruneStaleStaged(cs *Changeset) []string {
	if cs == nil || len(cs.Files) == 0 {
		return nil
	}

	// Only staged-new files can be stale: tracked paths are exempt from
	// ignore rules, and a tracked path missing from the worktree is a
	// legitimate staged deletion.
	var added []string
	for _, f := range cs.Files {
		if f.Status == StatusAdded {
			added = append(added, f.Path)
		}
	}
	if len(added) == 0 {
		return nil
	}

	ignored := worktreeIgnored(added)
	staleSet := make(map[string]bool, len(added))
	for _, p := range added {
		if ignored[p] {
			staleSet[p] = true
			continue
		}
		if _, err := os.Stat(filepath.Join(repoRoot(), filepath.FromSlash(p))); os.IsNotExist(err) {
			staleSet[p] = true
		}
	}
	if len(staleSet) == 0 {
		return nil
	}

	stale := make([]string, 0, len(staleSet))
	for _, f := range cs.Files {
		if staleSet[f.Path] {
			stale = append(stale, f.Path)
		}
	}

	if err := stagePaths(stale, "restore", "--staged"); err != nil {
		// Non-fatal: the plan below no longer includes these paths; report
		// the index hiccup and keep going.
		fmt.Printf("   %s\n", style.YellowStyle.Render(fmt.Sprintf("⚠️  stale index cleanup failed: %v", err)))
	}

	kept := cs.Files[:0]
	for _, f := range cs.Files {
		if staleSet[f.Path] {
			continue
		}
		kept = append(kept, f)
	}
	cs.Files = kept

	fmt.Printf("   %s %d stale staged file(s) skipped (deleted or ignored):\n", style.YellowStyle.Render("⏭"), len(stale))
	for _, p := range stale {
		fmt.Printf("     - %s\n", p)
	}
	return stale
}

// worktreeIgnored reports which of the given paths the worktree's ignore
// rules exclude, regardless of whether they are already staged.
func worktreeIgnored(paths []string) map[string]bool {
	set := make(map[string]bool)
	if len(paths) == 0 {
		return set
	}
	args := []string{"check-ignore", "-z", "--no-index", "--stdin"}
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00"))
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		// Exit 1 (nothing ignored) or an unknown git — skip the check.
		return set
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			set[p] = true
		}
	}
	return set
}

// ParseDiff parses unified diff output into a Changeset.
func ParseDiff(diffOutput string) *Changeset {
	cs := &Changeset{}
	if strings.TrimSpace(diffOutput) == "" {
		return cs
	}

	// Split on "diff --git" boundaries
	sections := splitDiffSections(diffOutput)

	for _, section := range sections {
		fc := parseFileSection(section)
		if fc != nil {
			cs.Files = append(cs.Files, *fc)
		}
	}

	return cs
}

// splitDiffSections splits raw diff output into per-file sections.
// Only splits on "diff --git " at the start of a line to avoid false splits
// inside binary patch data.
func splitDiffSections(diffOutput string) []string {
	var sections []string
	var current strings.Builder
	prefix := "diff --git "

	for _, line := range strings.Split(diffOutput, "\n") {
		if strings.HasPrefix(line, prefix) {
			// Flush previous section
			if current.Len() > 0 {
				sections = append(sections, current.String())
				current.Reset()
			}
		}
		if current.Len() > 0 || strings.HasPrefix(line, prefix) {
			current.WriteString(line)
			current.WriteString("\n")
		}
	}

	// Flush last section
	if current.Len() > 0 {
		sections = append(sections, current.String())
	}

	return sections
}

// parseFileSection parses a single file's diff section.
func parseFileSection(section string) *FileChange {
	lines := strings.Split(section, "\n")
	if len(lines) == 0 {
		return nil
	}

	fc := &FileChange{
		Diff: section,
	}

	// Parse the "diff --git a/X b/Y" header
	// Git may quote paths with special characters: "diff --git \"a/f\" \"b/f\""
	if strings.HasPrefix(lines[0], "diff --git ") {
		fc.Path = parseDiffGitPath(lines[0])
	}

	// Scan headers for status indicators
	var hunkID int
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "new file mode"):
			fc.Status = StatusAdded
		case strings.HasPrefix(line, "deleted file mode"):
			fc.Status = StatusDeleted
		case strings.HasPrefix(line, "rename from "):
			fc.OldPath = strings.TrimPrefix(line, "rename from ")
			fc.Status = StatusRenamed
		case strings.HasPrefix(line, "rename to "):
			fc.Path = strings.TrimPrefix(line, "rename to ")
		case strings.HasPrefix(line, "--- a/"):
			if fc.Status == "" {
				fc.Status = StatusModified
			}
		case strings.HasPrefix(line, "+++ b/"):
			if fc.Path == "" {
				fc.Path = strings.TrimPrefix(line, "+++ b/")
			}
		case strings.HasPrefix(line, "+++ \"b/"):
			if fc.Path == "" {
				p := strings.TrimPrefix(line, "+++ \"b/")
				p = strings.TrimSuffix(p, "\"")
				fc.Path = unquoteGitPath(p)
			}
		case strings.HasPrefix(line, "@@ "):
			hunkID++
			hunk := parseHunkHeader(line, hunkID)
			// Collect hunk content
			var content strings.Builder
			content.WriteString(line)
			content.WriteString("\n")
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], "@@ ") || strings.HasPrefix(lines[j], "diff --git ") {
					break
				}
				content.WriteString(lines[j])
				content.WriteString("\n")
			}
			hunk.Content = content.String()
			fc.Hunks = append(fc.Hunks, hunk)
		}
	}

	// Default to modified if we have a path but no status
	if fc.Status == "" && fc.Path != "" {
		fc.Status = StatusModified
	}

	if fc.Path == "" {
		return nil
	}

	return fc
}

// parseDiffGitPath extracts the destination path from a "diff --git a/X b/Y" line.
// Handles quoted paths: diff --git "a/has spaces" "b/has spaces"
func parseDiffGitPath(line string) string {
	// Remove "diff --git " prefix
	rest := strings.TrimPrefix(line, "diff --git ")

	// Check for quoted paths: "a/..." "b/..."
	if strings.HasPrefix(rest, "\"") {
		// Find the second quoted path
		// Format: "a/path" "b/path"
		parts := strings.SplitN(rest, "\" \"", 2)
		if len(parts) == 2 {
			p := strings.TrimSuffix(parts[1], "\"")
			p = strings.TrimPrefix(p, "b/")
			return unquoteGitPath(p)
		}
	}

	// Unquoted: a/X b/Y — split from the right since paths can contain " b/"
	// Strategy: the a-path and b-path are the same length for non-renames,
	// so find the midpoint. For renames, fall through to +++ b/ parsing.
	// Simplest reliable approach: take the last " b/" occurrence
	idx := strings.LastIndex(rest, " b/")
	if idx >= 0 {
		return rest[idx+3:]
	}

	return ""
}

// unquoteGitPath handles git's C-style quoting (e.g., \t, \n, \\, octal escapes
// like \303\243 for non-ASCII bytes). strconv.Unquote decodes the same escape
// set git emits with core.quotepath on.
func unquoteGitPath(s string) string {
	if unq, err := strconv.Unquote("\"" + s + "\""); err == nil {
		return unq
	}
	// Fallback for content strconv rejects (e.g. a stray unescaped quote).
	s = strings.ReplaceAll(s, "\\\\", "\\")
	s = strings.ReplaceAll(s, "\\t", "\t")
	s = strings.ReplaceAll(s, "\\n", "\n")
	s = strings.ReplaceAll(s, "\\\"", "\"")
	return s
}

// parseHunkHeader parses "@@ -old,lines +new,lines @@" format.
func parseHunkHeader(line string, id int) Hunk {
	h := Hunk{
		ID: fmt.Sprintf("h%d", id),
	}

	// Parse @@ -old,lines +new,lines @@ ...
	parts := strings.SplitN(line, "@@", 3)
	if len(parts) < 2 {
		return h
	}

	rangePart := strings.TrimSpace(parts[1])
	ranges := strings.Fields(rangePart)

	for _, r := range ranges {
		if strings.HasPrefix(r, "-") {
			r = strings.TrimPrefix(r, "-")
			parseRange(r, &h.OldStart, &h.OldLines)
		} else if strings.HasPrefix(r, "+") {
			r = strings.TrimPrefix(r, "+")
			parseRange(r, &h.NewStart, &h.NewLines)
		}
	}

	h.RangeLabel = fmt.Sprintf("changed %d-%d", h.NewStart, h.NewStart+h.NewLines)

	return h
}

func parseRange(s string, start, lines *int) {
	parts := strings.SplitN(s, ",", 2)
	fmt.Sscanf(parts[0], "%d", start)
	if len(parts) == 2 {
		fmt.Sscanf(parts[1], "%d", lines)
	} else {
		*lines = 1
	}
}

// Only the command entry point caches the root. Child invocations run in
// separate processes, and callers outside a command can change directories.
var commandRoot string

func repoRoot() string {
	if commandRoot != "" {
		return commandRoot
	}
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "."
	}
	return strings.TrimSuffix(string(out), "\n")
}

// gitExec runs a git command from the repo root and returns stdout+stderr.
// Retries transient index.lock contention (concurrent git hooks, IDEs, etc.)
// with exponential backoff so a stale or briefly-held lock doesn't fail the
// whole commit pipeline mid-loop.
func gitExec(args ...string) (string, error) {
	return gitExecInput("", args...)
}

func gitExecInput(input string, args ...string) (string, error) {
	const maxAttempts = 6
	var (
		out []byte
		err error
	)
	backoff := 100 * time.Millisecond
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoRoot()
		if input != "" {
			cmd.Stdin = strings.NewReader(input)
		}
		out, err = cmd.CombinedOutput()
		if err == nil {
			return string(out), nil
		}
		if !isLockContention(string(out)) || attempt == maxAttempts {
			return string(out), err
		}
		time.Sleep(backoff)
		backoff *= 2
	}
	return string(out), err
}

// isLockContention reports whether a git error is a transient index.lock race.
func isLockContention(output string) bool {
	return strings.Contains(output, "index.lock") &&
		strings.Contains(output, "File exists")
}

// gitExecPush runs git push without an interactive stdin and with terminal
// prompts disabled. gitExec inherits the process stdin, which lets git or an
// auth helper (SSH passphrase, credential prompt) block on a hidden prompt —
// stdout/stderr are captured, so the user sees a hang. Detaching stdin makes
// auth come from the agent/keychain and fail fast with a real error instead.
func gitExecPush(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	cmd.Stdin = nil // /dev/null: no hidden interactive prompt can block
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
