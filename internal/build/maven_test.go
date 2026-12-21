package build

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPrepareMavenTool(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	cmdPath := filepath.Join(bin, "mvnd.cmd")
	exePath := filepath.Join(bin, "mvnd.exe")
	for _, p := range []string{cmdPath, exePath} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	prog, envs := prepareMavenTool(exePath, nil)
	if prog != cmdPath {
		t.Fatalf("program=%q, want %q", prog, cmdPath)
	}
	found := false
	for _, e := range envs {
		if e.Key == "MVND_CLIENT" && e.Value == "jvm" {
			found = true
		}
	}
	if !found {
		t.Fatalf("envs=%+v, want MVND_CLIENT=jvm", envs)
	}

	// 仅 mvnd.exe、无启动器时回退到同发行版内置 Maven
	root2 := t.TempDir()
	bin2 := filepath.Join(root2, "bin")
	mvn2 := filepath.Join(root2, "mvn", "bin")
	_ = os.MkdirAll(bin2, 0o755)
	_ = os.MkdirAll(mvn2, 0o755)
	exe2 := filepath.Join(bin2, "mvnd.exe")
	bundled := filepath.Join(mvn2, "mvn.cmd")
	_ = os.WriteFile(exe2, []byte("x"), 0o644)
	_ = os.WriteFile(bundled, []byte("x"), 0o644)
	if prog, _ := prepareMavenTool(exe2, nil); prog != bundled {
		t.Fatalf("fallback program=%q, want %q", prog, bundled)
	}

	// 普通 mvn 不受影响
	if prog, envs := prepareMavenTool(bundled, nil); prog != bundled || len(envs) != 0 {
		t.Fatalf("mvn changed: prog=%q envs=%+v", prog, envs)
	}
}

func TestOptionArgs(t *testing.T) {
	req := &BuildRequest{Offline: true, BuildCache: true}
	got := OptionArgs("package", req)
	want := []string{"-o", "-Dmaven.build.cache.enabled=true"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("OptionArgs=%v, want %v", got, want)
	}

	// goal 里已显式声明的参数不重复注入
	req2 := &BuildRequest{Offline: true, BuildCache: true}
	got2 := OptionArgs("package -o -Dmaven.build.cache.enabled=false", req2)
	if len(got2) != 0 {
		t.Fatalf("already-declared args should be skipped: %v", got2)
	}

	// 关闭的开关不注入
	got3 := OptionArgs("package", &BuildRequest{})
	if len(got3) != 0 {
		t.Fatalf("off=default should emit nothing: %v", got3)
	}
}

func TestIsMvndTool(t *testing.T) {
	cases := map[string]bool{
		`D:\code_de\mvnd\bin\mvnd.cmd`: true,
		`/opt/mvnd/bin/mvnd`:           true,
		`mvnd.exe`:                     true,
		`D:\code_de\maven\bin\mvn.cmd`: false,
		`mvn`:                          false,
	}
	for p, want := range cases {
		if got := isMvndTool(p); got != want {
			t.Errorf("isMvndTool(%q)=%v, want %v", p, got, want)
		}
	}
}

func TestWithMavenOptsHeap(t *testing.T) {
	// 空 MAVEN_OPTS → 直接放 -Xmx
	envs := withMavenOptsHeap(nil, "768m")
	if len(envs) != 1 || envs[0].Value != "-Xmx768m" {
		t.Fatalf("envs=%+v", envs)
	}
	// 已有 MAVEN_OPTS 且无 -Xmx → 追加
	envs2 := withMavenOptsHeap([]EnvVar{{Key: "MAVEN_OPTS", Value: "-Dfoo=bar"}}, "1g")
	if envs2[0].Value != "-Dfoo=bar -Xmx1g" {
		t.Fatalf("envs2=%+v", envs2)
	}
	// 已有 -Xmx → 不覆盖
	envs3 := withMavenOptsHeap([]EnvVar{{Key: "MAVEN_OPTS", Value: "-Xmx2g"}}, "768m")
	if envs3[0].Value != "-Xmx2g" {
		t.Fatalf("envs3=%+v", envs3)
	}
}

func TestMergeEnv(t *testing.T) {
	base := []string{"PATH=/bin", "JAVA_HOME=/old"}
	out := mergeEnv(base, []EnvVar{{Key: "JAVA_HOME", Value: "/new"}, {Key: "MVND_CLIENT", Value: "jvm"}})
	if out[0] != "PATH=/bin" {
		t.Fatalf("PATH lost: %+v", out)
	}
	if runtime.GOOS == "windows" {
		if len(out) != 3 {
			t.Fatalf("len=%d, want 3: %+v", len(out), out)
		}
	} else {
		if out[1] != "JAVA_HOME=/new" || out[2] != "MVND_CLIENT=jvm" {
			t.Fatalf("out=%+v", out)
		}
	}
}

func TestNormalizeGoalDefaultsToInstall(t *testing.T) {
	// 留空或只写参数（无生命周期阶段）时补 install；已含阶段的 goal 原样保留。
	cases := map[string]string{
		"":                              "install",
		"   ":                           "install",
		"-DskipTests":                   "install -DskipTests",
		"clean package":                 "clean package",
		"clean install":                 "clean install",
		"deploy -Dmaven.test.skip=true": "deploy -Dmaven.test.skip=true",
	}
	for in, want := range cases {
		if got := NormalizeGoal(in); got != want {
			t.Errorf("NormalizeGoal(%q)=%q, want %q", in, got, want)
		}
	}
}
