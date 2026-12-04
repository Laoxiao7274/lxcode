// session_activity.go —— session_activity 工具的 server 侧实现。
//
// 职责单一：聚合 store 的持久化会话/任务清单/尾部消息与 server 运行时 busySessions()
// 快照，以紧凑可读的文本回报给调用方（主要服务助手模式按需查询项目会话进度）。
// 锁纪律：busySessions()（sessionsMu）与 store 查询先后调用，不嵌套持锁。
package server

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/store"
	"github.com/moyunteng/lxcode/internal/tools"
)

const (
	sessionActivityTailMsgs   = 6
	sessionActivitySnippetCap = 220
)

func (s *Server) querySessionActivity(_ context.Context, q tools.SessionActivityQuery) (string, error) {
	if s.st == nil {
		return "", fmt.Errorf("会话存储未挂载")
	}
	names, err := s.projectNameMap()
	if err != nil {
		return "", err
	}
	runningIDs := s.busySessions()
	runningSet := make(map[string]bool, len(runningIDs))
	for _, id := range runningIDs {
		runningSet[id] = true
	}
	if q.SessionID != "" {
		return s.formatSessionDetail(q.SessionID, names, runningSet)
	}
	return s.formatSessionOverview(q, names, runningIDs, runningSet)
}

func (s *Server) projectNameMap() (map[string]string, error) {
	projects, err := s.st.ListProjects()
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(projects))
	for i := range projects {
		names[projects[i].ID] = projects[i].Name
	}
	return names, nil
}

func formatSessionProjectLabel(workspace string, names map[string]string) string {
	if workspace == "" {
		return "主域 · 未分组"
	}
	if name := names[workspace]; name != "" {
		return name
	}
	return workspace
}

func (s *Server) formatSessionOverview(
	q tools.SessionActivityQuery,
	names map[string]string,
	runningIDs []string,
	runningSet map[string]bool,
) (string, error) {
	recent, err := s.st.List()
	if err != nil {
		return "", err
	}

	// 只展示项目模式（主域）会话，避免把助手自身会话混进「用户项目进度」里。
	runningMetas := make([]store.SessionMeta, 0, len(runningIDs))
	for _, id := range runningIDs {
		if s.isAssistantSession(id) {
			continue
		}
		meta, err := s.st.SessionMetaOf(id)
		if err != nil {
			continue
		}
		if q.Workspace != "" && meta.Workspace != q.Workspace {
			continue
		}
		runningMetas = append(runningMetas, meta)
	}
	sort.Slice(runningMetas, func(i, j int) bool {
		if runningMetas[i].UpdatedAt != runningMetas[j].UpdatedAt {
			return runningMetas[i].UpdatedAt > runningMetas[j].UpdatedAt
		}
		return runningMetas[i].ID < runningMetas[j].ID
	})

	var b strings.Builder
	b.WriteString("项目模式会话状态（主域工作区，不是当前助手对话）：\n")
	if len(runningMetas) == 0 {
		b.WriteString("\n此刻运行中：无\n")
	} else {
		fmt.Fprintf(&b, "\n此刻运行中（%d）：\n", len(runningMetas))
		for i := range runningMetas {
			b.WriteString(s.formatOverviewLine(runningMetas[i], names, true))
		}
	}

	if !q.RunningOnly {
		shown := 0
		var recentBuf strings.Builder
		for i := range recent {
			meta := recent[i]
			if q.Workspace != "" && meta.Workspace != q.Workspace {
				continue
			}
			if shown >= q.Limit {
				break
			}
			recentBuf.WriteString(s.formatOverviewLine(meta, names, runningSet[meta.ID]))
			shown++
		}
		if shown == 0 {
			b.WriteString("\n最近会话：无\n")
		} else {
			fmt.Fprintf(&b, "\n最近会话（前 %d 条）：\n", shown)
			b.WriteString(recentBuf.String())
		}
	}
	b.WriteString("\n提示：传入 session_id 可查看单个会话的任务清单进度与最近几轮进展。")
	return b.String(), nil
}

