package gitcommits

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/yurifrl/cly/pkg/ai"
	"github.com/yurifrl/cly/pkg/config"
	"github.com/yurifrl/cly/pkg/gitsync"
	"github.com/yurifrl/cly/pkg/llm"
	"github.com/yurifrl/cly/pkg/style"
)

type pipelineOpts struct {
	DryRun      bool
	Yes         bool
	All         bool
	JSON        bool
	NoVerify    bool
	Push        bool
	Sync        bool
	Strategy    string
	Planner     string
	NoJev       bool
	Prompt      string
	Ignored     bool
	NoSubmodule bool
}

const (
	StrategyFile = "file"
	StrategyLine = "line"
)

var errAborted = errors.New("commit cancelled")

func runPipeline(cmd *cobra.Command, opts pipelineOpts) error {
	// Validate strategy
	strategy := opts.Strategy
	if strategy == "" {
		strategy = StrategyFile
	}
	if strategy != StrategyFile && strategy != StrategyLine {
		return fmt.Errorf("unknown strategy %q — use 'file' or 'line'", strategy)
	}

	// Verify git binary exists
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git not found in PATH — install git first")
	}
	commandRoot = repoRoot()
	defer func() { commandRoot = "" }()

	// Only the outer invocation owns synchronization. Children make ordinary
	// local commits, and a failed remote must never block those commits.
	var workspace *gitsync.Workspace
	if opts.Sync {
		var err error
		workspace, err = gitsync.Open(repoRoot())
		if err != nil {
			return err
		}
	}
	return runWorkspace(opts, strategy, workspace)
}

func runWorkspace(opts pipelineOpts, strategy string, workspace *gitsync.Workspace) error {
	preview := opts.DryRun || opts.JSON
	if workspace != nil && !preview {
		fmt.Fprintln(os.Stderr, "[cly] Managed sync after local commits (bypass with --no-sync)")
		if err := workspace.Prepare(); err != nil {
			return err
		}
	} else if !preview {
		// A plain git wip must not stage conflict markers or commit someone
		// else's staged resolution while a merge or rebase is paused.
		if err := gitsync.CheckOperation(repoRoot()); err != nil {
			return err
		}
	}
	opts.Sync = workspace != nil
	var childrenErr error
	if !opts.NoSubmodule {
		childrenErr = prepareSubmodules(opts, workspace)
		if childrenErr != nil && !opts.Sync {
			return childrenErr
		}
	}

	localErr := commitLocal(opts, strategy)
	if errors.Is(localErr, errAborted) {
		return childrenErr
	}
	if !opts.Sync && localErr != nil {
		return localErr
	}
	if opts.Sync && errors.Is(localErr, errNoStagedChanges) {
		// A previous run may have committed successfully but failed to push.
		localErr = nil
	}
	if err := errors.Join(childrenErr, localErr); err != nil {
		return fmt.Errorf("local commit errors (skipped sync and push): %w", err)
	}
	if preview {
		return nil
	}
	if workspace != nil {
		if err := workspace.RecordLocal(); err != nil {
			return fmt.Errorf("record local submodules (skipped sync and push): %w", err)
		}
		if err := workspace.Sync(opts.Push); err != nil {
			return fmt.Errorf("sync failed after local commits: %w", err)
		}
		return nil
	}
	if opts.Push {
		branch, err := gitOutput("rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return fmt.Errorf("failed to get current branch: %w", err)
		}
		fmt.Println(style.BlueStyle.Render(fmt.Sprintf("🚀 Pushing to %s...", branch)))
		if out, err := gitExecPush("push", "origin", branch); err != nil {
			return fmt.Errorf("git push failed: %s: %w", strings.TrimSpace(out), err)
		}
		fmt.Println(style.GreenStyle.Render("✓ Pushed!"))
	}
	return nil
}

