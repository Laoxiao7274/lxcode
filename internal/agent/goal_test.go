package agent

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

func TestGoalLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s1, st := newUsageEnv(t, dir)

	var mu sync.Mutex
	var events []GoalUpdatedEvent
	s1.SetEmitter(func(ev Event) {
		if ge, ok := ev.(GoalUpdatedEvent); ok {
			mu.Lock()
			events = append(events, ge)
			mu.Unlock()
		}
	})

	g, err := s1.StartGoal("重构认证模块并确保全量测试通过")
	if err != nil {
		t.Fatalf("StartGoal 失败: %v", err)
	}
	if g.Status != sessiondata.GoalStatusActive || g.CurrentPhase != 1 || g.ResetCount != 0 {
		t.Fatalf("StartGoal 初始状态异常: %+v", g)
	}
	s1.mu.Lock()
	err = s1.ensureSessionLocked()
	s1.mu.Unlock()
	if err != nil {
		t.Fatalf("ensureSessionLocked 失败: %v", err)
	}
	id := s1.SessionID()

	gs := s1.goalStore()
	planned, err := gs.Plan(
		"所有鉴权单元测试通过且零回归",
		[]string{"禁止修改现有签名", "保持向后兼容"},
		[]tools.GoalMilestone{
			{ID: "m1", Title: "梳理调用方", Status: "done", Summary: "已盘点 3 处"},
			{ID: "m2", Title: "实现新校验逻辑", Status: "in_progress"},
		},
	)
	if err != nil {
		t.Fatalf("Plan 失败: %v", err)
	}
	if planned.Objective != "重构认证模块并确保全量测试通过" {
		t.Fatalf("Objective 必须不可篡改: %q", planned.Objective)
	}
	if planned.Acceptance != "所有鉴权单元测试通过且零回归" || len(planned.Constraints) != 2 || len(planned.Milestones) != 2 {
		t.Fatalf("Plan 字段未正确保存: %+v", planned)
	}

	// 重启后 AttachTo 应完整恢复 Goal 锚点
	s2 := restartSession(t, s1.reg, st, id)
	restored := s2.Goal()
	if restored == nil || restored.Objective != planned.Objective || len(restored.Milestones) != 2 {
		t.Fatalf("重启后 Goal 恢复失败: %+v", restored)
	}

	paused, err := s2.ControlGoal("pause")
	if err != nil || paused.Status != sessiondata.GoalStatusPaused {
		t.Fatalf("pause 失败: g=%+v err=%v", paused, err)
	}
	resumed, err := s2.ControlGoal("resume")
	if err != nil || resumed.Status != sessiondata.GoalStatusActive {
		t.Fatalf("resume 失败: g=%+v err=%v", resumed, err)
	}
	achieved, err := s2.ControlGoal("done")
	if err != nil || achieved.Status != sessiondata.GoalStatusAchieved {
		t.Fatalf("done 失败: g=%+v err=%v", achieved, err)
	}
	cleared, err := s2.ControlGoal("clear")
	if err != nil || cleared != nil || s2.Goal() != nil {
		t.Fatalf("clear 失败: g=%+v err=%v", cleared, err)
	}

	mu.Lock()
	evCount := len(events)
	mu.Unlock()
	if evCount < 2 {
		t.Fatalf("应收到 GoalUpdatedEvent 广播，实得 %d 次", evCount)
	}
}

