// typed 内核事件 → session-scoped 协议事件：事件归属（子会话带 dispatch_id）
// 与协议载荷转换都关在这里。
package server

import (
	"log"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/store"
)

func (s *Server) emitEvent(sessionID string, ev agent.Event) {
	s.emitEventForSpace(sessionID, s.isAssistantSession(sessionID), ev)
}

func (s *Server) emitEventForSpace(sessionID string, isAssistant bool, ev agent.Event) {
	if isAssistant && sessionID != "" {
		s.notifyAssistantTaps(sessionID, ev)
	}
	// 事件域映射（助手模式 P0）：助手域会话的事件换 assistant.* 前缀广播
	//（payload 不变——前端一份归约两域共用）。由运行时构造期直接固化域标记，
	// 热路径（50–200/s DeltaEvent）零锁、零 SQLite 查询。
	emit := func(method string, params any) {
		if isAssistant {
			method = assistantEventName(method)
		}
		if s.eventLog != nil && sessionID != "" {
			if _, stamped := s.eventLog.record(sessionID, method, params); len(stamped) > 0 {
				// DeltaParams 保持类型化传入 s.broadcast 以保留服务端 delta 合帧缓冲，
				// 非 delta 屏障事件则直接下发带 event_seq 的载荷推进客户端游标。
				if _, isDelta := params.(protocol.DeltaParams); isDelta && isDeltaMethod(method) {
					s.broadcast(method, params)
					return
				}
				s.broadcast(method, stamped)
				return
			}
		}
		s.broadcast(method, params)
	}
	switch e := ev.(type) {
	case agent.UserMsgEvent:
		emit(protocol.EventUserMsg, protocol.UserMessageParams{SessionID: sessionID, Message: e.Message, DispatchID: e.DispatchID})
	case agent.DeltaEvent:
		emit(protocol.EventDelta, protocol.DeltaParams{SessionID: sessionID, Kind: e.Kind, Text: e.Text, DispatchID: e.DispatchID})
	case agent.ToolCallEvent:
		emit(protocol.EventToolCall, protocol.ToolCallParams{
			SessionID: sessionID, ID: e.ID, Name: e.Name, Arguments: e.Arguments, DispatchID: e.DispatchID,
		})
	case agent.ToolResultEvent:
		emit(protocol.EventToolRslt, protocol.ToolResultParams{
			SessionID: sessionID, ID: e.ID, Name: e.Name, Content: e.Content, IsError: e.IsError, DispatchID: e.DispatchID,
			// share_file 共享的附件元数据（share_file 的结果消息上同一份）：
			// 前端实时路径据此渲染附件卡，与 chat.history 回放同一形状。
			Attachments: e.Attachments,
		})
	case agent.ConfirmRequestEvent:
		emit(protocol.EventConfirm, toProtocolConfirm(sessionID, e.Request))
	case agent.BusyEvent:
		// DispatchID 非空 = 子会话的忙闲（带归属上抛——前端投进子会话自己的
		// state，主时间线侧过滤）。主会话的 busy 载荷与原先逐字节一致。
		emit(protocol.EventBusy, protocol.BusyParams{SessionID: sessionID, Busy: e.Busy, DispatchID: e.DispatchID})
	case agent.TurnDoneEvent:
		params := protocol.DoneParams{
			SessionID: sessionID, Message: e.Message, UsageTokens: e.UsageTokens, FinishReason: e.FinishReason,
			DispatchID: e.DispatchID, Context: toProtocolContext(e.Context),
			// 计时/模型从**同一条消息**取（不另算一遍）：chat.done 的这三个值必须与
			// 随后 chat.history 回放出来的一模一样——两条路径各算一遍就会分叉
			// （AGENTS.md §2.2 的教训）。零值原样带出去，wire 上整键缺席。
			FirstTokenMs: e.Message.FirstTokenMs, DurationMs: e.Message.DurationMs, Model: e.Message.Model,
			Effort: e.Message.Effort,
		}
		// 会话统计按**本事件的 session_id** 折叠（主轮 = 主会话的，子轮 = 子会话自己的）：
		// 子会话是一个独立会话，它的统计挂在它自己的 id 上（AGENTS.md §2.3），
		// 所以子轮的 done 也要带——不带的话子会话页的「会话消耗」永远是空的
		//（2026-09-30 用户报「子Agent的会话里…会话信息这些展示没有」）。
		// 主会话的时间线不会被它碰到：前端按 session_id 路由（子事件另带 dispatch_id，
		// 进的是卡与子会话自己的 state）。
		// 子轮（e.DispatchID != ""）的 sessionID 是父会话 id（经 childEmitter 上抛），
		// 不能把父会话的累计统计挂到子轮 done 上（否则子会话视图会串显父会话消耗）；
		// 子会话自己的统计由独立会话通道（DispatchID == ""）及 chat.history 提供。
		if e.DispatchID == "" {
			params.Stats = s.sessionStatsOf(sessionID)
		}
		// 轮结束**不再**自动提交检查点（2026-10 用户拍板移除，回滚方案后期
		// 重新设计）：改动留在工作区，等用户显式要求时由 workspace_sync 提交。
		emit(protocol.EventDone, params)
	case agent.TurnErrorEvent:
		emit(protocol.EventError, protocol.ErrorParams{
			SessionID: sessionID, Message: e.Message, Aborted: e.Aborted, Partial: e.Partial,
			Force: e.Force,
		})
	case agent.DispatchStartEvent:
		emit(protocol.EventDispatchStart, protocol.DispatchStartParams{
			OwnerSessionID: sessionID, DispatchID: e.DispatchID, SessionID: e.SessionID,
			AgentID: e.AgentID, AgentName: e.AgentName, AgentColor: e.AgentColor, Task: e.Task,
			Todos: e.Todos, ProjectName: e.ProjectName,
		})
	case agent.DispatchEndEvent:
		emit(protocol.EventDispatchEnd, protocol.DispatchEndParams{
			OwnerSessionID: sessionID, DispatchID: e.DispatchID, SessionID: e.SessionID,
			Result: e.Result, IsError: e.IsError, UsageTokens: e.UsageTokens,
			FinalTodos: e.FinalTodos,
		})
	case agent.CompactedEvent:
		// 压缩改写了历史形状：占用由 runCompaction 重算并落库（compaction.go），
		// 这里读**会话的展示值**（ProjectedContextUsage——与 chat.done 的 context
		// 同一来源）随事件带出去，客户端的指示器立刻对上，不必等重拉历史。
		// DispatchID 非空 = 子会话自己的压缩：emitEvent 收到的 sessionID 是**父
		// 会话**（childEmitter 经父的 emitter 上抛），父的占用不能盖在子的压缩
		// 上——子会话视图重开时由它自己的 chat.history 带回。整键缺席。
		// toProtocolContext 在未知（Used <= 0）时返回 nil → 整键缺席。
		var ctx *protocol.ContextUsage
		if e.DispatchID == "" {
			ctx = toProtocolContext(s.sessionContext(sessionID))
		}
		emit(protocol.EventCompacted, protocol.CompactedParams{
			SessionID: sessionID, Before: e.Result.Before, After: e.Result.After, Shadowed: e.Result.Shadowed,
			Summary: e.Result.Summary, Manual: e.Manual, DispatchID: e.DispatchID,
			Reason: e.Reason, Failed: e.Failed, Context: ctx,
		})
	case agent.CompactingEvent:
		// 压缩开始/结束信号（compacting true/false）：多客户端同步——观察端
		//（另一窗口/刷新后的客户端）也把该会话的提交入队。DispatchID 非空 =
		// 子会话自己的压缩（照 CompactedEvent 分支模式，带归属上 wire）。
		emit(protocol.EventCompacting, protocol.CompactingParams{
			SessionID: sessionID, Compacting: e.Compacting, DispatchID: e.DispatchID,
		})
	case agent.LeafChangedEvent:
		// 叶指针变更（rewind 与 setLeaf 都发）：所有客户端在同一时刻对齐。
		// setLeaf **只**发这个事件（老客户端忽略未知事件）——因为它没有删除，
		// 老客户端若按 chat.rewound 截断时间线，切到另一条分支时那个截断是错的。
		emit(protocol.EventLeafChanged, protocol.ChatLeafChangedParams{
			SessionID: sessionID, LeafSeq: e.LeafSeq, PrevLeafSeq: e.PrevLeafSeq,
			Removed: e.Removed,
			// toProtocolContext 在未知（Used <= 0）时返回 nil → 整键缺席
			Context: toProtocolContext(e.Context),
		})
	case agent.RewoundEvent:
		// 撤回后前端据此截断时间线（seq 之前的保留、之后的丢弃），不必重拉历史
		emit(protocol.EventRewound, protocol.ChatRewoundParams{
			SessionID: sessionID, Seq: e.Seq, Removed: e.Removed, LeafSeq: e.LeafSeq,
			// toProtocolContext 在未知（Used <= 0）时返回 nil → 整键缺席
			Context: toProtocolContext(e.Context),
			// 统计也重算：撤回真删了行，步数/token 跟着变小才对（压缩不删行，
			// 所以压缩不发统计——整段日志折叠出来的数字本来就不变）
			Stats: s.sessionStatsOf(sessionID),
		})
	case agent.ClearedEvent:
		s.bumpSessionSegmentEpoch(sessionID)
		emit(protocol.EventCleared, protocol.ChatClearedParams{
			SessionID: sessionID,
			BreakSeq:  e.BreakSeq,
			Handoff:   e.Handoff,
			Segments:  s.segmentsOf(sessionID),
			Context:   toProtocolContext(e.Context),
		})
	case agent.GoalUpdatedEvent:
		emit(protocol.EventGoalUpdated, protocol.GoalUpdatedParams{
			SessionID: sessionID,
			Goal:      e.Goal,
		})
	case agent.TodoUpdatedEvent:
		emit(protocol.EventTodo, protocol.TodoUpdatedParams{SessionID: sessionID, Items: e.Items, DispatchID: e.DispatchID})
	case agent.FilesChangedEvent:
		params := protocol.FilesChangedParams{SessionID: sessionID, Files: make([]protocol.FileChangeParams, len(e.Files))}
		for i, f := range e.Files {
			params.Files[i] = protocol.FileChangeParams{Path: f.Path, Added: f.Added, Deleted: f.Deleted, Diff: f.Diff}
		}
		emit(protocol.EventFiles, params)
	case agent.SessionStartedEvent:
		// 首条消息懒建时刷新列表；这不是服务端的全局焦点变更。
		s.broadcastSessionChanged(e.ID, "started")
	case agent.TitleRenamedEvent:
		// AI 自动命名完成（B1）：标题已落库——广播 renamed 让侧栏刷新。
		s.broadcastSessionChanged(e.ID, "renamed")
	}
}

