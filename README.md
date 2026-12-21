# Deploy Toolkit (Go + MyGo 重构版)

轻量级服务器部署桌面工具。原 Rust + egui 版本见 `../deploy-toolkit-rs`，本目录用 **Go** 重写后端，界面使用 **MyGo**（native GPU 自绘，无 WebView）。

## 流程

构建（插件化，当前内置 Maven）→ 多机并行上传（SFTP）→ 远程执行 → 健康检查；支持定时计划、Webhook、部署日志、更新检查。

## 目录结构

```
cmd/toolkit/        程序入口：初始化目录/日志/SQLite/SSH 池/后台，启动 MyGo 窗口
internal/
  backend/          后台命令循环：接收 UI 命令，调度流水线/SSH/调度器/更新器
  pipeline/         部署流水线：BEFORE → BUILD → ARTIFACT → UPLOAD → EXEC → HEALTH
  store/            SQLite 存储（纯 Go 驱动 modernc.org/sqlite），凭据 AES-GCM 加密
  ssh/              SSH 连接池 + TOFU host key + SFTP
  build/            构建插件接口与 Maven 实现
  artifact/         产物 glob 多级兜底匹配
  tail/             远程日志 tail 多流并发
  scheduler/        cron（6 段含秒）调度
  deployyaml/       .deploy.yml 导入/导出
  legacy/           旧版数据导入
  hook/             Webhook 通知
  notify/           系统通知
  logging/          文件日志 + 级别热更新 + 过期清理
  updater/          GitHub Releases 更新
  events/           UI ↔ 后台命令/事件类型
  model/            领域类型
  crypto/           master key + AES-256-GCM
  ui/               MyGo 界面层（部署配置 / 主机 / 设置）
```

## Java 程序员 Go 维护速查

### 启动链路

```
cmd/toolkit/main.go
  ├─ 初始化数据目录、日志、崩溃捕获、SQLite
  ├─ 构建 pipeline.Deps（存储、SSH 池、事件通道、目录、停止信号）
  ├─ backend.New(deps).Start()：后台命令循环
  └─ ui.NewApp(be, db).Run()：MyGo 窗口与事件循环
```

- UI 不直接执行部署命令，而是通过 `App.send(events.Command)` 投递到 `Backend.Cmd` 通道。
- 后台不直接刷新控件，而是把结果放入 `Deps.Evt` 通道；`ui.App.pump()` 接收事件并更新状态。
- 长耗时命令（部署、上传、重启、tail、下载更新）在后台 goroutine 中运行，避免阻塞界面线程。

### 分层职责

| 层 | 目录 | 接近 Java 中的角色 | 维护要点 |
|---|---|---|---|
| 界面 | `internal/ui` | 窗口控制器 / ViewModel | 状态绑定到控件；后台事件先入主线程队列，不在 goroutine 里直接刷控件 |
| 命令分发 | `internal/backend` | Service 调度入口 | 解析命令、选择配置/产物/目标主机，调用流水线 |
| 流水线 | `internal/pipeline` | 部署编排器 | 阶段顺序、并行限流、停止信号、结果汇总 |
| 存储 | `internal/store` | Repository / DAO | SQL 读写、事务、凭据加密存储；不包含界面逻辑 |
| SSH/SFTP | `internal/ssh` | 远程连接服务 | 连接池、认证、host key、远程命令、文件上传 |
| 构建 | `internal/build` | 策略插件接口 | 新增构建后端 = 实现 `Plugin` 并注册 |
| 模型 | `internal/model` | POJO / DTO | 跨层数据结构，字段首字母大写表示导出 |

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
5. 产物匹配：`internal/artifact/artifact.go`。
6. 远程上传/命令：`internal/ssh/`。
7. 持久化：`internal/store/`。

## 环境

- Go 1.27.3（开发机工具链：`D:\code_de\go`，GOPATH：`D:\code\go`）
- 依赖经 `goproxy.cn` 拉取；`go.mod` 中 mygo 通过 `replace` 指向本地缓存可用的 fork。

