# 远程打包机器人功能设计（飞书 / 企业微信 / 钉钉）

> 版本：v1.0（2026-12-21）
> 关联：`docs/ui-design.md` 第 10 节、`docs/task-plan.md` Iter 12
> 实现载体：沿用现有 `deploy-toolkit` 流水线与通知/入站基础设施，新增 `internal/remotebot`

---

## 1. 背景与目标

部署工具已具备多技术栈构建、通知推送（含飞书/钉钉卡片按钮）、入站回调与一次性动作令牌。现在希望值班或开发同学**在 IM 里直接发起打包**，不用回到打包机器前操作 GUI。

**目标**

- 在飞书、企业微信、钉钉三个平台中，通过机器人会话发送一条指令即可触发一个既有部署配置的打包/部署流程，并收到受理回执与最终结果。
- 支持配置别名、白名单授权、防重复触发、同配置并发保护、操作审计。
- 设置页提供统一的「远程打包机器人」管理界面与「远程指令记录」。

**非目标（本期不做）**

- **个人微信**：没有官方机器人收消息接口，不做任何 hook/逆向；本设计中的「微信」指**企业微信自建应用**。
- 不新增一套构建引擎：打包即触发既有部署配置的完整流水线（构建 + 产物上传/部署），与 GUI 点击运行等价。
- 不解析任意命令或执行 shell；指令只做配置名/别名映射。
- 当前流水线按配置的本地项目目录构建，不包含 git 拉取/切分支能力，因此首版**不支持通过指令切分支**；指令中的未知参数直接拒绝并提示。

---

## 2. 总体架构

```
飞书长连接 / 钉钉 Stream / 企业微信回调
                  │ 统一事件
                  ▼
        internal/remotebot.Manager
   ┌──────────────┼────────────────┐
   │ Provider 适配 │ CommandRouter   │ Auth/Policy
   │ 飞书/企微/钉钉 │ 解析+映射配置   │ 白名单/配置授权/限流/去重
   └──────────────┴────────────────┘
                  │ 触发（复用手动运行入口）
                  ▼
            既有 pipeline / store / events
                  │ RunFinished
                  ▼
        结果回复到来源会话（文本/卡片）
```

- `internal/remotebot/manager.go`：生命周期、启停、状态事件、日志落库、调用 `Runner`。
- `internal/remotebot/provider.go`：统一 `Provider` 接口与归一化消息模型。
- `internal/remotebot/provider_feishu.go` / `provider_dingtalk.go` / `provider_wecom.go`：三家协议适配。
- `internal/remotebot/command.go`：指令解析、配置/别名匹配、白名单校验。
- `internal/remotebot/reply.go`：结果模板、消息/卡片渲染。
- `internal/remotebot/store.go`：机器人配置、授权配置、指令记录、幂等去重。
- 令牌/密钥字段复用现有 store 的 AES-GCM 加密能力（同通知渠道 secret）；日志中不打印 Secret/Token/AESKey。

### 2.1 三家平台适配

| 平台 | 接入形态 | 收消息方式 | 是否需公网 | 发送方式 | 所需凭据 |
|---|---|---|---|---|---|
| 飞书 | 企业自建应用机器人 | 长连接（`im.message.receive_v1`） | 否 | 开放平台 OpenAPI（回复消息/发送消息，支持交互卡片） | App ID、App Secret |
| 钉钉 | 企业内部机器人（应用机器人） | Stream 模式（WebSocket） | 否 | 优先 `sessionWebhook` 回复，失效时走 OpenAPI | Client ID(AppKey)、Client Secret(AppSecret)、RobotCode |
| 企业微信 | 自建应用（成员→应用单聊会话） | 回调 URL（GET 验证 + POST 加密消息） | **是**：需公网 HTTPS 反向代理到本机入站端口 | 应用消息接口 `message/send`（`agentid` + `touser`） | CorpID、AgentId、应用 Secret、回调 Token、EncodingAESKey |

说明：

- 飞书与钉钉使用官方长连接/Stream SDK，本机只需出站访问公网即可，适合 Windows 桌面/后台服务模式。
- 企业微信自建应用没有官方长连接收消息方式：需在设置中配置公网 HTTPS 回调地址（复用现有入站回调的「对外地址」反向代理，路径 `/callbacks/wecom/{bot_id}`）；企业微信自建应用默认接收成员发给应用的会话消息，群聊 @ 能力取决于企业微信应用类型，首版按**单聊会话**验收。
- 现有通知渠道的自定义群机器人保持原样（只能发不能收）；本功能是新增的应用机器人。
- 三家适配器均启用前做凭据校验/测试连接：飞书、钉钉尝试建立连接并等待 ready（超时 15s）；企业微信调用获取 access_token 校验凭据并检查回调地址可达性（无对外地址时保存成功但状态为「等待回调地址」）。

