# Deploy Toolkit 演进设计：从桌面部署工具到轻量 CI/CD 平台

> 版本：v1.0（2026-12-20）
> 范围：本文覆盖五项能力缺口的详细设计 —— 任意阶段编排、入站 Webhook 触发、多技术栈构建、服务端常驻 / 分布式 Agent / 高可用、对外 REST API 与插件市场。
> 阅读对象：维护者（熟悉 Go 与当前 
>
> `internal/`
>
>  分层）。



***

## 1. 目标与非目标

### 1.1 目标

把当前「桌面 GUI + 固定六阶段流水线（BEFORE → BUILD → ARTIFACT → UPLOAD → EXEC → HEALTH）」演进为一个**可替代中小团队 Jenkins 场景的轻量 CI/CD 平台**，同时保持桌面版零门槛的使用体验：



| 能力              | 目标形态                                                                                                     |
| --------------- | -------------------------------------------------------------------------------------------------------- |
| 任意阶段编排          | YAML 声明式流水线（v4），阶段可串行 / 并行、条件执行、矩阵展开、人工审批、重试与超时                                                          |
| 入站 Webhook      | 内置 HTTP 接收端，支持 GitHub / GitLab / Gitea / 通用 HMAC，按分支 / 路径 / 事件过滤后自动触发                                    |
| 多技术栈构建          | Maven、Gradle、Go、NPM (pnpm/yarn)、Python 内置插件，统一的工具链探测与缓存约定；外部插件协议                                         |
| 常驻 / Agent / HA | 双二进制（GUI + CLI/Server/Agent）；Windows 服务 /systemd/launchd；出站长连接 Agent；Postgres + 对象存储 + Leader 选举实现多实例 HA |
| API 与插件市场       | `/api/v1` REST + SSE 日志流 + OpenAPI；个人访问令牌与 RBAC；签名索引的插件仓库与安装 / 校验流程                                      |

### 1.2 非目标



* 不做通用容器编排平台（不替代 Kubernetes / Argo CD）。

* 不做代码托管，不做制品仓库（Nexus/Artifactory 角色）。

* 不追求 Jenkins 1800+ 插件的兼容层；旧 Jenkinsfile 不自动转换，只提供迁移指引。

* 首版 HA 不包含跨地域多活；只做单数据中心内多副本。

### 1.3 设计原则



1. **桌面优先、渐进增强**：现有单机用户升级后无需任何配置，原有配置与 `.deploy.yml` 自动编译为流水线，行为不变。

2. **核心引擎与前端解耦**：引擎只依赖接口（Observer / StateStore / SecretResolver / HostExec），GUI、CLI、Server 都是薄适配层。

3. **出站优先的网络模型**：Agent 只发起出站连接，不要求目标机器开放入站端口；Server 默认只监听回环，暴露公网必须显式开启并配 TLS。

4. **纯 Go、可静态交叉编译**：延续 `CGO_ENABLED=0`；不引入 C 依赖（Postgres 用 `pgx/stdlib`，HTTP 用标准库 + `net/http` 路由增强）。



***

## 2. 总体架构

### 2.1 现状



```
cmd/toolkit/main.go
  └─ ui.App ──(events.Command)──► backend.Backend ──► pipeline(pipeline.Deps) ──► store / ssh / build / hook / scheduler
      ▲                                                  │
      └──────────────(events.UiEvent)────────────────────┘
```

问题：`pipeline.Deps` 直接持有 `Evt chan events.UiEvent` 与具体 `*store.Store`；`backend.dispatch` 是唯一的「控制器」；`execute()` 单函数 870 行、阶段写死；没有 HTTP 入口。

### 2.2 目标架构



```
             ┌──────────── 入口层 ────────────┐
             │ 桌面 GUI (MyGo)  │ CLI (dtk)  │  // GUI 与 CLI 共用一份数据目录
             └────────┬─────────┴─────┬──────┘
                      │               │  HTTP /api/v1 + SSE     ┌──────────────┐
                      │               ▼                         │ OpenAPI / SDK│
              ┌───────┴───────────────────────────┐            └──────────────┘
              │        Server（可选常驻模式）       │
              │  Router / Auth(RBAC) / API        │
              │  TriggerManager (webhook/cron/api)│
              │  RunQueue + Scheduler(Leader)     │◄─── 外部 Webhook（GitHub/GitLab/Gitea）
              │  AgentRegistry + LeaseDispatcher  │
              │  LogHub(SSE) / ArtifactStore      │
              └───────┬───────────────────┬───────┘
                      │ 可嵌入            │ 出站 HTTPS（长轮询 + JSON）
              ┌───────▼───────┐   ┌───────▼─────────────────────┐
              │  Engine 核心   │   │ Agent × N（Linux/Win/macOS）│
              │  Plan/Executor │   │  workspace / toolchain 探测  │
              │  Step Registry │   │  执行 step：git/build/shell/ │
              │  Expression    │   │  upload/exec/health/notify   │
              └───────┬───────┘   └─────────────────────────────┘
                      │
     ┌────────────────┼──────────────────┬───────────────┐
     ▼                ▼                  ▼               ▼
 HostExec(SSH/SFTP) Build Plugins   StateStore       SecretStore / ArtifactStore
 (现有 ssh/sftp)    (maven/gradle/  (SQLite 默认 |    (本地文件 | S3/MinIO)
                     go/npm/python)  Postgres HA)
```

### 2.3 二进制与进程形态

同一模块产出两个二进制：



| 二进制                       | 构建参数                              | 入口            | 用途                                                                                                       |
| ------------------------- | --------------------------------- | ------------- | -------------------------------------------------------------------------------------------------------- |
| `deploy-toolkit.exe`      | `-H windowsgui -X ...Version`（现状） | `cmd/toolkit` | 桌面 GUI，内嵌 Engine，默认回环端口开启 Webhook 接收（可关）                                                                 |
| `dtk`（Windows: `dtk.exe`） | 控制台子系统，无 `-H windowsgui`          | `cmd/dtk`     | 子命令：`run`、`serve`、`agent`、`pipeline`、`runs`、`plugin`、`token`、`host`、`version`；服务注册 `dtk service install` |

> Windows 下 GUI 子系统无法输出控制台文本，因此服务端 / CLI 必须独立为控制台二进制；二者共享全部 
>
> `internal/`
>
>  包与同一数据目录格式（
>
> `~/.deploy-toolkit-rs`
>
> ，服务模式可用 
>
> `--data`
>
>  指向 
>
> `C:\ProgramData\deploy-toolkit`
>
>  或 
>
> `/var/lib/dtk`
>
> ）。

### 2.4 包结构（新增 / 调整）



```
cmd/
  toolkit/            # 桌面入口（保持）
  dtk/                # 新增：CLI / serve / agent
internal/
  engine/             # 新增：编排引擎核心（Plan、Run、Executor、表达式、Observer 接口）
  dsl/                # 新增：流水线 YAML v4 解析/校验/编译；legacy 编译（原 deployyaml v3 迁入）
  steps/              # 新增：步骤执行器注册表与内置步骤（git/shell/ssh/upload/exec/health/notify/approval/wait/artifact）
  trigger/            # 新增：触发源抽象、过滤、去重、并发组
    webhook/          #   入站接收、签名校验、事件归一化
  server/             # 新增：HTTP 服务、路由、鉴权、RBAC、SSE Hub、队列、Leader 选举
  agent/              # 新增：Agent 运行时、租约、心跳、日志/制品回传
  protocol/           # 新增：Server ↔ Agent 传输结构（JSON）
  plugin/             # 新增：插件清单、安装校验、外部插件进程协议
  store/              # 扩展：新增表、迁移版本、可选 Postgres 方言
  build/              # 扩展：gradle/go/npm/python 插件；Plugin 接口加 Version/ConfigSchema 等
  pipeline/           # 保留兼容外壳：把旧 DeployConfig 编译为 engine.Plan 后执行
  backend/            # 保留给 GUI：dispatch → engine/service 适配
  events/ ui/ ssh/ tail/ ...  # 保留
docs/                 # 本设计文档等
```



***

## 3. 任意阶段编排引擎

### 3.1 编排模型

采用 **Stage（阶段）DAG + Stage 内顺序 Step + Matrix 展开** 的模型，贴近 GitHub Actions 的直觉，避免引入完整 BPMN/DSL：



