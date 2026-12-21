// Maven 构建插件：工具探测（mvnd 优先）→ 参数组装（规范化/模块/提速）→ exec.RunTool 执行。
// 对应 Rust 版 src/build/maven.rs。
package build

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// MavenPlugin Maven 生命周期 phase 关键词：goal 参数里一个都没写时自动补 install。
type MavenPlugin struct{}

var lifecyclePhases = []string{"validate", "compile", "test", "package", "verify", "install", "deploy", "site", "clean"}

func (MavenPlugin) ID() string           { return "maven" }
func (MavenPlugin) Label() string        { return "Maven" }
func (MavenPlugin) Marker() string       { return "pom.xml" }
func (MavenPlugin) ArtifactHint() string { return "target/*.jar" }

func (MavenPlugin) Detect(projectDir string) bool {
	info, err := os.Stat(filepath.Join(projectDir, "pom.xml"))
	return err == nil && !info.IsDir()
}

func (MavenPlugin) Caps() Caps { return Caps{SkipTests: true, Threads: true, Modules: true} }

func (MavenPlugin) ConfigSchema() []Field { return nil }

func (MavenPlugin) Toolchains() []Toolchain {
	return []Toolchain{{Kind: "maven", Name: "Maven", SettingKey: "maven_path", CacheDirs: []string{"~/.m2/repository"}, VersionArgs: []string{"--version"}}}
}

func (MavenPlugin) CacheDirs() []string { return []string{"~/.m2/repository"} }

// Env 返回 Maven 相关环境注入（JAVA_HOME 覆盖）；MAVEN_OPTS 由 Run 内部处理。
func (MavenPlugin) Env(req *BuildRequest) []EnvVar { return CommonEnv(req, "maven") }

func (MavenPlugin) CacheKeyFiles() []string { return []string{"pom.xml"} }

func (MavenPlugin) ListModules(projectDir, entryFile string) []string {
	pom := filepath.Join(projectDir, strings.TrimSpace(entryFile))
	if strings.TrimSpace(entryFile) == "" {
		pom = filepath.Join(projectDir, "pom.xml")
	}
	content, err := os.ReadFile(pom)
	if err != nil {
		return nil
	}
	return ParseModules(string(content))
}

// ComposeGoal 组装最终 goal（与 Run 实际执行一致）：规范化 → 模块 -pl -am → 强制 clean。
func (MavenPlugin) ComposeGoal(goal string, modules []string, forceClean bool) string {
	base := NormalizeGoal(goal)
	var mods []string
	for _, m := range modules {
		if t := strings.TrimSpace(m); t != "" {
			mods = append(mods, t)
		}
	}
	if len(mods) > 0 {
		base += fmt.Sprintf(" -pl %s -am", strings.Join(mods, ","))
	}
	if forceClean && !containsWord(strings.Fields(base), "clean") {
		base = "clean " + base
	}
	return base
}

