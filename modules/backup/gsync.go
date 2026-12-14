package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/storage"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	pkgconfig "github.com/yurifrl/cly/pkg/config"
	"github.com/yurifrl/cly/pkg/style"
)

var gsyncJobs int

// perFolderWorkers is how many files a single folder uploads concurrently.
const perFolderWorkers = 8

// mtimeKey matches the metadata key gsutil uses, so objects previously synced
// by gsutil rsync are recognized as up-to-date instead of re-uploaded.
const mtimeKey = "goog-reserved-file-mtime"

// RegisterGsync adds the visual, parallel-per-folder sync command.
func RegisterGsync(parent *cobra.Command) {
	cmd := &cobra.Command{
		Use:     "gsync [target]",
		Aliases: []string{"gs"},
		Short:   "Visually sync each source folder to GCS in parallel (native Go, no gsutil)",
		Long: "Syncs every top-level folder under one or more configured source dirs to GCS in parallel using " +
			"the Google Cloud Storage SDK, with a live TUI on a terminal. With no target it syncs the " +
			"workdir backup (modules.backup.source_dir / gcs_bucket); pass a named target from " +
			"modules.backup.targets to sync elsewhere, e.g. `cly gsync sessions`. A target lists any number " +
			"of {source_dir, prefix} sources, each uploaded under its prefix. `cly gsync targets` lists every " +
			"configured target with its bucket and sources. Without a terminal " +
			"(scheduled or piped) it runs headless, prints a one-line summary, and exits non-zero on upload errors. " +
			"Use `cly gsync status` for run history.",
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return completeGsyncTargets(toComplete)
		},
		RunE: runGsync,
	}
	cmd.Flags().IntVarP(&gsyncJobs, "jobs", "j", 4, "Number of folders to sync in parallel")
	parent.AddCommand(cmd)
	RegisterGsyncStatus(cmd)
	RegisterGsyncTargets(cmd)
}

// syncSource is one local directory synced into the target bucket under an
// optional object-path prefix ("" = bucket root).
type syncSource struct {
	dir    string
	prefix string
}

// sourcePlan is one resolved source with its discovered top-level folders.
type sourcePlan struct {
	src     syncSource
	folders []string
	loose   []string
}

// objectName joins an optional object-path prefix with a source-relative path.
func objectName(prefix, rel string) string {
	if prefix == "" {
		return rel
	}
	return prefix + "/" + rel
}

// displayFolderName qualifies a folder name with its source prefix so two
// sources with same-named folders stay distinguishable in the TUI/report.
func displayFolderName(prefix, folder string) string {
	if prefix == "" {
		return folder
	}
	return prefix + "/" + folder
}

// resolveSyncTarget maps an optional positional target name to its configured
// bucket + sources. With no target it returns the classic workdir backup
// (modules.backup.source_dir / gcs_bucket, bucket root). Named targets come
// from modules.backup.targets.<name>: either a list of {source_dir, prefix}
// under `sources`, or the legacy single `source_dir` (bucket root).
func resolveSyncTarget(args []string) (target, bucket string, sources []syncSource, err error) {
	if len(args) == 0 {
		return "workdir", getBucket(), []syncSource{{dir: getWorkdir()}}, nil
	}
	target = args[0]
	if target == "" || strings.ContainsAny(target, "./\\") {
		return "", "", nil, fmt.Errorf("invalid sync target %q", target)
	}
	prefix := "modules.backup.targets." + target + "."
	bucket = pkgconfig.GetString(prefix + "gcs_bucket")
	sources = targetSources(target)
	if len(sources) == 0 {
		if dir := pkgconfig.GetString(prefix + "source_dir"); dir != "" {
			sources = []syncSource{{dir: dir}}
		}
	}
	if bucket == "" || len(sources) == 0 {
		return "", "", nil, fmt.Errorf("sync target %q is not configured; add it to ~/.config/cly/config.yaml:\n\n%s", target, targetConfigExample)
	}
	return target, bucket, sources, nil
}

// targetSources reads modules.backup.targets.<name>.sources, a list of
// {source_dir, prefix} maps. Returns nil when absent or malformed.
func targetSources(name string) []syncSource {
	c := pkgconfig.Get()
	mods := c.Modules["backup"]
	if mods == nil {
		return nil
	}
	targets, _ := mods["targets"].(map[string]interface{})
	if targets == nil {
		return nil
	}
	t, _ := targets[name].(map[string]interface{})
	if t == nil {
		return nil
	}
	raw, _ := t["sources"].([]interface{})
	var out []syncSource
	for _, e := range raw {
		m, ok := e.(map[string]interface{})
		if !ok {
			continue
		}
		dir, _ := m["source_dir"].(string)
		prefix, _ := m["prefix"].(string)
		if dir == "" {
			continue
		}
		out = append(out, syncSource{dir: pkgconfig.ExpandPath(dir), prefix: prefix})
	}
	return out
}

