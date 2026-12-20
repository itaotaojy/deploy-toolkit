# 功能详细设计：构建后通知 / 多技术栈构建 / Windows 服务模式 / 插件市场

> 版本：v1.0（2026-12-20）
> 范围：本文只覆盖四项需求的功能详细设计——① 构建后通知（补齐"只能发出、不能接收"）② 多技术栈构建（Gradle / NPM / Go / Python）③ Windows 服务模式 ④ 插件市场。入站 Webhook 触发、REST API、Agent/HA、通用阶段编排不在本文范围（见 `docs/ci-cd-platform-design.md`、`docs/ci-cd-functional-design.md`）。
> 每项按「目标与用户故事 → 功能清单 → 入口与交互 → 字段/规则 → 流程 → 异常场景 → 验收标准」组织；优先级 **P0** 首版必须、**P1** 紧随、**P2** 增强。

---

## 一、构建后通知

### 1.1 现状与目标

现状（代码事实）：
- `internal/hook` 只有出站：按 URL 自动识别钉钉/企微（`msgtype:text`）/飞书（`msg_type:text`）/通用 JSON，`Send` 阻塞 10 秒超时，部署结束时由 `pipeline.go` 调用一次，整个配置仅一个 `hook_url`。
- `internal/notify` 有 `popup / toast / off` 三种模式，但 `showToast` 目前只写 `slog`（未真正接入 Windows Toast）；结果弹窗固定调 `notify.Show(..., WindowsPopup)`。
- 没有通知渠道管理、没有发送记录、没有重试、没有事件细分、无法接收任何回调。

目标：把"部署完成后发一条文本"升级为**可配置、可观测、双向的通知子系统**——出站覆盖钉钉/企微/飞书/自定义 Webhook/系统通知，支持规则、模板、重试、记录；"接收"补齐为**发送回执 + IM 回调（卡片按钮）+ 通用入站通知**。

### 1.2 用户故事

| 编号 | 用户故事 |
|---|---|
| US-N1 | 作为开发者，部署成功/失败后我希望钉钉/企微/飞书群收到一条格式清晰的消息（结果、耗时、失败摘要），并且能在设置页先「发送测试」确认渠道可用 |
| US-N2 | 作为维护者，我希望不同配置发到不同群，或统一发到运维群；失败必发、成功可选 |
| US-N3 | 作为用户，我希望系统级通知（Windows Toast/弹窗）真正可用，并且关闭应用内弹窗时仍能收到系统提醒 |
| US-N4 | 作为值班同学，我希望消息里能直接带「查看日志 / 重新部署 / 取消运行」按钮，在群里就能操作（P2） |
| US-N5 | 作为管理员，我希望每条通知的发送结果可查（成功/失败/重试/HTTP 状态/响应），出问题能定位是渠道配置还是网络 |
| US-N6 | 作为外部系统，我希望能向本工具推送通知（如备份完成/磁盘告警），统一在通知中心与桌面提醒里展示（P2） |

### 1.3 功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-N1 | 通知渠道管理 | P0 | 新增/编辑/删除/启停多个渠道；每渠道独立配置（名称、类型、地址、密钥、@、消息格式、自定义头、代理） |
| F-N2 | 四种出站渠道 | P0 | 钉钉群机器人、企业微信群机器人、飞书群机器人、通用 Webhook |
| F-N3 | 渠道测试发送 | P0 | 保存后或列表中点「发送测试」，实时显示 HTTP 状态与平台返回的 errcode/errmsg |
| F-N4 | 通知事件与规则 | P0 | 事件类型 × 结果（成功/失败/取消）× 作用域（全局/指定配置）× 渠道集合；支持多条规则、自定义模板 |
| F-N5 | 消息模板 | P0 | 内置成功/失败/取消模板（Markdown），支持自定义模板与变量；模板预览 |
| F-N6 | 失败摘要 | P0 | 失败通知自动附：失败阶段、失败主机与错误信息、最后 N 行日志（默认 10 行，0–50 可配） |
| F-N7 | 可靠的异步发送 | P0 | 通知不阻塞主流程；持久化队列；超时 10s；指数退避重试 3 次；仅网络/5xx/429 重试 |
| F-N8 | 发送记录与通知中心 | P0 | `notify_logs` 记录每次发送（状态、HTTP、错误、耗时、重试次数）；GUI 列表 + 筛选 + 重发 |
| F-N9 | 系统通知补齐 | P0 | 真正接入 Windows Toast（非绿色版不可用时回退弹窗）；应用内提示条保留；设置项控制 |
| F-N10 | 限流与合并 | P1 | 同渠道 20 条/分钟排队；同一 run 同一渠道去重；超长消息按渠道上限截断并保留头部+链接 |
| F-N11 | 静默时段 | P1 | 如 23:00–07:00：非失败类通知暂缓到结束后发送，失败类照发 |
| F-N12 | 富文本/卡片消息 | P1 | 飞书交互卡片 / 钉钉 markdown+@ / 企微 markdown；群内展示更友好 |
| F-N13 | 接收：发送回执 | P0 | 每条记录保存平台返回码与响应体摘要（脱敏），失败可在 UI 看到原因（如"关键词不匹配"） |
| F-N14 | 接收：IM 回调 | P2 | 卡片按钮回调端点 `POST /callbacks/im/{channel_id}`：校验签名/一次性 action token，支持「取消运行 / 重新部署 / 打开日志页」，操作白名单 + 二次确认 |
| F-N15 | 接收：通用入站通知 | P2 | `POST /callbacks/notify/{rule_id}`（HMAC 校验）：外部系统推送文本/结构化事件 → 写通知中心 + 触发桌面系统通知 |
| F-N16 | 服务模式降级 | P0 | Windows 服务运行在 Session 0，桌面 Toast/弹窗不可用 → 自动跳过系统通知仅走出站渠道；服务模式设置页有明确提示 |
| F-N17 | CLI 管理 | P1 | `dtk notify channels|rules|logs|test`，服务模式下无需打开 GUI 即可配置与排障 |

### 1.4 渠道规格

| 类型 `kind` | 地址与鉴权 | 消息体 | 平台特征与限制 |
|---|---|---|---|
| `dingtalk` 钉钉自定义机器人 | `https://oapi.dingtalk.com/robot/send?access_token=…`；可选「加签」secret；可选关键词（在模板中保证包含可配关键词） | `text`：`{"msgtype":"text","text":{"content":"…"},"at":{"atMobiles":[],"isAtAll":false}}`；`markdown`：`{"msgtype":"markdown","markdown":{"title":"…","text":"…"}}` | 加签：`timestamp`（毫秒）+ `sign = urlencode(Base64(HMAC-SHA256(key=secret, msg=timestamp+"\n"+secret)))` 追加到 URL；成功 `errcode=0`，常见错误 `310000`（关键词/签名不匹配）需把 errmsg 显示给用户；限制约 20 条/分钟 |
| `wecom` 企业微信群机器人 | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…`；无签名 | `text`：`{"msgtype":"text","text":{"content":"…","mentioned_mobile_list":[]}}`；`markdown`：`{"msgtype":"markdown","markdown":{"content":"…"}}` | markdown 上限 4096 字节、text 上限 2048 字节，超出截断；成功 `errcode=0`；错误码同样展示 errmsg |
| `feishu` 飞书群机器人 | `https://open.feishu.cn/open-apis/bot/v2/hook/{token}`；可选签名校验 secret | `text`：`{"msg_type":"text","content":{"text":"…"}}`；`interactive` 卡片（P1）；开启签名时 body 加 `timestamp`（秒）与 `sign` | 签名：`sign = Base64(HMAC-SHA256(key=timestamp+"\n"+secret, msg=""))`；返回 `code=0` 为成功（**注意与钉钉 errcode 字段不同**，适配器统一解析） |
| `webhook` 通用 Webhook | 任意 URL；可选自定义请求头（键值对，值可引用密钥）、可选 secret（HMAC 签名头 `X-DTK-Signature: sha256=…` + `X-DTK-Timestamp`） | 默认 JSON：`{"event":"deploy_finished","ok":true,"text":"…","config":"…","run_id":"…","duration_ms":1234,"url":"…"}`；可选「发送渲染后的文本作为 body（text/plain）」 | 2xx 视为成功；支持代理设置 |
| `system` 系统通知 | 无需地址，对应设置中的系统通知模式 | — | 仅桌面 GUI 进程可用：`toast`（Windows Toast：通过 WinRT `Windows.UI.Notifications` 或 `powershell` 回退；需要 AppUserModelID 注册）/ `popup`（现有 MessageBox）/ `off`；服务模式自动不可用 |

**渠道字段**

| 字段 | 适用 | 必填 | 校验/说明 |
|---|---|---|---|
| `name` | 全部 | 是 | 1–32 字符，唯一 |
| `kind` | 全部 | 是 | 上表枚举 |
| `url` | 除 system | 是 | `http(s)://`；保存时自动识别平台并校验路径特征（如钉钉须含 `access_token=`）；**含 token 的 URL 以 AES-GCM 加密存 `url_enc`**，列表/日志只显示掩码 `https://oapi.dingtalk.com/…?access_token=****` |
| `secret` | dingtalk/feishu/webhook | 否 | 加密存储；写入后不回显，只显示「已设置/未设置」+「清除」 |
| `msg_format` | dingtalk/wecom/feishu | 否 | `text`（默认）/ `markdown` / `card`（P1） |
| `at_mobiles` / `at_all` | dingtalk/wecom | 否 | 失败通知默认 `at_all` 由规则配置（见 1.5） |
| `headers` | webhook | 否 | 最多 20 个；值支持 `{{secrets.xxx}}` 引用；敏感头加密存储 |
| `proxy` | 全部 | 否 | 空 = 跟随全局/环境变量 `HTTPS_PROXY`；`direct` = 强制直连 |
| `timeout_secs` | 全部 | 否 | 默认 10，范围 1–60 |
| `enabled` | 全部 | 否 | 默认 true |

### 1.5 事件与通知规则

**事件类型**

| 事件 | 触发时机 | 默认是否通知 |
|---|---|---|
| `run.finished`（`kind=deploy`） | 部署流水线结束（成功/失败/取消） | ✅ 失败必发；成功按规则 |
| `run.finished`（`kind=build`） | 仅构建结束 | 仅失败默认发 |
| `run.finished`（`kind=restart` / `upload`） | 重启/仅上传结束 | 否（可订阅） |
| `schedule.failed` | 定时任务触发但启动失败（如配置被删/主机全不可用） | ✅ |
| `approval.pending` | 流水线等待人工审批（P1） | ✅ |
| `test.message` | 用户在渠道/规则上点「发送测试」或 `dtk notify test` | — |
| `inbound.message` | 外部系统经通用入站回调推送（P2） | 按入站规则 |

