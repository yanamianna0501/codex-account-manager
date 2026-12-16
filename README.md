# Codex Account Manager

轻量、零依赖的本地 **Codex CLI** 多槽位（`CODEX_HOME`）账号、配额与配置管理控制台，面向 macOS 与 Linux。

- **零外部依赖**：仅需 Python 3.12 标准库、原生 ES 模块与本机官方 `codex` CLI，开箱即跑。
- **官方协议探测**：通过 `codex app-server --listen stdio://` JSON-RPC 查询账号、5 小时/周配额与 14 天用量统计，不调用私有网页接口。
- **零凭据解析**：从不读取、解析或输出 `auth.json` 内容；切换主账号登录态仅按原始字节做 `0600` 原子替换与本地备份。
- **多槽位调度与均衡**：支持 `5h 剩余`、`周剩余`、`综合剩余`、`周重置优先` 四种排序与后台自动均衡、同账号冗余检测、批量快捷配置 Diff 预览与隐私打码模式。

## 快速开始

在 macOS 或 Linux 上使用 Python 3.12 和本机 Codex CLI，前端直接由本地服务提供，无需安装依赖：

```sh
./start.sh --open
# 或使用后台模式
./start.sh start --port 4319 --open
./start.sh status --port 4319
./start.sh stop --port 4319
```

也可以运行 `python3 app.py --host 127.0.0.1 --port 4319 --open`。服务只接受回环地址。后台模式的 PID 和日志位于 `$XDG_CACHE_HOME/codex-account-manager/`，按端口区分。关闭终端前可用 Ctrl+C 停止前台服务。

## 使用

- 按 **N** 新建槽位，选择普通或 Priority 服务，随后在浏览器或设备码页面授权。取消登录或等待 10 分钟后，会话结束。
- 默认主目录 `acc1`（`~/.codex`）可正常登录、登出、编辑配置和参与调度。主目录及其同一目录的别名禁止重新初始化、重命名或删除。符号链接槽位不能登录、登出或切换账号，请使用真实槽位。
- 按 **P** 或点击顶部 **隐私**，卡片和账号确认弹窗会遮盖邮箱、工作区名称和主目录用户名。浏览器用 `codex-privacy` 记住选择。复制命令仍使用真实路径，原始 TOML 编辑器仍展示完整文件。
- 按 **R** 刷新全部（后台探测池默认并发 4）。普通读取复用 60 秒内的探测；实时探测失败时保留最近一次有效配额并在卡片上显示过期标记与错误原因，直到账号登出、切换或身份变化。5 小时和每周均值按独立账号统计，每个窗口取该账号第一个已启用、有数据且未明确登出的槽位。离线 rollout 快照仅接受 24 小时以内且晚于最近一次切换账号的记录；前端在配额重置时间到达后 6–10 秒会自动去重刷新对应槽位。
- **同账号检测** 优先匹配账号 ID，缺少 ID 时按已登录账号的小写邮箱和工作区名称匹配。多个启用槽位共享额度时，点击 **禁用冗余槽位** 并确认，每组只保留当前优先级最高的启用槽位。
- CLI 返回 `account/usage/read` 数据时，展开卡片的 **用量统计** 可查看累计 Token、单日峰值、最长单轮及当前和最长连续天数。柱状图按日期展示最近最多 14 天，悬停可查看日期及用量。
- 卡片按优先级排列。拖动卡片或用上下按钮修改优先级。首选会排到前面，实际调度还受租约、冷却和可用性影响。取消首选会保留冷却，重置自动路由会同时清空冷却。
- 选择 **5h 剩余**、**周剩余**、**综合剩余** 或 **周重置优先**，点击 **按额度排序** 保存全部槽位的优先级。单窗口同分时比较另一窗口，综合分按 5 小时 65%、每周 35% 加权；**周重置优先**在 5 小时余量不低于 20% 且周余量大于 0% 的可用槽位中优先排周重置时间更早的账号，其余可用槽位按综合分补位。首选保持置顶，其余可用槽位按策略排序，随后依次是缺少数据、冷却/受限/任一窗口剩余 0% 耗尽、未登录、已禁用的槽位。设置 `CODEX_PRIORITY` 或不足两个槽位时不能排序。
- **自动均衡** 默认关闭。开启并保存后立即刷新排序，服务运行期间默认每 5 分钟执行一次。可选四种额度策略、间隔和是否保持首选置顶。取消置顶只影响写入的优先级，调度器仍尊重已有首选。手动排序与自动均衡默认都将同账号多余的可用槽位排到缺数据的槽位之后、受限槽位之前。**立即均衡一次** 使用已保存设置，后台关闭时也可用。顺序相同或 `CODEX_PRIORITY` 生效时跳过写入。设置和最近运行结果保存在 `$XDG_CACHE_HOME/codex-account-manager/auto_balance.json`（`0600`）。
- 点击 **重命名**，输入新名称并核对目录预览。名称须以英文字母或数字开头，后续可包含字母、数字、点、短横线和下划线。不能使用 `acc1`、`auto`、`default`、原名或已占用的目录。重命名会迁移调度顺序、禁用记录、首选、冷却和配置备份。若目标已有历史备份会合并保留，冷却以较晚的截止时间为准。
- 点击 **删除**，核对账号和路径，逐字输入槽位名后点击 **确认删除**。操作会永久移除 `~/.codex-<slot>` 及其中的配置、会话和本地登录状态，同时清理调度记录。默认保留配置历史备份，可勾选一并删除。除已明确登出的槽位外，默认勾选删除前通过 Codex 自动登出。若登出失败或目录中仍有 `auth.json`，删除将中止。
- 重命名或删除前，请等待活跃租约结束并完成或取消登录。若环境变量仍引用旧名称，界面会提示修改启动环境并重启管理器。
- 快捷配置只修改指定的顶层字段。原始编辑器允许修改整个 TOML 文件，仅检查 TOML 语法。保存会检查版本冲突，在 `$XDG_CACHE_HOME/codex-account-manager/config-backups/<slot>/` 保留最近 20 份原文件。备份含完整配置，请妥善保护。
- **批量配置** 默认选中已启用槽位。只勾选要修改的字段，留空或选默认会删除该顶层字段。支持先点击 **预览变更** 查看逐槽位字段差异，再携带各槽位版本号确认应用；逐槽位读取最新文件、校验版本、备份并保存，保留注释及所有配置表，包括 `acc1` 的插件、MCP 和项目。冲突或失败项单独提示，其他已保存的槽位继续生效。

