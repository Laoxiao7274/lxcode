// agent_dispatch 的执行体（M3 子上下文隔离 → 2026-09-22 升级为**独立子会话**）：
// 主 Agent 把任务派给名单中的子 Agent，子 Agent 在**自己的会话**里跑完整工具
// 循环，最终结论回填主会话（作为该工具调用的结果）。
//
// 隔离语义（2026-09-18 拍板）：子 Agent 只拿到任务描述（+ 可选背景）与自己的
// 四层组合提示词——看不到主对话历史；主上下文不因子执行过程膨胀（子执行的中间
// 消息全部留在**子会话自己的历史**里，只有最终结论回去）。
//
// 2026-09-22 升级（用户拍板）：子 Agent = **独立会话**（自己的行 + 自己的消息
// 历史 + 自己的压缩检查点），不再是"内存里的一段临时上下文"。于是：
//   - 进度天然可续：历史在库里，续跑附着同一个 id 继续跑（"他自己也能接上"）；
//   - 压缩同款：子会话就是会话，走同一套 runCompaction（阈值/检查点/影子区间）；
//   - 可回放/可对账：哪次调度开了哪个子会话，sessions.dispatch_id 记着。
package agent

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"

	"github.com/moyunteng/lxcode/internal/hooks"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/project"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// taskLogArgMax 是任务日志里单条工具参数/结果的字符上限（后台任务的日志是给人看的，
// 一条 edit 的完整正文没必要全进 job 日志——超长会淹没真正的进展）。
const taskLogArgMax = 400

// RunningDispatch 是一次**进行中**派发的观察快照（内核类型，不涉协议边界——
// server 在 historyResult 组装时映射成 protocol.RunningDispatch）。观察端
// （安卓 / 新开的桌面窗口）错过 dispatchStart 广播时，靠 chat.history 的
// running_dispatches 把回放占位卡补上子会话 id。字段与卡展示一一对应：归属键、
// 子会话 id、Agent 名、任务描述。
type RunningDispatch struct {
	DispatchID     string
	ChildSessionID string
	AgentName      string
	Task           string
}

// RunAgentTask 在一个**独立子会话**里跑一个内置 Agent 的任务，把子会话的实时输出写进
// out（后台任务句柄），返回它的最终结论。
//
// 与 runDispatch 的分工：那条路是**主 Agent 的委派**（受委派名单校验、事件带 dispatch_id
// 归属进卡、结论回填主上下文）；这条路是**宿主拉起的后台进程**（如合并进程拉起 merger）
// ——agentID 不经过委派名单校验（merger 不在主 Agent 的 Delegates 里），不回填主上下文。
// 事件走**双路**（2026-10 用户拍板「合并进程要像子 Agent 一样有标签页」）：一份进 job
// 日志（job_output 读），一份带 dispatch_id 归属上抛父会话（chat.dispatchStart/End 挂卡
// + 实时流）——前端照子 Agent 的同一套归约建卡、开子会话标签页、双投实时事件。
// 两者共用 openChildSession + SendWait（不复制一套子会话逻辑）：子会话
// 是一个真 *Session，压缩/溢出兜底/工具循环全部免费继承。
//
// workDir 非空 = 子会话在**另一个工作树**里工作（合并进程的集成分支工作树）：此时清掉
// 从父会话继承来的工作树提示词（那条说「改动与父会话共享」，对集成分支是错的），分支与
// 路径由任务说明书说清。权限档取该 Agent 自己的默认（后台进程没人看着确认门）。
func (s *Session) RunAgentTask(ctx context.Context, agentID, task, workDir string, out io.Writer) (string, error) {
	ac, err := s.resolveAgent(agentID)
	if err != nil {
		return "", err
	}
	child, childID, _, err := s.openChildSession(tools.DispatchCall{Agent: agentID, Task: task}, ac)
	if err != nil {
		return "", err
	}
	if workDir != "" {
		child.SetWorktreeInfo("", "", false)
		if err := child.SetWorkDir(workDir); err != nil {
			return "", err
		}
	}
	// 确认门/提问同样代理给父会话（与 runDispatch 同一条通道）：合并进程的子会话
	// 遇到冲突抉择时经 ask_user 向用户提问——请求带子会话 id 作 dispatch_id 上抛
	//（父会话 emit chat.confirmRequest，前端把提问卡呈现出来），用户回答经
	// tool.confirm{answer} 打到父会话、再由父通道转回子会话的等待处。merger 的
	// 权限默认是 auto（高危不弹确认），但 ask 提问**不受档位豁免**——提问必须等用户。
	// 纯内存子会话（无存储）没有会话 id：退一个随机 id 保住「非空 dispatch_id」
	// 这条前端归属的前提（生产永远有存储，走的都是上面的会话 id）。
	//
	// dispatch_id 取子会话 id（不是另造一个）：确认/提问代理上抛的请求带的也是
	// 它——卡、提问、双投三处共用同一个归属键，前端「按 dispatch_id 反查卡 →
	// 卡上有子会话 id」的既有链路不用改。
	askDispatchID := childID
	if askDispatchID == "" {
		askDispatchID = newConfirmID()
	}
	// 子会话运行时登记进父会话（与 runDispatch 同款）：合并子会话同样可以被
	// 用户从标签页停止（chat.cancel 带子会话 id → CancelChild）。defer 注销
	// 覆盖 SendWait 的全部收尾路径。
	s.registerChild(askDispatchID, child)
	// 观察快照（与 runDispatch 同款）：合并进程的子会话同样是进行中的派发。
	// 登记与注销都用 askDispatchID（= childID，恰好同键——见 dispatch.go 那侧
	// 的键纪律注释）。
	s.registerDispatch(RunningDispatch{DispatchID: askDispatchID, ChildSessionID: childID,
		AgentName: ac.Def.Name, Task: task})
	defer s.unregisterChild(askDispatchID)
	defer s.unregisterDispatch(askDispatchID)
	child.SetConfirmProxy(func(cctx context.Context, req *ConfirmRequest) (ConfirmOutcome, bool) {
		stamped := *req
		stamped.DispatchID = askDispatchID
		return s.awaitConfirm(cctx, &stamped)
	})
	// 子会话事件双路（见函数注释）：job 日志照旧写，同时经 childEmitter 带
	// dispatch_id 上抛父会话——父时间线挂出这张合并卡，前端据此建子会话标签页、
	// 双投实时流（提问卡也落进标签页内，用户在标签页里回答）。 TurnErrorEvent
	// 两路都收（job 日志要写、tap.err 要记），重复赋同一份值无害。
	tap := &childEvents{}
	jobLog := taskEmitter(out, tap)
	forward := childEmitter(s.emit, askDispatchID, tap)
	child.SetEmitter(func(ev Event) {
		jobLog(ev)
		forward(ev)
	})
	// 挂卡：合并任务在父时间线上是一张 dispatch 卡（一行摘要，点开进子会话标签页）
	// ——与 agent_dispatch 的卡同一份前端归约，不新写页面。
	s.emit(DispatchStartEvent{
		DispatchID: askDispatchID, SessionID: childID,
		AgentID: ac.Def.ID, AgentName: ac.Def.Name, AgentColor: ac.Def.Color,
		Task: task,
	})
	err = child.SendWait(ctx, task, WithAgent(agentID), WithEffort(s.currentEffort()), WithApproval(ac.Def.Approval), WithTodoPrompt(s.TodoPromptMode()), WithStreamIdle(s.StreamIdleMinutes()))
	// 收卡：结论 / 错误 / 取消都以 DispatchEnd 定格（错误口径与 runDispatch 一致——
	// SendWait 在 done 关闭时恒返回 nil，真错误看 tap.err）。
	endNote := ""
	endIsErr := false
	if err != nil {
		if ctx.Err() != nil {
			endNote = "已取消（合并进程中断）"
			// 与 runDispatch 同款：子轮若没走 aborted 收尾（确认门等待期间被断），
			// 这里补「用户中断」通告——模型下一轮才知道这轮为什么没有结论。
			if tap.err == nil || !tap.err.Aborted {
				_ = child.QueueNoticePassive(userAbortedNotice)
			}
		} else {
			endNote = err.Error()
		}
		endIsErr = true
	} else if tap.err != nil {
		if ctx.Err() != nil {
			endNote = "已取消（合并进程中断）"
			if tap.err == nil || !tap.err.Aborted {
				_ = child.QueueNoticePassive(userAbortedNotice)
			}
		} else {
			endNote = tap.err.Message
		}
		endIsErr = true
	} else {
		endNote = lastAssistantText(child.History().Messages)
		if endNote == "" {
			endNote = "（没有产出结论）"
		}
	}
	s.emit(DispatchEndEvent{
		DispatchID: askDispatchID, SessionID: childID, Result: endNote, IsError: endIsErr,
		// 清单终态（todo 契约批③，与 runDispatch 同一条纪律）：合并进程的子会话
		// 同样可能用清单——收尾定格，前端卡徽标据此定格（漏了它就是「子会话结束
		// 后最后一项没显示完成」的合并进程版）。
		FinalTodos: child.Todos(),
	})
	if endIsErr {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s", endNote)
	}
	return endNote, nil
}

