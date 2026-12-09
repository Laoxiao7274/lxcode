package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/sessiondata"
)

const (
	TaskBoardToolName    = "task_board"
	AgentMessageToolName = "agent_message"
)

// TeamBus 是同会话树多 Agent 共享的进程内协作总线（共享任务板 DAG + 进程内点对点/广播邮箱）。
type TeamBus interface {
	CreateTask(title, desc string, blockedBy []string) (sessiondata.TeamTask, error)
	ListTasks() []sessiondata.TeamTask
	ClaimTask(id, assignee string) (sessiondata.TeamTask, error)
	CompleteTask(id, assignee, note string) (sessiondata.TeamTask, []string, error)
	SendPeerMessage(from, to, body string) (sessiondata.PeerMessage, error)
	ReadInbox(recipient string) []sessiondata.PeerMessage
}

type teamBusKey struct{}

// WithTeamBus 将会话树共享协作总线注入 ctx。
func WithTeamBus(ctx context.Context, bus TeamBus) context.Context {
	if bus == nil {
		return ctx
	}
	return context.WithValue(ctx, teamBusKey{}, bus)
}

func teamBusFrom(ctx context.Context) TeamBus {
	if ctx == nil {
		return nil
	}
	bus, _ := ctx.Value(teamBusKey{}).(TeamBus)
	return bus
}

func taskBoardDef() *Def {
	return &Def{
		Name: TaskBoardToolName,
		Description: "多 Agent 共享任务板（带依赖关系 DAG 与原子认领锁）：主控与并行子 Agent 共享同一份任务看板。" +
			"支持 create（建任务并声明 blocked_by 依赖）、list（看状态与可认领项）、claim（原子认领避免重复做）、complete（完成并自动解锁下游依赖任务）。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["create", "list", "claim", "complete"], "description": "操作类型" },
				"id": { "type": "string", "description": "任务 id（claim/complete 必填）" },
				"title": { "type": "string", "description": "任务标题（create 必填）" },
				"description": { "type": "string", "description": "任务细节/验收标准（create 可选）" },
				"blocked_by": { "type": "array", "items": { "type": "string" }, "description": "前置依赖任务 id 列表（全部 done 后自动解锁）" },
				"assignee": { "type": "string", "description": "认领人标识（留空默认取当前会话/Agent id）" },
				"result_note": { "type": "string", "description": "完成说明（complete 可选）" }
			},
			"required": ["action"]
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action      string   `json:"action"`
				ID          string   `json:"id"`
				Title       string   `json:"title"`
				Description string   `json:"description"`
				BlockedBy   []string `json:"blocked_by"`
				Assignee    string   `json:"assignee"`
				ResultNote  string   `json:"result_note"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			bus := teamBusFrom(ctx)
			if bus == nil {
				return "", fmt.Errorf("共享任务板未初始化")
			}
			who := strings.TrimSpace(p.Assignee)
			if who == "" {
				who = SessionID(ctx)
				if who == "" {
					who = "agent"
				}
			}
			switch p.Action {
			case "create":
				t, err := bus.CreateTask(p.Title, p.Description, p.BlockedBy)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("已创建共享任务 [%s] %s（状态：%s）", t.ID, t.Title, t.Status), nil
			case "list":
				tasks := bus.ListTasks()
				if len(tasks) == 0 {
					return "共享任务板当前为空。", nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "共享任务板（共 %d 项）：\n", len(tasks))
				for _, t := range tasks {
					fmt.Fprintf(&b, "- [%s] (%s) %s", t.ID, t.Status, t.Title)
					if t.Assignee != "" {
						fmt.Fprintf(&b, " · 负责人=%s", t.Assignee)
					}
					if len(t.BlockedBy) > 0 {
						fmt.Fprintf(&b, " · 依赖=%s", strings.Join(t.BlockedBy, ","))
					}
					if t.ResultNote != "" {
						fmt.Fprintf(&b, " · 结果=%s", t.ResultNote)
					}
					b.WriteByte('\n')
				}
				return strings.TrimSpace(b.String()), nil
			case "claim":
				t, err := bus.ClaimTask(p.ID, who)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("已原子认领任务 [%s] %s（负责人：%s）", t.ID, t.Title, t.Assignee), nil
			case "complete":
				t, unblocked, err := bus.CompleteTask(p.ID, who, p.ResultNote)
				if err != nil {
					return "", err
				}
				msg := fmt.Sprintf("已完成任务 [%s] %s", t.ID, t.Title)
				if len(unblocked) > 0 {
					msg += fmt.Sprintf("；已自动解锁下游任务：%s", strings.Join(unblocked, ", "))
				}
				return msg, nil
			default:
				return "", fmt.Errorf("未知 action %q（支持 create/list/claim/complete）", p.Action)
			}
		},
	}
}

func agentMessageDef() *Def {
	return &Def{
		Name: AgentMessageToolName,
		Description: "同会话树并行 Agent 进程内直连邮箱：向指定并行子 Agent（或 to=\"all\" 广播）同步契约变更、接口约定或排查发现，无需等整轮结束经主控中转；也可用 action=\"inbox\" 查收未读协作消息。",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["send", "inbox"], "description": "send 发消息 / inbox 读收件箱" },
				"to": { "type": "string", "description": "接收方子会话 id / Agent id，或 \"all\" 广播（send 必填）" },
				"body": { "type": "string", "description": "消息内容（send 必填，简明精准）" }
			},
			"required": ["action"]
		}`),
		Risk:    RiskLow,
		Mutates: false,
		Exec: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action string `json:"action"`
				To     string `json:"to"`
				Body   string `json:"body"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			bus := teamBusFrom(ctx)
			if bus == nil {
				return "", fmt.Errorf("多 Agent 协作邮箱未初始化")
			}
			me := SessionID(ctx)
			if me == "" {
				me = "agent"
			}
			switch p.Action {
			case "send":
				msg, err := bus.SendPeerMessage(me, p.To, p.Body)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("已发送协作消息 %s（to=%s），目标活跃 Agent 将在下一轮边界即时收到。", msg.ID, msg.To), nil
			case "inbox":
				msgs := bus.ReadInbox(me)
				if len(msgs) == 0 {
					return "收件箱暂无未读协作消息。", nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "收到 %d 条协作消息：\n", len(msgs))
				for _, m := range msgs {
					fmt.Fprintf(&b, "- [%s → %s] %s\n", m.From, m.To, m.Body)
				}
				return strings.TrimSpace(b.String()), nil
			default:
				return "", fmt.Errorf("未知 action %q（支持 send/inbox）", p.Action)
			}
		},
	}
}