// assistantEventName 把主域事件名映射成助手域（助手模式 P0，只对助手域会话
// 调用）：chat.* → assistant.*（逐事件对齐 protocol/assistant.go 的常量表）；
// todo.updated → assistant.todoUpdated、files.changed → assistant.filesChanged。
// 全局事件（session.changed / agent.changed 等）原样返回——两域共用一份广播，
// 前端按事件名前缀路由会话时间线，全局刷新事件不需要域。
func assistantEventName(method string) string {
	switch method {
	case protocol.EventUserMsg:
		return protocol.EventAssistantUserMsg
	case protocol.EventDelta:
		return protocol.EventAssistantDelta
	case protocol.EventToolCall:
		return protocol.EventAssistantToolCall
	case protocol.EventToolRslt:
		return protocol.EventAssistantToolRslt
	case protocol.EventConfirm:
		return protocol.EventAssistantConfirm
	case protocol.EventDone:
		return protocol.EventAssistantDone
	case protocol.EventError:
		return protocol.EventAssistantError
	case protocol.EventBusy:
		return protocol.EventAssistantBusy
	case protocol.EventDispatchStart:
		return protocol.EventAssistantDispatchStart
	case protocol.EventDispatchEnd:
		return protocol.EventAssistantDispatchEnd
	case protocol.EventCompacted:
		return protocol.EventAssistantCompacted
	case protocol.EventCleared:
		return protocol.EventAssistantCleared
	case protocol.EventGoalUpdated:
		return protocol.EventAssistantGoalUpdated
	case protocol.EventCompacting:
		return protocol.EventAssistantCompacting
	case protocol.EventTodo:
		return protocol.EventAssistantTodo
	case protocol.EventFiles:
		return protocol.EventAssistantFilesChanged
	case protocol.EventApproval:
		return protocol.EventAssistantApprovalChanged
	case protocol.EventModelChanged:
		return protocol.EventAssistantModelChanged
	case protocol.EventEffortChanged:
		return protocol.EventAssistantEffortChanged
	}
	return method
}