// taskEmitter 把子会话的输出转成后台任务日志（**不往主会话时间线上抛任何事件**）。
//
// 与 childEmitter（dispatch 卡）的区别：那条路把子会话事件带 dispatch_id 归属进卡、让父
// 会话时间线实时可见；这条路是**后台进程**——输出进 job 日志（job_output 读），主会话
// 时间线只看到一条 job 卡与结束通告，看不到子会话的实时流。busy/todo/会话切换/压缩/产物
// 都不属于主时间线，一律拦下。
func taskEmitter(out io.Writer, tap *childEvents) Emitter {
	return func(ev Event) {
		switch e := ev.(type) {
		case DeltaEvent:
			if e.Kind == "text" && e.Text != "" {
				_, _ = io.WriteString(out, e.Text)
			}
		case ToolCallEvent:
			fmt.Fprintf(out, "\n[tool] %s %s\n", e.Name, clipForTaskLog(e.Arguments))
		case ToolResultEvent:
			fmt.Fprintf(out, "[result] %s\n", clipForTaskLog(e.Content))
		case TurnErrorEvent:
			fmt.Fprintf(out, "\n[错误] %s\n", e.Message)
			tap.mu.Lock()
			errCopy := e
			tap.err = &errCopy
			tap.mu.Unlock()
		case TurnDoneEvent, BusyEvent, SessionStartedEvent, TitleRenamedEvent,
			DispatchStartEvent, DispatchEndEvent, ConfirmRequestEvent, CompactedEvent, FilesChangedEvent:
			// 不上抛：后台任务不进主会话时间线（子会话的忙闲/切换/压缩/产物都不属于它）。
			// TodoUpdatedEvent 已从这里移出：todo 契约改为带归属上抛（childEmitter）。
		}
	}
}

// clipForTaskLog 截断后台任务日志里的单条内容（工具参数/结果可能很长）。
func clipForTaskLog(s string) string {
	r := []rune(s)
	if len(r) <= taskLogArgMax {
		return s
	}
	return string(r[:taskLogArgMax]) + "…"
}

