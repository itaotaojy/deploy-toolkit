package notify

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// ResponseSummaryLimit 通知回执中响应摘要的最大字节数。
const ResponseSummaryLimit = 512

var sensitiveResponseRe = regexp.MustCompile(`(?i)(access_token|token|key|sign|secret|password)("?\s*[:=]\s*"?)([^"\s,&}]+)`)

// SummarizeResponse 把平台原始响应整理为可入库的回执摘要：去首尾空白、替换密钥与常见敏感参数、
// 截断到 ≤512 字节（UTF-8 字符边界）。
func SummarizeResponse(raw []byte, secret string) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return ""
	}
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	s = sensitiveResponseRe.ReplaceAllString(s, "${1}${2}***")
	if len(s) <= ResponseSummaryLimit {
		return s
	}
	const ellipsis = "…"
	cut := ResponseSummaryLimit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}