// targetNames returns every configured target name under
// modules.backup.targets, sorted. Used by help, completion, and `gsync targets`.
func targetNames() []string {
	c := pkgconfig.Get()
	mods := c.Modules["backup"]
	if mods == nil {
		return nil
	}
	targets, _ := mods["targets"].(map[string]interface{})
	out := make([]string, 0, len(targets))
	for name, t := range targets {
		if _, ok := t.(map[string]interface{}); ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// completeGsyncTargets is the positional completion for gsync and its
// subcommands: "workdir" plus every configured target, prefix-filtered.
func completeGsyncTargets(toComplete string) ([]string, cobra.ShellCompDirective) {
	var matches []string
	for _, name := range append([]string{"workdir"}, targetNames()...) {
		if strings.HasPrefix(name, toComplete) {
			matches = append(matches, name)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}

// targetConfigExample shows the config.yaml schema for defining targets.
// Shared by the unconfigured-target error and `gsync targets` when empty.
const targetConfigExample = `modules:
  backup:
    targets:
      my-target:
        gcs_bucket: your-bucket-name
        sources:
          - source_dir: /path/to/dir
            prefix: name`

// RegisterGsyncTargets adds `cly gsync targets`, the discovery surface for
// configured sync targets: bucket, sources with prefixes, and last-run outcome.
func RegisterGsyncTargets(gsyncCmd *cobra.Command) {
	c := &cobra.Command{
		Use:   "targets",
		Short: "List configured sync targets and their sources",
		Long: "Lists every configured gsync target: the implicit workdir backup plus each " +
			"modules.backup.targets entry, with its bucket, source dirs and object prefixes, " +
			"and the outcome of the last run. This is the discovery surface for `cly gsync <target>`.",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE:              runGsyncTargets,
	}
	c.Flags().Bool("json", false, "Emit JSON instead of a table")
	gsyncCmd.AddCommand(c)
}

// gsyncSourceDoc is one source row in `gsync targets` output.
type gsyncSourceDoc struct {
	Dir    string `json:"dir"`
	Prefix string `json:"prefix,omitempty"`
}

// gsyncTargetDoc is one target row in `gsync targets` output.
type gsyncTargetDoc struct {
	Name    string           `json:"name"`
	Bucket  string           `json:"bucket"`
	Sources []gsyncSourceDoc `json:"sources"`
	LastRun *historyEntry    `json:"last_run,omitempty"`
}

func runGsyncTargets(cmd *cobra.Command, args []string) error {
	asJSON, _ := cmd.Flags().GetBool("json")

	history, _ := readHistory()
	last := lastRunPerTarget(history)

	targets := []gsyncTargetDoc{workdirTargetDoc(last["workdir"])}
	for _, name := range targetNames() {
		e := last[name]
		t := gsyncTargetDoc{
			Name:   name,
			Bucket: pkgconfig.GetString("modules.backup.targets." + name + ".gcs_bucket"),
			LastRun: &e,
		}
		for _, src := range targetSources(name) {
			t.Sources = append(t.Sources, gsyncSourceDoc{Dir: src.dir, Prefix: src.prefix})
		}
		// Legacy single source_dir (bucket root) targets.
		if len(t.Sources) == 0 {
			if dir := pkgconfig.GetString("modules.backup.targets." + name + ".source_dir"); dir != "" {
				t.Sources = []gsyncSourceDoc{{Dir: pkgconfig.ExpandPath(dir)}}
			}
		}
		targets = append(targets, t)
	}

	if asJSON {
		out, err := json.MarshalIndent(targets, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}

	// Only the workdir is configured: nothing under modules.backup.targets yet.
	if len(targets) == 1 {
		fmt.Println(style.YellowStyle.Render("no named targets configured; add them to ~/.config/cly/config.yaml:\n"))
		fmt.Println(targetConfigExample)
		return nil
	}

	fmt.Println(style.TitleStyle.Render(fmt.Sprintf("gsync targets (%d configured)", len(targets))))
	for _, t := range targets {
		icon := " "
		if t.LastRun != nil {
			if t.LastRun.Errors > 0 {
				icon = style.RedStyle.Render("✗")
			} else {
				icon = style.GreenStyle.Render("✓")
			}
		}
		fmt.Printf(" %s %-12s bucket %-24s last run %s\n", icon, t.Name, t.Bucket, lastRunAgo(t.LastRun))
		for _, src := range t.Sources {
			if src.Prefix == "" {
				fmt.Printf("   %s → (bucket root)\n", src.Dir)
			} else {
				fmt.Printf("   %s → %s\n", src.Dir, src.Prefix)
			}
		}
	}
	return nil
}

// workdirTargetDoc assembles the implicit workdir backup row.
func workdirTargetDoc(e historyEntry) gsyncTargetDoc {
	last := &e
	return gsyncTargetDoc{
		Name:    "workdir",
		Bucket:  getBucket(),
		Sources: []gsyncSourceDoc{{Dir: getWorkdir()}},
		LastRun: last,
	}
}

// lastRunAgo renders "3h ago" for a run entry, or "never" when nil.
func lastRunAgo(e *historyEntry) string {
	if e == nil || e.Time.IsZero() {
		return "never"
	}
	return time.Since(e.Time).Round(time.Second).String() + " ago"
}

func runGsync(cmd *cobra.Command, args []string) error {
	target, bucket, sources, err := resolveSyncTarget(args)
	if err != nil {
		return err
	}
	if bucket == "" {
		return fmt.Errorf("GCS bucket not configured. Set it in your config.yaml :\n\nmodules:\n  backup:\n    gcs_bucket: your-bucket-name")
	}

	plans, skipped, err := planSources(sources)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		fmt.Println(style.YellowStyle.Render("⚠️  Skipping " + s))
	}
	folderCount := 0
	for _, p := range plans {
		folderCount += len(p.folders)
	}
	if gsyncJobs < 1 {
		gsyncJobs = 1
	}

	// Full TUI on a terminal; headless (scheduled/piped) runs without a renderer
	// or input, quits as soon as the sync finishes, and reports via exit code.
	headless := !isatty.IsTerminal(os.Stdout.Fd())

	ctx := context.Background()
	if !hasADC() {
		// No one is there to finish a browser login in a scheduled run.
		if headless {
			return fmt.Errorf("no application-default credentials: run `gcloud auth application-default login` once in a terminal")
		}
		fmt.Println(style.YellowStyle.Render("⚠️  No application-default credentials found. Launching login..."))
		if err := adcLogin(); err != nil {
			return fmt.Errorf("application-default login failed: %w", err)
		}
	}
	client, err := storage.NewClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create storage client: %w", err)
	}
	defer client.Close()

	account := adcAccount()

	mode := "interactive"
	if headless {
		mode = "headless"
	}
	m := newGsyncModel(bucket, account, target, plans)
	var opts []tea.ProgramOption
	if headless {
		opts = append(opts, tea.WithInput(nil), tea.WithoutRenderer())
	}
	p := tea.NewProgram(m, opts...)
	start := time.Now()
	summary := &syncSummary{target: target, folders: folderCount}
	go orchestrate(ctx, p, client, bucket, plans, gsyncJobs, headless, summary)
	_, runErr := p.Run()
	summary.seconds = time.Since(start).Seconds()
	appendHistory(historyEntry{
		Time: time.Now(), Target: target, Bucket: bucket,
		Sources: len(sources), Folders: summary.folders,
		Uploaded: summary.uploaded, Skipped: summary.skipped, Errors: summary.errors,
		Seconds: summary.seconds, Mode: mode,
	})
	if runErr != nil {
		return runErr
	}
	if headless {
		fmt.Printf("gsync %s -> gs://%s: %d source(s), %d folder(s): %d uploaded, %d skipped, %d errors; report: %s\n",
			target, bucket, len(sources), summary.folders, summary.uploaded, summary.skipped, summary.errors, summary.reportPath)
		if summary.errors > 0 {
			return fmt.Errorf("%d file(s) failed to upload; see %s", summary.errors, summary.reportPath)
		}
	}
	return nil
}

// planSources lists every source up front, before any upload. A single
// source must exist and have folders. In a multi-source target a source that
// is missing or empty is skipped (reported in `skipped`): one machine may not
// use every tool a target backs up, e.g. no pi sessions on a laptop. The run
// fails only when no source has anything to sync.
func planSources(sources []syncSource) (plans []sourcePlan, skipped []string, err error) {
	for _, src := range sources {
		folders, loose, lerr := listWorkdirFolders(src.dir)
		if len(sources) == 1 {
			if lerr != nil {
				return nil, nil, lerr
			}
			if len(folders) == 0 {
				return nil, nil, fmt.Errorf("no folders found under %s", src.dir)
			}
		}
		switch {
		case errors.Is(lerr, fs.ErrNotExist):
			skipped = append(skipped, src.dir+" (does not exist)")
			continue
		case lerr != nil:
			return nil, nil, lerr
		case len(folders) == 0:
			skipped = append(skipped, src.dir+" (no folders)")
			continue
		}
		plans = append(plans, sourcePlan{src: src, folders: folders, loose: loose})
	}
	if len(plans) == 0 {
		return nil, skipped, fmt.Errorf("no folders found in any source: %s", strings.Join(skipped, ", "))
	}
	return plans, skipped, nil
}

func listWorkdirFolders(workdir string) (folders []string, looseFiles []string, err error) {
	entries, err := os.ReadDir(workdir)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read %s: %w", workdir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if e.IsDir() {
			folders = append(folders, e.Name())
		} else {
			looseFiles = append(looseFiles, e.Name())
		}
	}
	sort.Strings(folders)
	return folders, looseFiles, nil
}

// gsyncIgnorePath is the user-editable, gitignore-style ignore file for gsync.
func gsyncIgnorePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config/cly/gsyncignore")
}