**规则（notify_rules）字段**

| 字段 | 说明 |
|---|---|
| `name` | 规则名（如「运维群-全部部署」「失败@所有人」） |
| `enabled` | 开关 |
| `scope` | `all`（所有配置）或 `configs` + `config_ids[]` |
| `events` | 订阅事件集合（见上表） |
| `results` | 触发的结果子集：`success` / `failed` / `cancelled`；默认 `["failed"]`（新建规则时） |
| `channel_ids` | 目标渠道列表（可多个、可含 `system`） |
| `template_id` | 使用的模板（成功/失败各可指定，或跟随事件默认模板） |
| `at_all_on_failure` | 失败时是否 @所有人（钉钉/企微） |
| `quiet_hours` | 可选 `"23:00-07:00"`，静默期间仅 `failed` 实时发送，其余延后到窗口结束合并发送 |
| `sort` | 规则顺序（不冲突，可多条规则同时命中，同一渠道同一 run 只发一条，取合并后内容） |

**内置模板变量**

`{{ .ConfigName }} {{ .RunID }} {{ .Kind }} {{ .Result }}（成功/失败/已取消）{{ .Trigger }}（手动/定时/Webhook/API）{{ .StartedAt }} {{ .Duration }} {{ .ArtifactCount }} {{ .SuccessHosts }}/{{ .TotalHosts }} {{ .FailStage }} {{ .FailHost }} {{ .Error }} {{ .TailLog }} {{ .LogURL }} {{ .Operator }}`。

- 默认**成功模板**（Markdown）：
  `### ✅ 部署成功 · {{ .ConfigName }}` + `运行：{{ .RunID }}｜触发：{{ .Trigger }}｜耗时：{{ .Duration }}` + `主机：{{ .SuccessHosts }}/{{ .TotalHosts }} 成功｜产物：{{ .ArtifactCount }} 个`
- 默认**失败模板**：`### ❌ 部署失败 · {{ .ConfigName }}` + `阶段：{{ .FailStage }}｜主机：{{ .FailHost }}` + `错误：{{ .Error }}` + 代码块 `{{ .TailLog }}`。
- 模板校验：未知变量编译期报错；渲染后单条消息超过渠道上限（见 1.4）时从尾部截断并附「…（已截断）」；`TailLog` 最多取最后 10 行（每条 ≤200 字符）。
- 自定义模板仅 P1 开放编辑，P0 用内置 + 可选「附加说明」文本框。

### 1.6 发送流程

```
Run 结束（pipeline.finalizeRun）
  ├─1 生成事件对象（含 failStage/failHost/error/末 N 行日志）
  ├─2 匹配规则：scope → events → results → quiet_hours 判定
  ├─3 对每个目标渠道：同 run 去重（已有 sent 记录则跳过）
  ├─4 渲染模板 → 渠道适配（签名/token/长度截断/@）
  ├─5 写 notify_logs(status=pending) 入持久化队列 → 立即返回（不阻塞收尾）
  └─6 通知 worker（独立 goroutine）：
        取 pending → 发送（timeout）→ 解析平台业务码
        成功 → status=sent，存 http_status + 响应摘要（脱敏、≤512B）
        失败且可重试（网络/超时/5xx/429）→ attempts+1，退避 1s/3s/10s 后重发
        失败不可重试（4xx、平台业务码非 0，如 310000）→ status=failed，保存 errmsg
        结果写回 run 日志（WARN，不影响 run 成功/失败判定）与通知中心
```

**规则细则**

1. **不阻塞**：通知发送完全异步；`pipeline` 结束不等待通知结果（退出程序前最多等 3 秒冲刷队列，未发完的保留 `pending` 下次启动续发）。
2. **重试**：最多 3 次（总计 4 次尝试）；`Retry-After` 头优先；同一渠道 20 条/分钟限流窗口用令牌桶，超出排队。
3. **幂等**：`notify_logs` 唯一键 `(run_id, channel_id, event)`，重启后续发不重复。
4. **脱敏**：日志与响应摘要中把 URL 的 `access_token`/`key`/`token` 参数与 secret 值替换为 `****`；响应体截断 512 字节。
5. **测试消息**：绕过规则直接入队，标记 `run_id=""`、`event=test.message`，消息内容 `【测试】Deploy Toolkit 通知渠道连通性正常 <时间>`。
6. **@ 人**：失败 + `at_all_on_failure` 时钉钉/企微 `isAtAll=true` / `mentioned_mobile_list=["@all"]`。
7. **服务模式**：检测运行在 Windows 服务（Session 0）→ 跳过 `system` 渠道并写一条 INFO；规则里只配了 system 时提示用户"服务模式下系统通知不可用，请添加 IM/Webhook 渠道"。

### 1.7 "接收"能力规格

| 能力 | 优先级 | 设计 |
|---|---|---|
| 发送回执 | P0 | 见 1.3 F-N13：每条发送记录保存 `http_status`、平台 `code/errcode`、`errmsg`（截断）、耗时、重试次数；GUI 通知中心逐条展示，失败原因直白（如「钉钉返回 310000：keywords not in content」） |
| IM 交互回调 | P2 | 卡片按钮（飞书 interactive card 的 `action` / 钉钉 ActionCard 单按钮）携带 `action_token`（HMAC(回调密钥, run_id+action+过期时间)）；本机/服务 HTTP 端点 `POST /callbacks/im/{channel_id}` 校验后分派白名单动作：`cancel_run`（取消该次运行）、`redeploy`（以相同配置重新触发）、`view_log`（GUI 前台运行时打开对应日志页；服务模式返回日志路径提示）；未知/过期 token 拒绝；写审计 |
| 通用入站通知 | P2 | `POST /callbacks/notify/{rule_id}`，签名算法同通用 Webhook（`X-DTK-Timestamp` + `X-DTK-Signature`）；body：`{"title":"磁盘告警","text":"…","level":"warn"}`；落地：写通知中心（`inbound.message`）+ 桌面 GUI 运行时弹系统通知，不触发部署 |

> 回调监听复用通知/服务模块的本地 HTTP 监听（默认 `127.0.0.1:8787`，仅服务模式或 GUI 开启时监听），默认关闭；签名密钥按渠道/规则独立生成，只显示一次。

### 1.8 系统通知（Windows）实现规格

| 模式 | 实现 | 适用 |
|---|---|---|
| `app`（应用内） | 结果弹窗 + 顶部提示条（现状 `result_modal`） | 桌面 |
| `popup` | `MessageBoxW` 置顶（现状，独立线程避免阻塞 UI） | 桌面 |
| `toast` | 首次使用注册 AppUserModelID（如 `com.deploytoolkit.app`）并确保开始菜单有快捷方式 AUMID；调用 WinRT `Windows.UI.Notifications.ToastNotificationManager`（纯 Go 通过 syscall/COM 或回退调用 `powershell -NoProfile` 脚本发送）；失败静默回退 `popup` 并记 WARN | 桌面 |
| `off` | 不发系统通知，仅应用内提示/无 | 桌面/服务 |

- 设置项 `notify_mode` 取值统一为 `app / popup / toast / off`（兼容旧值）。
- 点击 Toast 通知：激活已运行的主窗口并进入对应配置详情（AppID 关联；未运行则启动本程序）。
- 测试入口：设置页「发送测试通知」分别验证 `popup` 与 `toast`。
- 服务模式或非 Windows 平台：`toast/popup` 不可用，自动降级为 `off`。

### 1.9 入口与交互

**GUI**

1. **设置页新增「通知」分组**（放在「基础设置」之后）：
   - 系统通知模式下拉：`应用内弹窗 / Windows 弹窗 / 系统 Toast / 关闭` + 「测试系统通知」按钮。
   - 通知渠道卡片列表：每项显示名称、类型徽章、地址掩码、状态（启用/停用）、最近发送结果（成功 10:22 / 失败原因）、操作 `测试` `编辑` `删除`；右上 `+ 新增渠道`。
   - 新增/编辑渠道弹窗：选择类型（4 种卡片单选）→ 填名称/地址（placeholder 给示例 URL）/密钥/格式/@ 等 → 「发送测试」→ 显示平台返回 →「保存」。
   - 「通知中心」入口（列表或独立页签）：按状态/渠道/配置筛选，显示时间、事件、结果、渠道、重试次数；失败项可点开看详情与「重发」。
2. **配置详情页新增「通知」子页签**：
   - 显示当前适用的规则列表（全局规则 + 本配置规则），可新增本配置专属规则：勾选事件、结果、渠道、失败时 @所有人、静默时段、附加说明。
   - 「保存并发送测试」。
3. **运行结束**：结果弹窗/应用内提示条照旧；Toast 按设置弹出；提示文案带「已通知 2 个渠道（1 成功 / 1 失败）」并可点进通知中心。
4. **服务模式**：设置页显示「当前由 Windows 服务运行，系统通知不可用」只读提示；通知页仍可管理渠道/规则（GUI 作为客户端连接服务，或在服务停止时编辑）。

**CLI（P1）**

```bash
dtk notify channels list
dtk notify channels add dingtalk --name ops --url "https://oapi.dingtalk.com/robot/send?access_token=..." --secret "SEC..."
dtk notify channels test ops                      # 打印 HTTP 状态 + errcode/errmsg
dtk notify rules list --config order-service
dtk notify rules add --name fail-all --events run.finished --results failed --channels ops,system --at-all
dtk notify logs --limit 20 --status failed
dtk notify test --text "hello"                     # 发给默认规则命中的渠道
```

### 1.10 数据模型（新增表）

