package bundle

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	pkgconfig "github.com/yurifrl/cly/pkg/config"
)

// GitBundler syncs a list of git repositories into a directory.
type GitBundler struct {
	*baseBundler
	dir string
}

// NewGitBundler creates a new GitBundler.
func NewGitBundler() *GitBundler {
	gitFile := pkgconfig.GetString("modules.bundle.git_file")
	if gitFile == "" {
		gitFile = "~/.config/cly/bundles/Gitfile"
	}
	dir := pkgconfig.GetString("modules.bundle.git_dir")
	if dir == "" {
		dir = "~/.local/share/repos"
	}
	return &GitBundler{
		baseBundler: &baseBundler{name: "git", defaultFile: gitFile},
		dir:         dir,
	}
}

func (b *GitBundler) CheckDeps() error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git not found in PATH: %w", err)
	}
	return nil
}

// gitRepo is one Gitfile entry: the target directory name and clone URL.
type gitRepo struct {
	name string
	url  string
}

// parseGitfile reads a Gitfile and returns its repos.
// Each non-comment line is one repo: an owner/repo GitHub shorthand, a full
// URL, an scp-style SSH address, or a local path.
func parseGitfile(bundleFile string) ([]gitRepo, error) {
	lines, err := parseFile(bundleFile)
	if err != nil {
		return nil, err
	}
	repos := make([]gitRepo, 0, len(lines))
	seen := make(map[string]string, len(lines))
	for _, raw := range lines {
		line := stripGitComment(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 1 {
			return nil, fmt.Errorf("Gitfile: %q: expected one repo per line", raw)
		}
		repo, err := parseGitRepo(fields[0])
		if err != nil {
			return nil, fmt.Errorf("Gitfile: %w", err)
		}
		if prev, ok := seen[repo.name]; ok {
			return nil, fmt.Errorf("Gitfile: %q: duplicate repo name %q (already %s)", raw, repo.name, prev)
		}
		seen[repo.name] = repo.url
		repos = append(repos, repo)
	}
	return repos, nil
}

// stripGitComment removes a trailing comment introduced by whitespace + '#'.
func stripGitComment(line string) string {
	for i := range len(line) {
		if line[i] == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func parseGitRepo(source string) (gitRepo, error) {
	s := strings.TrimSpace(source)
	if s == "" {
		return gitRepo{}, errors.New("empty repository entry")
	}
	s = strings.TrimRight(s, "/")

	var rawURL string
	switch {
	case strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/"):
		if strings.HasPrefix(s, "~/") {
			s = expandPath(s)
		}
		rawURL = s
	case strings.Contains(s, "://"):
		rawURL = s
	case isSCPStyle(s):
		rawURL = s
	case strings.Count(s, "/") == 1:
		owner, repo, _ := strings.Cut(s, "/")
		repo = strings.TrimSuffix(repo, ".git")
		if !validShorthandSegment(owner) || !validShorthandSegment(repo) {
			return gitRepo{}, fmt.Errorf("%q: invalid owner/repo shorthand", source)
		}
		rawURL = "https://github.com/" + owner + "/" + repo + ".git"
	case strings.Count(s, "/") == 2:
		host, rest, _ := strings.Cut(s, "/")
		if !strings.Contains(host, ".") || !validShorthandSegment(host) {
			return gitRepo{}, fmt.Errorf("%q: not a git URL or owner/repo shorthand", source)
		}
		_, repo, _ := strings.Cut(rest, "/")
		if !validShorthandSegment(strings.TrimSuffix(repo, ".git")) {
			return gitRepo{}, fmt.Errorf("%q: invalid repository", source)
		}
		rawURL = "https://" + strings.TrimSuffix(s, ".git") + ".git"
	default:
		return gitRepo{}, fmt.Errorf("%q: not a git URL or owner/repo shorthand", source)
	}

	name, err := gitRepoName(rawURL)
	if err != nil {
		return gitRepo{}, fmt.Errorf("%q: %w", source, err)
	}
	return gitRepo{name: name, url: rawURL}, nil
}

// isSCPStyle reports whether s looks like git@host:path (no scheme, colon
// before the first slash).
func isSCPStyle(s string) bool {
	colon := strings.Index(s, ":")
	if colon <= 0 || strings.Contains(s, "://") {
		return false
	}
	return !strings.Contains(s[:colon], "/")
}

func validShorthandSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.HasPrefix(s, ".") && !strings.ContainsAny(s, `:\@`)
}

func gitRepoName(raw string) (string, error) {
	path := raw
	if strings.Contains(path, "://") {
		if u, err := url.Parse(path); err == nil {
			path = u.Path
		}
	} else if isSCPStyle(path) {
		path = path[strings.Index(path, ":")+1:]
	}
	path = strings.TrimRight(path, "/")
	name := path
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".git")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("cannot determine repository name")
	}
	return name, nil
}

