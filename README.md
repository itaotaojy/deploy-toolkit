# Deploy Toolkit (Go + MyGo 重构版)

轻量级服务器部署桌面工具。原 Rust + egui 版本见 `../deploy-toolkit-rs`；本目录用 **Go** 重写核心，界面使用 **MyGo**（native GPU 自绘，无 WebView）。

一句话流程：**Git 同步（可选）→ 本地前置命令 → 多技术栈构建 → 插件步骤 → 产物匹配 → 多机并行 SFTP 上传（可备份旧文件）→ 远程上传后命令 → 健康检查**；同时提供定时任务、通知中心、远程打包机器人（飞书/钉钉）、入站回调、插件市场、Windows 服务常驻、托盘与版本更新。

---

## 功能总览

| 领域 | 能力 |
|---|---|
| 部署执行 | 部署 / 仅重启 / 仅上传 / 仅打包（可强制 clean）/ 立即停止；多产物品目 × 多目标主机（逐台远程目录、上传后命令）；跳过构建、按条目/目标主机勾选执行；多机并行限流；复制配置 |
| 多技术栈构建 | Maven（mvnd 优先）、Gradle、Go、NPM（npm/pnpm/yarn）、Python；项目技术栈自动识别（最多 3 层）；按插件 `ConfigSchema` 渲染动态表单；Windows 构建输出 GBK 解码与 ANSI 清理 |
| 工具链 | Maven / Java / Gradle / Go / Node.js / Python 路径配置与版本检测；MVND 堆上限、构建后停守护进程；命名 JDK 列表；每个 Maven/Gradle 配置可单独指定 JDK 与 Java language level |
| Git | 构建前拉取远端并切分支（不执行强制覆盖/重置/清理）；同一项目目录加锁避免并发踩踏；运行记录保存分支与提交 SHA；远程机器人可按授权覆盖分支 |
| SSH / SFTP | 连接池、密码/私钥认证、TOFU `known_hosts`（可跳过校验）、登录 Shell、远程环境前缀、执行超时、SFTP 文件/目录上传（保留相对路径，带进度）、旧文件 `.bak` 备份 |
| 远程日志 | 配置级日志源；多流并发 `tail -n 200 -f`；按 ERROR/WARN 着色；过滤、自动滚动、暂停/继续、下载到 `exports/`、清屏；SFTP 远程目录浏览选文件 |
| 定时调度 | 6 段 Cron（含秒）；新增/启停/删除；修改后自动重建调度；全局暂停（托盘）；跳过/超时事件通知 |
| 通知中心 | 钉钉 / 企业微信 / 飞书 / 通用 Webhook / `plugin:<name>` 插件渠道；配置级或全局规则；4 类事件；内置/自定义模板与变量；发送记录、失败重发；异步队列 + 退避重试（1s/3s/10s，最多 4 次尝试）；同渠道令牌桶限流（20 条/分钟）；静默时段暂缓并合并汇总；同 `(run, channel, event)` 去重；重启恢复未发记录；飞书/钉钉卡片操作按钮（取消运行 / 重新部署 / 查看日志） |
| 系统通知 | 应用内结果弹窗（默认）/ Windows 原生弹窗 / 系统 Toast / 关闭；Toast 失败自动回退弹窗 |
| 远程打包机器人 | 飞书、钉钉长连接；指令：部署 / 重启 / 上传 / 打包 / 停止 / 日志 / 列表 / 状态 / 帮助（含英文与旧别名）；配置别名与授权；按用户/机器人限流；事件去重；指令审计记录；重启恢复与结果补发；飞书结果卡片按钮（查看日志 / 重新打包） |
| 入站回调 | 仅监听 `127.0.0.1`（默认关闭，默认端口 8787）：`POST /callbacks/notify` 通用入站通知（HMAC-SHA256 验签）；`GET/POST /callbacks/im/{channel_id}` IM 卡片动作（一次性 token） |
| 插件系统 | 插件市场（官方索引，仅官方签名、校验 sha256、可撤销、按平台/宿主版本选最佳版本）；类型 `step` / `builder` / `notifier`；stdio JSON-RPC 运行时；安装/升级/启用/禁用/卸载（引用拦截）/回滚；配置「插件步骤」；`plugin:<name>` 通知渠道；插件开发 CLI |
| 常驻与托盘 | Windows 服务安装/卸载/启停/状态/日志/启动类型/账户/数据迁移；无头 `dtk run`；单实例锁；关闭窗口最小化托盘；托盘菜单（打开主窗口 / 暂停定时任务 / 立即执行全部 / 退出）；有运行中任务时退出确认 |
| 导入导出 | 配置 / 主机 / 命令库 JSON 导入导出（合并策略，不覆盖未导入项）；`.deploy.yml` v3 解析与旧格式兼容；旧版 IntelliJ 插件数据导入 |
| 版本更新 | GitHub Releases 检查更新、下载解压；服务运行时写入待更新并重启，由 helper 完成替换；启动清理 `.old` |
| 命令行 `dtk` | `service` / `run` / `build` / `notify` / `plugin` / `bot` 子命令（与 GUI 共用存储和引擎） |

---

## 一、部署流水线与执行

### 阶段顺序

1. **GIT**（可选）：`git fetch` 并切到目标分支，记录分支与提交 SHA。
2. **BEFORE**：本地前置命令（逐条执行，失败即终止）。
3. **BUILD**：按配置的 `build_type` 调用构建插件；`skip-build` 时跳过。
4. **PLUGIN**：执行配置中的插件步骤（构建成功后依次执行，日志前缀 `[PLUGIN]`）。
5. **ARTIFACT**：按每个产物品目的路径/glob 解析产物（支持多级兜底与无匹配诊断）。
6. **UPLOAD**：按主机聚合产物品目，受 `max_parallel` 信号量限流并发；可选把远端旧文件 `mv` 为 `.bak`；支持单文件与目录上传。
7. **EXEC**：逐条执行产物品目的「上传后命令」（每台主机可配独立远程目录）。
8. **HEALTH**：配置级健康检查命令，在配置的远程工作目录下执行；非零退出即该主机失败。