// runDispatch 执行一次调度：解析目标 → 校验有效委派名单 → 开/接子会话 →
// 等它跑完 → 把结论回填成工具结果。
//
// 同步执行（调用方 runTools 的工具执行位）：主 Agent 要等子会话给出结论才继续。
// 取消经 ctx 传播（用户点停止时子会话同断）。
func (s *Session) runDispatch(ctx context.Context, call tools.DispatchCall) tools.DispatchResult {
	// 目标解析：名单存在 + 启用 + 在主 Agent 的有效委派名单内
	//（主 ac 的 Delegates——server 已解析「默认 ∩ 启用」）。
	ac, err := s.resolveAgent(call.Agent)
	if err != nil {
		return tools.DispatchResult{Output: fmt.Sprintf("错误: %v", err), IsError: true}
	}
	if ac.Def.IsMain {
		return tools.DispatchResult{Output: "错误: 主 Agent 不可被委派（它是唯一调度者——两类制）。请从可委派名单里选执行 Agent。", IsError: true}
	}
	// 委派名单校验：拿到主语境（当前轮的主 Agent 载荷）的有效名单。
	// 无主语境（旧调用方直发子 Agent 再 dispatch？不可能——子白名单
	// 不含本工具）时跳过（防御性放行，日志可见）。
	s.mu.Lock()
	dispatchRoot := s.dispatchRoot
	s.mu.Unlock()
	if dispatchRoot != nil {
		allowed := false
		for _, d := range dispatchRoot.Delegates {
			if d.ID == call.Agent {
				allowed = true
				break
			}
		}
		if !allowed {
			return tools.DispatchResult{Output: fmt.Sprintf(
				"错误: %s 不在有效委派名单内（可用: %s）。名单在 Agent 组装或会话委派面板里调整。",
				call.Agent, delegateNames(dispatchRoot)), IsError: true}
		}
	}

	// 开子会话（或按 call.Session 续跑既有子会话）。续跑时 prevTodos 带回上一轮
	// 定格清单（清库前捕获——写进任务消息，模型侧信息不丢）。
	child, childID, prevTodos, derr := s.openChildSession(call, ac)
	if derr != nil {
		return tools.DispatchResult{Output: fmt.Sprintf("错误: %v", derr), IsError: true}
	}
	// 子会话运行时登记进父会话（CancelChild 的寻址依据）：服务端 chat.cancel
	// 对子会话 id 取不到 server.sessions（子会话运行时不注册在那里——生命周期
	// 跟着这次派发走），先查父会话的登记才能停掉真正在跑的子轮。SendWait 的
	// 三条收尾路径（正常 / 取消 / panic）都经下面的 defer 注销。
	// 纯内存子会话没有会话 id，用 dispatch id 当键（确认代理同款键）——
	// 外部虽然多半寻址不到它，但注销路径的对称性不破。
	childKey := childID
	if childKey == "" {
		childKey = call.DispatchID
	}
	s.registerChild(childKey, child)
	// 观察快照（chat.history 的 running_dispatches）：登记键 = dispatch_id
	//（归属键，与客户端回填卡的键同源），**注销也用它**——childKey 是子会话 id，
	// 两个键在普通派发下不相等，拿 childKey 注销会留下永不消失的僵尸条目
	//（跑完的派发永远被报成运行中——生命周期是这条修复的命门）。
	s.registerDispatch(RunningDispatch{DispatchID: call.DispatchID, ChildSessionID: childID,
		AgentName: ac.Def.Name, Task: call.Task})
	defer s.unregisterChild(childKey)
	defer s.unregisterDispatch(call.DispatchID)
	// 子会话的事件按 dispatch_id 归属进卡；busy/todo/会话切换不上抛（见 childEmitter）
	tap := &childEvents{}
	child.SetEmitter(childEmitter(s.emit, call.DispatchID, tap))
	// 确认门代理给父会话：全应用只有"同时一个挂起确认"，子会话自己持 pending
	// 的话服务端的 tool.confirm 找不到它（会话会卡在 busy）。ask 提问走同一条
	// 代理（子会话的 ask_user 请求带 dispatch_id 上抛父会话，答案经父通道转回）。
	child.SetConfirmProxy(func(cctx context.Context, req *ConfirmRequest) (ConfirmOutcome, bool) {
		stamped := *req
		stamped.DispatchID = call.DispatchID
		return s.awaitConfirm(cctx, &stamped)
	})

	s.emit(DispatchStartEvent{
		DispatchID: call.DispatchID, SessionID: childID,
		AgentID: ac.Def.ID, AgentName: ac.Def.Name, AgentColor: ac.Def.Color,
		Task:  call.Task,
		Todos: append([]tools.TodoItem(nil), call.Todos...),
	})

	// 清单初稿装载（todo 契约批③）：主 Agent 预拆的清单作为子会话清单的初始
	// 快照——用户在派发卡上第一秒就看到进度基线，子 Agent 上下文里也有（任务
	// 消息末尾附清单文本，见 composeTaskMessage）。装载后广播一次（带归属——
	// 卡上的徽标从初稿开始走）。子会话执行中仍可全量替换修订（主拆初稿 +
	// 子可修订）。同时落库：子会话行有自己的 todos 列。
	// （续跑残留的清库在 openChildSession 的 AttachTo 之后——残留就是恢复
	// 进来的，那里才是收口点；这里只管「带了初稿就装载」。）
	if len(call.Todos) > 0 {
		child.mu.Lock()
		child.todos = append([]tools.TodoItem(nil), call.Todos...)
		childSt, childIDForTodos := child.st, child.id
		child.mu.Unlock()
		if childSt != nil && childIDForTodos != "" {
			if err := childSt.SaveTodos(childIDForTodos, call.Todos); err != nil {
				log.Printf("子会话清单初稿落库失败（继续运行）: %v", err)
			}
		}
		s.emit(TodoUpdatedEvent{Items: append([]tools.TodoItem(nil), call.Todos...), DispatchID: call.DispatchID})
	}

	// 子会话的权限档**不在派发这一刻算死值**：把父会话的实时档位以回调形式交给
	// 子会话，子会话每次工具调用现算 stricterApproval(父此刻, 子 Agent 默认)。
	//
	// 为什么（2026-09-29 用户实测）：原先算好再 WithApproval 传进去，父会话中途
	// 改档传不到**正在跑的**子会话——而"跑 dev 的是子 Agent"，那正是用户看到的
	// 现象。取严语义（子执行面不大于请求方）不变，只是从"派发那一刻"改成"每次
	// 现算"。闭包里现调 s.LiveApproval()，不是闭包外的变量。
	// 模型/提示词/工具白名单仍由子会话按自己的 Agent 载荷组装。
	child.SetApprovalSource(func() string { return s.LiveApproval() })
	child.SetApprovalDefault(ac.Def.Approval)
	// todo-first 档位从父会话继承（配置是后端级的，父子必须同一档）。
	// 上一轮定格清单由 openChildSession 在清库**之前**捕获回传（prevTodos）——
	// 续跑没带新清单时把它写进任务消息（模型侧信息不丢），内存与库里已归零。
	// 组装子会话上下文包：共享事实账本 + 父会话近期用户原话 + 前序子任务索引 + inherit_from 原文直传。
	env := s.buildDispatchEnvelope(call, childID)
	if env.factsFormatted != "" {
		child.setLastInjectedFacts(env.factsFormatted)
	}
	if len(call.OwnedPaths) > 0 {
		child.SetOwnedPaths(call.OwnedPaths)
	}
	// 注册到会话树进程内协作总线：其他并行子 Agent 调 agent_message(send) 时可即时推送到本子会话。
	unregPeer := s.teamCoordinator().RegisterMember([]string{childID, ac.Def.ID}, func(notice string) {
		_ = child.QueueNoticePassive(notice)
	})
	defer unregPeer()

	// 按需独立临时 git worktree 隔离（isolate=true）：让并发写类子任务在物理隔离目录写码，
	// 收尾时自动 3-way 合回主工作区并清理临时工作树；冲突时完整保留分支零丢稿。
	var isolatedWT *project.EphemeralWorktree
	if call.Isolate {
		baseDir := child.WorkDir()
		if baseDir != "" {
			if ewt, werr := project.CreateEphemeralWorktree(ctx, baseDir, call.DispatchID); werr == nil {
				isolatedWT = ewt
				_ = child.SetWorkDir(ewt.Path)
				child.SetWorktreeInfo(ewt.Branch, ewt.BaseSHA, false)
			} else {
				log.Printf("按需隔离 worktree 创建失败（回落直连目录继续）: %v", werr)
			}
		}
	}

	err = child.SendWait(ctx, composeTaskMessageWithEnvelope(call, prevTodos, env), WithAgent(ac.Def.ID), WithEffort(s.currentEffort()), WithTodoPrompt(s.TodoPromptMode()), WithStreamIdle(s.StreamIdleMinutes()))
	var mergeNote string
	if isolatedWT != nil {
		rep := isolatedWT.CollectAndMergeBack(context.Background())
		if rep.Detail != "" {
			mergeNote = "[隔离工作树回并] " + rep.Detail
			if rep.Stat != "" {
				mergeNote += "\n" + rep.Stat
			}
		}
	}
	writeAgent := isWriteAgent(ac)
	// 子会话这一轮的错误**不能只看 SendWait 的返回值**：SendWait 在 done 关闭时恒
	// 返回 nil（即使这一轮以错误收尾——比如工具循环达上限），真正的错误记在 tap.err 里。
	//
	// 只看 err 的后果（2026-09-29 用户实测「第一个子 Agent 没有返回结果，主 Agent
	// 拿它的会话 id 重新做了一遍」）：达上限那种收尾静默走进结论分支，而结论取到的是
	// 中间轮的**开场白**（"I'll start by …"）——一句没兑现的承诺被当成结果回填，
	// 主 Agent 既不知道子 Agent 没做完，又看到"需要接着这次进度继续时把它填进 session
	// 参数重派"，于是自己又派了一遍。
	if err != nil || tap.err != nil {
		note := "（子 Agent 没有产出结论）"
		if err != nil {
			note = err.Error()
		}
		if ctx.Err() != nil {
			note = "已取消（子会话中断）"
			// 用户停掉父轮 → 子轮连带被取消。子轮若走了 aborted 收尾（流式阶段
			// 被断），它自己的 runTurn 已经入队「用户中断」通告（见 turn.go）；
			// 走不到那条路的取消（如确认门等待期间被断，runTools 静默返回 false）
			// 在这里补——通告留在子会话自己的队列里，下一轮边界注入，模型才知道
			// 这一轮为什么没有结论。不重复入队：同一轮取消只说一遍。
			if tap.err == nil || !tap.err.Aborted {
				_ = child.QueueNoticePassive(userAbortedNotice)
			}
		} else if tap.err != nil {
			note = tap.err.Message
			if tap.err.Aborted {
				note = "已取消（保留已生成部分）"
			}
		}
		// 优雅交接与客观回执：即使子会话触顶/异常/中断，也把纯文本交接摘要（排除工具开场白）、
		// 终态清单与内核执行回执一并回传主控，便于主控基于既有成果直接 session 续跑。
		if handoff := lastPureAssistantText(child.History().Messages); handoff != "" {
			if clipped, cut := clipRunes(handoff, maxHandoffRunes); cut {
				handoff = clipped + "…"
			}
			note += "\n\n[子会话交接摘要]\n" + handoff
		}
		finalTodos := child.Todos()
		if len(finalTodos) > 0 {
			note += "\n\n" + dispatchTodoSummary(finalTodos)
		}
		// 即使子会话触发预算上限/错误/中断，之前已调用 share_file 共享的附件仍应回流，避免产物丢失。
		childAtts := tap.attachments()
		if len(childAtts) > 0 {
			note += "\n\n本次派发共享到对话的附件（主时间线已渲染附件卡）："
			for _, a := range childAtts {
				note += fmt.Sprintf("\n[附件] %s → attachments/%s", a.Name, a.Path)
			}
		}
		if receipt := tap.formatReceipt(writeAgent, call.SerializedWrite); receipt != "" {
			note += "\n\n" + receipt
		}
		s.emit(DispatchEndEvent{
			DispatchID: call.DispatchID, Result: note, IsError: true, SessionID: childID,
			FinalTodos: finalTodos,
		})
		return tools.DispatchResult{
			Output: note, IsError: true, SessionID: childID, Attachments: childAtts,
			ExternalCount: child.ExternalCount(),
		}
	}

	// 结论：子会话最后的 assistant 文本（与升级前一致——只把结论带回主上下文，
	// 子会话的中间消息留在它自己的历史里）
	result := lastAssistantText(child.History().Messages)
	if result == "" {
		result = "（子 Agent 没有产出文本结论）"
	}
	// todo 契约批③：清单**定格归档**——派发结束即终态（子会话不再有「清单漂在
	// 内存里谁也不管」的状态）。三件事：① 子会话行的 todos 落库定格值（重启后
	// 打开子会话还能看到终态清单）；② DispatchEnd 带 finalTodos（卡上徽标定格）；
	// ③ 结果文本追加最终清单状态（主 Agent 下一轮上下文里能看到 N/M 与残留项——
	// 只在结束时一次性回传，轮中不塞避免打断）。
	finalTodos := child.Todos()
	if len(finalTodos) > 0 {
		if child.st != nil && child.id != "" {
			if err := child.st.SaveTodos(child.id, finalTodos); err != nil {
				log.Printf("子会话清单定格落库失败（继续运行）: %v", err)
			}
		}
		result += "\n\n" + dispatchTodoSummary(finalTodos)
	} else if child.st != nil && child.id != "" {
		// 没有清单也是**定格**（空清单显式落库——下一次续跑的 TodosOf 查不到
		// 「确有清单」，清库分支就不会白跑；wire 上同样是显式空数组，不是未知）。
		if err := child.st.SaveTodos(child.id, nil); err != nil {
			log.Printf("子会话清单定格落库失败（继续运行）: %v", err)
		}
	}
	// 附件回流：这次派发期间子会话共享到对话的文件（share_file 等）——
	// ① 结果文本带 [附件] 行（主 Agent 下一轮就知道路径：可转述、可再次 share_file）；
	// ② 引用随 DispatchResult.Attachments 回流（内核挂到主会话的调度结果消息上
	//    ——主时间线渲染附件卡，实时 toolResult 与历史回放同一份）。
	// 行格式与 server 侧用户文件附件的写入格式逐字一致（前端 shared/attachments.ts
	// 的解析约定），不发明第二套。
	childAtts := tap.attachments()
	if len(childAtts) > 0 {
		result += "\n\n本次派发共享到对话的附件（主时间线已渲染附件卡）："
		for _, a := range childAtts {
			result += fmt.Sprintf("\n[附件] %s → attachments/%s", a.Name, a.Path)
		}
	}
	if mergeNote != "" {
		result += "\n\n" + mergeNote
	}
	if hr := s.hooksRunner(); hr != nil {
		if hres := hr.Run(ctx, hooks.Payload{
			Event: hooks.EventTaskCompleted, SessionID: childID, AgentID: ac.Def.ID,
			WorkDir: child.WorkDir(), Output: result,
		}); hres.Blocked {
			result += "\n\n[TaskCompleted Hook 验收未通过] " + hres.Reason
		} else if hres.Feedback != "" {
			result += "\n\n[TaskCompleted Hook 反馈]\n" + hres.Feedback
		}
	}
	if receipt := tap.formatReceipt(writeAgent, call.SerializedWrite); receipt != "" {
		result += "\n\n" + receipt
	}
	s.emit(DispatchEndEvent{
		DispatchID: call.DispatchID, Result: result, SessionID: childID,
		FinalTodos: finalTodos,
	})
	// 子会话本轮「无法快照的写」（bash/MCP/自定义/被跳过的大文件）回带父会话，
	// 由 runTools 阶段三累加到这一轮的 external（§C.1：不这么做树面板会显示
	// 「这一轮 0 处无法还原」，而子 Agent 用 bash 改了一堆文件——用户最会被骗的地方）。
	return tools.DispatchResult{
		Output: result, SessionID: childID, Attachments: childAtts,
		ExternalCount: child.ExternalCount(),
	}
}

