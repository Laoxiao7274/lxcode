// 落库与附着：历史追加、会话行确保、工作目录解析、按 id 精确附着。
// 存储细节关在这里，Session 的其余部分只见 Persistence 接口。

package agent

import (
	"errors"
	"fmt"
	"log"

	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/project"
	"github.com/moyunteng/lxcode/internal/sessiondata"
)

// checkpointIndexes 标出历史里的压缩检查点下标（前端渲染成「已压缩历史」块）。
// 按内容标记识别：历史就是普通 llm.Message，没有类型字段可依赖。
func checkpointIndexes(msgs []llm.Message) []int {
	var out []int
	for i, m := range msgs {
		if isCheckpointContent(m.Content) {
			out = append(out, i)
		}
	}
	return out
}

// 返回 store 分配的序号（0 = 没落库：纯内存模式/落盘失败）。**必须回传**：
// append 是值传递，调用方手里的 llm.Message 副本不会被写上 Seq——而文件快照的
// 锚点（docs/session-tree.md §C.2）就是这条 assistant 消息的 seq，拿不到就不抓
// （诚实降级：这一轮的改动回滚不了）。
// append 是**所有历史写收敛点**（内存 + 落库 + 派生缓存失效）。窗口态守卫：
// windowed=true 时内存里只有尾部窗口，此刻写历史 = 撕裂内存与库的一致性
//（窗口里新消息接在窗口首条之前的历史后面「看不见」，库却是全量——回放与
// 内存分叉）。合法入口（Send/Rewind/SetLeaf/Compact）都在动历史前先
// ensureFullHistory（fail-closed，补载失败即拒绝动作）；守卫只在「新增入口
// 忘了补载」或「补载失败仍继续」的 bug 场景触发——从静默撕裂变成当轮显式报错。
//
// 错误经 panic 出（append 的签名是 int64，调用方分布在工具循环热路径上，
// 逐点改签名要动十几处且每处都得补错误处理；窗口态 append 一定是不变量
// 违反 = 编程错误，不是可恢复的业务失败——与 session.go switchGuardLocked
// 的 panic 先例同款判定）。
func (s *Session) append(m llm.Message) int64 {
	s.mu.Lock()
	if s.windowed {
		s.mu.Unlock()
		panic(fmt.Sprintf("窗口态会话 %q 不允许 append（需先 ensureFullHistory 补载全量历史）", s.id))
	}
	// 序号归 store：先落盘拿到号再入内存历史，两边同号（前端按 seq 撤回时
	// 内存与库必须指向同一条消息）
	m.Seq = s.persistLocked(m)
	s.history = append(s.history, m)
	// 历史变了：派生值缓存失效（history_cache.go——historyTokens/配对切点/
	// History 副本都建立在这条消息序列上）
	s.bumpHistoryLocked()
	seq := m.Seq
	s.mu.Unlock()
	return seq
}

// persistLocked 落盘并返回 store 分配的序号（调用方持锁；store 挂了才做，
// 失败只记日志不回滚内存——内存才是运行真源，磁盘落后最多丢"最后几条"，
// 比让整轮对话因 IO 抖动失败好）。
//
// 返回 0 = 没有存储或落盘失败：那条消息在内存里没有序号，前端拿不到撤回锚点
// （它本来就没进库，撤回它也删不掉库里的东西——不编一个假号是唯一诚实的做法）。
func (s *Session) persistLocked(m llm.Message) int64 {
	if s.st == nil {
		return 0
	}
	if s.ensureSessionLocked() != nil {
		return 0
	}
	seq, err := s.st.AppendMsg(s.id, m)
	if err != nil {
		log.Printf("会话落盘失败（继续运行）: %v", err)
		return 0
	}
	// 首条消息（历史此刻仍为空——本条即将成为第一条）落库成功 → 发
	// SessionStartedEvent：侧栏「发消息 → 新对话出现」的信号。此前该事件只在
	// ensureSessionLocked 的懒建路径可达，而 session.new 预建行（s.id 已有值）
	// 的场景永远不发——空会话经 store.List 过滤不进侧栏，用户发完首条消息它
	// 却不出现。只有「从空到有第一条」发一次（历史非空的追加不触发）；emit 与
	// ensureSessionLocked 的同款先例一样在持锁下调用（回调只读字段/广播，不回抢
	// 本会话锁）。子会话的该事件被 childEmitter 过滤（子会话不进侧栏，dispatch.go）。
	if len(s.history) == 0 {
		s.emit(SessionStartedEvent{ID: s.id})
	}
	return seq
}

