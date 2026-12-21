# 远程打包机器人功能设计（飞书 / 钉钉）

> 版本：v1.1（2026-12-21，移除微信/企业微信远程打包；新增 Git 拉取与切分支）
> 状态：已实现（Iter 12，2026-12-21；Iter 12.1 补齐 P1 指令与体验细节；Iter 12.2 补齐飞书卡片长连接回调、重启恢复、已删除配置标记与 `dtk bot` CLI）——实现记录见 `docs/ui-design.md` 10.8 节与 `docs/task-plan.md` Iter 12 / 12.1 / 12.2
>
> Iter 12.1 补充：「取消 / 日志 / 重新打包」已实现（`取消` 不受用户 10 秒限流限制；`日志` 返回最近 20 行且脱敏；`重新打包` 复用打包流程并支持可选分支）；仓库内新增 `StopRun` 回调；列表「测试」不再重载全部机器人；`buildOnly` 接入 Git 同步与项目目录锁；`gitsync` 增加 `.git/index.lock` 预检与 stderr 末尾摘要。`dtk bot` CLI 仍为后续项。
> 关联：`docs/ui-design.md` 第 10 节、`docs/task-plan.md` Iter 12
> 实现载体：沿用现有 `deploy-toolkit` 流水线与通知/入站基础设施，新增 `internal/remotebot` 与构建前 Git 同步步骤

---

## 1. 背景与目标

部署工具已具备多技术栈构建、通知推送（含飞书/钉钉卡片按钮）、入站回调与一次性动作令牌。现在希望在 IM 里直接发起打包，并能在打包前拉取远端最新代码、切到指定分支。

**目标**

- 在**飞书、钉钉**两个平台中，通过机器人会话发送一条指令即可触发一个既有部署配置的打包/部署流程，并收到受理回执与最终结果。
- 流水线新增可选的 **Git 拉取与切分支**步骤：构建前拉取远端、切换到配置的默认分支或指令指定的分支，并记录提交 SHA。
- 支持配置别名、白名单授权、防重复触发、同配置并发保护、操作审计。
- 设置页提供「远程打包机器人」管理界面与「远程指令记录」；配置详情提供「Git 同步」设置。

**非目标（本期不做）**

- **微信 / 企业微信远程打包**：本期不支持（微信无统一官方机器人收消息能力，企业微信已确认不做）。
- 不新增构建引擎：打包即触发既有部署配置的完整流水线（Git 同步（可选）+ 构建 + 产物上传/部署），与 GUI 点击运行等价。
- 不解析任意命令或执行 shell；指令只做配置名/别名与分支名映射；Git 命令使用参数数组执行（不经过 shell）。
- 不做强制推送、`reset --hard`、自动 stash/丢弃本地修改；不会覆盖本地未提交改动。
- 不做代码托管平台的 PR/MR 状态回写，仅记录分支与 commit SHA。

---

## 2. 总体架构

```
飞书长连接 / 钉钉 Stream
          │ 统一事件（含分支参数）
          ▼
    internal/remotebot.Manager
 ┌────────────┼────────────────┐
 │ Provider    │ CommandRouter   │ Auth/Policy
 │ 飞书/钉钉    │ 解析+映射配置   │ 白名单/配置授权/限流/去重
 └────────────┴────────────────┘
          │ RunOptions{Branch, Trigger}
          ▼
    既有 pipeline（新增 gitSync 前置步骤）
          │
     ┌────┴────┐
     │ Git 同步 │ fetch → 校验工作区 → checkout/快进 → 记录 SHA
     └────┬────┘
          ▼
    既有 build → deploy → finalizeRun
          │ RunFinished
          ▼
    结果回复到来源会话（文本/卡片）
```

- `internal/remotebot/manager.go`：生命周期、启停、状态事件、日志落库、调用 `Runner`。
- `internal/remotebot/provider.go`：统一 `Provider` 接口与归一化消息模型。
- `internal/remotebot/provider_feishu.go` / `provider_dingtalk.go`：两家协议适配。
- `internal/remotebot/command.go`：指令解析、配置/别名匹配、分支校验、白名单校验。
- `internal/remotebot/reply.go`：结果模板、消息/卡片渲染（结果含分支与短 SHA）。
- `internal/remotebot/store.go`：机器人配置、授权配置、指令记录、幂等去重。
- `internal/pipeline/git.go`：构建前 Git 同步步骤（可用 `git` 命令参数封装 `internal/git` 便于单测）。
- 令牌/密钥字段复用现有 store 的 AES-GCM 加密能力（同通知渠道 secret）；日志中不打印 Secret/Token。