func commitLocal(opts pipelineOpts, strategy string) error {
	if opts.DryRun || opts.JSON {
		restore, err := usePreviewIndex()
		if err != nil {
			return err
		}
		defer restore()
	}
	// Skip the AI config (including secret resolution) on a clean retry.
	preStaged, err := stagedFiles()
	if err != nil {
		return fmt.Errorf("failed to inspect staged files: %w", err)
	}
	cs, err := collectChangeset(opts.All, opts.Sync || opts.NoSubmodule)
	if err != nil {
		return err
	}
	fmt.Printf("   Found %d file(s) (%s)\n", len(cs.Files), humanSize(changesetSize(cs)))

	// Load config
	batchSize := defaultBatchSize
	timeout := defaultTimeout
	maxGroups := 8
	customPrompt := opts.Prompt
	plannerMode := opts.Planner
	var ignorePatterns []string

	cfg := config.Get()
	if cfg != nil {
		if mod, ok := cfg.Modules["git-commits"]; ok {
			if bs, ok := mod["batch_size"]; ok {
				if v, ok := bs.(int); ok && v > 0 {
					batchSize = v
				}
			}
			if t, ok := mod["timeout"]; ok {
				if v, ok := t.(int); ok && v > 0 {
					timeout = time.Duration(v) * time.Millisecond
				}
			}
			if mg, ok := mod["max_groups"]; ok {
				if v, ok := mg.(int); ok && v > 0 {
					maxGroups = v
				}
			}
			if sp, ok := mod["split_prompt"]; ok {
				if v, ok := sp.(string); ok && v != "" && customPrompt == "" {
					customPrompt = v
				}
			}
			if p, ok := mod["planner"]; ok {
				if v, ok := p.(string); ok && v != "" {
					plannerMode = v
				}
			}
			if ig, ok := mod["ignore"]; ok {
				switch v := ig.(type) {
				case []interface{}:
					for _, item := range v {
						if s, ok := item.(string); ok {
							ignorePatterns = append(ignorePatterns, s)
						}
					}
				case []string:
					ignorePatterns = append(ignorePatterns, v...)
				case string:
					for _, s := range strings.Split(v, ",") {
						if s = strings.TrimSpace(s); s != "" {
							ignorePatterns = append(ignorePatterns, s)
						}
					}
				}
			}
		}
	}

	if !opts.Ignored && len(ignorePatterns) > 0 {
		removed, err := filterIgnored(cs, ignorePatterns, preStaged)
		if err != nil {
			return err
		}
		if len(removed) > 0 {
			fmt.Printf("   %s %d ignored file(s) (use --ignored to include):\n", style.YellowStyle.Render("⏭"), len(removed))
			for _, p := range removed {
				fmt.Printf("     - %s\n", p)
			}
			if len(cs.Files) == 0 {
				return fmt.Errorf("%w after applying ignore patterns", errNoStagedChanges)
			}
		}
	}

	// An automatic pointer-only commit can reuse the child commit subjects.
	// Keep interactive revisions and explicit planner instructions on the AI path.
	reuseSubjects := opts.Yes && strategy == StrategyFile && !opts.Sync && !opts.NoSubmodule &&
		customPrompt == "" && opts.Planner == "" && !opts.NoJev && cs.onlySubmoduleUpdates()
	var indexTree string
	if opts.Sync || opts.NoSubmodule || reuseSubjects {
		indexTree, err = gitOutput("write-tree")
		if err != nil {
			return fmt.Errorf("snapshot staged files: %w", err)
		}
	}

	ctx := context.Background()
	planCfg := PlannerConfig{
		Timeout:      timeout,
		CustomPrompt: customPrompt,
		Strategy:     strategy,
		MaxGroups:    maxGroups,
	}

	// Planner selection: flag overrides config; default jev. --no-jev skips
	// the jev attempt entirely and uses the chat planner.
	if opts.NoJev {
		plannerMode = PlannerChat
	}
	if plannerMode == "" {
		plannerMode = PlannerJev
	}
	if plannerMode != PlannerChat && plannerMode != PlannerJev {
		return fmt.Errorf("unknown planner %q — use 'chat' or 'jev'", plannerMode)
	}
	if plannerMode == PlannerJev && strategy == StrategyLine {
		return fmt.Errorf("planner %q works on whole files — use --strategy file", PlannerJev)
	}

	var raw *RawPlan
	var client llm.Client
	var batches []Batch
	if reuseSubjects {
		paths := make([]string, len(cs.Files))
		group := RawGroup{Type: "chore"}
		for i, f := range cs.Files {
			paths[i] = f.Path
			group.Items = append(group.Items, RawItem{File: f.Path})
		}
		group.Title, group.Body, err = gitsync.SubmoduleMessage(repoRoot(), paths)
		if err != nil {
			return fmt.Errorf("summarize staged submodules: %w", err)
		}
		fmt.Println("[cly] Reusing submodule commit subjects")
		raw = &RawPlan{Groups: []RawGroup{group}}
	} else {
		client, err = ai.NewClientWith(ai.LookupModuleOverride("git-commits"))
		if err != nil {
			return fmt.Errorf("failed to create AI client: %w\nCheck the configured AI providers and their credentials", err)
		}
		fmt.Printf("⏳ Analyzing changes... (AI: %s)\n", activeLLMSummary())
		// Jev works directly on files. Only the chat planner consumes batches.
		if plannerMode == PlannerChat {
			if strategy == StrategyLine {
				batches = BuildLineBatches(cs, batchSize)
			} else {
				batches = BuildBatches(cs, batchSize)
			}
			if len(batches) > 1 {
				fmt.Printf("   Split into %d batches\n", len(batches))
			}
		}
	}

	var plan *CommitPlan
	for {
		if raw == nil {
			fmt.Println(style.BlueStyle.Render(fmt.Sprintf("🤖 Planning split (planner: %s)...", plannerMode)))
		}
		if raw == nil && plannerMode == PlannerJev {
			jevCfg := JevPlannerConfig{
				Timeout:  timeout,
				Feedback: planCfg.CustomPrompt,
			}
			p, err := PlanJev(ctx, cs.Files, jevCfg)
			if err != nil {
				return fmt.Errorf("jev planning failed: %w", err)
			}
			if err := FillMessages(ctx, p, client, timeout, planCfg.CustomPrompt); err != nil {
				return fmt.Errorf("commit message generation failed: %w", err)
			}
			raw = p
		}
		if raw == nil {
			p, err := PlanSplit(ctx, batches, client, planCfg)
			if err != nil {
				return fmt.Errorf("chat planning failed: %w", err)
			}
			raw = p
		}

		// Step 4: Validate and heal
		var validateErr error
		skipHeal := customPrompt != ""
		if strategy == StrategyLine {
			plan, validateErr = ValidateLinePlan(raw, cs)
		} else {
			plan, validateErr = ValidatePlan(raw, cs, skipHeal)
		}
		if validateErr != nil {
			return fmt.Errorf("plan validation failed: %w", validateErr)
		}

		// Step 5: Preview
		if opts.JSON {
			return RenderJSON(plan)
		}

		var planSize int64
		for _, g := range plan.Groups {
			planSize += groupSize(g)
		}
		fmt.Print(RenderPlan(plan))
		fmt.Println(style.SubtleStyle.Render(fmt.Sprintf("   total commits size: %s", humanSize(planSize))))

		if opts.DryRun {
			fmt.Println(style.YellowStyle.Render("(dry run — no changes made)"))
			return nil
		}

		if opts.Yes {
			break // Auto-confirm, proceed to execute
		}

		// Interactive: Y/n/revise
		result := Confirm()
		switch result.Action {
		case ConfirmYes:
			goto execute
		case ConfirmNo:
			fmt.Println("Aborted.")
			return errAborted
		case ConfirmRevise:
			// Append the user's guidance and re-plan
			fmt.Println()
			planCfg.CustomPrompt = buildRevisionPrompt(planCfg.CustomPrompt, plan, result.Prompt)
			raw = nil
			continue
		}
	}

execute:
	if indexTree != "" {
		current, err := gitOutput("write-tree")
		if err != nil {
			return fmt.Errorf("check staged files: %w", err)
		}
		if current != indexTree {
			return fmt.Errorf("staged files changed during commit planning, retry with the updated index")
		}
		plan.indexTree = indexTree
	}
	// Step 6: Execute
	fmt.Println(style.BlueStyle.Render(fmt.Sprintf("⚡ Creating %d commits...", len(plan.Groups))))
	var results []CommitResult
	if strategy == StrategyLine {
		results, err = ExecuteLine(plan, cs, opts.NoVerify)
	} else {
		results, err = Execute(plan, opts.NoVerify)
	}
	if err != nil && indexTree != "" {
		// Successful groups are already in HEAD. Reinstating the reviewed
		// index leaves the other changes staged, even for partially staged files.
		if out, restoreErr := gitExec("read-tree", indexTree); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore staged snapshot %s: %s: %w", indexTree, out, restoreErr))
		}
	}
	// Don't return err yet — print results first, then report at the end

	// Print results
	fmt.Println()
	successCount, skippedCount, failedCount := 0, 0, 0
	for _, r := range results {
		if r.Failed {
			err = errors.Join(err, fmt.Errorf("%s: %w", r.Title, r.Err))
			failedCount++
			fmt.Printf("%s %s (%d files): %v\n",
				style.RedStyle.Render("✗ FAIL"),
				r.Title,
				r.Files,
				r.Err)
			continue
		}
		if r.Skipped {
			skippedCount++
			fmt.Printf("%s %s (%d files): already applied by an earlier commit\n",
				style.SubtleStyle.Render("⏭ SKIP"),
				r.Title,
				r.Files)
			continue
		}
		fmt.Printf("%s %s (%d files, %s)\n",
			style.GreenStyle.Render("✓ "+r.SHA),
			r.Title,
			r.Files,
			humanSize(r.Size))
		successCount++
	}
	switch {
	case err != nil && failedCount == 0:
		return err
	case failedCount > 0:
		fmt.Printf("\n%s\n", style.YellowStyle.Render(fmt.Sprintf(
			"Created %d/%d commits; %d failed, %d skipped.",
			successCount, len(results), failedCount, skippedCount)))
	case skippedCount > 0:
		fmt.Printf("\n%s\n", style.GreenStyle.Render(fmt.Sprintf(
			"Done! Created %d/%d commits; %d skipped (already applied by an earlier commit).",
			successCount, len(results), skippedCount)))
	default:
		fmt.Printf("\n%s\n", style.GreenStyle.Render(fmt.Sprintf("Done! Created %d/%d commits.", successCount, len(results))))
	}

	return err
}

// buildRevisionPrompt creates a new custom prompt that includes the previous plan
// as context so the LLM can revise it based on user feedback.
func buildRevisionPrompt(existingPrompt string, previousPlan *CommitPlan, userFeedback string) string {
	var b strings.Builder

	if existingPrompt != "" {
		b.WriteString(existingPrompt)
		b.WriteString("\n\n")
	}

	// Show the previous plan so the LLM knows what to revise
	b.WriteString("PREVIOUS PLAN (revise based on user feedback below):\n")
	for i, g := range previousPlan.Groups {
		b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, g.Title))
		for _, f := range g.Files {
			b.WriteString(fmt.Sprintf("     - %s\n", f.Path))
		}
	}

	b.WriteString("\nUSER FEEDBACK: ")
	b.WriteString(userFeedback)

	return b.String()
}
