# 任务计划：通知 / 多技术栈构建 / Windows 服务模式 / 插件市场

> 依据：`docs/func-design-scope4.md`
> 分支：`dev`（不直接改 `main`；每个任务完成并自测后提交一次）
> 开发顺序硬约束：**每个模块先完成 UI 设计（更新 `docs/ui-design.md` 对应章节 + 线框/状态图）并通过 UI 走查截图，再写业务逻辑与存储**。
> 状态：`[x]` 已完成 ｜ `[~]` 进行中 ｜ `[ ]` 待开始

---

## 0. 工程约束与完成定义（DoD）

每个任务完成的判定标准：

1. `go vet ./...` 通过；
2. `go test ./...` 通过（新增逻辑带单测；UI 相关跑 `TestScreens` 截图无回归/符合设计）；
3. `gofmt -l ./internal ./cmd` 无输出；
4. 涉及 UI 的任务：更新 `docs/ui-design.md` 对应章节，并在 `internal/ui/screens_test.go` 增加截图用例；
5. 在 `dev` 分支提交，提交信息格式：`feat(<模块>): <任务简述>`，正文引用任务编号（如 `T-N-03`）。

分支约定：先在 `dev` 上以若干小提交推进，阶段性自测通过后再考虑合并 `main`。

---

## 1. 阶段总览

| 阶段 | 模块 | 前置 | 主要产出 |
|---|---|---|---|
| P0 | UI 设计 | 无 | `docs/ui-design.md`（四模块页面/组件/状态/文案）+ 截图用例规划 |
| P1 | 构建后通知 | P0 | 渠道管理、4 种出站发送、系统通知、规则模板、发送记录、异步重试 |
| P2 | 多技术栈构建 | P0 | Gradle/Go/NPM/Python 插件、工具链设置、动态构建表单、识别向导 |
| P3 | Windows 服务模式 | P0（依赖 headless 重构） | `dtk service`、服务生命周期、数据迁移、升级替换、GUI 服务卡片、托盘 |
| P4 | 插件市场 | P0、P1（通知可选） | 插件协议与宿主运行时、索引/安装/校验、插件页、开发工具 |

依赖说明：P2 的 `build@1` 步骤与 P4 插件运行时共用“步骤执行器注册表”，在 P2 中先落 `steps.Registry` 雏形，P4 再扩展外部插件。

---

## 2. 任务清单

### P0 UI 设计（先于一切编码）

- [x] **T-UI-01** 输出 `docs/ui-design.md`：信息架构、四个模块的页面线框、组件选型（沿用 `theme.go` 令牌与 `appBtn/chip/formCol/sectionTitle/emptyState` 等辅助）、全部交互状态与文案、空/错/加载态、截图用例清单。
- [x] **T-UI-02** 确定导航与页面归属：顶部导航由 3 个页签扩为 4 个（部署配置 / 主机管理 / 插件 / 设置）；通知中心归属设置页；配置详情页签由 4 个扩为 5 个（+通知）。
- [x] **T-UI-03** 现有 14 组 UI 截图基线归档（`build/ui-preview` 下已有，`TestScreens` 可复现）。

> UI 设计文档是后续每个模块编码的输入；任何新增页面/弹窗/状态需先回写 `docs/ui-design.md` 再实现。

### P1 构建后通知

