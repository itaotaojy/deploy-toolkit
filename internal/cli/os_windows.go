//go:build windows

package cli

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// applyDirACL 收紧数据目录 ACL：Administrators 与 SYSTEM 完全控制；普通用户仅 logs 目录可读。
// withUsersRead=true 时对整个目录授予 Users 只读（一般仅用于日志目录）。
// 通过系统自带 icacls 实现；失败时静默忽略（不应阻断安装）。
func applyDirACL(dir string, withUsersRead bool) {
	base := []string{dir, "/inheritance:r",
		"/grant:r", "*S-1-5-18:(OI)(CI)F", // SYSTEM
		"/grant:r", "*S-1-5-32-544:(OI)(CI)F", // Administrators
	}
	if withUsersRead {
		base = append(base, "/grant:r", "*S-1-5-32-545:(OI)(CI)RX") // Users 只读
	}
	_ = exec.Command("icacls", base...).Run()
}

// queryEventLog 读取 Windows Application 事件日志中来源为 DeployToolkit 的最近 n 条记录。
func queryEventLog(n int) (string, error) {
	if n <= 0 {
		n = 20
	}
	q := "*[System[Provider[@Name='DeployToolkit']]]"
	cmd := exec.Command("wevtutil", "qe", "Application", "/q:"+q, "/c:"+strconv.Itoa(n), "/rd:true", "/f:text")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	text := string(out)
	if strings.TrimSpace(text) == "" {
		return "（事件日志中暂无 DeployToolkit 记录）\n", nil
	}
	return text, nil
}