func toProtocolContext(u agent.ContextUsage) *protocol.ContextUsage {
	if u.Used <= 0 {
		return nil
	}
	return &protocol.ContextUsage{
		Used: u.Used, Window: u.Window, System: u.System, Tools: u.Tools,
		ToolResults: u.ToolResults, Messages: u.Messages, Reasoning: u.Reasoning,
		// 估算位跟着走：它是 UI 区分「真实用量」与「估算」的唯一依据，掉在这一层
		// 就等于前端把估算当真实用量展示
		Estimated: u.Estimated,
	}
}

// sessionContext 取**已注册运行时**的上下文占用（展示值，见 ProjectedContextUsage）。
//
// 只查缓存、**不建**：emitEvent 是事件热路径，压缩/占用这类展示信息不该顺手触发
// 一次全量历史加载（大会话是几十毫秒到秒级）。运行时不在（会话已被逐出 / 压缩
// 由别的客户端对一条未加载的会话发起）→ 返回零值 → toProtocolContext 给 nil，
// wire 整键缺席——客户端显示中性态，不编数。
func (s *Server) sessionContext(sessionID string) agent.ContextUsage {
	s.sessionsMu.RLock()
	sess := s.sessions[sessionID]
	if sess == nil {
		sess = s.assistantSessions[sessionID]
	}
	s.sessionsMu.RUnlock()
	if sess == nil {
		return agent.ContextUsage{}
	}
	return sess.ProjectedContextUsage()
}