### 2.1 两个平台适配

| 平台 | 接入形态 | 收消息方式 | 是否需公网 | 发送方式 | 所需凭据 |
|---|---|---|---|---|---|
| 飞书 | 企业自建应用机器人 | 长连接（`im.message.receive_v1`） | 否 | 开放平台 OpenAPI（回复消息/发送消息，支持交互卡片） | App ID、App Secret |
| 钉钉 | 企业内部机器人（应用机器人） | Stream 模式（WebSocket） | 否 | 优先 `sessionWebhook` 回复，失效时走 OpenAPI | Client ID(AppKey)、Client Secret(AppSecret)、RobotCode |

说明：

- 飞书与钉钉使用官方长连接/Stream SDK，本机只需出站访问公网即可，适合 Windows 桌面/后台服务模式。
- 现有通知渠道的自定义群机器人保持原样（只能发不能收）；本功能是新增的应用机器人。
- 两家适配器均启用前做凭据校验/测试连接：尝试建立连接并等待 ready（超时 15s）。

### 2.2 Provider 接口

```go
type IncomingMessage struct {
    Provider   string // feishu | dingtalk
    BotID      string
    EventID    string // 平台事件 ID（去重）
    MessageID  string // 平台消息 ID（去重/回复用）
    ChatID     string // 飞书 chat_id / 钉钉 conversationId
    ChatType   string // p2p | group
    SenderID   string // open_id / staffId
    SenderName string
    Text       string // 去掉 @机器人 后的文本
    Mentioned  bool
    ReplyCtx   json.RawMessage // 平台回复上下文，如钉钉 sessionWebhook
    ReceivedAt time.Time
}

type Provider interface {
    Kind() string
    Start(ctx context.Context, onMessage func(IncomingMessage)) error
    Stop() error
    SendReply(ctx context.Context, to IncomingMessage, msg ReplyMessage) error
    SendChat(ctx context.Context, chatID string, msg ReplyMessage) error
    TestConnection(ctx context.Context) error
}
```

`ReplyMessage` 支持 `Title / Text / Markdown / Actions []ActionButton / Severity`：飞书渲染为 interactive 卡片（按钮可用时），钉钉渲染为 markdown/actionCard。

---

## 3. 指令与交互

### 3.1 指令集

| 指令 | 别名 | 说明 | 阶段 |
|---|---|---|---|
| `打包 <配置或别名> [分支]` | `构建` / `build` | 触发指定配置流水线；分支可选，未填用配置默认分支 | P0 |
| `列表` | `配置` / `list` | 列出当前机器人允许触发的配置、别名及默认分支 | P0 |
| `状态 [配置或别名]` | — | 查询最近一次（或指定配置的）运行状态 | P0 |
| `帮助` | `help` / `?` | 展示指令说明 | P0 |
| `取消 <配置或别名>` | — | 取消该配置当前运行中的任务 | P1 |
| `日志 <配置或别名>` | — | 返回最近一次运行的日志尾部 | P1 |
| `重新打包 <配置或别名>` | — | 再次触发最近一次成功/失败的配置 | P1 |

解析规则：

- 去掉 @机器人 前缀、首尾空白、全角空格归一为半角；兼容 `打包@机器人`。
- 配置匹配顺序：别名（大小写不敏感）→ 配置名称精确匹配；同机器人下别名唯一且不能是内置指令词。
- 分支写法（二选一）：
  - 位置参数：`打包 cmdb main`、`打包 cmdb feature/login`
  - 键值写法：`打包 cmdb 分支=feature/login`、`打包 cmdb branch=feature/login`
