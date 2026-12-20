# Deploy Toolkit 功能设计：入站 Webhook / 多技术栈构建 / API 与插件市场

> 版本：v1.0（2026-12-20）
> 依赖文档：《Deploy Toolkit 演进设计：从桌面部署工具到轻量 CI/CD 平台》（`docs/ci-cd-platform-design.md`，下称"架构设计"）。本文在架构设计基础上，把三项需求展开为可开发、可测试、可验收的**功能设计**：功能清单、入口与交互、字段与规则、流程、异常场景、验收标准。
> 优先级标记：**P0** = 首个可用版本必须；**P1** = 紧随其后；**P2** = 增强项。

---

## 第一部分：入站 Webhook 触发

### 1.1 目标与用户故事

| 编号 | 用户故事 | 价值 |
|---|---|---|
| US-W1 | 作为开发者，我 push 代码到 `main` 或打 `v*` tag 后，希望对应流水线自动构建并部署，不必手动点「部署」 | 替代 Jenkins 的核心触发方式 |
| US-W2 | 作为项目维护者，我能为流水线一键生成 Webhook 地址和密钥，并照着页面指引在 GitHub/GitLab/Gitea 仓库设置里完成配置 | 配置零门槛 |
| US-W3 | 作为维护者，我能查看每一次投递（谁推了什么、是否命中过滤、产生了哪个 run），失败时知道原因 | 可观测、可排障 |
| US-W4 | 作为开发者，我只希望特定分支、特定目录变更、或指定 PR 动作才触发，避免无意义的部署 | 控制触发范围 |
| US-W5 | 作为管理员，我能控制同一流水线同时只跑一个部署，新触发按策略排队或取消旧任务 | 避免并发部署冲突 |

### 1.2 功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-W1 | 触发器 CRUD | P0 | 每条流水线可建多个 Webhook 触发器，每个触发器有独立的 `trigger_id`、provider、过滤条件、secret、启停状态 |
| F-W2 | 平台配置指引 | P0 | 创建后展示 Payload URL、Content-Type、Secret、必选事件与各平台粘贴路径 |
| F-W3 | 签名校验 | P0 | GitHub/Gitea：`X-Hub-Signature-256`；GitLab：`X-Gitlab-Token`；通用：时间戳+HMAC |
| F-W4 | 事件归一化 | P0 | push / tag / pull_request 统一为内部 `Event`，并暴露为流水线上下文 `event.*` |
| F-W5 | 过滤规则 | P0 | 事件类型、分支 glob（排除优先）、标签 glob、路径包含/忽略、PR 动作 |
| F-W6 | 去重 / 幂等 | P0 | 同一 `delivery_id` 重复投递只产生一个 run，重复请求返回原 run |
| F-W7 | 并发组 | P0 | `concurrency.group` 同组串行；`cancel-in-progress: true` 时新 run 取消旧 run |
| F-W8 | 投递记录 | P0 | 记录每次请求：时间、来源 IP、事件、签名结果、命中/未命中原因、run_id、原始 payload 摘要（sha256，可选保留原文 7 天） |
| F-W9 | Secret 轮换 | P0 | 重新生成 secret，旧 secret 立即失效；页面/CLI 只显示一次 |
| F-W10 | 手动「发送测试事件」 | P1 | GUI 按钮 / `dtk trigger test`：用当前 secret 签名并投递一条模拟 push 事件，验证 URL 可达与签名正确（不实际拉代码，只验证触发链路） |
| F-W11 | 投递重放 | P1 | 在投递记录中「按此投递重新触发」（忽略去重，生成新 run） |
| F-W12 | IP 白名单 | P1 | 可选配置允许的来源 CIDR（如 GitHub Hook IP 段），非白名单直接 403 |
| F-W13 | 限流 | P1 | 每触发器 60 次/分钟；超出 429 并记录 |
| F-W14 | 出站轮询兜底 | P2 | 对无法配 Webhook 的内网 Git，定时 `git ls-remote` 比对 commit 触发 |
| F-W15 | 桌面模式回环监听 | P0 | 设置页开关「启用 Webhook 接收」，默认 `127.0.0.1:8787`；未开启时触发器只能用于服务端模式 |

### 1.3 入口与交互

#### 1.3.1 GUI

**入口一：流水线详情页 →「触发」页签**

- 顶部开关：`启用 Webhook 接收`（桌面模式显示监听地址与状态；服务端模式显示 `https://<public-url>/hooks/...` 前缀）。
- 触发器卡片列表，每张卡片显示：
  - 平台图标 + 名称（默认 `github-1`，可改名）
  - 状态徽章：`启用 / 停用`
  - Webhook URL（只读文本框 + 「复制」按钮）
  - Secret：默认 `••••••••`，点「显示」需二次确认；「轮换」按钮带确认弹窗（提示旧 secret 立即失效）
  - 过滤摘要：如 `push: main, release/* · paths: src/**, pom.xml · 并发组: deploy-main`
  - 最近投递：时间 + 结果徽章（`已触发 run #12` / `未命中：分支不匹配` / `签名失败`）+ 「查看记录」
- 右上角「+ 添加 Webhook 触发」按钮 → 弹窗（见下）。

**添加强发器弹窗（三步）**

1. **选择平台**：GitHub / GitLab / Gitea / 通用（卡片单选）。
2. **填写规则**（字段见 1.4）：
   - 名称（必填，默认 `<provider>-<n>`，同流水线内唯一）
   - 触发事件：复选 `分支推送`、`标签推送`、`Pull Request`（至少一项）
   - 分支过滤：文本输入或 chips，支持 `*`（不跨 `/`）与 `**`（跨 `/`），如 `main, release/**`；留空 = 全部
   - 排除分支：可选
   - 标签过滤：如 `v*`（仅标签推送生效）
   - 路径包含 / 路径忽略：如 `src/**, pom.xml` / `docs/**`
   - 并发组（可选）与「新触发取消进行中的同组任务」开关
3. **完成**：展示一次性 Secret（带「复制」）、Webhook URL、以及对应平台的操作步骤卡片：
   - GitHub：`Settings → Webhooks → Add webhook`，Payload URL 填 `<URL>`，Content type 选 `application/json`，Secret 填 `<secret>`，事件勾 `Just the push event` 与 `Let me select individual events → Pull requests`。
   - GitLab：`Settings → Webhooks → Add new webhook`，URL 填 `<URL>`，Secret token 填 `<secret>`，Trigger 勾 `Push events`、`Tag push events`、`Merge request events`。
   - Gitea：`Settings → Webhooks → Add Webhook → Gitea`，Target URL `<URL>`，Secret `<secret>`，事件按需勾选。
   - 通用：给出 `curl` 示例（带 `X-DTK-Timestamp` 与 `X-DTK-Signature` 计算说明）。

**入口二：流水线详情页 →「投递记录」子页签**

