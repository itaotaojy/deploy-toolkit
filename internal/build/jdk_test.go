package build

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

func TestJDKListParseFormat(t *testing.T) {
	if got := ParseJDKList(""); got != nil {
		t.Fatalf("空串应返回 nil，实际 %#v", got)
	}
	if got := ParseJDKList("{bad json"); got != nil {
		t.Fatalf("非法 JSON 应返回 nil，实际 %#v", got)
	}
	raw := `[{"name":"JDK8","home":" D:\\jdk8 "},{"name":"","home":""},{"home":"D:\\jdk17"}]`
	list := ParseJDKList(raw)
	if len(list) != 2 {
		t.Fatalf("应过滤全空行得到 2 项，实际 %d: %#v", len(list), list)
	}
	if list[0].Name != "JDK8" || list[0].Home != `D:\jdk8` {
		t.Fatalf("字段未 trim：%#v", list[0])
	}
	if list[1].Name != "" || list[1].Home != `D:\jdk17` {
		t.Fatalf("第二项解析错误：%#v", list[1])
	}
	out := FormatJDKList(list)
	if !strings.Contains(out, "JDK8") || !strings.Contains(out, "jdk17") {
		t.Fatalf("序列化结果异常：%s", out)
	}
	if FormatJDKList(nil) != "" {
		t.Fatal("空列表应序列化为空串")
	}
}

