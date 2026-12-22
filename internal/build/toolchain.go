// toolchain.go 工具链解析、版本探测与版本比较：
// 统一支持「设置页路径 → 环境变量 → PATH → 项目 wrapper」的解析顺序，
// 并把「查找过的位置」汇总进错误信息，供 UI 与日志给出可操作提示。
package build

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func joinPath(base, rel string) string { return filepath.Join(base, filepath.FromSlash(rel)) }

var plainVersionRe = regexp.MustCompile(`^\s*v?(\d+)\s*$`)

// parseVersion 从文本中提取第一个 x.y(.z) 版本号；纯主版本号（如 "18"）按 x.0 处理。
func parseVersion(s string) (major, minor, patch int, ok bool) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		if pm := plainVersionRe.FindStringSubmatch(s); pm != nil {
			major, _ = strconv.Atoi(pm[1])
			return major, 0, 0, true
		}
		return 0, 0, 0, false
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	if m[3] != "" {
		patch, _ = strconv.Atoi(m[3])
	}
	return major, minor, patch, true
}

// versionAtLeast 比较版本：主/次版本不足则 false；主/次相同或更高则 true（忽略补丁差异）。
func versionAtLeast(found, min string) bool {
	fmaj, fmin, _, fok := parseVersion(found)
	mmaj, mmin, _, mok := parseVersion(min)
	if !fok || !mok {
		return true
	}
	if fmaj != mmaj {
		return fmaj > mmaj
	}
	return fmin >= mmin
}

// CheckMinVersion 校验当前版本是否满足最低要求；不满足返回带当前/要求版本的错误。
func CheckMinVersion(tool, found, min string) error {
	if strings.TrimSpace(min) == "" {
		return nil
	}
	if versionAtLeast(found, min) {
		return nil
	}
	cur := "未知"
	if m := versionRe.FindString(found); m != "" {
		cur = m
	}
	minNorm := min
	if m := versionRe.FindString(min); m != "" {
		minNorm = m
	}
	return fmt.Errorf("%s 版本过低：当前 %s，要求 ≥ %s，请升级后重试（或检查设置页工具链路径）", tool, cur, minNorm)
}

// runCapture 运行命令并捕获合并输出（stdout+stderr），带超时；用于版本探测与 precheck。
func runCapture(program string, args []string, dir string, envs []EnvVar, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		base := strings.ToLower(filepath.Base(program))
		if strings.HasSuffix(base, ".cmd") || strings.HasSuffix(base, ".bat") {
			cmd = exec.CommandContext(ctx, "cmd", "/c", program)
		} else {
			cmd = exec.CommandContext(ctx, program)
		}
	} else {
		cmd = exec.CommandContext(ctx, program)
	}
	cmd.Args = append(cmd.Args, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = mergeEnv(os.Environ(), envs)
	applySysProcAttr(cmd)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return text, fmt.Errorf("执行 %s %s 超时（%s）", filepath.Base(program), strings.Join(args, " "), timeout)
	}
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%s: %v", firstMeaningfulLine(text), err)
		}
		return text, err
	}
	return text, nil
}

// firstMeaningfulLine 取输出中第一行含版本号/字母数字的非分隔线文本。
func firstMeaningfulLine(out string) string {
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	fallback := ""
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.Trim(t, "-=") == "" {
			continue
		}
		if fallback == "" {
			fallback = t
		}
		if versionRe.MatchString(t) {
			return t
		}
	}
	if len(fallback) > 160 {
		fallback = fallback[:160]
	}
	return fallback
}

// probeVersion 运行 `<program> <args>` 并返回第一行有意义的版本文本。
func probeVersion(program string, args []string, dir string, envs []EnvVar) (string, error) {
	out, err := runCapture(program, args, dir, envs, 8*time.Second)
	if err != nil {
		return "", err
	}
	line := firstMeaningfulLine(out)
	if line == "" {
		return "", fmt.Errorf("%s %s 未输出版本信息", filepath.Base(program), strings.Join(args, " "))
	}
	return line, nil
}