// Run 执行构建：探测工具 → 组装参数 → RunTool → 可选清理守护进程。
func (p MavenPlugin) Run(req *BuildRequest) error {
	ctx, cancel := withBuildTimeout(req.Stop, req.Timeout)
	defer cancel()
	goal := p.ComposeGoal(req.Goal, req.Modules, req.ForceClean)
	extra := SpeedArgs(goal, req.SkipTests, req.Threads)
	extra = append(extra, OptionArgs(goal, req)...)
	if len(extra) > 0 && req.OnLine != nil {
		req.OnLine(fmt.Sprintf("[BUILD] 提速参数：%s（打包卡「构建选项」可调）", strings.Join(extra, " ")))
	}

	mvn, source, err := FindMavenWith(req.ConfiguredTool)
	if err != nil {
		return err
	}
	slog.Info("Maven 探测", "source", source, "exe", mvn, "goal", goal, "pom", req.EntryFile)

	var args []string
	if t := strings.TrimSpace(req.EntryFile); t != "" {
		args = append(args, "-f", t)
	}
	args = append(args, strings.Fields(goal)...)
	args = append(args, extra...)

	// 按配置覆盖 Java language level（maven.compiler.source/target）；
	// goal 已显式声明编译版本属性时 MavenCompilerArgs 返回 nil，避免重复注入。
	if lv := OptString(req.Options, OptionLanguageLevel, ""); lv != "" {
		if cargs := MavenCompilerArgs(lv, goal); len(cargs) > 0 {
			args = append(args, cargs...)
			if req.OnLine != nil {
				req.OnLine(fmt.Sprintf("[BUILD] Java language level 覆盖为 %s（maven.compiler.source/target）", NormalizeLanguageLevel(lv)))
			}
		} else if req.OnLine != nil {
			req.OnLine("[BUILD] [WARN] 构建 goal 已显式声明 maven.compiler 版本属性，跳过 language level 覆盖（以命令行/pom 为准）")
		}
	}

	envs := []EnvVar{}
	if mo := os.Getenv("MAVEN_OPTS"); mo != "" {
		envs = append(envs, EnvVar{Key: "MAVEN_OPTS", Value: mo})
	}
	if jh := strings.TrimSpace(req.JavaHome); jh != "" {
		slog.Info("构建 JAVA_HOME 覆盖", "JAVA_HOME", jh)
		envs = append(envs, EnvVar{Key: "JAVA_HOME", Value: jh})
	}
	// Windows 下 mvnd 原生客户端在无控制台窗口（隐藏子进程）中会初始化失败
	// （org.mvndaemon.mvnd.nativ.CLibrary），改用 mvnd.cmd 启动器并强制 JVM 客户端；
	// JDK 低于 11 时 mvnd.cmd 会自动回退到内置 Maven，避免构建直接报错。
	mvn, envs = prepareMavenTool(mvn, envs)
	mvndTool := isMvndTool(mvn)

	// 堆上限：mvnd 走 -Dmvnd.maxHeapSize；普通 mvn 并入 MAVEN_OPTS 的 -Xmx。
	if heap := strings.TrimSpace(req.HeapSize); heap != "" {
		if mvndTool {
			args = append(args, "-Dmvnd.maxHeapSize="+heap)
		} else {
			envs = withMavenOptsHeap(envs, heap)
		}
	}

	runErr := RunTool(&ToolRun{
		Label:      p.Label(),
		Program:    mvn,
		Args:       args,
		CurrentDir: req.ProjectDir,
		Envs:       envs,
		OnLine:     req.OnLine,
		Stop:       ctx,
	})

	// 构建成功后可选清理 mvnd 守护进程，回收常驻内存。
	// 构建失败/被用户中止时直接跳过：一是用户点停止后要立刻返回、尽快允许重新打包；
	// 二是 JDK8 回退到内置 Maven 时 mvnd.cmd 实际不是守护进程客户端，--stop 只会打印一屏用法帮助。
	if req.StopDaemon && mvndTool && runErr == nil {
		stopMavenDaemon(mvn, envs, req)
	}
	return runErr
}

// OptionArgs 组装离线 / 构建缓存等开关参数；goal 里已显式写出的不重复注入。
func OptionArgs(goal string, req *BuildRequest) []string {
	words := strings.Fields(goal)
	var out []string
	if req.Offline && !containsWord(words, "-o") && !containsWord(words, "--offline") {
		out = append(out, "-o")
	}
	if req.BuildCache && !hasProp(words, "maven.build.cache.enabled") {
		out = append(out, "-Dmaven.build.cache.enabled=true")
	}
	return out
}

// hasProp 判断 goal 参数中是否已声明指定的 -D 属性（兼容 -Dkey 与 -Dkey=value 写法）。
func hasProp(words []string, key string) bool {
	prefix := "-D" + key
	for _, w := range words {
		if w == prefix || strings.HasPrefix(w, prefix+"=") {
			return true
		}
	}
	return false
}

// isMvndTool 判断解析后的可执行文件是否为 mvnd（而非普通 mvn）。
func isMvndTool(program string) bool {
	base := strings.ToLower(filepath.Base(program))
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".sh"} {
		base = strings.TrimSuffix(base, suffix)
	}
	return strings.HasPrefix(base, "mvnd")
}

// withMavenOptsHeap 把 -Xmx 并入 MAVEN_OPTS（普通 mvn 的 JVM 堆参数）；已有 -Xmx 则不覆盖。
func withMavenOptsHeap(envs []EnvVar, heap string) []EnvVar {
	opt := "-Xmx" + heap
	for i, e := range envs {
		if strings.EqualFold(e.Key, "MAVEN_OPTS") {
			v := strings.TrimSpace(e.Value)
			switch {
			case v == "":
				v = opt
			case !strings.Contains(v, "-Xmx"):
				v = v + " " + opt
			}
			envs[i].Value = v
			return envs
		}
	}
	return append(envs, EnvVar{Key: "MAVEN_OPTS", Value: opt})
}