// sessionStatsOf 取一条会话的整段统计（读库折叠，见 store.SessionStatsOf）。
//
// 三条纪律：
//   - **读不到就是 nil**（没有存储 / 会话行还没建 / 查询失败）：wire 上整键缺席，
//     前端不渲染统计胶囊。失败只记日志——统计是展示信息，不该让一轮对话失败；
//   - **零值也是 nil**（还没有任何一步）：发一排 0 等于告诉用户"跑了 0 轮"，
//     那是编出来的假事实；
//   - 折叠的是**整段日志**（含被压缩影子掉的消息），所以压缩不改变它。
func (s *Server) sessionStatsOf(sessionID string) *protocol.SessionStats {
	if s.st == nil || sessionID == "" {
		return nil
	}
	st, err := s.st.SessionStatsOf(sessionID)
	if err != nil {
		log.Printf("读会话统计失败（本轮不带统计）: %v", err)
		return nil
	}
	if st.Empty() {
		return nil
	}
	return &protocol.SessionStats{
		Turns: st.Turns, Steps: st.Steps, LLMMs: st.LLMMs, ToolMs: st.ToolMs,
		TTFTMs: st.TTFTMs, TTFTSteps: st.TTFTSteps,
		DecodeMs: st.DecodeMs, DecodeTokens: st.DecodeTokens,
		InputTokens: st.InputTokens, CacheReadTokens: st.CacheReadTokens,
		CacheWriteTokens: st.CacheWriteTokens, OutputTokens: st.OutputTokens,
		LegacyTokens: st.LegacyTokens,
	}
}

