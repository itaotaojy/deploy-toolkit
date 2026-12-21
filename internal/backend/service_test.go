package backend

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFindServiceExeUsesCurrentExecutable 验证 GUI 提权自身执行 service 子命令，不依赖同目录 dtk.exe。
func TestFindServiceExeUsesCurrentExecutable(t *testing.T) {
	got := findServiceExe()
	if got == "" {
		t.Fatal("findServiceExe 返回空路径")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("findServiceExe 返回路径不可访问: %q (%v)", got, err)
	}
	if filepath.Base(got) != filepath.Base(self) {
		t.Fatalf("findServiceExe=%q, want same executable as %q", got, self)
	}
}
