# Codex worker usage and troubleshooting

## Account routing

The dispatcher discovers `~/.codex` as `acc1` and `~/.codex-<name>` as named slots. Symlink aliases share a login cache, cooldown and active worker count. The dispatcher reserves management words such as `auto`, `enable`, `disable`, `list`, `status`, `cleanup`, `help`, `all`, `default`, `validate`, `show` and `explain`.

| Selection | Behavior |
| --- | --- |
| `--account auto` (default) | Ignore disabled slots. Prefer ready accounts with fewer active workers, breaking ties by priority. Acquire a lease and switch accounts on eligible failures. Use `--no-spread` to ignore active counts or `--no-failover` to prevent switching. |
| `--account <slot>` | Pin an enabled account and acquire a lease. Stay on that account. |
| `--home <dir>` | Use the specified `CODEX_HOME` directly. Bypass discovery, leases, disabled checks and cooldown routing. |

`--account <display-name>` (e.g. `--account "研究 Team"`) checks exact slot names and aliases first, then the account manager's non-secret `slot_account_names.json` index. Ambiguous names list the matching slots. The same lookup applies to `account` and `--slot`. `init` requires a physical slot name.

Priority runs from the manual preference to `CODEX_PRIORITY` or the `priority` file, then `acc3`, `acc1`, `acc2`, then remaining slots alphabetically. Login status is checked lazily and cached for `CODEX_LOGIN_CACHE_TTL` seconds (default 60).

- Configuration lives in `$XDG_CONFIG_HOME/cli-worker-dispatch` (default `~/.config/cli-worker-dispatch`). The `disabled` file persists parked slots and their aliases without deleting account files. `CODEX_DISABLED` adds a comma- or whitespace-separated list for the current environment.
- State, including `preferred_codex_slot`, lives in `$XDG_CACHE_HOME/cli-worker-dispatch` (default `~/.cache/cli-worker-dispatch`). `account enable <slot>` and manual prioritization clear that slot's cooldown. `account auto` resets preferences and cooldowns while keeping the disabled list.

## Failure handling

| Condition | Automatic routing behavior |
| --- | --- |
| Context limit, invalid CLI options or model, generic 403, sandbox or third-party OAuth error | Stop without cooling the account. |
| Overload, stream interruption or server error | Retry the same slot with bounded backoff when safe. No account cooldown. |
| Quota, rate limit or missing authentication | Apply a 10-minute cooldown by default. |
| Billing, revoked refresh token, permanent 401 or deactivated workspace | Apply a 24-hour cooldown by default. |
| All eligible accounts cooling | Try the earliest recovery by default. `--fail-fast-cooling` exits with status 75. `--wait-ready` waits, optionally bounded by `--total-timeout`. |

Explicit retry times take precedence within 60 seconds to 7 days. Ambiguous abbreviations such as CST use the default. Longer existing cooldowns survive unless reset. The classifier ignores assistant prose, quoted prompts and unrelated tool output.

Account failover stops after a direct write starts. For worktrees, any completed work, Git modifications or unconfirmed progress can stop replay. Inspect `worktree list --json` and the diff before deciding whether to retry. An already completed edit can survive a failed command.

## Timeouts and output

- For ordinary work, use `--idle-timeout 300` and let the host wait or poll the running job. `--timeout` sets a hard limit on each attempt. `--total-timeout` covers waiting and retries. Timeouts return 124 and terminate the worker process group.
- Prefer `--quiet --out <scratch_file>` with separate files per worker. Add `--mkdir` to create missing parents. The wrapper publishes the result atomically before replaying output. `--out` and `--log` reject symlink and directory targets and check for case-insensitive collisions.
- `--json` emits JSONL events, buffered across automatic failover. `--quiet` or `-q` suppresses successful output. `--log` records all attempts in a mode-0600 file, including interrupted attempts. Keep raw API responses and large outputs in temporary files.
- When failures exceed 160 lines or 20 KiB, the wrapper shows up to 80 lines and 10 KiB per stream. Full automatic logs live under the state directory's `logs/` and are pruned periodically to 7 days or 50 files. `CODEX_DISABLE_AUTO_LOGS=1` disables automatic retention.
- `logs list --json` lists failures newest first with paths, modification times and per-attempt diagnostics. Missing or unreadable metadata appears as `"sidecar": null`. Use `logs show <id>` for raw output.

