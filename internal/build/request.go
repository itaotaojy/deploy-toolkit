// request.go 统一把持久化配置组装为 BuildRequest（pipeline 与仅打包入口共用），
// 负责解析 build_options JSON、注入公共环境变量并处理超时上下文。
package build

import (
	"context"
	"fmt"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"
)

// DefaultBuildTimeout 默认构建超时（分钟）：设置项 build_timeout_mins 缺省值。
const DefaultBuildTimeoutMins = 30

// RequestFromConfig 根据部署配置组装一次构建请求。
// getSetting 读取全局设置（可空，nil 时全部取默认）。
func RequestFromConfig(cfg *model.DeployConfig, getSetting func(string) string, runID string, onLine func(string), stop context.Context) *BuildRequest {
	get := func(key, def string) string {
		if getSetting == nil {
			return def
		}
		if v := strings.TrimSpace(getSetting(key)); v != "" {
			return v
		}
		return def
	}
	plugin := ByID(cfg.BuildType)
	toolKey := "maven_path"
	if tcs := plugin.Toolchains(); len(tcs) > 0 && tcs[0].SettingKey != "" {
		toolKey = tcs[0].SettingKey
	}
	timeoutMins := DefaultBuildTimeoutMins
	if raw := get("build_timeout_mins", ""); raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			timeoutMins = n
		}
	}
	opts := ParseOptionsJSON(cfg.BuildOptions)
	// JDK 选择：本配置 build_options.jdk-home 优先，其次全局 java_home；
	// 统一把 bin 目录 / java 可执行文件路径规范化为 JAVA_HOME 根目录。
	javaHome := get("java_home", "")
	if jh := OptString(opts, JDKOptionHome, ""); jh != "" {
		javaHome = jh
	}
	javaHome = NormalizeJavaHome(javaHome)
	req := &BuildRequest{
		ProjectDir:     cfg.ProjectDir,
		EntryFile:      cfg.PomPath,
		Goal:           cfg.BuildGoal,
		SkipTests:      cfg.SkipTests,
		Threads:        cfg.BuildThreads,
		Modules:        splitList(cfg.BuildModules),
		ConfiguredTool: get(toolKey, ""),
		JavaHome:       javaHome,
		HeapSize:       get("maven_heap", ""),
		Offline:        cfg.BuildOffline,
		BuildCache:     cfg.BuildCache,
		StopDaemon:     get("maven_stop_daemon", "1") == "1",
		Options:        opts,
		Timeout:        time.Duration(timeoutMins) * time.Minute,
		GetSetting:     getSetting,
		RunID:          runID,
		ConfigName:     cfg.Name,
		OnLine:         onLine,
		Stop:           stop,
	}
	if req.Stop == nil {
		req.Stop = context.Background()
	}
	return req
}

// CommonEnv 注入所有插件共用的 CI / DTK_* 环境变量（功能设计 2.5 步骤 4）。
func CommonEnv(req *BuildRequest, buildType string) []EnvVar {
	plugin := ByID(buildType)
	envs := []EnvVar{
		{Key: "CI", Value: "true"},
		{Key: "DTK_RUN_ID", Value: req.RunID},
		{Key: "DTK_CONFIG_NAME", Value: req.ConfigName},
		{Key: "DTK_STAGE", Value: "build"},
		{Key: "DTK_COMMIT", Value: req.Commit},
		{Key: "DTK_BUILD_TYPE", Value: plugin.ID()},
	}
	if req.JavaHome != "" {
		envs = append(envs, EnvVar{Key: "JAVA_HOME", Value: req.JavaHome})
	}
	return envs
}

// mergeEnvs 合并多组环境变量（后者覆盖前者）。
func mergeEnvs(groups ...[]EnvVar) []EnvVar {
	var out []EnvVar
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// mapEnv 把 map[string]string 转为 []EnvVar（按键排序保证命令可复现）。
func mapEnv(m map[string]string) []EnvVar {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// 简单选择排序避免额外 import
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	out := make([]EnvVar, 0, len(keys))
	for _, k := range keys {
		out = append(out, EnvVar{Key: k, Value: m[k]})
	}
	return out
}

// withBuildTimeout 在用户取消上下文之上叠加构建超时；超时后 stop.Err()==context.DeadlineExceeded。
func withBuildTimeout(stop context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if stop == nil {
		stop = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultBuildTimeoutMins * time.Minute
	}
	return context.WithTimeout(stop, timeout)
}

// stopReason 区分「用户取消」与「超时」：超时返回 true。
func stopReason(stop context.Context) bool {
	if stop == nil {
		return false
	}
	return stop.Err() == context.DeadlineExceeded
}

// resolveWorkDir 把 working-directory 相对项目目录解析为绝对/规范路径并校验存在。
func resolveWorkDir(projectDir, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." {
		rel = ""
	}
	dir := projectDir
	if rel != "" {
		dir = joinPath(projectDir, rel)
	}
	if !isDir(dir) {
		shown := rel
		if shown == "" {
			shown = "."
		}
		return "", fmt.Errorf("工作目录不存在：./%s", shown)
	}
	return dir, nil
}

// runErrorMessage 统一构建终止原因文案：用户取消 / 超时。
func runErrorMessage(req *BuildRequest, stop context.Context, label string) error {
	if stopReason(stop) {
		return fmt.Errorf("%s 构建超时，已终止", label)
	}
	return fmt.Errorf("%s 构建已被用户中止", label)
}

// logCommand 输出最终执行命令（system 行），不打印环境变量值避免泄露敏感信息。
func logCommand(req *BuildRequest, program string, args []string) {
	if req.OnLine == nil {
		return
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteIfSpace(program))
	for _, a := range args {
		parts = append(parts, quoteIfSpace(a))
	}
	req.OnLine("[BUILD] $ " + strings.Join(parts, " "))
}

func quoteIfSpace(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\"'") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}