// readGsyncIgnore returns the glob patterns from ~/.config/cly/gsyncignore,
// falling back to the built-in defaults when the file is missing or empty.
// Blank lines and lines starting with # are ignored.
func readGsyncIgnore() []string {
	data, err := os.ReadFile(gsyncIgnorePath())
	if err != nil {
		return defaultIgnoreGlobs()
	}
	var globs []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		globs = append(globs, line)
	}
	if len(globs) == 0 {
		return defaultIgnoreGlobs()
	}
	return globs
}

// ignoreRegexp compiles the ignore globs into a single matcher applied to
// each path relative to the source dir.
func ignoreRegexp() *regexp.Regexp {
	globs := readGsyncIgnore()
	frags := make([]string, 0, len(globs))
	for _, g := range globs {
		frags = append(frags, globToRegex(g))
	}
	return regexp.MustCompile(strings.Join(frags, "|"))
}

// globToRegex converts one gitignore-style glob into a regex fragment.
// Semantics: `*`=any run except /, `**`=any run, `?`=one non-/ char,
// trailing `/`=directory (matches it and everything under it), leading `/`
// anchors to the source root, otherwise the pattern matches at any depth.
func globToRegex(g string) string {
	dirOnly := strings.HasSuffix(g, "/")
	g = strings.TrimSuffix(g, "/")
	anchored := strings.HasPrefix(g, "/")
	g = strings.TrimPrefix(g, "/")

	var b strings.Builder
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '[', ']', '{', '}', '^', '$', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}

	prefix := "(^|/)"
	if anchored {
		prefix = "^"
	}
	suffix := "(/|$)"
	if dirOnly {
		suffix = "/"
	}
	return prefix + b.String() + suffix
}

