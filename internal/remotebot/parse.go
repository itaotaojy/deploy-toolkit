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
type Command struct {
	Name            string // build / list / status / help / unsupported
	ConfigArg       string // 配置名或别名（build 指令必填）
	BranchSpecified bool   // 是否显式给出分支（含“分支=xx”）
	Branch          string // 目标分支
}

// IsHelp / IsList 等避免调用方散落魔法字符串。
func (c Command) IsHelp() bool   { return c.Name == "help" }
func (c Command) IsList() bool   { return c.Name == "list" }
func (c Command) IsStatus() bool { return c.Name == "status" }
func (c Command) IsBuild() bool  { return c.Name == "build" }

var buildWords = map[string]bool{"打包": true, "构建": true, "build": true}
var listWords = map[string]bool{"列表": true, "配置": true, "list": true}
var helpWords = map[string]bool{"帮助": true, "help": true, "?": true, "？": true}
var statusWords = map[string]bool{"状态": true, "status": true}
var p1Words = map[string]bool{"取消": true, "日志": true, "重新打包": true, "cancel": true, "log": true, "logs": true, "rebuild": true}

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
	case p1Words[word]:
		return Command{}, fmt.Errorf("指令「%s」暂未开放，请使用 打包 / 列表 / 状态 / 帮助", fields[0])
	case buildWords[word]:
		return parseBuild(rest)
	default:
		return Command{Name: "unsupported"}, fmt.Errorf("无法识别的指令「%s」", fields[0])
	}
}

func parseBuild(rest []string) (Command, error) {
	if len(rest) == 0 {
		return Command{}, errors.New("请指定要打包的配置名，例如：打包 demo 或 打包 demo 分支=release/1.2")
	}
	c := Command{Name: "build"}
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
			return Command{}, errors.New("参数过多，用法：打包 <配置或别名> [分支]")
		}
	}
	if c.ConfigArg == "" {
		return Command{}, errors.New("请指定要打包的配置名，例如：打包 demo")
	}
	return c, nil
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
