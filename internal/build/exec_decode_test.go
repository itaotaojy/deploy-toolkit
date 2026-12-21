package build

import (
	"bufio"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestDecodeToolOutputGBKAndANSI(t *testing.T) {
	utf8Line := "\x1b[31m错误: 找不到符号\x1b[0m"
	if got := decodeToolOutput([]byte(utf8Line)); got != "错误: 找不到符号" {
		t.Fatalf("UTF-8 + ANSI 解码异常: %q", got)
	}

	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("错误: 找不到符号"))
	if err != nil {
		t.Fatalf("构造 GBK 测试数据失败: %v", err)
	}
	raw := append([]byte("\x1b[1;31m"), gbk...)
	raw = append(raw, []byte("\x1b[0m")...)
	if got := decodeToolOutput(raw); got != "错误: 找不到符号" {
		t.Fatalf("GBK 解码异常: %q", got)
	}

	// 含非法字节且无法按 GB18030 解码时，至少保证输出是合法 UTF-8
	bad := decodeToolOutput([]byte{0xff, 0xfe, 'a'})
	if !strings.Contains(bad, "a") {
		t.Fatalf("非法字节兜底异常: %q", bad)
	}
}

func TestReadLogLineDecodesGBK(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("位置: 类 CmdbOperLogPageParam\r\n"))
	if err != nil {
		t.Fatalf("构造 GBK 测试数据失败: %v", err)
	}
	br := bufio.NewReaderSize(strings.NewReader(string(gbk)), 1024)
	line, _, rerr := readLogLine(br)
	if rerr != nil {
		t.Fatalf("首行不应 EOF/出错: %v", rerr)
	}
	if line != "位置: 类 CmdbOperLogPageParam" {
		t.Fatalf("readLogLine GBK 解码异常: %q", line)
	}
}