失败按主机汇总而非首错即停；结束后写入运行记录、触发通知（`run_success` / `run_failed`）。

### 四种执行入口

| 入口 | 说明 |
|---|---|
| 部署 | 完整流水线；可勾选跳过构建、限定产物品目与目标主机 |
| 重启 | 不构建、不上传，只在目标主机执行各产物品目的上传后命令 |
| 上传 | 跳过构建、上传后命令与健康检查，只上传已有产物 |
| 打包 | 仅本地构建（可选强制 `clean`、执行 Git 同步与插件步骤），不接触远程主机 |

另支持「停止」：取消上下文、杀掉本地构建子进程与远程命令，并立即收尾运行记录。

### 部署配置字段

- 基础：名称、项目目录（支持文件夹选择）、构建类型、构建 goal / 选项、构建线程、跳过测试、模块、构建缓存、离线构建。
- 执行：本地前置命令（`before`）、配置级上传后命令、健康检查命令、远程目录、备份开关、最大并行数、项目目录对应的日志路径、旧版 Webhook 地址。
- 目标与产物：多个产物品目（产物路径/glob、启用、上传后命令），每个产物品目绑定多台目标主机并逐台设置远程目录；主机目标支持搜索与多选批量添加。
- Git：启用开关、远端名（默认 `origin`）、分支、是否允许远程指令覆盖分支、超时。
- 插件步骤：选择已安装 `step` 插件、版本与参数（JSON），参数按插件输入 schema 校验。
- 通知：按事件配置是否通知、渠道与模板（见「通知中心」）。

### 历史与运行记录

- 每次运行生成 `runID`，写 SQLite `deploy_runs` 与 `logs/runs/<runID>.log`。
- 触发来源 `trigger` 记录为 `manual` / `schedule` / `build` / `restart` / `upload` / `webhook` / `api` / `im_callback` / `feishu_bot` / `dingtalk_bot` 等。
- 支持查看历史日志、删除记录；进程重启时遗留的 `running` 记录自动标记为失败。

---

## 二、多技术栈构建与工具链

### 内置构建插件

| 类型 | 探测特征 | 主要能力与选项 |
|---|---|---|
| `maven` | `pom.xml` | goal 规范化与模块选择、`-DskipTests`、`-T` 并行、构建缓存扩展属性、离线 `-o`；工具探测优先 `mvnd`（Windows 下改用 `mvnd.cmd` 并强制 `MVND_CLIENT=jvm`，JDK<11 自动回退 Maven）；堆上限对 mvnd 传 `-Dmvnd.maxHeapSize`、对 mvn 并入 `MAVEN_OPTS -Xmx`；构建后可停止 mvnd 守护进程；按配置 JDK / language level |
| `gradle` | `build.gradle` / `build.gradle.kts` | wrapper 优先、系统 gradle；任务列表（支持 `:子项目:任务`）、跳过测试、`--no-daemon`、`--parallel`、`--offline`、`--configuration-cache`、最大 Worker 数、JVM 堆（`GRADLE_OPTS`）、项目目录 `-p`、附加参数；按配置 JDK / language level |
| `go` | `go.mod` | 包模式、输出文件、`ldflags`、编译参数、可选 `go test`、模块模式（`vendor`/`readonly`）、`GOTOOLCHAIN=auto` 自动下载工具链；读取 `module` 建议输出名 |
| `npm` | `package.json` | 包管理器 `auto`（按锁文件识别 npm/pnpm/yarn）、安装命令、构建脚本、测试脚本、workspace/子包、registry（环境变量传入不改 `.npmrc`）、脚本参数、缓存提示、Node 最低版本预检 |
| `python` | `pyproject.toml` / `requirements.txt` / `setup.py` | 解释器解析（设置页 → `.dtk-venv` → `.venv` → `python3` → `python`）、自动创建 `.dtk-venv`、依赖安装器 `pip`/`uv`/`poetry`、依赖文件、安装参数、构建命令、测试命令、缓存提示 |

- 新构建后端 = 在 `internal/build/` 新增一个实现 `Plugin` 接口的文件并在 `init()` 注册；UI 按 `ConfigSchema()` 自动生成表单。
- 工具链解析顺序：设置页路径 → 环境变量 → PATH → 项目 wrapper；找不到时错误信息列出已查找位置。
- 每个 Maven/Gradle 配置可在 `build_options` 中用 `jdk-home` 覆盖全局 `JAVA_HOME`，用 `language-level` 覆盖编译版本（`8/11/17/21/25`，通过构建参数或 Gradle 临时 init 脚本实现，不修改项目文件）。
- 构建子进程 Windows 下隐藏控制台窗口（`.cmd` 经 `cmd /c` 包装），支持超时与取消并杀进程树；构建输出按 GBK 解码并清理 ANSI 转义。
- 构建超时默认 30 分钟（服务 `config.yaml` 可配 `build_timeout_mins`）。

---

## 三、SSH / SFTP / 远程日志 / Git

