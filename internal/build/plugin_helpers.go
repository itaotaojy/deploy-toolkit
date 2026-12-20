// plugin_helpers.go 新构建插件（Gradle/Go/NPM/Python）共用的选项字段与执行辅助。
package build

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// commonOptionFields 通用 with 字段（对应功能设计 2.4「通用字段」）。
func commonOptionFields() []Field {
	return []Field{
		{Key: "working-directory", Label: "工作目录（子目录）", Type: FieldString, Placeholder: "例如 ./web（留空=项目根目录）", Hint: "monorepo 子项目构建时填写相对项目根的路径"},
		{Key: "timeout", Label: "超时（分钟）", Type: FieldInt, Default: 0, Min: 0, Max: 1440, Hint: "0 表示使用设置项 build_timeout_mins（默认 30 分钟）"},
		{Key: "env", Label: "附加环境变量", Type: FieldMap, Placeholder: "KEY=VALUE，每行一条", Hint: "注入构建进程的环境变量（如 GOOS=linux）"},
		{Key: "extra-args", Label: "额外参数", Type: FieldList, Placeholder: "追加到主命令末尾，逗号或换行分隔", Hint: "原样追加到主命令尾部（如 --stacktrace, --info）"},
	}
}

// effectiveTimeout 计算本次构建超时：步骤选项 timeout(分钟) 优先，其次请求默认（来自设置项）。
func effectiveTimeout(req *BuildRequest, opts map[string]any) time.Duration {
	if m := OptInt(opts, "timeout", 0); m > 0 {
		return time.Duration(m) * time.Minute
	}
	if req.Timeout > 0 {
		return req.Timeout
	}
	return DefaultBuildTimeoutMins * time.Minute
}

// buildEnv 组合公共环境变量 + 插件 Env + 选项 env。
func buildEnv(req *BuildRequest, pluginID string, opts map[string]any) []EnvVar {
	p := ByID(pluginID)
	return mergeEnvs(CommonEnv(req, pluginID), p.Env(req), mapEnv(OptMap(opts, "env")))
}

// logCacheHint 在构建开始时打印缓存目录/特征文件提示（功能设计 F-B13）。
func logCacheHint(req *BuildRequest, plugin Plugin) {
	if req.OnLine == nil {
		return
	}
	dirs := plugin.CacheDirs()
	if len(dirs) == 0 {
		return
	}
	expanded := make([]string, 0, len(dirs))
	for _, d := range dirs {
		expanded = append(expanded, expandHome(d))
	}
	req.OnLine("[BUILD] 本地缓存复用：" + strings.Join(expanded, "、") + "（不自动清理）")
}

// expandHome 把 ~ 开头路径展开为用户主目录（仅用于日志展示）。
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// logElapsed 输出构建耗时（功能设计 2.5 规则 3）。
func logElapsed(req *BuildRequest, start time.Time) {
	if req.OnLine == nil {
		return
	}
	d := time.Since(start).Round(time.Second)
	req.OnLine(fmt.Sprintf("[BUILD] 构建耗时 %s", formatDuration(d)))
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// appendExtraArgs 把选项里的 extra-args 追加到主命令参数末尾。
func appendExtraArgs(args []string, opts map[string]any) []string {
	return append(args, OptList(opts, "extra-args", nil)...)
}

// ensureParentDir 确保输出文件/目录的父目录存在。
func ensureParentDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	return os.MkdirAll(dir, 0o755)
}