// stopMavenDaemon 结束后调用 mvnd --stop 关闭已注册的守护进程；失败仅记日志，不影响构建结果。
// 必须带超时（stopDaemonTimeout）：这是收尾动作，不能因为守护进程无响应把整条流水线卡住，
// 超时后 RunTool 会强杀该命令；日志回调置空，避免收尾阶段再往已经关闭的 run 日志写内容。
func stopMavenDaemon(program string, envs []EnvVar, req *BuildRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), stopDaemonTimeout)
	defer cancel()
	err := RunTool(&ToolRun{
		Label:      "mvnd --stop",
		Program:    program,
		Args:       []string{"--stop"},
		CurrentDir: req.ProjectDir,
		Envs:       envs,
		Stop:       ctx,
	})
	if err != nil {
		slog.Warn("停止 mvnd 守护进程失败（可忽略）", "err", err)
	}
}

// stopDaemonTimeout 清理 mvnd 守护进程的最长等待时间。
const stopDaemonTimeout = 6 * time.Second

// prepareMavenTool 调整 Windows 下 mvnd 的启动方式：
// 页面里如果配置的是 bin\mvnd.exe，优先换成同目录的 mvnd.cmd 启动器（仍保留用户
// 的安装位置），并强制 MVND_CLIENT=jvm 避开无控制台环境下的原生客户端崩溃；
// 若没有启动器，则回退到该发行版自带的内置 Maven。
func prepareMavenTool(program string, envs []EnvVar) (string, []EnvVar) {
	if runtime.GOOS != "windows" {
		return program, envs
	}
	base := strings.ToLower(filepath.Base(program))
	dir := filepath.Dir(program)
	switch base {
	case "mvnd.exe":
		launcher := filepath.Join(dir, "mvnd.cmd")
		if isFile(launcher) {
			program = launcher
		} else if bundled := filepath.Join(dir, "..", "mvn", "bin", "mvn.cmd"); isFile(bundled) {
			return bundled, envs
		} else {
			return program, envs
		}
	case "mvnd.cmd", "mvnd.bat":
		// 继续走下面的 JVM 客户端设置
	default:
		return program, envs
	}
	for _, e := range envs {
		if strings.EqualFold(e.Key, "MVND_CLIENT") {
			return program, envs
		}
	}
	envs = append(envs, EnvVar{Key: "MVND_CLIENT", Value: "jvm"})
	return program, envs
}

// NormalizeGoal 规范化用户填写的 Maven 参数：
// 留空 = install；只写选项没写生命周期 = 自动补 install；写了完整 goal = 原样。
// 选择 install 而非 package：install 已包含 package，并把构件装入本地仓库，
// 多模块工程的模块间依赖可直接解析。
func NormalizeGoal(goal string) string {
	g := strings.TrimSpace(goal)
	if g == "" {
		return "install"
	}
	hasPhase := false
	for _, w := range strings.Fields(g) {
		word := strings.TrimPrefix(w, "-")
		for _, ph := range lifecyclePhases {
			if word == ph {
				hasPhase = true
			}
		}
	}
	if hasPhase {
		return g
	}
	return "install " + g
}

// ParseModules 从 pom.xml 内容解析 <modules> 段的模块名（保持顺序、去重、跳过注释）。
func ParseModules(pomContent string) []string {
	var out []string
	inModules := false
	for _, raw := range strings.Split(pomContent, "\n") {
		line := stripXMLComments(raw)
		if !inModules {
			if strings.Contains(line, "<modules") {
				inModules = true
			}
			continue
		}
		if strings.Contains(line, "</modules") {
			break
		}
		rest := line
		for {
			start := strings.Index(rest, "<module>")
			if start < 0 {
				break
			}
			after := rest[start+len("<module>"):]
			end := strings.Index(after, "</module>")
			if end < 0 {
				break
			}
			name := strings.TrimSpace(after[:end])
			if name != "" && !contains(out, name) {
				out = append(out, name)
			}
			rest = after[end+len("</module>"):]
		}
	}
	return out
}