// probeCandidate 检查配置/环境变量提供的路径（可为可执行文件或安装目录）。
func probeCandidate(p string, dirRels []string, source string, tried *[]string, label string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false
	}
	if isFile(p) {
		return p, true
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		for _, rel := range dirRels {
			bin := filepath.Join(p, rel)
			if isFile(bin) {
				return bin, true
			}
		}
		*tried = append(*tried, fmt.Sprintf("%s=%s（目录下未找到 %s）", source, p, label))
		return "", false
	}
	*tried = append(*tried, fmt.Sprintf("%s=%s（路径不存在）", source, p))
	return "", false
}

// pathNames 返回当前平台可执行文件候选名（Windows 追加 .exe/.cmd/.bat）。
func pathNames(base string) []string {
	if runtime.GOOS == "windows" {
		return []string{base + ".cmd", base + ".bat", base + ".exe", base}
	}
	return []string{base}
}

// ResolveGradle 解析 Gradle 可执行文件：设置页 gradle_path → GRADLE_HOME → 项目 wrapper → PATH。
func ResolveGradle(configured, workDir string) (path, source string, tried []string, err error) {
	dirRels := []string{filepath.Join("bin", "gradle")}
	if runtime.GOOS == "windows" {
		dirRels = []string{filepath.Join("bin", "gradle.bat"), filepath.Join("bin", "gradle.cmd"), filepath.Join("bin", "gradle.exe")}
	}
	if hit, ok := probeCandidate(configured, dirRels, "设置页 Gradle 路径", &tried, "gradle"); ok {
		return hit, "设置页", nil, nil
	}
	if home := strings.TrimSpace(os.Getenv("GRADLE_HOME")); home != "" {
		if hit, ok := probeCandidate(home, dirRels, "GRADLE_HOME", &tried, "gradle"); ok {
			return hit, "GRADLE_HOME", nil, nil
		}
	} else {
		tried = append(tried, "GRADLE_HOME 未设置")
	}
	if strings.TrimSpace(workDir) != "" {
		wrap := "gradlew"
		if runtime.GOOS == "windows" {
			wrap = "gradlew.bat"
		}
		wp := filepath.Join(workDir, wrap)
		if isFile(wp) {
			if runtime.GOOS != "windows" {
				if info, serr := os.Stat(wp); serr == nil && info.Mode()&0o111 == 0 {
					return "", "", tried, fmt.Errorf("项目 wrapper（%s）没有执行权限：请在项目目录执行 chmod +x gradlew 后重试", wp)
				}
			}
			return wp, "项目 wrapper", nil, nil
		}
		tried = append(tried, fmt.Sprintf("项目目录 %s 下未找到 %s", workDir, wrap))
	}
	for _, name := range pathNames("gradle") {
		if hit, lok := lookPath(name); lok {
			return hit, "PATH", nil, nil
		}
	}
	tried = append(tried, "PATH 中未找到 gradle")
	return "", "", tried, fmt.Errorf("未找到 Gradle。已尝试：%s。解决办法：① 在项目根目录生成 Gradle Wrapper（gradlew）；② 在「设置 → 工具链 → Gradle 路径」填写 gradle 可执行文件或其安装目录；③ 把 gradle 加入 PATH", strings.Join(tried, "；"))
}

