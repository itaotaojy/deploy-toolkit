package ui

import "testing"

func TestClassifyHostFail(t *testing.T) {
	cases := []struct {
		msg   string
		label string
	}{
		{"主机 web-01 未填写密码，请填写后再试", "缺少密码"},
		{"主机 web-02 配置为私钥认证但未填写私钥路径", "缺少私钥"},
		{"SSH 认证/握手失败 10.0.0.1:22: permission denied", "认证失败"},
		{"SSH 连接失败 10.0.0.9:22: i/o timeout", "连接超时"},
		{"SSH 连接失败 10.0.0.9:22: dial tcp: connect: connection refused", "连接被拒绝"},
		{"SSH 连接失败 10.0.0.9:22: dial tcp: lookup unknown-host: no such host", "主机无法解析"},
		{"SSH 连接失败 192.168.1.1:22: dial tcp 192.168.1.1:22: i/o timeout", "连接超时"},
		{"SSH 连接失败 10.0.0.9:22: dial tcp: connect: connection refused", "连接被拒绝"},
		{"其它未知错误", "连接失败"},
	}
	for _, tc := range cases {
		got, detail := classifyHostFail(tc.msg)
		if got != tc.label {
			t.Errorf("classifyHostFail(%q) = %q, want %q", tc.msg, got, tc.label)
		}
		if detail != tc.msg {
			t.Errorf("detail 应保留原始错误，got %q", detail)
		}
	}
}

func TestHostResultStyle(t *testing.T) {
	p := paletteFor(false)

	label, fg, bg, detail := hostResultStyle(p, "连接正常 10.0.0.1:22", true)
	if label != "连接正常" || fg != p.SuccessText || bg != p.SuccessSoft || detail != "连接正常 10.0.0.1:22" {
		t.Errorf("成功结果样式异常: label=%q fg=%v bg=%v detail=%q", label, fg, bg, detail)
	}

	label, fg, bg, detail = hostResultStyle(p, "主机 web-01 未填写密码，请填写后再试", false)
	if label != "缺少密码" || fg != p.DangerText || bg != p.DangerSoft || detail == "" {
		t.Errorf("失败结果样式异常: label=%q fg=%v bg=%v detail=%q", label, fg, bg, detail)
	}
}