func toProtocolConfirm(sessionID string, r *agent.ConfirmRequest) *protocol.ConfirmRequest {
	if r == nil {
		return nil
	}
	return &protocol.ConfirmRequest{
		SessionID: sessionID, ID: r.ID, Name: r.Name, Arguments: r.Arguments, Prompt: r.Prompt,
		DispatchID: r.DispatchID,
		// ask 提问的形态与预设选项透传（空值零序列化——确认语义的 wire 不变）
		Kind: r.Kind, Options: r.Options,
	}
}

func toProtocolSessionList(metas []store.SessionMeta) []protocol.SessionMeta {
	out := make([]protocol.SessionMeta, len(metas))
	for i, m := range metas {
		out[i] = protocol.SessionMeta{
			ID: m.ID, Title: m.Title, UpdatedAt: m.UpdatedAt,
			Messages: m.Messages, Archived: m.Archived, Workspace: m.Workspace,
		}
	}
	return out
}

// busySessions 返回**此刻**在生成的顶层会话 id 快照（运行时缓存里 Busy()==true 的）。
// 消费方：hello 快照（BusySessions）与 session.list 的 running 位——两者的语义
// 必须同源（同一份判定），否则同一时刻两处报的运行状态会分叉。
// 注意：只扫两域的运行时缓存（s.sessions + assistantSessions，同锁并扫——
// 2026-12 安卓重连恢复链补的盲区：断线期间助手域 assistant.* 事件一次性丢失，
// 客户端重连后靠握手快照识别「此刻还在跑」的会话并补拉历史，快照漏助手域 =
// 助手会话的运行态永远恢复不了）。主域消费方对助手 id 的安全性：id 只被写进
// busy 投影/列表 running 位（未在主域列表里的 id 不显示、不触发任何动作），
// 桌面端 onBusySnapshot 对陌生 id 会发一次 chat.history，按库 space 列解析
// 回真运行时（ReadModel 按 space 分流过滤），不建影子运行时、不丢任何事件。
// 不活跃的会话必然不在生成（进程内只有缓存里的 Session 能跑轮次），不需要
// 查库——库里的 busy 位没有事实源。
// 子会话运行时不进缓存（生命周期跟派发走），不出现在快照里——它们的忙闲经
// chat.busy（带 dispatch_id）广播，前端投进子会话自己的 state。
func (s *Server) busySessions() []string {
	s.sessionsMu.RLock()
	defer s.sessionsMu.RUnlock()
	var out []string
	for id, sess := range s.sessions {
		if sess.Busy() {
			out = append(out, id)
		}
	}
	for id, sess := range s.assistantSessions {
		if sess.Busy() {
			out = append(out, id)
		}
	}
	return out
}

// runningSessionsOfProject 返回归属该项目的**此刻在生成**的顶层会话数。
// project.remove 的边界判定用它（移除后侧栏没有入口停它们，而项目根仍在被
// 这些会话当工作目录用——先停再删是唯一不让人困惑的顺序）。
//
// 与 busySessions 同一份判定（运行时缓存里 Busy()==true），项目归属从库里查
// （session 内存态不记 workspace）。子会话不进缓存，也不单独拦：父会话在跑时
// 它必然也在跑，父会话的 busy 已经把它覆盖。
func (s *Server) runningSessionsOfProject(projectID string) int {
	if s.st == nil || projectID == "" {
		return 0
	}
	ids, err := s.st.SessionIDsOfProject(projectID)
	if err != nil {
		return 0 // 查不动时不拦（移除本身会报错）；宁可让用户看到真实错误
	}
	n := 0
	s.sessionsMu.RLock()
	defer s.sessionsMu.RUnlock()
	for _, id := range ids {
		if sess := s.sessions[id]; sess != nil && sess.Busy() {
			n++
		}
	}
	return n
}
