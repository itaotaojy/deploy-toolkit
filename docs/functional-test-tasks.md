# 功能测试任务列表（Iter 1–4 已实现功能）

> 测试对象：`deploy-toolkit-go`（`dev` 分支；测试执行时 HEAD `6bb71e7`，早期盘点基线为 `aa26058`）
> 测试环境：Windows 本地 PC（非管理员）、Go 1.27.3、PowerShell 7；已装 Java 8 / mvnd / Node / npm / Python(launcher) / Go / Git，未装 Gradle
> 约束：所有测试使用临时数据目录，不读写用户真实数据目录 `~/.deploy-toolkit-rs`，不执行需要管理员权限或修改系统服务的操作
> 状态：`[x]` 通过 ｜ `[!]` 失败 ｜ `[-]` 阻塞/未执行（需管理员或真实 GUI 环境） ｜ `[ ]` 待执行

## 执行方式

- 自动化功能测试：`go test ./internal/functest -v`（新增 `internal/functest` 功能测试包，覆盖存储/加密/产物/导入导出/通知/构建/流水线/调度）
- 现有回归测试：`go vet ./...`、`go test ./...`
- 黑盒 CLI 测试：构建 `cmd/dtk` 后用临时数据目录执行（见 `docs/functional-test-report.md` 附录命令）
- UI 走查：`DTK_SCREENSHOT_DIR=<临时目录> go test ./internal/ui -run TestScreens -v` 并与基线截图比对

---

## FT-1 基础构建与启动

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-1-01 | 静态检查 | `go vet ./...` | 无告警，退出码 0 | [x] |
| FT-1-02 | 全量回归测试 | `go test ./...` | 所有包通过（截图用例未设环境变量时跳过） | [x] |
| FT-1-03 | 二进制构建 | `go build ./...`、构建 `cmd/dtk` 与 `cmd/toolkit` | 均成功产出可执行文件 | [x] |
| FT-1-04 | 无头模式数据目录初始化 | `dtk run --data-dir <tmp>` 启动观察 | 生成 `.master.key`(32B)、`deploy-toolkit-rs.db`、`logs/dtk.log`、`logs/runs/`、`instance.lock`、`service.ready`(含 pid/version/started_at) | [x] |
| FT-1-05 | 单实例互斥 | 同一数据目录在第一个实例存活时启动第二个 `dtk run` | 第二个实例退出码 1，stderr 提示数据目录被占用及占用 PID | [x] |
| FT-1-06 | 优雅停机 | 向 `dtk run` 发送 Ctrl+C | 进程退出码 0，移除 `service.ready` 与 `instance.lock`，`dtk.log` 记录“开始优雅停机/后台服务已停止” | [x] |
| FT-1-07 | 配置文件与迁移 | 由单元测试 `internal/appinit` 覆盖：默认 `config.yaml` 写入/读取/缺省回退、`ApplyFileConfig`、`MigrateFrom` 复制与错误分支 | `go test ./internal/appinit` 通过 | [x] |

