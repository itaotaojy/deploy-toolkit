//go:build windows

package winservice

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modShell32         = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteEx = modShell32.NewProc("ShellExecuteExW")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	swShowNormal          = 1
)

// shellExecuteInfo 对应 SHELLEXECUTEINFOW（仅保留用到的字段，布局需与系统结构一致）。
type shellExecuteInfo struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       uintptr
}

// RunElevated 以管理员身份（UAC 提权）启动 exe 并等待其退出，返回子进程退出码。
// 用户在 UAC 弹窗中点取消时返回错误（包含 ERROR_CANCELLED）。
func RunElevated(exe string, args []string) (uint32, error) {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return 0, err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	paramStr := ""
	for i, a := range args {
		if i > 0 {
			paramStr += " "
		}
		paramStr += syscallEscapeArg(a)
	}
	var params *uint16
	if paramStr != "" {
		params, err = windows.UTF16PtrFromString(paramStr)
		if err != nil {
			return 0, err
		}
	}
	info := shellExecuteInfo{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		nShow:        swShowNormal,
	}
	r1, _, callErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	if r1 == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return 0, errors.New("已取消管理员授权（UAC）")
		}
		return 0, fmt.Errorf("提权启动失败: %v", callErr)
	}
	if info.hProcess == 0 {
		return 0, errors.New("提权进程未返回句柄")
	}
	h := windows.Handle(info.hProcess)
	defer windows.CloseHandle(h)
	if _, werr := windows.WaitForSingleObject(h, windows.INFINITE); werr != nil {
		return 0, fmt.Errorf("等待提权进程结束失败: %w", werr)
	}
	var code uint32
	if gerr := windows.GetExitCodeProcess(h, &code); gerr != nil {
		return 0, fmt.Errorf("读取提权进程退出码失败: %w", gerr)
	}
	return code, nil
}

// syscallEscapeArg 按 Windows 命令行规则为含空格/引号的参数加引号（与 syscall.EscapeArg 等价）。
func syscallEscapeArg(s string) string {
	if s == "" {
		return `""`
	}
	needQuote := false
	for _, c := range s {
		if c == ' ' || c == '\t' || c == '"' {
			needQuote = true
			break
		}
	}
	if !needQuote {
		return s
	}
	out := make([]rune, 0, len(s)+2)
	out = append(out, '"')
	backslashes := 0
	for _, c := range s {
		switch c {
		case '\\':
			backslashes++
		case '"':
			for i := 0; i < backslashes*2+1; i++ {
				out = append(out, '\\')
			}
			out = append(out, '"')
			backslashes = 0
		default:
			for i := 0; i < backslashes; i++ {
				out = append(out, '\\')
			}
			backslashes = 0
			out = append(out, c)
		}
	}
	for i := 0; i < backslashes*2; i++ {
		out = append(out, '\\')
	}
	out = append(out, '"')
	return string(out)
}