- [x] **T-N-01** 数据层：`notify_channels` / `notify_rules` / `notify_logs` 表 + `model.NotifyChannel` 等类型 + store CRUD（URL/secret AES-GCM 加密、掩码展示）。
- [x] **T-N-02** 出站发送器：`internal/notify` 支持 dingtalk（加签）/ wecom / feishu（加签）/ webhook（可选 HMAC 头），统一解析业务码并返回可读错误。
- [x] **T-N-03** 设置页「通知渠道」卡片 UI：列表、新增/编辑内联表单、类型校验、删除二次确认、启用开关、发送测试。
- [x] **T-N-04** 异步通知队列：持久化 pending、worker、指数退避重试（1s/3s/10s，最多 3 次重试）、仅网络/超时/5xx/429 重试、同 (run, channel, event) 去重；重启恢复 pending/retrying。
- [x] **T-N-05** 通知规则与模板：默认「失败必发 + 成功可选」规则、应用内配置详情「通知」页签、内置 Markdown 模板与变量、失败摘要（最后 10 行日志）。
- [x] **T-N-06** 接入流水线结束事件（`finalizeRun`）：生成事件对象 → 匹配规则 → 渲染 → 入队；旧 `hook_url` 自动迁移为 webhook 渠道 + 规则。
- [x] **T-N-07** 通知记录 UI：设置页「发送记录」列表（最近 100 条、状态筛选、失败原因、重发）。
- [x] **T-N-08** 系统通知补齐：`notify_mode` 扩展 `toast`（WinRT Toast，失败回退 popup）；设置页分段控件加入「系统 Toast」。
- [x] **T-N-09**（P1）静默时段、限流队列（同渠道 20 条/分钟）、超长截断（Iter 7：`notify/quiet.go` 静默窗口解析/到期合并、`notify/ratelimit.go` 令牌桶排队、`send.go` 按渠道字节上限截断；设置页「发送策略」卡片 + 通知记录「已暂缓」状态）。
- [x] **T-N-10**（P2）接收能力：IM 卡片回调（取消运行/重新部署/打开日志页）、通用入站通知接口（Iter 8：`internal/inbound` 本机回环监听 + 验签/时间戳窗口 + 一次性 action token 白名单动作；设置页「入站回调」卡片与通知记录「入站通知」展示）。

### P2 多技术栈构建

- [x] **T-B-01**（UI 先行）更新 `ui-design.md` 构建表单章节；配置详情页构建类型下拉 + 按类型动态表单（Gradle / Go / NPM / Python），新增截图用例。
- [x] **T-B-02** 扩展 `build.Plugin` 接口：`ConfigSchema / Toolchains / CacheDirs / Env / CacheKeyFiles`；公共命令执行层（wrapper 解析、Windows .cmd、进程树取消、超时、环境注入）。
- [x] **T-B-03** Gradle 插件：wrapper/系统 gradle、tasks、skip-tests、parallel、max-workers、offline、no-daemon、configuration-cache、heap、project-dir。
- [x] **T-B-04** Go 插件：packages、output、ldflags、flags、env（交叉编译）、run-tests、mod-mode、auto-toolchain、版本预检。
- [x] **T-B-05** NPM 插件：pm 自动识别、install-cmd、run、test-script、workspace、registry、args、缓存；Windows .cmd 兼容。
- [x] **T-B-06** Python 插件：解释器解析、auto-venv、pip/uv/poetry、requirements、build-cmd、test-cmd、缓存。
- [x] **T-B-07** 设置页「工具链」分组：gradle/go/node/python 路径 + 检测按钮（显示版本），保存到 settings。
- [x] **T-B-08** 项目识别 `build.Detect(dir)` + 产物 glob 建议 + 新建配置自动预填；`dtk build detect` CLI（如已有 CLI 骨架）。
- [x] **T-B-09** 失败摘要（退出码 + 最后 50 行）、日志行截断、单测覆盖四插件参数拼装 + 执行冒烟。

### P3 Windows 服务模式

