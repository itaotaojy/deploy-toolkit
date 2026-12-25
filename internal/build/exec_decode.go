package build

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// ansiEscapeRe 匹配终端颜色/控制序列（如 \x1b[31m、\x1b[0m 及 OSC 标题序列），
// 构建工具（Maven/Gradle/npm 等）输出带颜色时避免把转义字符原样展示到日志界面。
var ansiEscapeRe = regexp.MustCompile("\x1b(?:\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|[@-Z\\\\-_])")

// decodeToolOutput 把外部工具输出的一行原始字节转换为可展示的 UTF-8：
//  1. 本身是合法 UTF-8（Go/Node/Gradle 等默认输出）时原样保留；
//  2. 不是合法 UTF-8 时按 GB18030（兼容 GBK/CP936）解码——Windows 下中文系统的 javac/Maven
//     等 Java 工具默认使用控制台代码页输出本地化提示，直接当 UTF-8 展示会变成乱码；
//  3. 仍无法解码时清掉非法字节，保证界面与日志文件始终是合法 UTF-8；
//  4. 去掉 ANSI 颜色/控制转义序列。
//
// 绝大多数构建日志是纯 UTF-8 且不带颜色码，这里先走无正则的快路径，避免每行都做一次
// ANSI 正则替换（高并发构建写日志时曾是 CPU/GC 热点）。
func decodeToolOutput(raw []byte) string {
	// 空行/纯空白行（构建工具高频输出的换行、回车、缩进）直接返回，
	// 不进入 UTF-8 校验、GB18030 解码与 ANSI 正则，避免空转浪费 CPU。
	if len(raw) == 0 || isBlankLogBytes(raw) {
		return ""
	}
	if utf8.Valid(raw) {
		// 快路径：合法 UTF-8 且没有 ESC 控制序列，直接转字符串（仅一次分配）。
		if bytes.IndexByte(raw, 0x1b) < 0 {
			return strings.TrimPrefix(string(raw), "\ufeff")
		}
		return ansiEscapeRe.ReplaceAllString(strings.TrimPrefix(string(raw), "\ufeff"), "")
	}
	// 非 UTF-8：按 GB18030（兼容 GBK/CP936）解码；失败则清掉非法字节。
	// 解码器带内部状态且 Bytes 会自动 Reset，这里用池复用，避免每行 NewDecoder 分配。
	dec := gb18030DecoderPool.Get().(*encoding.Decoder)
	var s string
	if decoded, err := dec.Bytes(raw); err == nil && utf8.Valid(decoded) && !bytes.ContainsRune(decoded, utf8.RuneError) {
		s = string(decoded)
	} else {
		s = strings.ToValidUTF8(string(raw), "")
	}
	gb18030DecoderPool.Put(dec)
	s = strings.TrimPrefix(s, "\ufeff")
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	return ansiEscapeRe.ReplaceAllString(s, "")
}

// gb18030DecoderPool 复用 GB18030 解码器（Bytes 内部会 Reset，可安全复用）。
var gb18030DecoderPool = sync.Pool{
	New: func() any { return simplifiedchinese.GB18030.NewDecoder() },
}

// isBlankLogBytes 判断一行原始字节是否只由 ASCII 空白字符组成（空格、制表、CR、LF）。
func isBlankLogBytes(raw []byte) bool {
	for _, c := range raw {
		switch c {
		case ' ', '\t', '\r', '\n':
		default:
			return false
		}
	}
	return true
}