- **主机管理**：密码或私钥认证；密码与私钥口令经 AES-256-GCM 加密存 SQLite；支持标签、分组、默认日志路径、描述；新增/编辑表单可直接测试连通性（未保存也可测，密码留空回退已存凭据）；单台测试、一键并发探测全部、批量删除。
- **SSH 连接池**：按主机复用连接；TOFU 主机密钥校验并写入 `known_hosts`，设置页可跳过校验；可配连接超时、保活间隔。
- **远程命令**：可启用登录 Shell（`bash -lc`）、拼接远程环境前缀；执行超时设置默认 120 秒（范围 1–3600）。
- **远程日志 tail**：每个 `(host, path)` 一个独立流；支持配置级日志源增删、临时 `+ 日志`、关闭单个流、过滤、暂停、导出。
- **Git 同步**：分支名与远端名校验；命令以参数数组执行（不经 shell）；同一项目目录互斥（停止后重新打包有 8 秒宽限等待）；输出中的 URL 凭据脱敏。
- **远程文件选择**：日志文件选择支持 SFTP 远程目录浏览（`ListRemoteDir`）。

---

## 四、定时任务

- 6 段 Cron（含秒，`robfig/cron/v3` 解析校验）。
- 每配置可添加多个定时任务，支持启用/停用/删除；修改后自动重载调度器。
- 支持任务级 `auto_stop` 与全局暂停（`scheduler_paused`，托盘菜单可切换，服务模式同样生效）。
- 定时任务被跳过 / 执行超时会产生 `schedule_skipped` / `schedule_timeout` 通知事件。
- 托盘菜单「立即执行全部…」可对启用定时任务的配置去重后一键触发。

---

## 五、通知中心

### 渠道

- `dingtalk` 钉钉机器人、`wecom` 企业微信机器人、`feishu` 飞书机器人：文本 / Markdown，可选加签密钥、`@所有人`。
- `webhook`：JSON POST，可选 HMAC-SHA256 签名请求头。
- `plugin:<插件名>`：交给已安装的 `notifier` 插件发送。
- URL / 密钥保存在加密列，列表仅展示脱敏地址；支持测试发送、启用/停用、删除。

### 事件与规则

- 事件：`run_failed`（默认开启）、`run_success`、`schedule_skipped`、`schedule_timeout`；另有 `inbound.message`（入站通知，只落记录不参与规则）。
- 规则可配到具体配置或全局默认；配置级优先；渠道为空表示全部已启用渠道。
- 模板变量：`{{config}}` `{{action}}` `{{status}}` `{{result}}` `{{trigger}}` `{{run_id}}` `{{time}}` `{{log_tail}}` `{{cron}}` `{{event}}`；支持内置模板或 `custom:` 自定义正文；失败日志尾部最多 10 行、每行 200 字。
- 配置详情「通知」页签可实时预览渲染结果。

### 发送策略

- 异步队列：`Notify()` 只做规则匹配与落库（`pending` / `deferred`），worker 独立发送。
- 重试：网络错误、HTTP 429、5xx 可重试，退避 1s / 3s / 10s，最多 3 次重试（共 4 次尝试）；业务码错误不重试。
- 记录状态：`pending` / `retrying` / `deferred` / `success` / `failed`，保存 HTTP 状态、耗时、脱敏响应摘要；支持失败重发。
- 限流：每渠道令牌桶（容量 20、20 条/分钟），超出排队。
- 静默时段：设置项 `notify_quiet_hours`（如 `23:00-07:00`，支持跨午夜）；期间仅失败类事件立即发送，其余暂缓并在窗口结束后按渠道合并为一条汇总。
- 去重与恢复：同 `(run, channel, event)` 只入队一次；进程重启自动恢复未完成记录；超长消息截断。
- 卡片按钮：启用入站回调后，飞书/钉钉运行结果消息附带「取消运行 / 重新部署 / 查看日志」一次性链接（默认 24 小时有效，地址优先使用 `inbound_public_url`）。

### 系统通知

设置项 `notify_mode`：`app` 应用内结果弹窗（默认）、`popup` Windows 原生弹窗、`toast` 系统 Toast、`off` 关闭；Toast 不可用时回退为 Windows 弹窗。服务模式下不做系统通知。

---

## 六、远程打包机器人（飞书 / 钉钉）

- **平台接入**：飞书应用（App ID / App Secret）、钉钉应用（Client ID / Client Secret / RobotCode），均通过**长连接**收消息，无需公网回调地址；连接状态实时回传（`disabled` / `connecting` / `connected` / `error`）。
- **支持指令**：

| 指令 | 说明 |
|---|---|
| `帮助` / `help` / `?` | 返回指令说明 |
| `列表` / `list` | 列出该机器人可触发的配置及别名 |
| `状态 [配置]` / `status` | 查看最近运行状态 |
| `部署 <配置或别名> [分支]` | 完整部署（构建 + 上传 + 命令 + 健康检查） |
| `重启 <配置或别名>` | 仅执行上传后命令 |
| `上传 <配置或别名>` | 仅上传已有产物 |
| `打包 <配置或别名> [分支]` | 仅本地构建（Git + 构建 + 插件步骤） |
| `停止 <配置或别名>` | 立即停止运行中的任务 |
| `日志 <配置或别名>` | 返回最近运行日志摘要 |

  - 分支可写为第二个位置参数或 `分支=release/1.2`（`branch=` 亦可）；旧别名「构建 / 重新打包 / 取消」与英文指令均兼容。
- **授权与限流**：每个机器人可配置 `AllowAll` 或允许的用户/会话白名单；按配置授权并设置别名与是否允许指定分支；单用户 10 秒间隔、单机器人 60 条/分钟；事件按 `event_id`/`message_id` 去重。
- **审计与恢复**：每次指令写入 `im_command_logs`（accepted / rejected / duplicate / completed_ok / completed_fail / cancelled / interrupted 等）；应用重启后扫描未完成记录，补全状态并尽力补发结果卡片。
- **飞书卡片按钮**：结果卡片支持「查看日志」「重新打包」回调按钮（长连接 `card.action.trigger`）；钉钉暂不支持回调按钮。
- **CLI**：`dtk bot list | enable | disable | test | logs`（见下文）。

---

## 七、入站回调 HTTP 服务

