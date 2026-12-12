package protocol

// QQBotStatus 描述 QQ 官方机器人的实时连接状态。
type QQBotStatus struct {
	State       string `json:"state"` // "disabled" | "connecting" | "connected" | "webhook" | "error"
	BotName     string `json:"bot_name,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	ConnectedAt int64  `json:"connected_at,omitempty"`
	MessagesIn  int64  `json:"messages_in"`
	MessagesOut int64  `json:"messages_out"`
	LastUserID  string `json:"last_user_id,omitempty"`
	LastGroupID string `json:"last_group_id,omitempty"`
}

// QQBotGetResult 是 qqbot.get 与 qqbot.changed 事件的载荷（密钥不明文下发）。
type QQBotGetResult struct {
	Enabled     bool        `json:"enabled"`
	AppID       string      `json:"app_id"`
	HasSecret   bool        `json:"has_secret"`
	Mode        string      `json:"mode"` // "websocket" | "webhook"
	Sandbox     bool        `json:"sandbox"`
	AllowUsers  []string    `json:"allow_users"`
	AllowGroups []string    `json:"allow_groups"`
	SessionID   string      `json:"session_id,omitempty"`
	WebhookPath string      `json:"webhook_path"`
	Status      QQBotStatus `json:"status"`
}

// QQBotSetParams 是 qqbot.set 的入参；ClientSecret 为 nil 或空串时保留既有密钥。
type QQBotSetParams struct {
	Enabled      *bool    `json:"enabled,omitempty"`
	AppID        *string  `json:"app_id,omitempty"`
	ClientSecret *string  `json:"client_secret,omitempty"`
	Mode         *string  `json:"mode,omitempty"`
	Sandbox      *bool    `json:"sandbox,omitempty"`
	AllowUsers   []string `json:"allow_users,omitempty"`
	AllowGroups  []string `json:"allow_groups,omitempty"`
	ClearUsers   bool     `json:"clear_users,omitempty"`
	ClearGroups  bool     `json:"clear_groups,omitempty"`
}

// QQBotTestParams 是 qqbot.test 的入参（可用未保存的草稿凭证即时测连通性）。
type QQBotTestParams struct {
	AppID        string `json:"app_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Sandbox      *bool  `json:"sandbox,omitempty"`
}

// QQBotTestResult 是 qqbot.test 的返回。
type QQBotTestResult struct {
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	GatewayURL string `json:"gateway_url,omitempty"`
	ExpiresIn  int    `json:"expires_in,omitempty"`
}