## 构建与运行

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
```

## 打包

与 Rust 版同款脚本：`package.bat`（双击）或 `package.ps1`（命令行）。

```powershell
.\package.ps1              # 构建 + 收集到 dist\deploy-toolkit-go\ + 压缩为 dist\deploy-toolkit-go-v<版本>-windows-x64.zip
.\package.ps1 -SkipBuild   # 跳过构建，用 build\ 现有产物打包
.\package.ps1 -NoZip       # 只整理 dist 目录
.\package.ps1 -NoOpen      # 结束后不自动打开 dist
.\package.ps1 -DryRun      # 只打印计划动作
.\package.ps1 -Publish     # 构建打包 + 提交 + push + tag + GitHub Release（首次需 -Remote <git 地址>）
```

- 脚本会自动定位 Go 工具链（`D:\code_de\go` 或 `PATH` 中的 `go`），并补默认 `GOPATH` / `GOPROXY`。
- 版本号取自 `mygo.json`，经 `-ldflags "-H windowsgui -X deploy-toolkit-go/internal/updater.Version=v<版本>"` 注入程序；`-H windowsgui` 用于关闭启动时的控制台窗口。
  压缩包命名（`-windows-x64.zip`）与 `internal/updater` 的更新检查后缀一致，zip 根目录直接放 `deploy-toolkit-go.exe`（GUI）与 `dtk.exe`（控制台 CLI，用于命令行与定时任务）。

## 数据目录与兼容

沿用原 Rust 版数据目录，直接复用已有数据库、master key、known_hosts 与运行日志：

```
~/.deploy-toolkit-rs/
  deploy-toolkit-rs.db   SQLite（含主机/配置/条目/运行记录/定时任务/设置）
  .master.key            32 字节主密钥（AES-256-GCM）
  known_hosts            TOFU 主机密钥
  logs/dtk.log           软件自身运行日志（当天，按天/5MB 滚动归档为 dtk.log.<日期>）
  logs/crash.log         Go 运行时未捕获崩溃堆栈（下次启动自动转存到 dtk.log 并清空）
  logs/runs/*.log        各次部署运行日志
```

- 软件自身日志（`dtk.log*`、`crash.log*`）**最多保留 3 天**，启动时与滚动时自动清理；用于排查闪退/崩溃。
- 主线程 panic 由 `logging.RecoverAndExit` 直接写入 `dtk.log` 后以退出码 2 退出；后台 goroutine panic 等
  运行时致命错误由 Go 运行时写入 `crash.log`，下次启动时自动转存进 `dtk.log`。
- 设置页的「运行日志保留天数」只作用于部署运行日志 `runs/*.log`（默认 14 天）。

## 界面

界面顶部为三个页签：**部署配置 / 主机管理 / 设置**（刷新与检查更新按钮已移除，检查更新位于设置页底部）。

- **部署配置**：支持卡片 / 列表两种展示方式（默认卡片）；每条配置提供 部署 / 重启 / 打包 / 详情 →。
- **配置详情页**（点击「详情 →」进入）：
  - 顶部信息卡：返回、配置名与运行状态徽章、run ID、项目目录（可复制）、最新日志（查看日志 / 产物目录）。
  - 操作栏：部署（可勾选跳过构建）/ 重启 / 上传 / 打包 / 停止（运行中显示）/ 保存配置；重启、上传需在内联面板勾选目标主机，打包仅做本地构建。
  - **日志**：部署过程日志 + 远程日志子标签（`+ 日志` 打开日志源、`日志配置` 增删日志源、`×` 关闭 tail）；支持过滤、自动滚动、最新、暂停/继续、下载（导出到数据目录 `exports/`）、清屏。
  - **配置详情**：基础信息保留名称、项目目录（支持文件夹选择）、构建 goal、构建选项、构建线程；部署目标按产物分组，支持搜索主机、多选批量加入目标，并逐台填写远程目录。
  - **历史**：该配置的运行记录，支持查看日志 / 删除。
  - **定时任务**：新增（6 段 Cron 校验）/ 启停 / 删除，修改后自动重载调度器。
- **主机管理**：主机列表、连通性测试、新增/编辑/删除；密码与私钥口令加密保存。
- **设置**：主机密钥校验跳过、执行超时、Maven 路径、JAVA_HOME、守护进程堆上限、构建后停 mvnd 守护进程、日志保留天数、远程环境前缀、登录 shell，以及**版本更新**（检查更新 / 下载更新）。
- Maven 提速参数：`-DskipTests`、`-T` 并行度、构建缓存、离线构建均在各部署配置的「构建选项」中单独设置；设置页的堆上限对 mvnd 传 `-Dmvnd.maxHeapSize`、对普通 mvn 并入 `MAVEN_OPTS -Xmx`；构建缓存扩展属性 `-Dmaven.build.cache.enabled=true` 需项目 `.mvn/extensions.xml` 声明 `org.apache.maven.extensions:maven-build-cache-extension` 后才生效。

## 已实现 / 待办

已实现：后端流水线、SQLite 存储与凭据加密、SSH 连接池与 SFTP、Maven 构建、产物匹配、定时调度、Webhook、更新检查、日志清理，以及顶部页签导航、卡片/列表部署配置页、配置详情页（日志 / 配置详情 / 历史 / 定时任务）、远程日志 tail 面板、设置页版本更新。

待办（后续迭代）：
- 产物品目 / 主机目标的可视化编辑器与 `.deploy.yml` 导入导出入口。
- 远程文件选择器（浏览远程目录挑选日志文件）。
- 更新包一键替换与重启（当前仅下载并解压，需手动替换可执行文件）。
- Windows 系统通知 Toast（当前降级为应用内提示条）。
- 更多构建插件（Gradle / NPM / Go / Python）。
- 界面自动化截图与端到端验证。
