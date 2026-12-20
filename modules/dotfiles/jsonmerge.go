package dotfiles

import (
	"fmt"
	"strings"

	"github.com/yurifrl/cly/internal/jsonmerge"
	"github.com/yurifrl/cly/pkg/mut"
	"github.com/yurifrl/cly/pkg/style"
)

// parseJSONMergeLine parses `@json-merge <overlay> <target>`. The overlay may
// be double-quoted to include spaces; the target is the rest of the line
// (quotes optional), so unquoted paths with spaces work and a trailing
// `@target` gate has already been peeled by splitInlineGate.
func parseJSONMergeLine(cfg *Config, line string, lineNum int, baseDir string) error {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "@json-merge"))
	overlayRaw, remainder, ok := readJSONMergeArg(rest)
	targetRaw, ok2 := readJSONMergeTarget(remainder)
	if !ok || !ok2 || overlayRaw == "" || targetRaw == "" {
		return fmt.Errorf("@json-merge requires an overlay and a target")
	}

	cfg.JSONMerges = append(cfg.JSONMerges, JSONMergeEntry{
		Overlay: resolvePath(overlayRaw, baseDir),
		Target:  resolvePath(targetRaw, baseDir),
		LineNum: lineNum,
	})
	return nil
}

// readJSONMergeArg reads one leading path argument (double-quoted to allow
// spaces) and returns it with the unparsed remainder.
func readJSONMergeArg(s string) (arg, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}
	if strings.HasPrefix(s, `"`) {
		if end := strings.Index(s[1:], `"`); end >= 0 {
			return s[1 : end+1], s[end+2:], true
		}
		return "", "", false
	}
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		return s[:idx], s[idx:], true
	}
	return s, "", true
}

// readJSONMergeTarget consumes the remainder of the line as the target path,
// stripping surrounding double quotes when present. Everything left must be
// part of the single quoted path.
func readJSONMergeTarget(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if strings.HasPrefix(s, `"`) {
		if end := strings.Index(s[1:], `"`); end >= 0 && strings.TrimSpace(s[end+2:]) == "" {
			return s[1 : end+1], true
		}
		return "", false
	}
	return s, true
}

// ApplyJSONMerges runs every @json-merge directive, deep-merging each overlay
// into its target in place. Merges are idempotent and run on every sync
// without needing -i; an unchanged target is not rewritten. Failures print and
// continue unless failFast is set.
func ApplyJSONMerges(cfg *Config, failFast bool) error {
	opts := jsonmerge.MergeOptions{DryRun: mut.DryRun()}
	for _, entry := range cfg.JSONMerges {
		changed, err := jsonmerge.MergeFilesWithOptions(entry.Overlay, entry.Target, opts)
		if err != nil {
			fmt.Printf("  %s %s: %v%s\n",
				style.RedStyle.Render("❌ Merge:"),
				shortenPath(entry.Target), err, gateSuffix(entry.Gate))
			if failFast {
				return fmt.Errorf("json-merge %s: %w", entry.Target, err)
			}
			continue
		}

		src := shortenPath(entry.Overlay)
		dst := shortenPath(entry.Target)
		switch {
		case changed && mut.DryRun():
			fmt.Printf("%s %s -> %s (dry-run)%s\n",
				style.BlueStyle.Render("🔀 Merge:"), src, dst, gateSuffix(entry.Gate))
		case changed:
			fmt.Printf("%s %s -> %s%s\n",
				style.GreenStyle.Render("✅ Merged:"), src, dst, gateSuffix(entry.Gate))
		case verboseFlag:
			fmt.Printf("  %s %s (unchanged)%s\n",
				style.SubtleStyle.Render("✓"), dst, gateSuffix(entry.Gate))
		}
	}
	return nil
}