- 列表列：时间、事件（`push`/`tag`/`pull_request`）、分支/标签、提交（短 SHA + 提交信息首行）、作者、结果徽章、run 链接。
- 结果徽章取值：`triggered`（已触发 run）、`duplicate`（重复投递）、`ignored:no_match`（未命中过滤，悬停显示具体原因，如「分支 `feature/x` 不在 `main, release/**`」）、`rejected:signature`、`rejected:disabled`、`failed:queue`。
- 点一行展开详情：投递 ID、provider、来源 IP、请求体 sha256、命中规则、run_id、原始 payload（若开启保留，JSON 折叠查看）。
- 行操作：`重新触发`（P1）、`复制 run_id`。

#### 1.3.2 CLI

```bash
dtk trigger list -p order-service
dtk trigger add webhook -p order-service --name github-main --provider github \
    --events push,pull_request --branches "main,release/**" --paths "src/**,pom.xml"
    # 输出 Webhook URL 与一次性 secret
dtk trigger rotate <trigger-id>
dtk trigger disable|enable <trigger-id>
dtk trigger rm <trigger-id>
dtk trigger deliveries <trigger-id> --limit 20
dtk trigger test <trigger-id> --event push --branch main --commit deadbeef   # P1
```

#### 1.3.3 YAML（真源）

`on:` 块在 `pipeline apply` 时按触发器 `name` 做 upsert：**已存在的同名触发器保留 `id` 与 `secret`**（只更新过滤条件），避免每次改 YAML 都要回平台重新粘贴；删除 YAML 中的项即停用对应触发器。

```yaml
on:
  push:
    name: github-main            # 可选，默认 "<provider>-push"
    provider: github             # github | gitlab | gitea | generic，默认 github
    branches: [main, "release/**"]
    branches-ignore: ["wip/**"]
    tags: ["v*"]
    paths: ["src/**", "pom.xml"]
    paths-ignore: ["docs/**", "*.md"]
  pull_request:
    name: github-pr
    branches: [main]
    types: [opened, synchronize, reopened]
concurrency:
  group: "deploy-{{ event.branch }}"
  cancel-in-progress: false
```

### 1.4 触发器字段与校验规则

| 字段 | 类型 | 必填 | 默认 | 校验/说明 |
|---|---|---|---|---|
| `name` | string | 否 | `<provider>-<n>` | `[a-z0-9][a-z0-9-]{0,31}`，流水线内唯一 |
| `provider` | enum | 否 | `github` | `github` / `gitlab` / `gitea` / `generic` |
| `events` | string[] | 是 | `[push]` | 子集 `push` / `tag` / `pull_request`；至少 1 项 |
| `branches` | string[] | 否 | `[]`=全部 | 通配：`*` 匹配任意非 `/` 字符，`**` 匹配任意含 `/`；`!` 前缀表示排除，`branches-ignore` 亦可单独写 |
| `branches-ignore` | string[] | 否 | `[]` | 优先级高于 `branches` |
| `tags` | string[] | 否 | `[]`=全部 | 仅对标签推送生效，语法同上（`tags-ignore` 同理） |
| `paths` | string[] | 否 | `[]`=全部 | 任一变更文件命中即通过；`**` 语义同分支 |
| `paths-ignore` | string[] | 否 | `[]` | 命中任一即忽略（仅当文件全部被忽略时不触发） |
| `pr_types` | string[] | 否 | `[opened, synchronize, reopened]` | 仅 GitHub/Gitea/GitLab 映射后的动作 |
| `secret` | bytes(32) | 自动生成 | — | 展示一次；仅存 `secret_enc`；轮换后旧值失效 |
| `enabled` | bool | 否 | `true` | 停用后请求返回 404（不暴露存在性） |
| `ip_allowlist` | CIDR[] | 否 | 空 | P1；非白名单 403 |
| `concurrency.group` | string | 否 | 空 | 支持模板 `{{ event.branch }}`、`{{ pipeline.name }}` |
| `concurrency.cancel-in-progress` | bool | 否 | `false` | `true`：新 run 入队时取消同组 `queued/running` 的旧 run（取消原因 `superseded`） |

**校验时机**：GUI 表单实时校验 + `dtk pipeline validate` / API `POST /pipelines/validate` 编译期校验；错误信息指明字段与原因（如 `on.push.branches[1]: 非法通配写法 "release["`）。

### 1.5 触发处理流程

```
平台 POST /hooks/{provider}/{trigger_id}
  │
  ├─1 路由查找：trigger_id 存在且 enabled？          否 → 404 {"error":{"code":"not_found"}}
  ├─2 体积限制：body ≤ 1 MiB？                       否 → 413
  ├─3 IP 白名单（如配置）：来源命中？                  否 → 403
  ├─4 限流：该触发器 60 次/分钟？                     否 → 429（带 Retry-After）
  ├─5 验签（按 provider，见 1.6）：通过？               否 → 401，记投递(signature_ok=0)
  ├─6 解析事件 → Event（平台差异归一化）：失败          → 400
  ├─7 去重：delivery_id 已存在？                       是 → 200 {"run_id": 原 run, "duplicate": true}
  ├─8 过滤：事件/分支/标签/路径/PR 动作命中？           否 → 202 {"status":"ignored","reason":"..."}，记投递(no_match)
  ├─9 并发组：同组有排队/运行中 run？
  │       cancel-in-progress=true → 取消旧 run，再入队
  │       false → 新 run 置 queued（同组串行：前一个结束才启动）
  ├─10 创建 run：trigger_kind=webhook, delivery_id, ref, commit, actor
  ├─11 记投递(run_id)，写审计，返回 202 {"run_id":"...","status":"queued"}
  └─12 队列消费 → 引擎执行；git-checkout 自动使用 event 上下文
```

**响应码约定**

| 场景 | HTTP | body 关键字段 |
|---|---|---|
| 已接受并触发 | 202 | `{"run_id":"r_...","status":"queued"}` |
| 命中但未触发（过滤不满足/已停用并发） | 202 | `{"status":"ignored","reason":"branch_not_matched"}` |
| 重复投递 | 200 | `{"run_id":"r_...","duplicate":true}` |
| 签名校验失败 | 401 | `{"error":{"code":"invalid_signature"}}` |
| 未知触发器/未启用 | 404 | `{"error":{"code":"not_found"}}` |
| 请求体过大 | 413 | `{"error":{"code":"payload_too_large","max_bytes":1048576}}` |
| 被限流/白名单拦截 | 429 / 403 | `{"error":{"code":"rate_limited"}}` / `ip_not_allowed` |
| 平台/格式错误 | 400 | `{"error":{"code":"invalid_payload"}}` |

### 1.6 各平台事件映射与验签