// Sync clones missing repos and fast-forward pulls existing ones.
func (b *GitBundler) Sync(bundleFile string, verbose bool, _ bool, _ bool, _ bool, _ bool) error {
	repos, err := parseGitfile(bundleFile)
	if err != nil {
		return err
	}
	dir := expandPath(b.dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create repos dir %s: %w", dir, err)
	}

	var failed []string
	cloned, updated, unchanged := 0, 0, 0

	for _, repo := range repos {
		target := filepath.Join(dir, repo.name)
		info, statErr := os.Stat(target)
		switch {
		case os.IsNotExist(statErr):
			fmt.Println("Cloning", repo.name)
			out, err := runGit("clone", repo.url, target)
			if err != nil {
				printRed(fmt.Sprintf("  %s: %v", repo.name, err))
				failed = append(failed, repo.name)
				continue
			}
			if verbose && strings.TrimSpace(out) != "" {
				fmt.Print(out)
			}
			cloned++
		case statErr != nil:
			printRed(fmt.Sprintf("  %s: %v", repo.name, statErr))
			failed = append(failed, repo.name)
		case info != nil && !isGitRepo(target):
			printRed(fmt.Sprintf("  %s: exists but is not a git repository", target))
			failed = append(failed, repo.name)
		default:
			origin, _ := runGit("-C", target, "remote", "get-url", "origin")
			origin = strings.TrimSpace(origin)
			if origin != "" && canonicalGitRemote(origin) != canonicalGitRemote(repo.url) {
				printRed(fmt.Sprintf("  %s: origin is %s, Gitfile wants %s", repo.name, origin, repo.url))
				failed = append(failed, repo.name)
				continue
			}

			before, _ := runGit("-C", target, "rev-parse", "HEAD")
			out, err := runGit("-C", target, "pull", "--ff-only")
			if err != nil {
				printRed(fmt.Sprintf("  %s: %v", repo.name, err))
				failed = append(failed, repo.name)
				continue
			}
			if verbose && strings.TrimSpace(out) != "" {
				fmt.Print(out)
			}
			after, _ := runGit("-C", target, "rev-parse", "HEAD")
			if strings.TrimSpace(before) != strings.TrimSpace(after) {
				updated++
				fmt.Println("Updated", repo.name)
			} else {
				unchanged++
			}
		}
	}

	if len(failed) > 0 {
		fmt.Println()
		return fmt.Errorf("failed to sync %d repo(s): %s", len(failed), strings.Join(failed, ", "))
	}
	fmt.Println()
	printGreen(fmt.Sprintf("Git repos synced in %s: %d cloned, %d updated, %d unchanged", dir, cloned, updated, unchanged))
	return nil
}

