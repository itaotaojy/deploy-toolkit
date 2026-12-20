# UI 设计说明：通知 / 多技术栈构建 / Windows 服务模式 / 插件市场

> 版本：v1.0（2026-12-20）
> 输入：`docs/func-design-scope4.md`、`docs/task-plan.md`
> 实现载体：MyGo 声明式 UI（`github.com/sorrycc/mygo`），每帧根据 `App` 状态重建；窗口 1360×860，可缩放。
> 本文档是四个模块**编码前的 UI 基线**：先有本设计，再实现页面；后续新增控件/弹窗/状态必须先回写本文档。

---

## 1. 设计原则与现有设计令牌

### 1.1 原则

1. **沿用现有视觉语言**：不引入新的设计体系。卡片、按钮、标签、表单行全部复用 `internal/ui/theme.go` 中的辅助函数与 `appPalette` 令牌，深浅色主题自动适配。
2. **设置页按“能力域”分组**：每个分组一张卡片（`p.card`，内边距 18×20，间距 12），卡片头为 `sectionTitle`（图标 + 标题 + 一行说明 + 右侧主操作）。
3. **重操作二次确认、危险操作红色**：安装/卸载服务、删除渠道/插件用 `btnDanger` + 说明弹窗或二次点击确认；删除类按钮不与主按钮相邻。
4. **空状态必须给出下一步**：`emptyState` 展示图标、标题、说明与一个主操作按钮。
5. **文案统一中文**：按钮 2–4 字，标题简短，说明句不加句号堆叠；技术词首次出现时用中文括注。

### 1.2 复用令牌（`theme.go` / `paletteFor`）

| 用途 | 令牌 / 辅助 |
|---|---|
| 页面背景 / 卡片 / 凹陷区 | `p.Canvas` / `p.card(...)` / `p.inset(...)` |
| 主文字 / 次要 / 弱化 | `p.Text` / `p.TextSecondary` / `p.TextMuted` |
| 强调 / 成功 / 警告 / 危险 | `p.Accent` `p.AccentSoft` / `p.Success` `p.SuccessSoft` / `p.Warning` `p.WarningSoft` / `p.Danger` `p.DangerSoft` |
| 标签 | `chip(c, key, text, fg, bg, dot)` |
| 按钮 | `appBtn(c, p, key, label, btnOpts{kind, icon, tip, disabled, small})`，kind ∈ `btnPrimary / btnSecondary / btnGhost / btnDanger` |
| 表单行 | `formCol(c, p, key, label, hint, control)`；详情页内用 `a.detailField(c, t, label, control)`（左标签宽 110） |
| 页面 / 分区标题 | `pageTitle` / `sectionTitle(c,p,key,title,subtitle,icon)`；`emptyState(c,p,key,icon,title,desc)` |
| 图标 | `icons.go` 已有 `iconLayers/iconPlay/iconPackage/iconRefresh/iconPlus/iconTrash/iconPencil/iconServer/iconSliders/iconShield/iconFile/iconCheck/iconInfo/iconWiFi` 等；新增用 `mustIcon(<lucide path>)` |

### 1.3 布局尺度

- 设置页：`ui.Scroll` + 最大宽 1080 居中列，卡片之间 `Gap(16)`。
- 卡片内列表行：高约 56，左图标块 34×34 圆角 8（`p.Inset` 底），中间两行（标题 13.5 加粗 / 说明 11.5 弱化），右侧操作按钮 `small: true`。
- 弹窗：`ui.Modal(c, &open, ...)`，宽约 520–560，标题 15 加粗，正文 13，底部右对齐按钮组。
- 等宽内容（URL、命令、标识）：`FontFamily` 等宽 + `SingleLine()` + 中间省略。

---

## 2. 信息架构（IA）变更

```
顶部导航（topNav，4 项）
├── 部署配置   navTab=0   现有首页（不变）
├── 主机管理   navTab=1   现有（不变）
├── 插件       navTab=2   ★新增：已安装 + 插件市场
└── 设置       navTab=3   现有设置页（原 navTab=2 顺延）
    ├── 外观（现有）
    ├── 基础设置（现有）
    ├── 系统通知（现有 notifyCard，扩展「Toast」选项）
    ├── ★通知渠道（新增）：渠道列表 + 内联表单 + 发送记录
    ├── ★后台服务（新增）：服务状态 + 生命周期操作
    ├── 更新（现有）
    └── 应用日志（现有）

配置详情页（detailState.tab，5 个页签）
├── 日志        tab=0（现有）
├── 配置详情    tab=1（现有，★构建类型区改为按类型动态渲染）
├── 历史        tab=2（现有）
├── 定时任务    tab=3（现有）
└── ★通知       tab=4（新增）：该配置的通知规则
```

导航实现注意：`topNav` 的 `labels` 数组改为 4 项；左右两侧占位宽度（258/278）保持不变即可居中；`App.view` 的 `switch a.navTab` 增加 `case 2` 插件页、`case 3` 设置页。

---

## 3. 模块一：构建后通知（P1）

### 3.1 设置页「通知渠道」卡片

