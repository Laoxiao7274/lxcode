// 长任务目标模式（/goal）：不可变终极目标锚点 + 阶段里程碑 + 自动换鲜上下文（segment_break）+ 防偏离门控。
package agent

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

const (
	goalSnapshotNotice       = SystemNoticePrefix + "[目标锚点·只读] 以下是当前会话的 /goal 不可变终极目标与阶段进度（Objective 由用户确立，禁止篡改）。任何探索、子任务或故障排查都必须直接服务于此目标：\n%s"
	goalPhaseNudgeNotice     = SystemNoticePrefix + "[目标阶段换段提醒] 当前阶段上下文或工具步数已达阶段水位。请先将本阶段已证实的关键结论写入 session_fact，再调用 goal(action=\"checkpoint\", request_reset=true, handoff=\"...\")，系统将自动开启干净的新上下文段继续推进，避免上下文过长或偏离终极目标。"
	goalResetCapNotice       = SystemNoticePrefix + "[目标单轮换段上限] 本轮连续自动换段已达上限（12 次），已暂停 /goal 等待用户确认后用 `/goal resume` 继续。请先总结当前进展与剩余问题汇报给用户。"
	goalDriftBlockedReason   = "连续 2 个阶段未完成新的里程碑（疑似陷入支线循环），已自动暂停并等待用户确认方向"
	goalPhaseToolBudget      = 50
	maxAutoGoalResetsPerTurn = 12
	goalMaxMilestones        = 12
)

type sessionGoalStore struct {
	sess *Session
}

func (s *Session) goalStore() tools.GoalStore {
	return &sessionGoalStore{sess: s}
}

// Goal 返回当前会话目标状态的深拷贝（nil = 未开启）。
func (s *Session) Goal() *sessiondata.SessionGoal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.goal.Clone()
}

// StartGoal 开启（或重启）当前会话的 /goal 目标模式，固化不可变 Objective。
func (s *Session) StartGoal(objective string) (*sessiondata.SessionGoal, error) {
	obj := strings.TrimSpace(objective)
	if obj == "" {
		return nil, errors.New("目标描述不能为空（用法：/goal <目标描述>）")
	}
	now := time.Now().Format(time.RFC3339)
	g := &sessiondata.SessionGoal{
		Objective:    obj,
		Status:       sessiondata.GoalStatusActive,
		CurrentPhase: 1,
		ResetCount:   0,
		UpdatedAt:    now,
	}
	if err := s.commitGoal(g, true); err != nil {
		return nil, err
	}
	return g.Clone(), nil
}