## Attempt telemetry

Each worker attempt writes one private, atomic `telemetry_<timestamp>_<unique>.json` file in `$XDG_CACHE_HOME/cli-worker-dispatch/logs/` (default `~/.cache/cli-worker-dispatch/logs/`). The account manager reads these files locally. Set `CODEX_TELEMETRY_ENABLED=0` to disable collection (default `1`). `CODEX_TELEMETRY_MAX_FILES` sets the retention count (default `500`). Writes and cleanup are best effort, independent of failure logs and `CODEX_DISABLE_AUTO_LOGS`.

Schema v1 (`kind=attempt_telemetry`) records UTC time, attempt and slot identifiers, mode, worker outcome before publication, exit code, duration, diagnostic category, HTTP status and retry count (zero-based within a slot). It also records requested and observed model and effort, provider, tier, token counts, time to first token, turn completion, evidence source and mismatch or fallback flags. Only `--json` enables bounded event parsing. Missing measurements stay null. A mismatch requires both values. Fallback indicates a mismatch or an explicit event signal.

Telemetry uses allowlisted identifiers and numeric or boolean measurements. It excludes prompts, replies, reasoning text, tool output, headers, email addresses, credentials and error messages. Collection never opens authentication files or session history and never sends network requests. Routing and replay ignore telemetry. Existing raw failure logs can still contain worker output.

## Worker options

- Use `--model` and `--profile` to override the worker model and profile. `--effort` (alias `--reasoning`) accepts `low`, `medium`, `high`, `xhigh`, `max`, `ultra` or `persistent`. Choose `medium` for straightforward exploration.
- `init` defaults to `gpt-6.3-astra`, `max` effort and the HTTP-only `chatgpt-http` provider. Use `--transport ws` for native WebSocket defaults or `--tier priority` (alias `--fast`) for priority service. `--repair` restores permissions and shared `AGENTS.md` and `rules` links without editing `config.toml`.
- `--network` enables shell networking for writable runs. `--web-search` accepts `live`, `indexed`, `cached` or `disabled` independently of shell networking. `--search` means `--web-search live`.
- Resolve paths from the calling shell's current directory. Repeat `--add-dir` to grant additional writable roots on fresh write or worktree runs. Repeat `--image` for attachments. `--output-schema` checks the JSON schema file before acquiring leases.
- `--resume <uuid|name|last>`, `--resume-id <id>` and `--fork <id>` require a pinned account or home. Prefer an exact worker ID. `--resume-all` searches across directories. `--ephemeral` skips session persistence. Worktree mode rejects resumed and ephemeral sessions.
- `--dry-run` previews a route and redacts the prompt unless `--show-prompt` is set. `--prompt -` reads stdin once before leasing and replays the same bytes on failover.

## Dispatch recipes

Use the absolute `DISPATCH_BIN` from [SKILL.md](../SKILL.md). Choose individual commands. Substitute the actual paths, account names and IDs. Use `WORKTREE_ID` from `worktree list` and `WORKER_SESSION_ID` from the specific worker you intend to continue. Run account changes or worktree cleanup only when authorized.

