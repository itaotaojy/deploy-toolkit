//go:build windows

package notify

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// Windows 桌面应用发送系统 Toast 必须拥有已注册的 AppUserModelID（AUMID）：
// 在开始菜单「程序」目录下创建指向本程序的快捷方式，并在快捷方式属性中写入
// System.AppUserModel.ID。否则 CreateToastNotifier.Show() 会表面成功、但系统静默丢弃通知。
const (
	toastAUMID         = "Deploy.Toolkit.App"
	toastShortcutName  = "Deploy Toolkit.lnk"
	toastWorkingTitle  = "Deploy Toolkit"
	clsidShellLink     = "00021401-0000-0000-C000-000000000046"
	iidShellLinkW      = "000214F9-0000-0000-C000-000000000046"
	iidPropertyStore   = "886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99"
	iidPersistFile     = "0000010B-0000-0000-C000-000000000046"
	pkeyAppUserModelID = "9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"
)

var (
	toastShortcutMu   sync.Mutex
	toastShortcutDone bool

	modOle32          = syscall.NewLazyDLL("ole32.dll")
	modShell32        = syscall.NewLazyDLL("shell32.dll")
	procCoInitialize  = modOle32.NewProc("CoInitializeEx")
	procCoUninit      = modOle32.NewProc("CoUninitialize")
	procCoCreateInst  = modOle32.NewProc("CoCreateInstance")
	procSHChangeNotif = modShell32.NewProc("SHChangeNotify")
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func mustGUID(s string) comGUID {
	var g comGUID
	var d [16]byte
	if len(s) != 36 {
		panic("invalid GUID: " + s)
	}
	hex := func(b byte) byte {
		switch {
		case b >= '0' && b <= '9':
			return b - '0'
		case b >= 'a' && b <= 'f':
			return b - 'a' + 10
		case b >= 'A' && b <= 'F':
			return b - 'A' + 10
		default:
			panic("invalid GUID: " + s)
		}
	}
	raw := make([]byte, 0, 16)
	for i := 0; i < len(s); i++ {
		if s[i] == '-' {
			continue
		}
		if i+1 >= len(s) {
			panic("invalid GUID: " + s)
		}
		raw = append(raw, hex(s[i])<<4|hex(s[i+1]))
		i++
	}
	if len(raw) != 16 {
		panic("invalid GUID: " + s)
	}
	copy(d[:], raw)
	g.Data1 = uint32(d[0])<<24 | uint32(d[1])<<16 | uint32(d[2])<<8 | uint32(d[3])
	g.Data2 = uint16(d[4])<<8 | uint16(d[5])
	g.Data3 = uint16(d[6])<<8 | uint16(d[7])
	copy(g.Data4[:], d[8:16])
	return g
}

// propertyKey 对应 Windows SDK 的 PROPERTYKEY（GUID + DWORD pid）。
type propertyKey struct {
	fmtid comGUID
	pid   uint32
}

// propVariant 对应 PROPVARIANT：这里只使用 VT_LPWSTR（31）保存字符串。
type propVariant struct {
	vt   uint16
	pad  [6]byte
	val  uintptr
	_pad uintptr
}

// comVtable 是 COM 对象虚表的函数指针数组（前 3 项为 IUnknown 的 QueryInterface/AddRef/Release）。
type comVtable [64]uintptr

// comCall 通过 COM 对象虚表调用指定序号的接口方法。
func comCall(obj unsafe.Pointer, index int, args ...uintptr) int32 {
	vtbl := *(**comVtable)(obj)
	fn := vtbl[index]
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, uintptr(obj))
	callArgs = append(callArgs, args...)
	r1, _, _ := syscall.SyscallN(fn, callArgs...)
	runtime.KeepAlive(obj)
	return int32(r1)
}

func hresultErr(what string, hr int32) error {
	if hr >= 0 {
		return nil
	}
	return fmt.Errorf("%s 失败 (HRESULT 0x%08X)", what, uint32(hr))
}

// ensureToastShortcut 确保开始菜单存在带 AUMID 的快捷方式（进程内只执行一次）。
func ensureToastShortcut() bool {
	toastShortcutMu.Lock()
	defer toastShortcutMu.Unlock()
	if toastShortcutDone {
		return true
	}
	// 在独立且锁定 OS 线程的 goroutine 中初始化 COM，避免影响调用方线程。
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- createToastShortcut()
	}()
	if err := <-done; err != nil {
		slog.Warn("注册系统 Toast 快捷方式失败，系统通知将回退为弹窗", "err", err)
		return false
	}
	toastShortcutDone = true
	return true
}

// EnsureToastReady 供界面启动时提前注册 Toast 快捷方式，避免首次发送时 Explorer 尚未索引。
func EnsureToastReady() {
	_ = ensureToastShortcut()
}