// defaultIgnoreGlobs is the built-in ignore set used when gsyncignore is absent.
func defaultIgnoreGlobs() []string {
	return []string{
		"node_modules/", "__pycache__/", "*.pyc", "*.pyo", "*.pyd",
		".DS_Store", "._.DS_Store", ".terraform/", ".terragrunt-cache/",
		".vscode/", ".idea/", ".npm/", ".yarn/",
		"venv/", ".venv/", "env/", ".env/", ".direnv/",
		"dist/", "build/", "target/", "bin/", "obj/", "out/",
		"*.bak", "*.bkp", "*.log", "*.tmp", "*.temp", "tmp/", "temp/",
		"*.swp", "*.swo", "*.swn", "*~", ".#*",
		".cache/", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/",
		"coverage/", ".coverage", "htmlcov/", ".tox/", ".eggs/", "*.egg-info/",
		"*.class", "*.o", "*.so", "*.dylib", "*.dll", "*.exe",
	}
}

// ---- credentials -----------------------------------------------------------

func hasADC() bool {
	if os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") != "" {
		return true
	}
	home, _ := os.UserHomeDir()
	_, err := os.Stat(filepath.Join(home, ".config/gcloud/application_default_credentials.json"))
	return err == nil
}

func adcLogin() error {
	c := exec.Command("gcloud", "auth", "application-default", "login")
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func adcAccount() string {
	out, err := exec.Command("gcloud", "config", "get-value", "account").Output()
	if err != nil {
		return "application-default credentials"
	}
	return strings.TrimSpace(string(out))
}

// ---- messages --------------------------------------------------------------

type folderStartMsg int
type folderTotalMsg struct {
	idx   int
	total int
}
type folderLineMsg struct {
	idx  int
	op   operationType
	file string // relative path, only for uploads
	size int64  // bytes, only for uploads
}
type folderDoneMsg struct {
	idx int
	err bool
}
type allDoneMsg struct {
	reportPath string
	quit       bool // headless mode: exit the program as soon as the sync completes
}

type folderResult struct {
	name     string
	uploaded int
	skipped  int
	errors   int
	hadErr   bool
	errLines []string
}

// syncSummary is the machine-readable outcome of one gsync run, filled by
// orchestrate and consumed by runGsync for the headless summary + exit code.
type syncSummary struct {
	target     string
	folders    int
	uploaded   int
	skipped    int
	errors     int
	reportPath string
	seconds    float64
}

func summarize(results []folderResult, reportPath string) syncSummary {
	s := syncSummary{folders: len(results), reportPath: reportPath}
	for _, r := range results {
		s.uploaded += r.uploaded
		s.skipped += r.skipped
		s.errors += r.errors
	}
	return s
}

// ---- orchestration ---------------------------------------------------------

// folderJob is one (source, folder) unit of work with its display name.
type folderJob struct {
	src     syncSource
	folder  string
	display string
}

func orchestrate(ctx context.Context, p *tea.Program, client *storage.Client, bucket string, plans []sourcePlan, jobs int, quitWhenDone bool, summary *syncSummary) {
	re := ignoreRegexp()
	bkt := client.Bucket(bucket)
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup

	// Flatten (source, folder) pairs so results index cleanly.
	var jobsList []folderJob
	var looseAll []string
	for _, plan := range plans {
		looseAll = append(looseAll, plan.loose...)
		for _, folder := range plan.folders {
			jobsList = append(jobsList, folderJob{src: plan.src, folder: folder, display: displayFolderName(plan.src.prefix, folder)})
		}
	}
	results := make([]folderResult, len(jobsList))

	for i, job := range jobsList {
		wg.Add(1)
		go func(idx int, job folderJob) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			p.Send(folderStartMsg(idx))
			res := syncFolder(ctx, p, idx, bkt, job.src.dir, job.folder, re, job.src.prefix)
			res.name = job.display
			results[idx] = res
			p.Send(folderDoneMsg{idx: idx, err: res.hadErr})
		}(i, job)
	}

	wg.Wait()
	reportPath := writeReport(bucket, jobsList, looseAll, results, summary)
	if summary != nil {
		tot := summarize(results, reportPath)
		tot.target = summary.target
		tot.folders = summary.folders
		tot.seconds = summary.seconds
		*summary = tot
	}
	p.Send(allDoneMsg{reportPath: reportPath, quit: quitWhenDone})
}

