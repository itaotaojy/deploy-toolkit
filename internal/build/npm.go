// NPM 构建插件：npm / pnpm / yarn 自动或手动选择，依赖安装 → 可选测试脚本 → 构建脚本。
package build

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// NPMPlugin 前端 NPM 构建插件（package.json）。
type NPMPlugin struct{}

func (NPMPlugin) ID() string           { return "npm" }
func (NPMPlugin) Label() string        { return "NPM" }
func (NPMPlugin) Marker() string       { return "package.json" }
func (NPMPlugin) ArtifactHint() string { return "dist/**" }
func (NPMPlugin) Caps() Caps           { return Caps{} }
func (NPMPlugin) Detect(projectDir string) bool {
	return isFile(filepath.Join(projectDir, "package.json"))
}
func (NPMPlugin) ListModules(string, string) []string                { return nil }
func (NPMPlugin) ComposeGoal(goal string, _ []string, _ bool) string { return strings.TrimSpace(goal) }
func (NPMPlugin) CacheDirs() []string {
	return []string{"~/.npm", "~/.pnpm-store", "~/.cache/yarn", "~/Library/Caches/Yarn"}
}
func (NPMPlugin) CacheKeyFiles() []string {
	return []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", ".npmrc"}
}
func (NPMPlugin) Toolchains() []Toolchain {
	return []Toolchain{{Kind: "node", Name: "Node.js", SettingKey: "node_path", MinVersion: "16", CacheDirs: []string{"~/.npm", "~/.pnpm-store"}, VersionArgs: []string{"--version"}}}
}
func (NPMPlugin) Env(req *BuildRequest) []EnvVar { return CommonEnv(req, "npm") }

func (NPMPlugin) ConfigSchema() []Field {
	fields := []Field{
		{Key: "pm", Label: "包管理器", Type: FieldEnum, Default: "auto", Options: []string{"auto", "npm", "pnpm", "yarn"}, Hint: "auto：按锁文件识别（pnpm-lock.yaml→pnpm，yarn.lock→yarn，package-lock.json→npm）"},
		{Key: "install-cmd", Label: "安装命令", Type: FieldString, Placeholder: "留空按包管理器默认（npm→ci / pnpm→install --frozen-lockfile / yarn→install --frozen-lockfile）", Hint: "依赖安装子命令，可改为 install 等；无锁文件时默认命令自动回退为 install"},
		{Key: "run", Label: "构建脚本", Type: FieldString, Default: "build", Placeholder: "build（留空跳过脚本）", Hint: "执行 <pm> run <script>"},
		{Key: "test-script", Label: "测试脚本", Type: FieldString, Placeholder: "例如 test（留空不执行）", Hint: "非空则先执行 run <test-script>"},
		{Key: "workspace", Label: "Workspace / 子包", Type: FieldString, Placeholder: "例如 @scope/web 或 web", Hint: "npm→--workspace <name>；pnpm→--filter <name>；yarn→workspace <name>"},
		{Key: "registry", Label: "Registry", Type: FieldString, Placeholder: "https://registry.npmmirror.com", Hint: "通过 npm_config_registry 环境变量传入，不修改用户全局 .npmrc"},
		{Key: "args", Label: "脚本参数", Type: FieldList, Placeholder: "--mode production", Hint: "追加到 run <script> 之后（需要 -- 分隔时请显式写出 --）"},
		{Key: "cache", Label: "使用本地缓存", Type: FieldBool, Default: true, Hint: "复用 ~/.npm、~/.pnpm-store、yarn 缓存（仅日志提示，不清理）"},
		{Key: "node-version-min", Label: "Node 最低版本", Type: FieldString, Placeholder: "例如 18.17", Hint: "预检 node -v 不满足则失败；留空不校验"},
	}
	return append(fields, commonOptionFields()...)
}