## 切换 Codex App 账号

在已登录的普通槽位点击 **切到 App**，核对来源和当前 `acc1` 账号后选择切换方式。需要已存在的真实 `~/.codex` 目录和来源槽位的本地 `auth.json`。切换前会预检双方 `config.toml` 的 `cli_auth_credentials_store`，若来源使用系统钥匙串（`keyring`），或 `acc1` 使用 `keyring` 且执行互换/首次写入，会提前拦截并提示。请先结束两边的活跃租约，并完成或取消正在进行的登录。

- **互换**（默认）把原主目录登录态保留到来源槽位。如果主目录没有凭据，切换后来源槽位将不再保留该文件。
- **复制** 保留来源的登录态，覆盖主目录登录态。

切换只处理 `auth.json`，配置、插件、MCP、项目、会话与桌面端全局状态留在原目录。管理器按原始字节复制凭据，不解析或输出内容。覆盖前会将原主目录凭据备份到 `$XDG_CACHE_HOME/codex-account-manager/auth-backups/<时间戳>_acc1.auth.bak`，保留最近 10 份，并在 `$XDG_CACHE_HOME/codex-account-manager/slot_meta.json` 与 `switch_journal.json` 中记录非敏感切换时间与最近 20 条事务状态（不含任何凭据内容）。私有目录权限为 `0700`，凭据、日志和备份文件为 `0600`，没有 HTTP 下载接口。每份文件独立原子替换，互换第二步失败时回滚主目录并在概览中给出提醒。

切换后会强制刷新概览。若桌面端已打开，可勾选重启本地 Codex app-server 守护进程，或手动重开窗口。重启失败时仍保留已完成的切换。授权、账号查询与额度探测由官方 CLI 执行。服务没有独立密码，同机其他进程也能访问，请在可信单用户环境运行。

## 环境变量

| 变量 | 说明 |
| --- | --- |
| `HOME` | `acc1` 使用 `$HOME/.codex`，其余使用 `$HOME/.codex-<slot>` |
| `XDG_CONFIG_HOME` | 默认 `$HOME/.config`，调度配置在 `cli-worker-dispatch/` |
| `XDG_CACHE_HOME` | 默认 `$HOME/.cache`，调度状态在 `cli-worker-dispatch/` |
| `CODEX_BIN` | 默认在 PATH 查找 `codex`，自定义文件请使用绝对路径 |
| `CODEX_PRIORITY` | 非空时覆盖优先级文件，使用逗号或空白分隔 |
| `CODEX_DISABLED` | 与禁用文件取并集，环境禁用需修改启动环境后重启 |

## 本地接口

浏览器从同一来源调用 `/api/`。写请求需要匹配的 Host 与 Origin，非空请求体使用 `application/json`。例如默认端口的 Origin 为 `http://127.0.0.1:4319`。单次请求体上限 2 MiB。错误响应为 `{"error":"说明"}`。

