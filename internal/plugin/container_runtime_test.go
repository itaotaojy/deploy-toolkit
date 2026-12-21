package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const fakeDockerMain = `package main

import (
	"bufio"
	"encoding/json"
	"os"
)

func logArgs(args []string) {
	p := os.Getenv("FAKE_DOCKER_LOG")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(args)
}

func out(v any) {
	_ = json.NewEncoder(os.Stdout).Encode(v)
}

func main() {
	args := os.Args[1:]
	if len(args) < 1 {
		os.Exit(2)
	}
	switch args[0] {
	case "image":
		logArgs(args)
		if os.Getenv("FAKE_DOCKER_IMAGE_EXISTS") == "1" {
			os.Exit(0)
		}
		os.Exit(1)
	case "build":
		logArgs(args)
		if os.Getenv("FAKE_DOCKER_BUILD_FAIL") == "1" {
			_, _ = os.Stderr.WriteString("fake build failure")
			os.Exit(1)
		}
		os.Exit(0)
	case "run":
		logArgs(args)
		sc := bufio.NewScanner(os.Stdin)
		var inputs map[string]any
		for sc.Scan() {
			var msg map[string]any
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				continue
			}
			id := msg["id"]
			method, _ := msg["method"].(string)
			switch method {
			case "initialize":
				if p, ok := msg["params"].(map[string]any); ok {
					inputs, _ = p["inputs"].(map[string]any)
				}
				out(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
			case "run":
				text, _ := inputs["message"].(string)
				out(map[string]any{"jsonrpc": "2.0", "method": "log", "params": map[string]any{"level": "info", "text": "container echo " + text}})
				out(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"exitCode": 0, "outputs": map[string]any{"echo": text}}})
			}
		}
	}
}
`

func buildFakeDocker(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not found in PATH")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(fakeDockerMain), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fakedocker\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "docker")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command(goBin, "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake docker failed: %v\n%s", err, b)
	}
	return out
}

func installContainerPlugin(t *testing.T, fakeDocker, name string, perms []string, withDockerfile bool) (*Manager, string, string) {
	t.Helper()
	dataDir := t.TempDir()
	pkgDir := t.TempDir()
	src := filepath.Join(pkgDir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	m := testManifest(name, "1.0.0")
	m.Runtime = RuntimeContainer
	// 容器模式只用 entrypoint 声明支持平台，不要求平台二进制存在
	m.Entrypoint = map[string]string{PlatformKey(runtime.GOOS, runtime.GOARCH): "bin/plugin"}
	m.Permissions = perms
	if err := os.WriteFile(filepath.Join(src, ManifestFileName), []byte(manifestYAML(t, m)), 0o644); err != nil {
		t.Fatal(err)
	}
	if withDockerfile {
		if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(pkgDir, name+"-1.0.0.tar.gz")
	if _, err := Pack(src, archive); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	mgr, _ := newTestManager(t, dataDir, "", "2.0.0")
	mgr.SetDockerBin(fakeDocker)
	if _, err := mgr.Install(context.Background(), InstallRequest{LocalPath: archive}); err != nil {
		t.Fatalf("Install container plugin: %v", err)
	}
	ws := t.TempDir()
	return mgr, ws, filepath.Join(dataDir, "plugins", name, "1.0.0")
}

func readDockerLog(t *testing.T, path string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake docker log: %v", err)
	}
	var calls [][]string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatalf("bad docker log line %q: %v", line, err)
		}
		calls = append(calls, args)
	}
	return calls
}

func TestContainerRunStepBuildAndRun(t *testing.T) {
	fake := buildFakeDocker(t)
	mgr, ws, dir := installContainerPlugin(t, fake, "container-echo", []string{"exec"}, true)
	logPath := filepath.Join(t.TempDir(), "docker.log")
	image := PluginImageName("container-echo", "1.0.0")
	if image != "dtk-plugin-container-echo:1.0.0" {
		t.Fatalf("unexpected image name %q", image)
	}

	var logs []string
	res, err := mgr.RunStep(context.Background(), RunRequest{
		PluginName: "container-echo",
		Version:    "1.0.0",
		Inputs:     map[string]any{"message": "hi-container"},
		Workspace:  ws,
		Env:        map[string]string{"FAKE_DOCKER_LOG": logPath},
		Log:        func(line string, level int) { logs = append(logs, line) },
	})
	if err != nil {
		t.Fatalf("RunStep container: %v", err)
	}
	if res.ExitCode != 0 || res.Outputs["echo"] != "hi-container" {
		t.Fatalf("unexpected result: %+v", res)
	}
	found := false
	for _, l := range logs {
		if l == "container echo hi-container" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected plugin log line, got %v", logs)
	}

	calls := readDockerLog(t, logPath)
	if len(calls) != 3 {
		t.Fatalf("expected inspect+build+run, got %v", calls)
	}
	if strings.Join(calls[0], " ") != "image inspect "+image {
		t.Fatalf("inspect args mismatch: %v", calls[0])
	}
	if strings.Join(calls[1], " ") != "build -t "+image+" "+dir {
		t.Fatalf("build args mismatch: %v", calls[1])
	}
	wantRun := strings.Join([]string{
		"run", "--rm", "-i", "--network", "none",
		"-v", ws + ":" + ContainerWorkspace,
		"-w", ContainerWorkspace,
		image,
	}, " ")
	if strings.Join(calls[2], " ") != wantRun {
		t.Fatalf("run args mismatch:\n got: %s\nwant: %s", strings.Join(calls[2], " "), wantRun)
	}
}