## FT-2 CLI（dtk）

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-2-01 | 帮助信息 | `dtk --help` / `dtk help` | 退出码 0，输出 service/run 命令说明 | [x] |
| FT-2-02 | 用法错误退出码 | 无参数、未知命令、`service` 无子命令、未知 service 子命令 | 退出码均为 2，并给出可读提示 | [x] |
| FT-2-03 | 识别 Maven 项目 | `dtk build detect --dir <pom.xml 目录>` | JSON 含 `type=maven`、`marker=pom.xml`、`goal=clean package`、`artifact=target/*.jar` | [x] |
| FT-2-04 | 识别 Gradle 项目 | `--dir <build.gradle + settings.gradle 目录>` | `type=gradle`、`artifact=build/libs/*.jar`、`suggestions._note` 含多模块提示 | [x] |
| FT-2-05 | 识别 NPM 项目 | `--dir <package.json 目录>`，分别放 pnpm/yarn/无锁文件 | `type=npm`，`suggestions.pm` 分别为 pnpm / yarn / npm，`run=build` | [x] |
| FT-2-06 | 识别 Go 项目 | `--dir <go.mod 目录>`，module `example.com/demo/app` | `type=go`，`suggestions.output=bin/app`、`artifact=bin/app` | [x] |
| FT-2-07 | 识别 Python 项目 | `--dir <pyproject.toml + requirements.txt 目录>` | 命中 `pyproject.toml`（优先于 requirements.txt），`artifact=dist/*`；无 build-system 时带提示 | [x] |
| FT-2-08 | 识别边界场景 | 多候选混合目录（3 层子目录、`node_modules`/`dist`/`target` 内含特征文件、第 4 层特征文件）、不存在目录、空目录 | 命中多个全部返回且按层级排序；跳过依赖/产物目录；第 4 层不扫描；不存在/空目录输出 `[]` | [x] |
| FT-2-09 | detect 非法参数 | `dtk build detect --bad` / `--dir` 缺值 | 退出码 2，stderr 提示未知参数 | [x] |
| FT-2-10 | 服务状态查询 | `dtk service status` 与 `--json`（服务未安装） | 文本可读；JSON 含 service/state/start_type/account/pid/version/data_dir/ready/started_at，state=`not_installed`，退出码 0 | [x] |
| FT-2-11 | 服务日志读取 | `dtk service logs --tail 5 --data-dir <空目录>` 与含 `dtk.log` 的目录 | 空目录给出可读错误且不 panic；有日志时输出末尾 N 行 | [x] |
| FT-2-12 | 非管理员服务管理 | 以普通用户执行 `service install / start / stop / restart / set-start auto / uninstall` | 均返回退出码 5 且提示需要管理员权限；系统服务与数据目录无变化 | [x] |
| FT-2-13 | 参数校验与升级 helper | `service uninstall --purge`（缺 `--yes`）；`service apply-pending`（缺 `--data-dir`）；`service apply-pending --data-dir <空目录>` | 前两者退出码 2；无待应用更新时输出提示并退出 0 | [x] |
| FT-2-14 | 服务状态纯函数 | 单测 `internal/winservice` / `internal/cli`：状态/启动类型文案、NormalizeStartType、错误常量区分、JSON 字段 | 单测通过 | [x] |

## FT-3 多技术栈构建

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-3-01 | 构建表单 schema | 单测：默认值、类型校验（int 越界、heap 格式、map 行格式、enum 非法）、JSON 往返 | 校验提示明确，合法值往返一致 | [x] |
| FT-3-02 | 识别结果应用到表单 | 单测 `ApplyDetection`：切换类型重置默认 + 覆盖建议字段 + `_note` 提示 | 表单字段正确、提示文本含 module/多模块说明 | [x] |
| FT-3-03 | Go 插件真实构建 | 样例模块执行 `GoPlugin.Run`（packages=`.`、output=bin/app） | 产出非空可执行文件，日志含版本、命令行、构建耗时、CI/DTK_* 环境变量 | [x] |
| FT-3-04 | NPM 插件真实构建 | 样例 `package.json`（无外部依赖，build 脚本用 node 写文件）执行 `NPMPlugin.Run` | 生成 `dist/index.js`，日志含 Node/包管理器版本与执行命令 | [x] |
| FT-3-05 | Python 插件真实构建 | 样例项目执行 `PythonPlugin.Run`（auto-venv 关闭，build-cmd 为 `python -c ...` 写产物） | 构建成功且产物存在；解释器解析并输出版本 | [x] |
| FT-3-06 | Gradle / Maven 插件 | 单测参数拼装与默认值；本机真实构建 Maven 样例（mvnd 可用时）；Gradle 未安装时验证错误文案 | 参数拼装与单测一致；Maven 冒烟成功或环境受限有明确说明；Gradle 缺失提示指引“设置 → 工具链” | [x] |
| FT-3-07 | 取消与超时强杀 | 单测 `RunTool`：长耗时子进程在取消/超时后快速返回，错误文案区分“已中止/超时”；超长行截断 | 取消 <4s 返回；超时/中止文案正确；超长行截断后继续输出后续行 | [x] |
| FT-3-08 | 工具链探测 | `ProbeToolchain` 探测 go/java/node/python，未知工具报错；`CheckMinVersion` 版本比较 | 返回版本行；未知工具报错；版本不足提示当前/最低版本 | [x] |
| FT-3-09 | 构建失败摘要 | 单测：非零退出返回 exit 码与最后输出行；失败输出行截断 | 错误包含 `exit=3` 与 stderr 内容 | [x] |
| FT-3-10 | 环境变量与超时 | 单测 `mergeEnv`/`CommonEnv`/`RequestFromConfig`：覆盖同名变量、注入 CI/DTK_RUN_ID/DTK_BUILD_TYPE、超时配置解析 | 子进程收到注入变量；父进程环境不被修改 | [x] |