* **Stage**：调度单位（可分配到某类 Agent 执行，`runs-on`），按声明顺序执行；声明了 `needs` 则按依赖执行，未声明默认依赖前一个阶段。

* **Step**：最小执行单元，同一 Stage 内顺序执行；每步有 `id`、`uses`/`type`、`with`、`if`、`env`、`timeout`、`retry`、`continue-on-error`。

* **Matrix**：`strategy.matrix` 把阶段按变量组合展开为多个并行 Job（如多 JDK / 多架构 / 多环境）。

* **阶段级控制**：`if`、`needs`、`timeout`、`max-parallel`、`environment`（绑定审批与密钥作用域）。

### 3.2 流水线 DSL（`.deploy.yml` v4）

向下兼容：`version: 3` 及更早格式由 `dsl.CompileLegacy` 编译为 v4 Memory Plan（见 3.6）。新格式示例：



```
version: 4
name: order-service

# ── 触发声明（同时生成 Webhook 路由、cron 与手动入口）──
on:
  push:
    branches: [main, "release/*"]
    tags: ["v*"]
    paths: ["src/**", "pom.xml", "deploy/**"]
  pull_request:
    branches: [main]
    types: [opened, synchronize, reopened]
  schedule:
    - cron: "0 0 3 * * *"        # 6 段含秒，与现有 scheduler 一致
      timezone: Asia/Shanghai
  manual:
    inputs:
      target_env:
        type: choice
        options: [staging, prod]
        default: staging

env:                              # 全局环境变量，可在 stage/step 覆盖
  MAVEN_OPTS: "-Xmx1g"

stages:
  - name: checkout-and-build
    runs-on: [linux, jdk21]
    steps:
      - id: co
        uses: git-checkout@1
        with:
          repository: "{{ repo.url }}"
          ref: "{{ event.ref | default(event.commit) }}"
          depth: 1
          submodules: false
          clean: true
      - id: build
        uses: build@1
        with:
          type: maven
          goal: "clean package"
          skip-tests: true
          threads: 4
          cache: true
      - id: pkg
        uses: shell@1
        with:
          run: "mkdir -p out && cp target/*.jar out/"
      - id: upload
        uses: artifact-upload@1
        with:
          name: app-jar
          paths: ["out/*.jar"]

  - name: deploy
    needs: [checkout-and-build]
    if: "event.kind == 'push' && startsWith(event.branch, 'release/')"
    runs-on: [linux]
    environment: prod          # 绑定审批 + prod 密钥作用域
    strategy:
      matrix:
        host_group: [order-a, order-b]
        fail-fast: false
      max-parallel: 2
    steps:
      - id: fetch
        uses: artifact-download@1
        with: { name: app-jar, dest: dist/ }
      - uses: sftp-upload@1
        with:
          targets: "{{ matrix.host_group }}"     # 主机组名 → 现有 hosts 表按 group 查询
          source: "dist/*.jar"
          remote: /opt/app/
          backup: true
      - uses: ssh-exec@1
        with:
          targets: "{{ matrix.host_group }}"
          run: "systemctl restart order-service"
          timeout: 60s
      - uses: health-check@1
        with:
          targets: "{{ matrix.host_group }}"
          run: "curl -fsS http://127.0.0.1:8080/actuator/health"
          retries: 10
          interval: 3s
      - uses: notify@1
        if: always()
        with:
          channel: {{ env.NOTIFY_HOOK_URL }}

  - name: promote-prod
    needs: [deploy]
    if: "inputs.target_env == 'prod'"
    steps:
      - uses: approval@1
        with: { timeout: 2h, approvers: [ops-lead] }
      - uses: shell@1
        with: { run: "./scripts/promote.sh" }
```

### 3.3 表达式与上下文



* **上下文对象**：`event`（kind/repo/ref/branch/tag/commit/actor/prNumber/changedFiles）、`inputs`（manual/webhook 参数）、`env`、`vars`（流水线级变量）、`matrix`、`steps.<id>.outputs / outcome`、`job.status`、`secrets`（只在执行期解析，不参与日志渲染）。

* **语法**：`{{ ... }}` 模板插值 + 布尔表达式 `if`；实现用纯 Go 的表达式库（建议 `expr-lang/expr`，约 1MB 依赖，支持自定义函数）。提供内置函数 `success() failure() always() cancelled() startsWith endsWith contains matches glob`。

* **安全**：`secrets.*` 只能出现在 `with`/`env`，不得出现在 `if` 与日志渲染中；求值器对未知字段报编译期错误（`Validate` 阶段用占位符试算）。

### 3.4 核心 Go 类型



```
// internal/engine

type Plan struct {
    Version  int
    Name     string
    Triggers []TriggerSpec
    Env      map[string]string
    Stages   []Stage
}

type Stage struct {
    Name      string
    Needs     []string
    RunsOn    []string          // 标签选择器（本地执行时为空）
    If        string
    Matrix    map[string][]any
    MaxParallel int
    Timeout   time.Duration
    Environment string
    Steps     []Step
}

type Step struct {
    ID              string
    Uses            string            // 如 "build@1"、"shell@1"、"docker-build@1.2.0"
    With            map[string]any
    Env             map[string]string
    If              string
    Timeout         time.Duration
    Retry           RetryPolicy
    ContinueOnError bool
}

type Executor interface {
    // 执行单个 Step；ctx 取消 = 用户停止/流水线取消/超时
    Run(ctx context.Context, sc *StepContext, cfg map[string]any) (StepResult, error)
}

type StepContext struct {
    RunID      string
    PipelineID string
    Stage      string
    StageIndex int
    Workspace  string                 // 本地/Agent 上的工作目录
    Env        map[string]string
    Resolve    func(expr string) (string, error)  // 表达式与 secrets 解析
    Log        func(stream LogStream, line string)
    Hosts      HostResolver           // ssh/sftp 步骤用：按组/名称查主机与凭据
    Secrets    SecretResolver
    Artifacts  ArtifactStore          // upload/download 用
    DryRun     bool
}

type StepResult struct {
    ExitCode int
    Outputs  map[string]string
    Skipped  bool
}

// 引擎对外只暴露 Observer，不感知 UI 事件通道或 HTTP
type Observer interface {
    RunStarted(run RunMeta)
    StageChanged(runID string, stageIdx int, status RunStatus)
    StepChanged(runID, stepID string, status RunStatus, exitCode int)
    Log(runID, stage, step string, stream LogStream, line string)
    RunFinished(run RunSummary)
}

type Engine struct {
    Steps   *steps.Registry
    State   StateStore       // 持久化 run/stage/step 状态
    Secrets SecretResolver
    Artifacts ArtifactStore
    Hosts   HostResolver
    Obs     Observer
}
```

**现有代码迁移**：`pipeline.execute` 中 BEFORE/BUILD/ARTIFACT/UPLOAD/EXEC/HEALTH 分别改写为内置 step：`shell@1`（本地）、`build@1`、`artifact-resolve@1`（合并进 upload）、`sftp-upload@1`、`ssh-exec@1`、`health-check@1`。`pipeline.StartDeploy(deps, config, entries, ...)` 保留签名，内部先 `dsl.CompileLegacy(config, entries)` 得到 `engine.Plan` 再交给引擎执行；`Deps.Evt` 通过一个 `uiObserver` 适配器转发，现有 GUI 零改动即可运行。

### 3.5 执行语义



| 语义    | 约定                                                                                                                     |
| ----- | ---------------------------------------------------------------------------------------------------------------------- |
| 失败传播  | 默认 Stage 内任一步失败 → 该 Stage 失败 → 依赖它的 Stage 跳过；`if: always()` / `failure()` 的清理步骤仍执行                                     |
| 并发    | 无依赖关系的 Stage 并行；Stage 内并发由 `matrix` × `max-parallel` 控制；全局并发上限由 Worker 槽位控制                                            |
| 取消    | `POST /runs/{id}/cancel` 或 GUI 停止按钮 → context cancel → **自适应等待窗口**（如 10s）后强杀进程树（Unix 进程组 `Setpgid`，Windows Job Object） |
| 超时    | Stage/Step 两级 `timeout`；默认从设置继承（现 `exec_timeout_secs`）                                                                 |
| 重试    | `retry: {times: 3, delay: 2s, when: exit_code_in [137, 143]}`；只重试幂等步骤，上传 / 命令默认不重试除非显式声明                               |
| 幂等与恢复 | Server 重启时：已 `running` 且无存活租约的 run 标记 `failed(worker_lost)` 或按 `rerun` 策略重建；step 级检查点暂不做                               |
| 日志    | 每 step 一个日志流；行结构 `{seq, ts, stream(stdout/stderr/system), text}`；落盘 + 实时推送；入库前做密钥脱敏                                    |
| 制品传递  | Stage 间通过 `ArtifactStore`（内容寻址 sha256）传递；单机模式落 `data/artifacts`，HA 模式 S3/MinIO                                         |