func TestContainerPermissionsNetworkAndMounts(t *testing.T) {
	fake := buildFakeDocker(t)
	// network + fs-read → bridge + 只读挂载插件目录
	mgr, ws, dir := installContainerPlugin(t, fake, "container-net", []string{"network", "fs-read"}, true)
	logPath := filepath.Join(t.TempDir(), "docker.log")
	if _, err := mgr.RunStep(context.Background(), RunRequest{
		PluginName: "container-net", Version: "1.0.0",
		Inputs: map[string]any{"message": "x"}, Workspace: ws,
		Env: map[string]string{"FAKE_DOCKER_LOG": logPath, "FAKE_DOCKER_IMAGE_EXISTS": "1"},
	}); err != nil {
		t.Fatalf("RunStep: %v", err)
	}
	calls := readDockerLog(t, logPath)
	if len(calls) != 2 {
		t.Fatalf("image exists should skip build, got %v", calls)
	}
	run := strings.Join(calls[1], " ")
	if !strings.Contains(run, "--network bridge") || !strings.Contains(run, "-v "+dir+":"+ContainerPluginDir+":ro") {
		t.Fatalf("expected bridge + ro plugin mount, got: %s", run)
	}

	// fs-write → 读写挂载
	mgr2, ws2, dir2 := installContainerPlugin(t, fake, "container-write", []string{"fs-write"}, true)
	logPath2 := filepath.Join(t.TempDir(), "docker.log")
	if _, err := mgr2.RunStep(context.Background(), RunRequest{
		PluginName: "container-write", Version: "1.0.0",
		Inputs: map[string]any{"message": "y"}, Workspace: ws2,
		Env: map[string]string{"FAKE_DOCKER_LOG": logPath2},
	}); err != nil {
		t.Fatalf("RunStep: %v", err)
	}
	run2 := strings.Join(readDockerLog(t, logPath2)[len(readDockerLog(t, logPath2))-1], " ")
	if !strings.Contains(run2, "--network none") || !strings.Contains(run2, "-v "+dir2+":"+ContainerPluginDir+":rw") {
		t.Fatalf("expected none + rw plugin mount, got: %s", run2)
	}
}

func TestContainerRuntimeErrors(t *testing.T) {
	fake := buildFakeDocker(t)
	// 构建失败
	mgr, ws, _ := installContainerPlugin(t, fake, "container-fail", []string{"exec"}, true)
	_, err := mgr.RunStep(context.Background(), RunRequest{
		PluginName: "container-fail", Version: "1.0.0",
		Inputs: map[string]any{"message": "x"}, Workspace: ws,
		Env: map[string]string{"FAKE_DOCKER_BUILD_FAIL": "1"},
	})
	if err == nil || !strings.Contains(err.Error(), "构建插件容器镜像") {
		t.Fatalf("expected build error, got %v", err)
	}

	// docker CLI 不可用
	mgr2, ws2, _ := installContainerPlugin(t, fake, "container-nodocker", []string{"exec"}, true)
	mgr2.SetDockerBin(filepath.Join(t.TempDir(), "no-such-docker"))
	_, err = mgr2.RunStep(context.Background(), RunRequest{
		PluginName: "container-nodocker", Version: "1.0.0",
		Inputs: map[string]any{"message": "x"}, Workspace: ws2,
	})
	if err == nil || !strings.Contains(err.Error(), "容器运行时不可用") {
		t.Fatalf("expected docker unavailable error, got %v", err)
	}

	// 容器插件缺少 Dockerfile 无法安装
	_, _, _ = func() (*Manager, string, string) {
		dataDir := t.TempDir()
		pkgDir := t.TempDir()
		src := filepath.Join(pkgDir, "src")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		m := testManifest("container-nodf", "1.0.0")
		m.Runtime = RuntimeContainer
		m.Entrypoint = map[string]string{PlatformKey(runtime.GOOS, runtime.GOARCH): "bin/plugin"}
		_ = os.WriteFile(filepath.Join(src, ManifestFileName), []byte(manifestYAML(t, m)), 0o644)
		archive := filepath.Join(pkgDir, "nodf.tar.gz")
		if _, err := Pack(src, archive); err != nil {
			t.Fatal(err)
		}
		m2, _ := newTestManager(t, dataDir, "", "2.0.0")
		if _, err := m2.Install(context.Background(), InstallRequest{LocalPath: archive}); err == nil || !strings.Contains(err.Error(), "Dockerfile") {
			t.Fatalf("expected missing Dockerfile error, got %v", err)
		}
		return m2, "", ""
	}()
}