### 2.2 Provider 接口

```go
type IncomingMessage struct {
    Provider  string // feishu | wecom | dingtalk
    BotID     string
    EventID   string // 平台事件 ID（去重）
    MessageID string // 平台消息 ID（去重/回复用）
    ChatID    string // 飞书 chat_id / 企微 conversation / 钉钉 conversationId
    ChatType  string // p2p | group
    SenderID  string // open_id / userid / staffId
    SenderName string
    Text      string // 去掉 @机器人 后的文本
    Mentioned bool
    ReplyCtx  json.RawMessage // 平台回复上下文，如钉钉 sessionWebhook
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

`ReplyMessage` 支持 `Title / Text / Markdown / Actions []ActionButton / Severity`：飞书渲染为 interactive 卡片（按钮可用时），钉钉渲染为 markdown/actionCard，企业微信渲染为 markdown 文本消息（无按钮时带文字指令提示）。

---

## 3. 指令与交互

### 3.1 指令集

| 指令 | 别名 | 说明 | 阶段 |
|---|---|---|---|
| `打包 <配置或别名>` | `构建` / `build` | 触发指定配置的完整流水线；执行中返回 run_id，结束后回复结果 | P0 |
| `列表` | `配置` / `list` | 列出当前机器人允许触发的配置及别名 | P0 |
| `状态 [配置或别名]` | — | 查询最近一次（或指定配置的）运行状态 | P0 |
| `帮助` | `help` / `?` | 展示指令说明 | P0 |
| `取消 <配置或别名>` | — | 取消该配置当前运行中的任务 | P1 |
| `日志 <配置或别名>` | — | 返回最近一次运行的日志尾部 | P1 |
| `重新打包 <配置或别名>` | — | 再次触发最近一次成功/失败的配置 | P1 |

解析规则：

- 去掉 @机器人 前缀、首尾空白、全角空格归一为半角；兼容 `打包 配置` 与 `打包@机器人`。
- 配置匹配顺序：别名（大小写不敏感）→ 配置名称精确匹配；同机器人下别名唯一且不能是内置指令词。
- 指令后出现多余参数（如分支名/未知 key=value）→ 拒绝并提示「当前版本仅支持触发既有配置，不支持切换分支或额外参数」。
- 群聊仅处理 @机器人 的消息；单聊直接处理；空消息/非文本消息（图片、文件等）回复帮助提示。

### 3.2 回复模板

**受理成功（同步立即回复，3 秒内）**

```
⏳ 已受理打包：cmdb（配置：cmdb-prod）
运行 ID：r-8f3a2c
任务已开始，完成后会在本会话回复结果。
```

**运行结束（异步回复）**

```
✅ 打包成功：cmdb（配置：cmdb-prod）
运行 ID：r-8f3a2c
耗时：1 分 42 秒
摘要：构建成功，产物 app.jar 已上传 2 台主机
[查看日志]  [重新打包]  （P1，需配置对外地址或平台卡片回调）
```

失败时 `❌ 打包失败` 并附退出阶段、最后 10 行错误摘要（脱敏、截断 ≤1000 字）；取消时 `⏹ 已取消`。

**拒绝/错误模板（统一中文文案）**

| 场景 | 文案 |
|---|---|
| 未授权用户 | `你还没有权限触发打包，请联系管理员把你的账号加入该机器人的允许名单。` |
| 群未授权 | `当前群未授权触发打包，请联系管理员添加。` |
| 配置不在授权范围 | `配置「xxx」未授权给本机器人，可发送「列表」查看可触发的配置。` |
| 配置不存在 | `未找到配置「xxx」，发送「列表」查看可触发的配置。` |
| 同配置运行中 | `配置「xxx」正在运行（运行 ID：r-xxxx），请等待完成后再试。` |
| 触发人为空/机器人自身 | 忽略不回复，直接记录 debug 日志 |
| 触发频率过高 | `指令过于频繁，请 10 秒后再试。` |
| 平台异常 | `机器人暂时不可用，请稍后重试或查看应用日志。`（同时写错误日志与连接状态） |

### 3.3 触发流程

1. Provider 收到事件 → 归一化 → 先查 `im_event_dedup(provider, event_id/message_id)`，重复直接丢弃。
2. 过滤机器人自己发送的消息、非文本/未 @ 的群消息。
3. 解析指令 → 帮助/列表直接回复。
4. 校验机器人启用状态、用户/群白名单（允许所有人开关默认关闭）、限流（每用户 10 秒 1 次，每机器人 60 次/分钟）。
5. 解析配置/别名并校验配置授权；检查该配置是否有 running 运行记录，有则拒绝（不排队）。
6. 复用现有手动运行入口创建 `running` 记录并启动流水线；`trigger` 记为 `feishu_bot` / `wecom_bot` / `dingtalk_bot`；写 `im_command_logs` 关联 `run_id`。
7. 立即回复受理消息；Manager 订阅运行结束事件（与 `finalizeRun` 同一完成点），根据 `run_id` 查指令记录，向来源 `chat_id` 回复结果卡片。
8. 桌面/服务重启恢复：已连接机器人自动重连；未完成的指令记录标记 `interrupted`，下次查询状态时按 run 实际状态展示。

### 3.4 并发与幂等

- 同一平台事件/消息 ID 只处理一次（保留 7 天），防止飞书/钉钉超时重推导致重复打包。
- 同一配置同一时间只允许一个 running 运行；第二条指令直接拒绝并带上当前 run_id。
- 不合并、不排队（首版）；后续如需排队可加配置级开关。

---

## 4. 数据模型

新增表（SQLite，沿用 store 迁移方式，旧库自动 ALTER/CREATE）：

### `im_bots`

| 字段 | 说明 |
|---|---|
| `id` TEXT PK | 机器人 ID（短 UUID） |
| `provider` TEXT | `feishu` / `wecom` / `dingtalk` |
| `name` TEXT | 名称，≤30 字 |
| `enabled` INTEGER | 是否启用 |
| `config_enc` TEXT | 平台凭据 JSON 的 AES-GCM 密文（AppSecret / ClientSecret / EncodingAESKey 等） |
| `config_meta` TEXT | 非敏感字段 JSON（AppID/ClientID/RobotCode/CorpID/AgentID/回调 Token） |
| `allow_all` INTEGER | 是否允许所有人/群（默认 0） |
| `allowed_users` TEXT | JSON 数组：允许的用户标识 |
| `allowed_chats` TEXT | JSON 数组：允许的群/会话标识 |
| `status` TEXT | `disabled` / `connecting` / `connected` / `error` / `waiting_callback` |
| `last_error` TEXT | 最近错误（脱敏，≤500 字） |
| `last_connected_at` TEXT | 最近连接成功时间 |
| `created_at` / `updated_at` TEXT | 时间 |

### `im_bot_configs`

| 字段 | 说明 |
|---|---|
| `id` INTEGER PK | 自增 |
| `bot_id` TEXT | 所属机器人 |
| `config_id` TEXT | 对应 `deploy_configs.id` |
| `alias` TEXT | 指令别名（可空，空则使用配置名称；同机器人唯一，忽略大小写） |
| `enabled` INTEGER | 是否授权该配置 |
| 唯一约束 | `(bot_id, config_id)`、`(bot_id, alias)`（alias 非空时由代码校验） |

### `im_command_logs`

| 字段 | 说明 |
|---|---|
| `id` TEXT PK | 记录 ID |
| `bot_id` / `provider` | 来源机器人/平台 |
| `chat_id` / `chat_type` / `sender_id` / `sender_name` | 来源会话与用户 |
| `message_id` / `event_id` | 平台消息/事件 ID |
| `raw_text` TEXT | 原始文本（≤500 字） |
| `command` TEXT | 解析出的指令（build/list/status/help/unknown） |
| `args` TEXT | 参数/匹配到的配置名 |
| `config_id` / `run_id` | 关联配置与运行 |
| `status` TEXT | `accepted` / `rejected` / `duplicate` / `completed_ok` / `completed_fail` / `cancelled` / `interrupted` |
| `error` TEXT | 拒绝或失败原因（脱敏，≤500 字） |
| `reply` TEXT | 最近一次回复摘要（≤500 字） |
| `created_at` / `finished_at` TEXT | 时间 |

保留策略：`im_command_logs` 保留最近 500 条（或 30 天，先到为准）；`im_event_dedup` 7 天清理；随现有日志清理任务执行。

### 触发来源展示

`deploy_runs.trigger` 新增取值：`feishu_bot` / `wecom_bot` / `dingtalk_bot`，历史列表、运行日志、通知模板中显示「飞书指令」「企业微信指令」「钉钉指令」。

---

## 5. 安全设计

1. **最小权限**：机器人默认关闭；创建后默认拒绝所有用户/群，必须显式配置白名单并授权至少一个配置才能启用；`allow_all` 默认关闭且 UI 需二次确认。
2. **凭据保护**：所有 Secret / Token / EncodingAESKey 明文只存在于进程内存与表单输入；落库用现有 master key AES-GCM 加密；列表/日志/错误消息只显示掩码或「已配置」。
3. **审计**：每条指令（含被拒绝）写 `im_command_logs` 与 `slog`（bot_id、provider、sender、command、run_id、结果），不记录凭据与完整回调体。
4. **防伪造**：飞书长连接/钉钉 Stream 由官方 SDK 校验收到的凭据与通道；企业微信回调校验 `msg_signature`（SHA1(sort(token,timestamp,nonce,echostr/encrypt))）并 AES 解密，失败不进入指令解析。
5. **防重复执行**：事件去重 + 配置运行中互斥 + 指令限流。
6. **不执行任意命令**：指令只映射已授权配置，未知参数拒绝；不拼接 shell。
7. **服务模式**：连接由后台服务持有；GUI 在服务运行中只读展示状态并阻止写入（与入站回调一致）；设置变更后通过现有重载事件通知后台重连。

---

## 6. 设置与配置项

设置页「远程打包机器人」卡片字段见 `docs/ui-design.md` 第 10 节；机器人自身配置存 `im_bots` 表，不散落 settings。企业微信回调复用入站回调的：

- `inbound_public_url`（对外地址，例如 `https://dtk.example.com`）
- 入站监听端口 `inbound_port`（默认 8787）
- 回调路径：`<对外地址>/callbacks/wecom/<bot_id>`

