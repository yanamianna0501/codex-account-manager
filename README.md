# Codex Account Manager

轻量、单文件、跨平台的本地 **Codex CLI** 多槽位（`CODEX_HOME`）账号、配额与配置管理控制台，原生支持 **macOS / Linux / Windows**。

- **单二进制开箱即用**：基于 Go 编译，使用 `go:embed` 内嵌零构建原生前端，无需安装 Python 或 Node.js 运行时，内置前后台服务管理与 CLI 诊断命令。
- **官方协议探测**：通过 `codex app-server --listen stdio://` JSON-RPC 查询账号、5 小时/周配额与 14 天用量统计，不调用私有网页接口。
- **零用户态凭据解析**：从不读取、解析或输出 `auth.json` 内容；切换主账号登录态仅使用原生安全文件传输与原子替换，保留最近 10 份本地备份并带事务日志。
- **多槽位调度与均衡**：支持 `5h 剩余`、`周剩余`、`综合剩余`、`周重置优先` 四种排序与后台自动均衡、同账号冗余检测、上次有效配额保留、批量快捷配置 Diff 预览与隐私打码模式。

## 快速开始

### 方式一：下载预编译单文件

从 [GitHub Releases](https://github.com/yanamianna0501/codex-account-manager/releases) 下载对应系统的可执行文件（支持 `darwin`/`linux`/`windows` 的 `amd64`/`arm64`），放到 `PATH` 目录即可运行。

### 方式二：从源码编译（Go 1.24+）

```sh
make build
# 或直接编译安装到 ~/.local/bin
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o ~/.local/bin/codex-account-manager .
```

### 常用命令

```sh
# 前台运行（默认绑定 127.0.0.1:4319）
codex-account-manager --open
codex-account-manager serve --host 127.0.0.1 --port 4319 --open

# 后台守护模式
codex-account-manager start --port 4319 --open
codex-account-manager status --port 4319
codex-account-manager stop --port 4319

# 命令行查看槽位、路由顺序与配额摘要（支持 JSON）
codex-account-manager doctor
codex-account-manager doctor --refresh --json

# 查看版本
codex-account-manager version
```

服务只接受回环地址。后台模式的 PID 和日志按端口保存在缓存目录（Unix 为 `$XDG_CACHE_HOME/codex-account-manager/`，默认 `~/.cache/codex-account-manager/`；Windows 为 `%LOCALAPPDATA%\codex-account-manager\`）。前台运行可用 `Ctrl+C` 退出。

## 核心功能

- **槽位生命周期**：按 **N** 新建槽位（可选普通或 Priority 层级、模型与推理强度，并可选共享主账号的 `AGENTS.md` 和 `rules`），通过浏览器或设备码完成 ChatGPT 登录。默认主目录 `acc1`（`~/.codex`）及其别名受保护，禁止重新初始化、重命名或删除；符号链接槽位禁止登录、登出或切号。
- **配额探测与容错**：按 **R** 刷新全部（默认并发池上限 4）。普通读取复用 60 秒内缓存；实时探测失败时保留最近一次有效配额并在卡片上展示过期标记与错误原因，直到账号登出、切换或身份变更。离线 rollout 快照仅接受 24 小时内且晚于最近一次切换账号的记录；前端在配额 `resetsAt` 到点后 6–10 秒会自动去重刷新对应槽位。
- **隐私打码**：按 **P** 或点击顶部 **隐私**，卡片与确认弹窗遮盖邮箱、工作区名和路径用户名（保存在浏览器 `codex-privacy`）。复制命令仍使用真实路径，原始 TOML 编辑器仍展示完整内容。
- **用量统计与同账号去重**：CLI 返回 `account/usage/read` 时可展开查看累计 Token、单日峰值、最长单轮、连续天数及最近 14 天柱状图。同账号检测优先匹配账号 ID（缺失时按小写邮箱与工作区名匹配），支持一键 **禁用冗余槽位**（每组仅保留优先级最高者）。
- **四种额度排序与自动均衡**：支持 **5h 剩余**、**周剩余**、**综合剩余**（5h 65% + 周 35%）与 **周重置优先**（`weeklyReset`，在 5h 余量 `>= 20%` 且周余量 `> 0%` 的可用槽位中优先排周重置时间更早者）。任一窗口剩余 `<= 0%` 自动降入受限层，不再误标就绪。自动均衡默认关闭，配置与运行记录保存在 `auto_balance.json`（`0600`）。
- **安全配置编辑与批量 Diff 预览**：快捷配置只修改指定顶层字段并保留注释与全部配置表（如 `mcp_servers`、插件与项目），保存前校验 SHA-256 版本冲突并保留最近 20 份备份；**批量配置**支持先点击 **预览变更** 查看逐槽位字段差异，再携带各槽位版本号确认应用。
- **重命名与删除**：重命名同步迁移优先级、禁用记录、首选、冷却、切换时间与配置备份；删除需逐字确认槽位名，默认先通过 Codex CLI 自动登出，若登出失败或仍存在受保护凭据文件则中止。

## 切换 Codex App 主账号（`acc1`）

在已登录的普通槽位点击 **切到 App**，核对来源与当前 `acc1` 后选择切换方式：

- **互换（`swap`，默认）**：将原主目录凭据换回来源槽位（若主目录原本无凭据，切换后移除来源凭据）。
- **复制（`copy`）**：保留来源槽位凭据，覆盖主目录凭据。

安全保护细节：
- 切换前会校验双方活跃租约、登录中状态及 `config.toml` 的 `cli_auth_credentials_store`（若涉及系统钥匙串 `keyring` 会提前拦截提示）。
- 仅处理 `auth.json`，不改动配置、插件、MCP、项目和会话历史。覆盖前备份原主目录凭据至 `auth-backups/<时间戳>_acc1.auth.bak`（保留最近 10 份），并在 `slot_meta.json` 与 `switch_journal.json` 中记录非敏感切换时间与最近 20 条事务阶段（绝不含任何凭据内容）。
- 每步原子替换，互换第二步失败时自动回滚主目录并在概览中给出提醒；切换后可选择重启本地 `codex app-server` 守护进程。

## 环境变量与目录约定

| 变量 | 说明 |
| --- | --- |
| `HOME` / `USERPROFILE` | `acc1` 使用 `~/.codex`，其余槽位使用 `~/.codex-<slot>` |
| `XDG_CONFIG_HOME` | Unix 默认 `~/.config`（Windows 默认 `%APPDATA%`），调度配置位于 `cli-worker-dispatch/` |
| `XDG_CACHE_HOME` | Unix 默认 `~/.cache`（Windows 默认 `%LOCALAPPDATA%`），调度状态位于 `cli-worker-dispatch/`，管理器状态位于 `codex-account-manager/` |
| `CODEX_BIN` | 默认从 `PATH` 查找 `codex`，自定义可执行文件请使用绝对路径 |
| `CODEX_PRIORITY` | 非空时覆盖优先级文件，使用逗号或空白分隔 |
| `CODEX_DISABLED` | 与禁用文件取并集 |

管理器使用 `cli-worker-dispatch/` 下的 `priority`、`disabled`、`preferred_codex_slot`、`cooldowns/`、`leases/` 与 `state.flock`，既可独立作为本地控制台使用，也可与外部多槽位 CLI 调度脚本共用同一套状态文件。

## 本地 HTTP 接口

浏览器从同源调用 `/api/`。写请求校验匹配的 `Host` 与 `Origin`，非空请求体需为 `application/json`，单次上限 2 MiB，错误返回 `{"error":"说明"}`。

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/health`、`GET /api/overview?refresh=0` | `refresh=1` 强制探测；概览含 `autoBalance`、`duplicateGroups`、`switchWarning`，槽位含 `stale`、`probeError`、`lastGoodAt`、`lastAttemptAt`、`quotaSource`、`snapshotNote` |
| `GET / PUT /api/auto-balance`、`POST /api/auto-balance/run` | 读写自动均衡设置（`mode`: `fiveHour` / `weekly` / `combined` / `weeklyReset`，`intervalSec`: 60–3600）或立即执行一次 |
| `POST /api/config/batch-quick/preview` | 只读返回逐槽位字段差异与当前 `revision` |
| `POST /api/config/batch-quick` | 批量修改快捷字段，支持可选 `revisions` 做逐槽位乐观锁冲突检测 |
| `POST /api/slots`、`POST /api/slots/<slot>/rename`、`DELETE /api/slots/<slot>` | 新建、重命名与安全删除槽位 |
| `POST /api/slots/<slot>/activate-default` | 切换 `acc1` 登录态（`mode`: `swap` / `copy`，`restartDaemon`: bool） |
| `PUT /api/priority`、`POST /api/routing/auto` | 保存手动排序或重置自动路由 |
| `POST /api/slots/<slot>/{refresh,pin,enable,disable,cooldown/clear,logout}` | 单槽位操作；`refresh` 支持 `{"automatic": true}` 遵守失败退避 |
| `GET /api/slots/<slot>/config`、`PUT .../config/{quick,raw}`、`POST .../config/restore` | 读取、快捷/原文编辑与恢复历史备份 |
| `POST /api/slots/<slot>/login/start`、`GET /api/login-sessions/<id>`、`POST .../cancel` | 发起、轮询与取消 ChatGPT 登录会话 |

## 开发与测试

```sh
make test         # go vet + go test + JS 语法 + 前端单元测试
make race         # Go 竞态检测（go test -race -count=1 ./...）
make cross-build  # 交叉编译 6 平台单二进制到 dist/
```

## 安全边界与免责声明

- 服务强制仅绑定回环地址，写接口校验 `Host` 与 `Origin`，无远端监听或凭据下载接口；但本机未设独立登录密码，请在可信单用户环境运行。
- 本工具仅用于管理你本人合法拥有的本地 `CODEX_HOME` 目录、配置与官方 Codex CLI 状态，不解析或托管令牌，不提供代理池或绕过平台限制的功能。使用多账号与自动调度功能时请自行遵守对应服务条款。

## License

[MIT](LICENSE)