// Check reports missing repos and clean unlisted repos that cleanup would
// remove. Remote updates are only known during Sync.
func (b *GitBundler) Check(bundleFile string) error {
	repos, err := parseGitfile(bundleFile)
	if err != nil {
		return err
	}
	dir := expandPath(b.dir)
	desired := make(map[string]bool, len(repos))
	for _, repo := range repos {
		desired[repo.name] = true
		if !isGitRepo(filepath.Join(dir, repo.name)) {
			fmt.Printf("clone  %s (%s)\n", repo.name, repo.url)
		}
	}

	pending := 0
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if desired[name] {
				continue
			}
			target := filepath.Join(dir, name)
			if !isGitRepo(target) {
				continue
			}
			if ok, reason := canRemoveRepo(target); ok {
				fmt.Printf("remove %s\n", name)
				pending++
			} else {
				fmt.Printf("keep   %s (%s)\n", name, reason)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read repos dir %s: %w", dir, err)
	}

	for _, repo := range repos {
		if !isGitRepo(filepath.Join(dir, repo.name)) {
			pending++
		}
	}
	if pending == 0 {
		printGreen("Everything is in sync")
		return nil
	}
	printYellow(fmt.Sprintf("%d change(s) needed", pending))
	return fmt.Errorf("changes needed")
}

// Cleanup removes git repos in the repos directory that the Gitfile does not
// list. Repos with uncommitted changes or unpushed commits are kept.
func (b *GitBundler) Cleanup(bundleFile string, verbose bool, _ bool) error {
	repos, err := parseGitfile(bundleFile)
	if err != nil {
		return err
	}
	dir := expandPath(b.dir)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		printGreen("Nothing to clean up")
		return nil
	}
	if err != nil {
		return fmt.Errorf("read repos dir %s: %w", dir, err)
	}

	desired := make(map[string]bool, len(repos))
	for _, repo := range repos {
		desired[repo.name] = true
	}

	removed := 0
	for _, e := range entries {
		name := e.Name()
		if desired[name] {
			continue
		}
		target := filepath.Join(dir, name)
		if !isGitRepo(target) {
			if verbose {
				fmt.Printf("Skipping %s (not a git repository)\n", name)
			}
			continue
		}
		if ok, reason := canRemoveRepo(target); !ok {
			printYellow(fmt.Sprintf("Keeping %s: %s", name, reason))
			continue
		}
		fmt.Println("Removing", name)
		if err := os.RemoveAll(target); err != nil {
			printRed(fmt.Sprintf("  Warning: failed to remove %s: %v", name, err))
			continue
		}
		removed++
	}
	if removed == 0 {
		printGreen("Nothing to clean up")
	} else {
		fmt.Println()
		printGreen(fmt.Sprintf("Cleanup done! removed %d repo(s)", removed))
	}
	return nil
}

func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// canRemoveRepo reports whether a repo is safe to delete: no uncommitted or
// untracked changes and no commits that are not pushed to its upstream.
func canRemoveRepo(dir string) (bool, string) {
	status, err := runGit("-C", dir, "status", "--porcelain")
	if err != nil {
		return false, "could not read git status"
	}
	if strings.TrimSpace(status) != "" {
		return false, "uncommitted changes"
	}
	if _, err := runGit("-C", dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err != nil {
		return false, "no upstream branch to confirm changes are pushed"
	}
	ahead, err := runGit("-C", dir, "rev-list", "--count", "@{u}..HEAD")
	if err != nil {
		return false, "could not check unpushed commits"
	}
	n, _ := strconv.Atoi(strings.TrimSpace(ahead))
	if n > 0 {
		return false, fmt.Sprintf("%d unpushed commit(s)", n)
	}
	return true, ""
}

// canonicalGitRemote reduces HTTPS, SSH and scp-style remotes for the same
// repository to one comparable string.
func canonicalGitRemote(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			path := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
			return strings.ToLower(u.Hostname()) + "/" + path
		}
	}
	if isSCPStyle(s) {
		hostPart, path, _ := strings.Cut(s, ":")
		if at := strings.LastIndex(hostPart, "@"); at >= 0 {
			hostPart = hostPart[at+1:]
		}
		return strings.ToLower(hostPart) + "/" + strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	}
	return filepath.Clean(s)
}

func runGit(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return msg, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return msg, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
