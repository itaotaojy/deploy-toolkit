# 改动审查：Bug 清单与 AI Agent 开发注意事项

> 审查范围：v0.1.3（1f6088d）之后的 7 个提交（3fb14da → 510c09f），约 +1921 / -5846 行。
> 验证状态：`go build ./...`、`go vet ./internal/...`、`go test ./internal/...` 全部通过。

---

## 一、本轮提交已修复的 Bug（回归参考）

1. **远程文件浏览器目录切换后列表不渲染**（510c09f）
   - 原因：切换目录时 `browseList = ui.ListState{}` 重建滚动框架状态，导致条目渲染失败。
   - 修复：删除 `detailState.browseList` 字段，`ui.List` 传 `nil`（无持久滚动状态），只替换 `browseEntries`。
2. **主机列表为空时远程浏览器残留渲染**（510c09f）
   - 原因：仅 `curHost != nil && browseHostID != curHost.ID` 时收起，空列表漏判。
   - 修复：改为 `curHost == nil || browseHostID != curHost.ID` 即收起。
3. **关闭详情页后远程目录浏览请求结果回到已销毁状态**（510c09f）
   - 修复：`closeDetail()` 在 `a.detail = detailState{}` 之前先调用 `a.closeRemoteBrowser()`；且 `closeRemoteBrowser` 现在同时清空 `browseHostID / browsePath / browseInput`，配合事件侧守卫丢弃过期结果。
4. **从其它页签切回「部署」页未正确清理详情页**（2ecf19c）
   - 修复：顶栏「部署」被再次点击（含详情页内）时调用 `closeDetail()`（会停掉日志 tail）+ `reloadSnapshots()`，替代原来只置 `detailOpen = false` 的写法。

## 二、发现的遗留 / 潜在 Bug

| # | 严重度 | 位置 | 问题与建议 |
|---|--------|------|------------|
| B1 | 中 | `internal/ui/tray.go` | **托盘菜单「运行中任务（N）」不随任务状态刷新**。`syncTray()` 仅在 `setupTray`、关闭行为切换、定时任务暂停切换三处调用；任务开始/结束时菜单与 tooltip 里的运行数都是过期的（刚结束的部署仍显示“运行中任务（1）”且可点击）。建议在 RunStarted/RunFinished 的主线程事件处理里追加 `a.syncTray()`。 |
| B2 | 低 | `internal/ui/config_meta.go:57` | `existingConfigGroups` 是**死代码**（无任何调用方）。分组选择已改走 `cfgGroups.names` 分组库。建议删除，避免后续 agent 误判其生效。 |
| B3 | 低 | `internal/ui/config_groups_ui.go` | ① `closeConfigGroups()` 未重置 `cfgGroups.scroll`，弹窗重开保留上次滚动位置；② `ensureConfigGroups` 的 `loaded` 只在首次合并历史分组，之后通过克隆等方式新增的分组不会出现在分组库（选择器有 `choices` 动态追加兼容，但管理弹窗看不到）。 |
| B4 | 低 | `internal/ui/settings.go`（autoCopyAppLogSelection） | ① 选区一变化立即 `c.WriteClipboard`，**会覆盖用户剪贴板**（产品上是有意的“选中即复制”，改前需确认）；② `appLogLastCopied` 与 `appLogCopied` 两字段语义高度重复（一个去重、一个展示），后续维护容易改漏一个。 |
| B5 | 低 | `internal/ui/detail_git_ui.go` | `detailGitDefaultBranchOptions` 选项是快照式：`gitBranches` 异步加载完成后依赖下一帧重渲染；当前值不在选项中时 `ui.Select` 的显示行为需留意。仅剥离配置的 `GitRemote` 前缀，远端名不同/大小写不同则不剥离。 |
| B6 | 已知权衡 | `internal/ui/home.go` | 分组卡片模式用 `Wrap` 全量渲染**放弃了虚拟化**（避免双层滚动），配置数量大时有性能风险；注释已说明，属有意取舍。 |
| B7 | 提示 | `internal/ui/detail_logs.go` + `app.go:594` | 远程目录结果守卫用 `browseHostID + browsePath` **精确匹配**：远端返回路径大小写 / 尾斜杠与请求不一致时，结果会被当作过期请求丢弃（表现为“一直加载中”）。排查此类问题先看这个守卫。 |
| B8 | 提示 | `internal/ui/remote_browser_repro_test.go` | `ui.List(c, nil, ...)` 依赖 mygo 框架容忍 nil `ListState`。框架升级若改变 nil 语义会崩，改动此处需跑该 repro 测试。 |
| B9 | 提示 | `internal/store/store.go` | 迁移 `ALTER TABLE ... ADD COLUMN` 的**所有**错误都被静默吞掉（“列已存在”debug 日志），真实的迁移失败同样无感知。本轮新增 `color`、`group_name` 两条迁移沿用该模式——升级后应实测旧库迁移成功。 |
| B10 | 提示 | `internal/ui/screens_test.go` | 设置页已移除「部署配置分组」卡片，但截图测试仍直接调用 `configGroupCard`；该函数现已只被弹窗复用，注意函数名与注释的历史包袱。 |