## FT-4 构建后通知

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-4-01 | 渠道加密存储与脱敏 | 保存 4 类渠道（含 URL/secret），检查 `ListNotifyChannels`、`GetNotifyChannelSecret`、DB 文件字节；编辑留空保留原值；`clearSecret` 清除；启用/停用/删除 | 列表仅显示脱敏地址且 `HasSecret=true`；明文 URL/token/secret 不出现在 DB 文件；留空保留、清除生效 | [x] |
| FT-4-02 | 钉钉渠道出站 | 本地 mock HTTP 服务接收 `SendChannel(dingtalk)`：text 与 markdown+atAll+secret | `msgtype`/`text.content` 或 `markdown.title,text` 正确；`at.isAtAll=true`；URL 带 `timestamp` 与 `sign` 且签名可用密钥复算一致 | [x] |
| FT-4-03 | 企业微信出站 | mock HTTP：wecom text（atAll）与 markdown | `msgtype=text` 时 `text.mentioned_list=["@all"]`；markdown 结构正确 | [x] |
| FT-4-04 | 飞书出站 | mock HTTP：feishu text 与 markdown（atAll）+ secret | `msg_type=text/content.text` 或 `interactive/card`；payload 带 `timestamp` 与 `sign`，签名可复算一致 | [x] |
| FT-4-05 | 通用 Webhook 出站 | mock HTTP：webhook + secret | JSON 含 event/title/text/content/msg_format/at_all；`X-DTK-Timestamp` 与 `X-DTK-Signature=sha256=<HMAC(body)>` 可复算一致 | [x] |
| FT-4-06 | 不可重试错误 | mock HTTP 返回 400；钉钉返回 `{"errcode":310000,"errmsg":"sign not match"}`；飞书 `{"code":19021,"msg":"sign match fail"}`；空地址/非 http 地址 | 返回可读 `SendError`，`IsRetryable=false`；业务错误包含业务码 | [x] |
| FT-4-07 | 可重试错误与重试 | mock HTTP 首次 500、第二次 200；另测 429 与连接拒绝 | `IsRetryable=true`；Dispatcher 自动重试后成功，`notify_logs.attempts=2`、status=success | [x] |
| FT-4-08 | 规则优先级与渠道过滤 | 默认规则：仅 run_failed 入队；配置级规则覆盖全局规则；规则禁用不入队；指定渠道仅入队该渠道；空 ChannelIDs 入队全部启用渠道；停用渠道被跳过 | 入队数量与目标渠道符合预期 | [x] |
| FT-4-09 | 去重、重发与重启恢复 | 同 run+channel+event 重复 Notify；手动 `RetryLog`；直接写入 pending 记录后 Start 恢复 | 重复入队为 0；重发后状态成功；pending 记录在 Start 后自动发送 | [x] |
| FT-4-10 | 模板与失败摘要 | `RenderTemplate` 内置成功/失败/跳过/超时模板、自定义 `custom:` 模板、`FormatTail` 截断 | 变量全部替换；失败模板含最近日志；最多 10 行、每行最多 200 字 | [x] |
| FT-4-11 | 旧 hook_url 迁移 | 单测 `TestMigrateLegacyHookURLs`：旧配置 hook_url 迁移为 Webhook 渠道 + 成功/失败规则，hook_url 清空且幂等 | 单测通过 | [x] |
| FT-4-12 | 流水线结束触发通知 | 功能测试：失败部署结束后检查通知记录与模板正文（含失败阶段/主机/日志尾部） | 生成对应 run_failed 通知记录，正文包含失败信息与日志尾 | [x] |

