package winservice

import (
	"runtime"
	"strings"
	"testing"
)

func isWindows() bool { return runtime.GOOS == "windows" }

func TestStateText(t *testing.T) {
	cases := map[string]string{
		"not_installed": "未安装",
		"stopped":       "已停止",
		"start_pending": "启动中",
		"running":       "运行中",
		"stop_pending":  "停止中",
		"paused":        "已暂停",
		"":              "异常",
		"weird":         "异常",
	}
	for in, want := range cases {
		if got := StateText(in); got != want {
			t.Errorf("StateText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStartTypeText(t *testing.T) {
	cases := map[string]string{
		"delayed_auto": "延迟自动启动",
		"auto":         "自动启动",
		"manual":       "手动启动",
		"disabled":     "已禁用",
		"unknown":      "未知",
		"":             "未知",
	}
	for in, want := range cases {
		if got := StartTypeText(in); got != want {
			t.Errorf("StartTypeText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeStartType(t *testing.T) {
	cases := map[string]string{
		"auto":         "auto",
		"automatic":    "auto",
		"manual":       "manual",
		"demand":       "manual",
		"delayed":      "delayed",
		"delayed_auto": "delayed",
		"":             "delayed",
		"anything":     "delayed",
	}
	for in, want := range cases {
		if got := NormalizeStartType(in); got != want {
			t.Errorf("NormalizeStartType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorsAreDistinct(t *testing.T) {
	errs := []error{ErrAlreadyInstalled, ErrNotInstalled, ErrNotAdmin, ErrUnsupported}
	for i := range errs {
		if errs[i] == nil {
			t.Fatalf("第 %d 个错误为 nil", i)
		}
		for j := i + 1; j < len(errs); j++ {
			if errs[i] == errs[j] {
				t.Fatalf("错误 %d 与 %d 重复", i, j)
			}
			if strings.TrimSpace(errs[i].Error()) == "" {
				t.Fatalf("错误 %d 文案为空", i)
			}
		}
	}
}

func TestStatusZeroValueTexts(t *testing.T) {
	// 非安装态：StateText/StartTypeText 应能直接渲染零值，不 panic
	var st Status
	if StateText(st.State) == "" || StartTypeText(st.StartType) == "" {
		t.Fatal("零值状态文案不应为空")
	}
	if Supported() != (isWindows()) {
		t.Fatalf("Supported() 与平台不一致")
	}
}
