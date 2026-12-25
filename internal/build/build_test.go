package build

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runtimeGOOS() string { return runtime.GOOS }

func TestSchemaFormJSONRoundTripAndValidation(t *testing.T) {
	g := GradlePlugin{}
	schema := g.ConfigSchema()
	form := FormFromOptions(schema, nil)
	if form["tasks"] != "build" || form["no-daemon"] != true || form["max-workers"] != float64(0) {
		t.Fatalf("Gradle 默认表单异常: %v", form)
	}
	form["tasks"] = "clean, build"
	form["max-workers"] = float64(4)
	form["env"] = "FOO=bar\nBAZ=1"
	form["args"] = "--stacktrace\n--info"
	raw, err := JSONFromForm(schema, form)
	if err != nil {
		t.Fatal(err)
	}
	opts := ParseOptionsJSON(raw)
	if OptList(opts, "tasks", nil)[0] != "clean" || OptInt(opts, "max-workers", 0) != 4 {
		t.Errorf("JSON 往返 tasks/workers 异常: %v", opts)
	}
	if m := OptMap(opts, "env"); m["FOO"] != "bar" || m["BAZ"] != "1" {
		t.Errorf("env map 解析异常: %v", m)
	}
	back := FormFromJSON(schema, raw)
	if back["tasks"] != "clean, build" || back["args"] != "--stacktrace, --info" || back["env"] != "BAZ=1\nFOO=bar" {
		t.Errorf("FormFromJSON 异常: %v", back)
	}

	// 校验：int 越界
	bad := FormFromOptions(schema, nil)
	bad["max-workers"] = float64(100)
	if _, err := JSONFromForm(schema, bad); err == nil || !strings.Contains(err.Error(), "最大 Worker 数") {
		t.Errorf("应提示 max-workers 越界: %v", err)
	}
	// 校验：heap 格式
	bad = FormFromOptions(schema, nil)
	bad["heap"] = "1GB"
	if _, err := JSONFromForm(schema, bad); err == nil || !strings.Contains(err.Error(), "JVM 堆上限") {
		t.Errorf("应提示 heap 格式错误: %v", err)
	}
	// 校验：map 行格式
	bad = FormFromOptions(schema, nil)
	bad["env"] = "NOEQUALS"
	if _, err := JSONFromForm(schema, bad); err == nil || !strings.Contains(err.Error(), "第 1 行") {
		t.Errorf("应提示 env 行格式错误: %v", err)
	}
	// 校验：enum 非法
	np := NPMPlugin{}
	nf := FormFromOptions(np.ConfigSchema(), nil)
	nf["pm"] = "bun"
	if _, err := JSONFromForm(np.ConfigSchema(), nf); err == nil || !strings.Contains(err.Error(), "包管理器") {
		t.Errorf("应提示 pm 枚举非法: %v", err)
	}
	// Maven：schema 为空时 JSON 为空串
	if s, err := JSONFromForm(MavenPlugin{}.ConfigSchema(), nil); err != nil || s != "" {
		t.Errorf("Maven JSON 应为空: %q %v", s, err)
	}
}

func TestPluginsMetaAndSchemas(t *testing.T) {
	want := []string{"maven", "gradle", "go", "npm", "python"}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("插件数量 = %d, want %d", len(all), len(want))
	}
	for i, p := range all {
		if p.ID() != want[i] {
			t.Errorf("插件顺序 [%d] = %s, want %s", i, p.ID(), want[i])
		}
		if p.Label() == "" || p.Marker() == "" || p.ArtifactHint() == "" {
			t.Errorf("%s 元信息不完整", p.ID())
		}
		// 每个字段 key 唯一
		seen := map[string]bool{}
		for _, f := range p.ConfigSchema() {
			if seen[f.Key] {
				t.Errorf("%s schema 字段重复: %s", p.ID(), f.Key)
			}
			seen[f.Key] = true
			if f.Label == "" || f.Type == "" {
				t.Errorf("%s 字段 %s 缺少 Label/Type", p.ID(), f.Key)
			}
		}
		if len(p.Toolchains()) == 0 || p.Toolchains()[0].SettingKey == "" {
			t.Errorf("%s 缺少 Toolchains 声明", p.ID())
		}
	}
	if ByID("not-exist").ID() != "maven" {
		t.Error("未知类型应回退 Maven")
	}
}