### 3.6 旧配置兼容编译规则



| 旧字段                            | 编译结果                                                                              |
| ------------------------------ | --------------------------------------------------------------------------------- |
| `before: [cmd...]`             | 首 Stage 的 `shell@1` 步骤（Windows 用 PowerShell，Unix 用 `sh -c`，沿用 `runLocalShell` 语义） |
| `build_type/build_goal/...`    | `build@1` 步骤，`with` 映射现有字段；仍读取 `settings` 中 `maven_path` 等                        |
| `artifact_entries` + `targets` | 每个条目生成 `sftp-upload@1`（+ `ssh-exec@1` 执行 `after_cmd`），`backup/max_parallel` 保留    |
| `health_cmd`                   | 每目标 `health-check@1`                                                              |
| `schedules` 表                  | 编译为 `on.schedule`，仍由现有 `scheduler` 触发（改为走 TriggerManager）                         |
| `hook_url`                     | 末尾自动追加 `notify@1`（`if: always()`）                                                 |

编译是**只读视图**：不改写数据库旧配置；用户在 GUI 点「转为流水线」才写回 `pipelines` 表并可编辑 YAML。



***

## 4. 触发系统：入站 Webhook / Git / 定时 / 手动 / API

### 4.1 触发源抽象



```
type Event struct {
    Provider     string   // github | gitlab | gitea | generic | manual | schedule | api
    Kind         string   // push | tag | pull_request | manual | schedule | api
    DeliveryID   string   // 去重键
    Repo         string
    Ref          string
    Branch       string
    Tag          string
    Commit       string
    Actor        string
    Message      string
    PRNumber     int
    PRAction     string
    ChangedFiles []string
    Inputs       map[string]string
    ReceivedAt   time.Time
}

type Source interface {
    Name() string
    // Match 判断事件是否命中触发器过滤条件（分支/标签 glob、路径 glob、动作）
    Match(spec TriggerSpec, ev Event, p Plan) (bool, error)
}

type TriggerManager struct {
    Queue    RunQueue       // 入队（含并发组策略）
    Dedupe   DedupeStore    // webhook_deliveries 表
    Pipelines PipelineRepo
    Audit    AuditLog
}
```

触发入口统一汇入 `TriggerManager.Dispatch(pipelineID, ev)`：匹配 → 去重 → 编译 Plan → 入队 → 返回 runID。

### 4.2 入站 Webhook 协议

**路由**：`POST /hooks/{provider}/{trigger_id}`（`trigger_id` 在创建流水线或点「开启 Webhook」时生成，32 位随机 hex，不可枚举）。



| Provider         | 签名校验                                                                                                  | 事件头                                  |
| ---------------- | ----------------------------------------------------------------------------------------------------- | ------------------------------------ |
| `github`         | `X-Hub-Signature-256 = "sha256=" + HMAC-SHA256(secret, body)`，常量时间比较                                  | `X-GitHub-Event`、`X-GitHub-Delivery` |
| `gitea` / `gogs` | 同 GitHub 算法（`X-Gitea-Signature` / `X-Gogs-Signature`，无前缀，hex 比较）                                      | `X-Gitea-Event`、`X-Gitea-Delivery`   |
| `gitlab`         | `X-Gitlab-Token` 常量时间比较；可选校验 `X-Gitlab-Event-UUID`                                                    | `X-Gitlab-Event`                     |
| `generic`        | `X-DTK-Timestamp`（Unix 秒，±300s）+ `X-DTK-Signature = hex(HMAC-SHA256(secret, timestamp + "." + body))` | `X-DTK-Event`、`X-DTK-Delivery`       |

处理流程（HTTP 处理函数内，必须快速返回）：



1. 校验路径中的 `trigger_id` 存在且启用；读取请求体，**限制 1 MiB**（超限 413）。

2. 校验签名（失败 401，记录审计，不泄漏差异原因）。

3. 解析事件为统一 `Event`；仅处理 `push` / `tag` / `pull_request`（GitLab 映射 `Push Hook` / `Tag Push Hook` / `Merge Request Hook`）。

4. 去重：`INSERT INTO webhook_deliveries(delivery_id ... UNIQUE)` 冲突则直接返回已有 `run_id`（HTTP 200）。

5. `TriggerManager.Dispatch`：过滤（分支 glob 用 `doublestar` 语义、路径过滤 `paths:` / `paths-ignore:`）→ 并发组处理 → 入队。

6. 返回 `202 Accepted` + `{"run_id":"...","status":"queued"}`。

**并发组**（流水线 YAML 可选）：



```
concurrency:
  group: "deploy-{{ pipeline.name }}-{{ event.branch }}"
  cancel-in-progress: false    # true = 新 run 取消同组旧 run
```

**暴露方式**：



* 桌面模式：默认 `127.0.0.1:8787`，设置页开关「接收 Webhook」；公网 GitHub 访问需要内网穿透 / 反向代理（文档给出 frp/cloudflared 示例）。

* 服务端模式：`dtk serve --listen :8080 --public-url https://ci.example.com`；TLS 推荐由反向代理（Nginx/Caddy）终止，或 `--tls-cert/--tls-key` 直出。

* 可选出站 `git poll` 触发源（定时 `git ls-remote` 比对 commit，适合无法配置 Webhook 的内网 Git）作为兜底。

### 4.3 内置 `git-checkout` 步骤



| 参数            | 说明                                                                                 |
| ------------- | ---------------------------------------------------------------------------------- |
| `repository`  | 支持 `https://`、`git@host:org/repo.git`、本地路径；默认取流水线绑定的仓库地址                           |
| `ref`         | 分支 / 标签 /commit；缺省由事件推导                                                            |
| `depth`       | 浅克隆深度，0 = 全量                                                                       |
| `submodules`  | bool 或 `recursive`                                                                 |
| `clean`       | 先 `git clean -ffdx` 复用工作区                                                          |
| `credentials` | 引用 secret（HTTPS token 或 SSH 私钥）；通过 `GIT_ASKPASS` / 临时 `GIT_SSH_COMMAND` 注入，不落盘到工作区 |
| `workspace`   | 默认 `data/workspaces/<pipelineID>/<runID>`；`cache: true` 时保留 `.git` 目录做增量 fetch     |

LLM 无关，纯 `os/exec` 调用系统 `git`（启动时预检 `git --version`，缺失则给出安装提示）。



***

## 5. 多技术栈构建插件

### 5.1 扩展后的构建插件接口

在现有 `build.Plugin`（`ID/Label/Detect/Marker/Caps/ListModules/ComposeGoal/Run/ArtifactHint`）基础上增加：



```
type Toolchain struct {
    Name       string   // "java" | "node" | "go" | "python"
    MinVersion string   // 如 ">=17"
    Hint       string   // 未找到时的安装提示
}

type PluginEx interface {
    Plugin
    // ConfigSchema 返回 JSON Schema（UI 据此动态渲染表单，API 据此校验）
    ConfigSchema() json.RawMessage
    // Toolchains 声明所需工具链；执行前由引擎做 pre-flight 探测
    Toolchains() []Toolchain
    // CacheDirs 返回可缓存的目录（相对项目目录或绝对路径）
    CacheDirs(req *BuildRequest) []string
    // Env 返回需要注入的环境变量
    Env(req *BuildRequest) map[string]string
    // DefaultCacheKey 缓存键所需哈希输入文件（如 pom.xml / go.sum / package-lock.json）
    CacheKeyFiles() []string
}
```

### 5.2 内置插件清单



