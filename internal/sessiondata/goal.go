package sessiondata

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// GoalStatus 是长任务目标模式的运行状态。
type GoalStatus string

const (
	GoalStatusActive   GoalStatus = "active"
	GoalStatusPaused   GoalStatus = "paused"
	GoalStatusAchieved GoalStatus = "achieved"
	GoalStatusBlocked  GoalStatus = "blocked"
)

// GoalMilestone 是目标下的单个阶段里程碑（2~6 项最佳实践）。
type GoalMilestone struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"` // pending | in_progress | done | skipped
	Summary string `json:"summary,omitempty"`
}

// SessionGoal 是挂在会话上的不可变目标锚点与阶段进度。
// Objective 由用户确立、模型工具不可篡改；阶段推进期间借助 segment_break 自动换鲜上下文，
// 防止长会话上下文膨胀或被中间支线任务篡改终极目标。
type SessionGoal struct {
	Objective     string          `json:"objective"`
	Acceptance    string          `json:"acceptance,omitempty"`
	Constraints   []string        `json:"constraints,omitempty"`
	Status        GoalStatus      `json:"status"`
	Milestones    []GoalMilestone `json:"milestones,omitempty"`
	CurrentPhase  int             `json:"current_phase"`
	ResetCount    int             `json:"reset_count"`
	LastHandoff   string          `json:"last_handoff,omitempty"`
	BlockedReason string          `json:"blocked_reason,omitempty"`
	StallPhases   int             `json:"stall_phases,omitempty"`
	UpdatedAt     string          `json:"updated_at,omitempty"`
}

const maxFormattedGoalRunes = 4000

// Clone 深拷贝 SessionGoal（切片不共享底层），避免跨锁/异步事件并发写穿。
func (g *SessionGoal) Clone() *SessionGoal {
	if g == nil {
		return nil
	}
	cp := *g
	if len(g.Constraints) > 0 {
		cp.Constraints = append([]string(nil), g.Constraints...)
	}
	if len(g.Milestones) > 0 {
		cp.Milestones = append([]GoalMilestone(nil), g.Milestones...)
	}
	return &cp
}

// FormatSessionGoal 把目标锚点与里程碑渲染为紧凑的 Markdown 上下文注入块；nil 返回空串。
func FormatSessionGoal(g *SessionGoal) string {
	if g == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- 终极目标（不可篡改）: %s\n", strings.TrimSpace(g.Objective))
	fmt.Fprintf(&b, "- 状态: %s（第 %d 阶段，已自动换鲜上下文 %d 次）", g.Status, max(1, g.CurrentPhase), g.ResetCount)
	if acc := strings.TrimSpace(g.Acceptance); acc != "" {
		fmt.Fprintf(&b, "\n- 验收标准: %s", acc)
	}
	if len(g.Constraints) > 0 {
		var cs []string
		for _, c := range g.Constraints {
			if t := strings.TrimSpace(c); t != "" {
				cs = append(cs, t)
			}
		}
		if len(cs) > 0 {
			fmt.Fprintf(&b, "\n- 硬约束: %s", strings.Join(cs, "；"))
		}
	}
	if len(g.Milestones) > 0 {
		b.WriteString("\n- 阶段里程碑:")
		for _, m := range g.Milestones {
			mark := "[ ]"
			switch m.Status {
			case "in_progress":
				mark = "[进行中]"
			case "done":
				mark = "[已完成]"
			case "skipped":
				mark = "[跳过]"
			}
			line := fmt.Sprintf("\n  - %s %s %s", mark, strings.TrimSpace(m.ID), strings.TrimSpace(m.Title))
			if sm := strings.TrimSpace(m.Summary); sm != "" {
				line += " — " + sm
			}
			if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(line) > maxFormattedGoalRunes {
				b.WriteString("\n  - ...（部分里程碑已省略）")
				break
			}
			b.WriteString(line)
		}
	}
	if ho := strings.TrimSpace(g.LastHandoff); ho != "" {
		line := "\n- 上阶段交接: " + ho
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(line) <= maxFormattedGoalRunes {
			b.WriteString(line)
		}
	}
	if br := strings.TrimSpace(g.BlockedReason); br != "" {
		fmt.Fprintf(&b, "\n- 阻塞/偏离原因: %s", br)
	}
	return b.String()
}