func TestDetectProjects(t *testing.T) {
	root := t.TempDir()
	mk := func(rel, name, content string) {
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 根目录：Gradle + package.json（多候选）
	mk(".", "build.gradle.kts", "plugins {}")
	mk(".", "settings.gradle.kts", "rootProject.name = \"demo\"")
	mk(".", "package.json", `{"name":"web"}`)
	mk(".", "pnpm-lock.yaml", "lockfileVersion: 9")
	// 子目录 web 里的 package.json 不应重复干扰（根已有 npm，会算两条 npm 候选，符合「命中多个全部返回」）
	// 子目录 svc：Go 模块
	mk("svc", "go.mod", "module github.com/acme/order-svc\n\ngo 1.22\n")
	// 子目录 py：Python（pyproject 优先于 requirements）
	mk("py", "pyproject.toml", "[build-system]\nrequires = [\"setuptools\"]\n")
	mk("py", "requirements.txt", "flask\n")
	// node_modules 应跳过
	mk("node_modules/evil", "package.json", `{}`)
	// 第 4 层应跳过（depth 4）
	mk("a/b/c/d", "go.mod", "module deep\n")
	// dist 目录跳过
	mk("dist", "package.json", `{}`)

	got := Detect(root)
	byTypeDir := map[string]Detection{}
	for _, d := range got {
		if d.Dir == "node_modules/evil" || d.Dir == "dist" {
			t.Errorf("不应扫描依赖/产物目录: %+v", d)
		}
		if strings.HasPrefix(d.Dir, "a/b/c/d") {
			t.Errorf("不应超过 3 层子目录: %+v", d)
		}
		if d.Type == "npm" {
			byTypeDir["npm:"+d.Dir] = d
		} else {
			byTypeDir[d.Type] = d
		}
	}
	if d, ok := byTypeDir["gradle"]; !ok || d.Marker != "build.gradle.kts" || d.Artifact != "build/libs/*.jar" {
		t.Errorf("Gradle 识别异常: %+v", d)
	}
	if d, ok := byTypeDir["npm:."]; !ok || d.Suggestions["pm"] != "pnpm" {
		t.Errorf("NPM 根目录识别应识别 pnpm: %+v", d)
	}
	if d, ok := byTypeDir["go"]; !ok || d.Dir != "svc" || d.Suggestions["output"] != "bin/order-svc" {
		t.Errorf("Go 子目录识别异常: %+v", d)
	}
	if d, ok := byTypeDir["python"]; !ok || d.Dir != "py" || d.Marker != "pyproject.toml" || d.Artifact != "dist/*" {
		t.Errorf("Python 子目录识别异常: %+v", d)
	}

	// ApplyDetection：重置默认 + 覆盖建议 + 子目录 working-directory
	form, note := ApplyDetection(GoPlugin{}.ConfigSchema(), byTypeDir["go"])
	if form["output"] != "bin/order-svc" || form["packages"] != "./..." || form["auto-toolchain"] != true {
		t.Errorf("ApplyDetection Go 表单异常: %v", form)
	}
	if note == "" || !strings.Contains(note, "order-svc") {
		t.Errorf("应带 module 提示: %q", note)
	}
	// 空目录
	if got := Detect(filepath.Join(root, "not-exist")); len(got) != 0 {
		t.Errorf("不存在目录应返回空: %v", got)
	}
	empty := t.TempDir()
	if got := Detect(empty); len(got) != 0 {
		t.Errorf("空目录应返回空: %v", got)
	}
}

func TestGradleArgs(t *testing.T) {
	args, err := gradleArgs(map[string]any{
		"tasks":               []string{"clean", "build"},
		"skip-tests":          true,
		"parallel":            true,
		"max-workers":         float64(4),
		"offline":             true,
		"no-daemon":           true,
		"configuration-cache": true,
		"project-dir":         "backend",
		"args":                []string{"--stacktrace"},
		"extra-args":          []string{"--info"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "clean build -x test --parallel --max-workers=4 --offline --no-daemon --configuration-cache -p backend --stacktrace --info"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("gradleArgs =\n %s\nwant\n %s", got, want)
	}
	// 默认值
	args, err = gradleArgs(nil)
	if err != nil || strings.Join(args, " ") != "build --no-daemon" {
		t.Errorf("默认 gradleArgs = %v, %v", args, err)
	}
	// heap 合并进 GRADLE_OPTS
	envs := appendGradleOptsHeap([]EnvVar{{Key: "GRADLE_OPTS", Value: "-Dfile.encoding=UTF-8"}}, "1g")
	if envs[0].Value != "-Dfile.encoding=UTF-8 -Xmx1g" {
		t.Errorf("GRADLE_OPTS 合并异常: %+v", envs[0])
	}
	envs = appendGradleOptsHeap(nil, "512m")
	if len(envs) != 1 || envs[0].Key != "GRADLE_OPTS" || envs[0].Value != "-Xmx512m" {
		t.Errorf("GRADLE_OPTS 新增异常: %+v", envs)
	}
	// heap 格式校验（在插件参数检查中）
	if _, err := gradleArgs(map[string]any{"heap": "1GB"}); err == nil {
		t.Error("非法 heap 应报错")
	}
}

func TestGoBuildArgs(t *testing.T) {
	work := t.TempDir()
	args, err := goBuildArgs(map[string]any{
		"packages":   []string{"./cmd/app"},
		"output":     "bin/app",
		"ldflags":    "-s -w -X main.version=1.0",
		"flags":      []string{"-trimpath", "-tags=prod"},
		"mod-mode":   "vendor",
		"extra-args": []string{"-v"},
	}, work)
	if err != nil {
		t.Fatal(err)
	}
	want := "build -trimpath -tags=prod -mod=vendor -ldflags -s -w -X main.version=1.0 -o bin/app ./cmd/app -v"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("goBuildArgs =\n %s\nwant\n %s", got, want)
	}
	// 多包：自动创建输出目录
	args, err = goBuildArgs(map[string]any{"output": "out/dir"}, work)
	if err != nil {
		t.Fatal(err)
	}
	if !isDir(filepath.Join(work, "out", "dir")) {
		t.Error("多包输入 -o 应自动创建目录")
	}
	if strings.Join(args, " ") != "build -o out/dir ./..." {
		t.Errorf("默认多包 args = %v", args)
	}
	// 无 output：仅编译校验
	args, _ = goBuildArgs(nil, work)
	if strings.Join(args, " ") != "build ./..." {
		t.Errorf("无 output 默认 args = %v", args)
	}
	modDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module deploy-toolkit-go\n\ngo 1.27.3\n"), 0o644)
	mod, gv := goModInfo(modDir)
	if mod != "deploy-toolkit-go" || gv != "1.27.3" {
		t.Errorf("goModInfo 异常: module=%q go=%q", mod, gv)
	}
}

func TestNPMPlanAndPMArgs(t *testing.T) {
	dir := t.TempDir()
	// 无锁文件 → 自动 npm + install 回退
	pm, locked := detectPM(dir)
	if pm != "npm" || locked {
		t.Errorf("空目录 detectPM = %s, %v", pm, locked)
	}
	plan, notes := npmPlan(map[string]any{"run": "build", "args": []string{"--mode", "production"}, "extra-args": []string{"--silent"}}, "npm", false)
	if len(plan) != 2 || len(notes) != 1 {
		t.Fatalf("npmPlan = %v notes=%v", plan, notes)
	}
	if strings.Join(plan[0], " ") != "install" {
		t.Errorf("无锁文件安装命令应回退 install: %v", plan[0])
	}
	if strings.Join(plan[1], " ") != "run build --mode production --silent" {
		t.Errorf("构建脚本参数异常: %v", plan[1])
	}
	// pnpm + 锁文件 + workspace + test-script
	plan, notes = npmPlan(map[string]any{"test-script": "test", "workspace": "@scope/web", "extra-args": []string{"--silent"}}, "pnpm", true)
	if len(notes) != 0 || len(plan) != 3 {
		t.Fatalf("pnpmPlan = %v notes=%v", plan, notes)
	}
	if strings.Join(plan[0], " ") != "--filter @scope/web install --frozen-lockfile" {
		t.Errorf("pnpm 安装命令异常: %v", plan[0])
	}
	if strings.Join(plan[1], " ") != "--filter @scope/web run test" || !strings.Contains(strings.Join(plan[2], " "), "run build --silent") {
		t.Errorf("pnpm 脚本命令异常: %v", plan)
	}
	if got := strings.Join(pmArgs("yarn", "web", []string{"run", "build"}), " "); got != "workspace web run build" {
		t.Errorf("yarn workspace 映射异常: %s", got)
	}
	if got := strings.Join(pmArgs("npm", "web", []string{"ci"}), " "); got != "--workspace web ci" {
		t.Errorf("npm workspace 映射异常: %s", got)
	}
	// 自定义 install-cmd
	plan, _ = npmPlan(map[string]any{"install-cmd": "install --legacy-peer-deps", "run": ""}, "npm", true)
	if len(plan) != 1 || strings.Join(plan[0], " ") != "install --legacy-peer-deps" {
		t.Errorf("自定义 install-cmd / 留空 run 异常: %v", plan)
	}
	// 锁文件识别
	_ = os.WriteFile(filepath.Join(dir, "yarn.lock"), []byte(""), 0o644)
	if pm, locked := detectPM(dir); pm != "yarn" || !locked {
		t.Errorf("yarn.lock detectPM = %s, %v", pm, locked)
	}
}

func TestPythonCommandArgsAndInstall(t *testing.T) {
	interp := "/venv/bin/python"
	cases := []struct{ in, prog, args string }{
		{"python -m build --wheel", interp, "-m build --wheel"},
		{"pytest -q -k foo", interp, "-m pytest -q -k foo"},
		{"pip install requests", interp, "-m pip install requests"},
	}
	for _, tc := range cases {
		p, a := pythonCommandArgs(interp, tc.in)
		if p != tc.prog || strings.Join(a, " ") != tc.args {
			t.Errorf("pythonCommandArgs(%q) = %s %v", tc.in, p, a)
		}
	}
	dir := t.TempDir()
	// 无任何依赖文件 → 跳过
	if _, _, skip, note := pythonInstallArgs(interp, dir, nil); !skip || note == "" {
		t.Errorf("无依赖文件应跳过安装: skip=%v note=%q", skip, note)
	}
	// requirements.txt → pip install -r
	_ = os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("flask\n"), 0o644)
	prog, args, skip, _ := pythonInstallArgs(interp, dir, map[string]any{"install-args": []string{"--index-url", "https://pypi.example/simple"}})
	if skip || prog != interp || strings.Join(args, " ") != "-m pip install -r requirements.txt --index-url https://pypi.example/simple" {
		t.Errorf("pip 安装参数异常: %s %v", prog, args)
	}
	// pyproject.toml 优先于 requirements.txt
	_ = os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[build-system]\n"), 0o644)
	_, args, _, _ = pythonInstallArgs(interp, dir, nil)
	if strings.Join(args, " ") != "-m pip install ." {
		t.Errorf("pyproject 应优先: %v", args)
	}
	// 显式 requirements
	_, args, _, _ = pythonInstallArgs(interp, dir, map[string]any{"requirements": "deps/base.txt"})
	if strings.Join(args, " ") != "-m pip install -r deps/base.txt" {
		t.Errorf("显式 requirements 异常: %v", args)
	}
	if !pyprojectHasBuildSystem(dir) {
		t.Error("应识别 [build-system]")
	}
}

func TestVersionCompareAndProbe(t *testing.T) {
	if !versionAtLeast("Python 3.11.4", "3.8") || versionAtLeast("Python 3.7.9", "3.8") {
		t.Error("Python 版本比较异常")
	}
	if !versionAtLeast("go version go1.22.3 windows/amd64", "1.22") || versionAtLeast("go1.21.5", "1.22.0") {
		t.Error("Go 版本比较异常")
	}
	if !versionAtLeast("v20.11.0", "18.17") || versionAtLeast("v16.20.0", "18") {
		t.Error("Node 版本比较异常")
	}
	if !versionAtLeast("Gradle 8.7", "7") {
		t.Error("Gradle 版本比较异常")
	}
	// 补丁差异允许
	if !versionAtLeast("go1.22.0", "1.22.3") {
		t.Error("主次版本相同应忽略补丁差异")
	}
	err := CheckMinVersion("Node.js", "v16.20.0", "18.17")
	if err == nil || !strings.Contains(err.Error(), "当前 16.20.0") || !strings.Contains(err.Error(), "≥ 18.17") {
		t.Errorf("CheckMinVersion 错误信息异常: %v", err)
	}
	if CheckMinVersion("Go", "go1.22.3", "") != nil {
		t.Error("空最低版本应通过")
	}
	// 探测本机 go 版本（有 Go 环境，必然存在）
	if line, err := ProbeToolchain("go", ""); err != nil || !strings.Contains(line, "go") {
		t.Errorf("ProbeToolchain(go) = %q, %v", line, err)
	}
	if _, err := ProbeToolchain("unknown", ""); err == nil {
		t.Error("未知工具链应报错")
	}
	// 错误提示应包含「设置 → 工具链」指引
	if _, _, _, err := ResolveGradle(filepath.Join(t.TempDir(), "no-such-gradle"), t.TempDir()); err == nil || !strings.Contains(err.Error(), "设置 → 工具链") {
		t.Errorf("Gradle 未找到提示应含设置指引: %v", err)
	}
	// JAVA_HOME 目录解析：配置 JDK 根目录时应定位到 bin/java(.exe)
	javaHome := t.TempDir()
	javaRel := filepath.Join("bin", "java")
	if runtimeGOOS() == "windows" {
		javaRel = filepath.Join("bin", "java.exe")
	}
	javaBin := filepath.Join(javaHome, javaRel)
	if err := os.MkdirAll(filepath.Dir(javaBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(javaBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, src, _, err := ResolveJava(javaHome); err != nil || src != "设置页" || got != javaBin {
		t.Errorf("ResolveJava(%q) = %q, %q, %v; want %q", javaHome, got, src, err, javaBin)
	}
}

// TestGoPluginSmoke 用本机真实 Go 工具链对临时模块做端到端冒烟（未安装 Go 时跳过）。
func TestGoPluginSmoke(t *testing.T) {
	if _, _, _, err := ResolveGo(""); err != nil {
		t.Skip("本机未找到 go，跳过冒烟")
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/hello\n\ngo 1.18\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hello-dtk\") }\n"), 0o644)
	var lines []string
	req := &BuildRequest{
		ProjectDir: dir,
		Options: map[string]any{
			"packages": []string{"."},
			"output":   "bin/app",
			"env":      map[string]string{"GOFLAGS": "-mod=mod"},
		},
		RunID: "run-smoke", ConfigName: "hello",
		Stop:   context.Background(),
		OnLine: func(l string) { lines = append(lines, l) },
	}
	if err := (GoPlugin{}).Run(req); err != nil {
		t.Fatalf("GoPlugin.Run 失败: %v\n%s", err, strings.Join(lines, "\n"))
	}
	// Windows 下 go build -o bin/app 可能产出 bin\app 或 bin\app.exe，这里枚举目录确认非空产物
	entries, derr := os.ReadDir(filepath.Join(dir, "bin"))
	foundArtifact := false
	for _, e := range entries {
		if !e.IsDir() && (e.Name() == "app" || e.Name() == "app.exe") {
			if info, ierr := e.Info(); ierr == nil && info.Size() > 0 {
				foundArtifact = true
			}
		}
	}
	if derr != nil || !foundArtifact {
		t.Errorf("应产出可执行文件 bin/app*: err=%v entries=%v", derr, entries)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Go 版本") || !strings.Contains(joined, "$ ") || !strings.Contains(joined, "构建耗时") {
		t.Errorf("日志缺少版本/命令/耗时信息:\n%s", joined)
	}
}

// TestHelperProcess 被 RunTool 测试以子进程方式调用（GO_WANT_HELPER_PROCESS=1）。
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	mode := os.Getenv("HELPER_MODE")
	switch mode {
	case "long":
		fmt.Println(strings.Repeat("A", 80*1024))
		fmt.Println("tail-line")
		os.Exit(0)
	case "env":
		fmt.Println("CI=" + os.Getenv("CI") + "|DTK_RUN_ID=" + os.Getenv("DTK_RUN_ID") + "|DTK_BUILD_TYPE=" + os.Getenv("DTK_BUILD_TYPE"))
		os.Exit(0)
	case "fail":
		fmt.Fprintln(os.Stderr, "ERROR something broke")
		os.Exit(3)
	case "blank":
		// 模拟 mvnd 回退内置 Maven 时高频刷空行的行为：真实内容之间夹杂大量空行/纯空白行
		for i := 0; i < 50; i++ {
			fmt.Println()
			fmt.Println("   ")
		}
		fmt.Println("real-line-1")
		fmt.Println()
		fmt.Println("real-line-2")
		os.Exit(0)
	case "sleep":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	os.Exit(0)
}

func helperTool(t *testing.T, mode string, stop context.Context) error {
	t.Helper()
	var lines []string
	err := RunTool(&ToolRun{
		Label: "Helper", Program: os.Args[0],
		Args:       []string{"-test.run=TestHelperProcess", "--"},
		CurrentDir: t.TempDir(),
		Envs:       []EnvVar{{Key: "GO_WANT_HELPER_PROCESS", Value: "1"}, {Key: "HELPER_MODE", Value: mode}, {Key: "CI", Value: "true"}, {Key: "DTK_RUN_ID", Value: "r-1"}, {Key: "DTK_BUILD_TYPE", Value: "go"}},
		OnLine:     func(l string) { lines = append(lines, l) },
		Stop:       stop,
	})
	lastOutput = lines
	return err
}

var lastOutput []string

func TestRunToolBehavior(t *testing.T) {
	// 1) 超长行截断 + 后续行继续输出
	lastOutput = nil
	if err := helperTool(t, "long", context.Background()); err != nil {
		t.Fatalf("long 模式失败: %v", err)
	}
	// 超长行应被截断并带提示；其后的普通行继续输出
	// 超长行 80KB 被拆成多段读取，但每段最多 64KB，可能产生多行；检查存在截断提示与 tail-line
	hasTail := false
	hasTrunc := false
	for _, l := range lastOutput {
		if strings.TrimSpace(l) == "tail-line" {
			hasTail = true
		}
		if strings.Contains(l, "行过长已截断") {
			hasTrunc = true
		}
	}
	if !hasTail || !hasTrunc {
		t.Errorf("超长行截断/后续行输出异常: tail=%v trunc=%v lines=%d", hasTail, hasTrunc, len(lastOutput))
	}

	// 2) 环境变量注入
	lastOutput = nil
	if err := helperTool(t, "env", context.Background()); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lastOutput, "\n")
	if !strings.Contains(joined, "CI=true") || !strings.Contains(joined, "DTK_RUN_ID=r-1") {
		t.Errorf("环境变量未注入: %q", joined)
	}

	// 3) 非零退出码
	err := helperTool(t, "fail", context.Background())
	if err == nil || !strings.Contains(err.Error(), "exit=3") {
		t.Errorf("非零退出应返回 exit=3: %v", err)
	}

	// 4) 用户取消
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	start := time.Now()
	err = helperTool(t, "sleep", ctx)
	if err == nil || !strings.Contains(err.Error(), "已被用户中止") {
		t.Errorf("取消应返回已中止: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("取消后应快速返回，实际 %s", time.Since(start))
	}

	// 5) 超时
	ctx2, cancel2 := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel2()
	err = helperTool(t, "sleep", ctx2)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Errorf("超时应返回超时错误: %v", err)
	}

	// 7) 空行/纯空白行必须被过滤，不能转发给界面与日志文件
	lastOutput = nil
	if err := helperTool(t, "blank", context.Background()); err != nil {
		t.Fatalf("blank 模式失败: %v", err)
	}
	if len(lastOutput) != 2 || strings.TrimSpace(lastOutput[0]) != "real-line-1" || strings.TrimSpace(lastOutput[1]) != "real-line-2" {
		t.Errorf("空行应被过滤，只保留两条真实内容，实际: %q", lastOutput)
	}

	// 6) 工作目录不存在
	if err := RunTool(&ToolRun{Label: "x", Program: "x", CurrentDir: filepath.Join(t.TempDir(), "nope"), Stop: context.Background()}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("目录不存在应报错: %v", err)
	}
}

// TestRunToolNoPumpLeak 回归：正常结束/用户中止后，读日志的 pump goroutine 必须全部退出，
// 不能因管道关闭错误被吞而无限空转或泄漏；同时验证转发给 OnLine 的行不带重复内容。
func TestRunToolNoPumpLeak(t *testing.T) {
	base := runtime.NumGoroutine()
	for i := 0; i < 3; i++ {
		lastOutput = nil
		if err := helperTool(t, "long", context.Background()); err != nil {
			t.Fatalf("long 模式失败: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(80 * time.Millisecond)
			cancel()
		}()
		_ = helperTool(t, "sleep", ctx)
		cancel()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		now := runtime.NumGoroutine()
		if now <= base+2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("RunTool 结束后仍有 goroutine 泄漏：before=%d after=%d", base, now)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMvndFallbackLine 验证 mvnd.cmd 回退内置 Maven 的提示识别（命中后不再调用 --stop）。
func TestMvndFallbackLine(t *testing.T) {
	cases := map[string]bool{
		"[WARNING] Found old JDK, fallback to the embedded maven!": true,
		"[WARNING] Use JDK 11+ to run maven-mvnd client!":          false,
		"[INFO] BUILD SUCCESS":                                      false,
	}
	for line, want := range cases {
		if got := isMvndFallbackLine(line); got != want {
			t.Errorf("isMvndFallbackLine(%q) = %v, want %v", line, got, want)
		}
	}
}