- [x] **T-S-01**（UI 先行）更新 `ui-design.md` 服务卡片章节；设置页「后台服务」卡片（未安装/已停止/运行中/异常状态、按钮组、确认弹窗、托盘开关），截图用例覆盖各状态。
- [x] **T-S-02** 启动逻辑重构：`cmd/toolkit/main.go` 初始化拆到 `internal/appinit`（headless，不依赖 MyGo UI/事件通道）；`cmd/dtk` 控制台二进制骨架（`service`/`run` 子命令）。
- [x] **T-S-03** `internal/winservice`：状态查询、安装（CreateService + 延迟启动 + 故障恢复 5s/30s/60s + 事件日志源）、卸载、启停、`status --json`。
- [x] **T-S-04** 服务入口：`svc.Run` ServiceMain、优雅停机 30s、`service.ready`、`instance.lock` 单实例互斥、关键事件写 Windows 事件日志。
- [x] **T-S-05** 数据目录与迁移：`C:\ProgramData\DeployToolkit`、`config.yaml`、`--migrate` 复制（db/master.key/known_hosts/logs）、目录 ACL。
- [x] **T-S-06** GUI 服务卡片接线：检测服务状态、UAC 提权执行 `dtk service ...`、运行中横幅提示与服务互斥降级。
- [x] **T-S-07** 服务模式降级：系统通知跳过；升级替换 `pending-update` 流程。
- [x] **T-S-08**（P1）托盘模式：关窗最小化托盘、托盘菜单、退出确认（Iter 6：`internal/ui/tray.go` + `tray_ui.go`，设置 `close_action` / `scheduler_paused`，`SetSchedulerPausedCmd` 全局暂停）。

### P4 插件市场

- [x] **T-P-01**（UI 先行）更新 `ui-design.md` 插件页章节；顶部导航新增「插件」页签（搜索、tier 筛选、已安装区、市场列表、详情弹窗、安装确认弹窗、空/错状态），截图用例。
- [x] **T-P-02** `plugin.yaml` 清单解析与校验（命名/版本/entrypoint/inputs/permissions/保留字）+ 打包/解包安全校验。
- [x] **T-P-03** 宿主运行时：`uses: name@ver` 解析、lockfile 复核、stdio NDJSON JSON-RPC 协议（initialize/run/log/cancel/result）、超时强杀、日志脱敏。
- [x] **T-P-04** 索引与安装：索引拉取+缓存（ETag/304，失败回退缓存）、search/info/install/upgrade/rollback/remove、sha256/签名校验、revoked 处理。
- [x] **T-P-05** 插件页接线（`plugins` 表、索引缓存）+ 流水线插件步骤执行与未安装提示。
- [x] **T-P-06** CLI：`dtk plugin init/dev/pack/publish/update-index/search/info/install/list/upgrade/remove/enable/disable/rollback`。
- [x] **T-P-07** 示例插件 `docker-build` 与端到端验收。
- [x] **T-P-08**（P2）`notifier` 插件接入通知渠道（Iter 9；容器运行时已在 Iter 10 按「插件只从官方下载」的决策撤除，恢复仅 `stdio-jsonrpc`）。

---

## 3. 迭代节奏

