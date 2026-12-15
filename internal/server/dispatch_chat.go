// 会话轮次域：chat.*（发送 / 取消 / 历史 / 压缩 / 工具确认）。

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/moyunteng/lxcode/internal/agent"
	"github.com/moyunteng/lxcode/internal/protocol"
	"github.com/moyunteng/lxcode/internal/tools"
)

func (s *Server) dispatchChat(c *wsClient, req *protocol.Request, params json.RawMessage) *protocol.Response {
	switch req.Method {
	case protocol.MethodChatSend:
		var p protocol.ChatSendParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if !protocol.ValidateEffort(p.Effort) {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"effort 必须是 minimal/low/medium/high 之一（空 = 模型默认）")
		}
		if !protocol.ValidateApproval(p.Approval) {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"approval 必须是 auto/confirm/strict 之一（空 = confirm）")
		}
		// 图片先纯校验（mime 白名单 / 张数 / 大小）再谈会话——参数不合法时
		// 连会话行都不该建（入历史前拒绝，不留半截状态）。文件附件同批：
		// 个数 / 大小 / 名字净化同一道闸。
		decodedImgs, err := validateChatImages(p.Images)
		if err != nil {
			// errorCode：path 形态读不到文件映射 CodeAttachmentRead（前端降级
			// base64 重发），其余参数错仍是 CodeInvalidParams。
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		decodedFiles, fileNames, fileRelPaths, err := validateChatFiles(p.Files)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if id == "" {
			var sess *agent.Session
			var err error
			id, sess, err = s.createSession("")
			if err != nil {
				return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
			}
			c.setFocus(id)
			if resp := s.maybeHandleGoalSlashSend(req, id, sess, &p); resp != nil {
				return resp
			}
			if err := s.sendAttachments(id, sess, p, decodedImgs, decodedFiles, fileNames, fileRelPaths); err != nil {
				return protocol.NewError(req.ID, errorCode(err), err.Error())
			}
			// 用户消息重置连续唤醒预算（契约 §5：用户交互本身就是交互，
			// 不该被自己的操作耗掉预算）；消息已发出即清空服务端草稿，避免他端回填已发文本。
			s.resetWakes(id)
			if s.st != nil {
				_ = s.st.SaveDraft(id, "")
			}
			return protocol.NewResult(req.ID, map[string]any{"accepted": true, "session_id": id})
		}
		// 子会话安全拦截（先于 s.session）：id 是某个正在派发的子会话时，
		// s.session(id) 会现建一份 busy 恒 false 的新运行时，放行 = 同一 id
		// 并行开第二轮、两份运行时并发写库。命中即拒绝；未命中的空闲子会话
		// 照常走 s.session 的现建 runtime 续跑路径。
		if s.busyChildAnywhere(id) {
			return protocol.NewError(req.ID, protocol.CodeBusy,
				"该子会话正在派发中，请稍候或先停止")
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		if resp := s.maybeHandleGoalSlashSend(req, id, sess, &p); resp != nil {
			return resp
		}
		if err := s.sendAttachments(id, sess, p, decodedImgs, decodedFiles, fileNames, fileRelPaths); err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		// 用户消息重置连续唤醒预算（契约 §5），并立刻清空服务端草稿。
		s.resetWakes(id)
		if s.st != nil {
			_ = s.st.SaveDraft(id, "")
		}
		return protocol.NewResult(req.ID, map[string]any{"accepted": true, "session_id": id})

	case protocol.MethodChatCancel:
		var p protocol.ChatSessionParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		// 先在活跃会话的子会话登记里找：id 是某个**正在跑的**子会话时，它的
		// 运行时不在 s.sessions（生命周期跟着派发走）——直接 s.session(id) 会
		// newRuntime 建一个空对象，Cancel 是空操作、停不掉真正在跑的子轮。
		// 命中即真停；未命中（普通会话 / 子会话已结束 / 重启恢复场景）走下面
		// 的原路径，行为与原先一致。
		if s.cancelChildAnywhere(id) || s.cancelChildOfAssistant(id) {
			return protocol.NewResult(req.ID, map[string]any{})
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		sess.Cancel()
		return protocol.NewResult(req.ID, map[string]any{})

	case protocol.MethodChatHistory:
		var p protocol.ChatHistoryParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// 有无历史用轻量计数（HasMessages）：窗口态会话全量补载才是关键路径
		// 上最重的一步——这里只为「有历史才准备工作区」的判定，不碰全量。
		if sess.HasMessages() {
			if err := s.prepareWorkspace(id, sess); err != nil {
				return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
			}
		}
		// before_seq 分页（2026-12 安卓向上翻页）：>0 = 按 anchor 取前缀窗口，
		// tail 在这个语境里是「最多多少条」的窗口大小（与尾部窗口共用参数：
		// 客户端同一份 TAIL_WINDOW 常量，语义 = 窗口大小）。0 = 老语义（tail
		// 从尾部数 N 条）。
		if p.BeforeSeq > 0 && p.Tail <= 0 {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"before_seq 分页必须同时给 tail（窗口大小，正整数）")
		}
		res, err := s.history(id, sess, p.Tail, p.BeforeSeq)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, res)

	case protocol.MethodChatReplay:
		var p protocol.ChatReplayParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if id == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "session_id 不能为空")
		}
		return protocol.NewResult(req.ID, s.eventLog.replay(id, p.AfterSeq))

	case protocol.MethodChatCompact:
		var p protocol.CompactParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		res, err := sess.Compact(p.Agent)
		if err != nil {
			if errors.Is(err, agent.ErrNothingToCompact) {
				return protocol.NewResult(req.ID, protocol.CompactResult{Compacted: false, Reason: err.Error()})
			}
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		s.broadcastSessionChanged(id, "compacted")
		return protocol.NewResult(req.ID, protocol.CompactResult{
			Compacted: true, Before: res.Before, After: res.After, Shadowed: res.Shadowed,
		})

	case protocol.MethodChatClear:
		var p protocol.ChatClearParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		res, err := sess.ClearContext(p.Handoff)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		s.bumpSessionSegmentEpoch(id)
		return protocol.NewResult(req.ID, protocol.ChatClearResult{
			SessionID: id, BreakSeq: res.BreakSeq, Handoff: res.Handoff,
			Segments: s.segmentsOf(id),
		})

	case protocol.MethodChatGoal:
		var p protocol.GoalParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if id == "" {
			if strings.EqualFold(strings.TrimSpace(p.Action), "start") {
				var err error
				var sess *agent.Session
				id, sess, err = s.createSession("")
				if err != nil {
					return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
				}
				c.setFocus(id)
				return s.handleGoalRPC(req, id, sess, p)
			}
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "缺少 session_id（没有当前会话）")
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return s.handleGoalRPC(req, id, sess, p)

	case protocol.MethodChatSegment:
		var p protocol.ChatSegmentParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if s.st == nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "会话存储未启用")
		}
		if _, err := s.session(id); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		msgs, err := s.st.LoadSegment(id, p.StartSeq, p.EndSeq)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		return protocol.NewResult(req.ID, protocol.ChatSegmentResult{
			SessionID:   id,
			StartSeq:    p.StartSeq,
			EndSeq:      p.EndSeq,
			Messages:    msgs,
			Checkpoints: agent.CheckpointIndexes(msgs),
		})

	case protocol.MethodChatRewind:
		var p protocol.ChatRewindParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if p.Seq <= 0 {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "seq 必须是消息序号（正整数）")
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// 文件还原在**切 leaf 之前**（fail-closed：有冲突就整批不执行、leaf 不动）。
		// 先确认工作区已就绪且锚点存在，避免动了磁盘后因无效参数/状态失败。
		var files *protocol.FileRestoreResult
		if p.Files {
			if s.st != nil {
				if _, perr := s.st.ParentSeq(id, p.Seq); perr != nil {
					return protocol.NewError(req.ID, protocol.CodeInvalidParams, perr.Error())
				}
			}
			if werr := s.prepareWorkspace(id, sess); werr != nil {
				return protocol.NewError(req.ID, protocol.CodeInvalidParams, werr.Error())
			}
			res, conflicts, rerr := s.restoreFiles(id, p.Seq, rewindCut)
			if rerr != nil {
				return protocol.NewError(req.ID, errorCode(rerr), rerr.Error())
			}
			files = res
			if conflicts > 0 {
				// 冲突是**正常业务结果**（要带清单给用户看），不是错误码。
				// leaf 不动、removed=0 —— 前端据此回滚它的乐观截断（§B.3 方案②）。
				return protocol.NewResult(req.ID, protocol.ChatRewindResult{
					Removed: 0, LeafSeq: s.leafOf(id), Branched: true, Files: files,
				})
			}
		}
		res, err := sess.Rewind(p.Seq)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		if p.Files {
			// 文件已经还原、leaf 也已移动 → 清意图日志（崩溃自愈的收尾）。
			// 顺序：④ 文件 → ⑥ leaf → 清日志。中间崩溃时日志还在，启动补做。
			if s.st != nil {
				_ = s.st.ClearRestoreIntent(id)
			}
		}
		// 事件由内核发（RewoundEvent → chat.rewound + chat.leafChanged，见 emit.go）：
		// 叶移动改变了时间线，所有客户端都要在同一时刻收到同一份事实。这里只回答请求方。
		//
		// 另外广播一次会话元数据变化（与 chat.compact 同款）：侧栏条数跟着路径变，
		// 客户端收到 session.changed 一律重拉会话列表。
		if res.Removed > 0 {
			s.broadcastSessionChanged(id, "rewound")
		}
		return protocol.NewResult(req.ID, protocol.ChatRewindResult{
			Removed: res.Removed, LeafSeq: res.LeafSeq, Branched: true, Files: files,
		})

	case protocol.MethodChatSetLeaf:
		var p protocol.ChatSetLeafParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if p.Seq < 0 {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"seq 不能为负（0 = 空路径，回到第一条消息之前）")
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// 文件还原（fail-closed）：先检查会话空闲、锚点有效与工作区就绪再碰磁盘，
		// 避免还原完文件后 SetLeaf 才报 ErrBusy 或 seq 不存在。
		var files *protocol.FileRestoreResult
		if p.Files {
			if sess.Busy() {
				return protocol.NewError(req.ID, protocol.CodeBusy, "会话正在生成中（先取消当前生成再切分支）")
			}
			if p.Seq > 0 && s.st != nil {
				if _, perr := s.st.ParentSeq(id, p.Seq); perr != nil {
					return protocol.NewError(req.ID, protocol.CodeInvalidParams, perr.Error())
				}
			}
			if werr := s.prepareWorkspace(id, sess); werr != nil {
				return protocol.NewError(req.ID, protocol.CodeInvalidParams, werr.Error())
			}
			res, conflicts, rerr := s.restoreFiles(id, p.Seq, setLeafCut)
			if rerr != nil {
				return protocol.NewError(req.ID, errorCode(rerr), rerr.Error())
			}
			files = res
			if conflicts > 0 {
				return protocol.NewResult(req.ID, protocol.ChatSetLeafResult{
					SessionID: id, LeafSeq: s.leafOf(id), Removed: 0, Files: files,
				})
			}
		}
		res, err := sess.SetLeaf(p.Seq)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		if p.Files && s.st != nil {
			_ = s.st.ClearRestoreIntent(id)
		}
		if res.Removed > 0 {
			s.broadcastSessionChanged(id, "rewound")
		}
		return protocol.NewResult(req.ID, protocol.ChatSetLeafResult{
			SessionID: id, LeafSeq: res.LeafSeq, Removed: res.Removed, Files: files,
		})

	case protocol.MethodChatTree:
		var p protocol.ChatTreeParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		maxNodes := p.MaxNodes
		if maxNodes <= 0 {
			maxNodes = defaultTreeMaxNodes
		}
		tree, err := sess.Tree(maxNodes)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		return protocol.NewResult(req.ID, toProtocolTree(tree, s.segmentsOf(id)))

	case protocol.MethodChatModel:
		var p protocol.ChatModelParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if p.ModelID == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"model_id 不能为空（要回默认就显式传 default 角色的模型 id）")
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// 会话级状态：只改这一条会话（校验模型存在且启用，不存在不静默回落）。
		model, err := sess.SetModel(p.ModelID)
		if err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		// 子会话切模型 = **给这个 Agent 换模型**（2026-12 用户反馈「能选但不生效」）：
		// 只落库 sessions.model 时，主 Agent 下次**新**派发开的是新子会话 id
		//（CreateChild 不复制 model 列，新会话的解析回落 Agent 绑定）——旧子会话的
		// 显式选择继承不到，用户的预期（「给这个子 Agent 换模型」）落空。所以对
		// 子会话 id 同步更新它归属 Agent 的 agents.model 绑定，与 Agents 设置页
		// 的语义对齐；主会话（parent_id 空）不受影响——模型选择仍是会话级状态。
		//
		// 绑定更新失败**不静默**：SetModel 已成功（内存+落库），但用户要的「换
		// Agent 模型」没达成——如实报错，让用户知道改了一半。绑定行是单列窄写
		//（BindAgentModel），失败只有「Agent 行不存在」一种（SQL 错误另计）。
		if s.st != nil {
			if parent, perr := s.st.SessionParentID(id); perr == nil && parent != "" {
				if agentID, aerr := s.st.SessionAgentID(id); aerr == nil && agentID != "" {
					if berr := s.st.BindAgentModel(agentID, model); berr != nil {
						return protocol.NewError(req.ID, protocol.CodeInternal,
							"会话模型已切换，但更新 Agent 绑定失败: "+berr.Error())
					}
				}
			}
		}
		// 广播（含发请求的这个客户端）：多客户端同步——壳与浏览器/手机同时看着
		// 同一条会话时两边的模型选择必须一致，否则用户在一侧改了、另一侧还显示旧模型。
		// 用 chat.modelChanged 而不是 model.changed：后者会让客户端重拉整个注册表
		// （全局语义），这里只是某条会话的选择变了。
		s.broadcast(protocol.EventModelChanged, protocol.ModelChangedParams{
			SessionID: id, ModelID: model,
		})
		return protocol.NewResult(req.ID, protocol.ChatModelResult{SessionID: id, ModelID: model})

	case protocol.MethodChatEffort:
		var p protocol.ChatEffortParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if !protocol.ValidateEffort(p.Effort) {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				fmt.Sprintf("不支持的推理强度 %q（可选 minimal/low/medium/high）", p.Effort))
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		effort := sess.SetEffort(p.Effort)
		s.broadcast(protocol.EventEffortChanged, protocol.EffortChangedParams{
			SessionID: id, Effort: effort,
		})
		return protocol.NewResult(req.ID, protocol.ChatEffortResult{SessionID: id, Effort: effort})

	case protocol.MethodChatApproval:
		var p protocol.ChatApprovalParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		if !protocol.ValidateApproval(p.Approval) {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams,
				"approval 必须是 auto/confirm/strict 之一（空 = confirm）")
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// SetApproval 立刻作用于**运行中的**一轮（内核每次工具调用现读），
		// 切到 auto 时还会放行挂起的那张确认卡。
		approval := sess.SetApproval(p.Approval)
		// 广播（含发请求的这个客户端）：多客户端同步——壳与浏览器同时开着时
		// 两边的档位必须一致，否则用户在一侧改了、另一侧还显示旧档。
		s.broadcast(protocol.EventApproval, protocol.ApprovalChangedParams{
			SessionID: id, Approval: approval,
		})
		return protocol.NewResult(req.ID, protocol.ChatApprovalResult{Approval: approval})

	case protocol.MethodChatDraft:
		var p protocol.ChatDraftParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if id == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "缺少 session_id（没有当前会话）")
		}
		// 校验会话归属（与 chat.approval 同款）：不存在的会话/坏 id 在这里报出，
		// 而不是静默丢草稿——静默丢会让「换端回来草稿没了」无从排查。运行时
		// 本身无内存草稿态（草稿只在客户端输入框里），要的是「这个 id 有效」。
		if _, err := s.session(id); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// 落库；**不广播**：打字是高频写，广播会让另一端收到回声覆盖自己正在打的
		// 字。多端同步走 chat.history 的 draft 键（装载时读取）。
		if s.st != nil {
			if err := s.st.SaveDraft(id, p.Text); err != nil {
				return protocol.NewError(req.ID, protocol.CodeInternal, err.Error())
			}
		}
		return protocol.NewResult(req.ID, map[string]any{})

	case protocol.MethodChatMergeRequest:
		var p protocol.ChatMergeRequestParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		if id == "" {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "缺少 session_id（没有当前会话）")
		}
		// 遗留：合并进程已退役（2026-10 架构修订——会话直连主检出，没有分支合并
		// 流程）。与 merge_request 工具共用同一条答复口径，不启动任何任务；
		// 以错误码回带说明（前端就地展示人话，而不是假装起了一条任务）。
		return protocol.NewError(req.ID, protocol.CodeInvalidParams, tools.MergeRequestLegacyMessage())

	case protocol.MethodToolConfirm:
		var p protocol.ToolConfirmParams
		if err := json.Unmarshal(params, &p); err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, "参数解析失败: "+err.Error())
		}
		id := p.SessionID
		if id == "" {
			id = c.focus()
		}
		sess, err := s.session(id)
		if err != nil {
			return protocol.NewError(req.ID, protocol.CodeInvalidParams, err.Error())
		}
		// ask 提问（tool.confirm 带 answer）走 Answer 路径：文本答案投进与二元
		// 确认同一个等待通道（Session.Answer 校验挂起请求存在、id 匹配且是
		// ask 形态）；answer 为空 = 现状语义（二元批准/拒绝）。
		if p.Answer != "" {
			if err := sess.Answer(p.ID, p.Answer); err != nil {
				return protocol.NewError(req.ID, errorCode(err), err.Error())
			}
			return protocol.NewResult(req.ID, map[string]any{})
		}
		if err := sess.Confirm(p.ID, p.Allow); err != nil {
			return protocol.NewError(req.ID, errorCode(err), err.Error())
		}
		return protocol.NewResult(req.ID, map[string]any{})
	}
	return nil
}
