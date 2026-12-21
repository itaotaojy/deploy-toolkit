package build

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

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
func decodeToolOutput(raw []byte) string {
	s := string(raw)
	if !utf8.Valid(raw) {
		if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) && !bytes.ContainsRune(decoded, utf8.RuneError) {
			s = string(decoded)
		} else {
			s = strings.ToValidUTF8(s, "")
		}
	}
	s = strings.TrimPrefix(s, "\ufeff")
	return ansiEscapeRe.ReplaceAllString(s, "")
}
