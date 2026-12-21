package remotebot

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var mentionTokenRe = regexp.MustCompile(`[@＠][^\s@＠]+`)

// Command 是解析后的远程指令。
// Name 取值与客户端「执行」区操作一一对应：deploy（部署）/ restart（重启）/ upload（上传）/ build（打包）/ stop（停止），
// 以及辅助指令 logs / list / status / help / unsupported。
type Command struct {
	Name            string // deploy / restart / upload / build / stop / logs / list / status / help / unsupported
	ConfigArg       string // 配置名或别名（除 list / help 外必填）
	BranchSpecified bool   // 是否显式给出分支（含“分支=xx”，仅 deploy / build 支持）
	Branch          string // 目标分支
}

// IsHelp / IsList 等避免调用方散落魔法字符串。
func (c Command) IsHelp() bool    { return c.Name == "help" }
func (c Command) IsList() bool    { return c.Name == "list" }
func (c Command) IsStatus() bool  { return c.Name == "status" }
func (c Command) IsBuild() bool   { return c.Name == "build" }
func (c Command) IsDeploy() bool  { return c.Name == "deploy" }
func (c Command) IsRestart() bool { return c.Name == "restart" }
func (c Command) IsUpload() bool  { return c.Name == "upload" }
func (c Command) IsStop() bool    { return c.Name == "stop" }
func (c Command) IsLogs() bool    { return c.Name == "logs" }

// 指令词表：规范名称与客户端操作名称完全一致（部署 / 重启 / 上传 / 打包 / 停止），
// 旧名称（构建、重新打包、取消）及英文写法作为兼容别名保留。
var deployWords = map[string]bool{"部署": true, "deploy": true}
var restartWords = map[string]bool{"重启": true, "restart": true}
var uploadWords = map[string]bool{"上传": true, "upload": true}
var buildWords = map[string]bool{"打包": true, "构建": true, "build": true, "重新打包": true, "rebuild": true}
var stopWords = map[string]bool{"停止": true, "取消": true, "cancel": true, "stop": true}
var listWords = map[string]bool{"列表": true, "配置": true, "list": true}
var helpWords = map[string]bool{"帮助": true, "help": true, "?": true, "？": true}
var statusWords = map[string]bool{"状态": true, "status": true}
var logsWords = map[string]bool{"日志": true, "log": true, "logs": true}

// cleanText 去掉首部 @机器人 占位与多余空白。
func cleanText(raw string) []string {
	raw = strings.ReplaceAll(raw, "\u00a0", " ")
	raw = strings.ReplaceAll(raw, "\u3000", " ")
	raw = mentionTokenRe.ReplaceAllString(raw, " ")
	return strings.Fields(raw)
}

// ParseCommand 解析用户发来的文本指令。
func ParseCommand(raw string) (Command, error) {
	fields := cleanText(raw)
	if len(fields) == 0 {
		return Command{}, errors.New("空指令")
	}
	word := strings.ToLower(fields[0])
	rest := fields[1:]
	switch {
	case helpWords[word]:
		if len(rest) > 0 {
			return Command{}, errors.New("帮助指令不需要参数")
		}
		return Command{Name: "help"}, nil
	case listWords[word]:
		if len(rest) > 0 {
			return Command{}, errors.New("列表指令不需要参数")
		}
		return Command{Name: "list"}, nil
	case statusWords[word]:
		if len(rest) > 1 {
			return Command{}, errors.New("状态指令最多指定一个配置")
		}
		c := Command{Name: "status"}
		if len(rest) == 1 {
			c.ConfigArg = rest[0]
		}
		return c, nil
	case deployWords[word]:
		return parseBranchConfig(rest, "deploy", "部署 <配置或别名> [分支]")
	case restartWords[word]:
		return parseSingleConfig(rest, "restart", "重启 <配置或别名>")
	case uploadWords[word]:
		return parseSingleConfig(rest, "upload", "上传 <配置或别名>")
	case stopWords[word]:
		return parseSingleConfig(rest, "stop", "停止 <配置或别名>")
	case logsWords[word]:
		return parseSingleConfig(rest, "logs", "日志 <配置或别名>")
	case buildWords[word]:
		return parseBranchConfig(rest, "build", "打包 <配置或别名> [分支]")
	default:
		return Command{Name: "unsupported"}, fmt.Errorf("无法识别的指令「%s」", fields[0])
	}
}

// parseSingleConfig 解析仅接受一个配置参数的指令（取消 / 日志）。
func parseSingleConfig(rest []string, name, usage string) (Command, error) {
	if len(rest) == 0 {
		return Command{}, fmt.Errorf("请指定配置名或别名，用法：%s", usage)
	}
	if len(rest) > 1 {
		return Command{}, fmt.Errorf("参数过多，用法：%s", usage)
	}
	return Command{Name: name, ConfigArg: rest[0]}, nil
}

// parseBranchConfig 解析支持「[分支] / 分支=xx」的指令（部署 / 打包）。
func parseBranchConfig(rest []string, name, usage string) (Command, error) {
	if len(rest) == 0 {
		verb := commandVerb(name)
		return Command{}, fmt.Errorf("请指定要%s的配置名，例如：%s demo 或 %s demo 分支=release/1.2", verb, verb, verb)
	}
	c := Command{Name: name}
	positional := 0
	for _, tok := range rest {
		key, val, isKV := splitBranchKV(tok)
		if isKV {
			if c.BranchSpecified {
				return Command{}, errors.New("分支只能指定一次")
			}
			if val == "" {
				return Command{}, errors.New("分支不能为空，例如：分支=main")
			}
			c.BranchSpecified = true
			c.Branch = val
			continue
		}
		if !isKV && strings.ContainsAny(tok, "=＝") {
			return Command{}, errors.New("仅支持分支参数，例如：分支=release/1.2（不支持其他 key=value）")
		}
		_ = key
		positional++
		switch positional {
		case 1:
			c.ConfigArg = tok
		case 2:
			if c.BranchSpecified {
				return Command{}, errors.New("参数过多：已使用 分支= 指定分支，请勿再追加分支")
			}
			c.BranchSpecified = true
			c.Branch = tok
		default:
			return Command{}, fmt.Errorf("参数过多，用法：%s", usage)
		}
	}
	if c.ConfigArg == "" {
		return Command{}, fmt.Errorf("请指定要%s的配置名，用法：%s", commandVerb(name), usage)
	}
	return c, nil
}

// commandVerb 把指令内部名映射为客户端操作名称（用于提示语与结果卡片）。
func commandVerb(name string) string {
	switch name {
	case "deploy":
		return "部署"
	case "restart":
		return "重启"
	case "upload":
		return "上传"
	case "build", "rebuild":
		return "打包"
	case "stop", "cancel":
		return "停止"
	case "logs":
		return "日志"
	case "status":
		return "状态"
	default:
		return "执行"
	}
}

func splitBranchKV(tok string) (key, val string, ok bool) {
	idx := strings.IndexAny(tok, "=＝")
	if idx < 0 {
		return "", "", false
	}
	k := strings.ToLower(strings.TrimSpace(tok[:idx]))
	if k != "分支" && k != "branch" {
		return "", "", false
	}
	_, size := utf8.DecodeRuneInString(tok[idx:])
	val = strings.TrimSpace(tok[idx+size:])
	return k, val, true
}
