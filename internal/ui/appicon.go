package ui

import _ "embed"

// appIconPNG 应用图标（512×512 透明圆角 PNG）：用于窗口标题栏/任务栏图标。
// 由 tools/genlogo 生成（go run ./tools/genlogo），请勿手工修改。
//
//go:embed appicon.png
var appIconPNG []byte