若入站监听未启用但配置了企业微信机器人，后端仍需为回调启动 HTTP 监听（只注册 `/callbacks/wecom/` 路由，其余返回 404）；是否启用监听在设置页给出状态提示。

---

## 7. 异常与降级

| 场景 | 处理 |
|---|---|
| 平台网络断开/凭据失效 | 指数退避重连（2s/5s/15s/30s，封顶 60s）；状态置 `error` 并记录 `last_error`；连续失败不影响其他平台机器人；提供「重试」按钮 |
| 飞书/钉钉 3 秒内未回复 | 业务处理必须异步：收到消息后仅做解析/入队/快速 ack，触发流水线放到 goroutine；超时由平台重推时靠事件去重兜底 |
| 企业微信回调验签失败/超时 | 5 秒内返回 200 空串或错误码，不触发；记录审计日志；多次失败只记日志不自动禁用 |
| 应用配置被修改 | 停用后重新启用生效；Manager 保存时 Reload（停止旧连接→按新配置启动） |
| run 结束通知丢失 | 指令记录保留 run_id，用户可发「状态」查询；后端重启时扫描 running 的指令记录重新挂接完成回调或标记 interrupted |
| 服务/GUI 同时运行 | 由后台服务独占机器人连接；GUI 只读状态，通过事件刷新 |
| 目标配置被删除 | 启动或解析时校验配置存在；不存在时回复「配置不存在」，指令记录标 rejected；不自动删除授权记录（UI 标记「配置已删除」） |

