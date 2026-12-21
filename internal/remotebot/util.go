package remotebot

import "strings"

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