| 迭代 | 内容 | 验收 |
|---|---|---|
| Iter 1（已完成） | P0 UI 设计 + P1 通知：T-N-01/02/03 | `go vet/test` 通过；设置页可见通知渠道卡片，可新增/编辑/删除/发送测试到钉钉/企微/飞书/通用 Webhook；截图走查通过 |
| Iter 2（已完成） | T-N-04~08 | 部署结束按规则推送到 IM；失败带摘要；发送记录可查可重发；旧 hook_url 迁移；系统 Toast 可用 |
| Iter 3（已完成） | P2 构建：T-B-01~09 | 四种项目可识别、可构建、可取消；配置页动态表单截图通过 |
| Iter 4（已完成） | P3 服务：T-S-01~07 | 服务卡片/弹窗/横幅截图走查通过；`dtk service status --json` 可用；appinit/winservice/instance/updater/cli 单测通过；后台服务命令通过 UAC 提权执行 |
| Iter 5（已完成） | P4 插件市场：T-P-01~07 | 示例插件 `docker-build` 可编译打包，本地包/索引安装、升级/回滚/卸载、运行时 stdio JSON-RPC 端到端与 CLI 全流程单测通过；iter5 截图（9 用例浅/深）走查通过 |
| Iter 6（已完成） | P1 托盘与退出：T-S-08 | 设置页「关闭窗口行为」卡片、退出确认/立即执行全部弹窗截图（浅/深）走查通过；`tray_test`（菜单/ToolTip/图标/关闭策略/暂停持久化/立即执行跳过运行中/退出确认）与 `scheduler_test`（暂停跳过、恢复触发、Reload 保持）通过 |
| Iter 7（已完成） | P1 通知增强：T-N-09 | 设置页「发送策略」卡片（正常/错误态）与通知记录「已暂缓」截图走查通过；`notify` 单测覆盖静默窗口解析（跨午夜/边界/非法）、暂缓+到期合并、去重、令牌桶排队、渠道截断字节上限；`notify_policy_ui_test` 覆盖保存/校验/规范化/清空 |
| Iter 8（已完成） | P2 接收能力：T-N-10 | 设置页「入站回调」卡片（启用/错误/未启用态）与通知记录「入站通知」截图走查通过；`inbound` 单测覆盖 HMAC 验签/时间戳窗口/参数校验、action token 一次性/过期/有效期上限/白名单、cancel_run→`StopRun`、redeploy→重新触发原配置、view_log→日志路径+`OpenRunLog`、Reload 启停与切端口；`inbound_ui_test` 覆盖懒加载/校验/保存/密钥生成与折叠/状态文案/事件接线 |
| Iter 9（已完成） | P2 扩展：T-P-08 | 通知渠道插件列表与表单（浅/深）走查通过；`notify` 单测覆盖 plugin 渠道 inputs 合并（JSON/URL/secret/title/text/message/format/at_all）、非法参数与未注入发送器错误、Dispatcher 路由；`notify_plugin_ui_test` 覆盖选项过滤、表单校验与保存、测试发送执行器（容器运行时部分已在 Iter 10 撤除） |
| Iter 10（已完成） | 插件来源收紧 + 移除容器运行时 | 插件页工具条仅保留搜索 +「仅官方签名插件」chip + 刷新索引，仅展示 official 插件；后端 `PlanInstall` 拒绝本地包与非官方 tier，官方插件缺签名/验签失败拒绝，索引固定官方地址（忽略 `plugin_registry` / `DTK_PLUGIN_REGISTRY` / `--registry`）；`dtk plugin install` 移除 `--local`；`official_policy_test` 覆盖；`plugins-page` / `plugins-install-confirm` 截图走查通过 |
### Iter 11：三项闭环缺口（已完成）

- [x] **T-C-01** 官方插件发布闭环：`internal/plugin/official.go` 内置官方 ed25519 公钥（keyId `official`，可用 `DTK_PLUGIN_OFFICIAL_PUBKEY` 覆盖）；`internal/plugin/sign.go` 支持私钥解析/签名；`dtk plugin publish` 增加 `--sign-key` / `--sig-key-id`，official 级无密钥或私钥与内置公钥不匹配时拒绝；官方索引改为真实仓库 raw 地址并带 jsDelivr / GitHub API 回退；仓库新增已签名 `plugins/index.json` 与 `plugins/packages/docker-build-1.2.0.tar.gz`；`official_release_test` 校验内置公钥、索引/包 sha256 与官方签名，`publish_sign_test` 覆盖未签名拒绝/密钥不匹配拒绝/签名写入可验签。
- [x] **T-C-02** 通知闭环：`internal/notify/action.go` / `receipt.go` 定义渠道按钮、动作请求与发送回执；钉钉 `actionCard`（≤5 按钮）/飞书 `interactive` 按钮（≤6）在运行事件通知中附带按钮；`internal/backend/notify_actions.go` 生成 24h 一次性 action token 链接（取消运行/重新部署/查看日志）；入站回调 `/callbacks/im/{channel_id}` 支持 GET 返回中文 HTML 结果页、POST 返回 JSON；`notify_logs` 新增 `http_status` / `response_summary` / `duration_ms`（含旧库 ALTER、重试清零、响应摘要脱敏截断），通知记录 UI 展示 `HTTP n · nms` chip 与响应摘要行；入站设置新增 `inbound_public_url` 与 UI 对外地址输入行/校验。`actions_receipt_test` / `get_action_test` / `notify_actions_test` / `inbound_ui_test` 覆盖。
- [x] **T-C-03** CLI 补齐：`dtk notify channels|rules|logs|test`（`internal/cli/notify.go`，渠道增删改查/启停/测试、规则设置、记录查询、全部或指定渠道测试发送）；`dtk build detect|toolchains`（`internal/cli/build.go`，项目识别输出 JSON 候选，工具链按已保存路径探测输出版本/错误）；`notify_build_test` 覆盖。
- [x] **T-C-04** 文档与截图：`docs/ui-design.md` 更新入站对外地址、通知回执/按钮、Iter 11 截图用例与 6.8 节；Iter 11 截图（`build/ui-preview/iters/iter11-closure/`）浅/深走查通过；相关包测试与 `go vet` 通过后提交 `dev`。