func TestGoalCheckpointResetAndSegments(t *testing.T) {
	dir := t.TempDir()
	s, st := newUsageEnv(t, dir)

	if _, err := s.StartGoal("实现长任务分段换鲜验证"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.goalStore().Plan("分段成功并保留锚点", nil, []tools.GoalMilestone{
		{ID: "m1", Title: "阶段一探明路径", Status: "in_progress"},
		{ID: "m2", Title: "阶段二实施改动", Status: "pending"},
	}); err != nil {
		t.Fatal(err)
	}

	_, err := s.goalStore().Checkpoint([]tools.GoalMilestone{
		{ID: "m1", Title: "阶段一探明路径", Status: "done", Summary: "路径已锁定"},
		{ID: "m2", Title: "阶段二实施改动", Status: "in_progress"},
	}, "阶段一完成，下一阶段直接改代码", true)
	if err != nil {
		t.Fatalf("Checkpoint 失败: %v", err)
	}

	handoff, ok := s.consumeGoalResetRequest()
	if !ok || handoff != "阶段一完成，下一阶段直接改代码" {
		t.Fatalf("consumeGoalResetRequest 应取出待换段 handoff，实得 ok=%v handoff=%q", ok, handoff)
	}
	if err := s.resetContextForGoalPhase(handoff); err != nil {
		t.Fatalf("resetContextForGoalPhase 失败: %v", err)
	}

	g := s.Goal()
	if g == nil || g.CurrentPhase != 2 || g.ResetCount != 1 || g.LastHandoff != handoff {
		t.Fatalf("换段后 Goal 状态未推进: %+v", g)
	}
	snap := s.History()
	if len(snap.Messages) != 1 || !snap.Messages[0].Notice || !strings.Contains(snap.Messages[0].Content, "阶段一完成") {
		t.Fatalf("换段后活跃历史应只保留阶段交接 Notice: %+v", snap.Messages)
	}
	segs, err := st.ListSegments(s.SessionID())
	if err != nil || len(segs) < 1 {
		t.Fatalf("换段后应写入 segment_break 分界线: segs=%+v err=%v", segs, err)
	}
}

func TestGoalDriftGuardBlocksAfterTwoStallPhases(t *testing.T) {
	s, _ := newUsageEnv(t, t.TempDir())
	if _, err := s.StartGoal("验证防偏离检测"); err != nil {
		t.Fatal(err)
	}
	ms := []tools.GoalMilestone{
		{ID: "m1", Title: "完成核心改动", Status: "in_progress"},
	}
	if _, err := s.goalStore().Plan("核心改动完成", nil, ms); err != nil {
		t.Fatal(err)
	}

	// 第 1 次空转换段：StallPhases=1，仍可触发换段
	g1, err := s.goalStore().Checkpoint(ms, "第一阶段还在探索", true)
	if err != nil {
		t.Fatal(err)
	}
	if g1.StallPhases != 1 || g1.Status != sessiondata.GoalStatusActive {
		t.Fatalf("第一次空转应记 StallPhases=1 且保持 active: %+v", g1)
	}
	if _, ok := s.consumeGoalResetRequest(); !ok {
		t.Fatal("第一次空转仍应允许换段")
	}

	// 第 2 次连续空转换段：StallPhases=2 -> 自动阻塞且取消待换段队列
	g2, err := s.goalStore().Checkpoint(ms, "第二阶段仍无里程碑进展", true)
	if err != nil {
		t.Fatal(err)
	}
	if g2.StallPhases != 2 || g2.Status != sessiondata.GoalStatusBlocked || g2.BlockedReason == "" {
		t.Fatalf("连续两次空转应自动 blocked: %+v", g2)
	}
	if _, ok := s.consumeGoalResetRequest(); ok {
		t.Fatal("blocked 后不应继续执行换段")
	}

	// resume 应清零 StallPhases 与 BlockedReason
	resumed, err := s.ControlGoal("resume")
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != sessiondata.GoalStatusActive || resumed.StallPhases != 0 || resumed.BlockedReason != "" {
		t.Fatalf("resume 应清零停滞与阻塞状态: %+v", resumed)
	}
}

func TestGoalPhaseThresholdAndEffectiveTools(t *testing.T) {
	if got := goalPhaseContextThreshold(200_000); got != 100_000 {
		t.Fatalf("200k 窗口应封顶 100k，实得 %d", got)
	}
	if got := goalPhaseContextThreshold(100_000); got != 55_000 {
		t.Fatalf("100k 窗口应为 55k，实得 %d", got)
	}
	if got := goalPhaseContextThreshold(0); got != 0 {
		t.Fatalf("0 窗口应返回 0，实得 %d", got)
	}

	s, _ := newUsageEnv(t, t.TempDir())
	base := []string{"read_file", "search"}
	ac := &sessiondata.AgentContext{Def: sessiondata.AgentDef{Tools: base}}

	noGoal := s.effectiveAgentTools(ac)
	if !slices.Equal(noGoal, base) {
		t.Fatalf("未开启 goal 时不应增补工具: %v", noGoal)
	}

	if _, err := s.StartGoal("测试动态工具放行"); err != nil {
		t.Fatal(err)
	}
	withGoal := s.effectiveAgentTools(ac)
	if !slices.Contains(withGoal, tools.GoalToolName) || !slices.Contains(withGoal, tools.SessionFactToolName) {
		t.Fatalf("active goal 下应放行 goal 与 session_fact: %v", withGoal)
	}
	if slices.Contains(base, tools.GoalToolName) {
		t.Fatal("effectiveAgentTools 不得原地修改输入切片")
	}
}