type uploadJob struct {
	path string      // absolute local path
	rel  string      // path relative to workdir (== object name, e.g. "cly/main.go")
	info fs.FileInfo // local stat
}

// syncFolder walks one top-level folder, applies exclusions, then uploads
// changed files to GCS using a small worker pool. Objects are written under
// the source's prefix (bucket root when empty).
func syncFolder(ctx context.Context, p *tea.Program, idx int, bkt *storage.BucketHandle, workdir, folder string, re *regexp.Regexp, prefix string) folderResult {
	res := folderResult{}
	src := filepath.Join(workdir, folder)

	var jobsList []uploadJob
	var symlinkSkips int
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		rel, rerr := filepath.Rel(workdir, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if re.MatchString(rel + "/") {
				return filepath.SkipDir // don't descend into excluded dirs (e.g. node_modules)
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			symlinkSkips++ // match gsutil -e: symlinks are skipped
			return nil
		}
		if re.MatchString(rel) {
			return nil // excluded file
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		jobsList = append(jobsList, uploadJob{path: path, rel: rel, info: info})
		return nil
	})

	res.skipped = symlinkSkips
	p.Send(folderTotalMsg{idx: idx, total: len(jobsList)})

	var mu sync.Mutex
	wsem := make(chan struct{}, perFolderWorkers)
	var wg sync.WaitGroup
	for _, j := range jobsList {
		wg.Add(1)
		go func(j uploadJob) {
			defer wg.Done()
			wsem <- struct{}{}
			defer func() { <-wsem }()

			obj := bkt.Object(objectName(prefix, j.rel))
			display := strings.TrimPrefix(j.rel, folder+"/")

			if !needsUpload(ctx, obj, j.info) {
				mu.Lock()
				res.skipped++
				mu.Unlock()
				p.Send(folderLineMsg{idx: idx, op: opSkipped})
				return
			}
			if err := uploadFile(ctx, obj, j.path, j.info); err != nil {
				mu.Lock()
				res.errors++
				res.hadErr = true
				if len(res.errLines) < 20 {
					res.errLines = append(res.errLines, fmt.Sprintf("%s: %v", j.rel, err))
				}
				mu.Unlock()
				p.Send(folderLineMsg{idx: idx, op: opError})
				return
			}
			mu.Lock()
			res.uploaded++
			mu.Unlock()
			p.Send(folderLineMsg{idx: idx, op: opUpload, file: display, size: j.info.Size()})
		}(j)
	}
	wg.Wait()
	return res
}

// needsUpload reports whether the local file differs from the stored object,
// comparing size and mtime (rsync-style; interops with gsutil's mtime key).
func needsUpload(ctx context.Context, obj *storage.ObjectHandle, info fs.FileInfo) bool {
	attrs, err := obj.Attrs(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return true
	}
	if err != nil {
		return true // on any lookup error, attempt the upload
	}
	if attrs.Size != info.Size() {
		return true
	}
	if m := attrs.Metadata[mtimeKey]; m != "" {
		if sec, e := strconv.ParseInt(m, 10, 64); e == nil {
			return sec != info.ModTime().Unix()
		}
	}
	return false // same size, no usable mtime -> treat as up-to-date
}

func uploadFile(ctx context.Context, obj *storage.ObjectHandle, path string, info fs.FileInfo) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	w := obj.NewWriter(ctx)
	w.Metadata = map[string]string{mtimeKey: strconv.FormatInt(info.ModTime().Unix(), 10)}
	if _, err := io.Copy(w, f); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

// ---- model -----------------------------------------------------------------

type folderState struct {
	name     string
	status   int
	total    int
	uploaded int
	skipped  int
	errors   int
	current  []string
}