---

## 8. 验收标准

1. 三个平台分别配置真实机器人后，授权用户发送 `打包 <别名>` 能创建一条 `trigger=*_bot` 的 running 记录，并立即收到受理回执；完成后收到成功/失败结果。
2. 未授权用户/群、未授权配置、未知配置、同配置运行中、重复事件分别被正确拒绝且文案匹配第 3.2 节；`im_command_logs` 可查。
3. 同一消息重推 3 次只产生 1 条运行记录；同一配置并发两条指令只有一条成功。
4. 飞书、钉钉在无公网 IP 的 Windows 机器上通过长连接/Stream 收发正常；企业微信配置公网 HTTPS 回调后回调验证通过并能收发单聊消息。
5. 机器人停用/异常时不影响现有 GUI、通知、定时任务的运行；重启后启用中的机器人自动重连。
6. 设置页机器人列表、表单（三家动态字段）、状态芯片、测试连接、删除确认、指令记录及错误态在浅/深色下截图走查通过。
7. 凭据在数据库、日志、UI 中均不以明文出现；回调验签失败、重复事件、未授权指令有审计记录。

---

## 9. 任务拆分（Iter 12 建议）

- **T-R-01（UI 先行）**：`docs/ui-design.md` 第 10 节定稿；设置页「远程打包机器人」卡片、「远程指令记录」卡片、三家动态表单、空/错/连接状态与截图用例。
- **T-R-02**：数据层 `im_bots` / `im_bot_configs` / `im_command_logs` / `im_event_dedup` + model + store CRUD/加密/清理 + 单测。
- **T-R-03**：`internal/remotebot` 核心：Manager、指令解析、权限/限流/去重、Runner 触发、完成后回复、指令记录。
- **T-R-04**：飞书适配器（长连接 + 回复/卡片）与单测（mock 事件注入优先，真实连接作为手工验收）。
- **T-R-05**：钉钉适配器（Stream + sessionWebhook 回复 + 重试）与单测。
- **T-R-06**：企业微信适配器（回调验签/加解密/echstr、message/send、对外地址提示）与单测；入站服务路由扩展。
- **T-R-07**：UI 接线（`remote_bots_ui.go`、`remote_logs_ui.go`）、事件 Reload、服务模式只读与状态联动。
- **T-R-08**：CLI（P1）：`dtk bot list/add/enable/disable/test/logs`（可选）、文档更新、Iter 12 截图走查、测试与提交。