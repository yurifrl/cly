# Changelog

## 2026-12-20 Always-Run @exec! and JSON Merge

### Added
- `@exec! <command>` — like `@exec`, but runs on every `cly dotfiles` sync regardless of the lock hash, without needing `-i` (for build/merge steps that must track the destination, e.g. Tern settings)
- `cly utils json-merge <overlay> <target>` — order-preserving deep merge of a JSON/JSONC overlay into an existing file in place: nested objects merge recursively with overlay keys winning, target-only keys survive, arrays/scalars replace, `${VAR}` expands, and an unchanged result leaves the file untouched
- `@json-merge <overlay> <target>` — dotfiles directive running that same merge on every sync without needing `-i` (supports quoted paths and `@target` gates); Tern settings use it directly instead of `@exec! cly utils json-merge`
- `@tern-settings-setup` — one-line Tern bootstrap run on every sync: grabs live non-symlink `~/.config/tern/settings.json` / `~/Library/Application Support/Tern/settings.json` into `home/.tern/settings.jsonc` (preserving its leading comments), deep-merges the overlay into both platform repo files regardless of OS, and symlinks the current OS's file (mapping tracked in the lock so removals are cleaned up); logs with `🪶 Tern setup:`
- The JSON merge implementation moved to `internal/jsonmerge`; `cly utils json-merge`, `@json-merge` and `@tern-settings-setup` all share it

## 2026-11-17 Tern Bundler

### Added
- `cly bundle tern` — declarative Tern plugin management from `Ternfile` (default `~/.config/cly/bundles/Ternfile`, `modules.bundle.tern_file`); `tern` accepted in `bundle`, `bundle check`, `bundle cleanup`, and `bundle all`
- Ternfile lines are `<id> <source>` (any `tern plugin install` source) or `<id> link:<dir>[?]` (loaded in place with `tern plugin link`; trailing `?` skips a missing directory for machine-specific plugins); `~` and `$VARS` expand in link paths
- State is read straight from Tern's plugins directory (copies vs `<id>.path` links), so it works with or without a running daemon; a copy that should be a link (or the reverse) or a link to a moved directory is replaced
- `github.com/OWNER/REPO[/PATH]@<tag>` pins a git tag (cloned at the tag, since `tern plugin install` only takes the default branch); `@latest` resolves the newest GitHub release each sync (`GITHUB_TOKEN`/`GH_TOKEN` honoured); the installed tag lives in `<plugin>/.cly-ref`, so tag moves show as upgrade/downgrade, untracked copies as pin, and dropping the tag reinstalls from the default branch
- `github:OWNER/REPO[/PATH]` entries stay current on their own: the newest GitHub release when the repo has releases, else the default branch's HEAD commit (`git ls-remote`), recorded in `.cly-ref` so a moved branch shows as `update`; `@HEAD` always tracks the branch, `@latest` requires a release, `@<tag>` pins; lookups run concurrently and authenticate with `GITHUB_TOKEN`/`GH_TOKEN`/`gh auth token`
- `+bin` option (`<id> github:OWNER/REPO/PATH[@tag] +bin`) for plugins that run compiled binaries shipped beside them: downloads the release's prebuilt `*_<goos>_<goarch>.tar.gz`, unpacks it under `~/.local/share/cly/tern/<id>/<tag>/` and links PATH from it, so `../bin/` is in place; follows the newest release and needs releases to exist. Replaces the short-lived `release:` scheme, which now fails with the equivalent `+bin` line
- The id column is optional for `github:` and `link:` entries: the id is read from the plugin's `plugin.toml` (top-level `id`, ignoring block ids) at the resolved ref via the GitHub contents API, or from the local folder for links; `<id> <source>` still overrides, and plain sources still need it
- `Ternfile.lock` (next to the Ternfile) is written after each sync with every plugin's id, source and installed tag/commit; it records, it does not pin. It doubles as the id cache keyed by (source, ref), so ids are fetched only for new refs, and its last known id keeps an entry matched when a lookup fails; cleanup refuses to remove anything while any id is unknown
- github: lookups run 16 at a time and fetch the branch HEAD alongside the release lookup, halving check time on repos without releases
- Offline syncs no longer fail: when GitHub can't be reached, an installed plugin is shown as `offline` and kept as is (lock untouched, exit 0, one summary line); a plugin that isn't installed yet still errors, once on its own row instead of twice. GitHub lookups now have a 20s timeout (they had none), and `git ls-remote` can no longer prompt
- `bundle check` and `bundle cleanup` no longer print usage when they report drift
- Sync verifies each install lands under the Ternfile's id and fails naming the real id otherwise; `--force` reinstalls copies with `tern plugin install --force`; cleanup removes unlisted plugins and broken links

