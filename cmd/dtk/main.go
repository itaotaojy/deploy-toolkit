// dtk 控制台工具（当前提供 build detect；服务模式等子命令在后续迭代加入）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"deploy-toolkit-go/internal/build"
)

func main() {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "build" && args[1] == "detect" {
		os.Exit(cmdBuildDetect(args[2:]))
	}
	fmt.Fprintln(os.Stderr, "用法：\n  dtk build detect [--dir <项目目录>]\n输出识别到的构建类型与默认值建议（JSON）。")
	os.Exit(2)
}

func cmdBuildDetect(args []string) int {
	dir := "."
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--dir" && i+1 < len(args):
			dir = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--dir="):
			dir = strings.TrimPrefix(args[i], "--dir=")
		case args[i] == "-h" || args[i] == "--help":
			fmt.Println("用法：dtk build detect [--dir <项目目录>]")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知参数：%s\n", args[i])
			return 2
		}
	}
	results := build.Detect(dir)
	if results == nil {
		results = []build.Detection{}
	}
	out, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "序列化失败:", err)
		return 1
	}
	fmt.Println(string(out))
	return 0
}