func stripXMLComments(line string) string {
	var out strings.Builder
	rest := line
	for {
		i := strings.Index(rest, "<!--")
		if i < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:i])
		after := rest[i:]
		j := strings.Index(after, "-->")
		if j < 0 {
			break
		}
		rest = after[j+3:]
	}
	return out.String()
}

// SpeedArgs 按配置生成构建提速参数（跳过测试 / 并行线程数）。
// goal 里已写的参数不重复注入；threads >= 2 才加 -T。
func SpeedArgs(goal string, skipTests bool, threads *int64) []string {
	words := strings.Fields(goal)
	var out []string
	if skipTests && !containsWord(words, "-DskipTests") {
		out = append(out, "-DskipTests")
	}
	if !containsWord(words, "-T") && threads != nil && *threads >= 2 {
		out = append(out, "-T", fmt.Sprintf("%d", *threads))
	}
	return out
}

// FindMavenWith 检测构建工具可执行文件。优先级：页面配置 -> DTK_MAVEN 环境变量 ->
// MAVEN_HOME/M2_HOME -> PATH -> 盘符扫描 -> IDEA 自带 Maven。
func FindMavenWith(configured string) (string, string, error) {
	var tried []string
	mvndRel, mvnRel := mavenBinRels()

	if p := strings.TrimSpace(configured); p != "" {
		if hit, src, ok := probeConfigured(p, &tried, "页面配置"); ok {
			return hit, src, nil
		}
	}
	if p := strings.TrimSpace(os.Getenv("DTK_MAVEN")); p != "" {
		if hit, src, ok := probeConfigured(p, &tried, "DTK_MAVEN"); ok {
			return hit, src, nil
		}
	}

	for _, env := range []string{"MAVEN_HOME", "M2_HOME"} {
		home := strings.TrimSpace(os.Getenv(env))
		if home == "" {
			tried = append(tried, env+" 未设置")
			continue
		}
		base := filepath.FromSlash(home)
		if isFile(filepath.Join(base, mvndRel)) {
			return filepath.Join(base, mvndRel), env, nil
		}
		if isFile(filepath.Join(base, mvnRel)) {
			return filepath.Join(base, mvnRel), env, nil
		}
		tried = append(tried, fmt.Sprintf("%s=%s（bin 下无 mvnd/mvn）", env, home))
	}

	if runtime.GOOS == "windows" {
		for _, exe := range []string{"mvnd.cmd", "mvn.cmd"} {
			if hit, ok := lookPath(exe); ok {
				return hit, "PATH", nil
			}
			tried = append(tried, "PATH 中未找到 "+exe)
		}
	} else {
		for _, exe := range []string{"mvnd", "mvn"} {
			if hit, ok := lookPath(exe); ok {
				return hit, "PATH", nil
			}
			tried = append(tried, "PATH 中未找到 "+exe)
		}
	}

	mvndHits, mavenHits := scanDriveRoots()
	if len(mvndHits) > 0 {
		return mvndHits[0], "mvnd（盘符扫描）", nil
	}
	if len(mavenHits) > 0 {
		return mavenHits[0], "maven（盘符扫描）", nil
	}
	tried = append(tried, "盘符扫描未发现 mvnd / maven")

	for _, bin := range ideaBundledMavens() {
		if isFile(bin) {
			return bin, "IDEA 自带", nil
		}
	}
	tried = append(tried, "IDEA 自带 Maven 未找到")

	slog.Error("Maven 探测失败", "tried", tried)
	return "", "", fmt.Errorf(
		"未找到 Maven/mvnd。已尝试：%s。\n解决办法任选其一：① 设置环境变量 MAVEN_HOME 指向 mvnd 或 maven 的解压目录；② 把 mvnd/mvn 所在目录加入 PATH；③ 设置环境变量 DTK_MAVEN 指向 mvnd（或 mvn）完整路径",
		strings.Join(tried, "；"))
}

func probeConfigured(p string, tried *[]string, source string) (string, string, bool) {
	if isFile(p) {
		return p, source, true
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		for _, rel := range mavenDirRels() {
			bin := filepath.Join(p, rel)
			if isFile(bin) {
				return bin, source, true
			}
		}
		*tried = append(*tried, fmt.Sprintf("%s=%s（目录下未找到 mvnd/mvn）", source, p))
		return "", "", false
	}
	*tried = append(*tried, fmt.Sprintf("%s=%s（路径不存在）", source, p))
	return "", "", false
}