| 插件             | 命令解析顺序                                                          | 关键参数（`with`）                                                                                      | 测试控制                         | 缓存                                          | 默认产物提示             |
| -------------- | --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- | ---------------------------- | ------------------------------------------- | ------------------ |
| Maven（现有重构）    | 设置 `maven_path` → `./mvnw` → `PATH`                             | `goal`、`modules`、`threads`、`offline`、`build-cache`、`heap`、`stop-daemon`                           | `skip-tests`（`-DskipTests`）  | `~/.m2/repository`、`.mvn` 扩展                | `target/*.jar`     |
| Gradle         | 设置 `gradle_path` → `./gradlew` → `PATH`                         | `tasks`（默认 `build`）、`args`、`parallel`、`offline`、`no-daemon`、`configuration-cache`                 | `skip-tests`（`-x test`）      | `~/.gradle/caches`、`.gradle`                | `build/libs/*.jar` |
| Go             | 设置 `go_path` → `PATH`                                           | `packages`（默认 `./...`）、`flags`（如 `-trimpath`）、`ldflags`、`env`（`GOOS/GOARCH/CGO_ENABLED`）、`output` | `run-tests`（`go test ./...`） | `GOCACHE`、`GOMODCACHE`                      | 指定 `output` 路径     |
| NPM(pnpm/yarn) | 锁文件自动选 `pnpm-lock.yaml`→pnpm、`yarn.lock`→yarn、否则 npm；可用 `pm` 覆盖 | `install-cmd`（默认 `install --frozen-lockfile`/`ci`）、`run`（默认 `build`）、`registry`                   | `test-script`（可选 `test`）     | `~/.npm`、`~/.pnpm-store`、`node_modules`（可选） | `dist/**`          |
| Python         | 设置 `python_path` → 项目 `.venv` → `PATH`（`python3`/`python`）      | `installer`（pip/uv/poetry）、`requirements`、`build-cmd`（如 `python -m build`、`pytest`）               | `skip-tests`                 | `~/.cache/pip`、`~/.cache/uv`                | `dist/*`           |

**公共行为**（放进 `internal/build/exec.go` 统一实现，避免每个插件重复）：



1. **工具链预检**：`preflight` 阶段运行 `java -version` / `go version` / `node -v` / `python --version`，比对 `MinVersion`；不满足时在 BUILD 阶段前失败并输出可操作提示（含设置页跳转线索）。

