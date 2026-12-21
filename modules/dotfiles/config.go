package dotfiles

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	pkgconfig "github.com/yurifrl/cly/pkg/config"
)

type Mapping struct {
	Source      string
	Destination string
	IsDir       bool
	LineNum     int
	ConfigPath  string
	// Gate is the inline `@target ...` that allowed this entry through, empty
	// when the entry was ungated. Kept so output can show why a
	// machine-specific line applied.
	Gate string
	// ViaTernSetup marks the symlink mapping injected by @tern-settings-setup
	// so its log line uses the Tern setup emoji and names the detected OS.
	ViaTernSetup bool
	Formatters   []string
}

// CacheEntry models a single `@exec` directive. The whole rest-of-line
// after `@exec ` is the command; sha256(Command) is the identity used to
// decide whether to skip the run on subsequent invocations. When the
// command is an http(s) URL, the fetched script's sha256 is the identity
// instead: unchanged scripts are cache hits, upstream edits re-run the
// script. This form replaces the removed `@install` directive.
//
// Two identical `@exec` lines hash to the same value and are de-facto
// idempotent — the second occurrence becomes a cache hit on the first's
// lock entry, so the command runs once per unique command text.
//
// `@exec!` keeps the same command/hash tracking but sets Always: the entry
// runs on every sync regardless of the lock hash, without needing -i.
type CacheEntry struct {
	Command string
	Always  bool
	LineNum int
	Gate    string
}

// JSONMergeEntry models a `@json-merge <overlay> <target>` directive. The
// merge runs on every sync: overlay keys win, target-only keys survive, and
// an unchanged result leaves the target untouched.
type JSONMergeEntry struct {
	Overlay string
	Target  string
	LineNum int
	Gate    string
}

type OpMapping struct {
	Source      string
	Destination string
	ConfigPath  string
	Account     string
	// IsReference is true when Source is a raw 1Password secret reference
	// (e.g. op://Vault/Item/field). In that case the destination is written
	// with `op read --out-file`. Otherwise Source is a template file path and
	// `op inject` is used.
	IsReference bool
	Formatters  []string
	LineNum     int
	Gate        string
}

type InstallCommand struct {
	Command string
	Gate    string
}

type Config struct {
	BaseDir         string
	ConfigPaths     []string
	Mappings        []Mapping
	InstallCommands []InstallCommand
	CacheEntries    []CacheEntry
	JSONMerges      []JSONMergeEntry
	TernSetups      []TernSetupEntry
	OpMappings      []OpMapping
	Errors          []string
}

// merge folds src into cfg, appending in call order so a later config's
// entries win when both declare the same destination (last writer applies).
func (cfg *Config) merge(src *Config, configPath string) {
	for i := range src.Mappings {
		src.Mappings[i].ConfigPath = configPath
	}
	for i := range src.OpMappings {
		src.OpMappings[i].ConfigPath = configPath
	}
	cfg.ConfigPaths = append(cfg.ConfigPaths, configPath)
	cfg.Mappings = append(cfg.Mappings, src.Mappings...)
	cfg.InstallCommands = append(cfg.InstallCommands, src.InstallCommands...)
	cfg.CacheEntries = append(cfg.CacheEntries, src.CacheEntries...)
	cfg.JSONMerges = append(cfg.JSONMerges, src.JSONMerges...)
	cfg.TernSetups = append(cfg.TernSetups, src.TernSetups...)
	cfg.OpMappings = append(cfg.OpMappings, src.OpMappings...)
	for _, e := range src.Errors {
		cfg.Errors = append(cfg.Errors, fmt.Sprintf("%s: %s", filepath.Base(configPath), e))
	}
}

// entryCounts snapshots the length of every entry slice.
func (cfg *Config) entryCounts() [6]int {
	return [6]int{len(cfg.Mappings), len(cfg.InstallCommands), len(cfg.CacheEntries), len(cfg.JSONMerges), len(cfg.TernSetups), len(cfg.OpMappings)}
}

// stampGate records gate on every entry appended since the given snapshot.
func (cfg *Config) stampGate(before [6]int, gate string) {
	for i := before[0]; i < len(cfg.Mappings); i++ {
		cfg.Mappings[i].Gate = gate
	}
	for i := before[1]; i < len(cfg.InstallCommands); i++ {
		cfg.InstallCommands[i].Gate = gate
	}
	for i := before[2]; i < len(cfg.CacheEntries); i++ {
		cfg.CacheEntries[i].Gate = gate
	}
	for i := before[3]; i < len(cfg.JSONMerges); i++ {
		cfg.JSONMerges[i].Gate = gate
	}
	for i := before[4]; i < len(cfg.TernSetups); i++ {
		cfg.TernSetups[i].Gate = gate
	}
	for i := before[5]; i < len(cfg.OpMappings); i++ {
		cfg.OpMappings[i].Gate = gate
	}
}