- 分支校验：去空白后长度 1–200；必须满足 `git check-ref-format --branch <name>` 规则（代码中做等价字符/结构校验，禁止以 `-` 开头、`..`、`~ ^ : ? * [ \`、空格/控制字符、以 `/` 或 `.lock` 结尾）；不合法直接拒绝并提示「分支名不合法」。
- 若指令指定了分支但该配置 `git_enabled=false` → 拒绝：「配置「xxx」未启用 Git 同步，不支持指定分支」。
- 若该配置 `git_allow_branch_override=false` → 拒绝：「配置「xxx」不允许通过指令指定分支，请直接发送「打包 配置名」使用默认分支」。
- 其他多余参数（如 key=value 未知键）→ 拒绝并提示仅支持分支参数。

### 3.2 回复模板

**受理成功（同步立即回复，3 秒内）**

```
⏳ 已受理打包：cmdb（配置：cmdb-prod）
分支：feature/login（指令指定）
运行 ID：r-8f3a2c
任务已开始，完成后会在本会话回复结果。
```

未指定分支时显示 `分支：main（配置默认）`；配置未启用 Git 时显示 `Git 同步：未启用（使用本地工作区）`。

**运行结束（异步回复）**

```
✅ 打包成功：cmdb（配置：cmdb-prod）
分支：feature/login · 提交：a1b2c3d
运行 ID：r-8f3a2c
耗时：1 分 42 秒
摘要：构建成功，产物 app.jar 已上传 2 台主机
[查看日志]  [重新打包]  （Iter 12.2：飞书经长连接接收 card.action.trigger 回调，无需公网地址；钉钉本期不支持，见 provider_dingtalk.go 注释）
```

失败时 `❌ 打包失败` 并附失败阶段（Git 同步 / 构建 / 部署）、错误摘要（最后 10 行日志，脱敏、截断 ≤1000 字）；取消时 `⏹ 已取消`。Git 同步失败时摘要明确给出原因（如「工作区有未提交修改：2 个文件」）。

**拒绝/错误模板（统一中文文案）**

| 场景 | 文案 |
|---|---|
| 未授权用户 | `你还没有权限触发打包，请联系管理员把你的账号加入该机器人的允许名单。` |
| 群未授权 | `当前群未授权触发打包，请联系管理员添加。` |
| 配置不在授权范围 | `配置「xxx」未授权给本机器人，可发送「列表」查看可触发的配置。` |
| 配置不存在 | `未找到配置「xxx」，发送「列表」查看可触发的配置。` |
| 分支名不合法 | `分支名不合法，请使用如 main、release/1.2 的分支名。` |
| 配置未启用 Git | `配置「xxx」未启用 Git 同步，不支持指定分支。` |
| 配置不允许指定分支 | `配置「xxx」不允许通过指令指定分支，请直接发送「打包 配置名」使用默认分支。` |
| 同配置运行中 | `配置「xxx」正在运行（运行 ID：r-xxxx），请等待完成后再试。` |
| 触发频率过高 | `指令过于频繁，请 10 秒后再试。` |
| 平台异常 | `机器人暂时不可用，请稍后重试或查看应用日志。`（同时写错误日志与连接状态） |

### 3.3 触发流程

1. Provider 收到事件 → 归一化 → 先查 `im_event_dedup(provider, event_id/message_id)`，重复直接丢弃。
2. 过滤机器人自己发送的消息、非文本/未 @ 的群消息。
3. 解析指令（含可选分支）→ 帮助/列表直接回复。
4. 校验机器人启用状态、用户/群白名单（允许所有人开关默认关闭）、限流（每用户 10 秒 1 次，每机器人 60 次/分钟）。
5. 解析配置/别名并校验配置授权；校验分支合法性及配置是否允许指定分支；检查该配置是否有 running 运行记录，有则拒绝（不排队）。
6. 复用现有手动运行入口创建 `running` 记录并启动流水线：传入 `RunOptions{Branch, Trigger: feishu_bot|dingtalk_bot}`；写 `im_command_logs` 关联 `run_id` 与分支。
7. 立即回复受理消息；Manager 订阅运行结束事件（与 `finalizeRun` 同一完成点），根据 `run_id` 查指令记录，向来源 `chat_id` 回复结果卡片。
8. 桌面/服务重启恢复（Iter 12.2）：已连接机器人自动重连；启动后扫描仍为 `accepted` 的指令记录——关联 run 已结束的按实际状态补全并补发结果，关联 run 仍为 `running` 或记录缺失的结束运行并标记 `interrupted`；关联配置被删除的授权行在表单中标记「配置已删除」。
9. 卡片快捷按钮（Iter 12.2，飞书）：结果卡片携带 `[查看日志]` / `[重新打包]` 按钮（`dtk_action` / `config_id` / `run_id` 写入按钮 value），飞书长连接回调 `card.action.trigger` 到达后校验操作者/配置授权，3 秒内返回 toast 并异步发送日志或触发重新打包。钉钉仅支持文字指令。

### 3.4 并发与幂等

- 同一平台事件/消息 ID 只处理一次（保留 7 天），防止飞书/钉钉超时重推导致重复打包。
- 同一配置同一时间只允许一个 running 运行；第二条指令直接拒绝并带上当前 run_id。
- **同一项目目录共享锁**：不同配置可能指向同一个本地项目目录，Git 步骤与构建期间按项目目录加进程内互斥锁；后到的运行直接失败并提示「项目目录正在被另一任务使用（配置：xxx）」，避免两个 git checkout 互相踩踏。
- 不合并、不排队（首版）；后续如需排队可加配置级开关。

---

## 4. 数据模型

### 4.1 远程机器人表（SQLite，沿用 store 迁移方式）

#### `im_bots`

| 字段 | 说明 |
|---|---|
| `id` TEXT PK | 机器人 ID（短 UUID） |
| `provider` TEXT | `feishu` / `dingtalk` |
| `name` TEXT | 名称，≤30 字 |
| `enabled` INTEGER | 是否启用 |
| `config_enc` TEXT | 平台凭据 JSON 的 AES-GCM 密文（AppSecret / ClientSecret 等） |
| `config_meta` TEXT | 非敏感字段 JSON（AppID / ClientID / RobotCode） |
| `allow_all` INTEGER | 是否允许所有人/群（默认 0） |
| `allowed_users` TEXT | JSON 数组：允许的用户标识 |
| `allowed_chats` TEXT | JSON 数组：允许的群/会话标识 |
| `status` TEXT | `disabled` / `connecting` / `connected` / `error` |
| `last_error` TEXT | 最近错误（脱敏，≤500 字） |
| `last_connected_at` TEXT | 最近连接成功时间 |
| `created_at` / `updated_at` TEXT | 时间 |

#### `im_bot_configs`

| 字段 | 说明 |
|---|---|
| `id` INTEGER PK | 自增 |
| `bot_id` TEXT | 所属机器人 |
| `config_id` TEXT | 对应 `deploy_configs.id` |
| `alias` TEXT | 指令别名（可空，空则使用配置名称；同机器人唯一，忽略大小写） |
| `enabled` INTEGER | 是否授权该配置 |
| 唯一约束 | `(bot_id, config_id)`；`(bot_id, alias)` 由代码校验 |

#### `im_command_logs`

| 字段 | 说明 |
|---|---|
| `id` TEXT PK | 记录 ID |
| `bot_id` / `provider` | 来源机器人/平台 |
| `chat_id` / `chat_type` / `sender_id` / `sender_name` | 来源会话与用户 |
| `message_id` / `event_id` | 平台消息/事件 ID |
| `raw_text` TEXT | 原始文本（≤500 字） |
| `command` TEXT | 解析出的指令（build/list/status/help/unknown） |
| `args` TEXT | 参数/匹配到的配置名 |
| `config_id` / `run_id` / `branch` | 关联配置、运行与分支 |
| `status` TEXT | `accepted` / `rejected` / `duplicate` / `completed_ok` / `completed_fail` / `cancelled` / `interrupted` |
| `error` TEXT | 拒绝或失败原因（脱敏，≤500 字） |
| `reply` TEXT | 最近一次回复摘要（≤500 字） |
| `created_at` / `finished_at` TEXT | 时间 |

保留策略：`im_command_logs` 保留最近 500 条（或 30 天，先到为准）；`im_event_dedup` 7 天清理；随现有日志清理任务执行。

### 4.2 部署配置与运行记录扩展

#### `deploy_configs` 新增字段（ALTER，旧库默认关闭 Git 同步）

| 字段 | 说明 |
|---|---|
| `git_enabled` INTEGER NOT NULL DEFAULT 0 | 构建前是否执行 Git 拉取与切分支 |
| `git_remote` TEXT NOT NULL DEFAULT 'origin' | 远端名称，默认 `origin` |
| `git_branch` TEXT NOT NULL DEFAULT 'main' | 默认分支（未指定时使用） |
| `git_allow_branch_override` INTEGER NOT NULL DEFAULT 0 | 是否允许远程指令指定分支 |
| `git_timeout_sec` INTEGER NOT NULL DEFAULT 120 | Git 单命令超时秒数（1–3600） |

#### `deploy_runs` 新增字段

| 字段 | 说明 |
|---|---|
| `branch` TEXT NOT NULL DEFAULT '' | 本次运行实际使用的分支（未启用 Git 时为空） |
| `commit_sha` TEXT NOT NULL DEFAULT '' | Git 同步后 `HEAD` 完整 SHA（未启用 Git 时为空） |

`deploy_runs.trigger` 新增取值：`feishu_bot` / `dingtalk_bot`，历史列表、运行日志、通知模板中显示「飞书指令」「钉钉指令」；运行记录与日志开头展示分支与短 SHA。

---

## 5. Git 拉取与切分支设计

### 5.1 配置字段与 UI

在配置详情的「基础信息」页签新增「Git 拉取与分支」分组（见 `docs/ui-design.md` 10.7）：

- 开关「构建前同步 Git」（`git_enabled`，默认关）。
- 远端名称（`git_remote`，默认 `origin`）。
- 默认分支（`git_branch`，默认 `main`）。
- 开关「允许远程指令指定分支」（`git_allow_branch_override`，默认关；关闭时仅用默认分支）。
- 超时（`git_timeout_sec`，默认 120 秒）。
- 说明文案：需要本机已安装 Git 并配置好拉取凭据（SSH 密钥 / credential helper）；工作区有未提交修改时本次运行会失败，不会自动 reset 或 stash。

### 5.2 执行流程（构建前，与触发来源无关；GUI 手动、定时、远程指令都生效）

1. **定位仓库**：在配置的 `ProjectDir` 执行 `git rev-parse --show-toplevel`；目录不存在/不是 Git 仓库 → 失败「项目目录不是 Git 仓库或目录不存在」。
2. **校验参数**：分支名按 3.1 规则校验；远端名非空且以字母数字开头、只含 `[A-Za-z0-9._/-]`，禁止以 `-` 开头。所有命令用 `exec.CommandContext` 参数数组执行，不拼 shell。
3. **拉取远端**：`git fetch --prune <remote>`（`GIT_TERMINAL_PROMPT=0`，超时 `git_timeout_sec`）；失败输出 stderr 末 20 行（脱敏 URL 中的账号/令牌）。
4. **校验工作区干净**：`git status --porcelain`；有输出（已修改/暂存/未跟踪文件）→ 失败并列出前 10 个文件，提示「工作区有未提交修改，请先提交或清理后重试」；不自动 stash/reset。
5. **确认远端分支存在**：`git rev-parse --verify refs/remotes/<remote>/<branch>`，不存在 → 失败「远端 <remote> 不存在分支 <branch>」。
6. **切换/快进分支**：
   - 本地无该分支：`git checkout -b <branch> --track <remote>/<branch>`；
   - 本地有该分支且未处于其他分支：先 `git checkout <branch>`，再 `git merge --ff-only <remote>/<branch>`；非快进（分叉）→ 失败「本地分支 <branch> 与远端分叉，无法快进，请人工处理」，不强行 reset/强推；
   - 已在该分支：直接 `git merge --ff-only <remote>/<branch>`；
   - 本地有未推送提交但与远端不相干导致非快进：同上失败提示。
7. **记录结果**：`git rev-parse HEAD` 写入运行记录 `commit_sha`、`branch`；日志输出「Git 同步完成：<remote>/<branch> @ <短 SHA>」。
8. 继续既有构建/部署流程。

### 5.3 权限与凭据

- 不在本工具内存储 Git 账号密码/Token；复用本机 Git 已配置的 SSH key、ssh-agent、credential helper、`known_hosts`。
- 非交互执行：环境变量 `GIT_TERMINAL_PROMPT=0`、`GIT_ASKPASS` 保持系统默认或置空；SSH 使用 `BatchMode=yes` 避免卡输入密码（可选通过 `GIT_SSH_COMMAND` 注入但保留用户已有配置时仅设置 `GIT_TERMINAL_PROMPT=0`）。
- 日志脱敏：将输出中 `https://user:pass@host`、`http://token@host` 形式替换为 `https://***@host`；不记录环境变量内容。
- 代理沿用本机 Git / 系统环境变量（`HTTP_PROXY` 等），不在本工具重复配置。