func (s *Server) formatOverviewLine(meta store.SessionMeta, names map[string]string, running bool) string {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "（未命名）"
	}
	project := formatSessionProjectLabel(meta.Workspace, names)
	status := "空闲"
	if running {
		status = "运行中"
	}
	extra := ""
	if todos, ok, err := s.st.TodosOf(meta.ID); err == nil && ok && len(todos) > 0 {
		done, act, pend := sessiondata.CountTodoStatus(todos)
		extra = fmt.Sprintf("，清单 %d/%d", done, done+act+pend)
		for _, it := range todos {
			if it.Status == "active" {
				extra += "（进行中：" + clipSingleLine(it.Content, 36) + "）"
				break
			}
		}
	}
	when := ""
	if meta.UpdatedAt != "" {
		when = "，" + meta.UpdatedAt
	}
	return fmt.Sprintf("- [%s] 「%s」（%s，%s，%d 条消息%s%s）\n",
		meta.ID, title, project, status, meta.Messages, when, extra)
}

func (s *Server) formatSessionDetail(sessionID string, names map[string]string, runningSet map[string]bool) (string, error) {
	meta, err := s.st.SessionMetaOf(sessionID)
	if err != nil {
		return "", fmt.Errorf("未找到会话 %s: %w", sessionID, err)
	}
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "（未命名）"
	}
	status := "空闲"
	if runningSet[meta.ID] {
		status = "运行中"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "会话: %s\n", meta.ID)
	fmt.Fprintf(&b, "标题: %s\n", title)
	fmt.Fprintf(&b, "项目: %s", formatSessionProjectLabel(meta.Workspace, names))
	if meta.Workspace != "" {
		fmt.Fprintf(&b, " (%s)", meta.Workspace)
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "状态: %s | 消息数: %d | 最近更新: %s\n", status, meta.Messages, meta.UpdatedAt)

	if todos, ok, err := s.st.TodosOf(meta.ID); err == nil && ok && len(todos) > 0 {
		done, act, pend := sessiondata.CountTodoStatus(todos)
		fmt.Fprintf(&b, "\n任务清单（完成 %d · 进行 %d · 待办 %d）：\n", done, act, pend)
		for _, it := range todos {
			mark := "·"
			switch it.Status {
			case "done":
				mark = "✓"
			case "active":
				mark = "▶"
			}
			fmt.Fprintf(&b, "- %s %s\n", mark, clipSingleLine(it.Content, 120))
		}
	}

	msgs, _, err := s.st.LoadTail(meta.ID, 0, sessionActivityTailMsgs)
	if err == nil && len(msgs) > 0 {
		b.WriteString("\n最近进展：\n")
		for _, m := range msgs {
			line := summarizeActivityMessage(m)
			if line != "" {
				fmt.Fprintf(&b, "- %s\n", line)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func summarizeActivityMessage(m llm.Message) string {
	switch m.Role {
	case "user":
		text := clipSingleLine(m.Content, sessionActivitySnippetCap)
		if text == "" {
			return ""
		}
		if m.Notice {
			return "[系统通告] " + text
		}
		return "[用户] " + text
	case "assistant":
		var parts []string
		if text := clipSingleLine(m.Content, sessionActivitySnippetCap); text != "" {
			parts = append(parts, text)
		}
		if len(m.ToolCalls) > 0 {
			names := make([]string, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if tc.Function.Name != "" {
					names = append(names, tc.Function.Name)
				}
			}
			if len(names) > 0 {
				parts = append(parts, "调用工具: "+strings.Join(names, ", "))
			}
		}
		if len(parts) == 0 {
			return ""
		}
		return "[助手] " + strings.Join(parts, " | ")
	case "tool":
		text := clipSingleLine(m.Content, 120)
		if text == "" {
			return ""
		}
		return "[工具结果] " + text
	default:
		return ""
	}
}

func clipSingleLine(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