// ControlGoal 执行状态控制：pause / resume / done / clear。
func (s *Session) ControlGoal(action string) (*sessiondata.SessionGoal, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	s.mu.Lock()
	cur := s.goal.Clone()
	s.mu.Unlock()

	if act == "clear" {
		if err := s.commitGoal(nil, true); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if cur == nil {
		return nil, errors.New("当前会话尚未开启 /goal（可用 `/goal <目标>` 开启）")
	}
	now := time.Now().Format(time.RFC3339)
	switch act {
	case "pause":
		cur.Status = sessiondata.GoalStatusPaused
		cur.UpdatedAt = now
	case "resume":
		cur.Status = sessiondata.GoalStatusActive
		cur.StallPhases = 0
		cur.BlockedReason = ""
		cur.UpdatedAt = now
	case "done", "complete":
		cur.Status = sessiondata.GoalStatusAchieved
		cur.BlockedReason = ""
		cur.UpdatedAt = now
	default:
		return nil, fmt.Errorf("未知 goal 操作 %q（支持 status / pause / resume / done / clear）", action)
	}
	if err := s.commitGoal(cur, true); err != nil {
		return nil, err
	}
	return cur.Clone(), nil
}

func (s *Session) commitGoal(next *sessiondata.SessionGoal, clearReset bool) error {
	s.mu.Lock()
	prev := s.goal
	st, id := s.st, s.id
	s.goal = next.Clone()
	s.lastInjectedGoal = ""
	if clearReset {
		s.goalResetHandoff = ""
	}
	s.mu.Unlock()

	if st != nil && id != "" {
		if gp, ok := st.(GoalPersistence); ok {
			if err := gp.SaveGoal(id, next); err != nil {
				s.mu.Lock()
				s.goal = prev
				s.mu.Unlock()
				return fmt.Errorf("落库目标状态失败（已回滚）: %w", err)
			}
		}
	}
	s.emit(GoalUpdatedEvent{Goal: next.Clone()})
	return nil
}

func (g *sessionGoalStore) Get() (*tools.SessionGoal, error) {
	return g.sess.Goal(), nil
}

func normalizeGoalMilestones(in []sessiondata.GoalMilestone) []sessiondata.GoalMilestone {
	if len(in) == 0 {
		return nil
	}
	if len(in) > goalMaxMilestones {
		in = in[:goalMaxMilestones]
	}
	out := make([]sessiondata.GoalMilestone, 0, len(in))
	for i, m := range in {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = "m" + strconv.Itoa(i+1)
		}
		st := strings.ToLower(strings.TrimSpace(m.Status))
		switch st {
		case "pending", "in_progress", "done", "skipped":
		default:
			st = "pending"
		}
		out = append(out, sessiondata.GoalMilestone{
			ID:      id,
			Title:   strings.TrimSpace(m.Title),
			Status:  st,
			Summary: strings.TrimSpace(m.Summary),
		})
	}
	return out
}

func countDoneMilestones(ms []sessiondata.GoalMilestone) int {
	n := 0
	for _, m := range ms {
		if m.Status == "done" {
			n++
		}
	}
	return n
}

func (g *sessionGoalStore) Plan(acceptance string, constraints []string, milestones []tools.GoalMilestone) (*tools.SessionGoal, error) {
	cur := g.sess.Goal()
	if cur == nil {
		return nil, errors.New("当前会话未开启 /goal，无法规划；请等待用户使用 /goal <目标> 开启")
	}
	// Objective 严格不可篡改：Plan 只能补充验收标准、约束与阶段里程碑。
	if acc := strings.TrimSpace(acceptance); acc != "" {
		cur.Acceptance = acc
	}
	if len(constraints) > 0 {
		var cleaned []string
		for _, c := range constraints {
			if t := strings.TrimSpace(c); t != "" {
				cleaned = append(cleaned, t)
			}
		}
		cur.Constraints = cleaned
	}
	if len(milestones) > 0 {
		cur.Milestones = normalizeGoalMilestones(milestones)
	}
	cur.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := g.sess.commitGoal(cur, false); err != nil {
		return nil, err
	}
	return cur.Clone(), nil
}

func (g *sessionGoalStore) Checkpoint(milestones []tools.GoalMilestone, handoff string, requestReset bool) (*tools.SessionGoal, error) {
	cur := g.sess.Goal()
	if cur == nil {
		return nil, errors.New("当前会话未开启 /goal")
	}
	prevDone := countDoneMilestones(cur.Milestones)
	if len(milestones) > 0 {
		cur.Milestones = normalizeGoalMilestones(milestones)
	}
	nextDone := countDoneMilestones(cur.Milestones)
	if ho := strings.TrimSpace(handoff); ho != "" {
		cur.LastHandoff = ho
	}
	cur.UpdatedAt = time.Now().Format(time.RFC3339)

	driftBlocked := false
	if requestReset {
		if len(cur.Milestones) > 0 && nextDone <= prevDone {
			cur.StallPhases++
		} else {
			cur.StallPhases = 0
		}
		if cur.StallPhases >= 2 {
			cur.Status = sessiondata.GoalStatusBlocked
			cur.BlockedReason = goalDriftBlockedReason
			driftBlocked = true
		}
	}
	if err := g.sess.commitGoal(cur, driftBlocked); err != nil {
		return nil, err
	}
	if requestReset && !driftBlocked {
		g.sess.mu.Lock()
		g.sess.goalResetHandoff = strings.TrimSpace(handoff)
		g.sess.mu.Unlock()
	}
	return cur.Clone(), nil
}

