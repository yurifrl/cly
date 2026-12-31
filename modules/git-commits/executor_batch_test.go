package gitcommits

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBatchIgnorePreservesStagedAndLiteralPaths(t *testing.T) {
	git := newCommitRepo(t)
	const keep = "keep.go "
	require.NoError(t, os.WriteFile(keep, []byte("staged"), 0644))
	git("add", "--", keep)
	staged, err := stagedFiles()
	require.NoError(t, err)
	for _, name := range []string{"*.go", "test.go", "skip\nme"} {
		require.NoError(t, os.WriteFile(name, []byte("new"), 0644))
	}
	cs, err := GetChangeset(true)
	require.NoError(t, err)
	removed, err := filterIgnored(cs, []string{"[*].go", "skip*", "keep*"}, staged)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"*.go", "skip\nme"}, removed)
	require.Equal(t, keep+"\x00test.go\x00", git("diff", "--cached", "--name-only", "-z"))
}

func TestExecuteBatchesWithinEachCommit(t *testing.T) {
	for _, mode := range []string{"worktree", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			git := newCommitRepo(t)
			for _, path := range []string{"old?.txt", "oldA.txt", "obsolete"} {
				require.NoError(t, os.WriteFile(path, []byte(path), 0644))
			}
			git("add", ".")
			git("commit", "-m", "base")
			require.NoError(t, os.Rename("old?.txt", "new name"))
			require.NoError(t, os.Remove("obsolete"))
			for _, path := range []string{"settings", "*.go", "later.go", "line\nbreak"} {
				require.NoError(t, os.WriteFile(path, []byte("reviewed"), 0644))
			}
			git("add", "-A")
			plan := &CommitPlan{Groups: []CommitGroup{
				{Title: "first", Files: []CommitFile{
					{Path: "settings", Status: StatusModified},
					{Path: "*.go", Status: StatusAdded},
					{Path: "new name", OldPath: "old?.txt", Status: StatusRenamed},
					{Path: "obsolete", Status: StatusDeleted},
				}},
				{Title: "second", Files: []CommitFile{
					{Path: "later.go", Status: StatusAdded},
					{Path: "line\nbreak", Status: StatusAdded},
				}},
			}}
			if mode == "snapshot" {
				plan.indexTree = git("write-tree")
				require.NoError(t, os.WriteFile("settings", []byte("private"), 0644))
			}

			trace := filepath.Join(t.TempDir(), "events")
			t.Setenv("GIT_TRACE2_EVENT", trace)
			results, err := Execute(plan, true)
			require.NoError(t, err)
			require.Len(t, results, 2)
			data, err := os.ReadFile(trace)
			require.NoError(t, err)
			var staging []string
			for line := range strings.Lines(string(data)) {
				var entry struct{ Event, Name string }
				require.NoError(t, json.Unmarshal([]byte(line), &entry))
				if entry.Event == "cmd_name" {
					switch entry.Name {
					case "add", "rm", "restore":
						staging = append(staging, entry.Name)
					}
				}
			}
			if mode == "snapshot" {
				require.Equal(t, []string{"restore", "restore"}, staging)
			} else {
				require.Equal(t, []string{"rm", "add", "add"}, staging)
			}
			require.Equal(t, "reviewed", git("show", "HEAD:settings"))
			require.Equal(t, "*.go\x00new name\x00oldA.txt\x00settings\x00", git("ls-tree", "-rz", "--name-only", "HEAD^"))
			require.Equal(t, "later.go\x00line\nbreak\x00", git("diff", "-z", "--name-only", "HEAD^", "HEAD"))
		})
	}
}