func mavenBinRels() (mvnd, mvn string) {
	if runtime.GOOS == "windows" {
		return `bin\mvnd.cmd`, `bin\mvn.cmd`
	}
	return "bin/mvnd", "bin/mvn"
}

func mavenDirRels() []string {
	if runtime.GOOS == "windows" {
		return []string{`bin\mvnd.cmd`, `bin\mvn.cmd`, `mvn\bin\mvn.cmd`}
	}
	return []string{"bin/mvnd", "bin/mvn", "mvn/bin/mvn"}
}

func ideaBundledMavens() []string {
	var out []string
	rel := "plugins/maven/lib/maven3/bin/mvn"
	if runtime.GOOS == "windows" {
		rel = `plugins\maven\lib\maven3\bin\mvn.cmd`
	}
	var roots []string
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			roots = append(roots, filepath.Join(la, "Programs"))
			roots = append(roots, filepath.Join(la, `JetBrains\Toolbox\apps`))
		}
		roots = append(roots, `C:\Program Files\JetBrains`, `C:\Program Files`)
	} else {
		roots = append(roots, "/opt", "/usr/local")
		if home := os.Getenv("HOME"); home != "" {
			roots = append(roots, filepath.Join(home, ".local/share/JetBrains/Toolbox/apps"))
		}
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, e.Name())
			candidates := []string{dir}
			if sub, err := os.ReadDir(dir); err == nil {
				for _, se := range sub {
					if se.IsDir() {
						candidates = append(candidates, filepath.Join(dir, se.Name()))
					}
				}
			}
			for _, c := range candidates {
				checkMavenRel(c, rel, &out)
			}
		}
	}
	sort.Strings(out)
	return dedup(out)
}

func checkMavenRel(dir, rel string, out *[]string) {
	bin := filepath.Join(dir, rel)
	if isFile(bin) {
		*out = append(*out, bin)
	}
	alt := filepath.Join(dir, strings.ReplaceAll(rel, "maven3", "maven"))
	if isFile(alt) {
		*out = append(*out, alt)
	}
}

// scanDriveRoots 盘符根两层启发式扫描。返回 (mvnd 命中, 普通/内嵌 maven 命中)。
func scanDriveRoots() (mvndHits, mavenHits []string) {
	mvndRel, mvndAlt := "bin/mvnd", "bin/mvnd"
	embeddedRel := "mvn/bin/mvn"
	if runtime.GOOS == "windows" {
		mvndRel, mvndAlt = `bin\mvnd.cmd`, `bin\mvnd.bat`
		embeddedRel = `mvn\bin\mvn.cmd`
	}
	var roots []string
	if runtime.GOOS == "windows" {
		for l := 'C'; l <= 'Z'; l++ {
			roots = append(roots, string(l)+":\\")
		}
	} else {
		roots = []string{"/"}
	}
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, top := range entries {
			if !top.IsDir() {
				continue
			}
			topDir := filepath.Join(root, top.Name())
			check := func(dir string) {
				name := strings.ToLower(filepath.Base(dir))
				if strings.Contains(name, "mvnd") {
					if b := filepath.Join(dir, mvndRel); isFile(b) {
						mvndHits = append(mvndHits, b)
						return
					}
					if b := filepath.Join(dir, mvndAlt); isFile(b) {
						mvndHits = append(mvndHits, b)
						return
					}
				}
				if emb := filepath.Join(dir, embeddedRel); isFile(emb) && strings.Contains(name, "mvnd") {
					mavenHits = append(mavenHits, emb)
				}
			}
			check(topDir)
			if sub, err := os.ReadDir(topDir); err == nil {
				for _, e := range sub {
					if e.IsDir() {
						check(filepath.Join(topDir, e.Name()))
					}
				}
			}
		}
	}
	sort.Strings(mvndHits)
	sort.Strings(mavenHits)
	return dedup(mvndHits), dedup(mavenHits)
}

func lookPath(exe string) (string, bool) {
	p, err := exec.LookPath(exe)
	if err != nil {
		return "", false
	}
	return p, true
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func contains(slice []string, v string) bool {
	for _, s := range slice {
		if s == v {
			return true
		}
	}
	return false
}

func containsWord(words []string, w string) bool { return contains(words, w) }

func dedup(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