| 平台 | 请求头识别 | 验签算法 | 事件 → 内部 Kind | 提交/分支字段来源 |
|---|---|---|---|---|
| GitHub | `X-GitHub-Event`、`X-GitHub-Delivery` | `X-Hub-Signature-256: sha256=<hex>`，HMAC-SHA256(secret, 原始 body)，`hmac.Equal` 比较 | `push`：ref 以 `refs/heads/` → push，`refs/tags/` → tag；`pull_request` → pull_request（仅 `action` ∈ PR 动作） | `after`/`ref`/`repository.clone_url`/`head_commit.message`/`pusher.name`；PR：`pull_request.head.ref`、`pull_request.base.ref`、`pull_request.head.sha` |
| Gitea | `X-Gitea-Event`、`X-Gitea-Delivery` | `X-Gitea-Signature: <hex>`（无 `sha256=` 前缀） | 同 GitHub | 同 GitHub 结构 |
| GitLab | `X-Gitlab-Event`、`X-Gitlab-Event-UUID` | `X-Gitlab-Token` 与 secret 常量时间比较 | `Push Hook` → push（`ref` 含 `/tags/` 则 tag）；`Tag Push Hook` → tag；`Merge Request Hook` → pull_request（`object_attributes.action`） | `checkout_sha`/`ref`/`project.git_http_url`/`commits[]`；MR：`object_attributes.source_branch`、`target_branch`、`last_commit.id` |
| 通用 | `X-DTK-Event`、`X-DTK-Delivery` | `X-DTK-Timestamp`（±300s）+ `X-DTK-Signature = hex(HMAC-SHA256(secret, timestamp+"."+body))` | `X-DTK-Event` 直接取 push/tag/pull_request | 自定义 JSON，字段约定见下 |

通用 JSON 约定（最小集）：
```json
{ "event":"push", "repo":"https://git.example.com/a/b.git", "ref":"refs/heads/main",
  "commit":"abc123", "actor":"alice", "message":"fix: ...", "files":["src/a.go"] }
```

**路径过滤的截断保护**：GitHub push payload 在提交数 >200 或 diff 过大时可能不含完整 `commits[].modified`；若解析结果文件列表为空而 `paths` 过滤已配置，按「命中」保守触发并在 run 日志记一条 WARN `changed_files_truncated: 跳过路径过滤`。

### 1.7 投递记录规格

| 列 | 说明 |
|---|---|
| `delivery_id` | 平台投递 ID；通用/无 ID 时取 `sha256(payload)` |
| `received_at` / `ip` | 接收时间与来源 |
| `provider` / `event` / `trigger_id` | 归类 |
| `signature_ok` | 0/1 |
| `result` | `triggered` / `duplicate` / `no_match` / `rejected_signature` / `rejected_disabled` / `rate_limited` / `bad_payload` |
| `reason` | 未命中/拒绝的具体原因（枚举+文本） |
| `run_id` | 关联 run |
| `payload_sha256` / `payload` | 摘要常存；原文按设置 `webhook_payload_retention_days`（默认 7）保留，过期清理 |

保留策略：投递记录保留 30 天（设置项可调），随日志清理任务一并执行。

### 1.8 异常与边界场景

| 场景 | 行为 |
|---|---|
| 平台重发同一投递 | 命中 `delivery_id` 唯一键，返回 200 + 原 run，不重复执行 |
| 同一分支短时间内多次 push | 若 `cancel-in-progress: true` 取消旧 run；否则按队列顺序依次执行（默认 `false`，部署类更安全） |
| 修改流水线 YAML 后平台地址变化 | `trigger_id` 按触发器 `name` 保持稳定；仅删除再建才换 URL |
| Secret 丢失 | 只能「轮换」；页面明确提示「Secret 仅显示一次」 |
| 签名失败排查 | 投递记录标 `rejected_signature`，提供「用当前 secret 发送测试事件」自检 |
| 桌面端未开启监听/程序未运行 | 平台侧显示投递失败（GitHub 可在 Recent Deliveries 重发）；GUI 状态提示「Webhook 接收未开启，点击开启」 |
| 反向代理改写 body | 文档强调必须传原始 body（Nginx 不额外转码），签名按原始字节计算 |
| payload 不是合法 JSON / 缺少必要字段 | 400 `invalid_payload`，记录原因；不影响其他投递 |
| 服务器时钟偏差导致通用时间戳过期 | 返回 401 `timestamp_out_of_window`；提示校准时间 |

### 1.9 验收标准

- [ ] 在 GitHub 仓库添加 Webhook 后 push 到 `main`，1 秒内产生 `trigger_kind=webhook` 的 run，run 上下文含正确 branch/commit/actor。
- [ ] 推送到未命中分支/仅改 `docs/` 时，不产生 run，投递记录为 `no_match` 且 reason 明确指出不匹配项。
- [ ] 同一投递重发 3 次只产生 1 个 run；GitLab/Gitea/generic 验签各有单测向量。
- [ ] 三种平台（GitHub/GitLab/Gitea）的 push、tag、PR 六类事件均能正确归一化。
- [ ] `cancel-in-progress` 开关两种模式下并发组行为符合定义。
- [ ] 修改 YAML 中其他字段后重新 apply，Webhook URL 与 secret 不变；删除触发器后请求返回 404。
- [ ] 投递记录保留 30 天后自动清理；payload 原文按设置天数清理。
- [ ] 非法巨型 body（>1MiB）、错签、停用触发器分别返回 413/401/404。

---

## 第二部分：多技术栈构建

### 2.1 目标与用户故事

| 编号 | 用户故事 | 价值 |
|---|---|---|
| US-B1 | 作为开发者，我选择项目目录后，工具自动识别这是 Maven / Gradle / Go / NPM / Python 项目，并给出可直接运行的默认构建配置 | 零配置上手 |
| US-B2 | 作为开发者，我能在 GUI 上按技术栈填写专属选项（跳过测试、并发、离线、模块、缓存等），而不是手写命令行 | 所见即所得 |
| US-B3 | 作为开发者，构建失败时我能看到清晰的错误与原因（工具缺失、版本不满足、命令退出码、最后日志） | 快速定位 |
| US-B4 | 作为团队维护者，我可以用统一方式在 YAML 中描述多种技术栈的构建步骤，产物 glob 自动建议 | 多语言仓库统一管理 |
| US-B5 | 作为扩展开发者，新的构建系统（如 Bazel）可以按插件协议接入，无需改主程序 | 可扩展 |

### 2.2 功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-B1 | 项目技术栈识别 | P0 | 按特征文件识别，返回候选列表（支持 monorepo 多候选）与推荐配置 |
| F-B2 | 五套内置构建插件 | P0 | Maven（已有）、Gradle、Go、NPM（含 pnpm/yarn）、Python |
| F-B3 | 能力驱动的选项显隐 | P0 | GUI 根据插件 `Caps` + `ConfigSchema` 渲染，未支持选项隐藏 |
| F-B4 | 统一通用选项 | P0 | 跳过测试、超时、缓存、离线、自定义参数、环境变量 |
| F-B5 | 工具链路径与版本探测 | P0 | 设置页每工具路径；「检测」按钮显示版本；构建前预检最小版本 |
| F-B6 | 产物 glob 建议 | P0 | 每个插件 `ArtifactHint()`，新建配置自动预填 |
| F-B7 | 进程树取消与超时 | P0 | 停止按钮/超时强杀整个进程树（Unix 进程组 / Windows Job Object） |
| F-B8 | 构建日志流式展示与摘要 | P0 | 每行流式输出；结束时输出耗时、退出码、最后 50 行失败摘要 |
| F-B9 | 构建后动作 | P1 | 停止守护进程（mvnd / Gradle daemon）、可选清理临时产物 |
| F-B10 | 缓存策略 | P1 | 声明缓存目录与键文件；本地模式复用工具默认缓存；构建日志回显缓存命中/未命中（能解析到的） |
| F-B11 | 新建流水线向导 | P1 | 选目录 → 识别 → 选类型/填参数 → 预填产物 → 选目标主机 → 生成 YAML |
| F-B12 | `dtk pipeline init` / `dtk build detect` | P1 | CLI 等价能力，输出 JSON/YAML |
| F-B13 | 外部 builder 插件 | P2 | 通过插件市场安装 `kind: builder` 插件参与 `build@1` |
| F-B14 | 测试报告摘要 | P2 | 解析 JUnit XML，展示通过/失败/跳过数与失败用例列表（不阻断，只展示） |