// detectPM 按锁文件识别包管理器（功能设计 2.3）。
func detectPM(dir string) (pm string, locked bool) {
	switch {
	case isFile(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm", true
	case isFile(filepath.Join(dir, "yarn.lock")):
		return "yarn", true
	case isFile(filepath.Join(dir, "package-lock.json")), isFile(filepath.Join(dir, "npm-shrinkwrap.json")):
		return "npm", true
	default:
		return "npm", false
	}
}

// pmArgs 按包管理器与 workspace 组合子命令参数（纯函数，供单测）。
func pmArgs(pm, workspace string, sub []string) []string {
	workspace = strings.TrimSpace(workspace)
	switch pm {
	case "pnpm":
		if workspace != "" {
			return append([]string{"--filter", workspace}, sub...)
		}
	case "yarn":
		if workspace != "" {
			return append([]string{"workspace", workspace}, sub...)
		}
	case "npm":
		if workspace != "" {
			return append([]string{"--workspace", workspace}, sub...)
		}
	}
	return append([]string(nil), sub...)
}

// npmPlan 组装安装 / 测试 / 构建命令计划（纯函数，便于单测）。
func npmPlan(opts map[string]any, pm string, locked bool) (scripts [][]string, notes []string) {
	// 安装
	if custom := OptString(opts, "install-cmd", ""); custom != "" {
		scripts = append(scripts, pmArgs(pm, OptString(opts, "workspace", ""), splitArgs(custom)))
	} else {
		var install []string
		switch pm {
		case "pnpm":
			install = []string{"install", "--frozen-lockfile"}
		case "yarn":
			install = []string{"install", "--frozen-lockfile"}
		default:
			install = []string{"ci"}
		}
		if !locked {
			install = []string{"install"}
			notes = append(notes, fmt.Sprintf("未发现 %s 的锁文件，安装命令已自动回退为 install（建议提交锁文件以使用 frozen/ci）", pm))
		}
		scripts = append(scripts, pmArgs(pm, OptString(opts, "workspace", ""), install))
	}
	ws := OptString(opts, "workspace", "")
	// 测试脚本（可选）
	if ts := OptString(opts, "test-script", ""); ts != "" {
		scripts = append(scripts, pmArgs(pm, ws, append([]string{"run", ts}, OptList(opts, "args", nil)...)))
	}
	// 构建脚本
	if script := OptString(opts, "run", "build"); script != "" {
		args := append([]string{"run", script}, OptList(opts, "args", nil)...)
		args = appendExtraArgs(args, opts)
		scripts = append(scripts, pmArgs(pm, ws, args))
	}
	return scripts, notes
}

// Run 执行 NPM 构建。
func (p NPMPlugin) Run(req *BuildRequest) error {
	opts := req.Options
	workDir, err := resolveWorkDir(req.ProjectDir, OptString(opts, "working-directory", ""))
	if err != nil {
		return err
	}
	nodeExe, source, _, err := ResolveNode(req.ConfiguredTool)
	if err != nil {
		return err
	}
	timeout := effectiveTimeout(req, opts)
	ctx, cancel := withBuildTimeout(req.Stop, timeout)
	defer cancel()

	envs := buildEnv(req, "npm", opts)
	if reg := OptString(opts, "registry", ""); reg != "" {
		envs = append(envs, EnvVar{Key: "npm_config_registry", Value: reg})
	}
	nodeVer, perr := probeVersion(nodeExe, []string{"--version"}, workDir, envs)
	if perr != nil {
		return fmt.Errorf("读取 Node.js 版本失败（%s）：%w", nodeExe, perr)
	}
	if req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] Node.js 版本：%s（%s）", nodeVer, source))
	}
	if min := OptString(opts, "node-version-min", ""); min != "" {
		if err := CheckMinVersion("Node.js", nodeVer, min); err != nil {
			return err
		}
	}

	pm := OptString(opts, "pm", "auto")
	if pm == "" {
		pm = "auto"
	}
	locked := true
	if pm == "auto" {
		pm, locked = detectPM(workDir)
	} else {
		_, locked = detectPM(workDir)
		if pm == "npm" {
			locked = isFile(filepath.Join(workDir, "package-lock.json")) || isFile(filepath.Join(workDir, "npm-shrinkwrap.json"))
		} else if pm == "pnpm" {
			locked = isFile(filepath.Join(workDir, "pnpm-lock.yaml"))
		} else if pm == "yarn" {
			locked = isFile(filepath.Join(workDir, "yarn.lock"))
		}
	}
	pmExe, err := ResolvePM(pm, nodeExe)
	if err != nil {
		return err
	}
	pmVer, _ := probeVersion(pmExe, []string{"--version"}, workDir, envs)
	if req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] 包管理器：%s %s", pm, strings.TrimSpace(pmVer)))
	}
	if OptBool(opts, "cache", true) {
		logCacheHint(req, p)
	} else if req.OnLine != nil {
		req.OnLine("[BUILD] 已关闭本地缓存提示（cache=false）")
	}

	scripts, notes := npmPlan(opts, pm, locked)
	for _, n := range notes {
		if req.OnLine != nil {
			req.OnLine("[BUILD] [WARN] " + n)
		}
	}
	start := time.Now()
	for i, args := range scripts {
		logCommand(req, pmExe, args)
		label := p.Label()
		if i == 0 {
			label += " 安装依赖"
		}
		if err := RunTool(&ToolRun{Label: label, Program: pmExe, Args: args, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
			if ctx.Err() != nil {
				return runErrorMessage(req, ctx, p.Label())
			}
			msg := err.Error()
			if strings.Contains(strings.ToLower(msg), "lockfile") || strings.Contains(msg, "EUSAGE") {
				return fmt.Errorf("NPM 构建失败：%w（锁文件与 package.json 不一致：请本地执行 %s install 后提交锁文件，或把「安装命令」改为 install）", err, pm)
			}
			return fmt.Errorf("NPM 构建失败（%s）：%w", strings.Join(args, " "), err)
		}
	}
	logElapsed(req, start)
	return nil
}
