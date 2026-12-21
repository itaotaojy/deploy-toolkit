package model

// IMBot 远程打包机器人配置（飞书 / 钉钉）。Secrets 不在此结构内，按需从 store 解密读取。
type IMBot struct {
	ID              string            `json:"id"`
	Provider        string            `json:"provider"` // feishu | dingtalk
	Name            string            `json:"name"`
	Enabled         bool              `json:"enabled"`
	ConfigMeta      map[string]string `json:"configMeta,omitempty"`
	AllowAll        bool              `json:"allowAll"`
	AllowedUsers    []string          `json:"allowedUsers"`
	AllowedChats    []string          `json:"allowedChats"`
	Status          string            `json:"status"` // disabled | connecting | connected | error
	LastError       string            `json:"lastError"`
	LastConnectedAt string            `json:"lastConnectedAt"`
	CreatedAt       string            `json:"createdAt"`
	UpdatedAt       string            `json:"updatedAt"`
}

// HasSecret 标记机器人是否已保存凭据（列表/表单展示用，不暴露明文）。
func (b IMBot) HasSecret() bool { return b.ConfigMeta["_hasSecret"] == "1" }

// IMBotConfig 机器人可触发的部署配置与别名授权。
type IMBotConfig struct {
	BotID          string `json:"botId"`
	ConfigID       string `json:"configId"`
	ConfigName     string `json:"configName"`
	Alias          string `json:"alias"`
	Enabled        bool   `json:"enabled"`
	GitEnabled     bool   `json:"gitEnabled"`
	GitAllowBranch bool   `json:"gitAllowBranch"`
	GitBranch      string `json:"gitBranch"`
}

// IMCommandLog 一条远程指令审计记录。
type IMCommandLog struct {
	ID         string `json:"id"`
	BotID      string `json:"botId"`
	BotName    string `json:"botName"`
	Provider   string `json:"provider"`
	ChatID     string `json:"chatId"`
	ChatType   string `json:"chatType"`
	SenderID   string `json:"senderId"`
	SenderName string `json:"senderName"`
	MessageID  string `json:"messageId"`
	EventID    string `json:"eventId"`
	RawText    string `json:"rawText"`
	Command    string `json:"command"`
	Args       string `json:"args"`
	ConfigID   string `json:"configId"`
	RunID      string `json:"runId"`
	Branch     string `json:"branch"`
	Status     string `json:"status"` // accepted | rejected | duplicate | completed_ok | completed_fail | cancelled | interrupted
	Error      string `json:"error"`
	Reply      string `json:"reply"`
	CreatedAt  string `json:"createdAt"`
	FinishedAt string `json:"finishedAt"`
}
