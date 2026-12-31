# Git workspace sync

Run `cly update` from a source installation to build both `cly` and
`cly-git-wrapper`. The latter must be on PATH as `git`, in front of system
Git, or launched from a small script named `git`. DotFiles supplies that script.
The wrapper can run without `cly`.

In `~/.config/cly/config.yaml` (or `config.local.yaml` if present), opt in by
origin. SSH and HTTPS URLs identify the same GitHub project.

```yaml
modules:
  git:
    protect_force_push: true
    sync:
      pull: true
      repositories:
        - github.com/your-account/your-repository
```

Protection defaults on. The wrapper rewrites `git push -f` and `--force` to
`--force-with-lease --force-if-includes`. The explicit `-ff` escape hatch
requests raw force. The wrapper only dispatches when the first argument is
`pull` or `push`. Other Git invocations run normally.

Pull defaults off. When enabled, `git pull origin --rebase` and
`git pull origin main --rebase` on main tracking origin/main run
`cly git sync`. Other branches, remotes, explicit recursion flags, and
unsupported arguments use native Git. So does an unavailable or incompatible
cly. Once a managed operation starts, errors stop it.

- `cly git sync --dry-run` inspects local state against cached upstream refs.
- `cly git sync` reconciles main locally. It never pushes.
- `cly gc --sync` creates local AI commits first and then reconciles them.
- `cly gc --yolo --sync` also stages all eligible changes and publishes
  managed children before the parent. Retry the same command after restoring
  connectivity, even with no new edits. AI is still required for new file edits.
- Append `--no-sync` to a wrapped pull or gc command (including a `git wip`
  alias) to bypass synchronization once. `CLY_GIT_NO_SYNC=1` also bypasses it.
  Bypassing synchronization does not disable the normal push in `--yolo`.

Only initialized, direct submodules on main under the same GitHub account
or explicitly listed by remote qualify. Unchanged dependencies follow
the recorded revision. A checkout behind that revision cannot automatically
downgrade the parent. Keep intentional pins, branch changes and submodule
additions or removals separate from automatic sync.

If a merge or rebase hits file conflicts, the command reports Git's error
and attempts to abort its own operation. Successful earlier commits and
pushes remain in place. Inspect `git status` in each affected repository and
`git for-each-ref refs/cly/backups/` for the previous tips. Resolve genuine
conflicts manually in the affected repository, then rerun the sync.