func (g *sessionGoalStore) Complete(summary string) (*tools.SessionGoal, error) {
	cur := g.sess.Goal()
	if cur == nil {
		return nil, errors.New("当前会话未开启 /goal")
	}
	cur.Status = sessiondata.GoalStatusAchieved
	cur.BlockedReason = ""
	if sm := strings.TrimSpace(summary); sm != "" {
		cur.LastHandoff = sm
	}
	cur.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := g.sess.commitGoal(cur, true); err != nil {
		return nil, err
	}
	return cur.Clone(), nil
}

func (g *sessionGoalStore) Block(reason string) (*tools.SessionGoal, error) {
	cur := g.sess.Goal()
	if cur == nil {
		return nil, errors.New("当前会话未开启 /goal")
	}
	cur.Status = sessiondata.GoalStatusBlocked
	cur.BlockedReason = strings.TrimSpace(reason)
	cur.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := g.sess.commitGoal(cur, true); err != nil {
		return nil, err
	}
	return cur.Clone(), nil
}

// consumeGoalResetRequest 取出并清零待执行的阶段换段交接；ok=false 表示未请求换段或 Goal 已非 active。
func (s *Session) consumeGoalResetRequest() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.goal == nil || s.goal.Status != sessiondata.GoalStatusActive || s.goalResetHandoff == "" {
		s.goalResetHandoff = ""
		return "", false
	}
	ho := s.goalResetHandoff
	s.goalResetHandoff = ""
	return ho, true
}

// injectGoalSnapshot 当会话处于 active 的 /goal 模式且锚点文本相对上次注入有变化时，
// 注入只读目标锚点 Notice（防 KV Cache 击穿与偏离主目标）。
func (s *Session) injectGoalSnapshot() {
	g := s.Goal()
	if g == nil || g.Status != sessiondata.GoalStatusActive {
		return
	}
	formatted := sessiondata.FormatSessionGoal(g)
	if formatted == "" {
		return
	}
	s.mu.Lock()
	if s.lastInjectedGoal == formatted {
		s.mu.Unlock()
		return
	}
	s.lastInjectedGoal = formatted
	s.mu.Unlock()

	m := llm.Message{
		Role:    "user",
		Content: fmt.Sprintf(goalSnapshotNotice, formatted),
		Notice:  true,
	}
	s.append(m)
	s.emit(UserMsgEvent{Message: m})
}

