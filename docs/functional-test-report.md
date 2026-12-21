# deploy-toolkit-go 功能测试报告

- 执行时间：2026-12-21
- 代码版本：`dev` 分支，执行时 HEAD `6bb71e7`（早期盘点基线 `aa26058`）
- 测试环境：Windows 本地 PC（非管理员）、PowerShell 7.6.4、Go 1.27.x（`GOROOT=D:\code_de\go`）、Java 1.8.0_341 + mvnd 1.0.3、Node/npm、Python 3.13、Git；本机未安装独立 Gradle
- 数据安全：所有运行类测试均使用 `%TEMP%` 下独立 `--data-dir` / `t.TempDir()`，**未读写用户真实数据目录** `C:\Users\18186\.deploy-toolkit-rs`；未执行管理员服务安装与系统级变更

## 一、结论摘要

| 指标 | 结果 |
|---|---:|
| 任务清单总数 | 71 |
| 通过 | **69** |
| 失败 | **0** |
| 阻塞 / 未执行 | **2**（FT-7-06 管理员真实服务、FT-8-05 人工 GUI 冒烟） |
| 新增 Go 功能测试函数 | 33（`internal/functest`） |
| CLI 黑盒脚本 | **17/17 通过** |
| `go test ./...` | **全部包通过**（含既有单测与 UI 测试） |
| `go vet ./...` | 退出码 0 |
| UI 截图 | 143 张全部渲染；基线 `build/shots-v23` 43 个文件名零缺失，41 张尺寸一致，仅 `settings-full` 因新增设置分区预期变高 |

**最终版本未发现功能缺陷。** 两项未执行项均为环境/人工限制，其核心逻辑已分别由 `internal/winservice`、`internal/svcdir`、`internal/appinit`、`internal/updater` 单元测试和 UI 自动化（截图 + 7 组交互测试）覆盖。

## 二、测试资产

| 资产 | 路径 | 说明 |
|---|---|---|
| 功能测试任务清单 | `docs/functional-test-tasks.md` | 71 项，状态与汇总已回填 |
| Go 功能测试包 | `internal/functest/` | `helpers_test.go`、`core_test.go`（FT-5）、`notify_test.go`（FT-4）、`build_test.go`（FT-3）、`pipeline_test.go`（FT-6） |
| CLI 黑盒脚本 | `tools/functest/run-cli-tests.ps1` | 自建 fixtures、捕获退出码/输出/文件副作用，输出 `cli-results.json` |
| Ctrl+C 辅助程序 | `tools/functest/ctrlc/` | 新控制台 + `GenerateConsoleCtrlEvent` 验证优雅停机 |
| CLI 实测结果 | `docs/functional-test-cli-results.json` | 最近一次 17/17 原始结果 |

## 三、分组结果与证据

### FT-1 基础构建与启动（7/7）

- `go vet ./...` 退出码 0；`go build ./...`、`cmd/dtk`、`cmd/toolkit` 构建成功（CLI 脚本 FT-1-03）。
- `dtk run --data-dir <tmp>` 实测生成 `.master.key`（32B）、`deploy-toolkit-rs.db`、`logs/dtk.log`、`logs/runs/`、`instance.lock`、`service.ready`（含 pid/version/started_at/data_dir）。
- 第二实例退出码 1 并提示占用 PID；Ctrl+C 后退出码 0，`service.ready`/`instance.lock` 被删除，日志含「开始优雅停机」「后台服务已停止」。
- FT-1-07 由 `internal/appinit` 测试覆盖（3.88s 通过）。

### FT-2 CLI（14/14）

黑盒脚本 17 个断言中覆盖 FT-2-01～FT-2-13，全部通过：帮助与退出码 2、Maven/Gradle/NPM(pnpm/yarn/npm)/Go/Python 识别、多候选与 3 层深度/跳过 `node_modules·dist·target`/不存在与空目录输出 `[]`、`service status` 文本与 `--json`（`state=not_installed`、默认 `data_dir=C:\ProgramData\DeployToolkit`、`ready=false`）、`service logs`、非管理员服务控制统一退出码 5 且无服务/目录副作用、`apply-pending` 参数校验与空目录提示。FT-2-14 由 `internal/winservice`、`internal/cli` 单测覆盖。