func TestNormalizeLanguageLevel(t *testing.T) {
	cases := map[string]string{
		"8":     "8",
		"1.8":   "8",
		" 11 ":  "11",
		"17.0":  "", // 只接受主版本号
		"abc":   "",
		"":      "",
		"1.8.0": "",
	}
	for in, want := range cases {
		if got := NormalizeLanguageLevel(in); got != want {
			t.Errorf("NormalizeLanguageLevel(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestNormalizeJavaHome(t *testing.T) {
	exe := "java"
	if runtime.GOOS == "windows" {
		exe = "java.exe"
	}
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	javaPath := filepath.Join(binDir, exe)
	if err := os.WriteFile(javaPath, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 选到 java 可执行文件 → 上两级到 JDK 根。
	if got := NormalizeJavaHome(javaPath); got != root {
		t.Errorf("java 文件路径应归一到 JDK 根：got %q want %q", got, root)
	}
	// 选到 bin 目录 → 上一级。
	if got := NormalizeJavaHome(binDir); got != root {
		t.Errorf("bin 目录应归一到 JDK 根：got %q want %q", got, root)
	}
	// 已是 JDK 根 → 原样。
	if got := NormalizeJavaHome(root); got != root {
		t.Errorf("JDK 根应原样返回：got %q", got)
	}
	// 空串与无法识别的不存在路径原样返回（不吞值）。
	if NormalizeJavaHome("") != "" {
		t.Error("空串应返回空串")
	}
	missing := filepath.Join(t.TempDir(), "not-exist")
	if got := NormalizeJavaHome(missing); got != missing {
		t.Errorf("不存在路径应原样返回：got %q", got)
	}
}

func TestMavenCompilerArgs(t *testing.T) {
	if args := MavenCompilerArgs("", "clean package"); args != nil {
		t.Fatalf("空 level 不应注入参数：%v", args)
	}
	if args := MavenCompilerArgs("abc", "clean package"); args != nil {
		t.Fatalf("非法 level 不应注入：%v", args)
	}
	args := MavenCompilerArgs("1.8", "clean package")
	if len(args) != 2 ||
		!contains(args, "-Dmaven.compiler.source=1.8") ||
		!contains(args, "-Dmaven.compiler.target=1.8") {
		t.Fatalf("JDK8 应注入旧式 1.8 版本号，实际 %v", args)
	}

	// 9+ 使用裸主版本号。
	if args17 := MavenCompilerArgs("17", "clean package"); len(args17) != 2 ||
		!contains(args17, "-Dmaven.compiler.source=17") {
		t.Fatalf("JDK17 应注入 17，实际 %v", args17)
	}
	// goal 已显式声明 source / release / target 时不重复注入。
	for _, goal := range []string{
		"clean package -Dmaven.compiler.source=11",
		"deploy -Dmaven.compiler.release=17",
		"package -Dmaven.compiler.target=21",
	} {
		if got := MavenCompilerArgs("8", goal); got != nil {
			t.Errorf("goal 已声明编译属性时应跳过，goal=%q args=%v", goal, got)
		}
	}
}

func TestGradleInitScript(t *testing.T) {
	if _, ok := GradleInitScript(""); ok {
		t.Fatal("空 level 不应生成脚本")
	}
	script, ok := GradleInitScript("17")
	if !ok {
		t.Fatal("17 应生成脚本")
	}
	for _, want := range []string{
		"JavaCompile",
		"sourceCompatibility = '17'",
		"targetCompatibility = '17'",
		"gradle.taskGraph.whenReady",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("init 脚本缺少 %q：\n%s", want, script)
		}
	}

	// Java 8 使用 1.8 token（Gradle 同样接受）。
	script8, ok := GradleInitScript("8")
	if !ok || !strings.Contains(script8, "sourceCompatibility = '1.8'") {
		t.Fatalf("Java 8 脚本应使用 1.8：ok=%v\n%s", ok, script8)
	}
}

func TestMergeJavaOptions(t *testing.T) {
	// Maven 旧表单：基础 JSON 为空，仅写 Java 选项。
	out, err := MergeJavaOptions("", "maven", `D:\jdk17`, "17")
	if err != nil {
		t.Fatal(err)
	}
	opts := ParseOptionsJSON(out)
	if opts[JDKOptionHome] != `D:\jdk17` || opts[OptionLanguageLevel] != "17" {
		t.Fatalf("Maven Java 选项合并错误：%s", out)
	}

	// 清空值时删除键；全部为空且无其他选项时返回空串。
	out, err = MergeJavaOptions(out, "maven", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("Java 键清空后应返回空 JSON 串，实际 %q", out)
	}

	// Gradle 已有 schema 选项时保留它们并追加 Java 键。
	base := `{"tasks":["build"],"skip-tests":true}`
	out, err = MergeJavaOptions(base, "gradle", "/jdk21", "21")
	if err != nil {
		t.Fatal(err)
	}
	opts = ParseOptionsJSON(out)
	if opts[JDKOptionHome] != "/jdk21" || opts[OptionLanguageLevel] != "21" {
		t.Fatalf("Gradle Java 选项缺失：%s", out)
	}
	if _, ok := opts["skip-tests"]; !ok {
		t.Fatalf("原有 schema 选项丢失：%s", out)
	}

	// 非 Java 类型不写入 Java 键。
	out, err = MergeJavaOptions(`{"run-tests":true}`, "go", "/jdk8", "8")
	if err != nil {
		t.Fatal(err)
	}
	opts = ParseOptionsJSON(out)
	if _, ok := opts[JDKOptionHome]; ok {
		t.Fatalf("Go 配置不应写入 jdk 键：%s", out)
	}
}

func TestRequestFromConfigJDKOverride(t *testing.T) {
	cfg := &model.DeployConfig{
		Name:         "cmdb",
		BuildType:    "maven",
		ProjectDir:   t.TempDir(),
		BuildOptions: `{"jdk-home":"  D:\\per-config-jdk  ","language-level":"8"}`,
	}
	get := func(key string) string {
		if key == "java_home" {
			return `D:\global-jdk`
		}
		return ""
	}
	req := RequestFromConfig(cfg, get, "run-1", nil, context.Background())
	if req.JavaHome != `D:\per-config-jdk` {
		t.Fatalf("配置级 jdk-home 应覆盖全局，实际 %q", req.JavaHome)
	}
	if OptString(req.Options, OptionLanguageLevel, "") != "8" {
		t.Fatalf("language-level 未进入请求选项：%#v", req.Options)
	}

	// 未配置 jdk-home 时回退全局 java_home。
	cfg2 := &model.DeployConfig{Name: "cmdb2", BuildType: "gradle", ProjectDir: t.TempDir()}
	req2 := RequestFromConfig(cfg2, get, "run-2", nil, context.Background())
	if req2.JavaHome != `D:\global-jdk` {
		t.Fatalf("应回退全局 JAVA_HOME，实际 %q", req2.JavaHome)
	}

	// 无 getSetting 且无配置时为空，不 panic。
	req3 := RequestFromConfig(cfg2, nil, "run-3", nil, nil)
	if req3.JavaHome != "" {
		t.Fatalf("无设置来源时应为空，实际 %q", req3.JavaHome)
	}
}