### Iter 12：远程打包机器人（飞书 / 钉钉）+ Git 拉取与切分支（已完成）

- [x] **T-R-01**（UI 先行）`docs/remote-build-bot-design.md` 与 `docs/ui-design.md` 第 10 节定稿（设置页机器人卡片、飞书/钉钉动态表单、指令记录、状态与截图用例；配置详情「Git 拉取与分支」分组）。
- [x] **T-R-02** 数据层：`im_bots` / `im_bot_configs` / `im_command_logs` / `im_event_dedup` 表 + `deploy_configs` Git 字段、`deploy_runs.branch/commit_sha` + model + store 加密/清理 + 单测。
- [x] **T-R-03** Git 拉取与切分支：`internal/gitsync`（fetch、工作区脏检查、未分叉保护、HEAD SHA、超时、脱敏、项目目录锁）+ 标准部署流水线前置步骤（`StartDeployWithOptions`）+ 配置详情 Git 分组 UI 与校验 + 单测。
- [x] **T-R-04** `internal/remotebot` 核心：Manager、指令解析（含分支参数与保留词/分支校验）、权限/限流/去重、触发（传入 Branch/Trigger）、完成后回复、指令记录。
- [x] **T-R-05** 飞书适配器：企业自建应用长连接收 `im.message.receive_v1`、回复卡片发送、测试连接与单测。
- [x] **T-R-06** 钉钉适配器：企业内部机器人 Stream 模式收发、sessionWebhook 回复（失败降级开放平台）、测试连接与单测。
- [x] **T-R-07** UI 接线：`internal/ui/remotebot_ui.go`（机器人列表/表单 + 指令记录）、`internal/ui/detail_git_ui.go`、状态与重载事件、服务模式只读与状态联动；配置表单/详情 Git 字段校验保存。
- [x] **T-R-08** Iter 12 截图走查（`build/ui-preview/iters/iter12-remotebot/`，10 组浅/深共 20 张）、`remotebot_ui_test` 补齐、文档更新（`ui-design.md` 10.8 实现说明、`remote-build-bot-design.md` 状态）、测试与 dev 提交。

> Iter 12 实现记录（2026-12-21）：依赖加入 `larksuite/oapi-sdk-go/v3 v3.14.0` 与 `open-dingtalk/dingtalk-stream-sdk-go v0.9.1`；飞书/钉钉真实凭据联调属手工验收项（自动化测试均为 mock/httptest）。

### Iter 12.1：远程指令 P1 与体验补强（已完成）

