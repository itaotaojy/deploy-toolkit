// Package build 构建后端插件架构：每种构建体系（Maven/Gradle/Go/Python/NPM…）是一个
// Plugin 实现，编译期内置、通过注册表按 build_type 选择；未来新增后端 = 新增一个
// build/xxx.go 实现 + 注册。对应 Rust 版 src/build/mod.rs。
package build

import "context"

// BuildRequest 一次构建请求（由 pipeline / 仅打包入口组装，插件消费）。
type BuildRequest struct {
	ProjectDir string
	// EntryFile 入口文件（maven: pom 相对路径；其他后端自行解释，可空）。
	EntryFile string
	// Goal 原始 goal/参数文本（留空=插件默认；规范化与组装由插件内部完成）。
	Goal      string
	SkipTests bool
	// Threads 并行度（插件自行解释；nil=默认）。
	Threads *int64
	// Modules 指定构建的模块/子项目（空=全部）。
	Modules []string
	// ForceClean 一次性全量构建（maven: 强制加 clean；不影响持久化配置）。
	ForceClean bool
	// ConfiguredTool 设置页配置的工具路径（maven_path）。
	ConfiguredTool string
	// JavaHome 构建用环境覆盖（如 JAVA_HOME）。
	JavaHome string
	// HeapSize 构建 JVM 堆上限（如 768m）；空 = 跟随工具默认。
	HeapSize string
	// Offline 离线构建（-o）：只使用本地仓库，不访问远程仓库。
	Offline bool
	// BuildCache 开启 Maven 构建缓存扩展属性（需项目 .mvn/extensions.xml 声明扩展才生效）。
	BuildCache bool
	// StopDaemon 构建结束后停止 mvnd 守护进程，回收常驻内存。
	StopDaemon bool
	// OnLine 流式日志回调（pipeline 已封装 UI+文件回写；插件的过程行也走这里）。
	OnLine func(string)
	// Stop 停止信号（UI「中止」）：收到后插件应杀掉子进程并报「已中止」。
	Stop context.Context
}

// Caps 插件能力声明：驱动 UI 选项显隐（不支持的能力对应控件直接隐藏）。
type Caps struct {
	SkipTests bool
	Threads   bool
	Modules   bool
}

// Plugin 构建后端插件。Java 视角：这是策略接口；当前内置 Maven，
// 后续新增 Gradle/NPM 等只需实现同一组方法并在 init() 注册。
type Plugin interface {
	// ID 注册 id（配置里的 build_type，如 "maven"）。
	ID() string
	// Label 展示名（日志/UI 用，如 "Maven"）。
	Label() string
	// Detect 项目探测：目录是否具备该后端的特征文件（pom.xml / build.gradle / go.mod…）。
	Detect(projectDir string) bool
	// Marker 探测命中的特征文件名（UI「自动检测」来源提示用）。
	Marker() string
	// Caps 高级选项可用性。
	Caps() Caps
	// ListModules 模块/子项目列表（UI 勾选行）；无此概念返回空。
	ListModules(projectDir, entryFile string) []string
	// ComposeGoal 组装最终 goal 文本（与 run 实际执行一致；供日志展示）。
	ComposeGoal(goal string, modules []string, forceClean bool) string
	// Run 执行构建：流式输出 OnLine、监听 Stop、失败返回 Err。
	Run(req *BuildRequest) error
	// ArtifactHint 产物 glob 建议（UI 输入框 hint）。
	ArtifactHint() string
}

// plugins 是编译期注册的插件表；init() 在包首次被加载时自动执行。
var plugins []Plugin

// init 注册内置构建插件。新增插件时在这里追加，或在对应插件文件中保持注册。
func init() {
	plugins = []Plugin{&MavenPlugin{}}
}

// All 全部已注册插件。
func All() []Plugin { return plugins }

// ByID 按 id 取插件；未知 id（手改数据库等）回退 Maven，保证不报错。
func ByID(id string) Plugin {
	for _, p := range plugins {
		if p.ID() == id {
			return p
		}
	}
	return plugins[0]
}
