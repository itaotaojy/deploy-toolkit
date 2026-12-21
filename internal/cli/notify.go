package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deploy-toolkit-go/internal/appinit"
	"deploy-toolkit-go/internal/model"
	"deploy-toolkit-go/internal/notify"
	"deploy-toolkit-go/internal/store"
)

// cmdNotify 实现 dtk notify 子命令族：channels / rules / logs / test（F-N17）。
func cmdNotify(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：dtk notify <channels|rules|logs|test> [选项]（dtk notify help 查看详细用法）")
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "channels", "channel":
		return cmdNotifyChannels(rest, stdout, stderr)
	case "rules", "rule":
		return cmdNotifyRules(rest, stdout, stderr)
	case "logs":
		return cmdNotifyLogs(rest, stdout, stderr)
	case "test":
		return cmdNotifyTest(rest, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, `用法：dtk notify <子命令> [选项]

  channels [list] [--json] [--data-dir D]
      列出通知渠道（地址/密钥脱敏）
  channels add <kind> --name NAME [--url URL|JSON] [--secret S] [--format text|markdown] [--at-all]
      kind: dingtalk | wecom | feishu | webhook | plugin:<插件名>
  channels test <名称或ID> [--text T] [--data-dir D]
      向指定渠道发送测试消息，打印 HTTP 状态、耗时与响应摘要
  channels remove <名称或ID> [--data-dir D]
  channels enable|disable <名称或ID> [--data-dir D]

  rules list [--config 配置名或ID | --global] [--json] [--data-dir D]
  rules set --event <事件[,事件]> [--config 配置名或ID | --global] [--channels 渠道名,渠道名|all]
            [--template T] [--disable] [--data-dir D]
      事件：run_failed | run_success | schedule_skipped | schedule_timeout
  logs [--limit N] [--status success|failed|pending] [--json] [--data-dir D]
  test --text "hello" [--channel 渠道名或ID] [--data-dir D]
      指定渠道或全部已启用渠道发送测试消息

通用选项：--data-dir D 指定数据目录（默认桌面数据目录 ~/.deploy-toolkit-rs）`)
		return 0
	default:
		fmt.Fprintf(stderr, "未知 notify 子命令：%s\n", sub)
		return 2
	}
}

func notifyFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dtk notify "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// openNotifyStore 打开数据目录对应的存储（自动创建数据目录与数据库）。
func openNotifyStore(dataDir string) (*store.Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appinit.DesktopDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %v", err)
	}
	st, err := store.New(filepath.Join(dataDir, "deploy-toolkit-rs.db"))
	if err != nil {
		return nil, err
	}
	return st, nil
}

func findNotifyChannel(st *store.Store, key string) (*model.NotifyChannel, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("请指定渠道名称或 ID")
	}
	list, err := st.ListNotifyChannels()
	if err != nil {
		return nil, err
	}
	var hits []model.NotifyChannel
	for _, ch := range list {
		if ch.ID == key || strings.EqualFold(strings.TrimSpace(ch.Name), key) {
			hits = append(hits, ch)
		}
	}
	if len(hits) == 0 {
		return nil, fmt.Errorf("未找到通知渠道 %q", key)
	}
	if len(hits) > 1 {
		return nil, fmt.Errorf("存在多个名为 %q 的渠道，请改用渠道 ID", key)
	}
	return &hits[0], nil
}

func resolveNotifyConfig(st *store.Store, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || key == "global" {
		return "", nil
	}
	cfgs, err := st.ListConfigs()
	if err != nil {
		return "", err
	}
	var hits []string
	for _, c := range cfgs {
		if c.ID == key || strings.EqualFold(strings.TrimSpace(c.Name), key) {
			hits = append(hits, c.ID)
		}
	}
	if len(hits) == 0 {
		return "", fmt.Errorf("未找到部署配置 %q", key)
	}
	if len(hits) > 1 {
		return "", fmt.Errorf("存在多个名为 %q 的配置，请改用配置 ID", key)
	}
	return hits[0], nil
}

// ---------- channels ----------

func cmdNotifyChannels(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return cmdNotifyChannelsList(nil, stdout, stderr)
	}
	switch args[0] {
	case "list":
		return cmdNotifyChannelsList(args[1:], stdout, stderr)
	case "add":
		return cmdNotifyChannelsAdd(args[1:], stdout, stderr)
	case "test":
		return cmdNotifyChannelsTest(args[1:], stdout, stderr)
	case "remove", "rm", "delete":
		return cmdNotifyChannelsRemove(args[1:], stdout, stderr)
	case "enable":
		return cmdNotifyChannelsSetEnabled(args[1:], true, stdout, stderr)
	case "disable":
		return cmdNotifyChannelsSetEnabled(args[1:], false, stdout, stderr)
	case "-h", "--help", "help":
		return cmdNotify([]string{"help"}, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "未知 notify channels 子命令：%s\n", args[0])
		return 2
	}
}

