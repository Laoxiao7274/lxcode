package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ToolSearchToolName 是延迟加载工具检索工具的 id。
const ToolSearchToolName = "tool_search"

// DeferredToolMatch 是一条被 tool_search 命中并激活的工具摘要。
type DeferredToolMatch struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	NewlyActive bool
}

// ToolActivator 是会话级的延迟工具检索与激活器（由 agent.Session 在轮次开始时经 ctx 注入）。
type ToolActivator interface {
	SearchAndActivate(query string, limit int) (matches []DeferredToolMatch, totalDeferred int)
}

type toolActivatorKey struct{}

// WithToolActivator 将会话级延迟工具激活器注入 ctx。
func WithToolActivator(ctx context.Context, act ToolActivator) context.Context {
	if act == nil {
		return ctx
	}
	return context.WithValue(ctx, toolActivatorKey{}, act)
}

func toolActivatorFrom(ctx context.Context) ToolActivator {
	if ctx == nil {
		return nil
	}
	act, _ := ctx.Value(toolActivatorKey{}).(ToolActivator)
	return act
}

func toolSearchDef(r *Registry) *Def {
	return &Def{
		Name: ToolSearchToolName,
		Description: "按关键词搜索并按需激活延迟加载的工具（如 MCP 服务器工具、自定义命令工具等）。" +
			"命中后会在当前会话立即解锁完整参数定义供下一轮直接调用，避免首轮灌入大量无用工具 schema 污染上下文与破坏缓存。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": { "type": "string", "description": "搜索关键词（支持空格分隔多词，如 \"github issue\"、\"postgres\"；留空或 \"*\" 列出全部可激活工具）" },
				"limit": { "type": "integer", "description": "最多返回并激活多少个工具（默认 8，上限 20）" }
			},
			"required": ["query"]
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			if p.Limit <= 0 {
				p.Limit = 8
			}
			if p.Limit > 20 {
				p.Limit = 20
			}
			act := toolActivatorFrom(ctx)
			if act != nil {
				matches, total := act.SearchAndActivate(p.Query, p.Limit)
				if len(matches) == 0 {
					if total == 0 {
						return "当前会话没有处于延迟加载状态的工具（所有已授权工具均已直接可用）。", nil
					}
					return fmt.Sprintf("未找到匹配 %q 的延迟工具（共有 %d 个延迟工具，可传 query=\"*\" 浏览全量清单）。", p.Query, total), nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "已命中并激活 %d 个工具（下一轮即可直接调用）：\n", len(matches))
				for _, m := range matches {
					tag := "已就绪"
					if m.NewlyActive {
						tag = "新激活"
					}
					fmt.Fprintf(&b, "\n- **%s** [%s]: %s\n", m.Name, tag, firstLineOf(m.Description))
					if len(m.Parameters) > 0 && len(m.Parameters) <= 1200 {
						fmt.Fprintf(&b, "  schema: %s\n", string(m.Parameters))
					}
				}
				return strings.TrimSpace(b.String()), nil
			}
			// 回落：无会话激活器时直接检索注册表动态段
			q := strings.ToLower(strings.TrimSpace(p.Query))
			var lines []string
			for _, d := range r.DynamicDefs() {
				if q == "" || q == "*" || strings.Contains(strings.ToLower(d.Name+" "+d.Description), q) {
					lines = append(lines, fmt.Sprintf("- %s: %s", d.Name, firstLineOf(d.Description)))
					if len(lines) >= p.Limit {
						break
					}
				}
			}
			if len(lines) == 0 {
				return fmt.Sprintf("未找到匹配 %q 的动态/MCP 工具。", p.Query), nil
			}
			return "匹配到的工具：\n" + strings.Join(lines, "\n"), nil
		},
	}
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