## 2026-10-19 @exec Directive

### Changed
- `@install` is removed and `@cache` is renamed to `@exec`: one directive now covers shell commands and http(s) installer URLs — `@exec <command>` stays keyed on the command text, `@exec <url>` downloads the script, keys on its sha256 content, and re-runs only when the upstream script changes
- Existing locks migrate in place: old install URLs become `@exec` cache entries carrying their stored sha, so already-installed URLs stay cache hits; `dotfiles.lock` loses the `installs` section
- `--install-only`, `--reinstall`, and the install-only run path are gone; `!` install commands execute only with `-i`/`-a` as before; `@install` and `@cache` directives in configs now hard-fail with migration hints

## 2026-10-15 Go Bundler

### Added
- `cly bundle go` — declarative Go tool management from `Gofile` (default `~/.config/cly/bundles/Gofile`, `modules.bundle.go_file`); `go` accepted in `bundle`, `bundle check`, `bundle cleanup`, and `bundle all`
- Gofile semantics mirror the js bundler: bare names and `@latest` float to the module proxy's latest on every sync, `pkg@vX.Y.Z` pins and moves on mismatch; `--force` reinstalls in place; specs may name the module root (`mvdan.cc/gofumpt`) or a command inside it (`golang.org/x/tools/cmd/goimports`)
- Sync classifies every entry (install/upgrade/downgrade/reinstall) up front and runs the plan serially or through the parallel TUI (`--parallel`, js and go); the `--upgrade` flag is gone — floating entries always track upstream
- Go tool state is read from each binary's embedded build info (`debug/buildinfo`), so sync/cleanup are truthful with no bookkeeping store; files in the Go bin dir without build info are never touched
- Check reports planned installs (with installed versions) and removals without changing anything

## 2026-10-14 gc Fails Hard Without AI

### Changed
- `gc` never commits without AI: jev planner failure, failed or malformed message generation, chat-planner failure, and invalid plans all abort the run — no chat-planner fallback, no single-commit fallback, no deterministic `chore: update N file(s)` titles
- Untitled groups are rejected at validation, so a plan without AI-generated messages can never reach execution; `-m ""` failures are unreachable by construction

## 2026-10-11 Typed AI Provider Pools

### Added
- `ai.providers` entries take `type: chat` (default) or `type: jev`; selection and failover stay inside their pool — normal model picking never lands on a jev entry and jev requests never land on a chat provider
- The jev planner's endpoint, model, and key all come from configured `type: jev` entries (multiple entries fail over); `AIHUB_API_KEY` env guessing, the hardcoded `ai-llm-gateway.fbr.land` host, the `aihub/jev-latest` model id, and `modules.git-commits.planner_model` are gone

## 2026-10-11 gc Jev Fallback Goes To The Chat Planner

### Fixed
- When every `type: jev` provider fails, `gc` re-plans with the chat planner instead of a deterministic no-AI split; the chat planner keeps its own single-commit fallback and hard-errors when AI is unavailable — no AI means no work, never a silent non-AI plan
- The jev pool now includes OpenRouter's hosted Decisions API (`openrouter.ai`, model `~typesafe/jev-latest`) ahead of the AIHub gateway, so a dead gateway no longer takes jev planning down

## 2026-10-11 gc Titles And Groups At Scale

### Added
- `gc --no-jev` skips the jev planner entirely (default, config, and explicit `--planner jev` alike) and plans with the pre-jev chat planner directly

### Fixed
- Commit-message generation is chunked (8 groups per LLM call) so large plans no longer exhaust the LLM timeout mid-response and fall back to "chore: update N file(s)" titles
- Directory moves that git records as separate deletions and additions (contents rewritten past the rename-similarity threshold, e.g. `.claude/**` → `.agents/**`) are pre-grouped into one migration seed before planning instead of one commit per directory; unpaired leftovers (e.g. cache files under the destination) stay in their own groups

