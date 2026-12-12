// qqbot.go —— QQ 官方机器人接入配置（config/qqbot.json，与 models.json 同目录）。
//
// 支持两种官方事件接入方式：
//   - "websocket"（默认）：纯 Go 主动连接 QQ 开放平台 WebSocket Gateway，无需公网域名；
//   - "webhook"：由后端暴露 POST /qqbot/webhook 接收官方 Ed25519 签名回调（兼容仅开放 Webhook 的新机器人）。
//
// 重启后若 Enabled=true 且 AppID/ClientSecret 齐全，后端自动恢复连接并复用绑定的共享助手会话。
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/moyunteng/lxcode/internal/atomicfile"
)

const (
	QQBotModeWebSocket = "websocket"
	QQBotModeWebhook   = "webhook"
)

// QQBot 是 config/qqbot.json 的落盘结构。
type QQBot struct {
	Enabled      bool     `json:"enabled"`
	AppID        string   `json:"app_id"`
	ClientSecret string   `json:"client_secret"`
	Mode         string   `json:"mode"` // "websocket" | "webhook"
	Sandbox      bool     `json:"sandbox"`
	AllowUsers   []string `json:"allow_users,omitempty"`
	AllowGroups  []string `json:"allow_groups,omitempty"`
	// SessionID 记住当前共享的 Lxcode 助手主会话 ID（发 /new 时自动切换并落盘）。
	SessionID string `json:"session_id,omitempty"`
}

// EffectiveMode 规范化接入模式，非法或空值回落 websocket。
func (q QQBot) EffectiveMode() string {
	switch strings.ToLower(strings.TrimSpace(q.Mode)) {
	case QQBotModeWebhook:
		return QQBotModeWebhook
	default:
		return QQBotModeWebSocket
	}
}

// APIBase 返回 QQ 官方 OpenAPI 基址（正式 / 沙箱，与 LxRobot 实测对齐）。
func (q QQBot) APIBase() string {
	if q.Sandbox {
		return "https://sandbox.api.bot.qq.com"
	}
	return "https://api.bot.qq.com"
}

// Ready 表示配置是否具备运行条件（启用且凭证齐全）。
func (q QQBot) Ready() bool {
	return q.Enabled && strings.TrimSpace(q.AppID) != "" && strings.TrimSpace(q.ClientSecret) != ""
}

// AllowedUser 判断私聊用户 openid 是否在白名单内（白名单为空 = 放行全部）。
func (q QQBot) AllowedUser(openID string) bool {
	return allowInList(q.AllowUsers, openID)
}

// AllowedGroup 判断群 group_openid 是否在白名单内（白名单为空 = 放行全部）。
func (q QQBot) AllowedGroup(groupOpenID string) bool {
	return allowInList(q.AllowGroups, groupOpenID)
}

func allowInList(list []string, target string) bool {
	if len(list) == 0 {
		return true
	}
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	hasNonEmpty := false
	for _, item := range list {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		hasNonEmpty = true
		if item == t || item == "*" {
			return true
		}
	}
	return !hasNonEmpty
}

// CleanStringSlice 去除空白与重复项，保持顺序。
func CleanStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LoadQQBot 读取 QQ 机器人配置；缺失或损坏时返回零值（不阻断主程序启动）。
func LoadQQBot(path string) QQBot {
	if path == "" {
		return QQBot{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return QQBot{}
	}
	var q QQBot
	if err := json.Unmarshal(data, &q); err != nil {
		return QQBot{}
	}
	q.AppID = strings.TrimSpace(q.AppID)
	q.ClientSecret = strings.TrimSpace(q.ClientSecret)
	q.Mode = q.EffectiveMode()
	q.AllowUsers = CleanStringSlice(q.AllowUsers)
	q.AllowGroups = CleanStringSlice(q.AllowGroups)
	q.SessionID = strings.TrimSpace(q.SessionID)
	return q
}

// SaveQQBot 原子写回 config/qqbot.json。
func SaveQQBot(path string, q QQBot) error {
	q.AppID = strings.TrimSpace(q.AppID)
	q.ClientSecret = strings.TrimSpace(q.ClientSecret)
	q.Mode = q.EffectiveMode()
	q.AllowUsers = CleanStringSlice(q.AllowUsers)
	q.AllowGroups = CleanStringSlice(q.AllowGroups)
	q.SessionID = strings.TrimSpace(q.SessionID)
	data, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 QQ 机器人配置失败: %w", err)
	}
	return atomicfile.Write(path, append(data, '\n'))
}