func createToastShortcut() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取程序路径失败: %w", err)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return fmt.Errorf("解析程序路径失败: %w", err)
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		cfgDir = os.Getenv("APPDATA")
	}
	if cfgDir == "" {
		return errors.New("无法定位用户配置目录")
	}
	lnkDir := filepath.Join(cfgDir, "Microsoft", "Windows", "Start Menu", "Programs")
	if err := os.MkdirAll(lnkDir, 0o755); err != nil {
		return fmt.Errorf("创建开始菜单目录失败: %w", err)
	}
	return writeToastShortcut(exe, filepath.Join(lnkDir, toastShortcutName))
}

// writeToastShortcut 把指向 exe 且带 AUMID 的快捷方式写入 lnkPath。
func writeToastShortcut(exe, lnkPath string) error {
	hr, _, _ := procCoInitialize.Call(0, 2) // COINIT_APARTMENTTHREADED
	if hr != 0 && hr != 1 {                 // S_OK / S_FALSE
		return fmt.Errorf("CoInitializeEx 失败 (HRESULT 0x%08X)", uint32(hr))
	}
	defer procCoUninit.Call()

	clsid := mustGUID(clsidShellLink)
	iidLink := mustGUID(iidShellLinkW)
	var link unsafe.Pointer
	hr, _, _ = procCoCreateInst.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidLink)),
		uintptr(unsafe.Pointer(&link)),
	)
	if err := hresultErr("创建 ShellLink", int32(hr)); err != nil {
		return err
	}
	if link == nil {
		return errors.New("创建 ShellLink 失败：返回空接口")
	}
	defer comCall(link, 2) // Release

	exePtr, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return fmt.Errorf("编码程序路径失败: %w", err)
	}
	dirPtr, err := syscall.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return fmt.Errorf("编码工作目录失败: %w", err)
	}
	descPtr, err := syscall.UTF16PtrFromString(toastWorkingTitle)
	if err != nil {
		return fmt.Errorf("编码快捷方式描述失败: %w", err)
	}
	if err := hresultErr("SetPath", comCall(link, 20, uintptr(unsafe.Pointer(exePtr)))); err != nil {
		return err
	}
	if err := hresultErr("SetWorkingDirectory", comCall(link, 9, uintptr(unsafe.Pointer(dirPtr)))); err != nil {
		return err
	}
	if err := hresultErr("SetDescription", comCall(link, 7, uintptr(unsafe.Pointer(descPtr)))); err != nil {
		return err
	}
	if err := hresultErr("SetIconLocation", comCall(link, 17, uintptr(unsafe.Pointer(exePtr)), 0)); err != nil {
		return err
	}

	// 写入 System.AppUserModel.ID 属性
	iidStore := mustGUID(iidPropertyStore)
	var store unsafe.Pointer
	if err := hresultErr("QueryInterface(IPropertyStore)", comCall(link, 0,
		uintptr(unsafe.Pointer(&iidStore)), uintptr(unsafe.Pointer(&store)))); err != nil {
		return err
	}
	if store == nil {
		return errors.New("获取 IPropertyStore 失败")
	}
	defer comCall(store, 2) // Release

	aumidPtr, err := syscall.UTF16PtrFromString(toastAUMID)
	if err != nil {
		return fmt.Errorf("编码 AppUserModelID 失败: %w", err)
	}
	pkey := propertyKey{fmtid: mustGUID(pkeyAppUserModelID), pid: 5}
	pv := propVariant{vt: 31, val: uintptr(unsafe.Pointer(aumidPtr))} // VT_LPWSTR
	if err := hresultErr("IPropertyStore.SetValue", comCall(store, 6,
		uintptr(unsafe.Pointer(&pkey)), uintptr(unsafe.Pointer(&pv)))); err != nil {
		return err
	}
	if err := hresultErr("IPropertyStore.Commit", comCall(store, 7)); err != nil {
		return err
	}

	// 保存 .lnk 文件
	iidPersist := mustGUID(iidPersistFile)
	var persist unsafe.Pointer
	if err := hresultErr("QueryInterface(IPersistFile)", comCall(link, 0,
		uintptr(unsafe.Pointer(&iidPersist)), uintptr(unsafe.Pointer(&persist)))); err != nil {
		return err
	}
	if persist == nil {
		return errors.New("获取 IPersistFile 失败")
	}
	defer comCall(persist, 2) // Release

	lnkPtr, err := syscall.UTF16PtrFromString(lnkPath)
	if err != nil {
		return fmt.Errorf("编码快捷方式路径失败: %w", err)
	}
	if err := hresultErr("IPersistFile.Save", comCall(persist, 6, uintptr(unsafe.Pointer(lnkPtr)), 1)); err != nil {
		return err
	}

	// 通知资源管理器刷新关联，便于系统尽快识别新的 AUMID。
	procSHChangeNotif.Call(0x08000000, 0, 0, 0) // SHCNE_ASSOCCHANGED, SHCNF_IDLIST
	runtime.KeepAlive([]any{exePtr, dirPtr, descPtr, aumidPtr, lnkPtr})
	return nil
}
