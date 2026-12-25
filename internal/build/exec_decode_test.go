package build

import (
	"bufio"
	"errors"
	"io"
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

type errReadCloser struct{ err error }

func (r errReadCloser) Read([]byte) (int, error) { return 0, r.err }

// TestReadLogLinePropagatesNonEOFError 回归：管道关闭后 Read 返回的非 EOF 错误（如 os.ErrClosed）
// 必须透传给 pump；此前 readLogLine 末尾固定 return nil 吞掉错误，导致 pump 对缓存错误无限空转。
func TestReadLogLinePropagatesNonEOFError(t *testing.T) {
	want := errors.New("closed pipe")
	br := bufio.NewReaderSize(errReadCloser{err: want}, 1024)
	// 连续调用两次：即使 bufio 已缓存错误，也必须每次都返回错误，且不产出伪行。
	for i := 0; i < 2; i++ {
		line, _, rerr := readLogLine(br)
		if line != "" {
			t.Fatalf("第 %d 次读取 line = %q, want empty", i+1, line)
		}
		if !errors.Is(rerr, want) {
			t.Fatalf("第 %d 次读取 rerr = %v, want %v", i+1, rerr, want)
		}
	}
}

// TestReadLogLineEOFWithTail 确认带内容的 EOF 仍先返回最后一行内容，再返回 io.EOF。
func TestReadLogLineEOFWithTail(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("last line"), 1024)
	line, _, rerr := readLogLine(br)
	if line != "last line" || !errors.Is(rerr, io.EOF) {
		t.Fatalf("line=%q rerr=%v, want %q + io.EOF", line, rerr, "last line")
	}
	line, _, rerr = readLogLine(br)
	if line != "" || !errors.Is(rerr, io.EOF) {
		t.Fatalf("二次读取 line=%q rerr=%v, want 空 + io.EOF", line, rerr)
	}
}