位置：紧跟在现有「系统通知」卡片之后、「更新」卡片之前。

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [🔔] 通知渠道                                                  [＋ 新增渠道]   │
│      部署/构建结束后推送到钉钉、企业微信、飞书或自定义 Webhook                    │
│                                                                              │
│ ┌──────────────────────────────────────────────────────────────────────────┐ │
│ │ [钉] 运维告警群            [钉钉] [Markdown] [@所有人]        [测试][编辑][删] │ │
│ │      https://oapi.dingtalk.com/robot/send?access_token=****   已启用  ●──  │ │
│ ├──────────────────────────────────────────────────────────────────────────┤ │
│ │ [飞] 发布通知               [飞书] [Text]                        [测试][编辑][删] │ │
│ │      https://open.feishu.cn/open-apis/bot/v2/hook/****        已停用  ○──  │ │
│ └──────────────────────────────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────────────────────────────┘
```

结构要点：

- 卡片头：`sectionTitle(..., "通知渠道", "部署/构建结束后推送到钉钉、企业微信、飞书或自定义 Webhook", iconWifi)`，右侧 `appBtn(... "新增渠道", btnOpts{kind: btnPrimary, icon: iconPlus, small: true})`。
- 渠道列表放在 `p.inset(...)` 容器内，每行之间 1px `p.Divider` 分隔。
- 每行：
  - 左侧图标块 34×34：按类型显示 `钉 / 企 / 飞 / W` 首字（`firstLetter` 风格）或对应图标；背景 `p.Inset`，文字 `p.Accent`。
  - 标题行：名称（13.5 / 600）；后面跟 `chip`：类型（钉钉/企业微信/飞书/Webhook，`AccentSoft` 底）、消息格式（Text/Markdown，`NeutralSoft` 底）、若 `at_all` 为真再加「@所有人」chip（`WarningSoft` 底）。
  - 副标题行：掩码 URL（等宽 11.5 `TextMuted`，`SingleLine`，中间省略）；若配置了加签密钥，追加 `· 已加签`。
  - 右侧：启用状态（`Switch` 或文案「已启用/已停用」+ `chip` 绿/灰）；操作按钮 `测试`（`btnSecondary small`，图标 `iconPlay`）、`编辑`（`btnGhost small`，图标 `iconPencil`）、`删除`（`btnDanger small`，图标 `iconTrash`）。测试中按钮禁用并显示「发送中…」。
- **空状态**：渠道列表为空时，`p.inset` 内显示居中说明「尚未配置通知渠道」+ 一行弱化文案「添加钉钉、企业微信、飞书机器人或自定义 Webhook，部署结束后自动推送结果」+ 主按钮「新增渠道」。
- **删除确认（二次点击）**：第一次点击「删除」→ 该行按钮变为红色「确认删除」，同时 `a.toast("再次点击「确认删除」将移除该渠道", true)`；8 秒无操作或点击其他行自动复位；再次点击才真正删除并 `a.toast("已删除通知渠道", true)`。
- **启用开关**：切换即持久化（`enabled`），`a.invalidate()` 刷新；无需保存按钮。

### 3.2 新增 / 编辑渠道（内联表单）

不弹模态，直接在渠道列表下方展开 `p.inset` 表单（减少对主列表的遮挡，字段少）。

```
┌─ 新增通知渠道 ──────────────────────────────────────────────────────────────┐
│ 名称        [ 运维告警群                         ]                            │
│ 类型        [ 钉钉机器人 ▾ ]   消息格式 [ Markdown ▾ ]                        │
│ 消息地址    [ https://oapi.dingtalk.com/robot/send?access_token=...       ]   │
│             提示：钉钉群机器人 → 群设置 → 机器人 → 自定义机器人，复制 Webhook 地址 │
│ 加签密钥    [ SEC...（可选，钉钉/飞书机器人开启「加签」后填写）              ]   │
│ ☑ 启用渠道        ☐ 消息中 @所有人（仅钉钉/企微/飞书有效）                      │
│                                                    [ 取消 ]  [ 保存 ]  [ 保存并测试 ] │
└──────────────────────────────────────────────────────────────────────────────┘
```

字段规则：

| 字段 | 控件 | 校验与行为 |
|---|---|---|
| 名称 | `TextInput`，必填，≤40 字 | 去首尾空格；空 → 行下错误「请输入渠道名称」；与已有渠道重名（编辑时排除自身）→「已存在同名渠道」 |
| 类型 | `Select`：钉钉机器人 / 企业微信机器人 / 飞书机器人 / 自定义 Webhook | 切换类型时地址提示文案同步变化；编辑时类型不可改（置灰） |
| 消息格式 | `Select`：Text / Markdown | Webhook 类型下等价于 `text` / `markdown` 字段 |
| 消息地址 | `TextInput`，新增必填；编辑留空表示保持不变 | 必须以 `https://` 或 `http://` 开头；类型与域名明显不符时给黄色提示「该地址不像钉钉机器人地址，确认继续？」但不阻断（允许反向代理） |
| 加签密钥 | `TextInput`（密码样式或明文可选，默认明文便于粘贴核对），可选；编辑留空保持不变，勾选「清除密钥」才清除 | 飞书/钉钉开启加签时必填；企微不显示该项（隐藏） |
| 启用渠道 | `Checkbox`，默认勾选 | — |
| @所有人 | `Checkbox`，默认不勾选 | Webhook 类型隐藏 |

错误展示：字段下方 11.5 `p.Danger` 文案；保存时仅展示首个错误并把焦点留在该字段；校验不通过不关闭表单。

按钮行为：

- **取消**：收起表单并丢弃未保存内容。
- **保存**：校验 → `store.UpsertNotifyChannel` → 关闭表单 → 重新加载列表 → `a.toast("通知渠道已保存", true)`。
- **保存并测试**：同保存，成功后自动触发一次测试发送（等同点击「测试」）。
- 编辑时表单标题为「编辑通知渠道」，地址 placeholder 为「留空保持不变（当前：https://...****）」。

### 3.3 测试发送与反馈

- 点击「测试」：若渠道未启用也允许测试；按钮进入禁用态「发送中…」。
- 后台 goroutine 调用 `notify.SendChannel(ctx 10s)`，完成后经 `a.post(...)` 回到主线程：
  - 成功：`a.toast("测试消息已发送（钉钉 HTTP 200）", true)`；
  - 业务码失败：`a.toast("测试失败：errcode=310000 签名校验失败", false)`；
  - 网络失败：`a.toast("测试失败：请求超时 / 无法连接", false)`。
- 测试消息正文：标题「【Deploy Toolkit】测试通知」，正文「这是一条来自 Deploy Toolkit 的测试消息。\n渠道：<名称>\n时间：YYYY-MM-DD HH:mm:ss」。

### 3.4 发送记录（设置页子卡片，T-N-07 实现）

位于通知渠道卡片下方，标题「通知记录」，副标题「最近的渠道发送结果，保留 100 条」。

- 顶部筛选：状态分段 `全部 / 成功 / 失败`。
- 列表列：时间（MM-DD HH:mm:ss）｜渠道名 ｜ 事件 ｜ 状态 `chip`（成功绿 / 失败红 / 重试中黄）｜ 错误摘要（单行省略）。
- 失败行右侧「重发」按钮（`btnGhost small`）。
- 空状态：「还没有通知记录」。

### 3.5 系统通知卡片（现有扩展，T-N-08）

现有 `notifyCard` 的三段控件「应用弹窗 / Windows 弹窗 / 关闭」扩展为四段：

`应用弹窗 ｜ Windows 弹窗 ｜ 系统 Toast ｜ 关闭`

- 新增 `notify_mode = toast`：Windows 10/11 右下角系统横幅通知（WinRT Toast，经 PowerShell 脚本或 COM 激活器），失败时自动回落为 `popup` 并记日志；
- 说明文案：「系统 Toast：通过 Windows 通知中心弹出横幅，不抢焦点、不打断操作；系统关闭通知或发送失败时自动回退为 Windows 弹窗。」
- 服务模式下该分段控件整体置灰并显示说明「服务模式下无桌面会话，系统通知不生效」（T-S-07）。

### 3.6 配置详情「通知」页签（T-N-05）

`detailTabs` 增加第 5 项「通知」，位置在「定时任务」之后。

```
配置详情 › 通知
┌──────────────────────────────────────────────────────────────────────────────┐
│ 通知规则                                                                      │
│ ┌──────────────────────────────────────────────────────────────────────────┐ │
│ │  ☑ 任务失败时通知    渠道：[ 全部已启用渠道 ▾]   模板：[ 默认失败模板 ▾]       │ │
│ │  ☐ 任务成功时通知    渠道：[ 运维告警群 ▾]       模板：[ 默认成功模板 ▾ ]       │ │
│ │  ☐ 定时任务跳过/超时   渠道：[ ... ]             模板：[ ... ]               │ │
│ └──────────────────────────────────────────────────────────────────────────┘ │
│ 说明：未配置规则时使用全局默认（失败必发、成功不发）。                             │
└──────────────────────────────────────────────────────────────────────────────┘
```

- 每个事件一行：`Checkbox`（开/关）+ 渠道多选（`Select`：全部已启用渠道 / 指定渠道…，指定时展开渠道 chips 可点选）+ 模板下拉（内置模板 + 自定义）。
- 没有全局渠道时：区域整体显示 `emptyState`「尚未配置通知渠道」+ 按钮「去设置页配置」（点击切到设置页）。
- 模板预览：选中模板后在其下方 `p.inset` 显示渲染示例（等宽 11.5，最多 6 行）。

---

## 4. 模块二：多技术栈构建（P2）

### 4.1 配置表单：构建区动态渲染（T-B-01，Iter 3 定稿）

位置：`detailConfigTab`「基础信息」卡片内，名称 / 项目目录之后，部署目标卡片之前。构建参数采用**模式驱动（schema-driven）**：每个构建插件通过 `ConfigSchema()` 声明字段（`bool / enum / int / string / list / map`），UI 按字段类型统一渲染，不再为每种工具手写一套控件。

**识别与切换**

| 控件 | 位置 | 行为 |
|---|---|---|
| 项目目录 +「浏览」 | 基础信息 | 选择目录后自动执行一次识别（`build.Detect`，扫描根目录及最多 3 层子目录，跳过 `node_modules/.git/vendor/target/dist`） |
| 「重新识别」按钮 | 项目目录行右侧 | 手动重新识别；未填目录时 toast「请先填写项目目录」 |
| 识别结果条 | 项目目录下一行（`p.inset`） | 单候选：`识别到：Gradle（build.gradle.kts）· 已应用建议`；多候选：`识别到 N 个构建工具` + `Select` 候选（`类型 · 相对目录`）+「应用建议」按钮；无候选：`未识别到常见构建工具，可手动选择构建类型` |
| 构建类型 | `Select` | 选项来自 `build.All()`：`Maven / Gradle / Go / NPM / Python`；切换类型时按新插件 schema 初始化默认值（Maven 保留原有 goal/选项/线程表单） |
| 建议产物行 | 构建字段下方（`p.inset` 细条或 hint 文本） | `默认产物：<ArtifactHint()>`，如 `dist/**`、`build/libs/*.jar`、`bin/*`；识别后同步展示 `建议产物：…`，用户可复制到部署目标的产物 glob |

**Maven（原有表单保持不变）**：构建 goal、构建选项（跳过测试 / 上传前备份 / 构建缓存 / 离线构建）、构建线程。

**新四类插件动态表单**（字段清单以 `build.Plugin.ConfigSchema()` 为准，字段中文标签与控件映射）：

| 字段类型 | 控件 | 交互约定 |
|---|---|---|
| `bool` | `Checkbox` | 写回布尔值 |
| `enum` | `Select` | 选项来自 `Field.Options`，默认 `Field.Default` |
| `int` | `NumberInput`（带 Min/Max） | 0 或空表示跟随工具默认；越界在保存时 toast 校验错误 |
| `string` | `TextInput` | placeholder 提示示例 |
| `list` | `TextInput` | 逗号或换行分隔；保存时拆为 `[]string` |
| `map` | `TextInput`（多行） | 每行 `KEY=VALUE`，用于插件 `env`；保存时解析为 `map[string]string`，格式错误 toast `「环境变量」第 N 行格式应为 KEY=VALUE` |

表单布局：两列栅格（`formCol`），每列宽约 50%，标签在上、控件在下；`bool` 字段可与相邻项同行；每个字段下方一行 11.5px 灰字 hint（来自 `Field.Hint`）。全部字段写入 `deploy_configs.build_options`（JSON），与 Maven 旧列互不影响。

各插件字段（与 `docs/func-design-scope4.md` 2.4 一致，均含通用 `working-directory / timeout(分钟) / env / extra-args`）：

- **Gradle**：`tasks`(list, 默认 `build`)、`skip-tests`、`parallel`、`max-workers`(int 1–64)、`offline`、`no-daemon`(默认开)、`configuration-cache`、`heap`、`project-dir`、`args`(list)。
- **Go**：`packages`(list, 默认 `./...`)、`output`、`ldflags`、`flags`(list)、`env`(map)、`run-tests`、`test-args`(list)、`mod-mode`(enum `default/vendor/readonly`)、`auto-toolchain`(默认开)、`extra-args`(list)。
- **NPM**：`pm`(enum `auto/npm/pnpm/yarn`)、`install-cmd`、`run`(默认 `build`)、`test-script`、`workspace`、`registry`、`args`(list)、`cache`(默认开)、`node-version-min`、`extra-args`(list)。
- **Python**：`python`、`auto-venv`(默认开)、`installer`(enum `pip/uv/poetry`)、`requirements`、`install-args`(list)、`build-cmd`、`test-cmd`、`cache`(默认开)、`extra-args`(list)。

**保存校验**：保存配置时 `build.OptionsFromForm` 做类型/范围/枚举校验，失败 toast 具体字段名且不落库。

### 4.2 设置页「工具链」卡片（T-B-07）

在「基础设置」卡片之后新增独立卡片「工具链」（沿用 `p.card` + `sectionTitle(..., "工具链", "指定各构建工具的位置；留空自动探测（wrapper / PATH）", iconSliders)`），「基础设置」内的 Maven 路径 / JAVA_HOME / 堆上限保持原位。

每行结构（`ui.Row`，高约 44）：工具名（宽 90）｜路径 `TextInput`（`Grow(1)`，placeholder「留空自动探测（wrapper / PATH）」）｜结果文本（最宽 260，单行省略，带 Tooltip）｜「检测」按钮（`btnSecondary small`）。

| 工具 | 设置键 | 检测命令 | 结果示例 |
|---|---|---|---|
| Gradle | `gradle_path` | `gradle --version`（或配置指向的路径） | `✓ Gradle 8.7` / `✗ 未找到 Gradle（已尝试…）` |
| Go | `go_path` | `go version` | `✓ go version go1.22.3 windows/amd64` |
| Node.js | `node_path` | `node --version` | `✓ v20.11.0` |
| Python | `python_path` | `python --version` | `✓ Python 3.11.4` |

- 点击「检测」：`a.send(&events.ProbeToolchainCmd{Kind, Path})` → 后台探测（5–8s 超时）→ `ToolchainProbeResult{Kind, OK, Message}` → 更新该行结果文本并 toast；结果不持久化。
- 修改路径后需点击「保存设置」，与基础设置共用底部保存按钮。

### 4.3 新建配置：项目识别（轻量）

不新增独立向导弹窗：新建配置进入详情页后，在「项目目录」填入或浏览选择目录即自动识别，结果条与「应用建议」按钮即 4.1 所述；「应用建议」回填构建类型、该类型默认选项与建议产物提示。识别不到时不阻塞保存。

---

## 5. 模块三：Windows 服务模式（P3）

### 5.1 设置页「后台服务」卡片（T-S-01，Iter 4 定稿）

位置：通知记录卡片之后、版本更新卡片之前。**仅 Windows 显示**（其他平台显示一行说明「当前系统不支持 Windows 服务模式」）。

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [⚙] 后台服务                                                                  │
│     以 Windows 服务方式常驻运行，关闭窗口或注销后定时任务照常执行                  │
│                                                                              │
│ ┌──────────────────────────────────────────────────────────────────────────┐ │
│ │ ● 运行中   服务 DeployToolkit · 延迟自动 · LocalSystem                     │ │
│ │   数据目录 C:\ProgramData\DeployToolkit                                   │ │
│ │   v0.9.0 · PID 4820 · 已运行 3h12m · 服务模式下系统通知不可用               │ │
│ │              [ 查看服务日志 ] [ 停止服务 ] [ 重启服务 ] [ 卸载服务 ]        │ │
│ └──────────────────────────────────────────────────────────────────────────┘ │
│ [开关] 开机自动启动（延迟启动）   修改后立即应用到已安装的服务                     │
│ 提示：安装/卸载/启停需要管理员权限，点击后系统将弹出 UAC 确认。                     │
└──────────────────────────────────────────────────────────────────────────────┘
```

- 状态区（内嵌浅色面板）：状态点 + 加粗状态词 + 一行元信息（服务名 · 启动类型 · 运行账户），第二行数据目录（`单行省略 + Tooltip`），运行中/已停止时追加 ready 信息（版本 · PID · 已运行时长）。
- 状态来源：`ServiceStatusResult`（`winservice.Query` + `service.ready`），进入设置页、每次操作后自动查询；「启动中 / 停止中」时禁用按钮并在 1.5s 后自动重查（最多 20 次）。

| 状态 | 状态点 | 按钮组（左→右） | 辅助文案 |
|---|---|---|---|
| 未安装 `not_installed` | 灰 | `安装为 Windows 服务`（主） | 安装后由服务托管执行，数据默认迁移到 `C:\ProgramData\DeployToolkit` |
| 已停止 `stopped` | 灰 | `查看服务日志`、`启动服务`（主）、`卸载服务`（危险） | 服务未运行，当前由桌面程序接管 |
| 启动中 / 停止中 `start_pending/stop_pending` | 黄 | 按钮全部禁用 + 「处理中…」 | 等待服务状态变更… |
| 运行中 `running` | 绿 | `查看服务日志`、`停止服务`、`重启服务`（主）、`卸载服务`（危险） | 服务模式下系统通知（Toast/弹窗）不可用；桌面端为只读管理前端 |
| 异常 `error/paused` | 红 | `查看服务日志`、`重启服务`（主）、`卸载服务`（危险） | 红色提示：服务状态异常，建议查看服务日志或 Windows 事件日志（来源 DeployToolkit） |
| 非 Windows | — | — | 当前系统不支持 Windows 服务模式 |

- 开关行：`开机自动启动（延迟启动）`，绑定启动类型 `delayed_auto ↔ manual`；未安装时置灰并提示「安装服务后可用」，切换即调用提权 CLI `dtk service set-start <auto|manual>`。
- 确认弹窗（自绘 `overlay` 风格，居中 520px 卡片）：
  - **安装**：标题「安装后台服务」；展示服务名 `DeployToolkit`、数据目录 `C:\ProgramData\DeployToolkit`、复选项「迁移当前桌面数据（数据库 / 密钥 / 主机指纹 / 日志，不删除原数据）」默认勾选、启动类型（延迟启动 / 手动）、运行账户（LocalSystem / LocalService）；按钮「取消 / 安装并启动」。底部提示「需要管理员权限，点击后在系统弹窗中确认」。
  - **卸载**：标题「卸载后台服务」；正文「服务将被停止并移除，数据目录 `C:\ProgramData\DeployToolkit` 默认保留。」；复选项「同时删除数据目录」默认不勾（勾选后按钮变为「卸载并删除数据」危险态）；按钮「取消 / 卸载」。
  - 操作进行中：主按钮文案「处理中…」禁用，完成后关闭弹窗、`toast` 结果并刷新状态。
- 运行中横幅（全局，位于顶栏下方、页面内容之上）：服务运行中且 GUI 处于桌面数据目录时显示
  `ⓘ 后台服务运行中（DeployToolkit）· 部署与定时任务由服务执行；桌面端为只读管理前端，系统通知不可用`，右侧链接按钮「查看服务设置」切到设置页。
- 写操作拦截：服务运行中编辑配置 / 主机 / 设置 / 定时任务 / 通知渠道时 `toast` 提示「后台服务运行中，请先停止服务后再修改」，不落库。
### 5.2 托盘与退出（T-S-08）

- 设置页服务/通知卡片下方增加「关闭窗口行为」分段：`最小化到托盘（推荐）` / `退出应用（不推荐）`。
- 最小化到托盘后：任务栏图标隐藏，托盘图标左键还原窗口，右键菜单：`打开主窗口 / 暂停定时任务 / 立即执行全部… / 退出`。
- 退出时若有任务运行中：弹窗「有 2 个任务正在执行，退出将中断它们」，按钮「取消 / 最小化到托盘 / 仍然退出」。

### 5.3 CLI（非 UI，约定输出）

```
> dtk service install     安装并启动 Windows 服务
> dtk service status      输出状态（--json 给 GUI 解析）
> dtk service uninstall   停止并移除服务（保留数据）
> dtk run                  在当前控制台进程内以 headless 方式运行
```

---

## 6. 模块四：插件市场（P4，Iter 5 定稿）

> 实现载体：`internal/ui/plugins_page.go` + `internal/ui/plugin_ui.go`（插件页、详情/安装/卸载/错误弹窗）+ `internal/ui/detail_plugin_steps.go`（配置详情「插件步骤」卡片）。
> 与功能设计 4.7 的差异说明：详情用**模态弹窗（宽 680）**代替右侧抽屉，复用 `ui.Modal` 的遮罩/ESC 关闭，避免自绘抽屉的动画与焦点管理；README 以纯文本（保留换行）展示，不做 Markdown 富文本渲染；「插件步骤」参数用 JSON 文本框（`{"image":"..."}`）代替自动表单（F-P16 自动表单为 P1 未做）。

### 6.1 顶部导航「插件」页签

```
顶部导航：  部署配置   主机管理   插件   设置
```

- `navTab=0` 部署配置、`1` 主机管理、`2` 插件、`3` 设置（设置页由 2 顺延为 3；全局「查看服务设置」横幅跳 `navTab=3`）。
- 切到插件页时首次加载：主线程读已安装列表（SQLite `plugins` 表）与索引缓存（`plugin_index_cache` / `plugins/index-cache.json`）；**不自动联网**，只有点击「刷新索引」才请求网络。

### 6.2 插件页布局

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ 插件                                                                          │
│ 为部署流水线安装额外能力：构建、通知、测试等插件                                 │
│                                                                              │
│ [🔍 搜索插件名称、ID 或关键词          ]   [全部][官方][已验证][社区]   [刷新索引] │
│                                                                              │
│ 已安装（2）                                                                    │
│ ┌──────────────────────────────────────────────────────────────────────────┐ │
│ │ [图] docker-build   docker-build@1.0.0      [官方] [已启用 ●──]  [详情][卸载] │ │
│ │      构建并推送 Docker 镜像 · 作者 deploy-toolkit                            │ │
│ ├──────────────────────────────────────────────────────────────────────────┤ │
│ │ [图] feishu-notify  feishu-notify@0.3.1     [社区] [已启用 ○──]  [详情][卸载] │ │
│ └──────────────────────────────────────────────────────────────────────────┘ │
│                                                                              │
│ 插件市场（18）                                                                 │
│ ┌──────────────┐ ┌──────────────┐ ┌──────────────┐                          │
│ │ [图]         │ │ [图]         │ │ [图]         │                          │
│ │ docker-build │ │ golang-lint  │ │ s3-upload    │                          │
│ │ 构建并推送    │ │ Go 静态检查  │ │ 上传产物到 S3 │                          │
│ │ [官方] 1.0.0 │ │ [已验证]     │ │ [社区]       │                          │
│ │     [安装]   │ │     [安装]   │ │   [已安装 ✓]  │                          │
│ └──────────────┘ └──────────────┘ └──────────────┘                          │
└──────────────────────────────────────────────────────────────────────────────┘
```

要点：

- **页面头**：`pageTitle("插件", "为部署流水线安装额外能力：构建、通知、测试等插件")`。
- **工具条**：搜索框 `ui.TextInput` 绑定 `pluginQuery`（占位「搜索插件名称、ID 或关键词」，按名称/描述/作者子串不区分大小写过滤，纯内存过滤无需去抖）；tier 分段 `ui.SegmentedBase` 四段「全部 / 官方 / 已验证 / 社区」（`pluginTier` = `"" | official | verified | community`）；「刷新索引」（`btnSecondary small` + `iconRefresh`，`pluginIndexLoading` 时禁用并显示「刷新中…」，完成 toast「索引已更新（N 个插件）」）；「安装本地包」（`btnSecondary small` + `iconFolder`，主线程 `mygo.Dialog.Open` 选择 `.tar.gz / .tgz`，随后走市场安装相同的计划→确认流程，来源显示「本地包」）。
- **索引元信息行**：加载后显示 `索引已是最新 · 最近刷新 <fetchedAt>`；若为缓存回退（网络失败但本地有缓存）显示 `p.WarningText`：「索引刷新失败：<原因>（当前显示 <fetchedAt> 的缓存）」。
- **已安装区**（无已安装时整块隐藏）：`p.card` 内 `p.inset` 列表行（1px `p.Divider` 分隔），左图标块 34×34（`p.Inset` 底，`iconPackage` 或名称首字母）；标题行：名称（13.5 / 600）+ `name@version` chip（等宽 11.5）+ tier chip + kind chip（步骤/构建器/通知）+ 有更新时 `WarningSoft` chip「可升级 x.y.z」；副标题行：描述（11.5 `TextMuted` `SingleLine` + tooltip）+ `· 来源 <source>` + `· 最近使用 <last_used_at 或 未使用>`；禁用时追加红色 chip「已禁用」；右侧：启用 `ui.Switch`（切换即发 `PluginSetEnabledCmd`，受 `writeBlocked` 拦截）、按钮「详情」`btnGhost small`、「升级」`btnPrimary small`（仅有更新时）、「卸载」`btnDanger small`。
- **市场卡片网格**：`ui.Row(...).Wrap().Gap(12)`，卡片 `MinWidth(300).Grow(1).Basis(300)` 三列随宽度换行：顶行图标块 36×36 + 名称（13.5 加粗）+ 作者/`name`（等宽 11 弱化）；中部描述两行截断（11.5 `TextSecondary`，tooltip 全文）；底行 tier chip + `v<latest>`，右侧按钮：未安装「安装」`btnPrimary small`、已安装「已安装 ✓」禁用 `btnGhost small`、有更新的旧版本「升级」`btnPrimary small`；安装中「安装中…」禁用；底行同时提供「详情」`btnGhost small` 打开详情弹窗（实现采用显式「详情」按钮而非整卡点击：卡片为纵向 Column，避免嵌套交互区）。
- **空状态**：
  - 搜索/筛选无结果：`emptyState(iconGrid, "没有匹配的插件", "换个关键词或清空筛选条件")` + 按钮「清空筛选」（重置 `pluginQuery`/`pluginTier`）。
  - 索引为空且无缓存：`emptyState(iconWifi, "插件市场暂不可用", "无法获取插件索引，请检查网络后重试；已安装的插件不受影响")` + 按钮「重试」。
  - 无已安装且市场为空：提示「可安装本地插件包（.tar.gz）」+「安装本地包」按钮。
- **错误条**：索引刷新失败时在工具条下方显示一行 `p.Danger` 文案「索引刷新失败：<原因>（当前显示 <fetchedAt> 的缓存）」（无缓存时为空状态，不显示错误条）。

### 6.3 插件详情弹窗

模态弹窗（宽 680，`ui.Modal`）：

```
┌──────────────────────────────────────────────────────────┐
│ [图] docker-build                             [关闭 ✕]     │
│      docker-build@1.0.0 · 官方 · 作者 deploy-toolkit       │
│      Apache-2.0 · 主页 ↗                                   │
│ ──────────────────────────────────────────────────────── │
│ 构建并推送 Docker 镜像到镜像仓库。                            │
│                                                          │
│ 输入（inputs）                                            │
│   image       镜像名（必填）                                 │
│   dockerfile  路径，默认 Dockerfile                         │
│ 权限（permissions）                                        │
│   [net] 访问网络  [docker] 调用 docker                      │
│                                                          │
│ 使用示例                                                   │
│ ┌──────────────────────────────────────────────────────┐ │
│ │ - name: 构建镜像                                      │ │
│ │   uses: docker-build@1.0.0                           │ │
│ │   with: { image: "registry/app:latest" }             │ │
│ └──────────────────────────────────────────────────────┘ │
│ 版本历史     1.0.0  2026-11-02   当前                       │
│                                         [ 卸载 ]  [ 安装 ] │
└──────────────────────────────────────────────────────────┘
```

- 权限用 `chip` 列出（`exec`/`network`/`fs-read`/`fs-write` 配 `WarningSoft` 底 + 中文释义，如 `exec 执行外部程序`）；无权限显示「不需要特殊权限」。
- 输入参数列表来自 `manifest.inputs`：字段名、类型、必填标记、说明、默认值、枚举。
- README 用纯文本（等宽、保留换行、最多 12 行，超出省略）；无 README 显示「无 README」。
- 数据来源：已安装用本地 `plugin.yaml` + `plugins` 记录；未安装用索引条目的 `manifest` / `readme` 可选字段。
- 版本下拉 `ui.Select`（含预发布；撤销版本显示「<ver>（已撤销）」并在下方用 `p.DangerText` 显示 `revokedReason`，主按钮禁用并提示「该版本已撤销，无法安装」）。
- 校验行：`sha256 <前 12 位>…` + 签名状态（`已验证` / `未签名` / 无索引信息时不显示）。
- 底部按钮：未安装「安装所选版本」`btnPrimary`；已安装当前版本「卸载」`btnDanger`；有更新时多一个「升级到 x.y.z」`btnPrimary`。

### 6.4 安装确认弹窗（权限确认）

点击「安装」（或「升级」）后弹出：

```
┌──────────────────────────────────────────────────────┐
│ 安装插件 docker-build                                  │
│                                                      │
│ 该插件将请求以下权限：                                   │
│   • 访问网络（net）                                     │
│   • 调用本机 docker 命令（docker）                       │
│                                                      │
│ 插件代码将在你的用户权限下运行，请确认来源可信。            │
│ 校验：sha256 3f9a…c21e · 签名 已验证（官方）              │
│                                                      │
│                        [ 取消 ]   [ 确认安装 ]          │
└──────────────────────────────────────────────────────┘
```

- 流程：点击安装 / 升级 / 本地包 → 发 `PluginPlanCmd` → 后台 `PlanInstall`（选版本、兼容/撤销/平台检查、准备清单）→ 回 `PluginPlanResult`；成功打开确认弹窗，失败打开错误弹窗（标题「无法安装插件」，红色原因 + 「关闭」）。
- 弹窗字段：名称@版本、来源（索引域名或「本地包」）、tier、权限清单（无权限显示「不需要特殊权限」）、`校验：sha256 <前 12 位>…`、签名状态、`Revoked` 警示、`UpgradeFrom` 旧版本提示；`AlreadyInstalled` 时显示「已安装该版本，确认将覆盖重装」+ 复选框「覆盖重装（--force）」（未勾选时确认按钮禁用）。
- 确认 → 发 `PluginInstallCmd`；`pluginInstalling` 时按钮禁用并显示「正在安装…」；成功 → 关闭弹窗、toast「插件 name@version 已安装」、重读已安装列表；失败 → 关闭确认弹窗并弹出错误弹窗「安装失败」+ 后台完整原因（哈希不匹配 / 签名无效 / 版本不兼容 / 平台不支持 / 解包异常等）。

### 6.5 卸载确认与引用检查 + 配置详情「插件步骤」卡片

**卸载**：点击「卸载」→ `PluginRemoveCmd{Name, Force:false}`；后台扫描全部配置的 `plugin_steps`：无引用直接删除并回 `PluginOpResult`；有引用回 `PluginRemoveBlocked{Name, Message, Refs}` → 弹确认弹窗「卸载插件 name」：正文「以下配置仍引用该插件：」+ 引用列表（`配置「cmdb」· 插件步骤 #1`），按钮「取消」「仍然卸载」`btnDanger`（重发 `Force:true`）。

**配置详情「插件步骤」卡片**（位于「部署目标」卡片之后、底部保存区之前）：
- 数据：`configForm.PluginSteps []pluginStepForm{Plugin, Version, ArgsJSON}`，载入时从 `cfg.PluginSteps` JSON 解析（`with` 回写为 JSON 文本）；保存时逐行校验：插件已安装且启用、版本 == 活跃版本、参数 JSON 合法且通过 `plugin.ValidateInputs`（填充默认值后保存）；不满足 toast 具体原因并中止保存（如「插件 docker-build 未安装，请先到插件页安装」）。
- 行结构：`#序号` + 插件 `Select`（已安装插件）+ 版本 `Select`（该插件已安装版本）+ 状态 chip（可运行 / 未安装 / 已禁用）+ 参数 JSON `TextInput`（等宽）+ 未安装时「安装」按钮（跳转插件页并打开该插件详情）+「删除」`btnGhost small`。
- 未安装引用（导入或旧配置）：行首红色 chip「未安装」、整行 `p.DangerSoft` 底 + 红色边框。
- 添加：`+ 添加插件步骤` `btnSecondary small`（默认第一个已启用插件）；无已安装插件时显示「尚未安装插件」+「前往插件页」按钮（`navTab=2`）。
- 执行语义：流水线在 BUILD 成功之后、产物解析之前依次执行插件步骤（仅打包 build-only 同样执行）；日志前缀 `[PLUGIN] name@version ...`，成功追加 `输出: key=value`；失败中止后续步骤并标记运行失败。

### 6.6 截图用例（Iter 5 新增，浅/深各一张）

| 用例 key | 覆盖内容 |
|---|---|
| `plugins-page` | 插件页：已安装区（含可升级/已禁用）+ 市场 3 列卡片 + 工具条 |
| `plugins-empty-offline` | 无缓存且索引拉取失败：空状态「插件市场暂不可用」 |
| `plugins-search-empty` | 搜索无结果空状态 + 「清空筛选」 |
| `plugins-detail` | 详情弹窗（权限、inputs、README 纯文本、版本下拉、撤销版本标注） |
| `plugins-install-confirm` | 安装确认弹窗（权限清单、sha256、签名状态） |
| `plugins-install-error` | 安装错误弹窗（哈希不匹配原因） |
| `plugins-uninstall-blocked` | 卸载被引用拦截弹窗（引用列表 + 仍然卸载） |
| `detail-plugin-steps` | 配置详情「插件步骤」正常行（可运行，可添加/删除） |
| `detail-plugin-steps-missing` | 配置详情「插件步骤」未安装行（红色 chip + 安装按钮） |

---

## 7. 全局反馈与状态约定

| 场景 | 反馈方式 |
|---|---|
| 轻量成功/失败 | `a.toast(msg, ok)` 底部提示条，3 秒消失；文案「<动作>已<结果>」，如「通知渠道已保存」「测试失败：<原因>」 |
| 异步长操作（测试发送、服务启停、安装插件、刷新索引） | 触发按钮禁用并改为进行时文案（「发送中…」「处理中…」「安装中…」「刷新中…」），完成后再 toast + 刷新状态 |
| 破坏性操作 | 二次点击确认（删除渠道）或确认弹窗（卸载服务、卸载插件），按钮 `btnDanger` |
| 空列表 | `emptyState` 或 `p.inset` 居中说明，必须给出下一步入口 |
| 表单校验 | 字段下方 11.5 `p.Danger` 文案，不弹窗 |
| 列表加载失败 | 卡片内红色文案 + 「重试」按钮，保留其他卡片正常展示 |
| 加载中 | 首次加载显示 1 行 `TextMuted`「加载中…」；本地 SQLite 读取极快，可省略骨架屏 |

---

## 8. 截图用例清单（`internal/ui/screens_test.go` + `TestScreens`）

| 用例 key（深/浅色各一张） | 覆盖内容 | 状态 |
|---|---|---|
| `settings-notify-empty` | 设置页，未配置通知渠道 | ✅ Iter 1 已实现 |
| `settings-*`（渠道列表） | 设置页，已配置钉钉/飞书/企微/Webhook 四个渠道（含启用/停用、@所有人） | ✅ Iter 1 已实现 |
| `settings-notify-form` | 新增渠道内联表单展开、含校验错误 | ✅ Iter 1 已实现 |
| `settings-notify-records` | 通知记录列表（成功/失败/重试中） | ✅ Iter 2 已实现 |
| `detail-notify` | 配置详情「通知」页签 | ✅ Iter 2 已实现 |
| `settings-toolchains` | 工具链分组（Gradle/Go/Node/Python 检测状态） | ✅ Iter 3 已实现 |
| `detail-build-gradle` / `-go` / `-npm` / `-python` | 配置详情构建区四种动态表单（真实项目目录识别驱动） | ✅ Iter 3 已实现 |
| `settings-service-not-installed` | 后台服务卡片：未安装（「安装为 Windows 服务」主按钮、开机自启置灰关闭） | ✅ Iter 4 已实现 |
| `settings-service-stopped` | 后台服务卡片：已停止（启动 / 卸载、开机自启开关） | ✅ Iter 4 已实现 |
| `settings-service-running` | 后台服务卡片：运行中（`vX · PID · 已运行 XhYm · 服务模式下系统通知不可用`、停止/重启/卸载） | ✅ Iter 4 已实现 |
| `settings-service-error` | 后台服务卡片：已暂停/异常（红色状态点与排查提示、重启/卸载） | ✅ Iter 4 已实现 |
| `service-install-modal` | 安装确认弹窗（迁移数据复选、启动类型三段、运行账户三段、UAC 提示） | ✅ Iter 4 已实现 |
| `service-uninstall-modal` | 卸载确认弹窗（保留数据说明、同时删除数据复选框） | ✅ Iter 4 已实现 |
| `home-service-banner` | 首页全局「后台服务运行中」横幅 + 「查看服务设置」入口 | ✅ Iter 4 已实现 |
| `settings-full` / `settings` | 设置页整页（含后台服务卡片位于通知记录之后、版本更新之前） | ✅ Iter 4 已更新 |
| `plugins-page` | 插件页：已安装区（含可升级/已禁用）+ 市场卡片 + 工具条 | ✅ Iter 5 已实现 |
| `plugins-empty-offline` | 插件页空状态：无缓存且索引不可用 | ✅ Iter 5 已实现 |
| `plugins-search-empty` | 搜索无结果空状态 + 「清空筛选」 | ✅ Iter 5 已实现 |
| `plugins-detail` | 插件详情弹窗（权限、inputs、README、版本下拉、撤销标注、校验/签名） | ✅ Iter 5 已实现 |
| `plugins-install-confirm` | 安装确认弹窗（权限列表、sha256、签名状态、覆盖重装复选框） | ✅ Iter 5 已实现 |
| `plugins-install-error` | 安装错误弹窗（sha256 不匹配等原因） | ✅ Iter 5 已实现 |
| `plugins-uninstall-blocked` | 卸载被引用拦截弹窗（引用列表 + 仍然卸载） | ✅ Iter 5 已实现 |
| `detail-plugin-steps` | 配置详情「插件步骤」正常行（可运行 / 跟随当前启用版本） | ✅ Iter 5 已实现 |
| `detail-plugin-steps-missing` | 配置详情「插件步骤」异常状态行（未安装 + 安装按钮 / 已禁用 / 版本不匹配） | ✅ Iter 5 已实现 |

深色/浅色主题均需截图核对（`TestScreens` 已按 dark/light 分别输出）。

---

## 9. 可访问性与细节核对表

- 所有可点击按钮都有明确中文 label（图标按钮带 `tip`）；
- 颜色不作为唯一状态载体：状态同时有文案（「运行中」「已启用」「失败」）；
- 键盘：Tab 可依次聚焦输入框与按钮；Enter 在表单中提交（内联表单绑定保存）；Esc 关闭模态/抽屉；
- 文字截断：URL、路径、错误摘要 `SingleLine()` + 中间省略，悬停显示 `tip` 全文；
- 窗口缩放：卡片列表在宽度 < 960 时按钮换行到第二行右侧或隐藏次要文字（优先保留名称与操作按钮）；插件市场列数随宽度自适应 2/3 列。