// ResolveGo 解析 Go 可执行文件：设置页 go_path → GOROOT → PATH。
func ResolveGo(configured string) (path, source string, tried []string, err error) {
	dirRels := []string{filepath.Join("bin", "go")}
	if runtime.GOOS == "windows" {
		dirRels = []string{filepath.Join("bin", "go.exe"), "go.exe"}
	}
	if hit, ok := probeCandidate(configured, dirRels, "设置页 Go 路径", &tried, "go"); ok {
		return hit, "设置页", nil, nil
	}
	if root := strings.TrimSpace(os.Getenv("GOROOT")); root != "" {
		if hit, ok := probeCandidate(root, dirRels, "GOROOT", &tried, "go"); ok {
			return hit, "GOROOT", nil, nil
		}
	} else {
		tried = append(tried, "GOROOT 未设置")
	}
	for _, name := range pathNames("go") {
		if hit, lok := lookPath(name); lok {
			return hit, "PATH", nil, nil
		}
	}
	tried = append(tried, "PATH 中未找到 go")
	return "", "", tried, fmt.Errorf("未找到 Go。已尝试：%s。解决办法：① 安装 Go 并加入 PATH；② 在「设置 → 工具链 → Go 路径」填写 go 可执行文件或 GOROOT 目录", strings.Join(tried, "；"))
}

// ResolveJava 解析 Java 可执行文件：设置页 JAVA_HOME（目录或 java 可执行文件）→ 环境变量 JAVA_HOME → PATH。
func ResolveJava(configured string) (path, source string, tried []string, err error) {
	var dirRels []string
	if runtime.GOOS == "windows" {
		dirRels = []string{filepath.Join("bin", "java.exe"), "java.exe"}
	} else {
		dirRels = []string{filepath.Join("bin", "java"), "java"}
	}
	if hit, ok := probeCandidate(configured, dirRels, "设置页 JAVA_HOME", &tried, "java"); ok {
		return hit, "设置页", nil, nil
	}
	if home := strings.TrimSpace(os.Getenv("JAVA_HOME")); home != "" {
		if hit, ok := probeCandidate(home, dirRels, "JAVA_HOME", &tried, "java"); ok {
			return hit, "JAVA_HOME", nil, nil
		}
	} else {
		tried = append(tried, "环境变量 JAVA_HOME 未设置")
	}
	for _, name := range pathNames("java") {
		if hit, lok := lookPath(name); lok {
			return hit, "PATH", nil, nil
		}
	}
	tried = append(tried, "PATH 中未找到 java")
	return "", "", tried, fmt.Errorf("未找到 Java。已尝试：%s。解决办法：① 安装 JDK 并设置 JAVA_HOME / 加入 PATH；② 在「设置 → 工具链 → JAVA_HOME」填写 JDK 目录或 java 可执行文件", strings.Join(tried, "；"))
}

// ResolveNode 解析 Node.js 可执行文件：设置页 node_path → NODE_HOME → PATH。
func ResolveNode(configured string) (path, source string, tried []string, err error) {
	var dirRels []string
	if runtime.GOOS == "windows" {
		dirRels = []string{"node.exe", filepath.Join("bin", "node.exe")}
	} else {
		dirRels = []string{filepath.Join("bin", "node"), "node"}
	}
	if hit, ok := probeCandidate(configured, dirRels, "设置页 Node 路径", &tried, "node"); ok {
		return hit, "设置页", nil, nil
	}
	if home := strings.TrimSpace(os.Getenv("NODE_HOME")); home != "" {
		if hit, ok := probeCandidate(home, dirRels, "NODE_HOME", &tried, "node"); ok {
			return hit, "NODE_HOME", nil, nil
		}
	}
	for _, name := range pathNames("node") {
		if hit, lok := lookPath(name); lok {
			return hit, "PATH", nil, nil
		}
	}
	tried = append(tried, "PATH 中未找到 node")
	return "", "", tried, fmt.Errorf("未找到 Node.js。已尝试：%s。解决办法：① 安装 Node.js 并加入 PATH；② 在「设置 → 工具链 → Node 路径」填写 node 可执行文件或其 bin 目录", strings.Join(tried, "；"))
}