- 仅监听回环地址 `127.0.0.1`，默认关闭；设置项：`inbound_enabled`、`inbound_port`（默认 8787）、`inbound_secret`（一次性展示的 64 位 hex）、`inbound_public_url`（反向代理/公网地址，用于卡片按钮链接）。
- `POST /callbacks/notify`：通用入站通知。请求头 `X-DTK-Timestamp`（Unix 秒，±300 秒）与 `X-DTK-Signature: sha256=<hex(HMAC-SHA256(secret, body))>`；正文 `{"title","text","level":"info|warn|error"}`；写入通知记录（渠道名「入站通知」）并触发桌面通知。
- `GET/POST /callbacks/im/{channel_id}?action=&run_id=&expires=&token=`：IM 卡片动作，支持 `cancel_run`（取消运行）、`redeploy`（按原配置重新部署）、`view_log`（GUI 打开该配置日志）；token 为一次性，最长有效期 7 天；浏览器直达返回简单 HTML 结果页。

---

## 八、插件系统

### 插件市场

- 仅从**官方索引**下载，且仅允许**官方签名**插件：索引主地址 `https://raw.githubusercontent.com/itaotaojy/deploy-toolkit/main/plugins/index.json`，备用 jsDelivr / GitHub API；版本校验 sha256 与 Ed25519 签名（`sig` + `sigKeyId`），支持 `revoked` 撤销、`os`/`arch`、`minToolkitVersion` 兼容筛选。
- 等级 `official` / `verified` / `community`；当前客户端实际只安装官方签名插件。
- 安装流程：生成安装计划（权限、文件数、大小、版本变化）→ 用户确认 → 下载校验解压到数据目录 → 写入 `plugins` 表与锁文件；升级保留旧版本，可 `rollback`；卸载前检查配置引用（被引用返回引用列表，支持强制卸载）。
- GUI「插件」页：已安装列表、市场卡片、刷新索引、安装确认、卸载拦截、启用/禁用、升级、回滚。

### 插件清单（`plugin.yaml`）

- `apiVersion: dtk.plugin/v1`、`kind: step | builder | notifier`、`name`（小写字母开头 2–39 位）、`version`（SemVer）、`description`（≤120 字）、`entrypoint`（按 `<os>-<arch>` 声明可执行文件）、`runtime: stdio-jsonrpc`（不支持 container）、`inputs`（JSON Schema 子集：object/string/number/boolean/array，支持 default/enum/pattern/required）、`outputs`、`permissions`（`exec` / `network` / `fs-read` / `fs-write`，告知级非沙箱）、`minToolkitVersion`、`protocolVersion: 1`。
- 保留名（内置步骤名）：`shell` `build` `git-checkout` `sftp-upload` `ssh-exec` `health-check` `notify` `approval` `artifact-upload` `artifact-download` `wait`。

### 运行时

- 协议：stdio NDJSON JSON-RPC —— 启动入口 → `initialize(id=1)` 握手 → `run(id=2)` → 流式 `log` 通知 → `result` 或进程退出；超时/取消先发 `cancel`，5 秒后杀进程树。
- 最小环境变量集 + 请求附加项；敏感值在日志与错误信息中脱敏；插件超时设置 `plugin_timeout_mins`。
- `step` 插件：在配置详情「插件步骤」中添加并填参数，构建成功后执行，输出通过 `[PLUGIN] 输出: key=value` 记录。
- `notifier` 插件：在通知渠道中新增 `plugin:<name>`，消息经插件发送。
- 示例：`examples/plugins/docker-build`（BuildKit 构建镜像、可选推送、输出完整镜像引用），并已打包进 `plugins/packages/` 与 `plugins/index.json`。

### 插件开发与 CLI

```powershell
dtk plugin init <name> [--dir D]        # 生成 plugin.yaml / main.go / README.md / .gitignore 骨架
dtk plugin dev [--dir D]                # 以当前平台入口直连调试（stdio）
dtk plugin pack [--dir D] [--out F]     # 打包 tar.gz 并输出 sha256
dtk plugin publish [--dir D] [--index F] [--sign-key K] [--sig-key-id ID]
                                        # 更新本地索引仓库 index.json（official/verified 必须签名）
dtk plugin update-index                 # 强制刷新官方索引缓存
dtk plugin search [query] | info <name> | list
dtk plugin install <name[@version]> [--force] | upgrade [name] | remove <name> [--force]
dtk plugin enable <name> | disable <name> | rollback <name>
```

---

## 九、Windows 服务与常驻

```powershell
dtk service install [--data-dir D] [--account LocalSystem|LocalService|DOMAIN\user] [--password P]
                    [--start delayed|auto|manual] [--migrate] [--no-start] [--allow-busy]
dtk service uninstall [--purge --yes] [--data-dir D]
dtk service start | stop | restart [--timeout 30s]
dtk service status [--json] [--data-dir D]
dtk service logs [--tail N] [--event] [--data-dir D]
dtk service set-start <delayed|auto|manual>
dtk service run [--data-dir D]          # SCM 调用的服务进程入口
dtk service apply-pending --data-dir D [--wait-pid N] [--target EXE] [--no-start]  # 升级替换 helper
dtk run [--data-dir D]                  # 前台无头运行（Ctrl+C 优雅退出，调试用）
```

- 默认服务数据目录 `C:\ProgramData\DeployToolkit`（可由 `--data-dir` 或 `config.yaml` 覆盖），首次安装写入默认 `config.yaml` 并设置目录 ACL。
- 运行账户：`LocalSystem`（默认）、`LocalService` 或自定义账户；启动类型默认延迟自动（`delayed`）。
- `--migrate` 把桌面数据目录（数据库、master key、known_hosts、日志）复制到服务目录，不删除源数据；目标已有数据库时跳过。
- 服务注册故障恢复策略与 Windows 事件日志源（`DeployToolkit`）；启动后写 `service.ready`（PID、版本、启动时间、数据目录），停机时删除。
- 同一数据目录由 `instance.lock` 保证单实例；GUI 与服务不能同时占用同一数据目录。
- 设置页「后台服务」卡片可查看状态/PID/就绪信息，安装/卸载/启停/重启/切换启动类型与运行账户；GUI 通过 UAC 提权自身执行 `service …`。
- `toolkit.exe service …` 与 `toolkit.exe run …` 复用同一 CLI 入口。
- GUI 单实例：再次启动只唤起已运行实例主窗口（含最小化到托盘的实例）。

