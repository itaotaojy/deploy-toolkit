package remotebot

import (
	"io"
	"os"
	"regexp"
	"strings"
)

// sanitizeErr 去除错误文本中的凭据/token 参数，避免写入日志或界面。
func sanitizeErr(s string) string {
	s = strings.TrimSpace(s)
	fields := strings.Fields(s)
	redacted := make([]string, 0, len(fields))
	for _, f := range fields {
		lf := strings.ToLower(f)
		if strings.Contains(lf, "access_token=") || strings.Contains(lf, "app_secret=") ||
			strings.Contains(lf, "client_secret=") || strings.Contains(lf, "secret=") ||
			strings.Contains(lf, "token=") || strings.Contains(lf, "sessionwebhook=") {
			redacted = append(redacted, "***")
			continue
		}
		redacted = append(redacted, f)
	}
	return truncate(strings.Join(redacted, " "), 240)
}

var (
	logCredPairRe = regexp.MustCompile(`(?i)(access_token|app_secret|client_secret|sessionwebhook|secret|token|password|passwd)=([^&\s"']+)`)
	logURLCredRe  = regexp.MustCompile(`(https?://)([^/\s@]+)@`)
)

// sanitizeLogLine 脱敏日志行中的 URL 凭据与 key=value 形态的密钥。
func sanitizeLogLine(line string) string {
	line = logURLCredRe.ReplaceAllString(line, "${1}***@")
	line = logCredPairRe.ReplaceAllString(line, "${1}=***")
	return strings.TrimRight(line, " \t")
}

// readLogTail 读取日志文件末尾 maxLines 行（最多读取末尾 128KB，单行截断 500 字符并脱敏）。
func readLogTail(path string, maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = 20
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	const maxBytes = 128 * 1024
	start := int64(0)
	if st.Size() > maxBytes {
		start = st.Size() - maxBytes
	}
	size := st.Size() - start
	if size <= 0 {
		return "", nil
	}
	buf := make([]byte, size)
	n, rerr := f.ReadAt(buf, start)
	if rerr != nil && rerr != io.EOF {
		return "", rerr
	}
	s := strings.ReplaceAll(string(buf[:n]), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	if start > 0 && len(lines) > 1 {
		// 从文件中间截断时首行可能不完整，丢弃。
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	for i := range lines {
		lines[i] = truncate(sanitizeLogLine(lines[i]), 500)
	}
	return strings.Join(lines, "\n"), nil
}
