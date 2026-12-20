// Python 构建插件：解释器解析（设置 → venv → PATH）→ 自动 venv → 依赖安装（pip/uv/poetry）→ 可选测试 → 构建。
package build

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// PythonPlugin Python 构建插件（pyproject.toml / requirements.txt / setup.py）。
type PythonPlugin struct{}

const pythonVenvDir = ".dtk-venv"

func (PythonPlugin) ID() string           { return "python" }
func (PythonPlugin) Label() string        { return "Python" }
func (PythonPlugin) Marker() string       { return "pyproject.toml / requirements.txt" }
func (PythonPlugin) ArtifactHint() string { return "dist/*" }
func (PythonPlugin) Caps() Caps           { return Caps{} }

func (PythonPlugin) Detect(projectDir string) bool {
	for _, f := range []string{"pyproject.toml", "requirements.txt", "setup.py"} {
		if isFile(filepath.Join(projectDir, f)) {
			return true
		}
	}
	return false
}

func (PythonPlugin) ListModules(string, string) []string { return nil }
func (PythonPlugin) ComposeGoal(goal string, _ []string, _ bool) string {
	return strings.TrimSpace(goal)
}
func (PythonPlugin) CacheDirs() []string { return []string{"~/.cache/pip", "~/.cache/uv"} }
func (PythonPlugin) CacheKeyFiles() []string {
	return []string{"pyproject.toml", "requirements.txt", "setup.py", "poetry.lock", "uv.lock"}
}
func (PythonPlugin) Toolchains() []Toolchain {
	return []Toolchain{{Kind: "python", Name: "Python", SettingKey: "python_path", MinVersion: "3.8", CacheDirs: []string{"~/.cache/pip", "~/.cache/uv"}, VersionArgs: []string{"--version"}}}
}
func (PythonPlugin) Env(req *BuildRequest) []EnvVar { return CommonEnv(req, "python") }

func (PythonPlugin) ConfigSchema() []Field {
	fields := []Field{
		{Key: "python", Label: "解释器路径", Type: FieldString, Placeholder: "留空自动解析（设置 → .dtk-venv → .venv → python3 → python）", Hint: "指定后不使用自动 venv；路径需指向 python 可执行文件"},
		{Key: "auto-venv", Label: "自动创建虚拟环境", Type: FieldBool, Default: true, Hint: "工作区没有 .dtk-venv / .venv 时自动创建 .dtk-venv"},
		{Key: "installer", Label: "依赖安装器", Type: FieldEnum, Default: "pip", Options: []string{"pip", "uv", "poetry"}, Hint: "pip→python -m pip；uv→uv pip install；poetry→poetry install"},
		{Key: "requirements", Label: "依赖文件", Type: FieldString, Placeholder: "留空自动：pyproject.toml 优先，否则 requirements.txt", Hint: "显式指定依赖文件路径（相对工作目录）"},
		{Key: "install-args", Label: "安装参数", Type: FieldList, Placeholder: "--index-url https://pypi.tuna.tsinghua.edu.cn/simple, -c constraints.txt", Hint: "追加到依赖安装命令末尾"},
		{Key: "build-cmd", Label: "构建命令", Type: FieldString, Placeholder: "留空：有 [build-system] 用 python -m build，否则跳过构建", Hint: "如 python -m build / python setup.py bdist_wheel；python/pytest/pip 会自动替换为当前解释器"},
		{Key: "test-cmd", Label: "测试命令", Type: FieldString, Placeholder: "例如 pytest -q（留空不执行）", Hint: "非空则在构建前执行"},
		{Key: "cache", Label: "使用本地缓存", Type: FieldBool, Default: true, Hint: "复用 ~/.cache/pip、~/.cache/uv（仅日志提示，不清理）"},
	}
	return append(fields, commonOptionFields()...)
}

// venvPython 返回 venv 目录下的解释器路径（不存在返回 ""）。
func venvPython(venvDir string) string {
	var rels []string
	if runtime.GOOS == "windows" {
		rels = []string{filepath.Join("Scripts", "python.exe"), filepath.Join("Scripts", "python")}
	} else {
		rels = []string{filepath.Join("bin", "python3"), filepath.Join("bin", "python")}
	}
	for _, rel := range rels {
		if p := filepath.Join(venvDir, rel); isFile(p) {
			return p
		}
	}
	return ""
}