```sql
CREATE TABLE IF NOT EXISTS notify_channels (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL,                    -- dingtalk | wecom | feishu | webhook | system
    url_enc BLOB,                          -- AES-GCM 加密（含 token）
    url_mask TEXT NOT NULL DEFAULT '',     -- 展示用掩码
    secret_enc BLOB,
    config_json TEXT NOT NULL DEFAULT '{}',-- 格式/@/headers/proxy/timeout 等
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS notify_templates (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    event TEXT NOT NULL DEFAULT '',        -- 空=通用；run.finished 等
    result TEXT NOT NULL DEFAULT '',       -- success | failed | cancelled | ''
    body TEXT NOT NULL,
    builtin INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS notify_rules (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    scope TEXT NOT NULL DEFAULT 'all',     -- all | configs
    config_ids TEXT NOT NULL DEFAULT '[]',
    events TEXT NOT NULL DEFAULT '[]',
    results TEXT NOT NULL DEFAULT '["failed"]',
    channel_ids TEXT NOT NULL DEFAULT '[]',
    template_id TEXT NOT NULL DEFAULT '',
    at_all_on_failure INTEGER NOT NULL DEFAULT 0,
    quiet_hours TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',         -- 附加说明（拼在消息尾部）
    sort INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS notify_logs (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL DEFAULT '',
    config_id TEXT NOT NULL DEFAULT '',
    event TEXT NOT NULL DEFAULT '',
    result TEXT NOT NULL DEFAULT '',       -- run 结果
    channel_id TEXT NOT NULL,
    channel_kind TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',-- pending | sending | sent | retrying | failed | skipped
    attempts INTEGER NOT NULL DEFAULT 0,
    http_status INTEGER NOT NULL DEFAULT 0,
    biz_code TEXT NOT NULL DEFAULT '',     -- 平台业务码 errcode/code
    error TEXT NOT NULL DEFAULT '',
    response_excerpt TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    payload_excerpt TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    sent_at TEXT NOT NULL DEFAULT '',
    UNIQUE (run_id, channel_id, event)
);
CREATE INDEX IF NOT EXISTS idx_notify_logs_created ON notify_logs(created_at);
```

旧字段兼容：`deploy_configs.hook_url` / `deploy_configs.hook_url` 在首次启动迁移时生成一个 `kind=webhook` 渠道 + 一条 `scope=configs` 的规则，并保留旧字段只读展示（或清空并提示"已迁移到通知规则"）；旧 `.deploy.yml` 的 `hook:` 仍可导入。

### 1.11 异常与边界场景

| 场景 | 行为 |
|---|---|
| URL 错/404/超时 | 记录失败（含原因），按规则重试；UI 显示「连接超时」「HTTP 404」等 |
| 钉钉关键词不匹配（errcode 310000） | 不重试（业务错误）；提示「请检查机器人安全设置：关键词/加签/IP 白名单」 |
| 钉钉加签错误 | 同上，提示校准本机时间（timestamp 与服务器差 >1h 会失败） |
| 被平台限流（钉钉 20 条/分钟） | 本地令牌桶排队；平台返回 429/限流码时退避重试 |
| 消息过长 | 按渠道字节/字符上限截断尾部并附 `…（已截断，查看完整日志：<LogURL>）` |
| 同一 run 同一渠道重复触发事件 | 触发唯一键，第二次 `skipped` |
| 敏感信息 | URL token/secret 永不进日志与通知记录；`payload_excerpt` 存前先脱敏 |
| 关闭系统通知但规则仍含 system | 规则保存时提示；运行时 `skipped(reason=system_off)` |
| 服务模式 / 无桌面会话 | system 渠道自动 `skipped`；不报错刷屏 |
| 绿色版 Windows Toast 不显示 | 注册 AUMID 失败时回退 `popup` 并 WARN：「系统 Toast 不可用，已回退弹窗」 |
| 通知配置错误影响部署？ | 不影响：通知永远异步，任何失败只记 WARN，不改变 run 结果 |
| 应用退出时有 pending | 等待最多 3s 冲刷；剩余保留 pending，下次启动续发（超过 24h 的标记 failed） |

### 1.12 验收标准

- [ ] 四种出站渠道分别配置后点「测试」，钉钉/企微/飞书群收到消息；伪造错误 URL 时显示可读失败原因。
- [ ] 部署成功/失败/取消三种结果按规则只发到匹配渠道；失败消息包含失败阶段、主机、错误与最后 10 行日志。
- [ ] 断网时通知进入重试（1s/3s/10s），恢复后送达；4xx 与业务错误不重试；主流程耗时不受影响。
- [ ] 通知中心能查到每条记录的状态、HTTP 码、业务码、重试次数；失败可「重发」。
- [ ] 同一 run 同渠道重复结束事件不重复发送。
- [ ] 设置页四种系统通知模式生效；`toast` 在 Windows 10/11 桌面真实弹出，不可用时回退弹窗并提示。
- [ ] 通知日志与响应中不出现 access_token/secret 明文。
- [ ] 旧配置 `hook_url` 升级后自动迁移为渠道 + 规则，部署后仍能收到通知。
- [ ] 服务模式下 system 渠道被跳过且不报错；仅配 system 渠道时有提示文案。
- [ ] （P2）卡片回调按钮可取消运行/重新部署；过期或伪造 token 被拒绝并记审计。

---

## 二、多技术栈构建（Gradle / NPM / Go / Python）

> Maven 为已实现插件，本文不重复；下面四个为新增插件，并给出统一的构建功能规格（识别、工具链、取消、日志、缓存、异常）。

### 2.1 目标与用户故事

| 编号 | 用户故事 |
|---|---|
| US-B1 | 选好项目目录后自动识别是 Gradle / NPM / Go / Python 项目并填入可用默认值，不需要手写命令 |
| US-B2 | 每个技术栈有自己语义清楚的选项（如 Gradle 的 `--offline`、Go 的 `GOOS/GOARCH`、NPM 的包管理器与 registry），GUI 按所选类型动态显示 |
| US-B3 | 构建时实时看到过程日志；失败能看到最后的错误与可操作的修复提示（工具没装/版本低/无权限） |
| US-B4 | 点「停止」能立即终止构建及其子进程，不留僵尸进程；超时自动终止 |
| US-B5 | 构建产物按各栈默认 glob 自动预填，部署可直接用 |
| US-B6 | monorepo 里能指定子目录/子包构建 |

### 2.2 功能清单

| 编号 | 功能 | 优先级 |
|---|---|---|
| F-B1 | 技术栈识别（特征文件 + 多候选 + 默认值） | P0 |
| F-B2 | Gradle 构建插件（wrapper/系统 gradle、任务、跳过测试、并行、离线、配置缓存、无守护进程、堆、子项目） | P0 |
| F-B3 | NPM 构建插件（npm/pnpm/yarn 自动或手动、依赖安装、脚本执行、测试脚本、workspace、registry、缓存） | P0 |
| F-B4 | Go 构建插件（包、输出、ldflags、flags、env/交叉编译、测试、vendor/mod、GOPROXY、toolchain） | P0 |
| F-B5 | Python 构建插件（解释器解析、自动 venv、pip/uv/poetry、依赖安装、构建命令、测试命令、缓存） | P0 |
| F-B6 | 工具链路径配置与探测（每工具路径 + 「检测」显示版本） | P0 |
| F-B7 | 工具链预检与最小版本校验（错误可操作） | P0 |
| F-B8 | 统一取消/超时（进程树强杀） | P0 |
| F-B9 | 流式日志 + 构建失败摘要（退出码、耗时、最后 50 行） | P0 |
| F-B10 | 产物 glob 建议与预填 | P0 |
| F-B11 | 公共环境注入（CI=true、DTK_* 变量、自定义 env） | P0 |
| F-B12 | 构建后停守护进程（Gradle `--no-daemon` 默认开；可选停止残留 daemon） | P1 |
| F-B13 | 缓存目录声明与日志提示（本地复用工具默认缓存） | P1 |
| F-B14 | 新建配置/流水线向导（识别→参数→产物→目标） | P1 |
| F-B15 | `dtk build detect` / `dtk pipeline init`（CLI 等价，JSON 输出） | P1 |
| F-B16 | monorepo 子目录/子包构建 | P1 |
| F-B17 | 测试结果摘要（JUnit XML 解析，展示通过/失败数） | P2 |

### 2.3 识别规则

按特征文件识别，命中多个全部返回（最多扫描 3 层子目录）：

| 特征文件 | 类型 | 附加判断 | 默认命令 | 默认产物 glob |
|---|---|---|---|---|
| `build.gradle` / `build.gradle.kts` | `gradle` | `settings.gradle(.kts)` 存在为多模块 | `gradlew build`（优先 wrapper） | `build/libs/*.jar` |
| `package.json` | `npm` | 有 `pnpm-lock.yaml`→pnpm；`yarn.lock`→yarn；`package-lock.json`→npm；都没有→npm（warn） | 装依赖 + `run build` | `dist/**`（无 `dist` 时 hint 显示"按项目实际修改"） |
| `go.mod` | `go` | 读 `module` 名作为默认输出名 | `go build ./...`（未填 output 时仅编译校验） | 由 `output` 决定；不填则不产出 |
| `pyproject.toml` / `requirements.txt` / `setup.py` | `python` | `pyproject.toml` 优先 | 装依赖 + `python -m build` | `dist/*` |

- 识别结果结构：`{type, marker, dir, suggestions:{...}}`；GUI 选择项目目录后自动触发；CLI `dtk build detect --dir X` 输出 JSON。
- 同时命中（如 `pom.xml` + `package.json`）：列出候选让用户选择；不自动合并。

### 2.4 各插件参数规格

通用 `with` 字段（四插件共享）：`working-directory`（子目录，默认工作区根）、`timeout`（默认 30m）、`env`（附加环境变量 map）、`extra-args`（追加到主命令尾部的原始参数数组）。

#### Gradle（`build.gradle` / `build.gradle.kts`）

| 字段 | 类型 | 默认 | 说明 / 校验 |
|---|---|---|---|
| `tasks` | string[] | `[build]` | 任务列表；支持 `clean`、`:sub:build` |
| `skip-tests` | bool | `false` | `true` → 追加 `-x test -x check`？只追加 `-x test`（保持最小惊讶） |
| `parallel` | bool | `false` | `--parallel` |
| `max-workers` | int | 空 | `--max-workers=N`（1–64） |
| `offline` | bool | `false` | `--offline` |
| `no-daemon` | bool | `true` | `--no-daemon` |
| `configuration-cache` | bool | `false` | `--configuration-cache` |
| `heap` | string | 空 | 设 `GRADLE_OPTS="-Xmx<heap>"`；格式校验 `^\d+[kKmMgG]$` |
| `project-dir` | string | 空 | `-p <dir>`（build 文件不在项目根时） |
| `args` | string[] | `[]` | 追加到任务后的参数（如 `--stacktrace`） |

**命令解析**：设置页 `gradle_path` → `<工作目录>/gradlew`（Windows `gradlew.bat`）→ `PATH` 的 `gradle`；wrapper 存在但无执行权限（Linux/macOS）→ 明确报错并提示 `chmod +x gradlew`。日志首行打印 `Gradle 版本`（预检 `--version`）。

#### NPM（npm / pnpm / yarn）