- [x] **T-R-09** P1 远程指令：`取消 <配置或别名>`（中止运行中任务，不受用户 10 秒限流）、`日志 <配置或别名>`（最近一次运行日志尾部 20 行，脱敏/截断）、`重新打包 <配置或别名> [分支]`（复用打包流程，指令记录 `command=rebuild`）；帮助文案、解析校验与 Manager 单测（`p1_test.go`）。
- [x] **T-R-10** 运行历史卡片与部署过程日志页展示 `分支：<branch> · 提交：<短SHA>`；新增 Iter 12 截图用例 `detail-history-git`（浅/深）；`buildOnly` 快捷打包路径接入 Git 同步与项目目录锁；`gitsync` 增加 `.git/index.lock` 预检与失败 stderr 末尾摘要；清理 `UpdateIMCommandLog` 占位参数。
- [x] **T-R-11** UI 细节：机器人表单 Secret 密文输入与眼睛显隐；`ReloadRemoteBotsCmd` 增加 `Reconnect` 语义——列表「测试」只测试不重载其他机器人，保存并测试/重试连接只重连该机器人；补充 UI 单测；文档同步并提交 dev。

> Iter 12.1 遗留（P1，未纳入）：`dtk bot` CLI。

### Iter 12.2：远程机器人遗留补齐（已完成，2026-12-21）

- [x] **T-R-12** 飞书结果卡片快捷按钮与长连接回调：`ReplyMessage.Actions` 渲染为飞书卡片 `action` 按钮（`[查看日志]` / `[重新打包]`），经飞书 WebSocket 长连接订阅 `card.action.trigger` 接收 `card.action.trigger` 回调，无需公网 IP/对外地址；Manager 在 3 秒内返回 toast，异步发送日志/触发重新打包并写指令记录（`command=logs` / `rebuild`），无权限/配置已删除/未知动作返回错误 toast。钉钉本期不支持，已在 `provider.go`/`provider_dingtalk.go` 注释写明原因与后续方案，发送结果卡片时忽略按钮。
- [x] **T-R-13** 重启恢复：`Store.ListPendingIMCommandLogs` + `Manager.recoverPendingLogs`，应用启动后扫描仍为 `accepted` 的指令记录——运行中或丢失的标记 `interrupted`（运行中的跑批尽力结束为失败），已结束的按 run 状态补全 `completed_ok/completed_fail/cancelled` 并补发结果；机器人表单对已删除配置的授权行标记「配置已删除」，列表副标题显示「含 N 个已删除配置」且不计入可触发配置数，取消勾选保存即清理。
- [x] **T-R-14** CLI 补齐：新增 `dtk bot list|enable|disable|test|logs`（支持 `--json` / `--data-dir` / `--status` / `--bot` / `--limit`）；`dtk build detect` 输出 `git` 字段（`isRepo` / `root` / `branch` / `commit`，非仓库或未安装 git 不报错）。
- [x] **T-R-15** 测试与文档：`iter122_test.go`（飞书卡片 JSON/按钮值归一化、Manager 卡片动作与权限、重启恢复）、`cli/bot_test.go`、`remotebot_ui_test.go` 已删除配置标记；`docs/ui-design.md` 10.8、`docs/remote-build-bot-design.md` 状态同步；显式包列表 `gofmt/vet/test` 通过后提交 `dev`。

> 手工验收项：飞书开放平台「事件与回调 → 回调配置」选择「使用长连接接收回调」并订阅 `card.action.trigger`，使用真实应用凭据点击结果卡片按钮验证；钉钉仍使用文字指令。

### Iter 13：设置页信息架构改版（已完成，2026-12-21）

