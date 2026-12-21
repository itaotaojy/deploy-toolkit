package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"deploy-toolkit-go/internal/build"
)

// cmdBuild 实现 dtk build 子命令：技术栈识别与工具链探测（F-B15，GUI 等价 CLI）。
func cmdBuild(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：dtk build <detect|toolchains> [选项]（dtk build help 查看详细用法）")
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "detect":
		return cmdBuildDetect(rest, stdout, stderr)
	case "toolchains":
		return cmdBuildToolchains(rest, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, `用法：dtk build <子命令> [选项]

  detect [--dir D]        识别项目技术栈（Maven/Gradle/NPM/Go/Python），输出 JSON（与 GUI 识别一致）
  toolchains [--json] [--data-dir D]
                          探测本机工具链（Maven/Gradle/Go/Node/Python）并输出版本

通用选项：--data-dir D 指定数据目录（toolchains 读取其中保存的工具路径设置）`)
		return 0
	default:
		fmt.Fprintf(stderr, "未知 build 子命令：%s\n", sub)
		return 2
	}
}

func buildFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dtk build "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func cmdBuildDetect(args []string, stdout, stderr io.Writer) int {
	fs := buildFlagSet("detect", stderr)
	dir := fs.String("dir", ".", "项目目录")
	args = normalizePluginArgs(args, "json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	raw := strings.TrimSpace(*dir)
	if raw == "" {
		raw = "."
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		fmt.Fprintln(stderr, "解析目录失败:", err)
		return 2
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		fmt.Fprintf(stderr, "目录不存在或不是目录：%s\n", raw)
		return 2
	}
	cands := build.Detect(abs)
	if cands == nil {
		cands = []build.Detection{}
	}
	out := map[string]any{
		"dir":        abs,
		"count":      len(cands),
		"candidates": cands,
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	fmt.Fprintln(stdout, string(data))
	return 0
}

func cmdBuildToolchains(args []string, stdout, stderr io.Writer) int {
	fs := buildFlagSet("toolchains", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	type row struct {
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		SettingKey string `json:"settingKey"`
		MinVersion string `json:"minVersion,omitempty"`
		OK         bool   `json:"ok"`
		Version    string `json:"version,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	var rows []row
	seen := map[string]bool{}
	for _, p := range build.All() {
		for _, tc := range p.Toolchains() {
			if seen[tc.Kind] {
				continue
			}
			seen[tc.Kind] = true
			configured := ""
			if st != nil && tc.SettingKey != "" {
				if v, e := st.GetSetting(tc.SettingKey); e == nil {
					configured = strings.TrimSpace(v)
				}
			}
			version, perr := build.ProbeToolchain(tc.Kind, configured)
			r := row{Kind: tc.Kind, Name: tc.Name, SettingKey: tc.SettingKey, MinVersion: tc.MinVersion}
			if perr != nil {
				r.Error = perr.Error()
			} else {
				r.OK = true
				r.Version = strings.TrimSpace(version)
			}
			rows = append(rows, r)
		}
	}
	if *asJSON {
		if rows == nil {
			rows = []row{}
		}
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	for _, r := range rows {
		if r.OK {
			fmt.Fprintf(stdout, "%-8s ✓ %s\n", r.Name, r.Version)
		} else {
			fmt.Fprintf(stdout, "%-8s ⚠ %s\n", r.Name, r.Error)
		}
	}
	return 0
}
