<img align="right" src="./static/mark.svg" alt="" width="72" height="72">

# Codex Account Manager

[English](./README.md) | [简体中文](./README.zh-CN.md)

[![Release](https://img.shields.io/github/v/release/yanamianna0501/codex-account-manager?label=Release)](https://github.com/yanamianna0501/codex-account-manager/releases/latest)
[![Go 1.24+](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](./go.mod)
[![CI](https://img.shields.io/github/actions/workflow/status/yanamianna0501/codex-account-manager/ci.yml?branch=main&label=CI)](https://github.com/yanamianna0501/codex-account-manager/actions/workflows/ci.yml)
[![MIT License](https://img.shields.io/badge/license-MIT-22a06b)](./LICENSE)

**一眼看清哪个 Codex 账号还有额度，安排下一个 CLI 任务用哪个槽位，或切换桌面端登录账号。** 本地控制台支持 macOS、Linux 和 Windows。

[快速开始](#快速开始) · [CLI 调度](#选择下一个-cli-槽位) · [桌面端切号](#切换桌面端账号) · [批量配置](#预览配置变更)

[![三个 Codex 槽位、14 天用量图、隐私模式、批量配置预览和切号确认](./docs/screenshots/demo.gif)](./docs/screenshots/hero-dashboard.png)

[控制台全图](./docs/screenshots/hero-dashboard.png) · [隐私模式](./docs/screenshots/privacy-mode.png) · [互换与复制](./docs/screenshots/switch-modal.png) · 画面使用合成演示数据

- **单个静态 Go 二进制文件。** 发布版使用 Go 和 `CGO_ENABLED=0` 编译，通过 `go:embed` 内嵌界面，无需安装 Node.js 或 Python 运行时。
- **通过官方 CLI 获取数据。** 管理器通过 `codex app-server --listen stdio://` 的 JSON-RPC 接口查询账号、额度和用量，完全不解析 `auth.json`。
- **账号存活天数。** 卡片上的**已活**按本地自然日计算，起点取有效用量、会话、管理器登录和首次实时记录中的最早日期。**≥** 表示估算。点击可校准起始日期或恢复自动估算，切号、复制或重命名槽位时日期跟随账号。
- **调度和切号独立控制。** 四种自动均衡策略可调整 `cli-worker-dispatch` 优先级。切换桌面端账号需单独确认互换或复制，支持文件原子替换、10 份滚动备份和事务日志。

## 快速开始

先安装[官方 Codex CLI](https://developers.openai.com/codex/cli/)，用 `codex --version` 检查是否可用，或将 `CODEX_BIN` 设为可执行文件的绝对路径。当前控制台界面使用中文。

### 1. 安装管理器

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/yanamianna0501/codex-account-manager/main/scripts/install.sh | sh
```

默认安装到 `~/.local/bin/codex-account-manager`。如果目录不在 `PATH` 中，运行 `export PATH="$HOME/.local/bin:$PATH"`，并把这行加入 Shell 启动文件。自定义安装目录时，将末尾的 `| sh` 换为 `| INSTALL_DIR=/your/bin sh`。用 `| sh -s -- --dry-run` 可预览下载地址和安装位置。

**Windows PowerShell**

```powershell
irm https://raw.githubusercontent.com/yanamianna0501/codex-account-manager/main/scripts/install.ps1 | iex
```

默认安装到 `%LOCALAPPDATA%\Programs\codex-account-manager\codex-account-manager.exe`，并更新当前会话的 `PATH`。如需永久加入用户 `PATH`，可在安装前设置 `$env:CAM_ADD_TO_PATH = '1'`，或下载脚本后加 `-AddToPath` 参数运行。

两个安装器都会先用 `SHA256SUMS.txt` 核对对应发布文件的 SHA-256，再替换程序。重新运行即可升级。

<details>
<summary>手动下载发布版或从源码编译</summary>

前往 [Releases](https://github.com/yanamianna0501/codex-account-manager/releases/latest) 选择系统和架构。Intel / AMD x64 选 `amd64`，Apple 芯片及其他 64 位 ARM 设备选 `arm64`。

| 系统 | 发布文件 |
| --- | --- |
| macOS | `codex-account-manager-darwin-<arch>` |
| Linux | `codex-account-manager-linux-<arch>` |
| Windows | `codex-account-manager-windows-<arch>.exe` |

对照 `SHA256SUMS.txt` 校验 SHA-256。将程序改名为 `codex-account-manager`（Windows 保留 `.exe`），放入 `PATH` 中的目录。macOS / Linux 还需执行 `chmod +x codex-account-manager`。

安装 Git、Go 1.24+ 和 Make 后，可在仓库根目录编译运行。

```sh
git clone https://github.com/yanamianna0501/codex-account-manager.git
cd codex-account-manager
make build
./codex-account-manager --open
```

</details>

### 2. 打开控制台

```sh
codex-account-manager --open
```

若浏览器没有自动启动，访问 [127.0.0.1:4319](http://127.0.0.1:4319/)。保持终端开启，按 **Ctrl+C** 停止服务。服务仅监听回环地址，未设置独立登录密码，请在可信的本机环境使用。

### 3. 添加槽位并检查额度

按 **I** 打开**批量导入登录**，每行粘贴一组 `邮箱----密码----2FA`。预览时可新建槽位或复用未登录槽位，再用全新的无痕窗口或设备码逐个授权。Base32 密钥和 `otpauth://totp/` 地址可在本地生成实时验证码。账号不是邮箱、邮箱不一致、重复登录或登录返回警告时，队列会暂停供你核对。单槽位登录也支持粘贴卡密、提取字段和生成实时验证码。

浏览器在本地解析卡密，管理器 API 请求不包含密码或 2FA 密钥。槽位名称会提交，包括用于命名的邮箱前缀。关闭弹窗时清空输入框和导入状态，JavaScript 无法保证立即擦除内存。手动复制的内容可能留在系统剪贴板或剪贴板历史中。

**槽位**是一个有目录名的 `CODEX_HOME` 目录。管理器自动发现默认槽位 `acc1`（`~/.codex`）和其他槽位（`~/.codex-<slot>`）。新建槽位时目录名可留空，服务会从 `acc2` 开始分配下一个空闲的 `accN`，包括跳过磁盘上的别名和禁用槽位。账号显示名只有在用户明确保存后才写入 `account_names.json`，清空显示名会删除该记录并恢复自动显示。

1. 按 **N**（新建槽位），由管理器自动分配目录，选择模型和推理强度。服务层级可选默认、`priority` 或 `flex`，也可共享默认目录的 `AGENTS.md` 和 `rules`。
2. 选择**立即登录**，通过浏览器或设备码登录，可复制授权链接或验证链接。授权前可填写账号显示名。留空会保留已有名字，未命名账号登录后会提示命名，也可跳过。按 **R**（刷新全部）更新所有卡片。若 CLI 提供用量数据，展开**用量统计**可查看最近 14 天 Token 柱状图、单日峰值和连续使用天数。
3. 点击 `CODEX_HOME` 旁的复制图标，在终端运行复制的命令。macOS / Linux 上 `work` 对应的命令是 `CODEX_HOME=~/.codex-work codex`。

**准备共享屏幕时**，按 **P**（隐私）可遮盖卡片和确认弹窗里的邮箱、工作区名和用户目录。浏览器会记住设置。复制的命令和 TOML 原文编辑器仍会展示完整内容。

## 账号工具与对话管理

- 可按标签筛选账号、搜索备注。**趋势**展示近 24 小时、7 天或 30 天的五小时和每周剩余额度。**额度告警**支持阈值、预计耗尽时间、后台轮询和可选的浏览器通知。
- 在**维护与历史**中可导出或删除未关联记录，查看切换记录和均衡日志，诊断租约、预览过期租约清理结果，查看 Dispatch 失败记录和冷却原因。
- **对话**可跨账号搜索活跃或已归档的 CLI 对话，选择单个账号后可翻页。详情默认只读取元数据，点击**加载消息摘要**才读取截短的用户与助手消息。隐私模式会隐藏工作目录并遮盖标题中的敏感信息。
- 支持改名、归档、恢复和确认后永久删除。活跃或未知租约会阻止归档、恢复和删除。**复制命令**仅复制 CLI 继续对话、Dispatch 继续或分叉命令。Dispatch 优先使用唯一且有效的显示名，否则使用目录标识。

## 选择下一个 CLI 槽位

拖动卡片调整优先级，固定首选槽位，或点击**按额度重排全部**执行一次排序。**自动均衡**默认关闭。开启后，服务运行期间每隔 60–3600 秒按设置刷新并重新排序，可能改变手动拖动后的顺序。`CODEX_PRIORITY` 会覆盖文件优先级并禁用额度排序。

| 模式 | 排序规则 |
| --- | --- |
| `fiveHour` | 5 小时剩余额度多的优先 |
| `weekly` | 每周剩余额度多的优先 |
| `combined` | 5 小时剩余占 65%，每周剩余占 35%。仅有一个窗口时使用该窗口 |
| `weeklyReset` | 优先选择周额度仍有剩余、即将最早周重置的槽位。若提供 5 小时额度，则要求至少剩余 20% |

控制台和额度排序共用就绪规则。槽位须启用、已登录、有实时有效额度，且没有受限或冷却。任一窗口使用率达到 100% 即为耗尽。保存的首选 `preferred` 暂不可用时会让位给就绪槽位，恢复就绪后才成为生效首选 `effectivePreferred`。固定首选会保留冷却。按额度重排时，依次排列就绪、已登录且有缓存或离线数据、未知、受限或耗尽或冷却、未登录、禁用的槽位。

页面可见且空闲时，控制台每 5 秒读取一次 `GET /api/routing/state`，更新路由和租约，不触发 RPC 探测。首选不可用时可查看 `preferredUnavailableReason`。探测缓存过期后，首选状态可能暂时显示未知，刷新后可重新核实。v2 租约以文件锁（`flock`）为准，同时兼容 `legacy_pid` 和 `legacy`。控制台会突出显示非零的 `unknownLeaseTotal`。活跃或未知租约会阻止对应槽位登录、登出、重命名、删除和切换到 App。请展开租约详情核对进程，等待任务结束后再试。

同账号检测优先匹配账号 ID，缺失时使用小写邮箱和工作区名。点击**禁用冗余槽位**可在每组中保留优先级最高的已启用槽位。计算平均剩余额度时，共享配额的账号只计一次。

## 切换桌面端账号

卡片标题优先显示**账号身份**。未设置显示名时显示经过隐私处理的邮箱或“未命名账号”，空槽位显示“空槽位”。卡片、弹窗和日志用显示名与优先级编号区分账号，默认账号标为**默认**。目录名和别名仍可搜索，API 和 Dispatch 使用的标识保持不变。**改账号名**只改显示名，**高级：改目录名**才会移动目录。

卡片中的**改账号名**可以设置或编辑本机显示名，也可恢复默认显示。显示名跟随账号，在互换、复制、重启和槽位改名后保持不变。登录同一账号的多个槽位共用一个显示名。

在已登录的普通槽位点击**切到 App**，核对来源与 `acc1` 的身份信息。切换只影响本地登录态，配置、插件、MCP 服务和会话仍留在原目录。

| 方式 | 来源槽位的变化 |
| --- | --- |
| **互换**（`swap`，默认） | 接收 `acc1` 原有登录态。若 `acc1` 原先没有凭据，来源槽位切换后变为未登录。 |
| **复制**（`copy`） | 保留原登录态，两个槽位共享同一账号和额度。 |

管理器会检查活跃或未知租约、进行中的登录和不兼容的钥匙串设置。来源槽位需要有本地 `auth.json`。每次文件替换均为原子操作，互换第二步失败时会尝试回滚 `acc1`。如果日志收尾失败并返回 `committed: true`，文件已经切换。请先核对双方账号，盲目重试互换可能把账号换回去。重开桌面端窗口或勾选重启守护进程即可载入新登录态。

## 预览配置变更

打开**批量配置**，选择目标槽位，为每个字段选择**保持原值**、**设置**（须填写非空值）或**删除**。必须先点击**预览变更**才能应用。更改目标、操作或值后须重新预览。应用时控制台提交预览返回的逐槽 SHA-256 版本号 `revisions`。结果面板逐槽列出新建（`created`）、已修改（`changed`）、无变化（`unchanged`）或失败（`failed`）及相关警告。点击**仅重试失败项**会重新预览失败槽位，确认后再应用。快捷编辑保留注释及 `mcp_servers`、`projects` 等配置表，每个槽位最多保留 20 份配置备份。

<details>
<summary>刷新机制、槽位保护和常见问题</summary>

- 普通读取复用 60 秒内的结果，刷新时最多并发探测 4 个槽位。额度窗口重置后，控制台会在 6–10 秒内安排刷新。
- 探测失败时可保留上次有效额度，并显示过期标记和错误原因。离线 rollout 快照须在 24 小时内且不早于上次切号。运行 `codex-account-manager doctor --refresh --json` 查看各槽位的数据来源和错误。
- 如果无法切号，请等待活跃任务和登录流程结束。使用 `keyring` 的来源槽位需改用 `file` 并重新登录。若 `acc1` 使用钥匙串，则仅在已有本地凭据时可接收复制。
- `acc1` 和目录别名受保护，禁止重新初始化、重命名或删除。登录、登出和切号请使用真实目录。普通槽位重命名时会同步迁移调度状态和配置备份。在界面删除前需输入**删除**，若登出失败或仍存在受保护的凭据文件，删除将中止。

</details>

<details>
<summary>命令行、环境变量和本地文件</summary>

```sh
codex-account-manager serve --host 127.0.0.1 --port 4319 --open
# 也可以使用后台服务
codex-account-manager start --port 4319 --open
codex-account-manager status --port 4319
codex-account-manager stop --port 4319
codex-account-manager doctor
codex-account-manager doctor --refresh --json
codex-account-manager version
```

| 变量 | 用途 |
| --- | --- |
| `HOME` / `USERPROFILE` | 各槽位目录的上级目录 |
| `XDG_CONFIG_HOME` | 默认 `~/.config`，Windows 默认 `%APPDATA%` |
| `XDG_CACHE_HOME` | 默认 `~/.cache`，Windows 默认 `%LOCALAPPDATA%` |
| `CODEX_BIN` | 默认从 `PATH` 查找 `codex` |
| `CODEX_PRIORITY` | 用逗号或空白分隔，覆盖文件优先级。设置后自动均衡会跳过优先级写入。 |
| `CODEX_DISABLED` | 与文件中的禁用槽位取并集 |

管理器可独立运行，也可与 `cli-worker-dispatch` 共用状态。配置根目录下的 `cli-worker-dispatch/` 保存 `priority` 和 `disabled`，缓存根目录下的同名目录保存 `preferred_codex_slot`、`cooldowns/`、`leases/` 和 `state.flock`。

配置根目录下的 `codex-account-manager/account_ages.json` 以账号身份的 SHA-256 摘要为键保存日期，不含明文邮箱。清理缓存会保留这些记录。

同目录的 `account_names.json` 使用相同的账号摘要保存显示名。显示名按原文保存在本机，清理缓存后仍然保留。

缓存根目录的 `codex-account-manager/` 保存按端口区分的守护进程 PID 和日志、`auto_balance.json`、`config-backups/`、`slot_meta.json` 和 `switch_journal.json`（最近 20 条事务，不含凭据内容）。**请妥善保护 `auth-backups/`**，其中最多保留 10 份 `acc1` 历史凭据文件。

</details>

<details>
<summary>本地 HTTP 接口</summary>

请求与控制台同源。写请求校验匹配的 `Host` 和 `Origin`。非空请求体须为 JSON 对象，使用 `Content-Type: application/json`，上限 2 MiB。多数错误返回 `error` 消息。重命名或删除部分失败时还返回 `stage`、`rolledBack` 和 `cleanupPending`。

更新优先级、清除首选与冷却、固定首选、启用、禁用、清除单槽冷却和写入或运行自动均衡时，控制台把调度版本 `routingVersion` 作为 `expectedRoutingVersion` 提交。登出、删除、修改存活日期和切到 App 时，若有账号引用则提交 `expectedAccountRef`，切换时还会提交 `acc1` 的 `expectedTargetAccountRef`。收到 HTTP 409 后请刷新并重新确认。

| 接口 | 用途 |
| --- | --- |
| `GET /api/health` · `GET /api/overview?refresh=0` | 健康检查、路由、重复账号、切换警告及额度来源。使用 `refresh=1` 重新探测。 |
| `GET /api/sessions` | 可传 `slot`、`archived=0/1`、`q`、单账号 `cursor` 和 `limit`（每账号 1–100 条，默认 30）。返回 `items`、`errors`、`nextCursor`。 |
| `GET /api/slots/<slot>/sessions/<uuid>` | 默认只返回元数据，传 `includeTurns=1` 获取消息摘要。 |
| `PUT …/sessions/<uuid>/name` · `POST …/sessions/<uuid>/{archive,unarchive}` · `DELETE …/sessions/<uuid>` | 提交 `{"name":"…"}` 改名，或归档、恢复、永久删除。 |
| `GET /api/routing/state` | 调度版本、顺序、保存和生效的首选、不可用原因、冷却、禁用、租约诊断和自动均衡状态。无 RPC 探测。 |
| `GET /api/auto-balance` · `PUT /api/auto-balance` · `POST /api/auto-balance/run` | 读取或保存均衡设置，或立即执行一次 |
| `POST /api/config/batch-quick/preview` · `POST /api/config/batch-quick` | 控制台先预览差异，应用时携带各槽位的 `revisions`。全部失败返回 HTTP 400，仍可从 `items` 读取逐槽结果。 |
| `POST /api/slots` · `POST /api/slots/<slot>/rename` · `DELETE /api/slots/<slot>` | 新建、重命名或删除槽位 |
| `POST /api/slots/<slot>/activate-default` | `mode` 取 `swap` 或 `copy`，可选 `restartDaemon` |
| `PUT /api/slots/<slot>/account-age` | 提交 `startDate`，格式为 `YYYY-MM-DD`，空字符串恢复自动估算。 |
| `PUT /api/slots/<slot>/account-name` | 提交新的 `accountName` 和概览中对应的 `accountRef`。账号已切换时返回 409。 |
| `PUT /api/priority` · `POST /api/routing/auto` | 设置顺序或清除首选与冷却 |
| `POST /api/slots/<slot>/{refresh,pin,enable,disable,cooldown/clear,logout}` | 管理单槽位。刷新可传 `{"automatic":true}` 遵守退避策略。 |
| `GET /api/slots/<slot>/config` · `PUT …/config/{quick,raw}` · `POST …/config/restore` | 读取、编辑或恢复 TOML |
| `POST /api/slots/<slot>/login/start` · `GET /api/login-sessions/<id>` · `POST /api/login-sessions/<id>/cancel` | 发起、轮询或取消登录 |

</details>

## 开发与测试

```sh
make test         # Go 静态检查、Go 测试、JS 语法和前端测试（需 Node.js）
make race         # Go 竞态检测
sh tests/install.sh
make cross-build  # 在 dist/ 生成六个发布文件
```

Windows 上运行 `pwsh -File tests/install.ps1`。两个安装器测试均使用本地模拟发布包。

[MIT 许可证](./LICENSE)
