//go:build windows

package instance

import (
	"errors"

	"golang.org/x/sys/windows"
)

// ProcessAlive 判断指定 PID 的进程是否仍在运行（Windows 实现）。
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// 拒绝访问说明进程存在但无权查询；其余（参数非法等）视为不存在
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}