### 2.3 技术栈识别规则

按顺序检测特征文件（命中多个时全部列出，GUI 默认选中优先级最高者）：

| 顺序 | 特征文件 | 识别结果 | 默认任务/命令 | 默认产物提示 |
|---|---|---|---|---|
| 1 | `pom.xml` | `maven` | `clean package` | `target/*.jar` |
| 2 | `build.gradle` / `build.gradle.kts` | `gradle` | `build` | `build/libs/*.jar` |
| 3 | `go.mod` | `go` | `go build ./...` | `build/<name>` 或 `with.output` |
| 4 | `package.json` | `npm`（按锁文件细分 npm/pnpm/yarn） | `install --frozen-lockfile` / `ci` + `run build` | `dist/**` |
| 5 | `pyproject.toml` / `requirements.txt` / `setup.py` | `python` | 安装依赖 + `python -m build` | `dist/*` |

**Monorepo 场景**：子目录存在特征文件时，识别结果以 `{dir, type, marker}` 列表返回（最多深度 3），由用户选择子目录；YAML 中通过 `working-directory`（stage/step 级）指定。

### 2.4 各构建插件参数规格

所有插件共享 `with` 公共字段：`type`（必填）、`working-directory`（默认工作区根）、`timeout`（默认 30m）、`env`（map）、`extra-args`（追加到命令尾部的原始参数数组）。

#### Maven（已有能力升级对齐）

| `with` 字段 | 默认 | 对应行为 |
|---|---|---|
| `goal` | `clean package` | 目标文本，支持多目标；`modules` 时用于拼装 |
| `pom` | 空（项目根） | `-f <pom>` |
| `modules` | 空（全部） | `-pl a,b` |
| `threads` | 空 | `-T <n>` |
| `skip-tests` | `false`（注意：旧配置默认 `true`，兼容编译时保留旧值） | `-DskipTests` |
| `offline` | `false` | `-o` |
| `build-cache` | `false` | `-Dmaven.build.cache.enabled=true` |
| `heap` | 空 | `MAVEN_OPTS -Xmx`，mvnd `-Dmvnd.maxHeapSize` |
| `stop-daemon` | `true` | 构建后 `mvnd --stop` |
| `force-clean` | `false` | goal 未含 clean 时前置 `clean` |

命令解析：设置 `maven_path` → 项目 `./mvnw`（Windows `mvnw.cmd`）→ `PATH` 中 `mvn`/`mvnd`（存在 mvnd 且配置允许时优先，沿用现状）。

#### Gradle

| `with` 字段 | 默认 | 对应行为 |
|---|---|---|
| `tasks` | `build` | 任务列表，空格分隔 |
| `skip-tests` | `false` | 追加 `-x test` |
| `parallel` | `false` | `--parallel` |
| `max-workers` | 空 | `--max-workers=<n>` |
| `offline` | `false` | `--offline` |
| `no-daemon` | `true` | `--no-daemon` |
| `configuration-cache` | `false` | `--configuration-cache` |
| `heap` | 空 | `GRADLE_OPTS=-Xmx…` |
| `project-dir` | 空 | `-p <dir>` |
| `extra-args` | 空 | 追加 |

命令解析：`gradle_path` → 项目 `./gradlew`（`gradlew.bat`）→ `PATH` 中 `gradle`；wrapper 无执行权限时给出 `chmod +x gradlew` 提示。

#### Go

| `with` 字段 | 默认 | 对应行为 |
|---|---|---|
| `packages` | `./...` | 包模式 |
| `output` | 空（仅编译检查不产出） | `-o <path>`；填了才产可执行文件，否则默认 `go build ./...` 仅校验编译 |
| `ldflags` | 空 | `-ldflags "<value>"` |
| `flags` | 空 | 追加编译参数（如 `-trimpath`、`-tags`） |
| `env` | 空 | map，如 `{GOOS: linux, GOARCH: amd64, CGO_ENABLED: "0"}` |
| `run-tests` | `false` | `true` 时先 `go test ./...`（可配 `test-args`，如 `-race -cover`） |
| `mod-mode` | 空 | `-mod=vendor` / `-mod=readonly` 映射 `GOFLAGS` |
| `go-proxy` | 空 | `GOPROXY` 覆盖 |
| `auto-toolchain` | `true` | `GOTOOLCHAIN=auto` |

命令解析：`go_path` → `PATH` 中 `go`；版本预检取 `go.mod` 的 `go` 指令与工具链版本比对，低于要求时提示升级（或允许 `auto-toolchain` 自动下载）。

#### NPM（npm / pnpm / yarn）

| `with` 字段 | 默认 | 对应行为 |
|---|---|---|
| `pm` | `auto` | `auto` 按锁文件：`pnpm-lock.yaml`→pnpm，`yarn.lock`→yarn，`package-lock.json`→npm；可显式覆盖 |
| `install-cmd` | 按 pm 默认：`ci` / `install --frozen-lockfile` / `install --frozen-lockfile` | 依赖安装命令（无锁文件时 warn 并回退 `install`） |
| `run` | `build` | `run <script>`；留空 = 跳过执行脚本（只装依赖） |
| `test-script` | 空 | 非空时先执行该脚本（如 `test`） |
| `registry` | 空 | 写 `.npmrc`/参数指定 registry |
| `args` | 空 | 追加到 `run` 之后（如 `-- --mode production`） |
| `workspace` | 空 | 子包过滤（`pnpm --filter <name>` / `npm --workspace <name>`） |
| `cache` | `true` | 声明缓存目录（`~/.npm`、`~/.pnpm-store`） |

命令解析：`node_path` → `PATH`；Windows 下 `npm`/`pnpm`/`yarn` 实为 `.cmd`，统一经 `cmd /c` 或解析到 `node.exe <cli.js>` 执行，避免 `exec` 找不到。

#### Python

| `with` 字段 | 默认 | 对应行为 |
|---|---|---|
| `python` | 空 | 解释器路径；空则解析：`python_path` 设置 → 项目 `.venv`/`.dtk-venv` → `python3` / `python` |
| `auto-venv` | `true` | 工作区无虚拟环境时创建 `<workspace>/.dtk-venv` 并激活（只影响本步骤环境） |
| `installer` | `pip` | `pip` / `uv` / `poetry` |
| `requirements` | 自动：`requirements.txt` → `pyproject.toml` | 依赖安装入口 |
| `install-args` | 空 | 追加安装参数（如 `--index-url`） |
| `build-cmd` | 自动：`python -m build`（无则跳过） | 自定义构建命令 |
| `test-cmd` | 空 | 非空时先执行（如 `pytest -q`） |
| `cache` | `true` | 声明缓存目录（`~/.cache/pip`、`~/.cache/uv`） |