// resetContextForGoalPhase 在安全轮边界（工具全部执行完毕后、下一轮模型请求前）
// 自动切开新上下文段（segment_break），保留历史供翻阅并把活跃上下文打回清爽起步态。
func (s *Session) resetContextForGoalPhase(handoff string) error {
	handoff = strings.TrimSpace(handoff)
	s.mu.Lock()
	if s.goal == nil {
		s.mu.Unlock()
		return nil
	}
	g := s.goal.Clone()
	prevPhase := max(1, g.CurrentPhase)
	st, id, agentID, prevWin := s.st, s.id, s.agentID, s.context.Window

	breakLabel := fmt.Sprintf("目标阶段 %d→%d 自动换段", prevPhase, prevPhase+1)
	if handoff != "" {
		breakLabel = fmt.Sprintf("阶段 %d 交接：%s", prevPhase, handoff)
	}
	noteContent := fmt.Sprintf("%s[目标阶段 %d→%d 交接] 终极目标：%s",
		SystemNoticePrefix, prevPhase, prevPhase+1, g.Objective)
	if handoff != "" {
		noteContent += "\n上阶段交接：" + handoff
	}

	breakMsg := llm.Message{
		Role:         "user",
		Content:      breakLabel,
		Notice:       true,
		SegmentBreak: true,
	}
	noteMsg := llm.Message{
		Role:    "user",
		Content: noteContent,
		Notice:  true,
	}

	var breakSeq int64
	if st != nil {
		if err := s.ensureSessionLocked(); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("创建会话失败: %w", err)
		}
		id = s.id
		seq, err := st.AppendMsg(id, breakMsg)
		if err != nil {
			s.mu.Unlock()
			return fmt.Errorf("写入目标换段分界线失败: %w", err)
		}
		breakSeq = seq
		noteSeq, err := st.AppendMsg(id, noteMsg)
		if err != nil {
			s.mu.Unlock()
			return fmt.Errorf("写入目标阶段交接失败: %w", err)
		}
		noteMsg.Seq = noteSeq
	}

	g.CurrentPhase = prevPhase + 1
	g.ResetCount++
	if handoff != "" {
		g.LastHandoff = handoff
	}
	g.UpdatedAt = time.Now().Format(time.RFC3339)

	s.history = []llm.Message{noteMsg}
	s.windowed = false
	s.todos = nil
	s.lastInjectedFacts = ""
	s.lastInjectedTodo = ""
	s.lastInjectedGoal = ""
	s.goalResetHandoff = ""
	s.goal = g.Clone()
	s.bumpHistoryLocked()
	s.mu.Unlock()

	s.readState.Reset()
	if st != nil && id != "" {
		if err := st.SaveTodos(id, nil); err != nil {
			log.Printf("目标换段清空任务清单失败（继续运行）: %v", err)
		}
		if gp, ok := st.(GoalPersistence); ok {
			if err := gp.SaveGoal(id, g); err != nil {
				log.Printf("目标换段落库 Goal 失败（继续运行）: %v", err)
			}
		}
	}

	win := s.contextWindowFor(agentID)
	if win == 0 {
		win = prevWin
	}
	u := estimateContextUsage("", nil, []llm.Message{noteMsg})
	u.Window = win
	u.Estimated = true
	s.mu.Lock()
	s.context = u
	usage := projectedUsage(s.context, s.history)
	s.mu.Unlock()
	persistContextUsage(st, id, u)

	s.emit(ClearedEvent{BreakSeq: breakSeq, Handoff: breakLabel, Context: usage})
	s.emit(GoalUpdatedEvent{Goal: g.Clone()})
	return nil
}

// goalPhaseContextThreshold 返回单个 /goal 阶段触发换鲜上下文的低水位（窗口 55%，封顶 100K）。
func goalPhaseContextThreshold(window int) int {
	if window <= 0 {
		return 0
	}
	th := int(float64(window) * 0.55)
	if th > 100_000 {
		th = 100_000
	}
	return th
}

// effectiveAgentTools 在常规 agentToolsOf 基础上，仅当当前会话存在 active /goal 时
// 动态放行 goal 与 session_fact（确保老版本自定义 assistant.json 白名单也能跑通目标循环），
// 且永不修改底层切片。
func (s *Session) effectiveAgentTools(ac *sessiondata.AgentContext) []string {
	allow := agentToolsOf(ac)
	if len(allow) == 0 {
		return allow
	}
	g := s.Goal()
	if g == nil || g.Status != sessiondata.GoalStatusActive {
		return allow
	}
	var extra []string
	if !slices.Contains(allow, tools.GoalToolName) {
		extra = append(extra, tools.GoalToolName)
	}
	if !slices.Contains(allow, tools.SessionFactToolName) {
		extra = append(extra, tools.SessionFactToolName)
	}
	if len(extra) == 0 {
		return allow
	}
	out := make([]string, 0, len(allow)+len(extra))
	out = append(out, allow...)
	out = append(out, extra...)
	return out
}