## 2026-10-11 gc Prunes Stale Staged Entries

### Fixed
- `gc -a` no longer crashes mid-plan when the index holds files staged before the run that have since been deleted from disk or become ignored (e.g. tool cache dirs carrying their own `*` ignore rule); such entries are skipped with a warning and unstaged, so the executor's reset-and-re-add step cannot fail and roll back the whole plan

## 2026-10-10 gc Never Commits An Empty Message

### Fixed
- `gc` no longer commits nothing when the message model call fails: a failed or malformed LLM response now falls back to deterministic titles (`chore: update N file(s)`) instead of leaving groups untitled, which previously made `git commit -m ""` abort every commit.
- Validators reject the empty-title case outright, so no plan — however it was built — can reach execution with an empty message.
- A failing `git commit` now reports git's own output (e.g. "Aborting commit due to empty commit message") instead of a bare `exit status 1`.

## 2026-10-10 Global Summary Store

### Changed
- Session summary cards now live in one global directory (~/.omp/agent/summary/) instead of a .omp/summary.json dropped into every project, so projects stop accruing state files
- Summaries idle for over 30 days are swept automatically (configurable via modules.omp.summary.max_entry_age, 0 disables); empty files are removed, keeping the store from growing without bound
- The sweep runs hourly from the summary daemon and once at startup, even when no session is live
- Old per-project files are simply abandoned, not migrated — each live session re-summarizes once on first use

## 2026-10-09 Commit Bundling By Affinity Votes

### Added
- Commit splitting now uses the jev decision model by default to bundle staged files by affinity, keeping message writing on your normal chat model.
- Opt out per run or per project with `--planner chat` / `modules.git-commits.planner`; single-bundle changesets skip the decisions call entirely.
- Renames and same-directory neighbors stay atomic because bundling seeds are built deterministically before any model call.
- Only mutual votes merge bundles, so no commit ever contains files that one side wanted separate.
- If the decisions API is down, planning falls back to the chat planner; if message generation fails, heuristic titles keep the plan executable.

## 2026-09-19 Sidebar Cards Show Live Agent Timeline

### Changed
- Every sidebar card now shows what the agent is actually doing: hero request, current goal, latest reply, and a five-turn timeline instead of a bare command line and status word.
- Assistant replies stopped disappearing from the card — the summarizer returns goal, response, and action lines, so task state is readable without opening the tab.
- Cards now use the transcript's current session title for the header, rather than the workspace name, so the focused session remains identifiable while the sidebar is open.

## 2026-09-19 Live omp Session Summary Sidebar

### Added
- `modules/omp/summary`: `cly omp summary` — headless daemon that keeps the active surface's summary card fresh in the omp-summary cmux custom sidebar (the Bubbletea TUI is gone). Discovery joins `cmux --id-format both tree --json` surfaces with `cmux sessions list --agent omp --all --json` hook records; when the frontmost surface has no live omp session (the sidebar itself, shell tabs, browser panes) it falls back to the freshest live sibling session in the same workspace, so the card keeps updating while the user stares at the sidebar. The transcript digest tails the last messages (byte/line-capped, partial-line safe) extracting turns and the last exit code, fingerprints the transcript by size+mtime, and re-summarizes only on change. Summaries run through the configured AI provider (prompt v2) and persist as state v2 (v1 migrated in place, atomic tmp+fsync+rename, 0644). Each tick the rendered card — last command (▸), AI status (◆), model, stamp; empty segments omitted — is pushed unconditionally into the workspace description slot via `cmux workspace-action --action set-description` (pkg/cmux `SetDescription`), guarded against strictly newer state entries. `--once` runs a single discovery+summary pass and exits.
- `pkg/cmux`: `Tree`, `SessionsList`, `FocusPane`, `SetDescription` — tolerant JSON client over the cmux tree, hook-session listings, and workspace description writes (nullable `surface_id` as pointer, top-level `active` as its distinct flat shape), with tests over real-shaped fixtures.
- Global gitignore: `.omp/` so project-local state files never leak into commits.

