package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// MemoryToolName 是跨会话长期记忆工具 id。
const MemoryToolName = "memory"

// MemoryStore 是持久化跨会话记忆的接口（由 server 挂载 store 实现）。
type MemoryStore interface {
	SaveMemory(item sessiondata.MemoryItem) (sessiondata.MemoryItem, error)
	SearchMemories(workspace, query string, limit int) ([]sessiondata.MemoryItem, error)
	ListMemories(workspace string, limit int) ([]sessiondata.MemoryItem, error)
	DeleteMemory(id string) error
}

func memoryDef(r *Registry) *Def {
	return &Def{
		Name: MemoryToolName,
		Description: "跨会话长期记忆（项目语义记忆、踩坑经验、构建/测试命令与用户偏好）。" +
			"与仅限当前会话树的 session_fact 不同，memory 持久保存在项目/全局库中并在后续新会话自动注入：" +
			"save 写入或更新、search 按关键词检索、list 查看当前项目与全局记忆、delete 删除过期条目。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["save", "search", "list", "delete"], "description": "操作类型" },
				"scope": { "type": "string", "enum": ["project", "global"], "description": "作用域：project（当前项目，默认）/ global（跨项目个人偏好）" },
				"kind": { "type": "string", "enum": ["semantic", "episodic", "preference", "pitfall"], "description": "记忆类型（save 时使用，默认 semantic）" },
				"id": { "type": "string", "description": "条目 id（delete 必填；save 传入可覆盖更新）" },
				"title": { "type": "string", "description": "简短标题（save 必填）" },
				"content": { "type": "string", "description": "经过实证的精炼记忆内容（save 必填）" },
				"tags": { "type": "array", "items": { "type": "string" }, "description": "可选标签列表" },
				"query": { "type": "string", "description": "检索关键词（search 必填）" },
				"limit": { "type": "integer", "description": "最多返回条数（默认 10，上限 30）" }
			},
			"required": ["action"]
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action  string   `json:"action"`
				Scope   string   `json:"scope"`
				Kind    string   `json:"kind"`
				ID      string   `json:"id"`
				Title   string   `json:"title"`
				Content string   `json:"content"`
				Tags    []string `json:"tags"`
				Query   string   `json:"query"`
				Limit   int      `json:"limit"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			ms := r.getMemoryStore()
			if ms == nil {
				return "", fmt.Errorf("长期记忆存储未启用")
			}
			ws := Workspace(ctx)
			if strings.EqualFold(p.Scope, "global") {
				ws = ""
			}
			if p.Limit <= 0 {
				p.Limit = 10
			}
			if p.Limit > 30 {
				p.Limit = 30
			}
			switch p.Action {
			case "save":
				if strings.TrimSpace(p.Title) == "" || strings.TrimSpace(p.Content) == "" {
					return "", fmt.Errorf("save 需要提供 title 与 content")
				}
				kind := strings.TrimSpace(p.Kind)
				if kind == "" {
					kind = "semantic"
				}
				saved, err := ms.SaveMemory(sessiondata.MemoryItem{
					ID:            strings.TrimSpace(p.ID),
					Workspace:     ws,
					Kind:          kind,
					Title:         strings.TrimSpace(p.Title),
					Content:       strings.TrimSpace(p.Content),
					Tags:          p.Tags,
					SourceSession: SessionID(ctx),
				})
				if err != nil {
					return "", err
				}
				scopeLabel := "全局"
				if saved.Workspace != "" {
					scopeLabel = "项目(" + saved.Workspace + ")"
				}
				return fmt.Sprintf("已保存长期记忆 [%s]（%s · %s）：%s", saved.ID, scopeLabel, saved.Kind, saved.Title), nil

			case "search":
				if strings.TrimSpace(p.Query) == "" {
					return "", fmt.Errorf("search 需要提供 query")
				}
				items, err := ms.SearchMemories(ws, p.Query, p.Limit)
				if err != nil {
					return "", err
				}
				return formatMemories(items), nil

			case "list":
				items, err := ms.ListMemories(ws, p.Limit)
				if err != nil {
					return "", err
				}
				return formatMemories(items), nil

			case "delete":
				if strings.TrimSpace(p.ID) == "" {
					return "", fmt.Errorf("delete 需要提供 id")
				}
				if err := ms.DeleteMemory(strings.TrimSpace(p.ID)); err != nil {
					return "", err
				}
				return fmt.Sprintf("已删除长期记忆 %s。", p.ID), nil

			default:
				return "", fmt.Errorf("未知 action %q（支持 save/search/list/delete）", p.Action)
			}
		},
	}
}

func formatMemories(items []sessiondata.MemoryItem) string {
	if len(items) == 0 {
		return "暂无匹配的跨会话长期记忆。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "长期记忆（共 %d 条）：\n", len(items))
	for _, it := range items {
		scope := "global"
		if it.Workspace != "" {
			scope = "project"
		}
		fmt.Fprintf(&b, "- [%s] (%s/%s) **%s**：%s", it.ID, scope, it.Kind, it.Title, it.Content)
		if len(it.Tags) > 0 {
			fmt.Fprintf(&b, " [tags: %s]", strings.Join(it.Tags, ","))
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}