func cmdNotifyChannelsList(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("channels", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "用法：dtk notify channels [list] [--json]")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	list, err := st.ListNotifyChannels()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	type row struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Kind      string `json:"kind"`
		KindLabel string `json:"kindLabel"`
		URL       string `json:"urlMask"`
		MsgFormat string `json:"msgFormat"`
		AtAll     bool   `json:"atAll"`
		HasSecret bool   `json:"hasSecret"`
		Enabled   bool   `json:"enabled"`
	}
	rows := make([]row, 0, len(list))
	for _, ch := range list {
		rows = append(rows, row{ch.ID, ch.Name, ch.Kind, model.NotifyKindLabel(ch.Kind), ch.URLMask, ch.MsgFormat, ch.AtAll, ch.HasSecret, ch.Enabled})
	}
	if *asJSON {
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "还没有通知渠道")
		return 0
	}
	for _, r := range rows {
		state := "启用"
		if !r.Enabled {
			state = "停用"
		}
		secret := ""
		if r.HasSecret {
			secret = " 已配置密钥"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t格式=%s%s\t%s\n", r.ID, r.Name, r.KindLabel, r.URL, r.MsgFormat, secret, state)
	}
	return 0
}

func cmdNotifyChannelsAdd(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("channels add", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	name := fs.String("name", "", "渠道名称")
	rawURL := fs.String("url", "", "消息地址（plugin 渠道为 JSON 参数，可省略）")
	secret := fs.String("secret", "", "加签密钥 / 插件密钥")
	format := fs.String("format", "text", "消息格式：text | markdown")
	atAll := fs.Bool("at-all", false, "@所有人（钉钉/企微/飞书）")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk notify channels add <dingtalk|wecom|feishu|webhook|plugin:名称> --name NAME --url URL [--secret S] [--format text|markdown] [--at-all]")
		return 2
	}
	kind := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	if !validCLIChannelKind(kind) {
		fmt.Fprintf(stderr, "渠道类型非法：%q（支持 dingtalk / wecom / feishu / webhook / plugin:<名称>）\n", kind)
		return 2
	}
	nm := strings.TrimSpace(*name)
	if nm == "" {
		fmt.Fprintln(stderr, "缺少 --name")
		return 2
	}
	u := strings.TrimSpace(*rawURL)
	if notify.IsPluginKind(kind) && u == "" {
		u = "{}"
	}
	if u == "" {
		fmt.Fprintln(stderr, "缺少 --url")
		return 2
	}
	if !notify.IsPluginKind(kind) && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		fmt.Fprintln(stderr, "消息地址必须以 http:// 或 https:// 开头")
		return 2
	}
	if *format != "text" && *format != "markdown" {
		fmt.Fprintln(stderr, "--format 仅支持 text 或 markdown")
		return 2
	}
	if notify.IsPluginKind(kind) && u != "{}" {
		var obj map[string]any
		if err := json.Unmarshal([]byte(u), &obj); err != nil || obj == nil {
			fmt.Fprintln(stderr, "插件渠道 --url 需为合法 JSON 对象")
			return 2
		}
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	if list, _ := st.ListNotifyChannels(); list != nil {
		for _, ch := range list {
			if strings.EqualFold(strings.TrimSpace(ch.Name), nm) {
				fmt.Fprintf(stderr, "已存在同名渠道：%s\n", nm)
				return 1
			}
		}
	}
	ch := &model.NotifyChannel{Name: nm, Kind: kind, MsgFormat: *format, AtAll: *atAll, Enabled: true}
	if err := st.SaveNotifyChannel(ch, u, strings.TrimSpace(*secret), false); err != nil {
		fmt.Fprintln(stderr, "保存渠道失败:", err)
		return 1
	}
	fmt.Fprintf(stdout, "已添加渠道 %s（ID %s，类型 %s，地址 %s）\n", ch.Name, ch.ID, model.NotifyKindLabel(kind), ch.URLMask)
	return 0
}

func validCLIChannelKind(kind string) bool {
	switch kind {
	case model.NotifyKindDingTalk, model.NotifyKindWeCom, model.NotifyKindFeishu, model.NotifyKindWebhook:
		return true
	}
	return notify.IsPluginKind(kind) && strings.TrimSpace(model.NotifyKindPluginName(kind)) != ""
}

