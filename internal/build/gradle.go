// Gradle 构建插件：wrapper/系统 gradle 解析 → 参数组装 → 公共执行层执行。
package build

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// GradlePlugin Gradle 构建插件（build.gradle / build.gradle.kts）。
type GradlePlugin struct{}

func (GradlePlugin) ID() string           { return "gradle" }
func (GradlePlugin) Label() string        { return "Gradle" }
func (GradlePlugin) Marker() string       { return "build.gradle(.kts)" }
func (GradlePlugin) ArtifactHint() string { return "build/libs/*.jar" }
func (GradlePlugin) Caps() Caps           { return Caps{} }

func (GradlePlugin) Detect(projectDir string) bool {
	for _, f := range []string{"build.gradle", "build.gradle.kts"} {
		if isFile(filepath.Join(projectDir, f)) {
			return true
		}
	}
	return false
}

func (GradlePlugin) ListModules(string, string) []string { return nil }
func (GradlePlugin) ComposeGoal(goal string, _ []string, _ bool) string {
	return strings.TrimSpace(goal)
}

func (GradlePlugin) CacheDirs() []string { return []string{"~/.gradle/caches", "~/.gradle/wrapper"} }

func (GradlePlugin) CacheKeyFiles() []string {
	return []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", "gradle/wrapper/gradle-wrapper.properties"}
}

func (GradlePlugin) Toolchains() []Toolchain {
	return []Toolchain{{Kind: "gradle", Name: "Gradle", SettingKey: "gradle_path", CacheDirs: []string{"~/.gradle/caches", "~/.gradle/wrapper"}, VersionArgs: []string{"--version"}}}
}

func (GradlePlugin) Env(req *BuildRequest) []EnvVar { return CommonEnv(req, "gradle") }

func (GradlePlugin) ConfigSchema() []Field {
	fields := []Field{
		{Key: "tasks", Label: "Gradle 任务", Type: FieldList, Default: []string{"build"}, Placeholder: "build, :sub:build", Hint: "任务列表（逗号或空格分隔），支持 :子项目:任务"},
		{Key: "skip-tests", Label: "跳过测试", Type: FieldBool, Default: false, Hint: "追加 -x test"},
		{Key: "no-daemon", Label: "不启用守护进程", Type: FieldBool, Default: true, Hint: "--no-daemon，构建结束即退出，避免常驻内存"},
		{Key: "parallel", Label: "并行构建", Type: FieldBool, Default: false, Hint: "--parallel"},
		{Key: "offline", Label: "离线模式", Type: FieldBool, Default: false, Hint: "--offline，仅使用本地缓存依赖"},
		{Key: "configuration-cache", Label: "配置缓存", Type: FieldBool, Default: false, Hint: "--configuration-cache，加速重复构建（部分插件不兼容）"},
		{Key: "max-workers", Label: "最大 Worker 数", Type: FieldInt, Default: 0, Min: 0, Max: 64, Hint: "0 表示使用 Gradle 默认；1–64 追加 --max-workers=N"},
		{Key: "heap", Label: "JVM 堆上限", Type: FieldString, Placeholder: "例如 1g / 512m", Hint: "设置 GRADLE_OPTS=-Xmx<heap>；格式为数字加 k/m/g"},
		{Key: "project-dir", Label: "Gradle 项目目录", Type: FieldString, Placeholder: "例如 ./backend（默认当前工作目录）", Hint: "build 文件不在工作目录根时追加 -p <dir>"},
		{Key: "args", Label: "附加任务参数", Type: FieldList, Placeholder: "--stacktrace, --info", Hint: "追加到任务列表之后的参数"},
	}
	return append(fields, commonOptionFields()...)
}

