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

**槽位**是一个有名称的 `CODEX_HOME` 目录。管理器自动发现默认槽位 `acc1`（`~/.codex`）和其他槽位（`~/.codex-<slot>`）。

1. 按 **N**（新建槽位），输入 `work`，选择模型和推理强度。可开启 Priority，也可共享默认目录的 `AGENTS.md` 和 `rules`。
2. 选择**立即登录**，通过浏览器或设备码登录。按 **R**（刷新全部）更新所有卡片。若 CLI 提供用量数据，展开**用量统计**可查看最近 14 天 Token 柱状图、单日峰值和连续使用天数。
3. 点击槽位路径旁的复制图标，在终端运行复制的命令。macOS / Linux 上 `work` 对应的命令是 `CODEX_HOME=~/.codex-work codex`。

**准备共享屏幕时**，按 **P**（隐私）可遮盖卡片和确认弹窗里的邮箱、工作区名和用户目录。浏览器会记住设置。复制的命令和 TOML 原文编辑器仍会展示完整内容。

## 选择下一个 CLI 槽位

拖动卡片调整优先级，固定首选槽位，或点击**按额度排序**执行一次排序。**自动均衡**默认关闭。开启后，服务运行期间每隔 60–3600 秒按设置刷新并重新排序。

| 模式 | 排序规则 |
| --- | --- |
| `fiveHour` | 5 小时剩余额度多的优先 |
| `weekly` | 每周剩余额度多的优先 |
| `combined` | 5 小时剩余占 65%，每周剩余占 35%。仅有一个窗口时使用该窗口 |
| `weeklyReset` | 优先选择周额度仍有剩余、即将最早周重置的槽位。若提供 5 小时额度，则要求至少剩余 20% |

任一窗口耗尽都会将槽位标为受限。同账号检测优先匹配账号 ID，缺失时使用小写邮箱和工作区名。点击**禁用冗余槽位**可在每组中保留优先级最高的已启用槽位。计算平均剩余额度时，共享配额的账号只计一次。

## 切换桌面端账号

在已登录的普通槽位点击**切到 App**，核对来源与 `acc1` 的身份信息。切换只影响本地登录态，配置、插件、MCP 服务和会话仍留在原目录。

| 方式 | 来源槽位的变化 |
| --- | --- |
| **互换**（`swap`，默认） | 接收 `acc1` 原有登录态。若 `acc1` 原先没有凭据，来源槽位切换后变为未登录。 |
| **复制**（`copy`） | 保留原登录态，两个槽位共享同一账号和额度。 |

管理器会检查活跃租约、进行中的登录和不兼容的钥匙串设置。来源槽位需要有本地 `auth.json`。每次文件替换均为原子操作，互换第二步失败时会尝试回滚 `acc1`。重开桌面端窗口或勾选重启守护进程即可载入新登录态。

## 预览配置变更

打开**批量配置**，选择目标槽位，只勾选要修改的字段。勾选后留空会移除该顶层设置。点击**预览变更**逐个核对差异，再确认应用。预览返回每个槽位的 SHA-256 版本号，用于检测期间发生的编辑冲突。快捷编辑保留注释及 `mcp_servers`、`projects` 等配置表，每个槽位最多保留 20 份配置备份。

<details>
<summary>刷新机制、槽位保护和常见问题</summary>

- 普通读取复用 60 秒内的结果，刷新时最多并发探测 4 个槽位。额度窗口重置后，控制台会在 6–10 秒内安排刷新。
- 探测失败时可保留上次有效额度，并显示过期标记和错误原因。离线 rollout 快照须在 24 小时内且不早于上次切号。运行 `codex-account-manager doctor --refresh --json` 查看各槽位的数据来源和错误。
- 如果无法切号，请等待活跃任务和登录流程结束。使用 `keyring` 的来源槽位需改用 `file` 并重新登录。若 `acc1` 使用钥匙串，则仅在已有本地凭据时可接收复制。
- `acc1` 和目录别名受保护，禁止重新初始化、重命名或删除。登录、登出和切号请使用真实目录。普通槽位重命名时会同步迁移调度状态和配置备份。删除前需逐字输入槽位名，若登出失败或仍存在受保护的凭据文件，删除将中止。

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

缓存根目录的 `codex-account-manager/` 保存按端口区分的守护进程 PID 和日志、`auto_balance.json`、`config-backups/`、`slot_meta.json` 和 `switch_journal.json`（最近 20 条事务，不含凭据内容）。**请妥善保护 `auth-backups/`**，其中最多保留 10 份 `acc1` 历史凭据文件。

</details>

<details>
<summary>本地 HTTP 接口</summary>

请求与控制台同源。写请求校验匹配的 `Host` 和 `Origin`。非空请求体须为 JSON 对象，使用 `Content-Type: application/json`，上限 2 MiB。出错时返回 `error` 消息。

| 接口 | 用途 |
| --- | --- |
| `GET /api/health` · `GET /api/overview?refresh=0` | 健康检查、路由、重复账号、切换警告及额度来源。使用 `refresh=1` 重新探测。 |
| `GET /api/auto-balance` · `PUT /api/auto-balance` · `POST /api/auto-balance/run` | 读取或保存均衡设置，或立即执行一次 |
| `POST /api/config/batch-quick/preview` · `POST /api/config/batch-quick` | 预览差异，应用时可带各槽位的 `revisions` |
| `POST /api/slots` · `POST /api/slots/<slot>/rename` · `DELETE /api/slots/<slot>` | 新建、重命名或删除槽位 |
| `POST /api/slots/<slot>/activate-default` | `mode` 取 `swap` 或 `copy`，可选 `restartDaemon` |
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