### 5.4 超时、取消与异常

| 场景 | 处理 |
|---|---|
| fetch 超时（默认 120s，可配置 1–3600） | 杀掉 git 进程树，运行失败「Git 拉取超时（Ns），请检查网络或凭据」 |
| 用户取消运行 | 取消 context 杀掉当前 git 子进程，运行标记取消；若在 checkout 过程中取消，下次运行会先检查工作区/分支并给出明确错误 |
| 远端不可达 / 认证失败 | 失败并展示 stderr 末 20 行（已脱敏），提示检查网络、SSH key 或 credential helper |
| 工作区有未提交修改 | 构建前失败，列出文件，提示手动提交/清理；不自动处理 |
| 本地分支与远端分叉 | 失败并提示人工处理（rebase/merge/reset），不强制覆盖 |
| `.git/index.lock` 残留 | 报错「检测到 .git/index.lock，可能有未结束的 Git 操作」，不自动删除 |
| 分支名非法 | 指令直接拒绝（远程）或表单保存校验失败（配置默认分支） |
| 未安装 Git | 失败「未找到 git 命令，请先安装 Git 并加入 PATH」 |
| 同项目目录并发 | 项目目录锁拒绝后到任务，提示占用配置名 |

### 5.5 CLI 预留（P1）

`dtk build detect` 可附带检测项目是否为 Git 仓库与当前分支；不提供任意目录执行 git 的远程命令接口。