| 字段 | 类型 | 默认 | 说明 / 校验 |
|---|---|---|---|
| `pm` | enum | `auto` | `auto`（按锁文件） / `npm` / `pnpm` / `yarn` |
| `install-cmd` | string | 按 pm：npm→`ci`，pnpm→`install --frozen-lockfile`，yarn→`install --frozen-lockfile` | 可改；无锁文件时自动回退 `install` 并 WARN |
| `run` | string | `build` | `run <script>`；留空跳过脚本 |
| `test-script` | string | 空 | 非空则先执行 `run <test-script>` |
| `workspace` | string | 空 | pnpm `--filter <name>`；npm `--workspace <name>`；yarn 映射 `workspace <name>` |
| `registry` | string | 空 | 通过参数/临时 `.npmrc` 传入（`--registry` 或 `npm_config_registry`），不污染用户全局配置 |
| `args` | string[] | `[]` | 追加到 `run <script>` 之后（如 `-- --mode production`） |
| `cache` | bool | `true` | 声明缓存目录（`~/.npm`、`~/.pnpm-store`、yarn cache） |
| `node-version-min` | string | 空 | 预检 `node -v` 不满足则失败 |

**命令解析**：`node_path` 设置（指向 node 可执行文件或其 bin 目录）→ `PATH`；Windows 下 `npm/pnpm/yarn` 为 `.cmd`，统一经 `cmd.exe /d /s /c "<cmd> <args>"` 执行并正确引用含空格路径；Linux/macOS 直接执行。日志打印 `node -v` 与包管理器版本（预检）。

#### Go

| 字段 | 类型 | 默认 | 说明 / 校验 |
|---|---|---|---|
| `packages` | string[] | `[./...]` | 传给 `go build` 的包模式 |
| `output` | string | 空 | `-o <path>`；空时只执行编译校验（`go build ./...`）；多包时须为目录 |
| `ldflags` | string | 空 | `-ldflags "<ldflags>"` |
| `flags` | string[] | `[]` | 追加编译参数（`-trimpath`、`-tags=...`、`-race`） |
| `env` | map | `{}` | 传给 go 命令的环境变量：`GOOS`、`GOARCH`、`CGO_ENABLED`、`GOPROXY`、`GOFLAGS` 等 |
| `run-tests` | bool | `false` | `true` → 先 `go test ./...` |
| `test-args` | string[] | `[]` | 追加到 `go test`（如 `-race`、`-cover`、`-timeout 5m`） |
| `mod-mode` | enum | 空 | `vendor`→`-mod=vendor`；`readonly`→`-mod=readonly` |
| `auto-toolchain` | bool | `true` | `GOTOOLCHAIN=auto`（false 时 `local`） |

**命令解析**：设置 `go_path` → `PATH` 中 `go`；预检 `go version` 与 `go.mod` 中 `go` 指令比较（允许补丁号差异，主次版本不足则失败）。**规则**：`output` 为空不产生产物时，产物匹配阶段提示「Go 插件未配置 output，无产物可上传」；CGO 相关失败透传编译器错误并提示 `env.CGO_ENABLED=0`。

#### Python

| 字段 | 类型 | 默认 | 说明 / 校验 |
|---|---|---|---|
| `python` | string | 空 | 解释器路径；空时解析顺序：设置 `python_path` → 工作区 `.dtk-venv` → 工作区 `.venv` → `python3` → `python` |
| `auto-venv` | bool | `true` | 无可用虚拟环境时在工作区创建 `.dtk-venv`（若 `venv` 模块可用），后续步骤与本次构建使用该环境 |
| `installer` | enum | `pip` | `pip`（`python -m pip`）/ `uv` / `poetry` |
| `requirements` | string | 自动 | 空则优先 `pyproject.toml`，否则 `requirements.txt`；也可显式路径 |
| `install-args` | string[] | `[]` | 追加安装参数（如 `--index-url`、`-c constraints.txt`） |
| `build-cmd` | string | 空 | 默认逻辑：有 `[build-system]` 用 `python -m build`，否则提示"未配置 build-cmd"并跳过构建（不算失败） |
| `test-cmd` | string | 空 | 非空先执行（如 `pytest -q`） |
| `cache` | bool | `true` | 声明 `~/.cache/pip`、`~/.cache/uv` |
| `env` | map | `{}` | 如 `PIP_INDEX_URL`、`PYTHONUTF8=1` |

**命令解析**：venv 内解释器优先（`<venv>/Scripts/python.exe` 或 `<venv>/bin/python`）；预检 `python --version` ≥ 3.8。**规则**：所有 pip 调用统一 `python -m pip` 避免 pip 不在 PATH；Windows 使用 `python.exe` 而非 `python` 别名（兼容禁用应用执行别名的情况）。

### 2.5 统一构建流程与规则

```
build@1 步骤执行
  ├─1 参数校验（类型、枚举、必填、数值范围；未知字段给出最相近字段建议）
  ├─2 解析可执行文件（按各插件优先级）→ 不存在：立即失败 + 安装/配置指引
  ├─3 预检版本（--version）→ 不满足 MinVersion：失败并显示当前/要求版本
  ├─4 组装环境：全局设置 env（JAVA_HOME 等）→ 流水线 env → 步骤 env → 插件 env；再注入
  │      CI=true、DTK_RUN_ID、DTK_CONFIG_NAME、DTK_STAGE、DTK_COMMIT、DTK_BUILD_TYPE
  ├─5 日志打印最终命令（system 行，敏感参数脱敏）
  ├─6 执行：stdout/stderr 按行流式输出；监听取消/超时 → 强杀整个进程树
  ├─7 收尾：退出码 0 → 成功；非 0 → 失败并输出「失败摘要」（退出码 + 最后 50 行）
  └─8 outputs：{ "exit_code": "0", "command": "...", "working_dir": "..." }
```

**通用规则**

1. **取消强杀**：Unix `Setpgid` + `kill(-pid)`；Windows Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）确保 `gradlew.bat`/`cmd.exe` 的子进程（java/node）一并结束；强杀后等待 2s 回收，日志 `[BUILD] 已终止（用户取消）`。
2. **超时**：默认 30 分钟（设置项 `build_timeout_mins`），超时按取消处理，状态失败并注明超时。
3. **日志**：单行 > 64KB 截断；保留已有 `OnLine` 流式回调与 `events.FromLine` 着色；结束时输出 `构建耗时 1m23s`。
4. **环境隔离**：不修改用户全局配置（registry、npmrc、pip.conf）；需要时用环境变量或临时文件传入并在结束时清理。
5. **工作区**：`working-directory` 相对项目/工作区根；不存在时步骤开始前报错 `工作目录不存在：./web`。
6. **缓存**：本地/单机模式直接复用工具默认缓存；构建日志在能取得时输出版本/缓存提示；不引入远端缓存。
7. **产物 glob 提示**：每种类型 `ArtifactHint()` 返回默认值；GUI 输入框 placeholder 与「填入默认」按钮；不填则部署阶段报「产物 #n 未配置匹配规则」。
8. **兼容**：现有 Maven 配置与 `build_type=maven` 行为不变；新类型共用 `build.Plugin` 接口与 `build/exec.go` 公共执行层。

### 2.6 工具链设置与探测

- 设置页新增「工具链」分组，每项：`Gradle 路径`（`gradle_path`）、`Go 路径`（`go_path`）、`Node 路径`（`node_path`）、`Python 路径`（`python_path`）、（已有 `Maven 路径`、`JAVA_HOME`）。placeholder「留空自动探测（wrapper / PATH）」。
- 每项右侧「检测」按钮：执行 `--version` 输出首行并显示 ✓ 或错误；检测结果不持久化，仅即时展示。
- 构建预检失败时的提示必须包含：工具名、查找过的位置、最低版本、设置项名称（如 `设置 → 工具链 → Go 路径`）。

### 2.7 入口与交互

**GUI**

- 配置详情 →「配置详情」子页签的构建区域：
  - 项目目录 + 「重新识别」；识别结果显示 `识别到：Gradle（build.gradle.kts）`，多候选时下拉选择。
  - 「构建类型」下拉：Maven / Gradle / Go / NPM / Python。
  - 表单按类型动态渲染（2.4 字段）；布尔用开关、枚举用下拉、数组用逗号/换行输入或 chips、`env` 用键值对表格。
  - 底部显示「产物 glob」输入框（带 hint 与「用默认值」）。
- 「立即构建」：只构建；日志页签实时滚动；结束后弹结果与摘要；失败时摘要置顶。
- 新建配置/流水线向导：选目录 → 识别 → 表单 → 产物 → 目标主机 → 保存（P1）。

**YAML 示例**

```yaml
- name: build-web
  steps:
    - uses: build@1
      with:
        type: npm
        pm: pnpm
        run: build
        test-script: test
        workspace: web
        registry: "https://registry.npmmirror.com"
        cache: true

- name: build-api
  steps:
    - uses: build@1
      with:
        type: go
        packages: ["./cmd/server"]
        output: "dist/server-linux-amd64"
        flags: ["-trimpath"]
        env: { GOOS: linux, GOARCH: amd64, CGO_ENABLED: "0" }
        run-tests: true
        test-args: ["-race"]
```

**CLI（P1）**

```bash
dtk build detect --dir ./web                 # JSON: {"candidates":[{"type":"npm","pm":"pnpm","marker":"package.json",...}]}
dtk build toolchains                         # 列表：go 1.27.3 ✓ / node 未找到 ⚠ / gradle 8.7 ✓ ...
dtk build -c order-service --watch           # 仅构建（复用配置）
dtk pipeline init --dir ./web --name web -o .deploy.yml
```

### 2.8 异常与提示文案

| 场景 | 期望输出 |
|---|---|
| 工具不存在 | `[BUILD] 未找到 go：未配置“Go 路径”且 PATH 中不存在。请安装 Go 或到 设置 → 工具链 指定路径` |
| 版本过低 | `[BUILD] Gradle 版本过低：需要 ≥ 7.0，当前 6.9.4（/usr/bin/gradle）` |
| wrapper 无执行权限 | `[BUILD] ./gradlew 无执行权限：请在项目目录执行 chmod +x gradlew（或改用系统 gradle）` |
| NPM 无锁文件 | `[BUILD] [WARN] 未发现锁文件，install-cmd 已回退为 `install`（非冻结）` |
| workspace 脚本不存在 | `[BUILD] package.json 中不存在脚本 "build"`（预检即可读 package.json 校验脚本名） |
| Python 无 venv 模块 | `[BUILD] 创建虚拟环境失败：当前 Python 缺少 venv 模块（请安装 python3-venv）` |
| Go 未配 output | 构建成功但日志 WARN：`未配置 output，本次未产生可部署产物`；部署阶段若引用产物则报错 |
| 工作目录不存在 | `[BUILD] working-directory 不存在：./web` |
| 未知参数 | 校验失败：`build.type=npm 不支持字段 "goals"，是否想写 "run"？` |
| 构建失败 | 失败摘要：`退出码 1｜耗时 2m10s｜命令：pnpm run build` + 最后 50 行日志 |
| 取消/超时 | `[BUILD] 已取消（用户停止）` / `[BUILD] 构建超时（30m），已终止进程树` |

