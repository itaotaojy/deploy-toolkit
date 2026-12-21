package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/remotebot"
)

// cmdBot 实现 dtk bot 子命令族：查看/启停/测试远程打包机器人，以及查看远程指令记录。
func cmdBot(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：dtk bot <list|enable|disable|test|logs> [选项]（dtk bot help 查看详细用法）")
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list", "ls":
		return cmdBotList(rest, stdout, stderr)
	case "enable", "disable":
		return cmdBotToggle(sub, rest, stdout, stderr)
	case "test":
		return cmdBotTest(rest, stdout, stderr)
	case "logs":
		return cmdBotLogs(rest, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, `用法：dtk bot <子命令> [选项]

  list [--json] [--data-dir D]
      列出远程打包机器人（ID、名称、平台、启停状态、授权配置数、最近错误）
  enable <ID或名称> [--data-dir D]
      启用机器人（下次应用/服务启动或重新加载后建立长连接）
  disable <ID或名称> [--data-dir D]
      停用机器人（应用/服务运行中需重启后断开连接）
  test <ID或名称> [--data-dir D]
      使用已保存凭据测试平台连通性（不建立长连接）
  logs [--status all|ok|rejected|fail] [--bot ID或名称] [--limit N] [--json] [--data-dir D]
      查看远程指令记录（默认最近 50 条）

通用选项：--data-dir D 指定数据目录（默认桌面数据目录 ~/.deploy-toolkit-rs）`)
		return 0
	default:
		fmt.Fprintf(stderr, "未知 bot 子命令：%s\n", sub)
		return 2
	}
}

func botFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dtk bot "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// botListRow 是 dtk bot list 的输出行；JSON 字段与 GUI/数据库保持一致，另附带授权配置列表。
type botListRow struct {
	model.IMBot
	Configs []model.IMBotConfig `json:"configs"`
}

// resolveIMBot 按 ID（精确）或名称（不区分大小写）解析机器人；重名时要求改用 ID。
func resolveIMBot(st interface {
	ListIMBots() ([]model.IMBot, error)
}, ref string) (*model.IMBot, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("缺少机器人 ID 或名称")
	}
	bots, err := st.ListIMBots()
	if err != nil {
		return nil, err
	}
	for i := range bots {
		if bots[i].ID == ref {
			return &bots[i], nil
		}
	}
	var hit []model.IMBot
	for i := range bots {
		if strings.EqualFold(strings.TrimSpace(bots[i].Name), ref) {
			hit = append(hit, bots[i])
		}
	}
	if len(hit) == 1 {
		return &hit[0], nil
	}
	if len(hit) > 1 {
		return nil, fmt.Errorf("存在多个名为「%s」的机器人，请改用 ID", ref)
	}
	return nil, fmt.Errorf("未找到机器人：%s", ref)
}

func cmdBotList(args []string, stdout, stderr io.Writer) int {
	fs := botFlagSet("list", stderr)
	asJSON := fs.Bool("json", false, "JSON 输出")
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	bots, err := st.ListIMBots()
	if err != nil {
		fmt.Fprintln(stderr, "读取远程机器人失败:", err)
		return 1
	}
	rows := make([]botListRow, 0, len(bots))
	for _, b := range bots {
		acs, _ := st.ListIMBotConfigs(b.ID)
		if acs == nil {
			acs = []model.IMBotConfig{}
		}
		rows = append(rows, botListRow{IMBot: b, Configs: acs})
	}
	if *asJSON {
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "尚未配置远程打包机器人（可在应用「设置 → 远程打包」中新增）")
		return 0
	}
	for _, r := range rows {
		enabled := "停用"
		if r.Enabled {
			enabled = "启用"
		}
		nCfg, nDel := 0, 0
		for _, ac := range r.Configs {
			if ac.Enabled {
				if ac.ConfigName == "" {
					nDel++
				} else {
					nCfg++
				}
			}
		}
		fmt.Fprintf(stdout, "%s  %s  [%s] %s · 状态=%s · 可触发配置=%d", r.ID, r.Name, r.Provider, enabled, r.Status, nCfg)
		if nDel > 0 {
			fmt.Fprintf(stdout, "（含 %d 个已删除配置）", nDel)
		}
		if r.LastError != "" {
			fmt.Fprintf(stdout, " · 错误=%s", r.LastError)
		}
		fmt.Fprintln(stdout)
	}
	return 0
}

