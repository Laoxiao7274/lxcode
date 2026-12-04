// session_activity 工具：按需查询项目模式的运行中会话、最近会话与单个会话实时进度。
//
// 为什么走工具而不是注入到系统提示词：系统提示词（msgs[0]）必须跨轮静态稳定才能
// 吃满 LLM 前缀 KV 缓存；把实时运行态与时间戳塞进系统提示词会导致每次项目活动变化
// 都击穿整段长上下文缓存。改成只读工具后，系统提示词稳定，且按需可查更丰富的进度
// （运行态、任务清单与最近几轮进展）。
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// SessionActivityToolName 是 session_activity 工具的 id。
const SessionActivityToolName = "session_activity"

const (
	sessionActivityDefaultLimit = 8
	sessionActivityMaxLimit     = 30
)

// SessionActivityQuery 是会话活动/进度查询的入参。
type SessionActivityQuery struct {
	SessionID   string // 非空 = 查看单个会话的详细进度（状态、任务清单、最近消息）
	Workspace   string // 可选 = 按项目 id 过滤总览
	RunningOnly bool   // 可选 = 总览模式只列此刻运行中的会话
	Limit       int    // 可选 = 总览模式最多返回多少条最近会话
}

// SessionActivityFn 是会话活动查询的实现约定（server 装配时接线；tools 叶子包不 import store）。
type SessionActivityFn func(ctx context.Context, q SessionActivityQuery) (string, error)

// SetSessionActivity 注入会话活动/进度查询实现（server 装配时调用）。
func (r *Registry) SetSessionActivity(fn SessionActivityFn) {
	r.searchMu.Lock()
	r.sessionActivity = fn
	r.searchMu.Unlock()
}

func (r *Registry) getSessionActivity() SessionActivityFn {
	r.searchMu.Lock()
	defer r.searchMu.Unlock()
	return r.sessionActivity
}

func sessionActivityDef(r *Registry) *Def {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"session_id": {"type": "string", "description": "可选：指定某个会话 id 时，返回该会话的实时状态、任务清单进度与最近几轮进展；留空则返回项目模式总览（此刻运行中 + 最近会话）"},
			"workspace": {"type": "string", "description": "可选（总览模式）：只看某个项目 id（project_id）下的会话"},
			"running_only": {"type": "boolean", "description": "可选（总览模式）：true = 只列此刻正在运行的会话"},
			"limit": {"type": "integer", "description": "可选（总览模式）：最多列出多少条最近会话，默认 8，上限 30"}
		},
		"required": []
	}`)
	return &Def{
		Name: SessionActivityToolName,
		Description: "查询项目模式（主域工作区）的会话状态与实时进度。" +
			"不传 session_id 时返回此刻正在运行的会话与最近会话列表（含 session_id、标题、所属项目、状态与消息数）；" +
			"传入 session_id 时返回该会话的详细进度（运行态、当前任务清单 todo 进度与最近几轮进展）。" +
			"用户问「现在在跑什么 / 最近在忙什么 / 某个会话做到哪了」时用本工具。",
		Parameters: schema,
		Risk:       RiskLow,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				SessionID   string `json:"session_id"`
				Workspace   string `json:"workspace"`
				RunningOnly bool   `json:"running_only"`
				Limit       int    `json:"limit"`
			}
			if len(args) > 0 {
				if err := json.Unmarshal(args, &a); err != nil {
					return "", fmt.Errorf("参数解析失败: %w", err)
				}
			}
			fn := r.getSessionActivity()
			if fn == nil {
				return "", fmt.Errorf("会话进度查询未装配（后端未挂载会话存储）")
			}
			limit := a.Limit
			if limit <= 0 {
				limit = sessionActivityDefaultLimit
			}
			if limit > sessionActivityMaxLimit {
				limit = sessionActivityMaxLimit
			}
			return fn(ctx, SessionActivityQuery{
				SessionID:   strings.TrimSpace(a.SessionID),
				Workspace:   strings.TrimSpace(a.Workspace),
				RunningOnly: a.RunningOnly,
				Limit:       limit,
			})
		},
	}
}
