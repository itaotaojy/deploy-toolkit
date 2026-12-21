//go:build windows

package notify

import (
	"context"
	"encoding/base64"
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
	"time"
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

// showToast 通过 PowerShell 调用 WinRT ToastNotificationManager 弹出系统通知中心横幅。
// 发送前确保已注册带 AUMID 的开始菜单快捷方式；PowerShell 不可用、超时或被系统策略拒绝时返回 false
// （由调用方回退为 MessageBox）。
func showToast(ok bool, title, body string) bool {
	if !ensureToastShortcut() {
		return false
	}
	xml := toastXML(title, body)
	b64 := base64.StdEncoding.EncodeToString([]byte(xml))
	script := `$ErrorActionPreference='Stop';` +
		`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null;` +
		`[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null;` +
		`$xml = New-Object Windows.Data.Xml.Dom.XmlDocument;` +
		`$xml.LoadXml([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + b64 + `')));` +
		`$toast = New-Object Windows.UI.Notifications.ToastNotification $xml;` +
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('` + toastAUMID + `').Show($toast)`

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		slog.Warn("系统 Toast 发送失败，将回退为弹窗", "err", err, "output", strings.TrimSpace(string(out)))
		return false
	}
	slog.Info("系统 Toast 已发送", "title", title, "ok", ok)
	return true
}

// toastXML 构造 ToastGeneric 通知 XML（转义特殊字符并去掉非法控制字符）。
func toastXML(title, body string) string {
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			switch {
			case r == '\n' || r == '\t':
				b.WriteRune(r)
			case r < 0x20:
				// 丢弃非法控制字符
			default:
				b.WriteRune(r)
			}
		}
		return xmlEscape(b.String())
	}
	return `<toast><visual><binding template="ToastGeneric"><text>` + clean(title) + `</text><text>` + clean(body) + `</text></binding></visual></toast>`
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