## FT-5 核心数据模块

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-5-01 | 主机/配置/条目 CRUD 与级联删除 | 保存主机、配置、条目+目标、日志源；重启 Store 读回；删除主机/配置后检查关联表 | 数据完整读回；级联删除条目/目标/凭据/日志源/定时任务 | [x] |
| FT-5-02 | 凭据加密 | 设置密码/口令后读取；检查 DB/WAL 原始字节；错误 master key 解密；重复加密密文不同 | 明文可读回；密文随机；DB 文件不含明文；错误密钥解密失败 | [x] |
| FT-5-03 | 运行记录生命周期 | CreateRun → SetRunLogPath → FinishRun(success/fail) → ListRuns/ListRunsByConfig → DeleteRun | 状态/触发方式/摘要/时间/日志路径正确，删除生效 | [x] |
| FT-5-04 | 设置项与保存命令 | `SetSetting`/`GetSetting`/`GetSettingInt64` 默认值；`AddSavedCommand` 去重/排序/删除 | 读写一致，默认值生效，命令去重 | [x] |
| FT-5-05 | 产物匹配 | 精确 glob、多级 `**` 兜底、文件名兜底取最新、无匹配诊断、`FindLatestJarIn` | 返回最新匹配文件；兜底与诊断信息符合设计 | [x] |
| FT-5-06 | `.deploy.yml` 导入导出 | 解析 v3 多条目、旧格式（单/多 host）、错误校验（缺主机/缺 artifact/缺 targets）、`BuildType`/`SkipBuild`/默认值；`ExportYAML` → `Parse` 回环 | 字段与默认值正确；错误信息明确；回环字段一致 | [x] |
| FT-5-07 | 配置/主机/命令迁移导出导入 | `ExportConfigs/ExportHosts/ExportCommands` 导入到新库（先导入主机），及非法 JSON 错误 | 导入摘要计数正确，条目/目标/主机映射完整；非法输入返回错误 | [x] |
| FT-5-08 | 定时调度 | 6 段 cron 注册（每秒触发）→ 回调被调用并更新 `last_run_at`；禁用计划不触发；Reload/Stop 生效 | 回调按计划触发，启停与重载正确 | [x] |
| FT-5-09 | 日志模块 | 单测：按天/大小滚动、日志保留清理、级别热更新 | `go test ./internal/logging` 通过 | [x] |

## FT-6 部署流水线与 SSH

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-6-01 | SSH 连通性与 TOFU | 进程内 SSH 测试服务器：正确密码 `TestHost`、错误密码失败、首次连接写入 known_hosts、主机密钥变更被拒绝 | 成功返回“连接正常”；错误密码报认证失败；known_hosts 记录主机密钥；密钥变化触发校验失败 | [x] |
| FT-6-02 | SFTP 上传与列目录 | 进程内 SSH+SFTP 服务：`UploadFile`（自动建父目录）、`UploadDir`（保留相对路径）、`ListDir`（目录优先排序） | 远端文件内容/大小一致；目录结构正确；列表排序正确 | [x] |
| FT-6-03 | 完整部署链路 | `StartDeploy`（skipBuild）：BEFORE 本地命令 → ARTIFACT → UPLOAD(SFTP) → EXEC(upload-after) → HEALTH | 运行记录 success；主机摘要含成功与耗时；日志文件含各阶段；远端文件存在；通知按规则入队 | [x] |
| FT-6-04 | 部署失败场景 | HEALTH 返回非零退出码 | 运行记录 fail；HostResult/摘要记录失败主机与错误；日志含 `[HEALTH] [ERROR]`；失败通知正文带日志尾 | [x] |
| FT-6-05 | 远端备份 | 已存在同名远端文件 + `Backup=true` 后执行上传 | 执行 `.bak` 备份命令；旧文件被移为 `.bak`，新文件上传成功 | [x] |
| FT-6-06 | 仅上传/仅重启/停止运行 | `StartUpload`、`StartRestart`；运行中调用 `Deps.Stop(runID)` | 上传/重启各自只执行对应阶段；停止后任务尽快失败结束并落库 | [x] |
| FT-6-07 | 无目标错误提示 | 空条目或无目标主机时调用 `StartDeploy` / 后端 `selectEntries` 路径 | 返回明确错误“未关联任何主机/没有可执行的产物品目或目标主机” | [x] |
| FT-6-08 | 后端命令分发 | `backend.New` + `Start`：投递 `StartDeployCmd`、`StopDeployCmd` 等，收集事件通道 | 事件含 DeployStarted/DeployLog/DeployFinished/HostResult，命令不阻塞 | [x] |