### 2.5 统一构建流程与规则

```
Stage 执行 build@1 步骤
  ├─1 解析 with（表达式求值、类型校验；未知字段 → 编译期错误）
  ├─2 工具链预检：解析可执行文件 → 运行 --version → 比对 MinVersion
  │      失败：立即结束该 step，日志输出「未找到 <tool>」或「需要 >=X，当前 Y」
  │      + 安装提示 + 设置项名称
  ├─3 准备环境：env = 全局 env ← stage env ← step env ← 插件 Env()
  │      注入 CI=true、DTK_RUN_ID、DTK_PIPELINE、DTK_STAGE、DTK_COMMIT
  │      工作区 = 阶段工作目录（默认流水线工作区或 working-directory）
  ├─4 组装命令（各插件 ComposeCommand），以 system 日志打印最终命令（敏感参数脱敏）
  ├─5 执行：流式 stdout/stderr → 日志；监听 ctx 取消与 timeout → 强杀进程树
  ├─6 后置：stop-daemon 等；成功退出码 0 则 step 成功，否则失败并输出「失败摘要」
  └─7 输出：outputs = {"exit_code": "...", "artifact_dir": "..."}（可供后续 step 使用）
```

**规则细节**

1. **退出码**：非 0 即失败，错误信息附退出码与命令；`retry` 不默认重试构建（可显式配置）。
2. **跳过测试语义**：`skip-tests: true` 等价于各栈对应的跳过参数（见各表）；默认值新建配置为 `false`（要跑测试），旧配置兼容编译保持旧值不变。
3. **缓存**：本地/Agent 模式直接使用各工具默认缓存目录（见 2.4 表）；构建日志在插件能判定时输出版本/缓存提示；远端共享缓存列入 P2，不在本期。
4. **超时**：默认 30 分钟（`build.timeout` 设置可改）；超时日志 `[BUILD] 超时（30m），已终止进程树`。
5. **取消**：用户停止 / 上游取消 → 进程树强杀 → step 状态 `cancelled`。
6. **行长度**：单行日志 > 64KB 截断并标注 `… (truncated)`。
7. **并发**：构建步骤本身不并行展开多个栈；多栈需求用并行 Stage/matrix 表达。

### 2.6 入口与交互

#### GUI

- **新建/编辑配置 →「构建」区域**：
  - 顶部：项目目录（已有文件夹选择）+「重新识别」按钮，显示 `识别到：Gradle（build.gradle.kts）`。
  - 构建类型下拉：Maven / Gradle / Go / NPM / Python。
  - 下方按类型动态渲染表单（对应 2.4 表字段）：布尔用开关，数值用输入框，字符串带 placeholder 示例，`env` 用键值对编辑器。
  - 产物 glob 输入框显示该类型 hint，可一键填入默认值。
  - 「工具链」状态条：显示 `go 1.27.3 ✓` 或 `node 未找到 ⚠（设置路径）`，点击跳设置页。
- **配置详情页「立即构建」**：仅构建不部署；运行日志页签实时流式显示，结束显示摘要（耗时、退出码、产物路径）。
- **设置页新增「工具链」分组**：每栈一个路径输入 +「检测」按钮（显示版本输出）+ 可选默认参数（如 Go 的 GOPROXY、NPM registry）。
- **新建流水线向导**：选择目录 → 识别结果 → 参数表单 → 目标主机多选 → 预览/保存生成的 `.deploy.yml`。

#### CLI

```bash
dtk build detect --dir ./project            # 输出 JSON: {"candidates":[{"type":"go","marker":"go.mod",...}]}
dtk pipeline init --dir ./project --name order-service -o .deploy.yml   # 生成初版 YAML
dtk build -c order-service --watch          # 仅构建
dtk build toolchains                        # 列出本机检测到的工具与版本
```

#### YAML

```yaml
stages:
  - name: build
    runs-on: [linux, node20]
    steps:
      - uses: git-checkout@1
      - uses: build@1
        with:
          type: npm
          pm: pnpm
          install-cmd: "install --frozen-lockfile"
          run: build
          test-script: test
          registry: "https://registry.npmmirror.com"
          cache: true
      - uses: artifact-upload@1
        with: { name: dist, paths: ["dist/**"] }
```

### 2.7 异常与提示

| 场景 | 用户看到的内容 |
|---|---|
| 未找到工具（如没装 Go） | `[BUILD] 未找到 go：未配置 go_path 且 PATH 中不存在。请安装 Go 1.21+ 或在 设置→工具链 中指定路径。` |
| 版本不满足 | `[BUILD] Go 版本过低：需要 >=1.21，当前 1.19.3（/usr/local/go/bin/go）` |
| wrapper 无执行权限 | `[BUILD] ./gradlew 无执行权限，请执行 chmod +x gradlew 或改用系统 gradle` |
| 无锁文件 | `[BUILD] [WARN] 未找到 pnpm-lock.yaml，回退 install（非冻结）` |
| 测试失败（未跳过） | step 失败，日志尾部高亮测试失败摘要行 |
| 工作目录不存在 | 编译/校验期报错：`working-directory 不存在：./web` |
| `with` 出现未知字段 | 校验期报错：`build.type=npm 不支持字段 "goals"（是否想写 "run"？）`（提供最相近字段建议） |
| CGO 失败（Go） | 透传编译器错误 + 提示设置 `env: {CGO_ENABLED: "0"}` |

### 2.8 验收标准

- [ ] 五种示例项目（Maven/Gradle/Go/NPM/Python）均可识别、生成默认配置并成功构建出产物；产物 glob 能匹配到文件。
- [ ] 每种栈至少验证：跳过/不跳过测试两种路径、离线模式、缓存参数是否传给工具、取消能杀掉子进程（构建假死脚本验证）。
- [ ] Windows 下 `npm`/`pnpm`/`gradlew.bat`/`mvnw.cmd` 可正常执行；取消后无残留进程。
- [ ] 未安装工具/版本过低时错误文案与指引正确，不出现原始 panic 或空白失败。
- [ ] 旧 Maven 配置兼容编译后行为与升级前一致（skip-tests、threads、modules、heap、stop-daemon）。
- [ ] GUI 表单随构建类型切换且隐藏无关项；YAML 未知字段校验报错。
- [ ] `dtk build detect` 返回结果与 GUI 一致。

---

## 第三部分：REST API 与插件市场

### 3.1 目标与用户故事

| 编号 | 用户故事 | 价值 |
|---|---|---|
| US-A1 | 作为 CI 管理员，我能用一条 `curl` 或 `dtk run` 从 GitHub Actions / GitLab CI / 旧 Jenkins 触发并等待本工具的部署，拿到成功/失败退出码 | 与现有 CI 协作、平滑迁移 |
| US-A2 | 作为脚本/平台开发者，我能用 Token 调用 REST API 创建流水线、查询运行、拉取日志、取消任务 | 自动化与二次集成 |
| US-A3 | 作为管理员，我能为不同用途创建最小权限令牌（只读、只触发某流水线、管理员），过期即失效，并查看审计记录 | 安全可控 |
| US-A4 | 作为使用者，我在流水线里写 `uses: docker-build@1.2.0` 时，如果没装插件，能一键搜索、查看权限、安装并校验后使用 | 扩展能力开箱即用 |
| US-A5 | 作为插件作者，我能按协议写一个步骤/构建/通知插件，打包、在索引中发布，用户可搜索安装 | 生态可生长 |