// ensureSessionLocked 懒创建当前会话行（首条消息才建，避免空会话记录）。调用方持锁。
func (s *Session) ensureSessionLocked() error {
	if s.id != "" || s.st == nil {
		return nil
	}
	id, err := s.st.Create()
	if err != nil {
		return err
	}
	s.id = id
	// 归属项目落库（session.new 时预约的）
	if s.pendingWorkspace != "" {
		if err := s.st.SessionWorkspace(id, s.pendingWorkspace); err != nil {
			log.Printf("会话归属落库失败（继续运行）: %v", err)
		}
		s.pendingWorkspace = ""
	}
	// 首条消息的 SessionStartedEvent 由 persistLocked 在落库成功后统一发
	//（历史为空 + 落库成功——预建行与懒建两条路径同款判定，恰好一次）。
	return nil
}

// resolveWorkspaceDir 区分未分组与失效项目：只有未分组才允许默认目录。
func resolveWorkspaceDir(st Persistence, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if st == nil {
		return "", errors.New("未启用项目存储")
	}
	meta, found, err := st.ProjectByID(id)
	if err != nil {
		return "", fmt.Errorf("查询项目 %s: %w", id, err)
	}
	if !found {
		return "", fmt.Errorf("项目 %s 不存在", id)
	}
	return project.ValidateDirectory(meta.Path)
}

// persistApproval 把审批档落库（调用方**不持锁**）。与 persistContextUsage 同一条
// 模式：Persistence 是最小契约（agent 不见 SQL），失败只记日志——内存才是运行
// 真源，落库失败不该让改档本身失败（最坏情况是重启后回落默认档）。
func persistApproval(st Persistence, id, approval string) {
	if st == nil || id == "" {
		return
	}
	if err := st.SaveApproval(id, approval); err != nil {
		log.Printf("审批档落库失败（继续运行）: %v", err)
	}
}

// persistSessionModel 把会话选中的模型落库（调用方**不持锁**）。与 persistApproval
// 同一条模式：Persistence 是最小契约（agent 不见 SQL），失败只记日志——内存才是
// 运行真源，最坏情况是重启后回落 Agent 绑定/default 角色。
func persistSessionModel(st Persistence, id, model string) {
	if st == nil || id == "" {
		return
	}
	if err := st.SaveSessionModel(id, model); err != nil {
		log.Printf("会话模型落库失败（继续运行）: %v", err)
	}
}

func persistEffort(st Persistence, id, effort string) {
	if st == nil || id == "" {
		return
	}
	ep, ok := st.(EffortPersistence)
	if !ok {
		return
	}
	if err := ep.SaveEffort(id, effort); err != nil {
		log.Printf("会话推理强度落库失败（继续运行）: %v", err)
	}
}