### 2.9 验收标准

- [ ] 四个示例项目均可被识别并生成默认配置，构建成功且产物 glob 能定位到文件。
- [ ] 每个插件验证：跳过/不跳过测试、离线、缓存开关、子目录/子包、取消强杀（用假死脚本）、超时终止；Windows 与 Linux 至少各跑一遍。
- [ ] Windows 下 `gradlew.bat`、`npm/pnpm/yarn.cmd`、`python.exe` 均能正确执行，带空格路径正常工作；取消后任务管理器无残留 java/node 进程。
- [ ] 工具缺失/版本不足/无权限/无锁文件/未知字段 六类异常均给出 2.8 中的可操作文案。
- [ ] 设置页五个工具路径字段可保存生效，「检测」显示版本；空值走自动探测（wrapper 优先于系统工具）。
- [ ] 现有 Maven 配置回归：升级后构建与部署行为不变。
- [ ] `dtk build detect` 输出与 GUI 识别一致；`build@1` 未知 `with` 字段校验报错。
- [ ] 构建日志实时流式，结束输出耗时与摘要；`env` 中 `GOPROXY`、`registry` 等不会污染用户全局配置。

---

## 三、Windows 服务模式

### 3.1 目标与用户故事

| 编号 | 用户故事 |
|---|---|
| US-S1 | 作为用户，我希望能把软件安装成 Windows 服务：开机自动启动、不登录桌面也在跑，关掉窗口后定时任务和部署照常执行 |
| US-S2 | 作为用户，我能在设置页看到服务状态，一键安装/启动/停止/卸载，不需要记 `sc` 命令 |
| US-S3 | 作为运维，我需要服务崩溃后自动重启、日志可查（文件日志 + 事件日志）、升级安装包能安全替换正在运行的程序 |
| US-S4 | 作为个人用户，我不想用系统服务时，可以把窗口最小化到系统托盘继续后台运行 |
| US-S5 | 作为用户，安装服务时我的原有配置、主机、密钥、主机指纹、运行日志能平滑沿用，不丢数据 |

### 3.2 两种后台模式定位

| 维度 | 托盘模式（P1） | Windows 服务模式（P0） |
|---|---|---|
| 形态 | 现有 GUI 进程，关窗时隐藏到托盘 | 独立后台服务进程，无窗口 |
| 运行前提 | 用户已登录 | 无需登录，开机即运行 |
| 桌面通知（Toast/弹窗） | ✅ 可用 | ❌ Session 0 不可用，自动跳过 |
| 配置/操作入口 | GUI（点到托盘再打开） | GUI 设置页（经服务控制）+ CLI + 服务管理器 |
| 适合 | 个人电脑、希望看到弹窗 | 7×24 无人值守、团队共享机器 |

> 两种模式互斥：同时只能有一个进程使用同一数据目录（文件锁检测，见 3.6）。

### 3.3 功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-S1 | 服务安装 / 卸载 | P0 | CLI `dtk service install|uninstall`；GUI 设置页同样入口（UAC 提权） |
| F-S2 | 启动 / 停止 / 重启 / 状态 | P0 | CLI + GUI；状态含未安装/已停止/运行中/启动中/停止中 |
| F-S3 | 开机自启与启动类型 | P0 | 默认 `Automatic (Delayed Start)`；可选 Automatic / Manual |
| F-S4 | 运行账户 | P0 | 默认 `LocalSystem`；可选 `LocalService` 或自定义账号（用户名+密码，授予服务登录权限） |
| F-S5 | 故障恢复策略 | P0 | 失败后 5s / 30s / 60s 重启，1 天重置计数 |
| F-S6 | 数据目录与平滑迁移 | P0 | 服务默认 `C:\ProgramData\DeployToolkit`；安装时 `--migrate` 从 `%USERPROFILE%\.deploy-toolkit-rs` 复制 db/keys/known_hosts/logs（不删除源） |
| F-S7 | 服务内核心能力 | P0 | 启动 SQLite、SSH 池、调度器、部署引擎、通知队列；GUI 不在时照常执行定时部署 |
| F-S8 | 日志与事件日志 | P0 | 数据目录 `logs/dtk.log`（沿用滚动/3天清理）+ crash.log；关键事件写 Windows Application 事件日志（source `DeployToolkit`：启动、停止、服务启动失败、崩溃） |
| F-S9 | 强制优雅停机 | P0 | 收到停止信号：拒绝新任务，运行中的部署/构建进入取消（等 ≤30s 优雅窗口，超时强杀子进程），状态落库，退出 |
| F-S10 | 单实例与数据目录锁 | P0 | 数据目录 `instance.lock`；GUI 启动发现服务占用时提示并进入只读/禁写状态 |
| F-S11 | GUI「后台服务」设置卡片 | P0 | 状态、安装/卸载/启停/重启按钮、开机自启开关、数据目录展示、迁移入口、打开日志 |
| F-S12 | CLI 管理命令 | P0 | `dtk service install|uninstall|start|stop|restart|status|logs` |
| F-S13 | 服务模式降级处理 | P0 | 系统通知自动跳过；桌面 Toast 相关按钮置灰并提示；依赖桌面会话的能力（打开资源管理器、弹窗）禁用 |
| F-S14 | 环境变量与工具链 | P0 | 服务进程不继承用户会话 PATH；配置文件显式指定各工具路径，未指定时使用系统级 PATH + 自动探测；配置页显示实际解析结果 |
| F-S15 | 升级替换 | P0 | 更新下载解压后：检测服务是否运行 → 停止 → 替换 exe → 启动（或写 `pending-update` 由服务下次启动前自替换）；失败回滚 `.old` |
| F-S16 | 托盘模式 | P1 | 设置页开关「关闭窗口时最小化到托盘」；托盘菜单：打开主界面 / 立即部署最近配置 / 退出；退出时提示仍在运行的任务 |
| F-S17 | 本地回调/Webhook 监听（预留） | P1 | 服务模式可选开启本机 HTTP 监听（用于通知回调/入站通知），默认关闭；安装时可选放行防火墙端口 |
| F-S18 | 健康自检 | P1 | 服务写 `ready` 文件（pid/version/started_at），GUI 读它确认状态；`dtk service status` 同时输出服务状态与 ready 信息 |

### 3.4 服务安装流程

```
dtk service install [--data-dir D:\data\dtk] [--account LocalSystem|LocalService|DOMAIN\user]
                    [--start auto|delayed|manual] [--migrate] [--no-start]
  ├─1 检查管理员权限（非管理员 → 退出码 5，提示“请以管理员身份运行”）
  ├─2 定位当前可执行文件 dtk.exe；检查同名服务是否存在 → 已存在则提示升级/先卸载（退出码 3）
  ├─3 解析数据目录：
  │      未指定 → 默认 C:\ProgramData\DeployToolkit
  │      --migrate 且默认目录为空且 %USERPROFILE%\.deploy-toolkit-rs 存在 → 复制 db/master.key/known_hosts/logs
  │      --migrate 时检测源目录是否被桌面版占用（instance.lock）
  ├─4 确保数据目录存在并设置 ACL：Administrators/SYSTEM 完全控制，普通用户只读（日志目录可读）
  ├─5 生成/校验 config.yaml（data_dir、工具路径、监听设置、日志级别）
  ├─6 OpenSCManager(CREATE_SERVICE) → CreateServiceW：
  │      服务名 DeployToolkit；显示名 "Deploy Toolkit Service"；描述
  │      启动类型：auto/delayed→SERVICE_AUTO_START + ChangeServiceConfig2(DELAYED_AUTO_START)；manual→DEMAND_START
  │      账户：LocalSystem → LocalSystem；LocalService → NT AUTHORITY\LocalService；自定义 → 用户名+密码
  ├─7 ChangeServiceConfig2 设置失败恢复动作：失败 5s/30s/60s，重置 86400s
  ├─8 注册事件日志源（HKLM\SYSTEM\CurrentControlSet\Services\EventLog\Application\DeployToolkit）
  ├─9 启动服务（--no-start 跳过）→ 轮询 Service Status 与 <data>/service.ready（≤30s）
  │      失败 → 读取 Application 事件日志与 logs/dtk.log 尾部，输出原因并提示排查项（端口占用/目录无权限/配置错误）
  └─10 输出摘要：服务名、状态、数据目录、日志路径、autostart 类型、运行账户
```

**卸载**：停止服务 → DeleteService → 删除事件源（可选）→ 默认保留数据目录并提示路径；`dtk service uninstall --purge` 才删除数据目录（需二次确认 `--yes`）。

### 3.5 服务运行生命周期

```
ServiceMain(argc, argv)
  ├─ RegisterServiceCtrlHandlerEx(STOP | SHUTDOWN | PRESHUTDOWN)
  ├─ 报告 SERVICE_START_PENDING → 初始化：
  │    读取 config.yaml → 定位数据目录 → 获取 instance.lock（被占用则服务启动失败并写事件日志）
  │    初始化日志（logs/dtk.log，事件日志 source）
  │    初始化 SQLite（迁移）→ 加载设置（insecure_hostkey 等）→ SSH 池
  │    os.Chdir 无意义（不依赖当前目录）；所有路径基于 data_dir
  │    启动 调度器（cron 任务按数据目录中的配置执行）
  │    启动 部署引擎/命令循环（不带 GUI 事件消费者，事件写 DB/日志）
  │    启动 通知 worker（续发 pending）
  │    可选：启动本机 HTTP 回调监听
  │    写 service.ready（pid、version、started_at、data_dir）
  ├─ 报告 SERVICE_RUNNING → 阻塞等待 stop 通道
  ├─ 收到 STOP：报告 SERVICE_STOP_PENDING
  │    停止调度器（不再触发新任务）→ 取消运行中的部署（等 ≤30s，超时强杀子进程树）
  │    冲刷通知队列（≤3s）→ 关闭 DB/日志 → 删 service.ready → 报告 SERVICE_STOPPED
  └─ 任何初始化失败：写事件日志 ERROR（含具体原因）→ 返回错误码，服务停止；
      启动类型失败恢复策略会按 5s/30s/60s 重试
```

**`config.yaml`（服务配置，位于数据目录，UTF-8）**

