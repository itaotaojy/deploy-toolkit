module deploy-toolkit-go

go 1.27.3

tool github.com/egoist/mygo/cmd/mygo

require (
	github.com/egoist/mygo v0.7.1
	github.com/google/uuid v1.6.0
	github.com/pkg/sftp v1.13.13
	github.com/robfig/cron/v3 v3.0.1
	golang.org/x/crypto v0.62.0
	golang.org/x/image v0.46.0
	golang.org/x/sys v0.51.0
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/sqlite v1.64.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/gogo/protobuf v1.3.2 // indirect
	github.com/gorilla/websocket v1.5.0 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/larksuite/oapi-sdk-go/v3 v3.14.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/open-dingtalk/dingtalk-stream-sdk-go v0.9.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace github.com/egoist/mygo => github.com/sorrycc/mygo v0.4.9-0.20261211023327-58163278a5a4