---

## 6. 安全设计

1. **最小权限**：机器人默认关闭；创建后默认拒绝所有用户/群，必须显式配置白名单并授权至少一个配置才能启用；`allow_all` 默认关闭且 UI 需二次确认。
2. **凭据保护**：飞书/钉钉 Secret 明文只存在于进程内存与表单输入；落库用现有 master key AES-GCM 加密；列表/日志/错误消息只显示掩码或「已配置」。
3. **审计**：每条指令（含被拒绝）写 `im_command_logs` 与 `slog`（bot_id、provider、sender、command、branch、run_id、结果），不记录凭据与完整回调体。
4. **防伪造**：飞书长连接/钉钉 Stream 由官方 SDK 校验收到的凭据与通道。
5. **防重复执行**：事件去重 + 配置运行中互斥 + 项目目录锁 + 指令限流。
6. **分支安全**：分支参数严格白名单校验、不经 shell、不做强制覆盖；工作区脏或分叉直接失败。
7. **服务模式**：连接由后台服务持有；GUI 在服务运行中只读展示状态并阻止写入（与入站回调一致）；设置变更后通过现有重载事件通知后台重连。

---

## 7. 设置与配置项

- 机器人自身配置存 `im_bots` 表，不散落 settings。
- 飞书/钉钉均采用长连接/Stream，**不需要公网回调地址**，不依赖入站回调端口。
- Git 配置存 `deploy_configs` 新增列；旧配置默认 `git_enabled=0`，升级后行为与原来完全一致。