// pythonCommandArgs 把命令文本转换为可直接执行的 (program, args)：
// 首词为 python/pytest/pip 时自动映射到给定解释器，其余按原样执行。
func pythonCommandArgs(interp, cmdStr string) (string, []string) {
	parts := splitArgs(cmdStr)
	if len(parts) == 0 {
		return "", nil
	}
	first := strings.ToLower(filepath.Base(parts[0]))
	rest := parts[1:]
	switch first {
	case "python", "python3", "python.exe":
		return interp, rest
	case "pytest", "pytest.exe":
		return interp, append([]string{"-m", "pytest"}, rest...)
	case "pip", "pip3", "pip.exe":
		return interp, append([]string{"-m", "pip"}, rest...)
	case "uv", "uv.exe", "poetry", "poetry.exe":
		if p, err := exec.LookPath(parts[0]); err == nil {
			return p, rest
		}
	}
	return parts[0], rest
}

// pythonInstallArgs 组装依赖安装命令计划（纯函数，便于单测）。
// 返回 (程序, 参数, 是否需要执行, 提示)。
func pythonInstallArgs(interp, workDir string, opts map[string]any) (program string, args []string, skip bool, note string) {
	installer := OptString(opts, "installer", "pip")
	reqFile := OptString(opts, "requirements", "")
	targets := []string{}
	if reqFile != "" {
		targets = []string{"-r", reqFile}
	} else if isFile(filepath.Join(workDir, "pyproject.toml")) {
		targets = []string{"."}
	} else if isFile(filepath.Join(workDir, "requirements.txt")) {
		targets = []string{"-r", "requirements.txt"}
	} else {
		return "", nil, true, "未找到 pyproject.toml / requirements.txt，跳过依赖安装"
	}
	extra := OptList(opts, "install-args", nil)
	switch installer {
	case "uv":
		uv, err := exec.LookPath("uv")
		if err != nil {
			return "", nil, false, "未找到 uv：请安装 uv（pip install uv）或把「依赖安装器」改为 pip"
		}
		args = append([]string{"pip", "install", "--python", interp}, targets...)
		args = append(args, extra...)
		return uv, args, false, ""
	case "poetry":
		poetry, err := exec.LookPath("poetry")
		if err != nil {
			return "", nil, false, "未找到 poetry：请安装 poetry 或把「依赖安装器」改为 pip"
		}
		args = append([]string{"install"}, extra...)
		return poetry, args, false, ""
	default:
		args = append([]string{"-m", "pip", "install"}, targets...)
		args = append(args, extra...)
		return interp, args, false, ""
	}
}