// ResolvePM 在 node 同目录与 PATH 中解析包管理器（npm / pnpm / yarn）。
func ResolvePM(pm, nodeExe string) (string, error) {
	var tried []string
	nodeDir := filepath.Dir(nodeExe)
	rels := pathNames(pm)
	for _, rel := range rels {
		cand := filepath.Join(nodeDir, rel)
		if isFile(cand) {
			return cand, nil
		}
	}
	tried = append(tried, fmt.Sprintf("node 同目录（%s）未找到 %s", nodeDir, pm))
	for _, rel := range rels {
		if hit, ok := lookPath(rel); ok {
			return hit, nil
		}
	}
	tried = append(tried, "PATH 中未找到 "+pm)
	return "", fmt.Errorf("未找到包管理器 %s。已尝试：%s。请安装 %s 或在项目目录使用锁文件对应的包管理器", pm, strings.Join(tried, "；"), pm)
}

// ResolveBasePython 解析基础 Python 解释器：设置页 python_path → PATH（python3 → python）。
func ResolveBasePython(configured string) (path, source string, tried []string, err error) {
	var dirRels []string
	if runtime.GOOS == "windows" {
		dirRels = []string{"python.exe"}
	} else {
		dirRels = []string{filepath.Join("bin", "python3"), filepath.Join("bin", "python"), "python3", "python"}
	}
	if hit, ok := probeCandidate(configured, dirRels, "设置页 Python 路径", &tried, "python"); ok {
		return hit, "设置页", nil, nil
	}
	if home := strings.TrimSpace(os.Getenv("PYTHON_HOME")); home != "" {
		if hit, ok := probeCandidate(home, dirRels, "PYTHON_HOME", &tried, "python"); ok {
			return hit, "PYTHON_HOME", nil, nil
		}
	}
	names := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		names = []string{"python.exe", "python3.exe", "python"}
	}
	for _, name := range names {
		if hit, lok := lookPath(name); lok {
			return hit, "PATH", nil, nil
		}
	}
	tried = append(tried, "PATH 中未找到 python3 / python")
	return "", "", tried, fmt.Errorf("未找到 Python。已尝试：%s。解决办法：① 安装 Python 3.8+ 并加入 PATH；② 在「设置 → 工具链 → Python 路径」填写 python 解释器路径", strings.Join(tried, "；"))
}

// ProbeToolchain 设置页「检测」按钮：按类型解析工具并返回版本行（kind: gradle/go/node/python/maven/java）。
func ProbeToolchain(kind, configured string) (string, error) {
	line, _, err := ProbeToolchainResolved(kind, configured)
	return line, err
}

// ProbeToolchainResolved 与 ProbeToolchain 相同，并额外返回解析到的可执行文件路径，
// 供设置页在路径为空时自动回填（不覆盖用户已填写的数据）。
func ProbeToolchainResolved(kind, configured string) (line, resolved string, err error) {
	switch kind {
	case "gradle":
		p, src, _, rerr := ResolveGradle(configured, "")
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"--version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 --version 失败：%v", p, src, verr)
		}
		return line, p, nil
	case "go":
		p, src, _, rerr := ResolveGo(configured)
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 go version 失败：%v", p, src, verr)
		}
		return line, p, nil
	case "node":
		p, src, _, rerr := ResolveNode(configured)
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"--version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 node --version 失败：%v", p, src, verr)
		}
		return line, p, nil
	case "python":
		p, src, _, rerr := ResolveBasePython(configured)
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"--version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 python --version 失败：%v", p, src, verr)
		}
		return line, p, nil
	case "maven":
		p, src, rerr := FindMavenWith(configured)
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"--version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 --version 失败：%v", p, src, verr)
		}
		return line, p, nil
	case "java":
		p, src, _, rerr := ResolveJava(configured)
		if rerr != nil {
			return "", "", rerr
		}
		line, verr := probeVersion(p, []string{"-version"}, "", nil)
		if verr != nil {
			return "", p, fmt.Errorf("已找到 %s（%s）但执行 -version 失败：%v", p, src, verr)
		}
		return line, p, nil
	}
	return "", "", fmt.Errorf("未知的工具链类型: %s", kind)
}