```yaml
data_dir: "C:\\ProgramData\\DeployToolkit"
log_level: info
tools:
  maven_path: ""
  java_home: ""
  gradle_path: ""
  go_path: ""
  node_path: ""
  python_path: ""
  git_path: ""
build_timeout_mins: 30
http:
  enabled: false          # 预留：通知回调/入站通知
  listen: "127.0.0.1:8787"
notify:
  system_notifications: false   # 服务模式恒为 false
```

### 3.6 与桌面 GUI 的关系

| 场景 | 行为 |
|---|---|
| 未安装服务 | GUI 正常桌面模式运行（现状），设置页「后台服务」卡片显示「未安装」+ 安装按钮 |
| 服务已安装未运行 | GUI 正常桌面模式运行；卡片显示「已停止」+ 启动/卸载按钮；提示"服务未运行，当前由桌面程序接管" |
| 服务运行中，用户打开 GUI | GUI 检测 `service.ready` + 锁文件 → 进入**管理前端模式**：可查看运行历史/日志/配置，可提交部署命令并查看结果；**写数据库的操作**（编辑配置、主机、设置）提示"请先停止服务"或经服务 IPC 转发（P1）；顶部横幅 `后台服务运行中（v0.x.x，已运行 3h）` |
| 服务运行中，用户又启动第二个 GUI | 同上；不创建第二个引擎/调度器 |
| 托盘模式启用 | 关窗 → 隐藏到托盘，引擎/调度器继续在 GUI 进程内运行；不安装服务 |
| 服务运行中安装/卸载 | 必须先停止服务；卸载服务后 GUI 可切回桌面模式 |

> P0 实现简化为「文件锁 + ready 文件 + 锁冲突提示」；GUI 作为完整远程前端走本地 HTTP/IPC 属于 P1。

### 3.7 CLI 规格

| 命令 | 说明 | 退出码 |
|---|---|---|
| `dtk service install [选项]` | 安装并（默认）启动 | 0 成功；3 已存在；5 非管理员；1 其他失败（输出原因） |
| `dtk service uninstall [--purge --yes]` | 停止并删除服务；默认保留数据 | 0 / 3 未安装 / 5 非管理员 |
| `dtk service start` / `stop` / `restart` | 控制服务；等待状态变更完成（超时 30s） | 0 / 3 未安装 / 1 失败 |
| `dtk service status [--json]` | 输出：服务状态、启动类型、账户、PID、ready 信息、版本、数据目录 | 0 |
| `dtk service logs [--tail 100] [--event]` | 末尾日志；`--event` 输出事件日志最近记录 | 0 |

示例输出（`status --json`）：
```json
{"service":"DeployToolkit","state":"running","start_type":"delayed_auto","account":"LocalSystem",
 "pid":4820,"version":"0.2.0","data_dir":"C:\\ProgramData\\DeployToolkit","ready":true,"started_at":"2026-12-20 08:00:03"}
```

### 3.8 GUI 交互（设置页「后台服务」卡片）

- 状态区：大状态徽章（`未安装 / 已停止 / 运行中 / 启动中 / 停止中 / 异常`）+ 辅助文字（版本、PID、已运行时长、数据目录路径 + 复制）。
- 按钮随状态变化：
  - 未安装：`安装为 Windows 服务`（弹出确认：数据目录、是否迁移现有数据、启动类型、运行账户 → 触发 UAC 提权执行）
  - 已停止：`启动服务`、`卸载服务`、`查看服务日志`
  - 运行中：`停止服务`、`重启服务`、`查看服务日志`、`打开数据目录`
- 开关：`开机自动启动（延迟启动）`（对应启动类型 auto/delayed 与 manual 切换）。
- 提示文案：
  - 服务运行时顶部横幅：`后台服务运行中 · 部署与定时任务由服务执行；桌面通知不可用`
  - 需要提权时：`此操作需要管理员权限，点击后请在系统弹窗中确认`
  - 迁移选项说明：`将复制现有数据（数据库、密钥、主机指纹、日志）到服务数据目录，不删除原数据`
- 卸载确认弹窗：`卸载服务不会删除数据目录 <path>；勾选“同时删除数据”才会清除`。
- 托盘模式（P1）：设置页 `关闭窗口时最小化到系统托盘` 开关；关闭主窗口时若开关开启则隐藏到托盘并提示一次；托盘图标右键菜单：`打开主界面 / 退出`；退出时若有运行中任务二次确认。

### 3.9 权限、安全与环境细节

1. **权限**：安装/卸载/启停服务需要管理员（服务控制管理器权限）；GUI 通过列出提权启动自身或调用 `dtk service` 子进程触发 UAC。
2. **账户**：
   - `LocalSystem`：可访问本机任意目录/私钥，最简单；但对网络共享使用机器账户凭据。
   - `LocalService`：权限较低，访问用户目录受限。
   - 自定义账号：用户输入域账号/本地账号+密码（仅用于 `CreateServiceW lpPassword`，不落盘）；安装后需确认该账号可读取 SSH 私钥、项目目录、Maven 本地仓库（`~/.m2`）。
3. **数据目录 ACL**：`C:\ProgramData\DeployToolkit` 默认仅 `Administrators` 与 `SYSTEM` 完全控制；master key、db、`config.yaml` 继承此权限；若用自定义低权账号需显式授予。
4. **环境变量**：服务不读取用户级环境变量；工具定位以 `config.yaml` 为准，空则系统级 PATH 探测；`JAVA_HOME` 未配置时用自动探测结果并写日志。
5. **网络**：服务模式默认不监听任何端口；开启预留 HTTP 时仅绑定 `127.0.0.1`，绑非回环地址需显式配置并在页面告警。
6. **升级**：`pending-update` 机制——服务停止时若检测到 `<data>/updates/pending`，先替换自身 exe（当前 exe 改名 `.old` 后由下次启动清理，沿用 `updater.CleanupStaleOldBinary` 思路）。

### 3.10 异常与边界场景

| 场景 | 处理 |
|---|---|
| 非管理员执行安装 | 退出码 5，文案「需要管理员权限，请右键以管理员身份运行」 |
| 同名服务已存在 | 退出码 3，提示「已安装 DeployToolkit 服务（状态：运行中）。如需重装请先卸载或使用重启/升级」 |
| 安装时 data-dir 指向不存在/无权限路径 | 预检并创建；失败输出具体路径与错误（拒绝访问/路径非法） |
| 服务启动失败（配置/DB/锁/权限/端口） | 事件日志 ERROR + `dtk.log` 记录原因；`service start` 等待 30s 超时后读取并输出最后 20 行日志与排查建议 |
| 数据目录被桌面版占用 | 服务启动失败并写「数据目录正被桌面程序使用（PID x），请先退出或迁移」 |
| 服务运行中用户点 GUI 安装 | 提示已在运行/已安装；不重复创建 |
| 停止服务时有任务在跑 | 进入取消流程，等 30s；任务标记 `cancelled`（原因 service_stopped），已完成的阶段保留记录 |
| 服务账户读不到 SSH 私钥/项目目录 | 部署日志明确报权限错误，设置页提示「服务以 LocalSystem 运行，请确认路径可访问，或改用自定义账户重新安装」 |
| 杀毒/组策略阻止注册服务或事件源 | 映射 Win32 错误码并给出文字（如 拒绝访问(5) / 服务已被禁用）；事件源注册失败不影响服务本体（仅降级为只写文件日志） |
| 升级时 exe 被服务占用 | 先 `stop` 服务→替换→`start`；替换失败保留 `.old` 并回滚；若无法停止则写入 `pending-update` 待下次停机替换 |
| Windows 版本差异 | 支持 Windows 10 1809+ / 11 / Server 2019+；Toast 能力按桌面模式检测回退 |
| 服务被杀（崩溃） | 失败恢复策略按 5s/30s/60s 重启；崩溃堆栈写 `crash.log`，下次启动转存 `dtk.log` 并记事件日志 |

### 3.11 验收标准

- [ ] 管理员执行 `dtk service install` 后服务为运行状态，`sc query DeployToolkit` 与 `dtk service status` 一致；重启机器无需登录服务自动启动（Delayed Automatic）。
- [ ] 服务运行时退出所有 GUI 进程，到达定时任务时间仍会执行部署并写入运行记录；日志写入服务数据目录。
- [ ] `--migrate` 后原桌面版的配置/主机/凭据可正常解密使用（master key 一并复制）；原目录数据未被修改。
- [ ] GUI 设置页在未安装/已停止/运行中三种状态显示正确按钮，并能完成安装（UAC 提权）、启动、停止、卸载全流程。
- [ ] 服务运行时打开 GUI 显示「后台服务运行中」并阻止写冲突，数据目录锁生效。
- [ ] 服务内运行任务时执行 `dtk service stop`：任务被取消、状态落库、进程 30s 内退出；再次启动无残留锁。
- [ ] 人为让服务初始化失败（如占用数据目录），5s 后自动重启重试，事件日志与 dtk.log 有可读原因。
- [ ] 服务模式系统通知自动跳过，设置页提示正确；故障恢复策略 `sc qfailure` 显示 5s/30s/60s。
- [ ] `dtk service uninstall` 默认保留数据目录；`--purge --yes` 删除数据目录。
- [ ] （P1）开启托盘模式后关窗隐藏托盘、引擎继续运行，托盘菜单可退出并取消运行中任务。

---

## 四、插件市场

### 4.1 目标与用户故事

| 编号 | 用户故事 |
|---|---|
| US-P1 | 作为用户，我能在「插件」页搜索并安装别人写好的步骤插件（如 `docker-build`），在部署配置/流水线里通过 `uses: docker-build@1.2.0` 直接使用 |
| US-P2 | 作为用户，安装前我能看清插件的用途、版本、需要的输入参数和会申请的权限（执行程序/联网/读写文件），不会稀里糊涂运行陌生程序 |
| US-P3 | 作为管理员，我能确保装到的插件没有被篡改（哈希+签名校验），能查看已装清单、升级、禁用或卸载，断网时还能本地包安装 |
| US-P4 | 作为插件作者，我只需实现一个简单的命令行协议，用 `dtk plugin init / dev / pack` 就能开发调试并打包，按模板向索引仓库提交发布 |
| US-P5 | 作为使用者，插件崩溃/超时/参数错误时我能在运行日志里看到明确错误，且不影响主程序稳定 |

### 4.2 插件类型与能力边界

| `kind` | 扩展点 | 流水线用法 | 示例 |
|---|---|---|---|
| `step` | 新步骤类型 | `- uses: docker-build@1.2.0` + `with:` | docker-build、k8s-apply、oss-upload |
| `builder` | `build@1` 的 `with.type` 新后端 | `- uses: build@1` + `with: {type: bazel, ...}` | bazel、dotnet、cargo |
| `notifier` | 通知渠道类型 | 通知渠道新增类型 `plugin:<name>`（P2） | slack、telegram |