// openChildSession 开/接子会话并挂好存储：call.Session 非空 = 续跑既有子会话
// （历史在库里，接着跑）；否则新开一个（自己的行 + 自己的历史）。
// 返回值 prevTodos = **续跑场景下**上一轮定格在库里的清单（清库**之前**捕获）
// ——runDispatch 把它的状态写进任务消息（模型侧信息不丢），随后清库。新开
// 子会话 / 无存储 / 库里无清单时为 nil。
func (s *Session) openChildSession(call tools.DispatchCall, ac *sessiondata.AgentContext) (child *Session, childID string, prevTodos []tools.TodoItem, err error) {
	s.mu.Lock()
	st, parentID, stream, workDir := s.st, s.id, s.stream, s.workDir
	branch, base, noGit := s.worktreeBranch, s.worktreeBase, s.worktreeNoGit
	// 父会话**此刻**选中的模型（空 = 没选过）：子会话要继承它，否则默认角色在
	// 派发之后被改时，子会话会悄悄换成另一个模型（默认漂移）。
	parentModel := s.model
	s.mu.Unlock()
	// 防御：父会话自身还没有会话行（st 挂了但 s.id 为空）时续跑无从校验归属
	//（SessionParentID 查不到对照的父 id）——先拒绝，比错附着好。
	if st != nil && call.Session != "" && parentID == "" {
		return nil, "", nil, fmt.Errorf("续跑失败: 本会话还没有落库的会话行，无法核对子会话归属；请去掉 session 参数新开一个子会话")
	}
	// 清库失败只记日志（落库落后最坏情况是重启后看到旧清单，内存已是新起点）。
	child = New(s.reg, s.tools, s.emit)
	// 子会话在父会话的工作树里工作（SetWorkDir 继承同一个目录），提示词要如实说
	// 「改动与父会话共享」而不是「你有独立分支」——分支信息同样从父会话继承
	//（非 git 降级标志一并继承：子会话同样没有检查点）。
	child.SetWorktreeInfo(branch, base, noGit)
	// 子会话压缩时保护历史第 0 条 = 派发的那条任务说明书（见 Session.protectHead）：
	// 这是子 Agent 唯一的任务依据，被压进摘要后长任务就会跑偏。
	// 在 st == nil 的提前返回之前置位——内存子会话同样有这条头部。
	child.SetProtectHead(true)
	// 时间线归属 = 父会话的时间线：子会话起的后台任务要挂在父会话上（通告投给
	// 父会话才有人能行动——子会话不进侧栏，见 Session.ownerID）
	child.SetOwner(s.OwnerSessionID())
	// 继承父会话的 LLM 调用实现：生产是 streamWithLLM（同一份），测试是注入的假流——
	// 不继承的话子会话会绕开宿主注入的流去连真实端点（单测直接炸）。
	child.SetStream(stream)
	child.SetAgentResolver(s.agents)
	child.SetProjectDocs(s.projectDocs)
	child.SetHooks(s.hooksRunner())
	s.mu.Lock()
	memFn := s.memoryPrompt
	s.mu.Unlock()
	child.SetMemoryPrompt(memFn)
	child.SetTeamCoordinator(s.teamCoordinator())
	// 打通子会话后台任务完成通告（避免 openChildSession 新建的子会话 jobNotify 为 nil）。
	child.SetJobNotify(func(text string) {
		if err := child.Notify(text); err != nil {
			log.Printf("后台任务通告投递到子会话 %s 失败: %v", child.SessionID(), err)
		}
	})
	// 子会话归属它自己的 Agent（会话页显示模型时按它解析：子 Agent 可以绑自己的
	// 模型，回落主 Agent 会显示错）。SendWait 的 WithAgent 也会记一遍，但那是
	// "跑过一轮之后"才有——刷新后只读历史（chat.history）时也要能答出模型。
	child.SetAgentID(ac.Def.ID)
	// 无存储（纯内存模式/未挂 store 的调用方）：退化成内存子会话——它仍是一个
	// 独立会话（自己的历史、自己的压缩），只是不落库、不能续跑。生产永远有存储。
	// 模型继承：子会话**自己的**选择优先（续跑时库里存着 = 用户给子会话切过模型），
	// 否则**子 Agent 的模型绑定**优先（ac.Def.Model——用户在 Agents 设置里给这个
	// 子 Agent 绑的模型，不该被父会话的会话级选择压死：2026-12 用户实测，绑定模型
	// 一直被主会话选择覆盖），父会话也没绑才继承父会话的会话级选择（父也没选 =
	// 空，子会话照旧走 default——与改动前一致）。
	// 继承值是**内存级**的（setModelInMemory，不落库）：父会话后来清掉选择或 Agent
	// 改绑，下一次派发就能反映；落库的话续跑/回放会把它当成子会话自己的选择永久钉死。
	// 落库的只有用户显式切给子会话的模型（SetModel 路径）。
	inheritModel := func() error {
		if child.SelectedModel() != "" {
			return nil
		}
		if ac.Def.Model != "" {
			return nil // Agent 绑定优先于父继承：留给解析链按绑定解析
		}
		if parentModel == "" {
			return nil
		}
		child.setModelInMemory(parentModel)
		return nil
	}
	if st == nil {
		// 纯内存模式：子会话直接共享父会话的事实账本，保持与落库模式相同的互通语义。
		child.factStoreOverride = s.factStoreFor(nil)
		if err := child.SetWorkDir(workDir); err != nil {
			return nil, "", nil, err
		}
		_ = inheritModel() // 纯内存子会话同样继承（无 id 时落库是 no-op）
		return child, "", nil, nil
	}
	// 快照归属（docs/session-tree.md §C.2.1）：回滚发起方 = 顶层会话 id，
	// owner_seq = **父会话那条 dispatch 消息的 seq**。
	//
	// 嵌套时继承父会话的 owner（不取 parentID）：对**顶层**而言，这次派发仍发生在
	// 「顶层第 42 轮之后」——记成子会话自己的 seq 则顶层回滚时不可比。
	// 今天深度恒 1（子 Agent 白名单不含 agent_dispatch），按继承写是为了将来放开
	// 深度时零改动。
	ownerID := s.OwnerSessionID()
	if ownerID == "" {
		ownerID = parentID
	}
	id := call.Session
	if id == "" {
		newID, cerr := st.CreateChild(parentID, ac.Def.ID, call.DispatchID, ownerID, call.DispatchSeq)
		if cerr != nil {
			return nil, "", nil, cerr
		}
		id = newID
	} else {
		// **续跑归属校验**（id 由模型生成——LLM 可能填错甚至编造）：只允许续跑
		// **发起调度的会话**的子会话。不校验的后果：跨会话的 id（历史污染）或顶层
		// 会话 id 被当子会话附着——工具结果与清单写进别人的行。错误文案引导模型
		// 纠正。OwnerSessionID 为空（内核之外的调用方）时跳过——与 dispatchRoot
		// 为 nil 时跳过委派名单校验同一口径（防御性放行）。
		if call.OwnerSessionID != "" {
			parent, err := st.SessionParentID(id)
			if err != nil {
				return nil, "", nil, fmt.Errorf("续跑失败: %v（该 id 不存在，请核对子会话 id 或去掉 session 参数新开）", err)
			}
			if parent != call.OwnerSessionID {
				return nil, "", nil, fmt.Errorf("该 id 不是本会话的子会话（它属于会话 %s），不能从这里续跑；请去掉 session 参数新开一个子会话", parent)
			}
		}
		// **续跑运行态互斥**（原子预占 s.children[id]，彻底消除同批并发续跑同一子会话 id 的 TOCTOU 竞态）。
		if !s.tryReserveChild(id, child) {
			return nil, "", nil, fmt.Errorf("%w（该子会话正在运行中，请等它结束再续跑）", ErrBusy)
		}
		reserved := true
		defer func() {
			if reserved && err != nil {
				s.unregisterChild(id)
			}
		}()
	}
	if call.DispatchSeq > 0 {
		// **续跑按本次派发重写 owner_seq**（§C.5.1 边界①）：同一个子会话在第 45 轮
		// 被续跑时改的文件必须归到 45 而不是 42——否则回滚到 43 轮时会被一起还原
		//（多还原）。owner_id 不变（仍是顶层）。
		//
		// 失败只记日志：归属是回滚对账的元数据，不该让派发失败（回落上一次派发的
		// owner_seq = 那一批改动归到更早的轮次，回滚会多还原——比派发失败轻）。
		if err := st.SetSnapshotOwner(id, ownerID, call.DispatchSeq); err != nil {
			log.Printf("续跑重写快照归属失败（沿用上次派发的 owner_seq）: %v", err)
		}
	}
	if err := child.AttachTo(st, id); err != nil {
		return nil, "", nil, err
	}
	// **续跑残留的清库**（跨派发 todo 残留修复的主根因，放在 AttachTo 之后——
	// 残留就是 AttachTo 从库里恢复进来的）：主 Agent 没带新清单（call.Todos 空）
	// 时，上一轮定格在子会话行里的旧清单**必须清掉**（落库归零 + 内存归零）
	// ——清单的生命周期锚定「一次派发」，新一轮开跑而 UI/快照注入还顶着上轮
	// 的「全部完成」是虚假进度。模型侧的信息不丢：定格值先捕获进 prevTodos，
	// runDispatch 的 composeTaskMessage 把它的状态写进任务消息（todo-contract.md
	// §2.3 的承诺）。清库失败只记日志（落库落后最坏情况是重启后看到旧清单，
	// 内存已是新起点）。
	if call.Session != "" && len(call.Todos) == 0 {
		if items, ok, err := st.TodosOf(id); err == nil && ok {
			prevTodos = items
			if err := st.SaveTodos(id, nil); err != nil {
				log.Printf("续跑清掉子会话残留清单失败（继续运行）: %v", err)
			}
			child.mu.Lock()
			child.todos = nil
			child.mu.Unlock()
		}
	}
	if err := child.SetWorkDir(workDir); err != nil {
		return nil, "", nil, err
	}
	if err := inheritModel(); err != nil {
		// 继承失败不挡派发：子会话回落 Agent 绑定/default（那是改动前的行为），
		// 比让整次派发失败好——但如实记日志。
		log.Printf("子会话继承父会话模型失败（回落 Agent 绑定/default）: %v", err)
	}
	return child, id, prevTodos, nil
}