| 方法与路径 | 参数 |
| --- | --- |
| GET `health`、GET `overview?refresh=0` | 设为 1 可强制刷新。概览含 `autoBalance`、`duplicateGroups` 和 `switchWarning`；槽位探测另含 `stale`、`probeError`、`lastGoodAt`、`lastAttemptAt`、`quotaSource`、`snapshotNote`；重复槽位含 `accountGroupKey`、`duplicatePeers` 和 `duplicateEnabledPeers` |
| GET / PUT `auto-balance` | 读取或部分更新设置，直接返回设置和最近运行状态。支持 `enabled`、`respectPreferred`、`demoteDuplicates` 布尔值，`mode` 选 `fiveHour`、`weekly`、`combined` 或 `weeklyReset`，`intervalSec` 为 60–3600 的整数。可附 `runNow: true` 立即执行 |
| POST `auto-balance/run` | 空对象，刷新额度并执行一次，返回最新状态 |
| POST `config/batch-quick/preview` | 参数同 `config/batch-quick`，只读返回 `items[].{slot,ok,changed,revision,diffs,error}` 供应用前预览 |
| POST `config/batch-quick` | `{"slots":["acc1","work"],"changes":{"model":"example","service_tier":""}}`，可选附带 `revisions`（槽位到 SHA-256 映射，用于逐槽位冲突检测）。还支持 `model_reasoning_effort`、`model_provider` 和 `cli_auth_credentials_store`，空串或 `null` 删除字段。返回 `ok`、`updated`（含本次备份名，无备份为 `null`）和 `failed`。部分成功返回 200，参数无效或全部失败返回 400 |
| POST `slots` | `slot`，可选 `model`、`effort`、`fast`、`linkShared` |
| POST `slots/<slot>/rename` | `{"newSlot":"work"}`，返回新 `slot`、`oldSlot`、`home` 和 `warnings` |
| POST `slots/<slot>/activate-default` | `{"mode":"swap","restartDaemon":false}`。两项均可省略，`mode` 可选 `swap` 或 `copy`，`restartDaemon` 仅接受布尔值 |
| DELETE `slots/<slot>` | `{"confirmSlot":"work","deleteBackups":false,"autoLogout":false}`，名称须与路径完全一致。两个开关均可省略，默认关闭。`autoLogout` 允许删除前通过 Codex 登出。返回 `slot`、`deleted` 和 `warnings` |
| PUT `priority` | `slots` 字符串数组 |
| POST `routing/auto` | `clearCooldowns` 默认 true |
| POST `slots/<slot>/{refresh,pin,enable,disable,cooldown/clear,logout}` | 空对象；`refresh` 另可选 `{"automatic": true}` 用于自动重探并遵守失败退避 |
| GET `slots/<slot>/config` | 返回结构化摘要、原文、版本号和备份名 |
| PUT `slots/<slot>/config/{quick,raw}` | 分别提交 `changes` 对象或 `raw` 字符串，建议带上 `revision` |
| POST `slots/<slot>/config/restore` | `filename` 和可选 `revision` |
| POST `slots/<slot>/login/start` | `mode` 为 `chatgpt` 或 `chatgptDeviceCode` |
| GET `login-sessions/<id>`、POST `login-sessions/<id>/cancel` | 使用登录接口返回的 `sessionId` |

重命名、删除和切换在 `state.flock` 排他锁下执行。参数有误或来源缺少本地凭据返回 400，受保护的目录操作、以主目录为切换来源、符号链接或不安全凭据返回 403，槽位不存在返回 404，活跃租约或正在登录返回 409。重命名和删除响应中的 `warnings` 为环境变量提醒数组。

`POST /api/slots/<slot>/activate-default` 成功时返回 `{"ok":true,"slot":"work","mode":"swap","primary":"acc1","daemonRestarted":false,"daemonNote":null}`。若请求重启但未成功，`daemonNote` 给出提示。可用 `GET /api/overview?refresh=1` 重新探测。

## 调度状态目录约定

管理器通过 `$XDG_CONFIG_HOME/cli-worker-dispatch/` 与 `$XDG_CACHE_HOME/cli-worker-dispatch/` 读写多槽位调度文件（`priority`、`disabled`、`preferred_codex_slot`、`cooldowns/`、`leases/`），默认发现 `~/.codex`（记为主槽位 `acc1`）和 `~/.codex-<slot>` 目录。可单独作为本地控制台使用，也可直接与外部多槽位 CLI 调度脚本共用同一套状态文件。

## 安全边界与免责声明

- 服务强制仅绑定回环地址（如 `127.0.0.1`），写接口校验 `Host` 与 `Origin`，无远端监听或凭据下载接口；但本机未设独立登录密码，请在可信单用户环境运行。
- 本工具仅用于管理你本人合法拥有的本地 `CODEX_HOME` 目录、配置与官方 Codex CLI 状态，不解析或托管令牌，不提供代理池或绕过平台限制的功能。使用多账号与自动调度功能时请自行遵守对应服务条款。

## License

[MIT](LICENSE)