---

## 8. 异常与降级

| 场景 | 处理 |
|---|---|
| 平台网络断开/凭据失效 | 指数退避重连（2s/5s/15s/30s，封顶 60s）；状态置 `error` 并记录 `last_error`；连续失败不影响其他机器人；提供「重试」按钮 |
| 飞书/钉钉 3 秒内未回复 | 业务处理必须异步：收到消息后仅做解析/入队/快速 ack，触发流水线放到 goroutine；超时由平台重推时靠事件去重兜底 |
| 应用配置被修改 | 停用后重新启用生效；Manager 保存时 Reload（停止旧连接→按新配置启动） |
| run 结束通知丢失 | 指令记录保留 run_id，用户可发「状态」查询；后端重启时扫描 running 的指令记录重新挂接完成回调或标记 interrupted |
| 服务/GUI 同时运行 | 由后台服务独占机器人连接；GUI 只读状态，通过事件刷新 |
| 目标配置被删除 | 启动或解析时校验配置存在；不存在时回复「配置不存在」，指令记录标 rejected；不自动删除授权记录（UI 标记「配置已删除」） |
| Git 失败 | 运行失败并写入运行摘要/通知；远程指令结果回复中带 Git 阶段与错误摘要 |

---

## 9. 验收标准

1. 飞书、钉钉分别配置真实机器人后，授权用户发送 `打包 <别名>` 能创建一条 `trigger=*_bot` 的 running 记录，并立即收到受理回执；完成后收到成功/失败结果（含分支与短 SHA）。
2. `打包 <别名> <分支>`：配置启用 Git 且允许指定分支时，流水线实际 checkout 到该分支并快进到远端最新提交；配置未启用 Git 或禁止指定分支时指令被拒绝且文案正确。
3. 配置启用 Git 后，GUI 手动运行/定时任务同样先执行 Git 拉取与切分支；工作区有未提交修改、本地分支分叉、远端分支不存在、分支名非法、fetch 超时、Git 未安装分别失败并给出第 5.4 节文案。
4. 未授权用户/群、未授权配置、未知配置、同配置运行中、重复事件分别被正确拒绝且文案匹配第 3.2 节；`im_command_logs` 可查。
5. 同一消息重推 3 次只产生 1 条运行记录；同一配置并发两条指令只有一条成功；不同配置共享同一项目目录时后到任务被目录锁拒绝。
6. 飞书、钉钉在无公网 IP 的 Windows 机器上通过长连接/Stream 收发正常；机器人停用/异常不影响现有 GUI、通知、定时任务；重启后启用中的机器人自动重连。
7. 设置页机器人列表/表单/状态、远程指令记录，以及配置详情「Git 拉取与分支」分组在浅/深色下截图走查通过。
8. 飞书/钉钉 Secret 在数据库、日志、UI 中均不以明文出现；Git 输出中的 URL 凭据被脱敏；回调/消息/未授权指令有审计记录。

