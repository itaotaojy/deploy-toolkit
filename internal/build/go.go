// Go 构建插件：go build / go test，支持交叉编译环境变量、ldflags、模块模式与版本预检。
package build

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// GoPlugin Go 语言构建插件（go.mod）。
type GoPlugin struct{}

func (GoPlugin) ID() string           { return "go" }
func (GoPlugin) Label() string        { return "Go" }
func (GoPlugin) Marker() string       { return "go.mod" }
func (GoPlugin) ArtifactHint() string { return "bin/*（需配置 output）" }
func (GoPlugin) Caps() Caps           { return Caps{} }
func (GoPlugin) Detect(projectDir string) bool {
	return isFile(filepath.Join(projectDir, "go.mod"))
}
func (GoPlugin) ListModules(string, string) []string                { return nil }
func (GoPlugin) ComposeGoal(goal string, _ []string, _ bool) string { return strings.TrimSpace(goal) }
func (GoPlugin) CacheDirs() []string                                { return []string{"~/go/pkg/mod", "~/.cache/go-build"} }
func (GoPlugin) CacheKeyFiles() []string                            { return []string{"go.mod", "go.sum"} }
func (GoPlugin) Toolchains() []Toolchain {
	return []Toolchain{{Kind: "go", Name: "Go", SettingKey: "go_path", MinVersion: "1.18", CacheDirs: []string{"~/go/pkg/mod", "~/.cache/go-build"}, VersionArgs: []string{"version"}}}
}
func (GoPlugin) Env(req *BuildRequest) []EnvVar { return CommonEnv(req, "go") }

func (GoPlugin) ConfigSchema() []Field {
	fields := []Field{
		{Key: "packages", Label: "构建包", Type: FieldList, Default: []string{"./..."}, Placeholder: "./... 或 ./cmd/app", Hint: "传给 go build 的包模式（逗号或换行分隔）"},
		{Key: "output", Label: "输出文件", Type: FieldString, Placeholder: "例如 bin/app（留空仅编译校验，不产出文件）", Hint: "单个包时写文件路径；多个包时须为目录"},
		{Key: "ldflags", Label: "ldflags", Type: FieldString, Placeholder: "-s -w -X main.version=1.0.0", Hint: "传给 -ldflags 的参数（原样作为单个参数）"},
		{Key: "flags", Label: "编译参数", Type: FieldList, Placeholder: "-trimpath, -tags=prod", Hint: "追加到 go build 的编译开关（如 -trimpath、-race）"},
		{Key: "run-tests", Label: "运行测试", Type: FieldBool, Default: false, Hint: "构建前执行 go test ./..."},
		{Key: "test-args", Label: "测试参数", Type: FieldList, Placeholder: "-race, -cover", Hint: "追加到 go test 末尾"},
		{Key: "mod-mode", Label: "模块模式", Type: FieldEnum, Default: "default", Options: []string{"default", "vendor", "readonly"}, Hint: "vendor → -mod=vendor；readonly → -mod=readonly"},
		{Key: "auto-toolchain", Label: "自动下载工具链", Type: FieldBool, Default: true, Hint: "GOTOOLCHAIN=auto，go.mod 要求更高版本时自动下载；关闭则只用本地 Go"},
	}
	return append(fields, commonOptionFields()...)
}

// goModInfo 读取 go.mod 的 module 名与 go 指令版本。
func goModInfo(dir string) (module, goVersion string) {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", ""
	}
	modRe := regexp.MustCompile(`(?m)^\s*module\s+(\S+)`)
	goRe := regexp.MustCompile(`(?m)^\s*go\s+(\d+\.\d+(?:\.\d+)?)`)
	if m := modRe.FindStringSubmatch(string(data)); m != nil {
		module = m[1]
	}
	if m := goRe.FindStringSubmatch(string(data)); m != nil {
		goVersion = m[1]
	}
	return module, goVersion
}