func ParseConfig(configPath string) (*Config, error) {
	file, err := os.Open(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open config: %w", err)
	}
	defer file.Close()

	baseDir := filepath.Dir(configPath)
	cfg := &Config{BaseDir: baseDir}

	scanner := bufio.NewScanner(file)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.HasPrefix(line, "@target") {
			cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: @target must be attached to a directive, for example './file -> ~/file @target os=darwin'", lineNum))
			continue
		}

		gateText := ""
		if directive, gate, hasGate := splitInlineGate(line); hasGate {
			t, err := parseTarget(gate, lineNum)
			if err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
				continue
			}
			if reason := t.GateReason(); reason != "" {
				continue
			}
			gateText = gate
			line = directive
		}

		// Snapshot the entry counts so the gate can be stamped onto whatever this
		// line produced (a glob mapping yields several) without threading a gate
		// parameter through every parse helper.
		before := cfg.entryCounts()

		switch {
		case strings.HasPrefix(line, "!"):
			cmd := strings.TrimSpace(line[1:])
			cfg.InstallCommands = append(cfg.InstallCommands, InstallCommand{Command: cmd})
		case strings.HasPrefix(line, "@tern-settings-setup") && (line == "@tern-settings-setup" || strings.HasPrefix(line, "@tern-settings-setup ")):
			if err := parseTernSetupLine(cfg, line, lineNum, baseDir); err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
			}
		case strings.HasPrefix(line, "@json-merge") && (line == "@json-merge" || strings.HasPrefix(line, "@json-merge ")):
			if err := parseJSONMergeLine(cfg, line, lineNum, baseDir); err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
			}
		case strings.HasPrefix(line, "@op "):
			if err := parseOpLine(cfg, line, lineNum, baseDir); err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
			}
		case strings.HasPrefix(line, "@"):
			if err := parseJobLine(cfg, line, lineNum); err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
			}
		default:
			if err := parseMappingLine(cfg, line, lineNum, baseDir); err != nil {
				cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: %s", lineNum, err.Error()))
			}
		}

		if gateText != "" {
			cfg.stampGate(before, gateText)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	return cfg, nil
}

// legacyCacheNameForm matches the removed `@exec <name> -- <command>`
// grammar. We only flag it when the remainder of the line begins with a
// bareword identifier followed by ` -- ` so that legitimate `--flag`
// arguments inside a real command are not misclassified.
var legacyCacheNameForm = regexp.MustCompile(`^[A-Za-z0-9_.-]+ -- `)

func parseJobLine(cfg *Config, line string, lineNum int) error {
	// Hard-fail removed directives loudly; users must migrate.
	switch {
	case strings.HasPrefix(line, "@startup ") || line == "@startup":
		return fmt.Errorf("@startup is removed; migrate background processes to process-compose.yaml")
	case strings.HasPrefix(line, "@install ") || line == "@install":
		return fmt.Errorf("@install is removed; use '@exec <url>' (the exec directive accepts installer URLs and re-runs when the script content changes)")
	case strings.HasPrefix(line, "@cache ") || line == "@cache":
		return fmt.Errorf("@cache is renamed to @exec; rename the directive in dotfiles.conf")
	case strings.HasPrefix(line, "@interval ") || line == "@interval":
		return fmt.Errorf("@interval is removed; migrate scheduled tasks to process-compose.yaml")
	case strings.HasPrefix(line, "@once ") || line == "@once":
		return fmt.Errorf("@once is removed; use @exec instead")
	}

	directive := ""
	always := false
	switch {
	case line == "@exec" || strings.HasPrefix(line, "@exec "):
		directive = "@exec"
	case line == "@exec!" || strings.HasPrefix(line, "@exec! "):
		directive = "@exec!"
		always = true
	default:
		fields := strings.Fields(line)
		name := "@"
		if len(fields) > 0 {
			name = fields[0]
		}
		return fmt.Errorf("unknown directive %q", name)
	}

	command := strings.TrimSpace(strings.TrimPrefix(line, directive))
	if command == "" {
		return fmt.Errorf("%s requires a command", directive)
	}

	if legacyCacheNameForm.MatchString(command) {
		return fmt.Errorf("%s no longer takes a name; use '%s <command>' (the command itself is the identity)", directive, directive)
	}

	cfg.CacheEntries = append(cfg.CacheEntries, CacheEntry{
		Command: command,
		Always:  always,
		LineNum: lineNum,
	})
	return nil
}

// ParseMapping parses a "source -> destination" string into a Mapping.
// Source paths starting with ./ are resolved relative to the dotfiles directory.
func ParseMapping(line string) (Mapping, error) {
	parts := strings.Split(line, "->")
	if len(parts) != 2 {
		return Mapping{}, fmt.Errorf("invalid format, expected 'source -> destination'")
	}

	source := strings.TrimSpace(parts[0])
	destination := strings.TrimSpace(parts[1])

	if source == "" || destination == "" {
		return Mapping{}, fmt.Errorf("source or destination is empty")
	}

	isDir := strings.HasSuffix(source, "/")
	if isDir {
		source = strings.TrimSuffix(source, "/")
		destination = strings.TrimSuffix(destination, "/")
	}

	// Resolve source relative to dotfiles dir
	cfg := pkgconfig.Get()
	dotfilesDir := "~/DotFiles"
	if cfg != nil && cfg.App.DotFilesDir != "" {
		dotfilesDir = cfg.App.DotFilesDir
	}
	baseDir := expandTilde(dotfilesDir)

	source = resolvePath(source, baseDir)
	destination = expandTilde(destination)

	return Mapping{
		Source:      source,
		Destination: destination,
		IsDir:       isDir,
	}, nil
}