### 托盘与关闭行为

- 关闭主窗口行为 `close_action`：`tray` 最小化到托盘（默认）或 `quit` 直接退出；托盘不可用时退化为退出。
- 托盘菜单：打开主窗口 / 暂停定时任务（复选）/ 立即执行全部… / 退出；悬停提示显示暂停状态与运行中任务数。
- 有运行中任务时退出弹出确认弹窗：取消 / 最小化到托盘 / 仍然退出。

---

## 十、桌面界面

顶部四个页签：**部署配置 / 主机管理 / 插件 / 设置**（版本号显示在标题栏）。外观主题支持跟随系统 / 浅色 / 深色，切换立即生效。

### 部署配置

- 卡片 / 列表两种展示；状态筛选（全部 / 运行中 / 成功 / 失败 / 空闲）与计数；列表模式支持批量选择；「新增配置」；「导入配置 / 导出配置」JSON。
- 配置卡片提供部署 / 重启 / 打包 / 详情入口，运行中显示进度状态。
- **配置详情页**顶部：返回、配置名、状态胶囊、run ID、打开项目目录、复制配置（含产物品目/目标主机/日志源/通知规则）、部署过程快捷入口；操作栏：部署（可勾选跳过构建与目标主机）/ 重启 / 上传 / 打包 / 停止 / 保存配置。
- 详情页五个页签：
  - **日志**：部署过程日志 + 远程日志子标签；`+ 日志` 打开日志源、`日志配置` 增删日志源、`×` 关闭 tail；过滤、自动滚动、最新、暂停/继续、下载（导出到数据目录 `exports/`）、清屏；支持远程文件浏览选择日志文件。
  - **配置详情**：基础信息、项目目录选择、构建类型与动态表单（项目识别 / 切换 / 按 schema 渲染 / 默认产物提示）、构建选项、JDK / language level、Git 拉取与分支分组、插件步骤卡片、产物品目与目标主机编辑（搜索主机、多选批量加入、逐台远程目录、上传后命令可从命令库填入/存入库）、日志源、通知相关配置。
  - **历史**：该配置的运行记录，查看日志 / 删除。
  - **定时任务**：新增（6 段 Cron 校验）/ 启停 / 删除，变更后自动重载。
  - **通知**：按事件配置通知开关、渠道、模板，实时预览渲染结果。

### 主机管理

- 主机卡片/列表、单台测试、探测全部（并发 + 进度与汇总）、新增/编辑（内联表单，可先测试连接）、删除/批量选择删除；导入主机 / 导出主机。
- 「命令库」页签：保存常用上传后命令（新增、复用、删除、批量删除、导入/导出）。

### 插件

- 已安装插件（版本、类型、状态、启用/禁用、升级、卸载、回滚）与插件市场（搜索、详情、安装确认弹窗、权限说明、刷新索引）。

### 设置（四个子页签）

| 子页签 | 内容 |
|---|---|
| 通用与构建 | 外观主题；基础设置（执行超时、运行日志保留天数、远程环境前缀、登录 Shell、跳过主机密钥校验）；工具链（Maven / Java / Gradle / Go / Node.js / Python 路径与一键检测、命名 JDK 列表、mvnd 堆上限、构建后停 mvnd 守护进程） |
| 通知 | 任务结果通知方式；通知渠道（增删改、启用、测试、二次确认删除）；通知发送策略（静默时段与限流说明）；通知记录（状态筛选、失败重发） |
| 集成与远程 | 入站回调（默认收起「外网回调（高级）」，含启用、端口、一次性密钥、curl 示例与 IM 回调说明）；远程打包机器人（列表、模态表单、测试连接、授权配置）；远程指令记录 |
| 服务与维护 | 后台服务卡片；关闭窗口行为；版本更新（检查更新 / 下载更新 / 服务下一键应用并重启）；软件运行日志预览（末尾 200 行、打开日志目录、刷新、崩溃日志提示） |

### 导入导出与兼容

- 配置 / 主机 / 命令库 JSON Bundle（带版本号）：按 ID 优先、其次按名称/地址匹配合并，不清空未导入数据；凭据不写入导出文件，导入时可补填。
- `.deploy.yml` v3（`artifacts` 数组、各绑定主机与远程目录）及旧格式 / v2 字段兼容解析。
- 旧版 IntelliJ 插件数据目录 `~/.deploy-toolkit/`（`servers.json` + `secrets.bin`）导入。

---

## 十一、版本更新与日志

- 更新源 `github.com/itaotaojy/deploy-toolkit` Releases；按平台匹配资产后缀（`-windows-x64.zip` / `-macos-*.zip` / `-linux-x64.tar.gz`），语义化版本比较。
- 下载更新包到数据目录并解压：
  - 桌面模式：展示新版本目录，关闭程序后手动替换当前可执行文件；
  - 服务运行中：写入 `updates/pending-update.json` 并重启服务，停机后由 `dtk service apply-pending` 替换程序并重新拉起。