## 三、给后续 AI Agent 的开发注意事项

### 线程与状态模型
1. **UI 状态仅主线程读写**：`App` 及各 state 结构注释均标明“仅主线程读写”。跨线程更新必须经 `a.queue` 主线程队列投递（参考 `app.go` 中 `events.RemoteDirListed` 的处理范式）。
2. **`closeDetail()` 的清理顺序不能乱**：先停日志 tail（`StopTailCmd`）→ `closeRemoteBrowser()` → 最后 `a.detail = detailState{}`。顺序颠倒会让后台结果写回已销毁的状态。
3. **异步结果必须有过期守卫**：用请求时记录的标识（hostID+path / 表单签名 `hfTestSig` 等）比对再落地，防止过期响应污染新状态。

### mygo UI 框架惯例
4. **跨帧状态必须存进 `App`/`detailState`**：`ListState`、`GridState`、`ScrollState` 不能是渲染函数局部变量，否则每帧重建。传 `nil` 表示该列表不持久化滚动状态。
5. **渲染闭包内循环变量需重新捕获**（代码里普遍 `x := x` 写法），新写循环渲染时必须沿用。
6. **UI key 必须稳定且全局唯一**（`c.Key(...)`），分组渲染用 index 拼接时注意与 id 拼接的冲突可能。
7. **Switch 的“下一帧写回”模式**：`schedulerPauseCard` 用局部副本 + `if paused != a.schedPaused` 触发持久化；新控件照抄该模式，别在闭包里直接改 App 字段。

### 存储与数据
8. **新增列三处同步改**：`CREATE TABLE`（store.go 建表）、`migrate()` 的 ALTER 列表、所有 SELECT/INSERT/scan 的列清单（`config.go`、`clone.go` 都要带上，漏一处即 scan 报错）。注意 `group` 是 SQL 关键字邻近词，列名用了 `group_name`。
9. **分组库（settings.config_groups）与配置上的 group_name 是两套数据**：克隆配置会复制 group/color，但不会登记进分组库；`ensureConfigGroups` 只在首次合并历史分组。删除分组 = `ClearConfigGroup`（配置回未分组）+ 从分组库移除，两步都要做。
10. **分组名规则**：保留名「未分组」；长度 ≤24 rune；判重用 `EqualFold`；颜色仅接受 `#RRGGBB`（`normalizeConfigColor` 会把非法值直接清空，保存即丢原值）。

### 只读守卫与托盘
11. **后台服务运行时桌面端是只读管理前端**：写入类 UI 要同时做 `disabled: blocked`（渲染期）与 `writeBlocked()`（点击期）双重守卫，任何新增设置项都要跟上。
12. **托盘菜单是快照**：`buildTrayMenu` 只在 `syncTray()` 时重建；任何影响菜单/tooltip 的状态变化（运行数、暂停态）都要记得调用 `syncTray()`——B1 就是漏了这个。

### 工程与协作
13. **测试范式**：UI 用 `ui.NewTester(app.view, w, h)` + `tt.Frame()` 驱动渲染断言（`HasText` 等）；截图基线在 `screens_test.go`。修 UI bug 先写 repro 测试再修（本轮 510c09f 就是范例）。
14. **提交风格**：中文 conventional commits（`feat:` / `fix:` / `docs:`），一个提交一件事。
15. **review 提醒**：510c09f 的 detail.go 有 ~350 行纯缩进重排与功能修改混在一个提交，blame/审查时注意区分格式噪音与真实改动。
16. **文档已删除**：3fb14da 将 docs/ 下全部设计与测试文档从仓库移除，追溯设计意图需翻历史提交（`git show 3fb14da^:docs/xxx.md`）。

---

## 四、逐提交摘要

| 提交 | 主题 | 实质内容 |
|------|------|----------|
| 3fb14da | fix | 设置按钮位置微调；删除 docs/ 全部设计文档（-5376 行） |
| eb5721d | feat | 托盘菜单重构：移除「暂停定时任务/部署全部」，新增运行中任务/日志·数据目录/设置/关于/检查更新；暂停开关迁至设置-维护页；新增本地关于弹窗 |
| 6c828c1 | feat | 设置页运行日志支持鼠标选区并自动复制剪贴板（Selectable + WriteClipboard + 去重） |
| 2ecf19c | feat | 配置新增 color/group 字段（含建表迁移）；分组库统一管理；首页按分组分区渲染（卡片/列表） |
| c7eb138 | feat | 分组管理从设置页卡片改为部署页/详情页共用的全局弹窗 |
| ad5cea1 | feat | 高级设置 Git 默认分支由文本输入改为下拉（当前值置顶 + 远端前缀剥离去重） |
| 510c09f | fix | 修复远程文件浏览器目录切换不渲染、空主机残留、关闭详情页后的状态清理；附 repro 测试 |