## FT-7 Windows 服务模式

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-7-01 | 服务状态/文案纯函数 | 单测 `internal/winservice`：StateText、StartTypeText、NormalizeStartType、错误常量、QueryFullStatus 结构 | 单测通过 | [x] |
| FT-7-02 | 非管理员权限拦截 | `dtk service install/start/stop/restart/set-start/uninstall` | 退出码 5，提示需要管理员权限；不创建服务/目录 | [x] |
| FT-7-03 | 服务数据目录解析 | 单测 `svcdir`/`appinit`：参数 > config.yaml > 默认 `C:\ProgramData\DeployToolkit` | 单测通过 | [x] |
| FT-7-04 | 数据迁移 `--migrate` | 单测：桌面数据复制到服务目录（db/master.key/known_hosts/logs），源目录不修改，已有库跳过，占用/同目录/源不存在错误 | 单测通过 | [x] |
| FT-7-05 | 升级替换流程 | 单测 `internal/updater`：pending-update 生命周期、ReplaceExe 成功/错误 | 单测通过 | [x] |
| FT-7-06 | 服务安装/启停/卸载实机验证 | 需管理员权限在真实系统注册 `DeployToolkit` 服务并执行 SCM 启停、故障恢复策略、GUI 服务卡片操作 | 服务运行/停止/卸载状态与 SCM 一致 | [-] 非管理员环境未执行，需管理员实机验证 |

## FT-8 UI 与交互

| 编号 | 测试项 | 方法 / 步骤 | 预期结果 | 状态 |
|---|---|---|---|---|
| FT-8-01 | 页面截图渲染 | `DTK_SCREENSHOT_DIR=<tmp> go test ./internal/ui -run TestScreens -v` | 渲染成功，产出全部浅色/深色截图（首页/主机/设置/详情/结果/服务卡片等） | [x] |
| FT-8-02 | 截图基线比对 | 与 `build/shots-v23` 或 `build/ui-preview/iters/iter4-service` 对比文件名、尺寸及像素差异 | 无缺失截图；像素差异在可接受范围（字体抗锯齿差异除外） | [x] |
| FT-8-03 | 交互回归测试 | `go test ./internal/ui -run 'TestInteractions|TestResultNotification|TestLogInteractions|TestDetailHeaderAndLogIsolation|TestDetailEntryAndTargetDeletes|TestLogSourceAndTailCloseIdentity|TestHostEditorForm' -v` | 全部通过 | [x] |
| FT-8-04 | 新增模块界面状态 | 检查截图中通知渠道/发送记录、构建类型动态表单、工具链分组、后台服务卡片各状态是否生成 | 对应截图文件存在且尺寸正常 | [x] |
| FT-8-05 | GUI 实机启动冒烟 | 启动 `deploy-toolkit-go.exe` 观察窗口与交互 | 窗口正常显示、页签可切换（受限于会占用真实数据目录，默认不执行） | [-] 未做人工 GUI 冒烟；渲染与交互由 FT-8-01~04 自动化覆盖 |

---

## 汇总

| 分组 | 任务数 | 通过 | 失败 | 阻塞/未执行 |
|---|---:|---:|---:|---:|
| FT-1 基础构建与启动 | 7 | 7 | 0 | 0 |
| FT-2 CLI | 14 | 14 | 0 | 0 |
| FT-3 多技术栈构建 | 10 | 10 | 0 | 0 |
| FT-4 构建后通知 | 12 | 12 | 0 | 0 |
| FT-5 核心数据模块 | 9 | 9 | 0 | 0 |
| FT-6 部署流水线与 SSH | 8 | 8 | 0 | 0 |
| FT-7 Windows 服务模式 | 6 | 5 | 0 | 1 |
| FT-8 UI 与交互 | 5 | 4 | 0 | 1 |
| **合计** | **71** | **69** | **0** | **2** |

> 执行时间：2026-12-21；最终代码版本 `6bb71e7`（dev）。自动化：`go test ./...` 全量通过、`internal/functest` 功能测试包通过、CLI 黑盒脚本 17/17、UI 截图 143 张与 7 组交互测试通过。
> 两项 `[-]` 均为环境/人工限制（FT-7-06 需管理员注册真实服务；FT-8-05 为人工 GUI 冒烟），对应逻辑已由单元测试与 UI 自动化覆盖，非功能失败。

详细执行记录、证据与缺陷清单见 `docs/functional-test-report.md`。