- 启动时清理上次升级遗留的 `*.old` 备份；提供问题反馈 URL 构造与诊断环境信息。
- **日志**：
  - `logs/dtk.log`：软件自身运行日志（按天 / 5MB 滚动归档为 `dtk.log.<日期>`），启动与滚动时自动清理，最多保留 3 天；
  - `logs/crash.log`：Go 运行时未捕获崩溃堆栈，下次启动自动转存 `dtk.log` 并清空；主线程 panic 由 `logging.RecoverAndExit` 写入 `dtk.log` 并以退出码 2 退出；
  - `logs/runs/<runID>.log`：部署运行日志，按设置页「运行日志保留天数」清理（默认 14 天，0 表示不清理）；
  - 日志级别支持热更新；输出经 `exports/` 导出。

---

## 十二、命令行 `dtk`

`dtk.exe`（控制台）与 `toolkit.exe`（GUI，可承接 `service` / `run`）共用 `internal/cli` 实现。通用选项 `--data-dir D` 指定数据目录（默认桌面数据目录 `~/.deploy-toolkit-rs`；服务子命令默认服务数据目录）。

| 命令族 | 子命令 |
|---|---|
| `service` | `install` / `uninstall` / `start` / `stop` / `restart` / `status [--json]` / `logs [--tail N] [--event]` / `set-start` / `run` / `apply-pending` |
| `run` | 前台无头运行（输入 Ctrl+C 优雅退出） |
| `build` | `detect [--dir D]`（识别技术栈并附带 Git 仓库/分支/提交，输出 JSON）；`toolchains [--json]`（探测本机工具链版本） |
| `notify` | `channels [list\|add\|test\|remove\|enable\|disable]`；`rules [list\|set]`（事件：`run_failed` `run_success` `schedule_skipped` `schedule_timeout`）；`logs [--limit N] [--status ...]`；`test --text "hello" [--channel 名称]` |
| `plugin` | `init` / `dev` / `pack` / `publish` / `update-index` / `search` / `info` / `install` / `list` / `upgrade` / `remove` / `enable` / `disable` / `rollback` |
| `bot` | `list [--json]` / `enable <ID或名称>` / `disable <ID或名称>` / `test <ID或名称>` / `logs [--status all\|ok\|rejected\|fail] [--bot ...] [--limit N] [--json]` |

退出码约定：`0` 成功；`1` 一般失败；`2` 用法错误；`3` 服务已存在 / 未安装；`5` 需要管理员权限。

---

## 十三、目录结构

```
cmd/
  toolkit/          桌面 GUI 入口（含 windowsgui 资源；也承接 service/run 提权子命令）
  dtk/              控制台 CLI 入口
internal/
  appinit/          桌面/服务共用初始化：单实例锁、日志、SQLite、SSH 池、后端装配、优雅停机、
                    config.yaml、桌面→服务数据迁移
  backend/          后台命令循环：命令分发、插件/服务/通知动作、远程机器人触发
  pipeline/         部署流水线（Git/BEFORE/BUILD/PLUGIN/ARTIFACT/UPLOAD/EXEC/HEALTH）与仅上传/仅重启/插件步骤
  build/            构建插件（maven/gradle/go/npm/python）、技术栈识别、工具链探测、schema、
                    执行器（Windows 隐藏窗口/进程树/GBK 解码）、JDK 与 language level
  artifact/         产物 glob/目录多级兜底匹配
  ssh/ + ssh/sftp/  SSH 连接池、TOFU known_hosts、远程命令；SFTP 文件/目录上传
  tail/             远程日志 tail 多流管理
  scheduler/        6 段 cron 调度与全局暂停
  gitsync/          构建前 Git 拉取与切分支（含分支/远端校验、目录锁、凭据脱敏）
  notify/           通知中心：出站发送（钉钉/企微/飞书/Webhook/插件）、模板、分发队列、
                    重试、限流、静默时段、系统弹窗/Toast、动作按钮
  hook/             旧版 Webhook 兼容发送
  inbound/          本机入站回调 HTTP 服务（通用通知 + IM 卡片动作）
  remotebot/        远程打包机器人（飞书/钉钉适配器、指令解析、授权限流、审计、恢复）
  plugin/           插件清单/索引/签名/打包/安装/回滚/锁与 stdio JSON-RPC 运行时
  transfer/         配置 / 主机 / 命令库 JSON 导入导出
  deployyaml/       .deploy.yml 解析/导出
  legacy/           旧版 IntelliJ 插件数据导入
  store/            SQLite 存储（凭据加密、配置、运行、定时、通知、插件、远程机器人）
  crypto/           master key 与 AES-256-GCM
  model/            领域模型（主机、配置、产物品目、运行、通知、机器人、插件…）
  events/           UI ↔ 后台命令 / 事件类型
  instance/         单实例锁 instance.lock 与 service.ready
  svcdir/           桌面端 / 服务端数据目录解析
  winservice/       Windows SCM 封装（安装/卸载/启停/状态/恢复策略/事件日志/提权）
  servicehost/      Windows 服务宿主（把 appinit.Core 接入 SCM）
  logging/          软件运行日志、滚动、崩溃日志、清理
  updater/          GitHub Releases 检查/下载/解压/原位替换/待更新/问题反馈
  cli/              dtk 命令实现（service/run/build/notify/plugin/bot）
  ui/               MyGo 界面层（部署配置、详情、主机、插件、设置、托盘、服务卡片…）
  functest/         功能测试（构建、通知、流水线、核心数据）
plugins/            官方插件索引 index.json 与插件包 packages/
examples/plugins/   插件开发示例（docker-build）
docs/               设计文档与功能测试报告
tools/              功能测试脚本（functest）、Logo 生成（genlogo）
package.ps1 / .bat  打包与发布脚本
build/              本地构建产物
```

---

## 十四、数据目录与兼容