### FT-3 多技术栈构建（10/10）

- 真实构建（`internal/functest/build_test.go`）：
  - Go：零依赖 module 构建出非空 `.exe`，日志含 `[BUILD]` 命令行；
  - NPM：零依赖样例执行 `npm run build` 产出 `dist/index.js`（安装步骤用 `--version` 占位以避免网络）；
  - Python：关闭自动 venv，`build.py` 产出 `dist/app.txt`，日志含解释器版本。
- 取消/超时：`RunTool` 长进程在取消与超时后均在数秒内返回，错误文案分别含「中止」「超时」。
- 工具链探测：go/node/python 版本探测、未知类型报错、`CheckMinVersion` 当前/最低版本提示均验证。
- Gradle 缺失时错误文案引导「设置 → 工具链」；Maven 本机真实打包冒烟通过（Java 8 + mvnd，最小工程产出 `smoke-1.0.0.jar`）。
- 表单 schema、`ApplyDetection`、参数拼装、失败摘要/超长行截断、`mergeEnv`/`CommonEnv`/超时解析由 `internal/build` 既有测试覆盖（19.55s 通过）。

### FT-4 构建后通知（12/12）

`notify_test.go` 10 个测试函数覆盖：渠道加密存储/脱敏/留空保留/清除/幂等删除；钉钉（毫秒时间戳 + HMAC 加签并 QueryEscape）、企业微信、飞书（秒级 HMAC 与卡片）、Webhook（`X-DTK-*` 头与 body HMAC）出站 payload；4xx/业务码/429/5xx/网络错误的可重试分类；Dispatcher 500 重试第 2 次成功（`attempts=2`）与业务码不重试；规则优先级、配置级覆盖、渠道过滤、停用跳过、去重；pending 恢复与手动重发；内置/自定义模板与日志尾部截断。FT-4-11 由 `internal/store` 的 `TestMigrateLegacyHookURLs` 覆盖；FT-4-12 由流水线失败用例 `TestFT6_04` 联动验证（失败通知记录成功落库且请求体含失败命令）。

### FT-5 核心数据模块（9/9）

`core_test.go` 8 个测试函数覆盖：主机/配置/产物品目/目标/日志源/计划 CRUD、重启持久化与外键级联删除；凭据加密、DB 无明文、随机 IV、错误密钥；运行记录生命周期；设置与命令库；产物三级匹配与无匹配诊断；`deploy.yaml` v3/旧格式/校验/导出回环；主机/配置/命令导入导出；6 段 cron 调度触发/禁用/Reload。FT-5-09 日志滚动由 `internal/logging` 测试覆盖。

### FT-6 部署流水线与 SSH（8/8）

`pipeline_test.go` 基于进程内 SSH 服务器（密码认证 + exec + SFTP 子系统）真实走连接池与 TOFU：

1. 正确/错误密码认证、known_hosts 落盘；主机密钥变更拒绝由 `internal/ssh` 的 `TestTofuKnownHostsCompat` 覆盖。
2. SFTP 单文件上传内容一致、列目录、**目录上传保留子目录相对路径**。
3. 完整链路：BEFORE 本地命令 → 跳过构建 → 产物解析 → SFTP 上传 → AFTER 命令 → HEALTH，run=success 且日志含各阶段。
4. HEALTH 非零退出：run=fail、日志含「健康检查失败」，并触发失败通知。
5. 备份：旧文件被 `mv` 为 `.bak`（旧内容保留），新内容上传到正式路径。
6. 仅上传不执行 AFTER/HEALTH；仅重启执行条目命令；长任务 Stop/执行超时后进入终态。
7. 空条目/仅重启无命令等入口校验返回明确错误。
8. `backend` 命令循环：`StopDeployCmd`、不存在配置的 `StartDeployCmd` 均以 Toast 事件回传且不阻塞。

### FT-7 Windows 服务模式（5/6，1 阻塞）

