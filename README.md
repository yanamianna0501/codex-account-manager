<img align="right" src="./static/mark.svg" alt="" width="72" height="72">

# Codex Account Manager

[English](./README.md) | [简体中文](./README.zh-CN.md)

[![Release](https://img.shields.io/github/v/release/yanamianna0501/codex-account-manager?label=Release)](https://github.com/yanamianna0501/codex-account-manager/releases/latest)
[![Go 1.24+](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](./go.mod)
[![CI](https://img.shields.io/github/actions/workflow/status/yanamianna0501/codex-account-manager/ci.yml?branch=main&label=CI)](https://github.com/yanamianna0501/codex-account-manager/actions/workflows/ci.yml)
[![MIT License](https://img.shields.io/badge/license-MIT-22a06b)](./LICENSE)

**See which Codex account has quota left, choose the next CLI slot, and switch the desktop app’s sign-in.** One local dashboard for macOS, Linux and Windows.

[Quick start](#quick-start) · [CLI routing](#choose-the-next-cli-slot) · [App switching](#switch-the-desktop-app) · [Batch edits](#preview-configuration-changes)

[![Three Codex slots, a 14-day usage chart, privacy mode, batch preview and the switch dialog](./docs/screenshots/demo.gif)](./docs/screenshots/hero-dashboard.png)

[Dashboard](./docs/screenshots/hero-dashboard.png) · [Privacy mode](./docs/screenshots/privacy-mode.png) · [Swap or copy](./docs/screenshots/switch-modal.png) · Synthetic demo data

- **One static Go binary.** Release builds use Go with `CGO_ENABLED=0` and bundle the UI with `go:embed`. No Node.js or Python runtime required.
- **Official CLI data.** The manager queries `codex app-server --listen stdio://` over JSON-RPC for account, quota and usage data. It never parses `auth.json`.
- **Account survival days.** The **已活** badge counts local calendar days since the earliest known usage, session, manager login or live observation. **≥** marks an estimate. Click to set the exact start date or restore automatic tracking. Dates follow the account across swaps, copies and slot renames.
- **Two separate controls.** Four auto-balance modes update `cli-worker-dispatch` priorities. Switching the app is an explicit swap or copy with atomic file replacement, 10 rolling backups and a transaction journal.

## Quick start

Install the [official Codex CLI](https://developers.openai.com/codex/cli/) first. Check `codex --version` or set `CODEX_BIN` to the absolute path of the executable. The dashboard currently uses Chinese labels.

### 1. Install the manager

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/yanamianna0501/codex-account-manager/main/scripts/install.sh | sh
```

The default is `~/.local/bin/codex-account-manager`. If the directory is missing from `PATH`, run `export PATH="$HOME/.local/bin:$PATH"` and add it to your shell profile. To change the destination, replace `| sh` with `| INSTALL_DIR=/your/bin sh`. Use `| sh -s -- --dry-run` to preview.

**Windows PowerShell**

```powershell
irm https://raw.githubusercontent.com/yanamianna0501/codex-account-manager/main/scripts/install.ps1 | iex
```

Installs to `%LOCALAPPDATA%\Programs\codex-account-manager\codex-account-manager.exe` and updates the current session’s `PATH`. To persist it for your user, set `$env:CAM_ADD_TO_PATH = '1'` before installation or run the downloaded script with `-AddToPath`.

Both installers verify the exact release asset against `SHA256SUMS.txt` before replacing the executable. Rerun to upgrade.

<details>
<summary>Download a release or build from source</summary>

From [Releases](https://github.com/yanamianna0501/codex-account-manager/releases/latest), choose `amd64` for Intel/AMD x64 or `arm64` for Apple silicon and other 64-bit ARM systems.

| Platform | Asset |
| --- | --- |
| macOS | `codex-account-manager-darwin-<arch>` |
| Linux | `codex-account-manager-linux-<arch>` |
| Windows | `codex-account-manager-windows-<arch>.exe` |

Compare the SHA-256 hash with `SHA256SUMS.txt`. Rename the binary to `codex-account-manager` (keep `.exe` on Windows), move it to a directory on `PATH` and run `chmod +x codex-account-manager` on macOS/Linux.

With Git, Go 1.24+ and Make installed, build and run from the repository root.

```sh
git clone https://github.com/yanamianna0501/codex-account-manager.git
cd codex-account-manager
make build
./codex-account-manager --open
```

</details>

### 2. Open the dashboard

```sh
codex-account-manager --open
```

Open [127.0.0.1:4319](http://127.0.0.1:4319/) if the browser doesn’t start. Keep the terminal open and press **Ctrl+C** to stop. The server only listens on loopback and has no separate password. Use it on a trusted machine.

### 3. Add a slot and check quota

A **slot** is a directory-backed `CODEX_HOME`. The manager discovers the default slot `acc1` in `~/.codex` and additional slots in `~/.codex-<slot>`. New slots may omit the directory name. The service allocates the next free `accN` starting at `acc2`, skipping on-disk aliases and disabled slots. Account names are written to `account_names.json` only when you supply a name. Clearing a name removes that entry and restores the automatic display.

1. Press **N** (新建槽位), let the manager allocate a directory, and choose a model and reasoning effort. Choose the default service tier, `priority` or `flex`, and optionally share the default `AGENTS.md` and `rules`.
2. Choose **立即登录** and sign in through the browser or a device code. Both flows offer a copyable authorization or verification link. Enter an optional display name before authorization. Leaving it blank preserves an existing name or prompts you to name a new account, with a skip option. Press **R** (刷新全部) to refresh all cards. Expand **用量统计** for the 14-day token chart, peak day and streaks when the CLI provides usage data.
3. Click the copy icon beside `CODEX_HOME` and run the copied command in a terminal. On macOS/Linux the command for `work` is `CODEX_HOME=~/.codex-work codex`.

**Batch Import & Guided Login** (批量导入登录, **I**) accepts one `email----password----2FA` per line. Preview new or signed-out slots, then authorize them one at a time in a fresh private window or with a device code. Base32 keys and `otpauth://totp/` URIs generate live codes locally. The queue pauses for mismatches, non-email accounts, duplicates and sign-in warnings. Single-slot sign-in also accepts a pasted credential and shows a live code.

The dashboard processes pasted credentials locally. Manager API requests exclude passwords and 2FA secrets. Slot names, including any chosen email prefix, are sent. Closing the dialog clears the fields and import state. JavaScript cannot guarantee immediate memory erasure. Anything you copy can remain in your system clipboard or clipboard history.

**Sharing your screen?** Press **P** (隐私) to mask emails, workspaces and home paths on cards and confirmation dialogs. The browser remembers this setting. Copied commands and the raw TOML editor still show full values.

## Account tools and conversations

- Filter accounts by tags and search notes. **趋势** plots remaining five-hour and weekly quota over 24 hours, 7 days or 30 days. **额度告警** supports thresholds, estimated exhaustion, background polling and optional browser notifications.
- **维护与历史** lets you export or delete unlinked records, review switches and balancing runs, diagnose leases, preview expired lease cleanup and inspect Dispatch failures and cooldowns.
- **对话** searches active or archived CLI conversations across accounts. Select one account for pagination. Details load metadata first. **加载消息摘要** requests short user and assistant excerpts. Privacy mode hides working directories and masks titles.
- Rename, archive or restore a conversation. Permanent deletion requires confirmation. Active or unknown leases block archive, restore and deletion. **复制命令** copies a CLI resume or Dispatch resume/fork command without running it. Dispatch uses a unique, valid display name when possible and falls back to the physical key.

## Choose the next CLI slot

Drag cards to change priority, pin a preferred slot, or use **按额度重排全部** for a one-time sort. **自动均衡** is off by default. Enable it to refresh and reorder every 60–3600 seconds while the service runs. This can change a manual order. `CODEX_PRIORITY` overrides file priority and disables quota sorting.

| Mode | Ranking rule |
| --- | --- |
| `fiveHour` | Most remaining quota in the five-hour window |
| `weekly` | Most weekly quota remaining |
| `combined` | 65% five-hour + 35% weekly remaining, or the available window |
| `weeklyReset` | Earliest upcoming weekly reset with weekly quota left and at least 20% five-hour quota if reported |

The dashboard and quota sorter use the same availability rules. Only a signed-in, enabled slot with current live quota and no limits or cooldown is ready. At 100% usage in either window the slot is exhausted. A saved `preferred` slot yields to ready slots until it recovers. Only a ready preference becomes `effectivePreferred`. Pinning preserves cooldowns. Quota sorting ranks ready slots first, followed by signed-in cached or offline results, unknown, limited/exhausted/cooling, signed-out and disabled slots.

The visible dashboard polls `GET /api/routing/state` every five seconds while idle. This reads routing and lease data without starting RPC probes. Check `preferredUnavailableReason` if the saved preference is unavailable. Expired probe evidence can leave it unknown until a refresh. The manager reads v2 leases using the file lock (`flock`) and supports `legacy_pid` and `legacy` records. The dashboard highlights `unknownLeaseTotal` when positive. Active or unknown leases block sign-in, sign-out, rename, deletion and app switching for the affected slots. Check the lease details and wait for active work to finish before retrying.

Duplicate detection uses account ID, falling back to lowercase email and workspace. **禁用冗余槽位** keeps the highest-priority enabled slot in each group. Shared quotas count once in the averages.

## Switch the desktop app

The card heading leads with the **account identity**. An unset name falls back to a privacy-aware email or “Unnamed account”, while an empty or signed-out slot shows “Empty slot”. Cards, dialogs and logs identify accounts by name and priority rank. The default account is marked **默认**. Directory names and aliases remain searchable and continue to work as API and Dispatch keys. **改账号名** changes the account label. **Advanced: rename folder** is the separate action that moves the directory.

Use **改账号名** to set or edit the local account label, or clear it to restore the automatic display. It follows the account across swaps, copies, restarts and slot renames. All slots with the same account share the name.

On a signed-in secondary slot, choose **切到 App** and check the source and `acc1` identities. Only the local sign-in changes. Configuration, plugins, MCP servers and sessions stay in place.

| Choice | Result for the source slot |
| --- | --- |
| **Swap** (互换, default) | Receives the previous `acc1` sign-in. If `acc1` had no credentials, the source becomes signed out. |
| **Copy** (复制) | Keeps its sign-in. Both slots now share the same account and quota. |

The manager checks for active or unknown leases, pending logins and incompatible keyring settings. Switching requires a local `auth.json` at the source. Each replacement is atomic. If the second swap step fails, the manager attempts to roll back `acc1`. If journal finalization fails with `committed: true`, the files have already switched. Verify both accounts before taking any further action. Repeating a swap can undo it. Reopen the app or select the daemon restart option to pick up the change.

## Preview configuration changes

Choose **批量配置**, select targets, then choose **保持原值** (keep), **设置** (set a nonempty value) or **删除** (delete) for each field. **预览变更** is required before applying. Changing a target, action or value invalidates the preview. The dashboard sends the reviewed per-slot SHA-256 `revisions` on apply. Review each result (`created`, `changed`, `unchanged` or `failed`) and any warnings. **仅重试失败项** previews only failed slots for a new confirmation. Quick edits preserve comments and tables such as `mcp_servers` and `projects`. Each slot retains up to 20 configuration backups.

<details>
<summary>Refresh behavior, slot protection and troubleshooting</summary>

- Normal reads reuse results for 60 seconds. Refreshes run up to four probes concurrently. The dashboard schedules a refresh 6–10 seconds after a quota reset.
- A failed probe can show the last good quota with a stale marker and error. Offline rollout snapshots must be at most 24 hours old and cannot predate the last switch. Run `codex-account-manager doctor --refresh --json` to inspect each slot’s source and errors.
- If switching is blocked, wait for active jobs and logins to finish. A source using `keyring` must switch to `file` storage and sign in again. A keyring-backed `acc1` can only receive a copy when local credentials already exist.
- `acc1` and its aliases are protected from reinitialization, renaming and deletion. Use the real directory for login, logout and switching. Renaming a secondary slot migrates routing state and configuration backups. Deletion requires typing **删除** in the dashboard and stops on logout failure or remaining protected credentials.

</details>

<details>
<summary>CLI, environment and local files</summary>

```sh
codex-account-manager serve --host 127.0.0.1 --port 4319 --open
# Alternatively, manage a background service
codex-account-manager start --port 4319 --open
codex-account-manager status --port 4319
codex-account-manager stop --port 4319
codex-account-manager doctor
codex-account-manager doctor --refresh --json
codex-account-manager version
```

| Variable | Purpose |
| --- | --- |
| `HOME` / `USERPROFILE` | Parent of slot directories |
| `XDG_CONFIG_HOME` | Defaults to `~/.config` or `%APPDATA%` on Windows |
| `XDG_CACHE_HOME` | Defaults to `~/.cache` or `%LOCALAPPDATA%` on Windows |
| `CODEX_BIN` | Defaults to `codex` on `PATH` |
| `CODEX_PRIORITY` | Comma- or whitespace-separated override. While set, auto-balance skips priority writes. |
| `CODEX_DISABLED` | Adds disabled slots to the file-based list |

Use the manager standalone or alongside `cli-worker-dispatch`. Its shared `cli-worker-dispatch/` directory holds `priority` and `disabled` under the config root, and `preferred_codex_slot`, `cooldowns/`, `leases/` and `state.flock` under the cache root.

The config root’s `codex-account-manager/account_ages.json` stores dates under SHA-256 account keys without raw email addresses. Clearing the cache preserves these records.

The adjacent `account_names.json` stores display names as entered under the same account keys. Clearing the cache preserves these names.

The cache root’s `codex-account-manager/` contains per-port daemon PID/log files, `auto_balance.json`, `config-backups/`, `slot_meta.json` and `switch_journal.json` (last 20 transactions, no credential contents). **Keep `auth-backups/` private.** It holds up to 10 previous `acc1` credential files.

</details>

<details>
<summary>Local HTTP API</summary>

Requests use the dashboard origin. Writes require matching `Host` and `Origin`. Nonempty bodies must be JSON objects with `Content-Type: application/json` and a maximum size of 2 MiB. Most errors include an `error` message. Partial rename or deletion errors include `stage`, `rolledBack` and `cleanupPending`.

The dashboard sends the latest `routingVersion` as `expectedRoutingVersion` for priority, routing reset, pin, enable, disable, cooldown clearing and auto-balance writes. When available, `expectedAccountRef` binds sign-out, deletion, account age and app switching to the reviewed account. App switching also sends `expectedTargetAccountRef` for `acc1`. On HTTP 409, refresh and confirm the current state before retrying.

| Endpoint | Purpose |
| --- | --- |
| `GET /api/health` · `GET /api/overview?refresh=0` | Health, routing, duplicates, switch warnings and quota sources. Use `refresh=1` to probe again. |
| `GET /api/sessions` | Optional `slot`, `archived=0/1`, `q`, single-account `cursor` and `limit` (1–100 per account, default 30). Returns `items`, `errors` and `nextCursor`. |
| `GET /api/slots/<slot>/sessions/<uuid>` | Metadata by default. Add `includeTurns=1` for bounded text excerpts. |
| `PUT …/sessions/<uuid>/name` · `POST …/sessions/<uuid>/{archive,unarchive}` · `DELETE …/sessions/<uuid>` | Rename with `{"name":"…"}`, archive, restore or permanently delete. |
| `GET /api/routing/state` | Routing version, order, saved and effective preference, unavailability reason, cooldowns, disabled slots, lease diagnostics and auto-balance status. No RPC probes. |
| `GET /api/auto-balance` · `PUT /api/auto-balance` · `POST /api/auto-balance/run` | Read or save settings, or run once |
| `POST /api/config/batch-quick/preview` · `POST /api/config/batch-quick` | The dashboard previews diffs and applies with per-slot `revisions`. Check `items` even on HTTP 400 when all slots fail. |
| `POST /api/slots` · `POST /api/slots/<slot>/rename` · `DELETE /api/slots/<slot>` | Create, rename or delete |
| `POST /api/slots/<slot>/activate-default` | Set `mode` to `swap` or `copy`, optionally set `restartDaemon` |
| `PUT /api/slots/<slot>/account-age` | Send `startDate` as `YYYY-MM-DD` or an empty string to restore automatic tracking. |
| `PUT /api/slots/<slot>/account-name` | Send `accountName` with the `accountRef` from the overview. Returns 409 if the account changed. |
| `PUT /api/priority` · `POST /api/routing/auto` | Set order or clear the preferred slot and cooldowns |
| `POST /api/slots/<slot>/{refresh,pin,enable,disable,cooldown/clear,logout}` | Manage a slot. Refresh accepts `{"automatic":true}` to respect backoff. |
| `GET /api/slots/<slot>/config` · `PUT …/config/{quick,raw}` · `POST …/config/restore` | Read, edit or restore TOML |
| `POST /api/slots/<slot>/login/start` · `GET /api/login-sessions/<id>` · `POST /api/login-sessions/<id>/cancel` | Start, poll or cancel sign-in |

</details>

## Development

```sh
make test         # Go vet, Go tests, JS syntax and frontend tests (Node.js)
make race         # Go race detector
sh tests/install.sh
make cross-build  # Six release binaries in dist/
```

Run `pwsh -File tests/install.ps1` on Windows. Both installer tests use local fixtures.

[MIT License](./LICENSE)
