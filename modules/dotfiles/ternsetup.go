package dotfiles

import (
	"fmt"
	"os"
	"runtime"

	"github.com/yurifrl/cly/internal/jsonmerge"
	"github.com/yurifrl/cly/pkg/mut"
	"github.com/yurifrl/cly/pkg/style"
)

// TernSetupEntry models a `@tern-settings-setup` directive. The shared
// overlay lives in home/.tern/settings.jsonc, is merged into both platform
// settings files, and the live file matching the current OS is symlinked to
// the repo copy (the mapping is injected into cfg.Mappings at parse time so
// the lock and status keep tracking it).
type TernSetupEntry struct {
	Overlay    string
	LinuxRepo  string
	DarwinRepo string
	LinuxLive  string
	DarwinLive string
	LineNum    int
	Gate       string
}

const ternSetupDirective = "@tern-settings-setup"

// ternSetupGOOS is runtime.GOOS but overridable in tests so both platform
// branches can be exercised on one machine.
var ternSetupGOOS = runtime.GOOS

func parseTernSetupLine(cfg *Config, line string, lineNum int, baseDir string) error {
	if line != ternSetupDirective {
		return fmt.Errorf("%s takes no arguments", ternSetupDirective)
	}

	entry := TernSetupEntry{
		Overlay:    resolvePath("home/.tern/settings.jsonc", baseDir),
		LinuxRepo:  resolvePath("home/.config/tern/settings.json", baseDir),
		DarwinRepo: resolvePath("home/Library/Application Support/Tern/settings.json", baseDir),
		LinuxLive:  expandTilde("~/.config/tern/settings.json"),
		DarwinLive: expandTilde("~/Library/Application Support/Tern/settings.json"),
		LineNum:    lineNum,
	}

	m := Mapping{LineNum: lineNum, ViaTernSetup: true}
	switch ternSetupGOOS {
	case "darwin":
		m.Source, m.Destination = entry.DarwinRepo, entry.DarwinLive
	case "linux":
		m.Source, m.Destination = entry.LinuxRepo, entry.LinuxLive
	default:
		return fmt.Errorf("%s: unsupported os %q", ternSetupDirective, ternSetupGOOS)
	}

	cfg.TernSetups = append(cfg.TernSetups, entry)
	cfg.Mappings = append(cfg.Mappings, m)
	return nil
}

// ApplyTernSettingsSetup runs every @tern-settings-setup block before the
// mapping loop.
func ApplyTernSettingsSetup(cfg *Config, failFast bool) error {
	for _, entry := range cfg.TernSetups {
		if err := applyTernSettingsSetup(entry, failFast); err != nil {
			if failFast {
				return err
			}
			fmt.Printf("  %s %s\n", style.RedStyle.Render("❌"), err)
		}
	}
	return nil
}

func applyTernSettingsSetup(entry TernSetupEntry, failFast bool) error {
	// Live files that are not symlinks yet hold real settings: absorb them
	// into the shared JSONC overlay before it is merged into both platforms.
	overlayChanged := false
	for _, live := range []string{entry.LinuxLive, entry.DarwinLive} {
		info, err := os.Lstat(live)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			if failFast {
				return fmt.Errorf("tern setup: stat %s: %w", live, err)
			}
			fmt.Printf("  %s tern setup: stat %s: %v\n", style.RedStyle.Render("❌"), shortenPath(live), err)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			continue
		}
		changed, err := jsonmerge.MergeFilesWithOptions(live, entry.Overlay, jsonmerge.MergeOptions{
			DryRun:                  mut.DryRun(),
			PreserveLeadingComments: true,
		})
		if err != nil {
			if failFast {
				return fmt.Errorf("tern setup: grab %s: %w", live, err)
			}
			fmt.Printf("  %s tern setup: grab %s: %v\n", style.RedStyle.Render("❌"), shortenPath(live), err)
			continue
		}
		if changed {
			overlayChanged = true
			printTernGrab(live, entry.Overlay)
		}
	}
	printTernOverlay(entry.Overlay, overlayChanged)

	// Both platform copies get the shared overlay regardless of current OS.
	for _, repo := range []string{entry.LinuxRepo, entry.DarwinRepo} {
		changed, err := jsonmerge.MergeFilesWithOptions(entry.Overlay, repo, jsonmerge.MergeOptions{DryRun: mut.DryRun()})
		if err != nil {
			if failFast {
				return fmt.Errorf("tern setup: merge %s: %w", repo, err)
			}
			fmt.Printf("  %s tern setup: merge %s: %v\n", style.RedStyle.Render("❌"), shortenPath(repo), err)
			continue
		}
		printTernMerge(entry.Overlay, repo, changed)
	}
	return nil
}

// printTernLink logs the OS-specific symlink managed by @tern-settings-setup
// using the Tern setup emoji so it is distinguishable from regular mappings.
func printTernLink(m Mapping, r LinkResult) {
	osName := ternSetupGOOS
	src := shortenPath(m.Source)
	dest := shortenPath(m.Destination)
	switch r.State {
	case StateLinked:
		if mut.DryRun() {
			fmt.Printf("%s detected %s — would symlink %s -> %s (dry-run)\n",
				style.BlueStyle.Render("🪶 Tern setup:"), osName, dest, src)
			return
		}
		fmt.Printf("%s detected %s — symlink %s -> %s\n",
			style.GreenStyle.Render("🪶 Tern setup:"), osName, dest, src)
	case StateMissing:
		fmt.Printf("%s detected %s — source missing %s\n",
			style.YellowStyle.Render("🪶 Tern setup:"), osName, src)
	default:
		fmt.Printf("%s detected %s — %s: %s\n",
			style.RedStyle.Render("🪶 Tern setup:"), osName, dest, r.Error)
	}
}

func printTernGrab(live, overlay string) {
	if mut.DryRun() {
		fmt.Printf("%s grabbed %s -> %s (dry-run)\n",
			style.BlueStyle.Render("🪶 Tern setup:"), shortenPath(live), shortenPath(overlay))
		return
	}
	fmt.Printf("%s grabbed %s -> %s\n",
		style.GreenStyle.Render("🪶 Tern setup:"), shortenPath(live), shortenPath(overlay))
}

func printTernOverlay(overlay string, changed bool) {
	name := shortenPath(overlay)
	switch {
	case changed && mut.DryRun():
		fmt.Printf("%s %s would be updated (dry-run)\n",
			style.BlueStyle.Render("🪶 Tern setup:"), name)
	case changed:
		fmt.Printf("%s %s updated\n",
			style.GreenStyle.Render("🪶 Tern setup:"), name)
	default:
		fmt.Printf("%s %s up to date\n",
			style.BlueStyle.Render("🪶 Tern setup:"), name)
	}
}

func printTernMerge(overlay, repo string, changed bool) {
	switch {
	case changed && mut.DryRun():
		fmt.Printf("%s merged %s -> %s (dry-run)\n",
			style.BlueStyle.Render("🪶 Tern setup:"), shortenPath(overlay), shortenPath(repo))
	case changed:
		fmt.Printf("%s merged %s -> %s\n",
			style.GreenStyle.Render("🪶 Tern setup:"), shortenPath(overlay), shortenPath(repo))
	default:
		fmt.Printf("%s %s up to date\n",
			style.BlueStyle.Render("🪶 Tern setup:"), shortenPath(repo))
	}
}