func sendTestToChannel(st *store.Store, ch *model.NotifyChannel, text string) (notify.SendResult, error) {
	rawURL, secret, err := st.GetNotifyChannelSecret(ch.ID)
	if err != nil {
		return notify.SendResult{}, err
	}
	if notify.IsPluginKind(ch.Kind) {
		return notify.SendResult{}, fmt.Errorf("plugin 渠道需在桌面端/服务运行时测试（命令行未加载插件运行时）")
	}
	if strings.TrimSpace(text) == "" {
		text = "这是一条来自 Deploy Toolkit（dtk notify test）的测试消息。"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return notify.Send(ctx, notify.Channel{
		ID: ch.ID, Name: ch.Name, Kind: ch.Kind, URL: rawURL, Secret: secret,
		MsgFormat: ch.MsgFormat, AtAll: ch.AtAll,
	}, "Deploy Toolkit 通知测试", text, nil)
}

func printNotifyResult(stdout, stderr io.Writer, ch *model.NotifyChannel, res notify.SendResult, err error) int {
	if err != nil {
		fmt.Fprintf(stderr, "发送失败：%s\n", err.Error())
		if res.Status > 0 {
			fmt.Fprintf(stderr, "HTTP %d · %dms\n", res.Status, res.DurationMS)
		}
		if res.ResponseSummary != "" {
			fmt.Fprintf(stderr, "响应：%s\n", res.ResponseSummary)
		}
		return 1
	}
	line := fmt.Sprintf("发送成功：%s（%s）HTTP %d · %dms", ch.Name, res.Provider, res.Status, res.DurationMS)
	if res.BizCode != "" {
		line += " · errcode=" + res.BizCode
	}
	fmt.Fprintln(stdout, line)
	if res.ResponseSummary != "" {
		fmt.Fprintf(stdout, "响应：%s\n", res.ResponseSummary)
	}
	return 0
}

func cmdNotifyChannelsTest(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("channels test", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	text := fs.String("text", "", "测试消息正文")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk notify channels test <名称或ID> [--text T]")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ch, err := findNotifyChannel(st, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	res, sendErr := sendTestToChannel(st, ch, *text)
	return printNotifyResult(stdout, stderr, ch, res, sendErr)
}

func cmdNotifyChannelsRemove(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("channels remove", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk notify channels remove <名称或ID>")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ch, err := findNotifyChannel(st, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := st.DeleteNotifyChannel(ch.ID); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "已删除渠道 %s（ID %s）\n", ch.Name, ch.ID)
	return 0
}

func cmdNotifyChannelsSetEnabled(args []string, enabled bool, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("channels enable", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, "用法：dtk notify channels enable|disable <名称或ID>")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	ch, err := findNotifyChannel(st, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := st.SetNotifyChannelEnabled(ch.ID, enabled); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	state := "停用"
	if enabled {
		state = "启用"
	}
	fmt.Fprintf(stdout, "已%s渠道 %s（ID %s）\n", state, ch.Name, ch.ID)
	return 0
}

// ---------- rules ----------

func cmdNotifyRules(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "用法：dtk notify rules <list|set> [选项]")
		return 2
	}
	switch args[0] {
	case "list":
		return cmdNotifyRulesList(args[1:], stdout, stderr)
	case "set":
		return cmdNotifyRulesSet(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		return cmdNotify([]string{"help"}, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "未知 notify rules 子命令：%s\n", args[0])
		return 2
	}
}

func cmdNotifyRulesList(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("rules list", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	cfgKey := fs.String("config", "", "配置名称或 ID；留空或 global 表示全局规则")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	cfgID, err := resolveNotifyConfig(st, *cfgKey)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	rules, err := st.ListNotifyRules(cfgID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	channels, _ := st.ListNotifyChannels()
	chName := func(id string) string {
		for _, c := range channels {
			if c.ID == id {
				return c.Name
			}
		}
		return id
	}
	type row struct {
		ID         string   `json:"id"`
		ConfigID   string   `json:"configId"`
		Event      string   `json:"event"`
		Enabled    bool     `json:"enabled"`
		ChannelIDs []string `json:"channelIds"`
		Channels   []string `json:"channels"`
		Template   string   `json:"template"`
	}
	rows := make([]row, 0, len(rules))
	for _, r := range rules {
		names := make([]string, 0, len(r.ChannelIDs))
		for _, id := range r.ChannelIDs {
			names = append(names, chName(id))
		}
		rows = append(rows, row{r.ID, r.ConfigID, r.Event, r.Enabled, r.ChannelIDs, names, r.Template})
	}
	if *asJSON {
		data, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "该范围还没有通知规则（未配置时使用内置默认：失败必发、其余不发）")
		return 0
	}
	for _, r := range rows {
		state := "启用"
		if !r.Enabled {
			state = "停用"
		}
		chText := "全部已启用渠道"
		if len(r.Channels) > 0 {
			chText = strings.Join(r.Channels, ", ")
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t渠道=%s\n", r.Event, state, notify.EventLabel(r.Event), chText)
	}
	return 0
}

func cmdNotifyRulesSet(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("rules set", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	cfgKey := fs.String("config", "", "配置名称或 ID；留空或 global 表示全局规则")
	events := fs.String("event", "", "事件，逗号分隔：run_failed,run_success,schedule_skipped,schedule_timeout")
	channelsArg := fs.String("channels", "all", "渠道名称或 ID（逗号分隔）；all 表示全部已启用渠道")
	template := fs.String("template", "", "自定义模板（留空使用默认模板）")
	disable := fs.Bool("disable", false, "停用规则（默认启用）")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	evList := splitTrim(*events)
	if len(evList) == 0 {
		fmt.Fprintln(stderr, "缺少 --event")
		return 2
	}
	for _, ev := range evList {
		if !validNotifyEvent(ev) {
			fmt.Fprintf(stderr, "未知事件 %q（可选：%s）\n", ev, strings.Join(notifyEventList(), ", "))
			return 2
		}
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	cfgID, err := resolveNotifyConfig(st, *cfgKey)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var chIDs []string
	if list := splitTrim(*channelsArg); !(len(list) == 1 && strings.EqualFold(list[0], "all")) {
		for _, key := range list {
			ch, err := findNotifyChannel(st, key)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			chIDs = append(chIDs, ch.ID)
		}
	}
	for _, ev := range evList {
		r := &model.NotifyRule{ConfigID: cfgID, Event: ev, Enabled: !*disable, ChannelIDs: chIDs, Template: *template}
		if err := st.SaveNotifyRule(r); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		scope := cfgID
		if scope == "" {
			scope = "全局"
		}
		fmt.Fprintf(stdout, "已保存规则 %s（范围 %s，渠道 %d 个）\n", ev, scope, len(chIDs))
	}
	return 0
}

func validNotifyEvent(ev string) bool {
	for _, e := range notifyEventList() {
		if e == ev {
			return true
		}
	}
	return false
}

func notifyEventList() []string {
	return []string{notify.EventRunFailed, notify.EventRunSuccess, notify.EventScheduleSkipped, notify.EventScheduleTimeout}
}

func splitTrim(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// ---------- logs ----------

func cmdNotifyLogs(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("logs", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	limit := fs.Int("limit", 20, "返回条数（最多 200）")
	status := fs.String("status", "", "按状态筛选：success | failed | pending")
	asJSON := fs.Bool("json", false, "JSON 输出")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *status != "" && *status != "success" && *status != "failed" && *status != "pending" {
		fmt.Fprintln(stderr, "--status 仅支持 success | failed | pending")
		return 2
	}
	if *limit <= 0 {
		fmt.Fprintln(stderr, "--limit 需为正整数")
		return 2
	}
	if *limit > 200 {
		*limit = 200
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	logs, err := st.ListNotifyLogs(*limit, *status)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		if logs == nil {
			logs = []model.NotifyLog{}
		}
		data, _ := json.MarshalIndent(logs, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(logs) == 0 {
		fmt.Fprintln(stdout, "没有通知记录")
		return 0
	}
	for _, lg := range logs {
		extra := ""
		if lg.HTTPStatus > 0 {
			extra = fmt.Sprintf(" HTTP %d %dms", lg.HTTPStatus, lg.DurationMS)
		}
		errText := ""
		if lg.LastError != "" {
			errText = " 错误=" + lg.LastError
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t尝试 %d 次%s%s\t%s\n",
			lg.CreatedAt, lg.Status, lg.ChannelName, notify.EventLabel(lg.Event), lg.Attempts, extra, errText, lg.Title)
	}
	return 0
}

// ---------- test ----------

func cmdNotifyTest(args []string, stdout, stderr io.Writer) int {
	fs := notifyFlagSet("test", stderr)
	dataDir := fs.String("data-dir", "", "数据目录")
	text := fs.String("text", "", "测试消息正文")
	channelKey := fs.String("channel", "", "指定渠道名称或 ID；留空发送到全部已启用渠道")
	args = normalizePluginArgs(args, "json", "at-all", "disable", "enable")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*text) == "" {
		fmt.Fprintln(stderr, "用法：dtk notify test --text \"hello\" [--channel 名称或ID]")
		return 2
	}
	st, err := openNotifyStore(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	var targets []model.NotifyChannel
	if strings.TrimSpace(*channelKey) != "" {
		ch, err := findNotifyChannel(st, *channelKey)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		targets = append(targets, *ch)
	} else {
		list, err := st.ListNotifyChannels()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		for _, ch := range list {
			if ch.Enabled {
				targets = append(targets, ch)
			}
		}
		if len(targets) == 0 {
			fmt.Fprintln(stderr, "没有已启用的通知渠道，请先 dtk notify channels add")
			return 1
		}
	}
	code := 0
	for i := range targets {
		ch := &targets[i]
		res, sendErr := sendTestToChannel(st, ch, *text)
		if rc := printNotifyResult(stdout, stderr, ch, res, sendErr); rc != 0 {
			code = rc
		}
	}
	return code
}