桌面端默认 `~/.deploy-toolkit-rs/`（沿用 Rust 版目录，直接复用已有数据库、master key、known_hosts 与日志）；Windows 服务端默认 `C:\ProgramData\DeployToolkit\`。

```
<data_dir>/
  deploy-toolkit-rs.db       SQLite（主机/配置/条目/运行记录/定时任务/设置/通知/插件/远程机器人）
  .master.key                32 字节主密钥（AES-256-GCM）
  known_hosts                TOFU 主机密钥
  config.yaml                服务配置（服务模式；data_dir / log_level / tools / build_timeout_mins 等）
  instance.lock              单实例锁（PID / 持有者）
  service.ready              服务就绪信息（PID / 版本 / 启动时间 / 数据目录）
  logs/dtk.log               软件运行日志（当天，按天 / 5MB 滚动为 dtk.log.<日期>，最多保留 3 天）
  logs/crash.log             Go 运行时未捕获崩溃堆栈（下次启动转存并清空）
  logs/runs/*.log            各次部署运行日志（按「运行日志保留天数」清理，默认 14 天）
  exports/                   日志导出目录
  updates/                   更新下载与 pending-update.json
  plugins/                   已安装插件与索引缓存
```

SQLite 表：`hosts` `credentials` `deploy_configs` `config_hosts` `artifact_entries` `artifact_targets`
`artifact_host_dirs` `log_sources` `schedules` `saved_commands` `deploy_runs` `settings`
`notify_channels` `notify_rules` `notify_logs` `plugins` `plugin_index_cache`
`im_bots` `im_bot_configs` `im_command_logs` `im_event_dedup`。

---

## 十五、环境、构建与测试

- Go 1.27.3（开发机工具链 `D:\code_de\go`，GOPATH `D:\code\go`）；依赖经 `goproxy.cn` 拉取；`go.mod` 中 mygo 通过 `replace` 指向本地缓存可用的 fork。
- 依赖全部为纯 Go（`modernc.org/sqlite`、`purego` 等），构建时 `CGO_ENABLED=0` 即可。

```powershell
$env:GOROOT="D:\code_de\go"
$env:GOPATH="D:\code\go"
$env:GOPROXY="https://goproxy.cn,direct"
$env:PATH="C:\Program Files\Git\cmd;$env:GOROOT\bin;$env:PATH"

go build ./...
go vet ./...
go run ./cmd/toolkit
# 或产出二进制（-H windowsgui 链接为 GUI 子系统，不弹 CMD 控制台）：
go build -ldflags "-H windowsgui" -o build/deploy-toolkit-go.exe ./cmd/toolkit
go build -ldflags "-X deploy-toolkit-go/internal/updater.Version=v0.1.0" -o build/dtk.exe ./cmd/dtk
```

### 测试

```powershell
go vet ./...
go test ./... -count=1                                  # 全部单测（build/store/notify/pipeline/ui/plugin/...）
go test ./internal/functest -count=1 -v                 # 功能测试（真实构建、通知、进程内 SSH/SFTP 流水线）
pwsh -NoProfile -File tools/functest/run-cli-tests.ps1 -WorkDir "$env:TEMP\dtk-cli-run"  # CLI 黑盒测试

$env:DTK_SCREENSHOT_DIR="$env:TEMP\dtk-shots"           # UI 截图渲染测试
go test ./internal/ui -run TestScreens -count=1
```

功能测试报告见 `docs/functional-test-report.md`，任务清单见 `docs/functional-test-tasks.md`，最近 CLI 结果见 `docs/functional-test-cli-results.json`。测试均使用临时数据目录，不读写真实数据目录。

设计文档：`docs/ui-design.md`、`docs/ui-refresh-design.md`、`docs/ci-cd-functional-design.md`、`docs/ci-cd-platform-design.md`、`docs/func-design-scope4.md`、`docs/remote-build-bot-design.md`、`docs/task-plan.md`。

---

## 十六、打包与发布

与 Rust 版同款脚本：`package.bat`（双击）或 `package.ps1`（命令行）。

```powershell
.\package.ps1              # 构建 + 收集到 dist\deploy-toolkit-go\ + 压缩为 dist\deploy-toolkit-go-v<版本>-windows-x64.zip
.\package.ps1 -SkipBuild   # 跳过构建，用 build\ 现有产物打包
.\package.ps1 -NoZip       # 只整理 dist 目录
.\package.ps1 -NoOpen      # 结束后不自动打开 dist
.\package.ps1 -DryRun      # 只打印计划动作
.\package.ps1 -Publish     # 构建打包 + 提交 + push + tag + GitHub Release（首次需 -Remote <git 地址>）
.\package.ps1 -Publish -Message "..." -NoCommit/-NoPush/-NoTag/-NoRelease -Draft -Repo owner/name -Proxy http://127.0.0.1:7897 -NoProxy
```

- 脚本自动定位 Go 工具链（`$env:GOEXE` → `$env:GOROOT\bin\go.exe` → `D:\code_de\go\bin\go.exe` → PATH），并补默认 `GOPATH` / `GOPROXY` / `GOTOOLCHAIN`。
- 版本号取自 `mygo.json`，通过 `-ldflags "-X deploy-toolkit-go/internal/updater.Version=v<版本>"` 注入；GUI 使用 `-H windowsgui` 关闭启动控制台窗口。
- 产物：`deploy-toolkit-go.exe`（GUI）与 `dtk.exe`（控制台 CLI）；压缩包 `deploy-toolkit-go-v<版本>-windows-x64.zip`（根目录直接放两个 exe，并附带 README / LICENSE / examples）。命名与 `internal/updater` 的平台后缀匹配。
- `-Publish` 的 GitHub token 读取顺序：`$env:GITHUB_TOKEN` → `$env:GH_TOKEN` → `~/.github-release-token`；Release 同时上传 `.zip.sha256`。

---

## 十七、Java 程序员 Go 维护速查

### 启动链路

```
cmd/toolkit/main.go
  ├─ 参数为 service / run 时转交 internal/cli（GUI 提权管理服务复用同一 exe）
  ├─ ui.ClaimSingleInstance()：已有桌面实例则唤起主窗口后退出
  ├─ appinit.Init({ServiceMode:false, Owner:gui})：
  │    数据目录 → instance 锁 → logging → updater 清理 → config.yaml/SQLite →
  │    过期日志清理 / 遗留 running 记录收口 → 事件通道 → SSH 池 → pipeline.Deps →
  │    backend.New(deps).Start()（cron、通知队列、入站回调、远程机器人、命令循环）
  ├─ defer core.Shutdown(10s) / logging.RecoverAndExit
  └─ ui.NewApp(core.Backend, core.DB).Run()：MyGo 窗口与事件循环
```

- UI 不直接执行部署命令，而是通过 `App.send(events.Command)` 投递到 `Backend.Cmd` 通道。
- 后台不直接刷新控件，而是把结果放入 `Deps.Evt` 通道；`ui.App.pump()` 接收事件并更新状态。
- 长耗时命令（部署、上传、重启、tail、下载更新、插件安装）在后台 goroutine 中运行，避免阻塞界面线程。
- 无头/服务模式：`appinit.Init({ServiceMode:true, Owner:service})` 由 `servicehost` 接入 SCM（`dtk service run`）或 `dtk run` 前台运行；事件通道由后台协程排空，写 `service.ready`。

### 分层职责

| 层 | 目录 | 接近 Java 中的角色 | 维护要点 |
|---|---|---|---|
| 界面 | `internal/ui` | 窗口控制器 / ViewModel | 状态绑定到控件；后台事件先入主线程队列，不在 goroutine 里直接刷控件 |
| 命令分发 | `internal/backend` | Service 调度入口 | 解析命令、选择配置/产物/目标主机，调用流水线/机器人/入站/插件 |
| 流水线 | `internal/pipeline` | 部署编排器 | 阶段顺序、并行限流、停止信号、结果汇总 |
| 构建 | `internal/build` | 策略插件接口 | 新增构建后端 = 实现 `Plugin` 并注册 |
| 通知 | `internal/notify` | 消息网关 / Outbox | 规则匹配、模板、队列重试、限流、静默、渠道发送 |
| 插件 | `internal/plugin` | 插件加载器 | 清单校验、官方签名、安装/回滚、JSON-RPC 运行时 |
| 存储 | `internal/store` | Repository / DAO | SQL 读写、事务、凭据加密存储；不包含界面逻辑 |
| SSH/SFTP | `internal/ssh` | 远程连接服务 | 连接池、认证、host key、远程命令、文件上传 |
| 模型 | `internal/model` | POJO / DTO | 跨层数据结构，字段首字母大写表示导出 |
| 初始化 | `internal/appinit` | Spring Boot 启动类 | 桌面/服务共用装配、迁移、优雅停机 |

### 常见 Go 概念对照

| Go 写法 | Java 对照 | 说明 |
|---|---|---|
| `struct` + 字段大写 | `public` POJO 字段 | 首字母小写为包内私有 |
| `interface { ... }` | 接口 | 隐式实现，不需要 `implements` |
| `cmd.(type)` 类型分支 | `instanceof` + 分支 | 用于区分命令/事件具体类型 |
| `[]string` | `List<String>` | 切片，长度可变 |
| `map[string]bool` | `HashMap<String, Boolean>` | 键值表 |
| `*string` | 可空字符串引用 | `nil` 表示未设置，区别于空字符串 |
| `chan T` | 有界阻塞队列 / 消息通道 | 用于后台与 UI 之间传命令/事件 |
| `go func()` | 启动后台线程 | goroutine 轻量，由 Go 调度 |
| `sync.Mutex` | `synchronized` / `ReentrantLock` | 保护 map、文件句柄等共享状态 |
| `sync.WaitGroup` | `CountDownLatch` | 等待一组 goroutine 完成 |
| `context.Context` | 可取消执行上下文 | 用户停止任务时取消子进程/远程命令 |
| `atomic.Bool` | `AtomicBoolean` | 无锁原子状态 |
| `defer` | `finally` 关闭资源 | 在函数返回前执行；常见于关闭文件/事务回滚 |

### 改动一个部署动作时看哪里

1. UI 命令：`internal/ui/app.go` 的 `send`，详情页按钮在 `internal/ui/detail.go`。
2. 命令类型：`internal/events/events.go`。
3. 命令分发：`internal/backend/backend.go` 的 `dispatch`。
4. 执行编排：`internal/pipeline/pipeline.go`。
5. 构建插件：`internal/build/`（`plugin.go` 注册表 + 各 `xxx.go`）。
6. 产物匹配：`internal/artifact/artifact.go`。
7. 远程上传/命令：`internal/ssh/`、`internal/ssh/sftp/`。
8. 结果通知：`internal/pipeline/pipeline.go` 的 `finalizeRun` → `internal/notify/`。
9. 持久化：`internal/store/`。

---

## 十八、已知限制与后续方向

- 更新包在桌面模式下仍需手动替换可执行文件（服务运行中可一键应用并重启）。
- 钉钉结果卡片暂不支持回调按钮（飞书已支持）；远程机器人仅支持飞书、钉钉。
- Gradle 无独立安装时只能借助项目 wrapper；真实 Gradle 构建与全新环境 Maven 联网拉取建议发版前补测。
- 功能测试中的 SSH/SFTP 为进程内仿真，建议发版前对真实 Linux 主机做一次手工部署冒烟（含备份、重启、健康检查）。
- 真实 Windows 服务安装/启停/卸载与人工 GUI 冒烟需管理员权限或人工执行，见 `docs/functional-test-report.md` 的阻塞项。
- 插件仅支持官方索引与官方签名，不提供自定义索引或本地包安装；权限为告知级，插件进程以当前用户身份运行。