- [x] **T-SET-01**（UI 先行）`docs/ui-design.md` 第 11 章定稿：设置页 14 张卡片按功能域拆为顶部 4 个下划线页签（通用与构建 / 通知 / 集成与远程 / 服务与维护）；远程机器人新增/编辑表单改为模态弹窗 + 内部滚动 + 可触发配置筛选；明确跨页跳转定位与 Iter 13 截图用例。
- [x] **T-SET-02** 实现：`internal/ui/settings.go` 四页签渲染（固定头部 `settings-head` + `ui.TabsBase(\"settings-tabs\")` + 滚动内容区 `settings-scroll`，基础设置抽为 `settingsBaseForm`）；`internal/ui/detail_notify.go` 与 `internal/ui/service_ui.go` 跨页跳转定位对应页签；`internal/ui/remotebot_ui.go` 移除内联表单，新增 `remoteBotModal`（`ui.Modal`、面板 780 宽、`rbot-modal-scroll` 高度 560、`TrackScroll` 复位）、配置筛选（`rbot-cfg-filter` / `rbot-cfg-count` / `rbot-cfg-no-match`）；`internal/ui/app.go` 新增 `settingsTab`、`remoteBotCfgFilter`、`remoteBotModalScroll`。
- [x] **T-SET-03** 测试与文档：`remotebot_ui_test.go` 新增 `TestSettingsTabsAndRemoteBotModalFilter`（四页签切换、弹窗渲染、筛选无匹配/按名称过滤、关闭复位）；`interactions_test.go` 适配通知页签定位；`screens_test.go` 适配既有设置整页用例并新增 Iter 13 截图用例（4 页签、筛选弹窗、空状态、3 个机器人表单弹窗形态）；iter13 截图浅/深走查通过；显式包列表 `gofmt/vet/test` 通过后提交 `dev`。

> Iter 13 截图：`build/ui-preview/iters/iter13-settings/`（`settings-tab-general|notify|integrations|service`、`settings-rbot-modal-config-filter`、`settings-tab-notify-empty`、`settings-tab-integrations-empty`、`settings-remote-bot-form-feishu|dingtalk`、`settings-remote-bot-error` 等浅/深各一张，目录被 gitignore）。

> Iter 13.1 修复（2026-12-21）：「安装后台服务」失败提示「未找到 dtk.exe」——`internal/backend/service.go` 的 `findDtkExe` 改为 `findServiceExe`，直接提权当前 GUI 可执行文件执行 `service <action>`（`cmd/toolkit` 已内置 service/run 路由），不再依赖同目录 `dtk.exe`；`package.ps1` 同步构建并收集 `dtk.exe` 与 `deploy-toolkit-go.exe` 两个产物到发布目录与 zip；新增 `internal/backend/service_test.go`，重新打包 `dist/deploy-toolkit-go-v0.1.0-windows-x64.zip`。

> Iter 13.2 布局微调（2026-12-21）：`docs/ui-design.md` 11.5；「基础设置」只保留执行超时 / 日志保留 / 远程执行选项；Maven 路径、JAVA_HOME、守护进程堆上限、构建后停守护进程迁入「工具链」卡片；`toolchain_ui.go` 增加 Maven/JAVA_HOME 行与检测按钮（保留 `in-maven` / `in-java` / `in-heap` / `cb-stop-daemon` 键）；`internal/build/toolchain.go` 新增 `ResolveJava` 与 `ProbeToolchain("java")`；截图 `build/ui-preview/iters/iter13.2-settings/` 走查通过。

> Iter 13.3 设置页「外网回调（高级）」（2026-12-21）：`docs/ui-design.md` 11.6；原「入站回调」卡片改名「外网回调（高级）」，头部新增「显示配置」开关（`inbound-visible-sw`），默认收起，设置键 `inbound_ui_show` 持久化；未设置时若已启用监听或已配置密钥则自动展开兼容既有用户；开关仅控制 UI 展示，不改变监听配置与后台状态；收起且监听中时头部显示「监听中」chip。新增 `TestInboundVisibilityDefaultAndPersist`，截图新增 `settings-tab-integrations-inbound-open`（浅/深），既有入站回调截图强制展开；截图目录 `build/ui-preview/iters/iter13.3-settings/` 走查通过。