// pyprojectHasBuildSystem 判断 pyproject.toml 是否声明了 [build-system]。
func pyprojectHasBuildSystem(workDir string) bool {
	data, err := os.ReadFile(filepath.Join(workDir, "pyproject.toml"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "[build-system]")
}

// Run 执行 Python 构建。
func (p PythonPlugin) Run(req *BuildRequest) error {
	opts := req.Options
	workDir, err := resolveWorkDir(req.ProjectDir, OptString(opts, "working-directory", ""))
	if err != nil {
		return err
	}
	timeout := effectiveTimeout(req, opts)
	ctx, cancel := withBuildTimeout(req.Stop, timeout)
	defer cancel()
	envs := buildEnv(req, "python", opts)
	envs = append(envs, EnvVar{Key: "PIP_DISABLE_PIP_VERSION_CHECK", Value: "1"})

	interp, source, err := resolvePythonInterp(req, opts, workDir, ctx, envs)
	if err != nil {
		return err
	}
	verLine, perr := probeVersion(interp, []string{"--version"}, workDir, envs)
	if perr != nil {
		return fmt.Errorf("读取 Python 版本失败（%s）：%w", interp, perr)
	}
	if err := CheckMinVersion("Python", verLine, "3.8"); err != nil {
		return err
	}
	if req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] Python 版本：%s（%s）", verLine, source))
	}
	if OptBool(opts, "cache", true) {
		logCacheHint(req, p)
	}

	start := time.Now()
	// 1) 依赖安装
	prog, iargs, skip, note := pythonInstallArgs(interp, workDir, opts)
	if note != "" && req.OnLine != nil {
		if skip {
			req.OnLine("[BUILD] " + note)
		} else {
			req.OnLine("[BUILD] [WARN] " + note)
		}
	}
	if !skip {
		if prog == "" {
			return fmt.Errorf("%s", note)
		}
		logCommand(req, prog, iargs)
		if err := RunTool(&ToolRun{Label: p.Label() + " 安装依赖", Program: prog, Args: iargs, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
			if ctx.Err() != nil {
				return runErrorMessage(req, ctx, p.Label())
			}
			return fmt.Errorf("Python 依赖安装失败：%w", err)
		}
	}

	// 2) 可选测试
	if tc := OptString(opts, "test-cmd", ""); tc != "" {
		tp, ta := pythonCommandArgs(interp, tc)
		logCommand(req, tp, ta)
		if err := RunTool(&ToolRun{Label: p.Label() + " 测试", Program: tp, Args: ta, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
			if ctx.Err() != nil {
				return runErrorMessage(req, ctx, p.Label())
			}
			return fmt.Errorf("Python 测试失败：%w", err)
		}
	}

	// 3) 构建
	buildCmd := OptString(opts, "build-cmd", "")
	if buildCmd == "" {
		if pyprojectHasBuildSystem(workDir) {
			buildCmd = "python -m build"
		} else {
			if req.OnLine != nil {
				req.OnLine("[BUILD] 未配置 build-cmd 且 pyproject.toml 无 [build-system]，跳过构建（不算失败）")
			}
			logElapsed(req, start)
			return nil
		}
	}
	bp, ba := pythonCommandArgs(interp, buildCmd)
	ba = appendExtraArgs(ba, opts)
	logCommand(req, bp, ba)
	if err := RunTool(&ToolRun{Label: p.Label(), Program: bp, Args: ba, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); err != nil {
		if ctx.Err() != nil {
			return runErrorMessage(req, ctx, p.Label())
		}
		if strings.Contains(err.Error(), "No module named build") {
			return fmt.Errorf("Python 构建失败：%w（当前环境未安装 build 模块，请在「安装参数」之外先执行 python -m pip install build，或改用 build-cmd: python setup.py bdist_wheel）", err)
		}
		return fmt.Errorf("Python 构建失败：%w", err)
	}
	logElapsed(req, start)
	return nil
}

// resolvePythonInterp 解释器解析顺序：选项 python → 设置 python_path → 工作区 .dtk-venv → .venv → python3 → python；
// 启用 auto-venv 且未找到虚拟环境时在工作区创建 .dtk-venv。
func resolvePythonInterp(req *BuildRequest, opts map[string]any, workDir string, ctx context.Context, envs []EnvVar) (string, string, error) {
	if explicit := OptString(opts, "python", ""); explicit != "" {
		if isFile(explicit) {
			return explicit, "构建选项", nil
		}
		if hit, err := exec.LookPath(explicit); err == nil {
			return hit, "构建选项", nil
		}
		return "", "", fmt.Errorf("「解释器路径」%s 不存在或不可执行", explicit)
	}
	// 工作区已有虚拟环境优先
	for _, name := range []string{pythonVenvDir, ".venv"} {
		if py := venvPython(filepath.Join(workDir, name)); py != "" {
			return py, "工作区 " + name, nil
		}
	}
	base, source, tried, err := ResolveBasePython(req.ConfiguredTool)
	if err != nil {
		return "", "", err
	}
	// 记录解析到的就是虚拟环境解释器（配置指向 venv）
	dirLower := strings.ToLower(filepath.ToSlash(base))
	if strings.Contains(dirLower, "/scripts/python") || strings.Contains(dirLower, "/bin/python") {
		return base, source, nil
	}
	if OptBool(opts, "auto-venv", true) {
		venvDir := filepath.Join(workDir, pythonVenvDir)
		if req.OnLine != nil {
			req.OnLine(fmt.Sprintf("[BUILD] 工作区没有虚拟环境，使用 %s 创建 %s/%s", base, workDir, pythonVenvDir))
		}
		args := []string{"-m", "venv", venvDir}
		logCommand(req, base, args)
		if verr := RunTool(&ToolRun{Label: "Python venv", Program: base, Args: args, CurrentDir: workDir, Envs: envs, OnLine: req.OnLine, Stop: ctx}); verr != nil {
			if ctx.Err() != nil {
				return "", "", runErrorMessage(req, ctx, "Python")
			}
			return "", "", fmt.Errorf("创建虚拟环境失败（%s -m venv）：%w。可关闭「自动创建虚拟环境」，或手动执行 python -m venv .dtk-venv（已尝试解释器：%s）", base, verr, strings.Join(tried, "；"))
		}
		if py := venvPython(venvDir); py != "" {
			return py, "自动创建 .dtk-venv（基于 " + source + "）", nil
		}
		return "", "", fmt.Errorf("创建虚拟环境后未找到解释器：%s（可关闭「自动创建虚拟环境」或改用系统 Python）", venvDir)
	}
	return base, source, nil
}