- FT-7-01/03/04/05：`internal/winservice`、`internal/svcdir`、`internal/appinit`（含 `MigrateFrom`）、`internal/updater` 测试全部通过。
- FT-7-02：非管理员 `install/start/stop/restart/set-start/uninstall` 实测退出码 5，无服务与 `C:\ProgramData\DeployToolkit` 副作用。
- **FT-7-06 `[-]`**：真实 SCM 注册/启停/故障恢复/卸载需管理员权限，当前会话非管理员且不应改动系统服务，未执行；建议发版前在管理员 PowerShell 与服务卡片各做一次实机验证。

### FT-8 UI 与交互（4/5，1 阻塞）

- `DTK_SCREENSHOT_DIR` 渲染 **143 张**浅/深色截图，覆盖首页、主机、详情各 Tab、结果弹窗、通知渠道/记录/策略、构建动态表单、工具链、服务卡片四态、插件市场等。
- 与 `build/shots-v23` 基线比对：43 个基线文件名全部存在；41 张尺寸一致，`settings-full` 由 1360×1500 增高至 1360×3740，系通知/入站/远程机器人/服务/工具链等新增分区导致的预期变化。未做像素级自动 diff（字体抗锯齿易产生噪声），建议发版前人工过一遍截图。
- 7 组指定交互测试（`TestInteractions`、`TestResultNotification`、`TestLogInteractions`、`TestDetailHeaderAndLogIsolation`、`TestDetailEntryAndTargetDeletes`、`TestLogSourceAndTailCloseIdentity`、`TestHostEditorForm`）全部通过。
- **FT-8-05 `[-]`**：人工 GUI 冒烟未执行（默认双击会使用真实数据目录）；渲染与交互已由上述自动化覆盖，如需实机可使用临时 `--data-dir` 启动后人工确认。

## 四、过程观察与建议（非最终版本缺陷）

1. **并行开发导致的瞬时编译失败已消除**：测试中段工作区曾存在未提交的插件市场改动，`internal/ui/app.go` 引用尚未定义的 `pluginManager/pluginsPage/pluginModals`，导致 `cmd/toolkit` 短暂编译失败；该部分随后续提交（至 `6bb71e7`）完整落地，最终 `go build ./...`、`go vet ./...`、`go test ./...` 均为绿色。建议多人并行开发时在合入前执行一次 `go build ./... && go test ./...`。
2. **SSH/SFTP 为进程内仿真**：远端命令（备份、健康检查、重启）由测试 SSH 服务器按命令特征模拟，未连接真实 Linux。路径映射按 Windows 下 `/C:/...` 规则处理；建议发版前对一台真实 Linux 主机做一次手工部署冒烟（含备份、systemd 重启、健康检查）。
3. **未覆盖的人工/高权限项**：FT-7-06 管理员服务全流程、FT-8-05 真实窗口冒烟，建议在发布检查单中保留。
4. **工具链环境**：本机无独立 Gradle，仅验证了缺失引导文案与参数拼装；Gradle 真实构建需在装有 Gradle 或带 wrapper 的工程上补充验证。Maven 冒烟使用本机已有依赖缓存，未验证全新环境联网拉取。

## 五、复现方式

```powershell
# 每个新 PowerShell 会话先设置 Go 环境
$env:GOROOT="D:\code_de\go"; $env:GOPATH="D:\code\go"
$env:GOPROXY="https://goproxy.cn,direct"
$env:PATH="C:\Program Files\Git\cmd;$env:GOROOT\bin;$env:GOPATH\bin;$env:PATH"

# 1) 静态检查与全量单测
go vet ./...
go test ./... -count=1

# 2) 功能测试包（FT-3/4/5/6）
go test ./internal/functest -count=1 -v

# 3) CLI 黑盒测试（自动构建到临时目录，不触碰真实数据）
pwsh -NoProfile -File tools/functest/run-cli-tests.ps1 -WorkDir "$env:TEMP\dtk-cli-run"

# 4) UI 截图与交互
$env:DTK_SCREENSHOT_DIR="$env:TEMP\dtk-shots"
go test ./internal/ui -run TestScreens -count=1
go test ./internal/ui -run 'TestInteractions|TestResultNotification|TestLogInteractions|TestDetailHeaderAndLogIsolation|TestDetailEntryAndTargetDeletes|TestLogSourceAndTailCloseIdentity|TestHostEditorForm' -count=1
```

CLI 最近一次汇总：**通过 17、失败 0**，明细见 `docs/functional-test-cli-results.json`。