// lastAssistantText 取子会话的结论：**最后一条 assistant 消息**的正文。
//
// 为什么不能往回扫到"最近一条有正文的"（2026-09-29 用户实测）：多轮工具循环里模型
// 每轮都会先写一句开场白再发工具调用（"I'll start by …"），那些中间轮的开场白**不是
// 结论**。往回扫会把一句没兑现的承诺当成结论回填——主 Agent 既不知道子 Agent 没做完，
// 又看到"接着这次进度继续时填 session 参数重派"，于是自己又派了一遍（用户实测：第一个
// 子 Agent 没返回结果，主 Agent 拿它的会话 id 重新做了一遍）。
// 最后一条是工具调用轮（正文为空）时如实返回空串：调用方据此报"没有产出结论"，而不是
// 拿一句开场白冒充结果。
func lastAssistantText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}

// dispatchEnvelope 是派发时自动组装的一手上下文包，用来消除多 Agent 失忆与传话失真。
type dispatchEnvelope struct {
	factsFormatted  string
	recentUserMsgs  []string
	parentSessionID string
	siblingLines    []string
	inherited       []inheritedChildReport
}

type inheritedChildReport struct {
	SessionID string
	AgentID   string
	Title     string
	Content   string
	Skipped   string
}

const (
	dispatchRecentUserMaxCount  = 3
	dispatchRecentUserPerMsgMax = 600
	dispatchRecentUserTotalMax  = 1500
	dispatchSiblingIndexMax     = 5
	dispatchInheritMaxCount     = 5
	dispatchInheritMaxRunes     = 16000
)