// Run 执行 Go 构建。
func (p GoPlugin) Run(req *BuildRequest) error {
	opts := req.Options
	workDir, err := resolveWorkDir(req.ProjectDir, OptString(opts, "working-directory", ""))
	if err != nil {
		return err
	}
	goExe, source, _, err := ResolveGo(req.ConfiguredTool)
	if err != nil {
		return err
	}
	timeout := effectiveTimeout(req, opts)
	ctx, cancel := withBuildTimeout(req.Stop, timeout)
	defer cancel()

	envs := buildEnv(req, "go", opts)
	// GOTOOLCHAIN：选项 env 中显式指定时尊重用户；否则按 auto-toolchain（默认开）。
	hasToolchain := false
	for _, e := range envs {
		if strings.EqualFold(e.Key, "GOTOOLCHAIN") {
			hasToolchain = true
		}
	}
	if !hasToolchain {
		mode := "local"
		if OptBool(opts, "auto-toolchain", true) {
			mode = "auto"
		}
		envs = append(envs, EnvVar{Key: "GOTOOLCHAIN", Value: mode})
	}

	verLine, perr := probeVersion(goExe, []string{"version"}, workDir, envs)
	if perr != nil {
		return fmt.Errorf("读取 Go 版本失败（%s）：%w", goExe, perr)
	}
	if req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] Go 版本：%s（%s）", verLine, source))
	}
	if _, gv := goModInfo(workDir); gv != "" {
		if err := CheckMinVersion("Go（go.mod 要求）", verLine, gv); err != nil {
			return err
		}
	}
	logCacheHint(req, p)

	start := time.Now()
	// 1) 可选测试
	if OptBool(opts, "run-tests", false) {
		tp := OptList(opts, "packages", []string{"./..."})
		if len(tp) == 0 {
			tp = []string{"./..."}
		}
		args := append([]string{"test"}, tp...)
		args = append(args, OptList(opts, "test-args", nil)...)
		logCommand(req, goExe, args)
		if err := RunTool(&ToolRun{Label: p.Label() + " test", Program: goExe, Args: args, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
			if ctx.Err() != nil {
				return runErrorMessage(req, ctx, p.Label())
			}
			return fmt.Errorf("Go 测试失败：%w", err)
		}
	}

	// 2) 构建
	args, err := goBuildArgs(opts, workDir)
	if err != nil {
		return err
	}
	logCommand(req, goExe, args)
	if err := RunTool(&ToolRun{Label: p.Label(), Program: goExe, Args: args, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
		if ctx.Err() != nil {
			return runErrorMessage(req, ctx, p.Label())
		}
		msg := err.Error()
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "cgo") || strings.Contains(lower, "gcc") {
			return fmt.Errorf("Go 构建失败：%w（检测到 CGO 相关错误，可在「附加环境变量」中添加 CGO_ENABLED=0 重试）", err)
		}
		return fmt.Errorf("Go 构建失败：%w", err)
	}
	logElapsed(req, start)

	if out := OptString(opts, "output", ""); out != "" {
		full := out
		if !filepath.IsAbs(full) {
			full = filepath.Join(workDir, filepath.FromSlash(out))
		}
		if info, serr := os.Stat(full); serr == nil && !info.IsDir() && req.OnLine != nil {
			req.OnLine(fmt.Sprintf("[BUILD] 产物：%s（%d 字节）", full, info.Size()))
		}
	}
	return nil
}

// goBuildArgs 组装 go build 参数（纯函数，供单测）。
func goBuildArgs(opts map[string]any, workDir string) ([]string, error) {
	args := []string{"build"}
	for _, f := range OptList(opts, "flags", nil) {
		for _, part := range strings.Fields(f) {
			args = append(args, part)
		}
	}
	switch OptString(opts, "mod-mode", "default") {
	case "vendor":
		args = append(args, "-mod=vendor")
	case "readonly":
		args = append(args, "-mod=readonly")
	}
	if ld := OptString(opts, "ldflags", ""); ld != "" {
		args = append(args, "-ldflags", ld)
	}
	pkgs := OptList(opts, "packages", []string{"./..."})
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	if out := OptString(opts, "output", ""); out != "" {
		full := out
		if !filepath.IsAbs(full) {
			full = filepath.Join(workDir, filepath.FromSlash(out))
		}
		// 多包（./... 或显式多个）时 -o 必须为目录：自动创建；单包且目标已存在目录也用目录。
		isMulti := len(pkgs) > 1
		for _, pk := range pkgs {
			if strings.Contains(pk, "...") || pk == "./..." {
				isMulti = true
			}
		}
		dirTarget := isMulti || strings.HasSuffix(out, "/") || strings.HasSuffix(out, `\`) || isDir(full)
		if dirTarget {
			if err := os.MkdirAll(full, 0o755); err != nil {
				return nil, fmt.Errorf("创建输出目录失败（%s）：%w", full, err)
			}
		} else if err := ensureParentDir(full); err != nil {
			return nil, fmt.Errorf("创建输出目录失败：%w", err)
		}
		args = append(args, "-o", out)
	}
	args = append(args, pkgs...)
	return appendExtraArgs(args, opts), nil
}

// moduleBaseName 取 module 路径最后一段（用于识别建议输出名）。
func moduleBaseName(module string) string {
	parts := strings.Split(strings.TrimSpace(module), "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}