### Changed
- `modules/ompwrap`: `cly omp summary` attaches directly under `omp` (outside the `omp y`
  namespace) so the daemon runs as a plain `cly omp summary`; `modules/omp/cmd.go` drops
  the Bubbletea TUI and its queueing wake-ups.
- `modules/omp/summary`: daemon works from any shell, not just inside cmux surfaces — the
  workspace flag is passed explicitly, so `CMUX_WORKSPACE_ID` is no longer required. On
  start it flips the right sidebar to the `omp-cards` custom sidebar (`--no-focus`) and
  prints a status line (`--once` reports the card it pushed or "nothing to show").
- `modules/omp/summary`: `cly omp summary` no longer blocks the terminal — it opens the
  right sidebar, forks a background watcher (pidfile + `--stop`), and returns; a second
  run is idempotent. `--foreground` keeps the old blocking loop.

## 2026-09-18 `o`/`cly omp` Routes Through Headroom

### Changed
- `modules/ompwrap`: `cly omp` (shell alias `o`) now launches omp through `headroom wrap omp` when headroom is on PATH — the Headroom proxy intercepts omp's Anthropic traffic and a marker-fenced `providers.anthropic.baseUrl` override is injected into `~/.omp/agent/models.yml` (pre-wrap file backed up; undo with `headroom unwrap omp`). omp args follow the wrapper's `--` separator; without headroom installed, behavior is unchanged (direct exec). `launchArgv` centralizes argv selection and is unit-tested for both branches plus the neither-binary error.
- New config toggle `modules.ompwrap.headroom` (default `true`): set `false` in `~/.config/cly/config.yaml` to launch omp directly even when headroom is installed; `CLY_MODULES_OMPWRAP_HEADROOM=0` works as an env override. Adds `pkg/config.GetBoolWithDefault` (unset-vs-false aware).

## 2026-08-31 omp Is the Default Agent

### Changed
- `modules/agent-session`: `omp` added as a default provider (`omp --resume {id}`) and is now `defaultProviderFallback` — `cly as save`, resume, and the TUI default to omp. Session-ID detection, cwd lookup, search indexing, and the active-session scan all cover `~/.omp/agent/sessions/` alongside `~/.pi` and `~/.claude`. `-p all` now resolves to the default provider instead of erroring with `unknown provider "all"`.
- `modules/ompwrap`: upgraded from bare pass-through to a full wrapper mirroring piwrap — `cly omp -n NAME` sets `$CLY_SESSION_NAME`, renames the cmux tab, and pre-creates `~/.omp/agent/sessions/-<encoded-cwd>/cly-<kebab-name>.jsonl` (omp v18 session-dir layout: single leading dash), then resumes it via `--resume <path>`. Gains `omp y` namespace; `cly omp y extensions install` ships the cly `/save` extension to `~/.omp/agent/extensions/`.
- Fish aliases regenerate unchanged (`o` → `cly omp`, `p` → `cly pi`); the real `omp` binary on PATH keeps its name.

### Added
- `modules/omp` — embedded `cly.ts` omp extension (imports `@oh-my-pi/pi-coding-agent`): `/save [name] [description="…"]` invokes `cly as save` with prefilled session id/name, plus `$CLY_SESSION_NAME` auto-apply on session start.
- `modules/pi/embedded/cly.ts` — pi extension `/save` fallback now also scans the omp session dir.

### Migrated
- `~/.config/cly/config.yaml`: `modules.agent_session.default_provider: pi` → `omp`.
- `~/.config/cly/sessions.json`: catalog entries now surface as provider `omp`; sessions whose jsonl files live only under `~/.pi` keep `pi` twins so `cly as resume -p pi <name>` still works.

## 2026-08-16 Location-Aware AI Model Failover

### Changed
- `pkg/ai` now builds every AI request as an ordered fallback chain: the location-selected model first, then all other configured providers. Any request failure logs the failed candidate and tries the next one; exhaustion returns a combined error.
- `modules/git-commits` now uses the shared AI client factory, so `git wip` can recover from a depleted or unavailable primary model without violating normal location-based selection.
- Added fallback-client and provider-order tests.

