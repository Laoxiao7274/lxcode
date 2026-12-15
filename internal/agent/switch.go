// 会话切换（/new、/resume）：切之前必须空闲、没有挂起确认——
// 否则用户的裁决会落到另一个会话上。

package agent

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// resetSessionStateLocked 统一清理会跨会话泄漏的内存瞬时状态（调用方须持 s.mu）。
// clearPreAttach 为真时同时清掉附着前由调用方装配的会话专属字段（worktree/teamBus/
// ownedPaths/agentID 等）；全新构造 Session 首次 AttachTo/AttachToWindowed 时传
// false，保留调用方提前置位的 agentID/worktree/teamBus。
func (s *Session) resetSessionStateLocked(clearPreAttach bool) {
	s.readState = tools.NewReadState()
	s.sessionRepeat = newSessionRepeatGuard()
	s.turnCounters = newTurnCounters()
	s.notices = nil
	s.passiveNotices = nil
	s.activatedTools = nil
	s.cachedMemoryPrompt = ""
	s.cachedMemoryLoaded = false
	s.memFacts = nil
	s.lastInjectedFacts = ""
	s.lastInjectedTodo = ""
	s.lastInjectedGoal = ""
	s.goalResetHandoff = ""
	s.titled = false
	if clearPreAttach {
		s.agentID = ""
		s.teamBus = nil
		s.factStoreOverride = nil
		s.ownedPaths = nil
		s.worktreeBranch = ""
		s.worktreeBase = ""
		s.worktreeNoGit = false
	}
}

// SwitchNew 结束当前会话（记录保留，可后续 resume），从空历史开始。
// 生成中/有挂起确认时拒绝——切换会撕裂运行中的工具循环。
func (s *Session) SwitchNew(workspace string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.switchGuardLocked(); err != nil {
		return "", err
	}
	dir, err := resolveWorkspaceDir(s.st, workspace)
	if err != nil {
		return "", err
	}
	// 历史、todo 和项目归属必须在同一锁内提交，Send 不能插入两步之间。
	s.id, s.history, s.todos = "", nil, nil
	s.windowed = false
	s.bumpHistoryLocked() // 切到新会话（历史清空）：派生值缓存失效（history_cache.go）
	s.pendingWorkspace, s.workDir, s.workspace = workspace, dir, workspace
	s.context = ContextUsage{} // 新会话：占用清零（下一轮重新测量）
	s.model = ""
	s.approval = ""
	s.effort = ""
	s.goal = nil
	s.resetSessionStateLocked(true)
	return "", nil
}

// SwitchTo 恢复指定会话：加载其历史并继续追加。当前会话记录保留。
//
// 锁纪律：读库与"算占用"在锁外做，只有提交那一刻持 s.mu（占用恢复要解析模型窗口，
// 读注册表——见 EnablePersistence 的同一条理由）。
func (s *Session) SwitchTo(id string) error {
	s.mu.Lock()
	if s.st == nil {
		s.mu.Unlock()
		return errors.New("未启用会话存储")
	}
	if err := s.switchGuardLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	st := s.st
	s.mu.Unlock()

	msgs, err := st.Load(id)
	if err != nil {
		return err
	}
	ws, err := st.WorkspaceOf(id)
	if err != nil {
		return err
	}
	dir, err := resolveWorkspaceDir(st, ws)
	if err != nil {
		return err
	}
	// 占用恢复成**这条会话自己的**测量（库里落的真实值优先；老会话回落估算）。
	// 这与"切会话清零"不矛盾：清零针对的是**不许沿用上一条会话的数字**，而这里填的是
	// 这条会话自己的事实——不填的话用户 resume 一条长会话会看到空的指示器（用户实测
	// 报的就是这个现象）。
	usage := s.restoredUsage(st, id, "", msgs)
	approval := restoredApproval(st, id)
	todos := restoredTodos(st, id)
	selectedModel := restoredSessionModel(st, id)
	effort := restoredEffort(st, id)
	goal := restoredGoal(st, id)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return fmt.Errorf("%w（不能切到别的会话）", ErrBusy)
	}
	s.id, s.history, s.workDir = id, msgs, dir
	s.windowed = false    // 全量装载：窗口态结束（windowed.go）
	s.bumpHistoryLocked() // 装载了另一条会话的历史：派生值缓存失效（history_cache.go）
	s.workspace = ws
	s.todos, s.pendingWorkspace = todos, ""
	s.goal = goal
	s.model = selectedModel
	s.effort = effort
	s.context = usage
	// 审批档同理是**这条会话自己的**落库值（空列 = 空——回落默认档是读侧语义，
	// 不能沿用上一条会话的档位，那是串台）。
	s.approval = approval
	s.resetSessionStateLocked(true)
	return nil
}

// SessionList 列出全部持久会话（无存储模式返回空）。
func (s *Session) SessionList() []sessiondata.SessionMeta {
	if s.st == nil {
		return nil
	}
	metas, err := s.st.List()
	if err != nil {
		log.Printf("列出会话失败: %v", err)
		return nil
	}
	return metas
}

// AttachSessionSearch 把会话搜索接进工具注册表（EnablePersistence 后调用）：
// JSONL 格式归 store 包所有，工具层只拿函数——格式单源不漂移。
func (s *Session) AttachSessionSearch() {
	s.tools.SetSessionSearch(func(ctx context.Context, q sessiondata.SearchQuery) (string, error) {
		if s.st == nil {
			return "", errors.New("会话存储未启用，无法搜索历史")
		}
		hits, total, timedOut, err := s.st.Search(q)
		if err != nil {
			return "", err
		}
		// 范围说明（限定当前项目时）由工具层经 ctx 传来——非全库扫描要在
		// 结果头部注明，模型才知道看到的是子集。
		return sessiondata.FormatSearchHits(hits, total, timedOut, tools.SearchScope(ctx)), nil
	})
}

// switchGuardLocked 是切换会话的前置检查（调用方持锁）：
// busy → ErrBusy；挂起确认 → ErrPendingConfirm。
func (s *Session) switchGuardLocked() error {
	if s.busy {
		return fmt.Errorf("%w（先取消当前生成）", ErrBusy)
	}
	if s.pending != nil {
		return ErrPendingConfirm
	}
	return nil
}