// EnablePersistence 挂载磁盘存储并恢复最近会话（启动时调用）。
// 库里没有任何会话时保持空历史（全新开始）。幂等：重复调用是 no-op。
//
// 锁纪律：读库与"算占用"都在**锁外**做，只有提交那一刻持 s.mu——占用恢复要解析
// 模型窗口（读注册表），与注册表热加载的写锁交叉持有是自找麻烦（ModelID 同一条）。
func (s *Session) EnablePersistence(st Persistence) error {
	s.mu.Lock()
	if s.st != nil {
		s.mu.Unlock()
		return nil
	}
	if st == nil {
		s.mu.Unlock()
		return errors.New("持久化实现为空")
	}
	if err := s.switchGuardLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	agentID := s.agentID
	s.mu.Unlock()

	id, msgs, err := st.Latest()
	if err != nil {
		return err
	}
	var dir, ws string
	if id != "" {
		var err error
		ws, err = st.WorkspaceOf(id)
		if err != nil {
			return err
		}
		dir, err = resolveWorkspaceDir(st, ws)
		if err != nil {
			return err
		}
	}
	usage := s.restoredUsage(st, id, agentID, msgs)
	approval := restoredApproval(st, id)
	model := restoredSessionModel(st, id)
	effort := restoredEffort(st, id)
	goal := restoredGoal(st, id)

	// 全部读取和校验成功后才提交，失败可修复存储后重试。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st != nil {
		return nil // 期间已被挂载（并发调用）：幂等
	}
	prevID := s.id
	s.st, s.id, s.history, s.workDir = st, id, msgs, dir
	s.windowed = false // 全量装载：窗口态结束（windowed.go）
	s.workspace = ws
	s.todos, s.pendingWorkspace = restoredTodos(st, id), ""
	s.goal = goal
	s.resetSessionStateLocked(prevID != "" && prevID != id)
	s.context = usage
	s.approval = approval
	s.model = model
	s.effort = effort
	s.bumpHistoryLocked() // 装载了新历史：派生值缓存失效（history_cache.go）
	return nil
}

// AttachTo 把会话挂到指定存储与**既有会话 id**（子会话创建/续跑用）。
// 与 EnablePersistence 的区别：那个走"恢复最近会话"的路径（Latest），这个按 id
// 精确附着——派发开的子会话刚建好行（历史为空）或要续跑（历史在库里）。
// 校验全部成功后才提交，失败保留原状态。
func (s *Session) AttachTo(st Persistence, id string) error {
	if st == nil {
		return errors.New("持久化实现为空")
	}
	if id == "" {
		return errors.New("会话 id 不能为空")
	}
	msgs, err := st.Load(id) // 会话不存在时报错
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
	s.mu.Lock()
	agentID := s.agentID // 窗口按归属 Agent 的模型解析（子会话可以绑自己的模型）
	s.mu.Unlock()
	usage := s.restoredUsage(st, id, agentID, msgs)
	approval := restoredApproval(st, id)
	model := restoredSessionModel(st, id)
	effort := restoredEffort(st, id)
	goal := restoredGoal(st, id)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return fmt.Errorf("%w（不能附着到别的会话）", ErrBusy)
	}
	prevID := s.id
	s.st, s.id, s.history, s.workDir = st, id, msgs, dir
	s.windowed = false // 全量装载：窗口态结束（windowed.go）
	s.workspace = ws
	s.todos, s.pendingWorkspace = restoredTodos(st, id), ""
	s.goal = goal
	s.resetSessionStateLocked(prevID != "" && prevID != id)
	s.context = usage
	s.approval = approval
	s.model = model
	s.effort = effort
	s.bumpHistoryLocked() // 装载了新历史：派生值缓存失效（history_cache.go）
	return nil
}

// restoredApproval 读回会话落库的审批档（**调用方不持锁**——读库不该占会话锁）。
// 空列 = 没落过（老会话/从没改过档）→ 返回空串，读侧回落 behavior 默认档；
// 读失败也返回空串（fail-open：审批档是会话偏好，不是业务不变量，读不到不能让
// 附着失败）。
func restoredApproval(st Persistence, id string) string {
	if st == nil || id == "" {
		return ""
	}
	mode, err := st.ApprovalOf(id)
	if err != nil {
		log.Printf("读审批档失败（回落默认档）: %v", err)
		return ""
	}
	return mode
}

// restoredSessionModel 读回会话落库的模型选择（**调用方不持锁**——读库不该占会话锁）。
// 空串 = 没选过（老会话/从没切过模型）→ 解析时回落 Agent 绑定与 default 角色；
// 读失败也返回空串（fail-open：模型选择是会话偏好，读不到不能让附着失败）。
func restoredSessionModel(st Persistence, id string) string {
	if st == nil || id == "" {
		return ""
	}
	m, err := st.SessionModelOf(id)
	if err != nil {
		log.Printf("读会话模型失败（回落默认）: %v", err)
		return ""
	}
	return m
}

