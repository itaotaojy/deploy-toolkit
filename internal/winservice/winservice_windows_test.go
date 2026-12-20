//go:build windows

package winservice

import "testing"

func TestParseDataDirArg(t *testing.T) {
	cases := []struct {
		cmdline string
		want    string
	}{
		{`"C:\apps\dtk.exe" service run --data-dir "C:\ProgramData\DeployToolkit"`, `C:\ProgramData\DeployToolkit`},
		{`C:\apps\dtk.exe service run --data-dir D:\svc\data`, `D:\svc\data`},
		{`"C:\apps\dtk.exe" service run --data-dir D:\svc\data --extra`, `D:\svc\data`},
		{`"C:\apps\dtk.exe" service run`, ``},
		{``, ``},
		{`--data-dir`, ``},
		{`"C:\apps\dtk.exe" service run --data-dir "C:\unclosed path"`, `C:\unclosed path`},
	}
	for _, c := range cases {
		if got := parseDataDirArg(c.cmdline); got != c.want {
			t.Errorf("parseDataDirArg(%q) = %q, want %q", c.cmdline, got, c.want)
		}
	}
}

func TestParseExeFromCmdline(t *testing.T) {
	cases := []struct {
		cmdline string
		want    string
	}{
		{`"C:\Program Files\Deploy Toolkit\dtk.exe" service run --data-dir "C:\ProgramData\DeployToolkit"`, `C:\Program Files\Deploy Toolkit\dtk.exe`},
		{`C:\apps\dtk.exe service run`, `C:\apps\dtk.exe`},
		{``, ``},
	}
	for _, c := range cases {
		if got := parseExeFromCmdline(c.cmdline); got != c.want {
			t.Errorf("parseExeFromCmdline(%q) = %q, want %q", c.cmdline, got, c.want)
		}
	}
}

func TestQueryFullStatusReturnsStruct(t *testing.T) {
	// 非管理员也可查询；服务未安装时应返回 not_installed 或可读的错误信息（不 panic）
	st := QueryFullStatus("")
	if st.Service != ServiceName {
		t.Fatalf("Service = %q, want %q", st.Service, ServiceName)
	}
	if st.State == "" {
		t.Fatalf("State 不应为空: %+v", st)
	}
	if st.DataDir == "" {
		t.Fatalf("DataDir 不应为空: %+v", st)
	}
}