不扩展：GUI 组件、数据库表结构、引擎核心行为。插件只能通过上述三种方式参与。

### 4.3 功能清单

| 编号 | 功能 | 优先级 |
|---|---|---|
| F-P1 | 插件页（GUI）：搜索、列表、详情 | P0 |
| F-P2 | 索引拉取与本地缓存（24h，手动刷新） | P0 |
| F-P3 | 安装（指定版本/最新兼容版本）、升级、卸载、启用/禁用 | P0 |
| F-P4 | 本地包安装（tar.gz） | P0 |
| F-P5 | 完整性校验：sha256 必校验；签名可选校验 | P0 |
| F-P6 | 兼容性检查：`minToolkitVersion`、`protocolVersion`、os/arch、entrypoint 存在 | P0 |
| F-P7 | 权限声明展示与确认 | P0 |
| F-P8 | 运行时协议（stdio JSON-RPC）：initialize/log/cancel/result | P0 |
| F-P9 | 版本锁文件 `plugins.lock.yaml`，每次执行前复核哈希 | P0 |
| F-P10 | 流水线/配置编辑器 `uses:` 补全与「未安装→安装」提示 | P0 |
| F-P11 | 安装清单与日志：已装插件列表、来源、校验状态、最近使用 | P0 |
| F-P12 | 撤销版本（revoked）：安装阻止、执行前告警 | P1 |
| F-P13 | 开发者工具：`plugin init` / `dev` / `pack` / `publish` | P1 |
| F-P14 | 自定义/私有索引（`--registry` 指向 URL 或本地目录） | P1 |
| F-P15 | 容器运行时（`runtime: container`） | P2 |
| F-P16 | 插件参数表单自动渲染（由 `inputs` JSON Schema 生成） | P1 |

### 4.4 插件包与清单规格

**包结构**（tar.gz，根目录直接放 `plugin.yaml`）：
```
docker-build-1.2.0.tar.gz
├── plugin.yaml
├── README.md                # 可选，详情页展示
└── bin/
    ├── docker-build-linux-amd64
    ├── docker-build-windows-amd64.exe
    └── ...
```

**`plugin.yaml` 字段**

| 字段 | 必填 | 规则 |
|---|---|---|
| `apiVersion` | 是 | 固定 `dtk.plugin/v1` |
| `kind` | 是 | `step` / `builder` / `notifier` |
| `name` | 是 | `^[a-z][a-z0-9-]{1,38}$`；不能与内置步骤名冲突（`shell`、`build`、`git-checkout`、`sftp-upload`、`ssh-exec`、`health-check`、`notify`、`approval`、`artifact-upload`、`artifact-download`、`wait` 为保留字） |
| `version` | 是 | 严格 SemVer（`X.Y.Z`，可带 `-prerelease`） |
| `description` | 是 | 1–120 字符，列表与搜索展示 |
| `entrypoint` | 是 | map：`<os>-<arch>` → 包内相对路径；至少一个平台；路径不得为绝对路径、不得含 `..`、不得是指向包外的符号链接 |
| `runtime` | 否 | `stdio-jsonrpc`（默认）或 `container`（P2） |
| `inputs` | 是 | JSON Schema 子集（`type/properties/required/default/enum/pattern/description`）；`required` 必须在 `properties` 中；用于参数校验与表单渲染 |
| `outputs` | 否 | 输出键名列表（字符串数组），运行时 `result.outputs` 只允许这些键 |
| `permissions` | 是 | 数组，取值仅 `exec`、`network`、`fs-read`、`fs-write`（无权限写 `[]`） |
| `minToolkitVersion` | 否 | SemVer；大于当前程序版本则不可安装（提示升级） |
| `protocolVersion` | 是 | 当前为 `1`；运行时握手不一致直接终止 |

**大小限制**：解包后总大小 ≤ 200 MB；单文件 ≤ 100 MB；最多 500 个文件。

### 4.5 索引规格

索引地址默认 `https://raw.githubusercontent.com/deploy-toolkit/plugins-index/main/index.json`（后续可换 CDN），本地缓存于 `<data>/plugins/index-cache.json`（保存 `fetchedAt` 与 ETag）。

```json
{
  "version": 1,
  "generatedAt": "2026-12-20T00:00:00Z",
  "plugins": [
    {
      "name": "docker-build",
      "description": "Build and push container images",
      "kinds": ["step"],
      "tier": "community",
      "repo": "https://github.com/example/dtk-docker-build",
      "latest": "1.2.0",
      "versions": [
        {
          "version": "1.2.0",
          "minToolkitVersion": "1.0.0",
          "os": ["linux", "windows", "darwin"],
          "arch": ["amd64", "arm64"],
          "source": "https://github.com/example/dtk-docker-build/releases/download/v1.2.0/docker-build-1.2.0.tar.gz",
          "sha256": "<64位hex>",
          "sig": "<base64 ed25519 签名，可选>",
          "revoked": false,
          "revokedReason": ""
        }
      ]
    }
  ]
}
```

- `tier` 取值：`official`（官方维护，索引内置公钥验签）、`verified`（发布者已验证）、`community`（仅哈希校验，无签名）。
- `revoked: true` 的版本：新安装默认拒绝；已安装的执行前给出警告（设置项可设"阻止执行"）。
- 多版本时列表默认排序：稳定版按版本号倒序，预发布版单列。

### 4.6 核心流程

#### 4.6.1 安装

```
用户：GUI 点「安装」 / dtk plugin install name@version / 流水线 uses: 提示安装
  ├─1 确定目标版本：显式版本 → 校验存在；未写版本 → 取 latest 且 minToolkitVersion ≤ 当前版本；
  │     无满足版本 → 提示「该插件需要主程序 ≥ x.y.z，当前 a.b.c」
  ├─2 索引条目检查：revoked → 默认拒绝（--force 需二次确认）；平台 os/arch 不含当前 → 拒绝并提示
  ├─3 下载 tarball 到 <data>/plugins/.tmp/（超时 60s，失败重试 2 次；支持相对/绝对 URL）
  ├─4 sha256 计算与比对（不匹配 → 删除临时文件，报「文件校验失败：期望 … 实际 …」）
  ├─5 有 sig 时验签；tier=official 必须验签通过
  ├─6 安全解包预检：拒绝绝对路径、`..`、指向包外的符号链接、超限大小/文件数；实际解包到临时目录
  ├─7 读取 plugin.yaml 并按 4.4 全量校验；检查 entrypoint 平台文件存在
  ├─8 展示权限与来源（CLI 文本列表；GUI 弹窗：「将下载并执行第三方程序」+ 权限图标化 + 来源域名）
  │     未确认 → 中止并清理临时目录（--yes 可跳过确认，文档标注风险）
  ├─9 移动到 <data>/plugins/<name>/<version>/；Windows 记录可执行文件；写入 plugins 表
  ├─10 更新 plugins.lock.yaml：{name, version, sha256, source, installed_at}
  └─11 输出成功信息；若同插件已有旧版本，提示是否保留旧版本（默认保留最近 1 个旧版，其余清理）
```

#### 4.6.2 升级 / 卸载 / 禁用

- **升级**：`dtk plugin upgrade <name>` 取比当前高且满足条件的最新版本 → 走安装流程 → 成功后若锁文件指向旧版本则自动切换到新版本（保留旧目录便于回滚，`plugin rollback <name> <ver>` P1）。
- **卸载**：检查是否有启用中的配置/流水线引用了该插件占位符 —— 有则列出引用位置并要求二次确认（`--force`）；删除目录、`plugins` 表记录、lockfile 条目。
- **禁用**：保留文件，不参与 `uses` 解析，执行时报「插件已禁用」。
- **执行前复核**：每次解析 `uses: name@version` 时重新计算命令对应 entrypoint 文件的 sha256，与 lockfile 记录比对；不一致拒绝执行并提示「插件文件被修改，请重装」。

#### 4.6.3 运行时协议（stdio JSON-RPC 2.0，按行 NDJSON）

`dtk` 为每个 step 调用启动 `<entrypoint>` 子进程（工作目录 = step 工作区；stdout/stdin 用于协议，stderr 作为日志行直接采集）：

| # | 方向 | 消息 | 字段 |
|---|---|---|---|
| 1 | 宿主→插件 | `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{...}}` | `protocolVersion: 1`、`kind`、`stepId`、`workspace`（绝对路径）、`inputs`（经 JSON Schema 校验并填充默认值后的对象）、`env`（最小环境变量）、`secrets`（仅被引用的密钥名→值）、`context`（`runId/pipelineName/configName/stage/trigger/commit`） |
| 2 | 插件→宿主 | `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}` | 握手；`protocolVersion` 不一致宿主立即终止并报「插件协议版本不兼容」 |
| 3 | 插件→宿主 | `{"jsonrpc":"2.0","method":"log","params":{"stream":"stdout","text":"..."}}` | 通知，无需回复；宿主做 secret 脱敏后写入 run 日志 |
| 4 | 宿主→插件 | `{"jsonrpc":"2.0","method":"cancel","params":{}}` | 用户取消/超时；插件应在 5 秒内自行清理退出，否则宿主强杀进程树 |
| 5 | 插件→宿主 | `{"jsonrpc":"2.0","id":2,"result":{"exitCode":0,"outputs":{"digest":"sha256:..."}}}` | 对应宿主发起的 `run` 请求（`id:2`），`exitCode != 0` 视为 step 失败；仅允许 `outputs` 中声明的键 |
| 6 | 宿主→插件 | `{"jsonrpc":"2.0","id":2,"method":"run","params":{}}` | 握手后宿主发起执行请求（或 initialize 直接触发执行并可省略 run；实现二选一，推荐显式 run 便于协议一致） |

- 超时：step `timeout`（默认 30m）到 → 发 cancel → 等 5s → 强杀进程树。
- 错误分类与日志文案：
  - 进程非零退出且未返回 `result` → `插件异常退出（退出码 N）`
  - 返回 `exitCode != 0` → 透传插件 stderr 日志，step 失败，错误 `插件返回失败（exitCode=N）`
  - 超时 → `插件执行超时（30m）`
  - stdout 非法消息/协议字段缺失 → `插件协议错误：<简述>`（含前 200 字符原始行）
  - 找不到 entrypoint 或不可执行 → `插件文件缺失或无执行权限：<路径>`
- 脱敏：宿主把 `secrets` 的值在写入日志前替换为 `***`；插件自身日志也做二次过滤。

#### 4.6.4 权限模型