func clipRunes(s string, max int) (string, bool) {
	r := []rune(s)
	if len(r) <= max {
		return s, false
	}
	return string(r[:max]), true
}

// buildDispatchEnvelope 在派发前抓取一手上下文：
//  1. 当前会话树共享事实账本（新建与续跑均可见最新已实证事实）；
//  2. 父会话近期真实用户原话（仅新建子会话时注入，避免续跑重复塞）；
//  3. 父会话已有的前序子任务索引（仅新建子会话时注入，便于子 Agent 用 session_search 按需翻阅）；
//  4. inherit_from 指定的同会话树子会话最终结论原文直传（严格校验 parent 归属）。
func (s *Session) buildDispatchEnvelope(call tools.DispatchCall, childID string) dispatchEnvelope {
	var env dispatchEnvelope
	if facts := s.loadOwnerFacts(); len(facts) > 0 {
		env.factsFormatted = sessiondata.FormatSessionFacts(facts)
	}

	s.mu.Lock()
	st := s.st
	parentID := s.id
	hist := append([]llm.Message(nil), s.history...)
	s.mu.Unlock()

	env.parentSessionID = parentID
	ownerID := call.OwnerSessionID
	if ownerID == "" {
		ownerID = parentID
	}

	// 新建子会话时附带最近 2~3 条真实用户原话（过滤系统通告与压缩检查点），
	// 让子 Agent 直接看到用户的真实意图与硬约束，减少主 Agent 传话失真。
	if call.Session == "" {
		var collected []string
		for i := len(hist) - 1; i >= 0 && len(collected) < dispatchRecentUserMaxCount; i-- {
			m := hist[i]
			if m.Role != "user" || m.Notice || strings.HasPrefix(m.Content, checkpointPreamble) {
				continue
			}
			txt := strings.TrimSpace(m.Content)
			if txt == "" {
				continue
			}
			if clipped, cut := clipRunes(txt, dispatchRecentUserPerMsgMax); cut {
				txt = clipped + "…（已截断）"
			}
			collected = append(collected, txt)
		}
		// 恢复时间顺序（旧 → 新）并控制总字符预算
		total := 0
		for i := len(collected) - 1; i >= 0; i-- {
			n := len([]rune(collected[i]))
			if total > 0 && total+n > dispatchRecentUserTotalMax {
				continue
			}
			env.recentUserMsgs = append(env.recentUserMsgs, collected[i])
			total += n
		}
	}

	// 查同父会话的子任务元数据，既用于 sibling 索引也用于补齐 inherit_from 标题与角色名。
	siblingByID := map[string]sessiondata.SessionMeta{}
	var siblings []sessiondata.SessionMeta
	if st != nil && parentID != "" {
		if cp, ok := st.(ChildrenPersistence); ok {
			if list, err := cp.ChildrenOf(parentID); err == nil {
				siblings = list
				for _, meta := range list {
					siblingByID[meta.ID] = meta
				}
			}
		}
	}

	if call.Session == "" && len(siblings) > 0 {
		var filtered []sessiondata.SessionMeta
		for _, meta := range siblings {
			if meta.ID == childID {
				continue
			}
			filtered = append(filtered, meta)
		}
		if len(filtered) > dispatchSiblingIndexMax {
			filtered = filtered[len(filtered)-dispatchSiblingIndexMax:]
		}
		for _, meta := range filtered {
			role := meta.AgentID
			if role == "" {
				role = "subagent"
			}
			title := strings.ReplaceAll(strings.TrimSpace(meta.Title), "\n", " ")
			if clipped, cut := clipRunes(title, 80); cut {
				title = clipped + "…"
			}
			env.siblingLines = append(env.siblingLines, fmt.Sprintf("- %s [%s]: %s", meta.ID, role, title))
		}
	}

	// inherit_from 原文直传：校验归属同一会话树后读取最终 assistant 结论。
	if len(call.InheritFrom) > 0 {
		seen := map[string]bool{}
		for _, raw := range call.InheritFrom {
			refID := strings.TrimSpace(raw)
			if refID == "" || seen[refID] {
				continue
			}
			seen[refID] = true
			if len(env.inherited) >= dispatchInheritMaxCount {
				break
			}
			rep := inheritedChildReport{SessionID: refID}
			if meta, ok := siblingByID[refID]; ok {
				rep.AgentID = meta.AgentID
				rep.Title = meta.Title
			}
			if st == nil {
				rep.Skipped = "当前会话未挂载存储，无法读取前序子会话原文"
				env.inherited = append(env.inherited, rep)
				continue
			}
			refParent, err := st.SessionParentID(refID)
			if err != nil {
				rep.Skipped = "子会话不存在或无法读取"
				env.inherited = append(env.inherited, rep)
				continue
			}
			if ownerID != "" && refParent != ownerID {
				rep.Skipped = "非本会话树的子会话，已基于隔离策略跳过"
				env.inherited = append(env.inherited, rep)
				continue
			}
			msgs, err := st.Load(refID)
			if err != nil {
				rep.Skipped = fmt.Sprintf("加载历史失败: %v", err)
				env.inherited = append(env.inherited, rep)
				continue
			}
			body := lastAssistantText(msgs)
			if body == "" {
				rep.Skipped = "该子会话尚无最终文本结论"
				env.inherited = append(env.inherited, rep)
				continue
			}
			if clipped, cut := clipRunes(body, dispatchInheritMaxRunes); cut {
				body = clipped + fmt.Sprintf("\n\n...（结论过长已截断；如需全文请用 session_search(session=%q) 检索）", refID)
			}
			rep.Content = body
			env.inherited = append(env.inherited, rep)
		}
	}

	return env
}

