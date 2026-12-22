---
name: cli-worker-dispatch
description: >-
  Delegate substantial coding, debugging, testing, repository exploration,
  data or document processing, and structured source verification to local
  Codex CLI workers. Use from any host agent with shell access for read-only
  tasks, direct edits, isolated Git worktrees, or multi-account routing and
  diagnostics. The host writes user-facing prose. Dispatched workers execute
  their assigned tasks directly and never dispatch again.
---

# Dispatch local Codex workers

## Identify your role first

- **Host** — Any agent with local command execution can coordinate work, including a top-level Codex session. The host scopes the task, reviews the results and writes all user-facing prose, including reports, papers and replies.
- **Worker** — If this dispatcher launched you, perform your assignment directly. A nonempty `CLI_WORKER_DISPATCH_ACTIVE` marks a worker. Leave it in place. The wrapper permits only `--help`, `-h`, `help` and `--version` in workers. A host's `CODEX_THREAD_ID` alone permits normal dispatch.

## Locate the launcher

Resolve [scripts/dispatch.sh](scripts/dispatch.sh) relative to the directory containing **this SKILL.md**. Use its absolute path even if the skill is installed through a symlink. Keep the project as the working directory. The launcher needs Bash, Python 3.9+ with POSIX support and a local `codex` on PATH. A worker also needs a logged-in Codex account.

In the examples, substitute the loaded skill's directory for `SKILL_DIR` and the target project for `PROJECT`. Keep an explicit `DISPATCH_BIN` override if provided. If the host starts a new shell for each command, supply the paths again in that call.

```bash
SKILL_DIR='/absolute/path/to/cli-worker-dispatch'
DISPATCH_BIN="${DISPATCH_BIN:-$SKILL_DIR/scripts/dispatch.sh}"
PROJECT="$PWD"
"$DISPATCH_BIN" --version
"$DISPATCH_BIN" doctor --fast
```

`doctor --fast` reads cached status. If status is unknown, `route --explain --json` checks the selection without reserving an account. See [usage and troubleshooting](references/usage.md) for account management, cooldowns, flags, session handling and parallel examples.

## Delegate by default (偷懒原则)

1. For substantial non-prose work, use the host's available project context and at most two small orientation reads. Delegate exploration first if the scope is unclear. If the change is already scoped, send implementation and tests together.
2. Give the worker the objective, allowed files, constraints, and verification steps. Request compact findings such as `file:line` bullets, JSON, a table, or changed paths with test results. Have it save large raw outputs separately.
3. Use the host's available tools for interactive browser actions and image generation. Delegate code, data processing, source checks, asset retrieval and QA when the worker has the required access. Attach relevant local images with `--image`.
4. Respect the user's delegation preferences and the host's permissions. Work directly for trivial edits or targeted reads when dispatch would take longer, or when the launcher, a required capability or an eligible account is unavailable.
5. Check the exit code, outputs, diffs and test results before reporting or integrating changes. If a writable run fails, inspect its changes before retrying.

| Mode | Use | Constraints |
| --- | --- | --- |
| `--mode ro` (default) | Explore, review, or verify sources. | Rejects `--network` and `--add-dir`. The wrapper can still update its cache and write requested output files. |
| `--mode write` | Implement and test in a Git or non-Git directory. | One writer per `--dir` and `--add-dir`. No automatic account switch once execution starts. |
| `--mode worktree` | Run independent writers in isolated Git worktrees. | Locks shared `--add-dir` paths. Use fresh sessions for parallel work. Inspect results with `worktree list --json`. |

For example, run a read-only inspection from the project directory. Use a unique writable output path per worker. When the host forbids output files, omit both `--quiet` and `--out` and capture stdout if cache writes are allowed.

```bash
"$DISPATCH_BIN" codex --dir "$PROJECT" --mode ro --ephemeral --effort medium \
  --idle-timeout 300 --quiet --out "/path/to/scratch/layout.txt" \
  --prompt 'Locate the entry points and test commands. Return file:line bullets only.'
```

For a writable task, use `--mode write` and specify the requested changes and checks. Enable `--network` only for authorized shell networking in writable modes. Use `--web-search live` (or `--search`) for web lookup in any mode. Allow long-running commands to finish using the host's wait or polling mechanism.

## Protect the host and workspace

- The wrapper uses `-a never -s <sandbox> -c 'approval_policy="never"'`. Keep worker permissions within the host's authorization. Use a fresh session by default. To continue work, identify the worker's exact session and account. Avoid resuming the host's own conversation. Resuming can persist the worker's approval policy. Use `--fork` to preserve the original session.
- Never print or log `auth.json` contents. For a non-default slot, set `CODEX_HOME` to that slot's directory when logging in or out. Protect the primary `~/.codex` directory.
- For parallel edits use separate worktrees. Give each worker distinct output and log paths. To edit the dispatcher through a worker, run a frozen copy of `scripts/` outside the skill directory so the active launcher stays intact.
