//go:build windows

package notify

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf16"
)

func containsUTF16(data []byte, s string) bool {
	units := utf16.Encode([]rune(s))
	needle := make([]byte, 0, len(units)*2)
	for _, u := range units {
		needle = append(needle, byte(u), byte(u>>8))
	}
	return bytes.Contains(data, needle)
}

func TestWriteToastShortcut(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Deploy Toolkit.exe")
	lnk := filepath.Join(dir, toastShortcutName)

	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- writeToastShortcut(exe, lnk)
	}()
	if err := <-done; err != nil {
		t.Fatalf("写入快捷方式失败: %v", err)
	}
	data, err := os.ReadFile(lnk)
	if err != nil {
		t.Fatalf("读取快捷方式失败: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("快捷方式文件为空")
	}
	if !containsUTF16(data, toastAUMID) {
		t.Fatalf("快捷方式未包含 AppUserModelID %q", toastAUMID)
	}
	if !containsUTF16(data, exe) {
		t.Fatalf("快捷方式未包含目标程序路径 %q", exe)
	}
}