func parseMappingLine(cfg *Config, line string, lineNum int, baseDir string) error {
	parts := strings.SplitN(line, "->", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid format, expected 'source -> destination'")
	}

	source := strings.TrimSpace(parts[0])
	destinationAndPipeline := strings.Split(parts[1], "|")
	destination := strings.TrimSpace(destinationAndPipeline[0])
	formatters := make([]string, 0, len(destinationAndPipeline)-1)
	for _, segment := range destinationAndPipeline[1:] {
		formatter := strings.TrimSpace(segment)
		if formatter != "template" {
			return fmt.Errorf("unknown mapping formatter %q", formatter)
		}
		formatters = append(formatters, formatter)
	}

	if source == "" || destination == "" {
		return fmt.Errorf("source or destination is empty")
	}

	isDir := strings.HasSuffix(source, "/")
	if isDir {
		source = strings.TrimSuffix(source, "/")
		destination = strings.TrimSuffix(destination, "/")
	}

	source = resolvePath(source, baseDir)
	destination = expandTilde(destination)

	// Glob support: ./path/* -> ~/dest/ expands to individual file symlinks
	if strings.Contains(source, "*") {
		if len(formatters) > 0 {
			return fmt.Errorf("mapping formatters cannot be used with glob sources")
		}
		matches, err := filepath.Glob(source)
		if err != nil {
			return fmt.Errorf("invalid glob pattern: %w", err)
		}
		if len(matches) == 0 {
			cfg.Errors = append(cfg.Errors, fmt.Sprintf("line %d: glob pattern matched no files: %s", lineNum, source))
			return nil
		}
		for _, match := range matches {
			name := filepath.Base(match)
			info, statErr := os.Stat(match)
			matchIsDir := statErr == nil && info.IsDir()
			cfg.Mappings = append(cfg.Mappings, Mapping{
				Source:      match,
				Destination: filepath.Join(destination, name),
				IsDir:       matchIsDir,
				LineNum:     lineNum,
			})
		}
		return nil
	}

	cfg.Mappings = append(cfg.Mappings, Mapping{
		Source:      source,
		Destination: destination,
		IsDir:       isDir,
		LineNum:     lineNum,
		Formatters:  formatters,
	})

	return nil
}

func resolvePath(path, baseDir string) string {
	if strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(baseDir, path)
	}
	return path
}

// expandTilde is a thin alias over pkgconfig.ExpandPath so dotfiles
// resolution and pkg/config resolve paths identically (~ and $VAR/${VAR}).
func expandTilde(path string) string {
	return pkgconfig.ExpandPath(path)
}

func parseOpLine(cfg *Config, line string, lineNum int, baseDir string) error {
	// @op [account=...] ./source -> ~/destination
	rest := strings.TrimPrefix(line, "@op ")
	rest = strings.TrimSpace(rest)

	var account string
	if strings.HasPrefix(rest, "account=") {
		spaceIdx := strings.IndexByte(rest, ' ')
		if spaceIdx == -1 {
			return fmt.Errorf("@op requires source -> destination")
		}
		account = strings.TrimPrefix(rest[:spaceIdx], "account=")
		rest = strings.TrimSpace(rest[spaceIdx+1:])
	}

	parts := strings.SplitN(rest, "->", 2)
	if len(parts) != 2 {
		return fmt.Errorf("@op requires source -> destination")
	}

	source := strings.TrimSpace(parts[0])
	destinationAndPipeline := strings.Split(parts[1], "|")
	destination := strings.TrimSpace(destinationAndPipeline[0])
	formatters := make([]string, 0, len(destinationAndPipeline)-1)
	for _, segment := range destinationAndPipeline[1:] {
		formatter := strings.TrimSpace(segment)
		if formatter == "" {
			return fmt.Errorf("@op formatter is empty")
		}
		if !isOpFormatter(formatter) {
			return fmt.Errorf("unknown @op formatter %q", formatter)
		}
		formatters = append(formatters, formatter)
	}

	if source == "" || destination == "" {
		return fmt.Errorf("@op source or destination is empty")
	}

	// Strip surrounding quotes on the source (useful for op:// refs with spaces).
	source = strings.Trim(source, "\"'")

	isRef := strings.HasPrefix(source, "op://")
	if !isRef {
		source = resolvePath(source, baseDir)
	}
	destination = expandTilde(destination)

	cfg.OpMappings = append(cfg.OpMappings, OpMapping{
		Source:      source,
		Destination: destination,
		Account:     account,
		IsReference: isRef,
		Formatters:  formatters,
		LineNum:     lineNum,
	})

	return nil
}