func cmdBotToggle(action string, args []string, stdout, stderr io.Writer) int {
	fs := botFlagSet(action, stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(stderr, "用法：dtk bot %s <ID或名称> [--data-dir D]\n", action)
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	bot, err := resolveIMBot(st, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enabled := action == "enable"
	if err := st.SetIMBotEnabled(bot.ID, enabled); err != nil {
		fmt.Fprintf(stderr, "%s机器人失败: %v\n", map[bool]string{true: "启用", false: "停用"}[enabled], err)
		return 1
	}
	if enabled {
		fmt.Fprintf(stdout, "已启用机器人：%s（%s）。正在运行的应用/服务需重新加载机器人或重启后建立连接。\n", bot.Name, bot.ID)
	} else {
		fmt.Fprintf(stdout, "已停用机器人：%s（%s）。正在运行的应用/服务需重启后断开长连接。\n", bot.Name, bot.ID)
	}
	return 0
}

func cmdBotTest(args []string, stdout, stderr io.Writer) int {
	fs := botFlagSet("test", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "用法：dtk bot test <ID或名称> [--data-dir D]")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	bot, err := resolveIMBot(st, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	secrets, err := st.GetIMBotSecrets(bot.ID)
	if err != nil || len(secrets) == 0 {
		fmt.Fprintln(stderr, "读取机器人凭据失败：未配置凭据或解密失败")
		return 1
	}
	var p remotebot.Provider
	if bot.Provider == "dingtalk" {
		p = remotebot.NewDingTalkProvider(*bot, secrets, remotebot.ProviderOptions{})
	} else {
		p = remotebot.NewFeishuProvider(*bot, secrets, remotebot.ProviderOptions{})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	if err := p.TestConnection(ctx); err != nil {
		fmt.Fprintf(stderr, "连接测试失败：%s（耗时 %d ms）\n", err.Error(), time.Since(start).Milliseconds())
		return 1
	}
	fmt.Fprintf(stdout, "连接测试成功：%s（%s，耗时 %d ms）\n", bot.Name, bot.Provider, time.Since(start).Milliseconds())
	return 0
}

func cmdBotLogs(args []string, stdout, stderr io.Writer) int {
	fs := botFlagSet("logs", stderr)
	status := fs.String("status", "all", "状态过滤：all|ok|rejected|fail")
	botRef := fs.String("bot", "", "仅显示指定机器人（ID 或名称）")
	limit := fs.Int("limit", 50, "最多显示条数")
	asJSON := fs.Bool("json", false, "JSON 输出")
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	filter := strings.ToLower(strings.TrimSpace(*status))
	if filter == "" {
		filter = "all"
	}
	switch filter {
	case "all", "ok", "success", "rejected", "fail", "failed":
	default:
		fmt.Fprintf(stderr, "不支持的状态过滤：%s（可选 all|ok|rejected|fail）\n", *status)
		return 2
	}
	botID := ""
	if strings.TrimSpace(*botRef) != "" {
		b, berr := resolveIMBot(st, *botRef)
		if berr != nil {
			fmt.Fprintln(stderr, berr)
			return 1
		}
		botID = b.ID
	}
	n := *limit
	if n <= 0 {
		n = 50
	}
	// 指定机器人时多取一些再过滤，避免被其他机器人的记录挤掉。
	queryLimit := n
	if botID != "" {
		queryLimit = 500
	}
	logs, err := st.ListIMCommandLogs(filter, queryLimit)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if botID != "" {
		filtered := make([]model.IMCommandLog, 0, len(logs))
		for _, l := range logs {
			if l.BotID == botID {
				filtered = append(filtered, l)
			}
		}
		logs = filtered
	}
	if len(logs) > n {
		logs = logs[:n]
	}
	if *asJSON {
		if logs == nil {
			logs = []model.IMCommandLog{}
		}
		data, _ := json.MarshalIndent(logs, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(logs) == 0 {
		fmt.Fprintln(stdout, "暂无远程指令记录")
		return 0
	}
	for _, l := range logs {
		line := fmt.Sprintf("%s  %-9s %-9s %-10s %s", l.CreatedAt, l.Command, l.Status, l.BotName, strings.TrimSpace(l.RawText))
		if l.RunID != "" {
			line += " · run=" + l.RunID
		}
		if l.Error != "" {
			line += " · 错误=" + l.Error
		}
		fmt.Fprintln(stdout, line)
	}
	return 0
}