// composeTaskMessage 组任务消息（不含自动上下文包的轻量入口，保留供单测直接调用）。
func composeTaskMessage(call tools.DispatchCall, prevTodos []tools.TodoItem) string {
	return composeTaskMessageWithEnvelope(call, prevTodos, dispatchEnvelope{})
}

// composeTaskMessageWithEnvelope 组完整任务消息（task + 可选背景 + 共享事实账本 +
// 继承的前序子会话原文 + 父会话近期用户原话 + 前序子任务索引 + 清单初稿/上一轮清单）。
func composeTaskMessageWithEnvelope(call tools.DispatchCall, prevTodos []tools.TodoItem, env dispatchEnvelope) string {
	var b strings.Builder
	b.WriteString(call.Task)
	if ctx := strings.TrimSpace(call.Context); ctx != "" {
		b.WriteString("\n\n背景：\n")
		b.WriteString(ctx)
	}
	if env.factsFormatted != "" {
		b.WriteString("\n\n## 当前会话共享事实账本（跨 Agent 互通）\n")
		b.WriteString(env.factsFormatted)
	}
	if len(env.inherited) > 0 {
		b.WriteString("\n\n## 继承的前序子任务结论（原文直传，请核对精确枚举/路径/契约）\n")
		for _, rep := range env.inherited {
			head := rep.SessionID
			if rep.AgentID != "" {
				head += " [" + rep.AgentID + "]"
			}
			if rep.Title != "" {
				t := strings.ReplaceAll(strings.TrimSpace(rep.Title), "\n", " ")
				if clipped, cut := clipRunes(t, 60); cut {
					t = clipped + "…"
				}
				head += " - " + t
			}
			b.WriteString("\n### 来源子会话 " + head + "\n")
			if rep.Skipped != "" {
				b.WriteString("[" + rep.Skipped + "]\n")
			} else {
				b.WriteString(rep.Content + "\n")
			}
		}
	}
	if len(env.recentUserMsgs) > 0 {
		b.WriteString("\n\n## 父会话近期用户原话（供核对真实需求与约束）\n")
		for i, txt := range env.recentUserMsgs {
			fmt.Fprintf(&b, "%d. %s\n", i+1, txt)
		}
	}
	if len(env.siblingLines) > 0 {
		b.WriteString("\n\n## 本会话前序子任务索引")
		if env.parentSessionID != "" {
			fmt.Fprintf(&b, "（父会话 id: %s；如需查细节可用 session_search 指定 session 参数）", env.parentSessionID)
		}
		b.WriteString("\n")
		for _, line := range env.siblingLines {
			b.WriteString(line + "\n")
		}
	}
	if len(call.OwnedPaths) > 0 {
		b.WriteString("\n\n## 并发独占写入边界\n本轮派发仅允许修改以下路径范围内的文件（越界写将被工具层拦截）：" + strings.Join(call.OwnedPaths, "、"))
	}
	if len(call.Todos) > 0 {
		b.WriteString("\n\n任务清单（清单初稿——执行中可按实际进展用 todo 工具修订，每完成一步更新状态）：\n")
		for _, it := range call.Todos {
			b.WriteString("- " + it.Content + "\n")
		}
	} else if call.Session != "" && len(prevTodos) > 0 {
		// 续跑 + 上一轮有定格清单：状态摘要写进任务说明书（格式与主会话轮首注入
		// 同一套口径——N 项全部完成 / N/M 完成带未完成点名）。
		b.WriteString("\n\n[上一轮清单状态] " + dispatchTodoSummary(prevTodos) + "\n")
	}
	return b.String()
}