```bash
# Inspect pool health, routing plan, and config validity
"$DISPATCH_BIN" doctor --fast                     # Cached status without live probes
"$DISPATCH_BIN" doctor --refresh --jobs 4 --json  # Concurrent fresh probes with machine-readable JSON
"$DISPATCH_BIN" doctor --slot acc1 --deep         # Include native Codex doctor report
"$DISPATCH_BIN" route --explain --json            # Read-only routing explanation & cooldown reasons
"$DISPATCH_BIN" config validate                   # Strict Codex config check across slots

# Initialize, repair, and manage slots
"$DISPATCH_BIN" init acc4 --fast                  # Default HTTP-only template + priority tier
"$DISPATCH_BIN" init acc5 --transport ws --model gpt-6.3-astra --effort high --validate
"$DISPATCH_BIN" init acc4 --repair                # Restore 0700 perms & AGENTS.md/rules links idempotently
"$DISPATCH_BIN" account acc3                      # Prioritize acc3 and clear its cooldown
"$DISPATCH_BIN" account auto                      # Clear slot preference and cooldowns (keeps disabled list)
"$DISPATCH_BIN" account disable acc3              # Park acc3 in $XDG_CONFIG_HOME/cli-worker-dispatch/disabled
"$DISPATCH_BIN" account enable acc3               # Restore acc3 and bump reset generation

# Park slots for one read-only run in addition to the persistent disabled list
CODEX_DISABLED=acc2,acc3 "$DISPATCH_BIN" codex --mode ro --prompt 'List entry points as file:line bullets.'

# Parallel read-only fan-out (auto-spreads across healthy slots via flock leases)
"$DISPATCH_BIN" codex --dir /path/to/repo --mode ro --ephemeral --effort medium --quiet \
  --out /path/to/scratch/audit_parser.md \
  --prompt 'Check src/parser edge cases. Return terse file:line bullets only.' &
"$DISPATCH_BIN" codex --dir /path/to/repo --mode ro --ephemeral --effort medium --quiet \
  --out /path/to/scratch/audit_api.md \
  --prompt 'Check src/api error handling. Return terse file:line bullets only.' &
wait

# Implement and test in place (locks --dir and every --add-dir)
"$DISPATCH_BIN" codex --dir /path/to/workspace --mode write --quiet \
  --add-dir /path/to/scratch --effort high --idle-timeout 300 --mkdir \
  --out /path/to/scratch/implementation.md --log /path/to/scratch/implementation.log \
  --prompt 'Implement the requested change, run unit tests, and report changed files and test results.'

# Isolated Git worktree edits + lifecycle inspection/cleanup
"$DISPATCH_BIN" codex --dir /path/to/repo --mode worktree --quiet \
  --out /path/to/scratch/wt_result.md \
  --prompt 'Refactor module X and run unit tests. Return changed files and test results.'
"$DISPATCH_BIN" worktree list --json              # List registered worktrees & dirty/active state
"$DISPATCH_BIN" worktree status "$WORKTREE_ID"    # Inspect Git status & diff summary
"$DISPATCH_BIN" worktree cleanup                  # Preview clean, inactive worktree removals
"$DISPATCH_BIN" worktree cleanup --apply          # Remove confirmed-clean inactive worktrees (--force overrides)

# Fetch and verify web or museum assets, update project files, and run QA
"$DISPATCH_BIN" codex --dir /path/to/workspace --mode write --network --search --quiet \
  --out /path/to/scratch/assets.md \
  --prompt 'Find and download the requested Wikimedia or museum assets, verify sources and licenses, make a contact sheet, update the project files, and run QA. Save raw API responses to temporary files. Return terse file and test results.'

# Read-only live or indexed web search and schema-constrained JSON output
"$DISPATCH_BIN" codex --dir /path/to/repo --mode ro --web-search live --quiet \
  --out /path/to/scratch/sources.json \
  --prompt 'Verify the supplied source URLs and return a JSON array of findings.'
"$DISPATCH_BIN" codex --dir /path/to/repo --mode ro \
  --image ./scan.png --output-schema ./verification.schema.json \
  --quiet --out /path/to/scratch/citations.json \
  --prompt 'Cross-check citations against sources and scan. Return JSON only.'

# Resume or fork in the original account, or preview routing safely
"$DISPATCH_BIN" codex --account acc3 --dir /path/to/repo --mode ro --resume-id "$WORKER_SESSION_ID" \
  --image ./follow-up.png --reasoning high --quiet --out /path/to/scratch/follow-up.md \
  --prompt 'Verify the remaining finding and return terse file:line bullets only.'
"$DISPATCH_BIN" codex --account acc3 --dir /path/to/repo --mode ro --fork "$WORKER_SESSION_ID" \
  --quiet --out /path/to/scratch/branch.md --prompt 'Compare the options in a table.'
"$DISPATCH_BIN" codex --mode ro --dry-run --prompt 'Preview route (prompt redacted unless --show-prompt is set)'

# Inspect saved automatic failure logs
"$DISPATCH_BIN" logs list
"$DISPATCH_BIN" logs show latest
```