## 2026-05-22 Piwrap Pre-Creates Named Pi Session File
- Session ID: 019e5057-19ae-7ddc-a9e2-42abd19c8053
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-05-22T15-39-06-030Z_019e5057-19ae-7ddc-a9e2-42abd19c8053.jsonl
- Session Name: 2026-05-22-1255-pkg-result-and-envs
- Context Name: 2026-05-22-1255-pkg-result-and-envs

### Added
- `modules/piwrap/piwrap.go` — when `--name`/`-n` is set and the user didn't already pass `--session`/`--session=`, piwrap now computes `~/.pi/agent/sessions/<encodeCwd(cwd)>/cly-<kebab(name)>.jsonl`, `MkdirAll`s the parent, and prepends `--session <path>` to the args forwarded to `pi`. This makes `cly -n foo` reopen the same session every time in the same cwd. Bare UUIDs can't be used because pi treats `--session <id>` as a lookup that errors with `No session found matching '<id>'` when the id doesn't exist; only path-shaped values trigger create-on-miss.
- Helpers in the same file: `kebabCase` (ASCII lowercase, non-alnum runs collapse to `-`, trimmed), `encodeCwd` (mirrors pi's dir naming: strip leading `/`, replace `/`→`-`, wrap `--...--`), `buildSessionPath`, and `hasSessionFlag` (so user-supplied `--session` is respected).
- `modules/piwrap/piwrap_test.go` — `TestKebabCase`, `TestEncodeCwd`, `TestBuildSessionPath`, `TestHasSessionFlag` covering the new helpers. Existing `TestExtractName` left intact.

## 2026-05-03 Cly Diff Mockup Iterations (reader, progress bar, bead modal)
- Session ID: 019debac-3ef8-7350-a9d5-f44d32468028
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-05-03T02-30-27-320Z_019debac-3ef8-7350-a9d5-f44d32468028.jsonl
- Session Name: 2026-05-03-1927-opsx-commands-and-beads
- Context Name: 2026-05-03-1927-opsx-commands-and-beads

### Added
- `.agents/tmp/cly-diff-mockup.html` — single self-contained interactive mockup of `cly diff`. Slideshow reader (one diff card at a time), loading-bar progress with tick-per-event and cursor, left “old” / right “now” labels, clickable seek. Footer: `[⇤] [◀] [▶] [⇥]`. `⇥` gets blue fill + red count badge + pulse when unread-newer exists (replaces prior separate catch-up pill). Swipe gestures, keyboard arrows/Home/End/Space, demo drawer behind `⚙` with simulate buttons and auto-demo script.
- Bead-creation modal opened by `◆ bead` header button / `n` shortcut. Fields: title, description, type (bug/feature/task/chore/decision with mobile overflow menu), priority (P0–P4). Submit logs payload + toast. Maps to `bd create` flags (`bd -h` confirmed).
- Roving `tabindex` on segmented controls (`bf-type`, `bf-priority`) with explicit `tabindex="0"` on the selected option; arrow-left/right change selection and move focus within the group.
- Visible focus rings: white inset + dark gap + outer blue ring on selected seg buttons (so focus is visible against blue background); outer blue ring on picker button and other interactive elements.
- Context file `.agents/contexts/2026-05-03-1927-opsx-commands-and-beads.md` documenting the full design trajectory (rejected shapes, accepted shapes, WKWebView gotchas, dead code list, next steps).

### Changed
- Reader orientation flipped so left=oldest, right=newest (loading bar metaphor). `go(+1)` = older, `go(-1)` = newer; Home=oldest, End=newest; swipe-left=newer; nav-button disable conditions corrected (btnNewer/btnOlder IDs are historical, inverted from the arrow direction they now carry).
- `ensureDropdownVisible()` uses `setTimeout(…, 32)` instead of `requestAnimationFrame` because cmux’s WKWebView backgrounds the surface and throttles rAF, so the scroll callback never ran.
- Explicit `tabindex="0"` added on `modal-close`, `bf-file-btn`, `cancel`, `create` because WKWebView (cmux browser) skips native `<button>` in Tab order by default.

### Removed
- `▸ more` progressive-disclosure toggle in bead form. Triggered a broken DOM edit (dangling `</div>` from the removed wrapper was closing `.modal-body` prematurely and spilling `.modal-foot` outside the modal card); fixed.
- Context (file picker) and labels (chip input with autocomplete) fields from the bead form. Arrow-key navigation for these dropdowns could not be made to work reliably in WKWebView across attempts (document delegation, direct listeners on inputs, rAF vs setTimeout); user asked to delete the fields rather than keep debugging. JS helpers (`renderLabelSuggest`, `moveSuggestHl`, `renderFileList`, `moveFileHl`, `pickFile`, `toggleFilePicker`, `KNOWN_LABELS`, etc.) are still in the file but unreferenced.
- Floating keyboard-hint pill and standalone catch-up pill (replaced by the `⇥` button’s contextual blue/badge state + subtle bottom-right dim hint).

## 2026-05-03 New Bead Modal Tab Order and Context Default Fixes
- Session ID: 019def1e-761b-7709-8f77-64687de34bec
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-05-03T18-34-04-187Z_019def1e-761b-7709-8f77-64687de34bec.jsonl
- Session Name: 2026-05-03-1927-opsx-commands-and-beads
- Context Name: 2026-05-03-1927-opsx-commands-and-beads

### Changed
- `.agents/tmp/cly-diff-mockup.html` — added `tabindex="0"` to `#bf-file-btn` (context picker). Root cause: macOS Chromium/Safari with default keyboard-access settings skip `<button>` elements during Tab traversal unless they carry an explicit `tabindex="0"`. Every other button in the modal already had it; only the picker button relied on the default and was therefore skipped.
- `.agents/tmp/cly-diff-mockup.html` — `openBeadForm()` now defaults `bf.filePath` to the currently-viewed diff event's path (`events.find(e => e.id === currentId)?.path`) instead of always `null`. Falls back to `null` (global — no context) when no diff event is active. Context picker opens with the current file pre-selected.

## 2026-05-03 Beads TUI Module and Alias Opt-Out Annotation
- Session ID: 019dea79-4722-77c8-bc7d-a4918ba3a9ff
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-05-02T20-55-09-858Z_019dea79-4722-77c8-bc7d-a4918ba3a9ff.jsonl
- Session Name: 2026-05-03-0021-openspec-commands-and-beads
- Context Name: 2026-05-03-0021-openspec-commands-and-beads

### Added
- `modules/beads/cmd.go` — new Cobra module `cly beads` (alias `bd` cobra-level only; fish-alias emission suppressed via annotation). Subcommands `new`/`create`/`n`. RunE execs `bd create` with collected flags and prints the returned issue ID to stdout.
- `modules/beads/beads.go` — inline Bubbletea v2 form. Always-visible fields: `title` (textinput), `desc` (textarea), `type` (pill picker), `prio` (pill picker P0–P4), `labels` (textinput). Details section behind `ctrl+d` adds `acceptance`, `skills`, `context`, `design`, `notes`. `ctrl+r` toggles `--dry-run` with header badge. `ctrl+enter` submits (Kitty keyboard protocol required), `esc`/`ctrl+c` cancels. Validates required title; submits non-empty flags only. Preserves current type selection by name across `bd types --json` refresh.
- `modules/beads/picker.go` — reusable horizontal pill selector. Arrow keys + `ctrl+n/p` navigation, letter/digit quick-select with 800 ms auto-expiring buffer (tag-scoped `quickSelectExpireMsg` + generation counter so one picker's tick never clears another's buffer), backspace trims buffer, `setOptions` preserves selection by name.
- `modules/beads/state.go` — JSON state file at `~/.config/cly/beads/state.json` with `last_type` and `last_priority`. Best-effort read/write; saved on successful non-dry-run create; dry-run never overwrites.
- `modules/aliases/aliases.go` — new exported constant `AnnotationSkipAlias = "cly.alias.skip"`. Commands set this annotation on their cobra `Command` to suppress emission of both their primary and cobra aliases in `cly completion fish`, preventing shadowing of external binaries (e.g. the real `bd` beads CLI).
- `modules/aliases/aliases_test.go` — `TestSkipAnnotationDisablesAllAliases` covering the opt-out path.

### Changed
- `cmd/root.go` — registers the new `beads` module.
- `modules/beads/beads.go` — initial iteration used `textinput.ShowSuggestions` for type autocomplete; replaced with the custom pill picker after verifying in bubbles v2 source that suggestions only render when the current value is a strict prefix of a candidate (pre-filled defaults broke the UX). Type options filtered through an `allowedTypes` set so `bd types --json` cannot expand the picker past the curated 6 core types; custom types pass through.

### Removed
- `modules/beads/beads.go` — dropped `fNoInherit` field, `noInherit` model flag, `--no-inherit-labels` submission wiring, `boolView` helper, and `toggleBool` keybind. The toggle was dead weight without a `--parent` field (tier 3, intentionally out of scope).

## 2026-04-05 Charm Stack Skill Rewrite for v2
- Session ID: 2df1782c-6f24-4bc6-8be4-a3d56292c3c1
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-04-01T12-47-00-611Z_2df1782c-6f24-4bc6-8be4-a3d56292c3c1.jsonl
- Session Name: 2026-04-04-2100-oi-spell-checker
- Context Name: 2026-04-04-2100-oi-spell-checker

### Changed
- `.agents/skills/charm-stack/SKILL.md` — complete rewrite for Charm v2 (released Feb 2026). Covers new import paths (`charm.land/*/v2`), declarative `tea.View` return type, `tea.KeyPressMsg`/`tea.KeyReleaseMsg`, split mouse messages, Lipgloss v2 color model (`LightDark` replaces `AdaptiveColor`), Bubbles v2 functional options and getter/setter API, Huh v2 integration, and v1-to-v2 migration reference table.

## 2026-03-30 Fix gc Git Commits Path Doubling and Continue-on-Error
- Session ID: 1b0f6310-6e22-4b78-b38e-ef6b01d8d629
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-03-30T17-56-30-795Z_1b0f6310-6e22-4b78-b38e-ef6b01d8d629.jsonl
- Session Name: 2026-03-30-1527-pi-tree-tui-tests
- Context Name: 2026-03-30-1527-pi-tree-tui-tests

### Fixed
- `gc` (git-commits) failed with a doubled path prefix when run from a subdirectory of the repo. `gitExec`/`gitOutput`/`gitRawOutput` and `git apply` now set `cmd.Dir` to the repo root via a new `repoRoot()` helper (`git rev-parse --show-toplevel`) in `changeset.go`.

### Changed
- On commit failure, `Execute()` now skips the failing group (unstages partial staging) and continues with remaining commits instead of rolling back everything. `CommitResult` gains `Skipped` and `Err` fields.
- `pipeline.go` prints `✗ SKIP` for failed groups and shows `Done! Created N/M commits.` summary. Error is returned only after all results are printed.
- Added `SilenceUsage: true` to the `git-commits` cobra command so the usage block no longer prints on runtime errors.

## 2026-03-30 Pi-Tree Enter Key Opens Sessions
- Session ID: 49cd5a12-5947-4118-96f8-1d611b7af6fe
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-03-30T13-32-19-031Z_49cd5a12-5947-4118-96f8-1d611b7af6fe.jsonl
- Session Name: 2026-03-30-1521-pi-tree-tui-tests
- Context Name: 2026-03-30-1521-pi-tree-tui-tests

### Fixed
- `modules/pi-tree/tui.go`: Enter key now opens the selected session in an existing or new workspace. Previously the `enter` case only handled history view and did nothing in the normal tree view.

## 2026-03-30 Dotfiles Eval Subcommand

- Session ID: d75e5d8b-bb1c-4cee-b1f2-363e99c975a6
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-03-30T13-30-38-552Z_d75e5d8b-bb1c-4cee-b1f2-363e99c975a6.jsonl
- Session Name: 2026-03-30-1521-pi-tree-tui-tests
- Context Name: 2026-03-30-1521-pi-tree-tui-tests

### Added
- `cly dotfiles eval [src]` — re-applies a single mapping from `dotfiles.conf` by source path (arg or stdin); handles both `.jsonc -> .json` copies and regular symlinks; matches by full path or basename

## 2026-03-27 cmux Integration Package

- Session ID: c3c7de12-52fa-42d4-a8bf-e4134644345a
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-03-27T03-52-19-359Z_c3c7de12-52fa-42d4-a8bf-e4134644345a.jsonl
- Session Name: 2026-03-27-1601-dotfiles-lock-cmux
- Context Name: 2026-03-27-1601-dotfiles-lock-cmux

### Added
- `pkg/cmux` — reusable cmux terminal multiplexer integration package with `Available()`, `Notify(ctx, title, body)`, `SetStatus(ctx, key, value, ...opts)`, `ClearStatus(ctx, key)`; all methods no-op when `CMUX_WORKSPACE_ID` is unset
- `cmux.Notify` call at end of `modules/dotfiles` `runSync` as reference usage — sends "Sync complete" notification when inside cmux

## 2026-03-27 Dotfiles Lock File for Stale Artifact Cleanup
- Session ID: 676b1c93-f202-4e02-ad7e-f0930a52789f
- Session File: /Users/yuri/.pi/agent/sessions/--Users-yuri-Workdir-Yuri-cly--/2026-03-27T12-52-24-946Z_676b1c93-f202-4e02-ad7e-f0930a52789f.jsonl
- Session Name: 2026-03-27-1601-dotfiles-lock-mux
- Context Name: 2026-03-27-1601-dotfiles-lock-mux

### Added
- `modules/dotfiles/lock.go` — lock file system at `~/.local/share/cly/dotfiles/dotfiles.lock` tracking all applied artifacts (symlinks, jsonc copies, jobs, install commands, op mappings) across runs
- `modules/dotfiles/lock_test.go` — 9 tests for lock build, diff detection, and JSON round-trip
- `RemoveJobByName(name string)` in `jobs.go` — removes a single launchd job by name (plist + script + once-state)
- `RemoveJsoncCopy(m Mapping) bool` in `jsonc.go` — deletes generated JSON destination file
- `RemoveOpMapping(m OpMapping) bool` in `op.go` — deletes injected 1Password destination file
- `--no-it` flag on `cly dotfiles` — skips interactive prompts for non-interactive use

### Changed
- `cly dotfiles` now diffs lock on every run: auto-removes stale symlinks, jsonc copies, jobs, and op mapping files when their entries are deleted from `dotfiles.conf`
- Removed install commands trigger a prominent red interactive banner requiring Enter to continue (user must manually undo; bypassable with `--no-it`)

## 2026-03-12

### Added
- `cly zs` — interactive Zellij smart sessionizer that combines existing sessions, zoxide directories, and optional layout selection

## 2026-03-03

### Added
- `cly agents start` background process model with PID/status files under `~/.config/cly/`
- `cly agents add [repo]` to register repositories in global config (`~/.config/cly/agents.yaml`)
- `cly agents logs` with `--tail` and `--follow` for daemon log inspection

### Changed
- Replaced `cly agents run` with `cly agents sync [repo]` as one-shot sync + exit
- `cly agents` now stores global settings and tracked repos in `~/.config/cly/agents.yaml`
- Daemon sync now runs across configured repos on a periodic loop, enabling newly added repos without restart

### Removed
- `cly agents configure` command
- Legacy socket-based daemon control path

## 2026-02-13

### Added
- `cly agents` module — syncs `.agents/` configs to IDE directories (.claude, .opencode, .crush)
- `cly agents configure` command — bootstraps `agents.yaml` config (`--local` for project-level)
- Bidirectional sync — edits in target dirs (`.claude/`, `.opencode/`) sync back to `.agents/` for non-transformed files
- Daemon mode with fsnotify file watching, debounced sync, and reverse sync for target dirs
- JSONC→JSON transform with env var interpolation and comment stripping
- SKILL.md allowed-tools stripping for OpenCode
- Unix socket daemon with status/stop commands
- `--dry-run`, `--global`, `-i` flags for sync control

### Changed
- Config format switched from `ai.json` (JSONC) to `agents.yaml` (YAML)
- No config = no sync — sync is opt-in per scope (requires `agents.yaml` to exist)
- Simplified global source dirs — removed `~/.config/ai`, only `~/.agents/`

## [1.0.4] - 2025-12-22

- fix: backup commands now create ~/Workdir if it doesn't exist
- chore: reorganize release command to .claude/commands

## [1.0.3] - 2025-12-22

- refactor: centralize dotfiles_dir configuration at app level
- fix: add sudo permissions to install script for system-wide installation
- refactor: improve config resolution in dotfiles and helpy modules
- chore: add release command documentation

## [1.0.2] - Previous Release

Initial stable release with core functionality.