// Run 执行 Gradle 构建。
func (p GradlePlugin) Run(req *BuildRequest) error {
	opts := req.Options
	workDir, err := resolveWorkDir(req.ProjectDir, OptString(opts, "working-directory", ""))
	if err != nil {
		return err
	}
	gradle, source, _, err := ResolveGradle(req.ConfiguredTool, workDir)
	if err != nil {
		return err
	}
	timeout := effectiveTimeout(req, opts)
	ctx, cancel := withBuildTimeout(req.Stop, timeout)
	defer cancel()
	envs := buildEnv(req, "gradle", opts)

	if line, perr := probeVersion(gradle, []string{"--version"}, workDir, envs); perr == nil {
		if req.OnLine != nil {
			req.OnLine(fmt.Sprintf("[BUILD] Gradle 版本：%s（%s）", line, source))
		}
	} else if req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] [WARN] 读取 Gradle 版本失败（继续构建）：%v", perr))
	}

	args, err := gradleArgs(opts)
	if err != nil {
		return err
	}
	if heap := OptString(opts, "heap", ""); heap != "" {
		envs = appendGradleOptsHeap(envs, heap)
	}
	// Language level：生成临时 init 脚本并通过 -I 注入，覆盖 JavaCompile 的
	// source/target（不改 build.gradle）。脚本在同步构建结束后删除。
	if lv := OptString(opts, OptionLanguageLevel, ""); lv != "" {
		if scriptPath, cleanup, err := writeGradleInitScript(lv); err != nil {
			if req.OnLine != nil {
				req.OnLine("[BUILD] [WARN] 生成 Gradle 编译版本覆盖脚本失败，将按构建脚本原版本执行：" + err.Error())
			}
		} else {
			defer cleanup()
			args = append(args, "-I", scriptPath)
			if req.OnLine != nil {
				req.OnLine(fmt.Sprintf("[BUILD] Java language level 覆盖为 %s（临时 init 脚本注入 JavaCompile source/target）", NormalizeLanguageLevel(lv)))
			}
		}
	}
	logCacheHint(req, p)
	logCommand(req, gradle, args)

	start := time.Now()
	if err := RunTool(&ToolRun{Label: p.Label(), Program: gradle, Args: args, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
		if ctx.Err() != nil {
			return runErrorMessage(req, ctx, p.Label())
		}
		return fmt.Errorf("Gradle 构建失败：%w", err)
	}
	logElapsed(req, start)
	return nil
}

// gradleArgs 按选项组装 gradle 参数（纯函数，便于单测）。
func gradleArgs(opts map[string]any) ([]string, error) {
	var args []string
	for _, t := range OptList(opts, "tasks", []string{"build"}) {
		for _, part := range strings.Fields(t) {
			args = append(args, part)
		}
	}
	if len(args) == 0 {
		args = append(args, "build")
	}
	if OptBool(opts, "skip-tests", false) {
		args = append(args, "-x", "test")
	}
	if OptBool(opts, "parallel", false) {
		args = append(args, "--parallel")
	}
	if n := OptInt(opts, "max-workers", 0); n > 0 {
		if n < 1 || n > 64 {
			return nil, fmt.Errorf("「最大 Worker 数」的取值范围为 1–64")
		}
		args = append(args, fmt.Sprintf("--max-workers=%d", n))
	}
	if OptBool(opts, "offline", false) {
		args = append(args, "--offline")
	}
	if OptBool(opts, "no-daemon", true) {
		args = append(args, "--no-daemon")
	}
	if OptBool(opts, "configuration-cache", false) {
		args = append(args, "--configuration-cache")
	}
	if heap := OptString(opts, "heap", ""); heap != "" && !isHeapSize(heap) {
		return nil, fmt.Errorf("「JVM 堆上限」格式应为数字加单位，如 1g / 512m")
	}
	if pd := OptString(opts, "project-dir", ""); pd != "" {
		args = append(args, "-p", pd)
	}
	args = append(args, OptList(opts, "args", nil)...)
	return appendExtraArgs(args, opts), nil
}

// writeGradleInitScript 把 language level 覆盖脚本写入临时文件，返回路径与清理函数。
func writeGradleInitScript(level string) (string, func(), error) {
	content, ok := GradleInitScript(level)
	if !ok {
		return "", func() {}, fmt.Errorf("非法的 language level：%q", level)
	}
	f, err := os.CreateTemp("", "dtk-gradle-init-*.gradle")
	if err != nil {
		return "", func() {}, err
	}
	name := f.Name()
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", func() {}, err
	}
	return name, func() { _ = os.Remove(name) }, nil
}

// appendGradleOptsHeap 把 -Xmx<heap> 合并进 GRADLE_OPTS（已有 -Xmx 时不重复追加）。
func appendGradleOptsHeap(envs []EnvVar, heap string) []EnvVar {
	opt := "-Xmx" + heap
	for i, e := range envs {
		if strings.EqualFold(e.Key, "GRADLE_OPTS") {
			v := strings.TrimSpace(e.Value)
			if v == "" {
				envs[i].Value = opt
			} else if !strings.Contains(v, "-Xmx") {
				envs[i].Value = v + " " + opt
			}
			return envs
		}
	}
	return append(envs, EnvVar{Key: "GRADLE_OPTS", Value: opt})
}
