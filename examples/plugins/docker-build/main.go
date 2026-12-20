// docker-build 示例插件：实现 dtk.plugin/v1 stdio NDJSON JSON-RPC 协议。
//
// 行为：
//   - initialize：保存 inputs / workspace / secrets，返回 protocolVersion=1；
//   - run：执行 `docker build -t <image>:<tag> -f <dockerfile> .`，push=true 时追加 `docker push`，
//     过程输出以 log 通知流式回传；成功返回 outputs.image；
//   - cancel：收到取消通知后立即退出（由宿主终止子进程树）。
//
// 构建：go build -o bin/docker-build .（Windows：go build -o bin/docker-build.exe .）
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func write(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = os.Stdout.Write(b)
}

func logMsg(level, text string) {
	write(map[string]any{
		"jsonrpc": "2.0",
		"method":  "log",
		"params":  map[string]any{"level": level, "text": text},
	})
}

func respond(id json.RawMessage, result any, rerr *rpcError) {
	write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result, "error": rerr})
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var workspace string
	inputs := map[string]any{}
	secrets := map[string]string{}

	for sc.Scan() {
		var msg rpcMessage
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			var params struct {
				ProtocolVersion int               `json:"protocolVersion"`
				Workspace       string            `json:"workspace"`
				Inputs          map[string]any    `json:"inputs"`
				Secrets         map[string]string `json:"secrets"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			workspace = params.Workspace
			if params.Inputs != nil {
				inputs = params.Inputs
			}
			if params.Secrets != nil {
				secrets = params.Secrets
			}
			respond(msg.ID, map[string]any{"protocolVersion": 1}, nil)

		case "run":
			exitCode, outputs, err := runBuild(workspace, inputs, secrets)
			if err != nil {
				logMsg("error", err.Error())
				respond(msg.ID, map[string]any{"exitCode": 1, "outputs": map[string]any{}}, nil)
				return
			}
			respond(msg.ID, map[string]any{"exitCode": exitCode, "outputs": outputs}, nil)

		case "cancel":
			logMsg("warn", "收到取消通知，docker-build 退出")
			return
		}
	}
}

func strInput(inputs map[string]any, key, def string) string {
	if v, ok := inputs[key]; ok && v != nil {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return def
}

func boolInput(inputs map[string]any, key string, def bool) bool {
	if v, ok := inputs[key]; ok && v != nil {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}

func runBuild(workspace string, inputs map[string]any, secrets map[string]string) (int, map[string]any, error) {
	image := strInput(inputs, "image", "")
	if image == "" {
		return 1, nil, fmt.Errorf("缺少必填参数 image")
	}
	dockerfile := strInput(inputs, "dockerfile", "Dockerfile")
	tag := strInput(inputs, "tag", "latest")
	fullRef := image + ":" + tag

	dockerBin := "docker"
	if v := strings.TrimSpace(os.Getenv("DTK_DOCKER_BIN")); v != "" {
		dockerBin = v
	}
	if _, err := exec.LookPath(dockerBin); err != nil {
		return 1, nil, fmt.Errorf("未找到 docker 命令，请确认已安装 Docker 并在 PATH 中")
	}
	if workspace == "" {
		wd, err := os.Getwd()
		if err != nil {
			return 1, nil, err
		}
		workspace = wd
	}

	args := []string{"build", "-f", dockerfile, "-t", fullRef}
	if extra, ok := inputs["build_args"].(map[string]any); ok && len(extra) > 0 {
		keys := make([]string, 0, len(extra))
		for k := range extra {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			args = append(args, "--build-arg", fmt.Sprintf("%s=%v", k, extra[k]))
		}
	}
	args = append(args, ".")
	logMsg("info", fmt.Sprintf("执行：%s %s", dockerBin, strings.Join(args, " ")))
	if code := runCmd(dockerBin, args, workspace, nil); code != 0 {
		return code, nil, nil
	}

	if boolInput(inputs, "push", false) {
		if _, ok := secrets["registry_password"]; ok {
			logMsg("warn", "检测到 secrets.registry_password：请使用 docker login 预先登录，本插件不会在命令行传递密码")
		}
		logMsg("info", fmt.Sprintf("执行：%s push %s", dockerBin, fullRef))
		if code := runCmd(dockerBin, []string{"push", fullRef}, workspace, nil); code != 0 {
			return code, nil, nil
		}
	}
	logMsg("info", "镜像构建完成："+fullRef)
	return 0, map[string]any{"image": fullRef}, nil
}

func runCmd(bin string, args []string, dir string, extraEnv []string) int {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	lw := &lineLogger{}
	cmd.Stdout = lw
	cmd.Stderr = lw
	if err := cmd.Run(); err != nil {
		lw.Flush()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		logMsg("error", fmt.Sprintf("执行 %s 失败：%v", bin, err))
		return 1
	}
	lw.Flush()
	return 0
}

// lineLogger 将子进程 stdout/stderr 按行转为 log 通知（并发安全）。
type lineLogger struct {
	mu  sync.Mutex
	buf []byte
}

func (w *lineLogger) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := strings.IndexByte(string(w.buf), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		if line != "" {
			logMsg("info", line)
		}
	}
	return len(p), nil
}

func (w *lineLogger) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if line := strings.TrimSpace(string(w.buf)); line != "" {
		logMsg("info", line)
	}
	w.buf = nil
}