2. **进程树取消**：Windows 使用 Job Object（`AssignProcessToJobObject`，`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）或 `taskkill /T /F`；Unix 使用 `SysProcAttr{Setpgid: true}` + `syscall.Kill(-pid, SIGKILL)`。

3. **日志流式回传**：stdout/stderr 按行合并（保留流标记），`OnLine` 回调统一交给引擎。

4. **超时**：step 级 `timeout` 统一包裹。

5. **环境变量**：`CI=true`、`DTK_RUN_ID`、`DTK_PIPELINE`、`DTK_COMMIT` 等注入，方便脚本感知。

6. **缓存**：本地模式直接复用工具默认缓存目录；Agent/HA 模式后续可加缓存卷挂载或对象存储缓存（先不实现远端缓存，文档标注）。

### 5.3 插件注册与选择



* 编译期内置：`init()` 注册表保持现状，追加 `gradle`、`go`、`npm`、`python`。

* `build@1` 步骤里 `type:` 选择插件；流水线 `detect` 命令（`dtk pipeline init`）按特征文件生成初版 YAML：`pom.xml`→maven、`build.gradle(.kts)`→gradle、`go.mod`→go、`package.json`→npm、`pyproject.toml`/`requirements.txt`→python。

* 外部插件（第三方构建系统）：走第 8 节插件协议的 `kind: builder`，通过 stdio JSON-RPC 调用，语义与内置插件一致。



***

## 6. 服务端常驻 / 分布式 Agent / 高可用

### 6.1 运行模式



| 模式             | 启动方式                                  | 说明                                                      |
| -------------- | ------------------------------------- | ------------------------------------------------------- |
| 桌面（现状增强）       | 双击 `deploy-toolkit.exe`               | 内嵌 Engine + 本地 SQLite；可选回环 HTTP API / Webhook；调度与执行都在本机 |
| 单机服务端          | `dtk serve --listen :8080`            | 无 GUI 常驻；同一 Engine 跑本机任务；Agent 可不部署（`local executor`）   |
| 服务端 + Agent 集群 | `dtk serve` + 多台 `dtk agent`          | Step 按 `runs-on` 标签调度到 Agent；服务端只做控制面                   |
| 多实例 HA         | `dtk serve` × N（无状态）+ Postgres + 对象存储 | 仅一个 Leader 跑调度与租约分发；API 可横向扩展                           |

**守护进程化**：



* Windows：`dtk service install --name DeployToolkit --args "serve --config C:\ProgramData\dtk\server.yaml"`（`golang.org/x/sys/windows/svc` 实现 ServiceMain，支持停止 / 暂停信号）；日志写文件 + Windows Event Log。

* Linux：`dtk service install` 生成 `/etc/systemd/system/dtk.service`（`Restart=on-failure`、`LimitNOFILE`），提供 `status/logs` 提示。

* macOS：生成 `~/Library/LaunchAgents/com.deploytoolkit.dtk.plist`。

* 通用：`--config server.yaml`（监听地址、数据目录、DB DSN、对象存储、TLS、日志级别、Leader 选举）；单实例文件锁防止同目录双开；SIGINT/SIGTERM 优雅停机（停止接新任务、等在跑 step 到达检查点 / 超时窗口）。

### 6.2 Server 组件



```
server.Server
 ├─ api.Router           /api/v1/*（第 7 节）
 ├─ hooks.Handler        /hooks/{provider}/{trigger}
 ├─ trigger.Manager      触发匹配/去重/并发组
 ├─ queue.Queue          持久化队列（DB 表 run_queue / runs.status=queued）
 ├─ scheduler.Leader     仅 Leader：cron 触发 + 租约过期回收 + Agent 离线判定
 ├─ agent.Registry       Agent 注册表/心跳/槽位
 ├─ lease.Dispatcher     按 labels/负载匹配并下发 Job
 ├─ loghub.Hub           SSE 订阅分发（DB/文件为真源）
 └─ artifact.Store       本地目录或 S3/MinIO
```

**队列**：`runs` 表即队列，状态机：



```
queued ──► running ──► success
  │           ├─────► failed
  │           ├─────► cancelled
  │           └─────► timed_out / worker_lost
  └────► cancelled（排队中被取消）
```

领取任务：SQLite 用单事务 `UPDATE runs SET status='running', worker_id=? WHERE id = (SELECT id FROM runs WHERE status='queued' AND pipeline_id=? ORDER BY created_at LIMIT 1) RETURNING ...`；Postgres 用 `FOR UPDATE SKIP LOCKED`。同一流水线并发受 `concurrency.group` 与 `pipeline.max_concurrent_runs` 约束。

### 6.3 Agent 架构（Pull 模型）

**设计目标**：Agent 不开放任何入站端口；NAT / 防火墙后可用；断线自动重连；任务租约可回收。



```
Agent 启动
  ├─ 读取配置：server URL、enroll token（首次）、agent_id/secret（后续）、labels、slots、workdir
  ├─ POST /agent/v1/register        → 返回 agent_id + agent_secret（保存到 <workdir>/agent.json，0600）
  ├─ 循环：
  │    ├─ POST /agent/v1/heartbeat  （每 15s：负载、运行中 job、工具链版本）
  │    ├─ POST /agent/v1/lease/poll （长轮询 25s，有槽位才 poll；返回 JobSpec 或 204）
  │    ├─ 执行 Job：按 step 顺序调用本地 executor，日志批量回传，制品上传
  │    ├─ POST /agent/v1/jobs/{id}/complete
  │    └─ 并行协程：GET /agent/v1/jobs/{id}/events?wait=25s 监听 cancel
  └─ 退出：注销，上报当前 job 中断
```

**协议结构（**`internal/protocol`**，JSON over HTTPS）**：



| 方法 & 路径                                    | 方向           | 载荷                                                                                      |
| ------------------------------------------ | ------------ | --------------------------------------------------------------------------------------- |
| `POST /agent/v1/register`                  | Agent→Server | `{enroll_token, name, labels[], os, arch, version, slots}` → `{agent_id, agent_secret}` |
| `POST /agent/v1/heartbeat`                 | Agent→Server | `{status, running_jobs[], free_slots, toolchains{}}`                                    |
| `POST /agent/v1/lease/poll`                | Agent→Server | `{labels[], free_slots}`（长轮询挂起至 25s）→ `JobSpec` 或 204                                   |
| `POST /agent/v1/jobs/{id}/logs`            | Agent→Server | `{batch:[{seq, ts, stream, text}]}`（每 200ms 或 64KB 刷一次，断线重发未确认 seq）                     |
| `POST /agent/v1/jobs/{id}/complete`        | Agent→Server | `{status, steps:[{id, exit_code, outputs}], error, artifacts[]}`                        |
| `GET  /agent/v1/jobs/{id}/events?wait=25s` | Agent→Server | 返回 `{cancel: true, reason}` 等控制事件                                                       |
| `POST /agent/v1/artifacts`                 | Agent→Server | 流式上传（或请求预签名 URL 直传 S3）                                                                  |

`JobSpec` 关键字段：



```
type JobSpec struct {
    JobID      string
    RunID      string
    PipelineID string
    StageName  string
    Steps      []StepSpec          // 已解析表达式变量（保留 secrets 占位）
    Workspace  string              // 相对 workdir 的子目录名
    Env        map[string]string
    Secrets    map[string]string   // 短时下发，仅内存持有
    Timeout    time.Duration
    LeaseTTL   time.Duration       // 默认 60s，Agent 心跳自动续约
    ArtifactRefs []ArtifactRef
    Attempt    int
}
```

**租约与故障处理**：



* Server 下发 Job 时写 `job_leases(job_id, agent_id, lease_expires_at, attempt)`；Agent 每次心跳 / 日志上传即续约。

* 租约过期（默认 60s 无心跳，可由 `--lease-ttl` 调整）→ Leader 回收：该 Stage 标记 `worker_lost`，按 `retry.on_worker_lost`（默认 true，最多 `max_attempts=2`）重新入队，否则 run 失败。Agent 重连后若持有过期 job，收到 `409 lease_expired` 立即终止本地进程树并丢弃。

* **幂等保护**：每个 Job 带 `attempt`，Server 只接受当前 attempt 的日志与完成上报。

**调度策略**：



1. 过滤：`status=online`、标签包含 Stage `runs-on` 的全部标签、`free_slots > 0`、工具链满足 `Toolchains()`。

2. 打分：运行中 job 数最少优先 → 最近成功执行过同一 pipeline 的 Agent 优先（本地缓存命中）→ 稳定排序（agent\_id）。

3. 队列为空时 Agent 长轮询保持连接（Server 用 channel 唤醒，避免忙轮询）。

**执行器抽象**：`executor.Runner` 两个实现 ——`localRunner`（桌面 / 服务端进程内，直接调用 `steps.StepExecutor`）与 `agentRunner`（把 Step 打包成 JobSpec 下发）。`ssh-exec`/`sftp-upload`/`health-check` 步骤在 Agent 上执行，因此 Agent 需能访问目标主机网络；凭据由 Server 随 Job 下发，Agent 不落盘。

### 6.4 高可用（HA）

分三档演进，按需采用：



| 档位     | 存储                                                               | 调度                                                                                 | 适用          |
| ------ | ---------------------------------------------------------------- | ---------------------------------------------------------------------------------- | ----------- |
| L0 单机  | SQLite（WAL）+ `dtk backup` 定时 `VACUUM INTO` 快照；可选 Litestream 连续备份 | 进程内                                                                                | 小团队，RTO 分钟级 |
| L1 主备  | Postgres 单实例（或主从）                                                | 多副本 API + Postgres 会话级咨询锁 `pg_try_advisory_lock(0x44544B)` 选主；Leader 挂了 5s 内其他副本接管 | 中小团队        |
| L2 多实例 | Postgres（主从 / 托管）+ S3/MinIO（制品与归档日志）                             | 无状态 API 副本 × N + Leader 选举                                                         | 需要滚动升级不中断   |

关键设计点：



* **状态存储抽象**：`engine.StateStore`、`store` 的仓储方法改为接口（`PipelineRepo`、`RunRepo`、`AgentRepo`…），实现 `sqliteStore`（默认、桌面）与 `pgStore`。SQL 保持 ANSI 子集；方言差异集中在 `store/dialect.go`（占位符 `?`↔`$n`、`INSERT ... RETURNING`、`SKIP LOCKED`）。

* **Leader 职责**：cron 触发、队列派发、租约回收、Agent 离线判定。使用 Postgres advisory lock 持有连接保活；失去锁立即停止派发（fencing：所有写操作带 `leader_epoch`，旧 Leader 的派发被拒绝）。

* **事件分发**：SSE / 日志订阅通过 Postgres `LISTEN/NOTIFY`（频道 `dtk_events`），单机 SQLite 模式直接用进程内 Hub；客户端断线重连带 `Last-Event-ID` 从 DB / 对象存储补发。

* **日志与制品**：运行日志本地模式追加到文件 + SQLite 索引；HA 模式追加到对象存储（`logs/<runID>.log` 分段 `logs/<runID>/<n>.part`）或 Timescale 之类不引入。制品按 sha256 内容寻址 `artifacts/<aa>/<sha256>`。

* **升级**：API 副本滚动升级（先升非 Leader 再让 Leader 主动让位）；DB 迁移向前兼容一个版本（expand-contract）。

* **不做的事**：不做分布式事务；run 状态机所有迁移都是单行条件更新（`UPDATE ... WHERE status = ?`），天然幂等。



***

## 7. 对外 REST API

### 7.1 约定



* 前缀 `/api/v1`；JSON 请求 / 响应（`Content-Type: application/json; charset=utf-8`）。

* 响应信封：成功直接返回资源对象或 `{items, next_cursor}`；错误返回 `{"error":{"code":"run_not_found","message":"...","details":{}}}` + 合适 HTTP 状态码。

* 认证：`Authorization: Bearer <token>`。令牌分三类：**个人访问令牌（PAT）**（用户创建，带 scopes）、**流水线令牌**（仅可触发指定流水线 / 上报）、**Agent 密钥**（仅 `/agent/v1`）。

* 授权：角色 `admin` / `maintainer` / `viewer` + 令牌 scope（`pipelines:read|write`、`runs:read|write|cancel`、`hosts:read|write`、`secrets:read|write`、`agents:read|write`、`plugins:read|write`、`admin`）。桌面单机模式默认免鉴权仅回环，开启监听非回环时强制创建首个 admin 令牌。

* 令牌存储：仅存 `sha256(token)` 与 8 位前缀（明文只显示一次），`dtk token create --name ci --scopes runs:write`。

* 分页：`?limit=50&cursor=...`；时间过滤 `?since=&until=`。

* 幂等：`POST /runs` 支持 `Idempotency-Key` 头（24h 内同键返回同一 run）。

* 版本：URL 内版本号；新增字段向后兼容；破坏性变更走 `/api/v2`。

* 文档：OpenAPI 3.1 由注释 / 结构体生成或手维护 `docs/openapi.yaml`，服务端暴露 `/api/v1/openapi.json` 与 `/api/docs`（Swagger UI 静态资源，可关）。

### 7.2 端点一览



| 资源         | 方法 & 路径                                                                                           | 说明                                                            |
| ---------- | ------------------------------------------------------------------------------------------------- | ------------------------------------------------------------- |
| 流水线        | `GET/POST /pipelines`、`GET/PUT/DELETE /pipelines/{id}`                                            | CRUD，YAML + 校验结果；`PUT` 带 `If-Match` 乐观锁版本                     |
| 校验         | `POST /pipelines/validate`                                                                        | 只校验不保存                                                        |
| 触发         | `POST /pipelines/{id}/runs`                                                                       | 手动 / API 触发，body：`{ref?, inputs?, skip_stages?}`；返回 202 + run |
| 运行         | `GET /runs?pipeline_id=&status=&limit=&cursor=`                                                   | 列表；`GET /runs/{id}` 含 stage/step 状态树                          |
| 日志         | `GET /runs/{id}/logs?stage=&step=&tail=200`；`GET /runs/{id}/logs/stream`（SSE）                     | 历史与实时日志（SSE `event: log` + `Last-Event-ID`）                   |
| 控制         | `POST /runs/{id}/cancel`、`POST /runs/{id}/retry`（整跑或 `from_stage`）                                | 重跑保留原 run 记录并生成新 attempt 或新 run                               |
| 审批         | `GET /runs/{id}/approvals`、`POST /approvals/{id}/approve\|reject`                                 | 人工审批步骤                                                        |
| 主机         | `GET/POST /hosts`、`PUT/DELETE /hosts/{id}`、`POST /hosts/{id}/test`                                | 复用现有 store 与 ssh；凭据只写不读                                       |
| 密钥         | `GET/POST /secrets`、`PUT/DELETE /secrets/{id}`                                                    | 仅写，列表不返回明文                                                    |
| 触发器        | `GET/POST /pipelines/{id}/triggers`、`DELETE /triggers/{id}`、`POST /triggers/{id}/rotate`          | 返回 Webhook URL 与 secret（secret 仅显示一次）                         |
| 定时         | `GET/POST /pipelines/{id}/schedules`、`PUT/DELETE /schedules/{id}`                                 | cron + 时区 + 启用状态                                              |
| Agent      | `GET /agents`、`GET /agents/{id}`、`DELETE /agents/{id}`、`POST /agents/enroll-tokens`               | 注册令牌、状态、标签、槽位；支持停用与驱逐                                         |
| 制品         | `GET /runs/{id}/artifacts`、`GET /artifacts/{sha256}/download`（302 预签名或流）                          | 制品清单与下载                                                       |
| 插件         | `GET /plugins`、`POST /plugins/install`、`DELETE /plugins/{name}`、`GET /plugins/registry/search?q=` | 见第 8 节                                                        |
| 系统         | `GET /healthz`、`GET /readyz`、`GET /api/v1/system/info`、`GET /audit-logs`                          | 健康检查、版本、审计                                                    |
| Webhook 入站 | `POST /hooks/{provider}/{trigger_id}`                                                             | 非 `/api/v1`，无 Bearer 鉴权，靠 HMAC                                |

### 7.3 CLI（与 API 一一对应）



```
dtk pipeline validate -f .deploy.yml
dtk pipeline apply -f .deploy.yml
dtk run -p order-service -f target_env=prod --watch      # 触发并跟随日志（退出码：0 成功，1 失败，2 用法错误）
dtk runs list -p order-service --status failed
dtk runs logs <run-id> --follow
dtk runs cancel <run-id>
dtk token create --name gitlab-ci --scopes runs:write --pipeline order-service
dtk serve --listen :8080 --data /var/lib/dtk
dtk agent --server https://ci.example.com --token <enroll> --labels linux,jdk21 --slots 2
dtk plugin search gradle && dtk plugin install gradle@1.0.0
```

`dtk run --watch` 让本工具可直接被任意现有 CI 调用（例如 GitHub Actions / GitLab CI 构建后调 `dtk run` 完成部署），是「与 Jenkins 分工」的关键接口。



***

## 8. 插件市场

### 8.1 插件类型与清单



| kind       | 作用                                                 | 接入方式                                  |
| ---------- | -------------------------------------------------- | ------------------------------------- |
| `builder`  | 新增构建系统（如 Bazel、.NET、Rust）                          | 实现 stdio 协议，`build@1` 的 `type` 指向它    |
| `step`     | 新增流水线步骤（如 `docker-build`、`k8s-apply`、`ssh-script`） | `uses: <name>@<version>`              |
| `notifier` | 新的通知渠道（如 Slack、Telegram）                           | `notify@1` 的 `channel: plugin:<name>` |

清单 `plugin.yaml`：



```
apiVersion: dtk.plugin/v1
kind: step
name: docker-build
version: 1.2.0
description: Build and optionally push a container image
entrypoint:
  linux-amd64: bin/docker-build-linux-amd64
  windows-amd64: bin/docker-build-windows-amd64.exe
  darwin-arm64: bin/docker-build-darwin-arm64
runtime: stdio-jsonrpc      # stdio-jsonrpc | container
inputs:                     # JSON Schema 子集：驱动 UI 表单 + API/DSL 校验
  type: object
  properties:
    image:   { type: string, description: "image:tag" }
    dockerfile: { type: string, default: Dockerfile }
    push:    { type: boolean, default: false }
  required: [image]
outputs: [digest]
permissions: [exec, network]   # 需向用户展示的权限声明（exec/network/fs-read/fs-write）
minToolkitVersion: "1.0.0"
```

### 8.2 外部插件运行时协议



* 传输：插件进程 stdin/stdout 上的 **NDJSON JSON-RPC 2.0**（一行一条消息），stderr 直接作为插件日志透传。

* 生命周期：Engine 为每个 step 调用启动子进程 → 发送 `initialize {protocolVersion, workspace, env(不含secrets), inputs, context}` → 插件返回 `capabilities` → 多轮 `log {stream, text}` 通知（插件→宿主）与 `call`（宿主→插件，如取消检测）→ 最终 `result {exitCode, outputs}` → 进程退出。宿主负责超时与进程树强杀。

* Secrets：只通过 `initialize.secrets` 以环境变量式 map 下发，协议日志中不回显；宿主与插件双方都做脱敏。

* 隔离：默认子进程 + 临时工作目录 + 环境变量白名单；`runtime: container` 则通过 `docker run --rm -i --network none -v workspace:/workspace` 运行（权限声明决定是否放开网络 / 挂载）。

* 兼容性：`minToolkitVersion` + `protocolVersion` 握手校验。

### 8.3 索引仓库与安装流程



* **索引**：Git 仓库 `deploy-toolkit/plugins-index`，根目录 `index.json`（按版本生成，带 `generatedAt` 与签名）：



```
{
  "version": 1,
  "plugins": [
    {
      "name": "docker-build",
      "versions": [
        {
          "version": "1.2.0",
          "minToolkitVersion": "1.0.0",
          "kinds": ["step"],
          "source": "https://github.com/example/dtk-docker-build/releases/download/v1.2.0/docker-build-1.2.0.tar.gz",
          "sha256": "…",
          "sig": "cosign/custom-ed25519 签名（可选）",
          "tier": "community"
        }
      ]
    }
  ]
}
```



* **安装**：

1. `dtk plugin install docker-build@1.2.0` → 拉取索引 → 下载 tarball 到临时目录并校验 `sha256`（有签名再验签）→ 解包到 `<data>/plugins/<name>/<version>/` → 校验 `plugin.yaml` 名称 / 版本 / 可执行文件存在 → 写入 `plugins` 表与 `plugins.lock.yaml`（记录 name、version、sha256、来源）。

2. 执行前按 `plugins.lock.yaml` 重新校验本地文件哈希，防止被替换。

3. 离线安装：`dtk plugin install ./docker-build-1.2.0.tar.gz`。

* **可信分级**：`official`（core 团队维护，签名）→ `verified`（校验发布者身份）→ `community`（仅哈希）。UI 安装社区插件时明确提示权限声明。

* **发布**：`dtk plugin pack`（生成 tarball + 清单校验）→ `dtk plugin publish`（向索引仓库提 PR 或 `POST /plugins/registry/publish` 给自建市场服务）。

* **桌面端 UI**：设置页 / 新「插件」页：搜索、详情（权限、版本、README）、安装 / 卸载 / 升级；流水线编辑器对 `uses` 给出补全。



***

## 9. 数据模型（新增表）

沿用 SQLite，迁移方式：新增 `PRAGMA user_version`（当前 0 → 1），`migrate()` 中按版本号顺序执行升级脚本；所有新表 `CREATE TABLE IF NOT EXISTS`，旧库无损升级。Postgres 实现使用同一逻辑结构（`TEXT→TEXT`、`INTEGER→BIGINT`、`BLOB→BYTEA`）。



```
-- 流水线定义（YAML 为真源；compiled_plan 为缓存）
CREATE TABLE IF NOT EXISTS pipelines (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    yaml TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    enabled INTEGER NOT NULL DEFAULT 1,
    repo_url TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);

-- 触发器（webhook / schedule / manual 的参数化配置；YAML 中的 on: 也会自动展开到本表）
CREATE TABLE IF NOT EXISTS triggers (
    id TEXT PRIMARY KEY,                 -- 同时作为 webhook 路由中的 trigger_id
    pipeline_id TEXT NOT NULL REFERENCES pipelines(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,                  -- webhook | schedule | manual | api
    provider TEXT NOT NULL DEFAULT '',   -- github | gitlab | gitea | generic
    config_json TEXT NOT NULL DEFAULT '{}',
    secret_enc BLOB,                     -- HMAC secret，复用 AES-GCM 加密
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT ''
);

-- 运行记录（扩展现有 deploy_runs，或新建 runs 表并通过 view 兼容旧查询）
CREATE TABLE IF NOT EXISTS runs (
    id TEXT PRIMARY KEY,
    pipeline_id TEXT NOT NULL,
    number INTEGER NOT NULL,             -- 每流水线自增序号
    trigger_kind TEXT NOT NULL DEFAULT 'manual',
    trigger_id TEXT NOT NULL DEFAULT '',
    delivery_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued',   -- queued|running|success|failed|cancelled|timed_out|worker_lost
    commit_sha TEXT NOT NULL DEFAULT '',
    ref TEXT NOT NULL DEFAULT '',
    inputs_json TEXT NOT NULL DEFAULT '{}',
    requested_by TEXT NOT NULL DEFAULT '',
    worker_id TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    log_path TEXT NOT NULL DEFAULT '',
    UNIQUE (pipeline_id, number),
    UNIQUE (pipeline_id, delivery_id)    -- 同一次 webhook 投递只触发一次
);

CREATE TABLE IF NOT EXISTS run_stages (
    run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    idx INTEGER NOT NULL,
    name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    matrix_json TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, idx)
);

CREATE TABLE IF NOT EXISTS run_steps (
    run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    stage_idx INTEGER NOT NULL,
    idx INTEGER NOT NULL,
    step_id TEXT NOT NULL DEFAULT '',
    uses TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    exit_code INTEGER NOT NULL DEFAULT 0,
    attempt INTEGER NOT NULL DEFAULT 1,
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    outputs_json TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY (run_id, stage_idx, idx)
);

-- 制品元数据（内容寻址）
CREATE TABLE IF NOT EXISTS artifacts (
    sha256 TEXT PRIMARY KEY,
    size INTEGER NOT NULL,
    media_type TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS run_artifacts (
    run_id TEXT NOT NULL,
    name TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    path TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, name, sha256)
);

-- 密钥（复用 crypto AES-GCM，master key 现有机制；AAD 绑定 scope+name 防止跨行替换）
CREATE TABLE IF NOT EXISTS secrets (
    id TEXT PRIMARY KEY,
    scope TEXT NOT NULL DEFAULT 'global',   -- global | pipeline | environment | plugin
    scope_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    value_enc BLOB NOT NULL,
    created_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT '',
    UNIQUE (scope, scope_id, name)
);

-- API 令牌
CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,     -- sha256(明文)
    prefix TEXT NOT NULL,                -- 前 8 位用于识别
    scopes_json TEXT NOT NULL DEFAULT '[]',
    pipeline_id TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    last_used_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    revoked_at TEXT NOT NULL DEFAULT ''
);

-- Agent 注册表
CREATE TABLE IF NOT EXISTS agents (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    secret_hash TEXT NOT NULL,
    labels_json TEXT NOT NULL DEFAULT '[]',
    os TEXT NOT NULL DEFAULT '',
    arch TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    toolchains_json TEXT NOT NULL DEFAULT '{}',
    slots INTEGER NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'offline',   -- online | offline | disabled
    last_heartbeat_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS agent_enroll_tokens (
    id TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    labels_json TEXT NOT NULL DEFAULT '[]',
    expires_at TEXT NOT NULL DEFAULT '',
    used_by_agent TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);

-- Job 租约
CREATE TABLE IF NOT EXISTS job_leases (
    job_id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    stage_idx INTEGER NOT NULL,
    attempt INTEGER NOT NULL DEFAULT 1,
    agent_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'leased',   -- leased | done | expired | cancelled
    lease_expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT ''
);

-- Webhook 投递审计/去重
CREATE TABLE IF NOT EXISTS webhook_deliveries (
    delivery_id TEXT PRIMARY KEY,
    trigger_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    event TEXT NOT NULL DEFAULT '',
    signature_ok INTEGER NOT NULL DEFAULT 0,
    payload_sha256 TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    received_at TEXT NOT NULL DEFAULT ''
);

-- 插件安装记录
CREATE TABLE IF NOT EXISTS plugins (
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    kind TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL DEFAULT '',
    manifest_json TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1,
    installed_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (name, version)
);

-- 审批（approval@1 步骤）
CREATE TABLE IF NOT EXISTS approvals (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    stage_idx INTEGER NOT NULL,
    step_idx INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',  -- pending | approved | rejected | timed_out
    decided_by TEXT NOT NULL DEFAULT '',
    comment TEXT NOT NULL DEFAULT '',
    decided_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);

-- 审计日志（API/触发/审批/密钥变更）
CREATE TABLE IF NOT EXISTS audit_logs (
    id TEXT PRIMARY KEY,
    actor TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    resource TEXT NOT NULL DEFAULT '',
    detail_json TEXT NOT NULL DEFAULT '{}',
    ip TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);
```

`schedules` 表保留并加列 `timezone TEXT DEFAULT ''`、`pipeline_id TEXT`（兼容旧 `config_id`），`deploy_configs` 继续作为旧配置存储，不做破坏性修改。



***

## 10. 安全设计



| 面          | 措施                                                                                                                                                              |
| ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 传输         | Server 默认监听 `127.0.0.1`；对外必须 TLS（直出或反代），Agent 校验证书；`--insecure-http` 仅显式关闭用于内网调试                                                                                |
| 入站 Webhook | HMAC 常量时间比较；generic 带时间戳防重放；1 MiB 体积限制；按 trigger\_id 限流；投递记录审计；签名失败不返回细节                                                                                        |
| API 认证     | Bearer token 仅存哈希；scope 细粒度；`/api/v1` 全部审计写操作；登录失败 / 令牌失效 401 统一文案                                                                                              |
| 密钥存储       | 复用现有 master key + AES-256-GCM；新增记录以 `scope+scope_id+name` 作为 AAD；服务端模式支持 master key 从环境变量 / 文件 / KMS 读取，`--init-master-key` 生成到 0600 文件；Agent 仅在内存持有任务密钥，任务结束即清 |
| 日志脱敏       | 日志入库 / 转发前对所有当前任务已知 secret 值做 `***` 替换；禁止在渲染模板中输出 `secrets.*`                                                                                                   |
| 进程执行       | step 子进程最小环境变量（白名单 + 显式 env）；取消时杀进程树；超时强制中断                                                                                                                     |
| 插件         | sha256 校验 + 可选签名；权限声明展示；容器运行时默认禁网；插件不能读取宿主 secrets 以外的文件（同用户权限下为约定级隔离，文档明示风险）                                                                                   |
| 主机凭据       | 沿用凭据表加密；Agent 模式下凭据随 Job 下发且不落盘；SSH host key 沿用 TOFU，跳过校验开关保持显式                                                                                                 |
| 审计         | 登录、令牌创建 / 吊销、流水线变更、触发、取消、审批、插件安装、主机 / 密钥变更全部落 `audit_logs`                                                                                                      |



***

## 11. 现有代码改造映射



| 现有文件 / 包                                | 改造                                                                                                                                                  |
| --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `internal/pipeline/pipeline.go`（870 行）  | 拆出执行逻辑到 `internal/engine`；保留 `StartDeploy`/`BuildOnly` 等入口签名，内部 `dsl.CompileLegacy` → `engine.Run`；`Deps` 保留但增加 `Engine` 字段；`Evt` 由 `uiObserver` 适配 |
| `internal/deployyaml`                   | 升级为 `internal/dsl`：v4 解析 / 校验 / 编译，v1–v3 兼容编译；`.deploy.yml` 导入导出 UI 不变                                                                              |
| `internal/build/plugin.go` + `maven.go` | 接口扩展 `ConfigSchema/Toolchains/CacheDirs/Env/CacheKeyFiles`；新增 `gradle.go`、`golang.go`、`npm.go`、`python.go`；`exec.go` 抽公共进程执行（Job Object / 进程组）      |
| `internal/backend/backend.go`           | `dispatch` 改为调用 `engine.Service`；GUI 专有命令（探测主机、tail、更新检查）保留                                                                                         |
| `internal/scheduler/scheduler.go`       | 保留 cron 解析；触发回调改为 `TriggerManager.Dispatch(scheduleEvent)`；服务端模式下只由 Leader 启动                                                                       |
| `internal/hook/hook.go`                 | 变成内置 `notify@1` 步骤的实现；新增入站 webhook 在 `internal/trigger/webhook`                                                                                     |
| `internal/model`                        | 扩展 `Run`、`Pipeline`、`Secret`、`Agent` 等类型；旧 `DeployConfig` 保留                                                                                        |
| `internal/store`                        | 新增表与迁移版本；仓储接口化；新增 `dialect` 支持 Postgres                                                                                                             |
| `internal/crypto`                       | 增加 `SealWithAAD/OpenWithAAD`，master key 加载支持环境变量与文件路径覆盖                                                                                             |
| `cmd/toolkit/main.go`                   | 抽 `bootstrap.Init(dataDir)` 供 GUI 与 `cmd/dtk` 共用；桌面可选启动回环 HTTP/Webhook                                                                              |
| `internal/ui`                           | 新增页签：「流水线」（YAML 编辑 / 校验 / 保存）、「运行历史」（跨配置）、「触发与 Webhook」、「Agent」、「令牌」、「插件」，以及 `approval` 通知弹窗；旧页签保留                                                  |
| `package.ps1` / `.goreleaser`           | 同时产出 `deploy-toolkit-go.exe`（GUI）与 `dtk.exe`（控制台）；发布包内 README 说明服务模式                                                                                |

**兼容性承诺**：升级后首次启动自动执行 DB 迁移（幂等、失败回滚用事务）；旧配置点击部署仍走原六阶段语义；数据目录 `~/.deploy-toolkit-rs` 不变。



***

## 12. 演进路线与工作量估算

以 1–2 名熟悉代码库的 Go 开发者计，粗略人周：



| 里程碑              | 内容                                                                                                                                                                                                             | 交付 / 验收                                              | 估算    |
| ---------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- | ----- |
| **M0 引擎地基**      | `internal/engine` 抽离、`Observer` 解耦、`CompileLegacy`、`uiObserver` 适配、SQLite 迁移框架、`cmd/dtk` 骨架 + `dtk run`                                                                                                        | GUI 原有功能回归全绿；`dtk run -p <name> --watch` 可替代 GUI 点部署 | 2–3 周 |
| **M1 编排 + 触发**   | `.deploy.yml` v4 / 表达式 / `if/needs/matrix/retry/timeout/approval`；内置步骤 `git-checkout/shell/ssh-exec/sftp-upload/health-check/notify/artifact-*`；入站 Webhook（4 种 provider）+ 过滤 / 去重 / 并发组 + 调度器接入 TriggerManager | 推代码到分支自动触发构建 + 部署；Webhook 签名单测覆盖                     | 3–4 周 |
| **M2 多技术栈**      | Gradle/Go/NPM/Python 插件、工具链预检、统一 env/cache/ 取消；`dtk pipeline init` 探测生成                                                                                                                                        | 五种项目模板各一套 e2e（含 Windows 路径）                          | 2–3 周 |
| **M3 服务端 + API** | `dtk serve`、Windows 服务 /systemd、`/api/v1` 全部端点、PAT + RBAC、SSE、审计、OpenAPI、审批 API、`dtk` 子命令补全                                                                                                                    | API 集成测试；桌面版可连接远程 server（可选）                         | 4–6 周 |
| **M4 Agent 集群**  | 注册 / 心跳 / 长轮询租约 / 日志与制品回传 / 取消 / 回收重试、标签调度、工作区管理、`dtk agent`                                                                                                                                                   | 2 台 Agent 并行跑阶段；拔网线 60s 内任务自动重排                      | 4–6 周 |
| **M5 HA + 插件市场** | Postgres 存储实现、advisory lock Leader、S3 存储、无状态多副本；插件协议、索引仓库、安装 / 校验 / 打包 / 发布、UI 插件页                                                                                                                             | 双副本滚动升级 run 不中断；第三方示例插件（docker-build）走通全流程           | 5–7 周 |

**最小可用切片建议**：如果只想解决「替代 Jenkins」的核心痛点，**M0 + M1 + M2**（约 8–10 周，单人可更长些）即可让它在单机 / 小团队场景替代 Jenkins 做「push 触发 → 构建 → 测试 → 部署 → 通知」；M3 提供 CI 集成接口（`dtk run`），M4/M5 面向团队规模化。



***

## 13. 测试与验收策略



* **单元**：`dsl`（golden 文件：v1–v4 编译结果）、表达式求值、`engine` 状态机与 DAG 调度、`trigger` 过滤与去重、`webhook` 签名（各 provider 官方向量）、`build` 插件 ComposeGoal / 参数拼装、`store` 迁移（旧库 fixture 升级）。

* **集成**：`httptest` 起 Server + 临时 SQLite；内嵌 fake SSH server（现有 `ssh` 包可测点）；内嵌 Agent（同进程）走完整 HTTP 协议。

* **e2e**：五种技术栈示例仓库；`dtk` CLI 黑盒（退出码、`--watch` 流式输出）；Windows/Linux 双平台 CI（GitHub Actions matrix）。

* **并发 / 竞态**：`go test -race ./...`（需在带 C 工具链环境跑 race，或仅 Linux job 开启）。

* **安全**：secret 脱敏断言（日志中不出现明文）、Webhook 常量时间比较与重放窗口、路径穿越（artifact 名称 / 插件解包 zip-slip 防护）、Agent 租约过期重派不会双跑（fencing 断言）。

* **验收指标**：Webhook 接收 P99 < 50ms；单机 20 并发主机上传 / 执行与现有 `max_parallel` 语义一致；Server 无内存缓存的崩溃恢复（重启后 run 状态一致）；两个 API 副本下同流水线并发组约束仍然生效。



***

## 14. 风险与取舍



| 风险 / 取舍                 | 说明与缓解                                                                                                                                                       |
| ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 范围过大                    | 五项能力彼此耦合在「引擎」上；先做 M0 解耦，后续每项可独立交付，不必一次性完成                                                                                                                   |
| 表达式安全                   | 自研表达式易出注入 / 越权；使用成熟 `expr-lang/expr` 并限制可用函数与上下文白名单，secrets 不进入求值环境                                                                                         |
| Windows 兼容成本            | 进程树强杀、服务、路径分隔符差异；CI 必须带 windows-latest 矩阵，公共 `exec` 层集中处理                                                                                                   |
| Agent 凭据下发              | 相比「Agent 本地保存 SSH 密钥」安全面更大（Server 可下发），但要求 Server 到 Agent 的链路为 TLS 且 Agent 可信；文档明确「Agent 属于控制面信任域」                                                          |
| SQLite → Postgres 双实现维护 | 把方言差异限制在 `store/dialect.go` 与少量 SQL，CI 双库跑同一套仓储测试                                                                                                           |
| 插件供给链安全                 | 索引仓库被篡改风险 → 官方签名 + 本地 lockfile 哈希校验；`community` 级明确提示                                                                                                       |
| 与现有 GUI 并存              | 所有新能力以独立页签 / 子命令加入；旧配置视图不删；每个里程碑跑现有 14 个测试 + GUI 截图回归                                                                                                       |
| 替代 Jenkins 的预期管理        | 本设计完成后能覆盖中小团队 80% 的 Jenkins 场景（build/test/deploy/ 定时 / 通知 / 审批 / API/Agent），但对 Jenkins 插件生态（Sonar、Nexus 发布、K8s 动态 Agent、复杂 Groovy 共享库）不兼容，需要对应内置步骤或外部插件逐步补齐 |



***

## 附：关键决策速查



1. 流水线格式：`version: 4` YAML，Stage DAG + 顺序 Step + Matrix，表达式用 `{{ }}` + `expr` 库。

2. 触发：`POST /hooks/{provider}/{trigger_id}`，HMAC 验签 → 去重 → 入队；桌面模式只绑回环。

3. 构建：插件接口扩 `Toolchains/ConfigSchema/CacheDirs/Env`；内置 Maven/Gradle/Go/NPM/Python；外部插件走 stdio JSON-RPC。

4. 常驻：`dtk serve` / `dtk agent` 双二进制；Windows 服务 /systemd/launchd；Agent 纯出站长轮询 + 租约。

5. HA：单机 SQLite → Postgres + advisory lock Leader + S3 制品；状态迁移全部条件更新。

6. API：`/api/v1` REST + SSE + PAT/scope/RBAC + OpenAPI；`dtk run --watch` 供外部 CI 调用。

7. 插件市场：Git 索引 + tarball + sha256 / 签名 + `plugins.lock.yaml`；权限声明与可信分级。