---

## 10. 任务拆分（Iter 12 建议）

- **T-R-01（UI 先行）**：`docs/ui-design.md` 第 10 节定稿（机器人卡片、飞书/钉钉动态表单、指令记录、状态与截图用例；配置详情 Git 同步分组）。
- **T-R-02**：数据层 `im_bots` / `im_bot_configs` / `im_command_logs` / `im_event_dedup` + `deploy_configs` Git 字段、`deploy_runs.branch/commit_sha` 与 store 加密/清理 + 单测。
- **T-R-03**：Git 同步步骤 `internal/git` + `pipeline` 前置执行（fetch、工作区校验、快进切换、SHA 记录、超时/取消、输出脱敏、项目目录锁）+ 单测（本地临时 bare 仓库模拟远端、脏工作区、分叉、非法分支）。
- **T-R-04**：`internal/remotebot` 核心：Manager、指令解析（含分支）、权限/限流/去重、Runner 触发、完成后回复、指令记录。
- **T-R-05**：飞书适配器（长连接 + 回复/卡片 + 测试连接）与单测（mock 事件注入优先，真实连接手工验收）。
- **T-R-06**：钉钉适配器（Stream + sessionWebhook 回复 + 测试连接）与单测。
- **T-R-07**：UI 接线（`remote_bots_ui.go`、`remote_logs_ui.go`、配置表单 Git 分组）、状态与重载事件、服务模式只读与状态联动。
- **T-R-08**：联调、Iter 12 截图走查、文档更新、测试与 dev 提交；P1：`dtk bot` CLI、指令取消/日志/重新打包。