const (
	stPending = iota
	stSyncing
	stDone
	stErrored
)

type gsyncModel struct {
	bucket       string
	account      string
	target       string
	sourcesLabel string
	folders      []*folderState
	looseFiles   []string
	spinner    spinner.Model
	progress   progress.Model
	viewport   viewport.Model
	ready      bool
	width      int
	startedAt  time.Time
	finished   bool
	reportPath string

	totalUp   int
	totalSkip int
	totalErr  int

	recentDone []string // completed file paths (folder-prefixed), newest appended last
	totalBytes int64

	mode           int // modeSync | modeReport
	reportMD       string
	reportRendered string
	reportWidth    int
}

const (
	modeSync = iota
	modeReport
)

// GCS US pricing (approx, USD): Class A (uploads) and Class B (metadata reads).
const (
	costClassA    = 0.005 / 1000  // per operation
	costClassB    = 0.0004 / 1000 // per operation
	costStorageGB = 0.02          // per GB-month
)

var (
	gsHeader  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	gsLabel   = lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Bold(true)
	gsName    = lipgloss.NewStyle().Foreground(lipgloss.Color("15"))
	gsNameDim = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	gsFile    = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	gsUpArrow = lipgloss.NewStyle().Foreground(lipgloss.Color("33"))
)

func newGsyncModel(bucket, account, target string, plans []sourcePlan) gsyncModel {
	var dirs []string
	var fs []*folderState
	for _, plan := range plans {
		dirs = append(dirs, plan.src.dir)
		for _, n := range plan.folders {
			fs = append(fs, &folderState{name: displayFolderName(plan.src.prefix, n)})
		}
	}
	sp := spinner.New()
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
	pr := progress.New(progress.WithDefaultBlend(), progress.WithWidth(30), progress.WithoutPercentage())
	return gsyncModel{
		bucket:       bucket,
		account:      account,
		target:       target,
		sourcesLabel: strings.Join(dirs, " + "),
		folders:      fs,
		spinner:      sp,
		progress:     pr,
		startedAt:    time.Now(),
	}
}

func (m gsyncModel) Init() tea.Cmd { return m.spinner.Tick }

