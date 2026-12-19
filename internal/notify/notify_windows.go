//go:build windows

package notify

import (
	"syscall"
	"unsafe"
)

const (
	mbOK              uint32 = 0x00000000
	mbIconError       uint32 = 0x00000010
	mbIconInformation uint32 = 0x00000040
	mbSetForeground   uint32 = 0x00010000
	mbTopmost         uint32 = 0x00040000
)

// showMessageBox 独立线程调用 MessageBoxW，避免阻塞 UI 线程。
func showMessageBox(ok bool, title, body string) {
	go func() {
		user32 := syscall.NewLazyDLL("user32.dll")
		proc := user32.NewProc("MessageBoxW")
		titleW, _ := syscall.UTF16PtrFromString(title)
		bodyW, _ := syscall.UTF16PtrFromString(body)
		flags := mbOK | mbSetForeground | mbTopmost
		if ok {
			flags |= mbIconInformation
		} else {
			flags |= mbIconError
		}
		proc.Call(0,
			uintptr(unsafe.Pointer(bodyW)),
			uintptr(unsafe.Pointer(titleW)),
			uintptr(flags))
	}()
}