| 权限 | 含义 | 强制方式 |
|---|---|---|
| `exec` | 启动外部程序 | 安装确认时展示；运行时不做内核拦截（文档明确说明） |
| `network` | 访问网络 | 安装确认展示；`runtime: container` 时未声明则 `--network none` |
| `fs-read` / `fs-write` | 读写工作区外文件 | 安装确认展示；容器模式挂载限制 |

> 说明：stdio 子进程与宿主同用户权限运行，权限声明是**告知与审计级别**，不是沙箱；真正隔离依赖 P2 的容器运行时。UI 与文档必须如实告知。

### 4.7 入口与交互

**GUI：新增顶部页签「插件」**

- 顶栏：搜索框、tier 筛选（全部/官方/已验证/社区）、`刷新索引` 按钮（显示上次刷新时间）、`安装本地包` 按钮（文件选择 `.tar.gz`）。
- 已安装区（置顶）：已装插件卡片/行：名称、已装版本徽章、类型标签、来源、启用开关、`详情` `升级`（有新版本时高亮） `卸载`。
- 市场列表区：名称、描述、最新版本、tier 徽章、平台支持图标、`安装` 按钮；点击名称打开**详情抽屉**：README（Markdown 渲染）、参数表（由 `inputs` 生成）、权限图标列表、版本下拉（含撤销标记「已撤销」+ 原因）、来源链接、`安装所选版本`。
- 安装确认弹窗：标题「安装 docker-build@1.2.0」+ 文本「将下载并运行第三方程序，来源 <host>」+ 权限清单 + `[取消] [确认安装]`；安装进度（下载/校验/解包）与结果提示。
- 流水线/配置 YAML 编辑器：`uses:` 联想已装插件（`name@version`）；输入未安装的插件名时行内提示 `docker-build 未安装 · 点击安装`。
- 错误弹窗：哈希不匹配、签名无效、版本不兼容、平台不支持、解包异常等，直接显示原因与建议。

**CLI**

```bash
dtk plugin search docker                # 表格：NAME  DESCRIPTION  LATEST  TIER  INSTALLED
dtk plugin info docker-build            # 详情 + 各版本 + 权限
dtk plugin install docker-build@1.2.0   # 输出下载/校验/权限确认/安装结果
dtk plugin install docker-build --yes   # 跳过权限确认
dtk plugin install ./docker-build-1.2.0.tar.gz
dtk plugin list                         # 已装清单 + 启用状态 + 来源
dtk plugin upgrade [name]               # 不写 name 则升级全部
dtk plugin remove docker-build [--force]
dtk plugin enable|disable docker-build
dtk plugin update-index                 # 强制刷新索引
dtk plugin dev ./my-step                # 本地目录作为已装插件试跑（不写 lockfile）
dtk plugin init ./my-step --kind step --lang go   # 生成骨架（plugin.yaml + main.go + 打包脚本）
dtk plugin pack ./my-step               # 产出 dist/my-step-0.1.0.tar.gz + 计算 sha256
dtk plugin publish ./dist/my-step-0.1.0.tar.gz    # 输出索引条目 JSON + 提 PR 指引（P1）
```

**与流水线的衔接**：配置 YAML 的步骤 `uses: docker-build@1.2.0`，`with:` 按插件 `inputs` Schema 校验；未安装时保存/校验阶段报错并给出安装提示；运行阶段由插件执行器分发（解析 `uses` 中带 `@` 且非内置的项 → 查 lockfile → 校验哈希 → 启动子进程）。

### 4.8 数据模型（新增表）

```sql
CREATE TABLE IF NOT EXISTS plugins (
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    kind TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',        -- 索引 URL 或 local
    sha256 TEXT NOT NULL DEFAULT '',
    tier TEXT NOT NULL DEFAULT 'community',
    manifest_json TEXT NOT NULL DEFAULT '{}',
    installed_at TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    last_used_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (name, version)
);
CREATE TABLE IF NOT EXISTS plugin_index_cache (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    fetched_at TEXT NOT NULL DEFAULT '',
    etag TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT ''
);
```

锁文件 `plugins.lock.yaml`（数据目录下，与插件目录同级）：

```yaml
version: 1
plugins:
  - name: docker-build
    version: 1.2.0
    sha256: "<tarball 哈希>"
    entrypoint_sha256: "<当前平台可执行文件哈希>"
    source: "https://github.com/..."
    installed_at: "2026-12-20 10:00:00"
```

### 4.9 异常与边界场景

| 场景 | 行为 |
|---|---|
| 索引拉取失败/断网 | 用本地缓存并显示「索引为 2 小时前缓存」；无缓存时仅可本地包安装，不阻塞已装插件使用 |
| 下载中断 | 最多重试 2 次；仍失败删除临时文件并提示网络错误 |
| sha256 不匹配 | 拒绝安装，提示期望/实际哈希，不落盘 |
| 签名无效（verified/official） | 拒绝安装；提示「签名校验失败或发布者密钥不匹配」 |
| `minToolkitVersion` 高于当前 | 拒绝并提示升级主程序（附当前版本与要求版本） |
| 当前平台无 entrypoint | 安装前即提示支持平台列表 |
| 解包含 `../`、绝对路径、超限 | 拒绝安装，报「插件包结构非法」 |
| 同名同版本已安装 | 提示已安装；`--force` 或 `reinstall` 重新下载并覆盖 |
| 插件文件被篡改 | 执行前哈希复核失败，step 失败：请重装该插件 |
| 插件未返回 result 直接退出 | 按退出码判定；非 0 报异常退出，0 报「插件未返回结果」 |
| 插件卡死 | 超时强杀；取消同理 |
| 插件输出了 secrets | 宿主日志脱敏兜底；插件不应回显，文档注明责任边界 |
| 版本被撤销 | 安装阻止；已装执行前告警/阻断（按设置） |
| 配置引用了未安装/已禁用插件 | 校验期报错并列出 `uses` 所在位置；运行期二次检查 |
| Windows 可执行文件无扩展名 | 按清单 `entrypoint` 精确路径查找；`.exe` 必须显式写在清单中 |

### 4.10 验收标准

- [ ] 用开发者工具生成示例 `step` 插件（如 `hello`）：`init → dev` 本地跑通 → `pack` 得到 tar.gz → 本地包安装 → 在流水线 `uses: hello@0.1.0` 执行成功并返回 outputs。
- [ ] 用 mock 索引验证 `search / info / install / list / upgrade / remove` 全部流程；GUI 插件页各状态与按钮可用。
- [ ] 篡改 tarball 或 entrypoint 文件后，安装/执行分别被哈希校验拒绝；签名错误的 official 插件被拒绝。
- [ ] `minToolkitVersion` 不满足、平台不支持、保留名冲突、非法包路径四类错误在安装前被拒绝并给出明确文案。
- [ ] 安装前权限清单完整展示；未确认时不留任何文件；`--yes` 生效。
- [ ] 插件死循环 / 不返回 result / 非法 JSON 输出三种异常分别得到正确的失败文案，主程序不崩溃；取消信号 5s 内生效。
- [ ] `plugins.lock.yaml` 正确记录并在执行前复核；卸载会检查引用并提示。
- [ ] 流水线编辑器 `uses:` 能补全已装插件，未安装时提示可一键安装。
- [ ] （P1）撤销版本无法安装与执行；私有索引 `--registry` 可用；`plugin publish` 输出完整索引条目。

---

## 五、实施顺序与工作量估算

四项相互独立，可按价值与依赖排序推进（1 名熟悉代码库的 Go 开发者，粗略人周）：

| 顺序 | 模块 | 依赖 | 估算 | 完成后的直接收益 |
|---|---|---|---|---|
| 1 | **构建后通知** | 现有 `hook`/`notify`/`pipeline` | 2–3 周 | 通知可靠、可配置、可排障；系统 Toast 真正可用；补上回执与回调 |
| 2 | **多技术栈构建（Gradle/NPM/Go/Python）** | 现有 `build.Plugin` 接口与执行层 | 2.5–3.5 周 | 非 Maven 项目可直接用工具构建部署，覆盖更多项目类型 |
| 3 | **Windows 服务模式** | 把 `cmd/toolkit/main.go` 的初始化拆成可复用的 headless bootstrap（`internal/appinit`），调度器/引擎脱离 UI 事件通道运行 | 2–3 周 | 无人值守 7×24 运行，关闭窗口不再中断定时任务 |
| 4 | **插件市场** | 步骤执行注册表（`uses` 分发）、锁文件与数据目录约定 | 3–4 周 | 可扩展生态；docker-build 等第三方步骤即装即用 |

**建议里程碑**

- **M1（2–3 周）**：通知子系统（渠道/规则/模板/异步队列/记录/Toast）+ 设置页与配置页 UI + 旧 `hook_url` 迁移。
- **M2（3 周）**：四个构建插件 + 工具链设置/探测 + 识别与新建向导 + 取消强杀测试矩阵。
- **M3（2–3 周）**：headless 启动重构（服务与 GUI 共用 IPC/核心初始化）+ `dtk service` + Windows 服务生命周期 + GUI 后台服务卡片 + `--migrate` + 升级替换；托盘模式作为收尾。
- **M4（3–4 周）**：插件协议与宿主运行时 + CLI `plugin` 命令组 + 插件页 GUI + 本地包/索引安装 + 校验与权限 + `init/dev/pack/publish` 开发工具。

---

## 附：四项功能的关键决策速查

1. **通知**：渠道与规则分离（渠道=发到哪，规则=何时发到哪些渠道）；发送永远异步且不影响 run 结果；URL/secret 加密存储、日志脱敏；系统 Toast 走 WinRT 并保留弹窗回退；"接收"= 发送回执（P0）+ IM 卡片回调（P2）+ 通用入站通知（P2）。
2. **多技术栈**：识别与构建解耦；每插件有独立参数表与默认值；公共执行层统一做工具链预检、进程树强杀、超时、日志流式与失败摘要；所有插件不污染用户全局配置。
3. **Windows 服务**：`dtk.exe`（控制台子系统）承载 `service`/`serve`；默认 `LocalSystem` + 延迟自动启动 + 故障恢复 5s/30s/60s；数据目录 `C:\ProgramData\DeployToolkit`，`--migrate` 复制迁移；文件锁保证桌面与服务互斥；服务模式自动关闭桌面通知。
4. **插件市场**：`plugin.yaml` 清单 + tar.gz 包 + Git 索引 JSON + `plugins.lock.yaml`；sha256 必校验、签名可选、执行前复核；stdio NDJSON JSON-RPC 协议；权限声明是告知级，容器运行时为后续真正隔离。