// dispatchTodoSummary 生成派发结果文本里的清单终态行（主 Agent 验收输入）：
// 全部完成 = 一行 N/M；有残留 = 点名未完成项（让主 Agent 知道子 Agent 没做完什么，
// 而不是只看到一句没兑现的结论——2026-09-29 实测「把开场白当结论」的补强）。
func dispatchTodoSummary(items []tools.TodoItem) string {
	done, act, pend := sessiondata.CountTodoStatus(items)
	head := fmt.Sprintf("子会话清单最终状态：%d/%d 完成", done, len(items))
	if act == 0 && pend == 0 {
		return head + "。"
	}
	var unfinished []string
	for _, it := range items {
		if it.Status != "done" {
			unfinished = append(unfinished, it.Content+"（"+map[string]string{"active": "进行中", "pending": "待办"}[it.Status]+"）")
		}
	}
	return head + "，未完成：" + strings.Join(unfinished, "、")
}

// delegateNames 列出有效委派名单的 id（错误信息用）。
func delegateNames(root *sessiondata.AgentContext) string {
	names := make([]string, 0, len(root.Delegates))
	for _, d := range root.Delegates {
		names = append(names, d.ID)
	}
	if len(names) == 0 {
		return "（空）"
	}
	return strings.Join(names, ", ")
}

// childEvents 是子会话事件的可观测面：捕获子会话的收尾错误、附件以及内核客观执行回执
// （实际改动文件、实际执行命令、写入的共享事实与轮次统计），同时把不该上抛的事件拦下来。
type childEvents struct {
	mu           sync.Mutex
	err          *TurnErrorEvent
	atts         []llm.AttachmentRef
	files        []FileChange
	pendingCalls map[string]childCallMeta
	bashRuns     []childBashRun
	factKeys     []string
	rounds       int
	toolCount    int
	toolErrCount int
}

// addAttachments 登记一次派发期间子会话共享的附件（childEmitter 的
// ToolResultEvent 分支调用；nil 安全——tap 只在捕获错误的场景外也可能为空）。
func (t *childEvents) addAttachments(refs []llm.AttachmentRef) {
	if t == nil || len(refs) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.atts = append(t.atts, refs...)
}

// attachments 取走本次派发登记的全部附件（派发收尾时调用——那时子轮已结束，
// 不会再有事件到达）。
func (t *childEvents) attachments() []llm.AttachmentRef {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	refs := t.atts
	t.atts = nil
	return refs
}

// childEmitter 包装父会话的事件出口：子会话的事件带上 dispatch_id 归属进卡，
// 同时拦掉不该上抛的几类。
//
// 为什么要拦：
//   - SessionStartedEvent：子会话行懒建不该让侧栏切过去（子会话不进侧栏列表）；
//   - TodoUpdatedEvent：清单是会话级状态，子会话的清单属于它自己（主会话的
//     计划条只显示主会话的清单）；
//   - TurnErrorEvent：子会话的错误由 runDispatch 收成 DispatchEndEvent（保持
//     卡内呈现语义，不让它跑到主时间线上当一条独立错误）。
//
// BusyEvent **上抛但带归属**（2026-10-10 用户要「子 Agent 里也要正在生成中的
// 样式」）：带 dispatch_id 的 busy 在前端被两条守卫拦在主时间线之外（reduce 的
// busy 分支与 store 的自动发送边界都跳过带归属的事件），同时经双投进子会话
// 自己的 state——子会话标签页的「生成中」行与停止钮由此出现。主会话自己的
// busy（无归属）语义逐字节不变。
func childEmitter(parent Emitter, dispatchID string, tap *childEvents) Emitter {
	return func(ev Event) {
		switch e := ev.(type) {
		case DeltaEvent:
			e.DispatchID = dispatchID
			parent(e)
		case ToolCallEvent:
			tap.recordToolCall(e)
			e.DispatchID = dispatchID
			parent(e)
		case ToolResultEvent:
			tap.recordToolResult(e)
			e.DispatchID = dispatchID
			// 附件回流（子会话 share_file 等的产物）：登记进 tap——派发收尾时
			// 作为 DispatchResult.Attachments 回传主会话（主时间线渲染附件卡 +
			// 主 Agent 上下文拿到路径）。tap.mu 保护：事件从子会话 goroutine 到达。
			tap.addAttachments(e.Attachments)
			parent(e)
		case TurnDoneEvent:
			tap.recordTurnDone()
			e.DispatchID = dispatchID
			parent(e)
		case CompactedEvent:
			e.DispatchID = dispatchID
			parent(e)
		case CompactingEvent:
			// 子会话的压缩开始/结束信号：带归属上抛（照 CompactedEvent 同款）——
			// 前端双投进子会话自己的 compacting 态，主会话侧按 dispatch_id 过滤。
			e.DispatchID = dispatchID
			parent(e)
		case BusyEvent:
			e.DispatchID = dispatchID
			parent(e)
		case UserMsgEvent:
			// 子会话的任务说明书（SendWait 发进去的 user 消息）与注入通告：带归属
			// 上抛。前端把它画进子会话标签页的实时流——续跑的第二轮没有这条的话，
			// 用户在子会话页里看不出「新一轮开始了」（2026-12 用户报）。
			// 主时间线不画它（dispatch 卡 = 一行摘要，前端按 dispatch_id 过滤）。
			e.DispatchID = dispatchID
			parent(e)
		case FilesChangedEvent:
			tap.recordFilesChanged(e.Files)
			parent(e)
		case TurnErrorEvent:
			tap.mu.Lock()
			errCopy := e
			tap.err = &errCopy
			tap.mu.Unlock()
		case TodoUpdatedEvent:
			// todo 契约（批②）：子会话的清单更新**带归属上抛**——主时间线据此
			// 实时更新派发卡上的进度徽标（N done · M 进行）；子会话页由既有双投
			// 吃到（reduceSessionStates 按 dispatch_id 双写，前端零新机制）。
			// 清单本身仍归子会话自己（主会话的计划条不显示子会话的清单——
			// 那是它的会话级状态），上抛的只是「这个派发的进度」。
			e.DispatchID = dispatchID
			parent(e)
		case SessionStartedEvent, TitleRenamedEvent, DispatchStartEvent, DispatchEndEvent, ConfirmRequestEvent:
			// 不上抛：确认由父会话代理时发、start/end 由派发方自己发
		}
	}
}