func (m gsyncModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "tab", "r", "s", "left", "right":
			if m.reportMD != "" {
				if msg.String() == "s" {
					m.mode = modeSync
				} else if msg.String() == "r" {
					m.mode = modeReport
				} else {
					m.mode = 1 - m.mode
				}
				m.refreshViewport()
				m.viewport.GotoTop()
				return m, nil
			}
		case "esc":
			return m, tea.Quit
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		vpHeight := msg.Height - m.chromeHeight()
		if vpHeight < 3 {
			vpHeight = 3
		}
		if !m.ready {
			m.viewport = viewport.New(viewport.WithWidth(msg.Width), viewport.WithHeight(vpHeight))
			m.ready = true
		} else {
			m.viewport.SetWidth(msg.Width)
			m.viewport.SetHeight(vpHeight)
		}
		m.progress.SetWidth(min(40, msg.Width-30))
		m.refreshViewport()
	case spinner.TickMsg:
		if m.finished {
			return m, nil // stop the tick loop once done
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		m.refreshViewport()
		return m, cmd
	case folderStartMsg:
		m.folders[int(msg)].status = stSyncing
		m.refreshViewport()
	case folderTotalMsg:
		m.folders[msg.idx].total = msg.total
		m.refreshViewport()
	case folderLineMsg:
		f := m.folders[msg.idx]
		switch msg.op {
		case opUpload:
			f.uploaded++
			m.totalUp++
			m.totalBytes += msg.size
			if msg.file != "" {
				f.current = append(f.current, msg.file)
				if len(f.current) > 3 {
					f.current = f.current[len(f.current)-3:]
				}
				m.recentDone = append(m.recentDone, f.name+"/"+msg.file)
				if len(m.recentDone) > 300 {
					m.recentDone = m.recentDone[len(m.recentDone)-300:]
				}
			}
		case opSkipped:
			f.skipped++
			m.totalSkip++
		case opError:
			f.errors++
			m.totalErr++
		}
		m.refreshViewport()
	case folderDoneMsg:
		f := m.folders[msg.idx]
		f.current = nil
		if msg.err || f.errors > 0 {
			f.status = stErrored
		} else {
			f.status = stDone
		}
		m.refreshViewport()
	case allDoneMsg:
		m.finished = true
		m.reportPath = msg.reportPath
		if data, err := os.ReadFile(msg.reportPath); err == nil {
			m.reportMD = string(data)
		}
		m.refreshViewport()
		if msg.quit {
			return m, tea.Quit
		}
		return m, nil
	}

	if m.ready {
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m gsyncModel) chromeHeight() int { return 6 }

func (m *gsyncModel) refreshViewport() {
	if !m.ready {
		return
	}
	if m.mode == modeReport && m.reportMD != "" {
		w := m.viewport.Width()
		if m.reportRendered == "" || m.reportWidth != w {
			m.reportRendered = renderMarkdown(m.reportMD, w)
			m.reportWidth = w
		}
		m.viewport.SetContent(m.reportRendered)
		return
	}
	m.viewport.SetContent(m.bodyContent())
}

func renderMarkdown(md string, width int) string {
	if width < 20 {
		width = 20
	}
	r, err := glamour.NewTermRenderer(glamour.WithEnvironmentConfig(), glamour.WithWordWrap(width-2))
	if err != nil {
		return md
	}
	out, err := r.Render(md)
	if err != nil {
		return md
	}
	return out
}

func (m gsyncModel) doneCount() int {
	n := 0
	for _, f := range m.folders {
		if f.status == stDone || f.status == stErrored {
			n++
		}
	}
	return n
}

func (m gsyncModel) bodyContent() string {
	var b strings.Builder

	var active, done []*folderState
	for _, f := range m.folders {
		switch f.status {
		case stSyncing:
			active = append(active, f)
		case stDone, stErrored:
			done = append(done, f)
		}
	}
	pending := len(m.folders) - len(active) - len(done)

	b.WriteString(gsLabel.Render("SYNCING") + "\n")
	if len(active) == 0 && pending > 0 {
		b.WriteString(gsNameDim.Render(fmt.Sprintf("  %d folder(s) queued…", pending)) + "\n")
	}
	for _, f := range active {
		prog := ""
		if f.total > 0 {
			prog = gsNameDim.Render(fmt.Sprintf("[%d/%d]", f.uploaded+f.skipped, f.total)) + " "
		} else {
			prog = gsNameDim.Render("[scanning…]") + " "
		}
		fmt.Fprintf(&b, "  %s %s  %s%s\n",
			m.spinner.View(),
			gsName.Render(f.name+"/"),
			prog,
			counts(f))
		for _, cf := range f.current {
			fmt.Fprintf(&b, "      %s %s\n", gsUpArrow.Render("↑"), gsFile.Render(truncate(f.name+"/"+cf, m.width-8)))
		}
	}
	if pending > 0 && len(active) > 0 {
		b.WriteString(gsNameDim.Render(fmt.Sprintf("  + %d queued", pending)) + "\n")
	}

	b.WriteString("\n" + gsLabel.Render("DONE") + "\n")
	if len(done) == 0 && len(m.recentDone) == 0 {
		b.WriteString(gsNameDim.Render("  (nothing finished yet)") + "\n")
	}
	for _, f := range done {
		icon := style.GreenStyle.Render("✓")
		if f.status == stErrored {
			icon = style.RedStyle.Render("✗")
		}
		fmt.Fprintf(&b, "  %s %s  %s\n", icon, gsNameDim.Render(f.name+"/"), counts(f))
	}
	// live stream of completed files, newest first
	for i := len(m.recentDone) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "  %s %s\n", style.GreenStyle.Render("↑"), gsFile.Render(truncate(m.recentDone[i], m.width-4)))
	}
	return b.String()
}

func counts(f *folderState) string {
	parts := []string{style.BlueStyle.Render(fmt.Sprintf("%d↑", f.uploaded))}
	if f.skipped > 0 {
		parts = append(parts, style.YellowStyle.Render(fmt.Sprintf("%d⏭", f.skipped)))
	}
	if f.errors > 0 {
		parts = append(parts, style.RedStyle.Render(fmt.Sprintf("%d✗", f.errors)))
	}
	return strings.Join(parts, "  ")
}

func (m gsyncModel) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if !m.ready {
		v.SetContent("\n  Initializing gsync…")
		return v
	}

	title := gsHeader.Render("gsync")
	head := fmt.Sprintf("%s %s  %s → gs://%s\n%s %s",
		title,
		gsName.Render(m.target),
		gsNameDim.Render(m.sourcesLabel),
		m.bucket,
		style.GreenStyle.Render("✓"),
		gsNameDim.Render(m.account))

	totalFolders := len(m.folders)
	discovered, processed := 0, m.totalUp+m.totalSkip+m.totalErr
	for _, f := range m.folders {
		discovered += f.total
	}
	pct := 0.0
	if discovered > 0 {
		pct = float64(processed) / float64(discovered)
		if pct > 1 {
			pct = 1
		}
	}
	phase := m.spinner.View() + " syncing"
	if m.finished {
		phase = style.GreenStyle.Render("✓ done")
	}
	bar := fmt.Sprintf("%s  %s  %s  %s  %s",
		phase,
		m.progress.ViewAs(pct),
		gsNameDim.Render(fmt.Sprintf("%d/%d files", processed, discovered)),
		gsNameDim.Render(fmt.Sprintf("%d/%d folders", m.doneCount(), totalFolders)),
		gsNameDim.Render(elapsed(m.startedAt)))

	classA := m.totalUp
	classB := processed // one Attrs lookup per processed file
	opCost := float64(classA)*costClassA + float64(classB)*costClassB
	uploadedGB := float64(m.totalBytes) / (1 << 30)
	costLine := gsNameDim.Render(fmt.Sprintf("%s up · ~$%.4f ops · +$%.4f/mo storage",
		humanBytes(m.totalBytes), opCost, uploadedGB*costStorageGB))

	tabs := m.renderTabs()

	foot := gsNameDim.Render("↑↓/mouse scroll · q quit")
	if m.finished && m.reportPath != "" {
		foot = gsNameDim.Render("tab report · ↑↓ scroll · q quit · " + m.reportPath)
	} else {
		foot += gsNameDim.Render(fmt.Sprintf("   ·   %d↑ %d⏭ %d✗", m.totalUp, m.totalSkip, m.totalErr))
	}

	v.SetContent(head + "\n" + bar + "\n" + tabs + "\n" + m.viewport.View() + "\n" + costLine + "\n" + foot)
	return v
}