// restoredEffort 读回会话落库的推理强度（空串 = 未显式设置，读侧回落 medium）。
func restoredEffort(st Persistence, id string) string {
	if st == nil || id == "" {
		return ""
	}
	ep, ok := st.(EffortPersistence)
	if !ok {
		return ""
	}
	e, err := ep.EffortOf(id)
	if err != nil {
		log.Printf("读会话推理强度失败（回落默认）: %v", err)
		return ""
	}
	return e
}

// restoredTodos 读回会话落库的任务清单快照（**调用方不持锁**）。ok=false（老会话/
// 从没建过清单）与读失败都返回 nil（fail-open：清单是会话状态，读不到不能让附着
// 失败——最坏情况是这一轮的快照注入没有事实可注入）。
func restoredTodos(st Persistence, id string) []sessiondata.TodoItem {
	if st == nil || id == "" {
		return nil
	}
	items, _, err := st.TodosOf(id)
	if err != nil {
		log.Printf("读任务清单失败（按无清单处理）: %v", err)
		return nil
	}
	return items
}

// restoredGoal 读回会话落库的长任务目标状态（未开启或失败按 nil 处理，fail-open）。
func restoredGoal(st Persistence, id string) *sessiondata.SessionGoal {
	if st == nil || id == "" {
		return nil
	}
	gp, ok := st.(GoalPersistence)
	if !ok {
		return nil
	}
	g, err := gp.GoalOf(id)
	if err != nil {
		log.Printf("读目标状态失败（按未开启处理）: %v", err)
		return nil
	}
	return g
}

// restoredUsage 决定附着一条会话之后内存里的占用测量（**调用方不持锁**——它要读库、
// 还要解析模型窗口，两件都不该占着会话锁）。三条路，按权威性从高到低：
//
//  1. 库里有落库的测量（重启前最后一轮主轮的值）→ 原样用，**包括窗口与 Estimated**。
//     原样用的理由：chat.done 的实时值与 chat.history 的回放值必须是同一份数字
//     （本仓库为"两条路径分叉"吃过三次亏），在这里按当前模型重算窗口就会分叉。
//  2. 库里没有（老会话/从没跑过主轮）→ 按**已加载的历史**重算一次估算，并照实标注
//     Estimated=true。复用 estimateContextUsage 同一份实现——估算绝不写第二份。
//  3. 两者都没有（空历史）→ 零值（Used=0）→ wire 上整键缺席，前端显示中性态。
//     不编数：空会话显示 0% 比显示「—」更坏（用户会以为"上下文是空的"）。
//
// 为什么要有第 2 条：用户实测「查看会话，他的上下文信息怎么是空的」——那条会话其实
// 有很长的历史，它的占用是**已知事实**（历史就在库里），不该因为后端重启就变成未知。
func (s *Session) restoredUsage(st Persistence, id, agentID string, msgs []llm.Message) ContextUsage {
	if st != nil && id != "" {
		if u, ok, err := st.ContextUsageOf(id); err != nil {
			log.Printf("读上下文占用失败（回落估算）: %v", err)
		} else if ok {
			return u
		}
	}
	// 空历史 = 两个来源都没有：返回**零值**（wire 上整键缺席、前端中性态），不编数。
	// 注意不能直接拿 estimateContextUsage 的结果：它对空历史也会给出 System=blockOverhead
	// 那 4 个 token 的"结构开销"——那是个估算器的内部常量，不是这条会话的占用事实。
	if len(msgs) == 0 {
		return ContextUsage{}
	}
	u := estimateContextUsage("", nil, msgs)
	u.Window = s.contextWindowFor(agentID)
	return u
}

// contextWindowFor 解析该 Agent 当前模型的上下文窗口（0 = 未知/未配置）。
// 解析失败不打断附着：窗口只是占比的分母，缺了就是"算不出占比"（前端中性态），
// **绝不编一个上限**。
func (s *Session) contextWindowFor(agentID string) int {
	if s.reg == nil {
		return 0 // 无注册表的调用方（纯内存模式/单测）
	}
	ac, err := s.resolveAgent(agentID)
	if err != nil {
		return 0
	}
	m, err := s.modelFor(ac)
	if err != nil {
		return 0
	}
	return m.ContextWindow
}