### 3.2 API 部分功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-A1 | API 服务开关与监听 | P0 | `dtk serve` 启动；桌面模式可选开启回环 API；`--listen`、`--public-url` |
| F-A2 | 令牌管理 | P0 | 创建（名称、scopes、绑定流水线、过期时间）、列表（前缀/最后使用/状态）、吊销；明文仅展示一次 |
| F-A3 | 角色与权限 | P0 | 单机模式首次启动生成 admin 令牌；角色 viewer/maintainer/admin；scope 校验 |
| F-A4 | 流水线 API | P0 | CRUD、validate、apply |
| F-A5 | 运行 API | P0 | 触发（同步返回 run_id，支持 `wait=true` 长轮询到结束）、列表、详情（stage/step 树）、取消、重跑 |
| F-A6 | 日志 API | P0 | 历史日志分页读取；SSE 实时流（`Last-Event-ID` 续传、心跳、结束事件） |
| F-A7 | 主机 / 密钥 / 定时 / 触发器 API | P0 | 复用现有 store；密钥只写不读 |
| F-A8 | Agent / 审批 / 制品 / 插件 / 系统 API | P0 | 按架构设计端点表实现 |
| F-A9 | 幂等键 | P1 | `POST /pipelines/{id}/runs` 支持 `Idempotency-Key`（24h） |
| F-A10 | 限流 | P1 | 每令牌 600 次/分钟（可配），返回 `429` + `Retry-After` |
| F-A11 | OpenAPI 与在线文档 | P1 | `/api/v1/openapi.json`、`/api/docs`（可关） |
| F-A12 | 审计查询 API | P1 | `GET /api/v1/audit-logs?actor=&action=&since=` |
| F-A13 | CLI 全量映射 | P0 | `dtk` 各子命令均为 API 的薄封装（本地模式直连引擎） |

### 3.3 认证与权限功能规格

#### 令牌

| 项 | 规则 |
|---|---|
| 格式 | `dtk_pat_<8位前缀>_<32位随机>`；服务端只存 `sha256(全串)` 与前缀 |
| 展示 | 创建响应与 CLI 输出中显示完整明文一次，之后只能看到前缀 |
| scopes | `pipelines:read`、`pipelines:write`、`runs:read`、`runs:write`、`runs:cancel`、`hosts:read`、`hosts:write`、`secrets:read`、`secrets:write`、`agents:read`、`agents:write`、`plugins:read`、`plugins:write`、`audit:read`、`admin`（通配） |
| 绑定流水线 | 可选。设置后该令牌只能访问指定流水线及其 run（触发器重定向到该流水线） |
| 过期 | 可选 30 / 90 / 365 天 / 永不过期 / 自定义日期；过期后请求返回 `401 token_expired` |
| 吊销 | 立即生效（`revoked_at`）；列表保留 30 天后归档删除 |
| 最后使用 | 每次认证成功更新 `last_used_at`（分钟粒度） |

**角色与 scope 矩阵（简表）**

| 操作 | viewer | maintainer | admin | 对应 scope |
|---|---|---|---|---|
| 查看流水线/运行/日志 | ✅ | ✅ | ✅ | `*:read` |
| 触发/取消/重跑 | ❌ | ✅ | ✅ | `runs:write` / `runs:cancel` |
| 编辑流水线/触发器/定时 | ❌ | ✅ | ✅ | `pipelines:write` |
| 管理主机/密钥 | ❌ | 密钥只读元数据 | ✅ | `hosts:write` / `secrets:write` |
| 管理令牌/Agent/插件/查看审计 | ❌ | ❌ | ✅ | `admin` / `plugins:write` / `audit:read` |

桌面单机模式：默认仅回环监听且免鉴权；开启非回环监听或首次 `dtk serve` 时，启动日志打印一次 bootstrap admin 令牌（同时写入 `<data>/bootstrap-token.txt`，0600，提示首次登录后删除）。

#### 关键接口规格（节选，其余见架构设计 7.2 端点表）

**触发运行** `POST /api/v1/pipelines/{id}/runs`

- 请求：`{"ref":"main","inputs":{"target_env":"staging"},"skip_stages":["approval"]}`，可选 query `?wait=true&timeout=300`（长轮询直到 run 结束，响应带最终状态；超时返回当前状态）。
- 响应 202：`{"id":"r_01H...","number":13,"status":"queued","html_url":"/runs/r_01H..."}`。
- 错误：`401 token_expired`、`403 forbidden`（scope 或绑定流水线不符）、`404 pipeline_not_found`、`409 run_in_progress`（并发组不允许时可选返回）、`422 validation_failed`（inputs 校验失败，`details.fields` 给出字段）。

**查询运行** `GET /api/v1/runs/{id}`

```json
{
  "id": "r_01H...", "pipeline_id": "p_...", "number": 13,
  "status": "failed", "trigger": {"kind": "webhook", "provider": "github", "delivery_id": "..."},
  "commit": "deadbeef", "ref": "refs/heads/main", "actor": "alice",
  "stages": [
    {"name": "checkout-and-build", "status": "success", "steps": [
      {"id": "co", "uses": "git-checkout@1", "status": "success"},
      {"id": "build", "uses": "build@1", "status": "success", "duration_ms": 48210}
    ]},
    {"name": "deploy", "status": "failed", "steps": [
      {"id": "health", "uses": "health-check@1", "status": "failed", "exit_code": 1,
       "error": "健康检查失败 exit=1（重试 10 次后）"}
    ]}
  ],
  "created_at": "2026-12-20 10:00:00", "finished_at": "2026-12-20 10:03:12"
}
```

**日志 SSE** `GET /api/v1/runs/{id}/logs/stream?stage=&step=`

- `Content-Type: text/event-stream`；事件：`event: log`（`data: {"seq":12,"ts":"...","stage":"build","step":"build","stream":"stdout","text":"..."}`）、`event: status`（`data: {"run_status":"running","stage":"deploy"}`）、`event: end`（`data: {"status":"failed"}`）、`: ping` 注释心跳每 15 秒。
- 断线重连带 `Last-Event-ID: <seq>`，从该序号后补发（DB/日志文件为真源）；run 已结束时直接补发历史后发送 `end` 关闭。

**统一错误码**

| code | HTTP | 含义 |
|---|---|---|
| `unauthorized` | 401 | 缺少/格式错误令牌 |
| `token_expired` / `token_revoked` | 401 | 令牌失效 |
| `forbidden` | 403 | scope/角色/绑定流水线不满足 |
| `not_found` | 404 | 资源不存在（含被隐藏的无权资源） |
| `validation_failed` | 422 | 请求/YAML 校验失败，`details.fields[]` 给字段级错误 |
| `conflict` | 409 | 乐观锁版本冲突、并发组冲突、名称已存在 |
| `rate_limited` | 429 | 超出限流，带 `Retry-After` |
| `internal` | 500 | 未预期错误（响应含 `request_id` 供查日志） |