func (m gsyncModel) renderTabs() string {
	active := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	inactive := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	syncTab, repTab := inactive.Render("Sync"), inactive.Render("Report")
	if m.mode == modeSync {
		syncTab = active.Render("Sync")
	}
	if m.reportMD == "" {
		repTab = inactive.Render("Report (pending)")
	} else if m.mode == modeReport {
		repTab = active.Render("Report")
	}
	return syncTab + inactive.Render("  │  ") + repTab
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func elapsed(start time.Time) string {
	return time.Since(start).Round(time.Second).String()
}

func truncate(s string, max int) string {
	if max < 4 || len(s) <= max {
		return s
	}
	return "…" + s[len(s)-(max-1):]
}

// ---- report ----------------------------------------------------------------

func writeReport(bucket string, jobs []folderJob, looseFiles []string, results []folderResult, summary *syncSummary) string {
	ts := time.Now().Format("2006-01-02-1504")
	path := filepath.Join(os.TempDir(), "gsync-"+ts+".md")
	f, err := os.Create(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var totUp, totSkip, totErr int
	for _, r := range results {
		totUp += r.uploaded
		totSkip += r.skipped
		totErr += r.errors
	}

	fmt.Fprintf(f, "# gsync report — %s\n\n", time.Now().Format(time.RFC1123))
	fmt.Fprintf(f, "- Target: `%s`\n- Bucket: `gs://%s`\n- Folders: %d\n", summary.target, bucket, len(results))
	seenSrc := map[string]bool{}
	var srcLines []string
	for _, j := range jobs {
		key := j.src.prefix + "\x00" + j.src.dir
		if seenSrc[key] {
			continue
		}
		seenSrc[key] = true
		label := j.src.dir
		if j.src.prefix != "" {
			label += " → " + j.src.prefix + "/"
		}
		srcLines = append(srcLines, fmt.Sprintf("  - `%s`\n", label))
	}
	if len(srcLines) > 0 {
		fmt.Fprintf(f, "- Sources:\n%s", strings.Join(srcLines, ""))
	}
	fmt.Fprintf(f, "- Totals: %d uploaded · %d skipped · %d errors\n\n", totUp, totSkip, totErr)

	fmt.Fprintf(f, "## Per-folder\n\n| folder | uploaded | skipped | errors |\n|---|---:|---:|---:|\n")
	for _, r := range results {
		fmt.Fprintf(f, "| %s | %d | %d | %d |\n", r.name, r.uploaded, r.skipped, r.errors)
	}

	hasErrors := false
	for _, r := range results {
		if len(r.errLines) > 0 {
			hasErrors = true
			break
		}
	}
	if hasErrors {
		fmt.Fprintf(f, "\n## Errors\n\n")
		for _, r := range results {
			if len(r.errLines) == 0 {
				continue
			}
			fmt.Fprintf(f, "### %s\n\n```\n", r.name)
			for _, l := range r.errLines {
				fmt.Fprintf(f, "%s\n", l)
			}
			fmt.Fprintf(f, "```\n\n")
		}
	}

	if len(looseFiles) > 0 {
		fmt.Fprintf(f, "\n## Skipped: loose top-level files\n\nFiles directly under a source dir are not synced (only folders are). Move them into a folder to include them:\n\n")
		for _, name := range looseFiles {
			fmt.Fprintf(f, "- `%s`\n", name)
		}
	}

	fmt.Fprintf(f, "\n## Skipped: ignore globs\n\nThese `~/.config/cly/gsyncignore` patterns were excluded and never uploaded:\n\n")
	for _, p := range readGsyncIgnore() {
		fmt.Fprintf(f, "- `%s`\n", p)
	}
	fmt.Fprintf(f, "\n## Notes\n\n")
	fmt.Fprintf(f, "- \"skipped\" counts symlinks (not followed) plus files already up-to-date in the bucket (matching size + mtime).\n")
	fmt.Fprintf(f, "- Uploads set the `%s` metadata key so later runs skip unchanged files.\n", mtimeKey)
	return path
}