#### 审计事件（写入 `audit_logs` 并可通过 API 查询）

`token.create / token.revoke`、`pipeline.create|update|delete`、`trigger.create|rotate|delete`、`run.trigger|cancel|retry`、`approval.decide`、`secret.create|update|delete`、`host.create|update|delete`、`agent.register|disable|delete`、`plugin.install|uninstall|enable|disable`、`auth.failed`（连续失败告警）。

### 3.4 API 入口与交互

- **GUI**：设置页新增「API 与令牌」分组：服务监听状态、端口、公网地址、OpenAPI 链接、令牌列表（名称、前缀、scopes 摘要、最后使用、过期时间、吊销按钮）+「新建令牌」弹窗（名称、作用域多选、绑定流水线可选、有效期），创建后一次性展示并可复制。
- **CLI**：`dtk token create|list|revoke`；`dtk serve`；所有 `dtk runs/pipeline/host/...` 命令。`dtk run --wait` 退出码：0 成功、1 流水线失败/被取消、2 参数或连接错误（便于脚本判断）。
- **外部 CI 调用示例（文档提供）**：
  ```bash
  dtk run -p order-service --server https://ci.example.com --token "$DTK_TOKEN" --wait
  # 或 curl
  curl -fsS -X POST https://ci.example.com/api/v1/pipelines/p_xxx/runs \
       -H "Authorization: Bearer $DTK_TOKEN" -H "Content-Type: application/json" \
       -d '{"ref":"main","inputs":{"target_env":"staging"}}'
  ```

### 3.5 插件市场功能清单

| 编号 | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-P1 | 索引浏览与搜索 | P0 | `dtk plugin search <kw>`；GUI 插件页列表（名称、描述、类型、最新版本、tier） |
| F-P2 | 插件详情 | P0 | README、版本历史、输入参数表（由 `inputs` JSON Schema 生成）、权限声明、所需工具链版本、来源仓库链接 |
| F-P3 | 安装 / 升级 / 卸载 / 启停 | P0 | 指定版本或最新兼容版本；升级前展示 changelog；卸载需确认 |
| F-P4 | 本地包安装 | P0 | `dtk plugin install ./xxx-1.0.0.tar.gz` |
| F-P5 | 完整性校验 | P0 | sha256 必校验；有签名则验签；校验失败拒绝安装并显示原因 |
| F-P6 | 版本锁文件 | P0 | `plugins.lock.yaml` 记录名称/版本/sha256/来源；每次执行前复核本地哈希 |
| F-P7 | 兼容性检查 | P0 | `minToolkitVersion`、`protocolVersion` 握手、os/arch 匹配、entrypoint 存在性 |
| F-P8 | 权限确认 | P0 | 安装时弹出权限清单（exec / network / fs-read / fs-write）供确认；`--yes` 可跳过（文档提示风险） |
| F-P9 | 运行时执行 | P0 | stdio JSON-RPC 协议：initialize / log / result；超时、取消、崩溃处理 |
| F-P10 | 流水线引用自动提示 | P0 | `uses: <name>@<ver>`：已装且版本满足→补全；未装→提示「未安装 docker-build，是否安装？」并可直接安装 |
| F-P11 | 撤销（revoked） | P1 | 索引可标记某版本 revoked；客户端安装/执行前检查并警告，默认阻止安装 |
| F-P12 | 开发调试 | P1 | `dtk plugin init`（生成骨架+示例）、`dtk plugin dev ./my-plugin`（本地目录直接当已安装插件执行）、`dtk plugin pack` |
| F-P13 | 发布 | P1 | `dtk plugin publish` 生成提交到索引仓库的 PR 内容（或输出发布清单） |
| F-P14 | 容器运行时 | P2 | 清单 `runtime: container` 以容器方式隔离执行 |
| F-P15 | 索引离线/镜像 | P2 | `--registry <url|dir>` 指定私有索引或本地目录 |

### 3.6 插件清单字段与校验

```yaml
apiVersion: dtk.plugin/v1
kind: step                    # step | builder | notifier
name: docker-build
version: 1.2.0
description: Build and push container images
entrypoint:
  linux-amd64: bin/docker-build-linux-amd64
  linux-arm64: bin/docker-build-linux-arm64
  windows-amd64: bin/docker-build-windows-amd64.exe
  darwin-arm64: bin/docker-build-darwin-arm64
runtime: stdio-jsonrpc        # stdio-jsonrpc | container
inputs:
  type: object
  properties:
    image:      { type: string, description: "image:tag", pattern: "^[a-z0-9./:_-]+$" }
    dockerfile: { type: string, default: "Dockerfile" }
    push:       { type: boolean, default: false }
  required: [image]
outputs: [digest]
permissions: [exec, network]
minToolkitVersion: "1.0.0"
protocolVersion: 1
```

| 字段 | 校验规则 |
|---|---|
| `name` | `^[a-z][a-z0-9-]{1,38}$`，全局唯一，不得与内置步骤名冲突（`shell`、`build`、`sftp-upload` 等保留字） |
| `version` | 严格 SemVer `X.Y.Z`（可带 `-pre`） |
| `kind` | 枚举三选一；`builder` 时 `inputs` 需与 `build@1` 约定字段兼容 |
| `entrypoint` | 至少包含当前平台（或索引中标注支持的平台）；路径相对插件根目录，禁止 `..`、绝对路径、符号链接逃逸（解包时校验） |
| `inputs` | JSON Schema 子集：`type/properties/required/default/enum/pattern/description`；`required` 中字段必须出现在 `properties` |
| `permissions` | 仅允许 `exec`、`network`、`fs-read`、`fs-write` |
| `minToolkitVersion` | SemVer；大于当前版本则拒绝安装（提示升级主程序） |
| 包结构 | tar.gz 根目录含 `plugin.yaml`；所有 entrypoint 需可执行（Windows 不强制）；解包后总大小上限（默认 200MB） |

### 3.7 索引与安装/执行流程

**索引仓库**（`deploy-toolkit/plugins-index`）：`index.json` 含 `plugins[] → versions[] {version, minToolkitVersion, kinds, os, arch, source, sha256, sig, tier, revoked}`；`tier` ∈ `official` / `verified` / `community`。客户端缓存索引 24 小时，`dtk plugin update-index` 强制刷新。私有部署可 `--registry https://intra.example.com/dtk-index/index.json`。

**安装流程**

```
dtk plugin install docker-build@1.2.0（或 GUI 点「安装」）
  ├─1 解析名称@版本：未写版本 → 取最新且 minToolkitVersion ≤ 当前 的版本
  ├─2 检查索引条目：revoked？→ 默认拒绝（--force 且二次确认可装）
  ├─3 下载 tarball 到临时目录（超时、重试 2 次、断点不续）
  ├─4 校验 sha256（必须）→ 若有 sig 则验签（失败拒绝）
  ├─5 安全检查解包：拒绝绝对路径/.. /symlink 逃逸/超大文件
  ├─6 读取 plugin.yaml 并校验（3.6 全部规则）+ 平台匹配
  ├─7 展示权限声明（CLI 文本 / GUI 弹窗），未确认则中止
  ├─8 移到 <data>/plugins/<name>/<version>/（0600 可执行位），写 plugins 表与 plugins.lock.yaml
  └─9 提示成功；执行时每次按 lockfile 复核哈希
```

**运行时协议（stdio JSON-RPC 2.0，NDJSON）**

| 方向 | method | 载荷 | 说明 |
|---|---|---|---|
| 宿主→插件 | `initialize` | `{protocolVersion:1, kind, stepId, workspace, inputs:{...}, env:{...}, secrets:{NAME:"..."}}` | 启动后第一帧；含 secrets，协议日志中永不回显 |
| 插件→宿主 | `initialized` | `{capabilities:{}}` | 握手确认；`protocolVersion` 不一致宿主直接终止 |
| 插件→宿主 | `log`（通知） | `{stream:"stdout"|"stderr", text:"..."}` | 实时日志；宿主再按已知 secret 做二次脱敏 |
| 宿主→插件 | `cancel`（通知） | `{}` | 用户取消/超时；插件应在 5 秒内退出，否则强杀 |
| 插件→宿主 | `result` | `{exitCode:0, outputs:{digest:"sha256:..."}}` | 最终结果；未发 result 即退出按 exitCode=1 处理 |

- 宿主透传给插件的 `env` 为最小环境；`secrets` 独立字段，不写入插件日志默认环境。
- 超时由 step `timeout` 控制；插件进程 stderr 也归入日志（`stream=stderr`）。
- 插件崩溃/超时/协议错误：step 失败，错误信息分别为 `插件崩溃（退出码 X）`、`插件执行超时（30m）`、`插件协议错误：<细节>`。

### 3.8 入口与交互

- **GUI**：左侧新增「插件」页签：
  - 顶栏：搜索框、索引来源、刷新索引按钮、tier 筛选。
  - 列表卡片：名称、描述、kind 标签、最新版本、已安装版本徽章、tier 徽章；操作按钮 `安装` / `升级` / `卸载` / `详情`。
  - 详情抽屉：README（Markdown 渲染）、参数表、权限清单、版本选择下拉、changelog、来源链接。
  - 安装确认弹窗：列出「将下载并执行第三方程序」+ 权限列表 + `[取消] [确认安装]`。
  - 流水线 YAML 编辑器：`uses:` 输入时补全已装插件与版本；未装则内联提示「未安装，点击安装」。
- **CLI**：

```bash
dtk plugin search docker
dtk plugin info docker-build
dtk plugin install docker-build@1.2.0
dtk plugin install ./docker-build-1.2.0.tar.gz --yes
dtk plugin list
dtk plugin upgrade docker-build
dtk plugin remove docker-build
dtk plugin init ./my-step --kind step --lang go
dtk plugin dev ./my-step --step-test step.yaml     # 用样例输入本地跑一遍协议
dtk plugin pack ./my-step                           # 产出 my-step-0.1.0.tar.gz
dtk plugin publish ./my-step-0.1.0.tar.gz           # 生成索引提交 PR 内容
```

- **API**：`GET /api/v1/plugins`（已安装列表）、`POST /api/v1/plugins/install {name, version}`、`DELETE /api/v1/plugins/{name}`、`POST /api/v1/plugins/{name}/enable|disable`、`GET /api/v1/plugins/registry/search?q=`、`POST /api/v1/plugins/install-local`（multipart 上传本地包，服务端模式用）。

### 3.9 异常与边界场景

| 场景 | 行为 |
|---|---|
| 索引拉取失败（断网） | 使用本地缓存；无缓存时提示「无法获取插件索引：<原因>」，不影响已安装插件使用 |
| sha256 不匹配 | 拒绝安装，提示「文件校验失败，可能下载损坏或被篡改」 |
| 签名无效 | 拒绝（verified/official 级别不允许绕过；community 无签名正常） |
| 版本被撤销 | 安装默认阻止并显示撤销原因；已安装的执行前告警（可配置阻断） |
| 协议版本不兼容 | 安装阶段即拒绝或运行时握手失败提示升级主程序 |
| 平台不匹配 | 安装前显示「docker-build 不支持当前平台 windows/arm64」 |
| 插件执行中卡死 | 超时强杀进程树，step 失败 |
| 插件试图访问网络（未声明 network） | 文档级约束 + 容器运行时模式下强制 `--network none`；stdio 模式不做内核级拦截（在设计文档中明示） |
| 同名插件的不同版本并存 | 允许并存于磁盘；流水线 `uses: name@ver` 精确指定；默认使用 lockfile 记录的版本 |

### 3.10 验收标准

**API**

- [ ] 用 bootstrap admin 令牌可完成：创建流水线 → 触发 → 轮询 `GET /runs/{id}` → SSE 接收完整日志 → 看到最终状态。
- [ ] `dtk run --wait` 在成功/失败/取消三种情况下退出码分别为 0 / 1 / 1（参数错误 2）。
- [ ] 只读令牌调用写接口返回 403；绑定流水线令牌访问其他流水线返回 403；过期/吊销令牌返回 401 且错误码区分。
- [ ] 同一 `Idempotency-Key` 重复 POST 两次只产生一个 run。
- [ ] SSE 断线后带 `Last-Event-ID` 重连不丢行、不重复行；run 结束收到 `end` 事件并关闭连接。
- [ ] 所有写操作出现在审计查询中；`/api/v1/openapi.json` 可访问且与实际路由一致。
- [ ] 超出限流返回 429 且带 `Retry-After`。

**插件市场**

- [ ] 示例插件 `docker-build`：`plugin pack` → 本地 tar.gz 安装 → `uses: docker-build@1.2.0` 在流水线中执行成功并把 `digest` 写入 outputs；通过索引安装路径同样成功。
- [ ] 篡改 tarball 任一字节后安装被 sha256 校验拒绝；伪造/错误签名被拒绝。
- [ ] 安装不兼容 `minToolkitVersion` 的版本被拒绝并提示升级；不支持当前平台的条目在安装前即被识别。
- [ ] 安装时权限清单完整展示，未确认不落盘；`plugins.lock.yaml` 记录哈希，手动篡改已安装文件后执行被拒绝。
- [ ] 插件死循环被 step 超时强杀并标失败；插件未发 `result` 退出标失败；取消信号送达后 5 秒内退出。
- [ ] 流水线编辑器输入 `uses:` 能补全已安装插件；未安装插件给出安装提示。
- [ ] 被索引标记 `revoked` 的版本默认无法安装、无法执行。

---

## 附：三项功能的依赖与实施顺序

```
引擎（Stage/Step/表达式）──► 多技术栈构建（build@1 + 插件）
        │
        ├──► 入站 Webhook（依赖引擎运行 create + git-checkout 步骤）
        │
        └──► REST API（依赖引擎 Run 模型 + 令牌/鉴权）
                     │
                     └──► 插件市场（API 的 install 端点 + 步骤注册表扩展点）
```

建议实施顺序：**多技术栈构建 → 入站 Webhook → REST API → 插件市场**。前三项完成后即可覆盖「push 自动构建 + 部署 + 外部 CI 调用」的 Jenkins 核心替代场景；插件市场放在最后，因为它依赖步骤注册表与 API 的稳定接口。