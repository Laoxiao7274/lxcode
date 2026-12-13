// 工具调用的执行与落历史：权限门（白名单/strict/确认）、并行 dispatch、
// 结果回填（含取消时的合成结果，配对不变量见 §2.2）。

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/hooks"
	"github.com/moyunteng/lxcode/internal/jsonrepair"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// confirmForcedAutoNames 是 auto 档也强制弹确认门的工具名单（ConfirmForced
// 例外口的消费者名单）：机制在 tools 层（Def.ConfirmForced），这里显式点名——
// 不是「有回调就弹」（bash 也带回调但按 2026-10 拍板 auto 档不弹），防误伤。
var confirmForcedAutoNames = map[string]bool{
	tools.ProjectCreateToolName: true,
}

// confirmForcedAuto 报告该工具在 auto 档是否仍弹强制确认门。
func confirmForcedAuto(name string) bool { return confirmForcedAutoNames[name] }

// runTools 执行本轮工具调用，按权限模式门控：
//   - strict 只读：变更类工具（IsMutating）直接拒绝，错误回填模型
//   - auto 完全访问：高危跳过确认门
//   - confirm（默认）：高危先确认（现行语义）
//
// 权限档**每个工具调用现读**（s.LiveApproval），不是开轮时的快照：用户中途
// 改档要立刻作用于正在跑的这一轮。读在循环体内而不是函数开头，是因为同一批
// 调用里前一条挂起确认被"切到 auto"放行后，本批后续调用必须已经按新档判定——
// 否则用户会看到「刚点了完全放开，它又弹一张」。
//
// Agent 白名单之外的调用直接拒绝（错误自解释——模型看到的工具清单
// 已按白名单过滤，正常不会越界；这里是防御层）。
// dispatchID 非空 = 子 Agent 执行（事件带归属）；写目标经 sink 抽象
// （主轮 = s.append 进会话历史并落库；子轮 = 写局部历史，隔离）。
// ownerSessionID 是**发起调度的会话**的 id（子会话续跑归属校验用——runTools
// 不知道调用方是谁，父会话 id 在这里显式传）。返回 false 表示被取消。
// fileChanges 收集文件改动供轮末产物汇总。
func (s *Session) runTools(ctx context.Context, calls []llm.ToolCall, fileChanges *[]FileChange, ac *sessiondata.AgentContext, dispatchID string, anchor int64, sink func(llm.Message), ownerSessionID string) (ok bool, allErrors bool) {
	allowed := toolSet(s.effectiveAgentTools(ac))
	finished := make([]bool, len(calls))
	dispatched := make([]toolOutcome, len(calls))
	type dispatchJob struct {
		idx  int
		call tools.DispatchCall
	}
	var dispatches []dispatchJob
	type runTaskJob struct {
		idx   int
		call  tools.RunTaskCall
		tcID  string
		abort bool
	}
	var runTasks []runTaskJob
	type readJob struct {
		idx int
		tc  llm.ToolCall
	}
	var readJobs []readJob

	errCount := 0
	totalCount := len(calls)
	hr := s.hooksRunner()
	agentID := agentIDOf(ac)
	workDir := tools.WorkDir(ctx)
	sid := s.SessionID()

	runPostHook := func(tc llm.ToolCall, out string, isErr bool) string {
		if hr == nil {
			return out
		}
		hres := hr.Run(ctx, hooks.Payload{
			Event: hooks.EventPostToolUse, SessionID: sid, AgentID: agentID,
			WorkDir: workDir, ToolName: tc.Function.Name, Arguments: tc.Function.Arguments,
			Output: out, IsError: isErr,
		})
		if hres.Feedback != "" {
			return out + "\n\n[Hook 反馈]\n" + hres.Feedback
		}
		return out
	}

	flushReadBatch := func() {
		if len(readJobs) == 0 {
			return
		}
		if len(readJobs) == 1 {
			j := readJobs[0]
			readJobs = nil
			started := time.Now()
			collector := &tools.AttachmentCollector{}
			images := &tools.ImageCollector{}
			execCtx := tools.WithImageCollector(tools.WithAttachmentCollector(ctx, collector), images)
			out := s.tools.Execute(execCtx, j.tc)
			isErr := strings.HasPrefix(out, "错误: ")
			out = runPostHook(j.tc, out, isErr)
			if hint := s.sessionRepeat.observe(j.tc.Function.Name, j.tc.Function.Arguments); hint != "" {
				out = hint + "\n" + out
			}
			if isErr {
				errCount++
			}
			s.finishToolCall(j.tc, out, "", "", isErr, msSince(started), collector.Take(), images.Take(), fileChanges, dispatchID, sink)
			finished[j.idx] = true
			return
		}
		batch := readJobs
		readJobs = nil
		type readRes struct {
			out        string
			isErr      bool
			durationMs int64
			atts       []llm.AttachmentRef
			imgs       []llm.ImageRef
		}
		results := make([]readRes, len(batch))
		var wg sync.WaitGroup
		for k, j := range batch {
			wg.Add(1)
			go func(k int, j readJob) {
				defer wg.Done()
				started := time.Now()
				collector := &tools.AttachmentCollector{}
				images := &tools.ImageCollector{}
				execCtx := tools.WithImageCollector(tools.WithAttachmentCollector(ctx, collector), images)
				out := s.tools.Execute(execCtx, j.tc)
				isErr := strings.HasPrefix(out, "错误: ")
				out = runPostHook(j.tc, out, isErr)
				if hint := s.sessionRepeat.observe(j.tc.Function.Name, j.tc.Function.Arguments); hint != "" {
					out = hint + "\n" + out
				}
				results[k] = readRes{
					out: out, isErr: isErr, durationMs: msSince(started),
					atts: collector.Take(), imgs: images.Take(),
				}
			}(k, j)
		}
		wg.Wait()
		for k, j := range batch {
			if ctx.Err() != nil {
				return
			}
			r := results[k]
			if r.isErr {
				errCount++
			}
			s.finishToolCall(j.tc, r.out, "", "", r.isErr, r.durationMs, r.atts, r.imgs, fileChanges, dispatchID, sink)
			finished[j.idx] = true
		}
	}

	for i, tc := range calls {
		policy := tools.Approval(s.LiveApproval())
		if ctx.Err() != nil {
			flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
			s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
			return false, false
		}
		if allowed != nil && !allowed[tc.Function.Name] && tc.Function.Name != tools.ToolSearchToolName {
			flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
			reject := fmt.Sprintf(
				"错误: 工具 %s 不在本 Agent 的白名单内（可用: %s）。如需该能力，请让用户在 Agent 组装里勾选。",
				tc.Function.Name, strings.Join(s.effectiveAgentTools(ac), ", "))
			errCount++
			s.finishToolCall(tc, reject, "", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
			finished[i] = true
			continue
		}
		// 模型直接调用延迟动态工具时自动激活到本会话，无需额外一轮 tool_search。
		if s.tools.IsDynamic(tc.Function.Name) {
			s.mu.Lock()
			if s.activatedTools == nil {
				s.activatedTools = make(map[string]bool)
			}
			s.activatedTools[tc.Function.Name] = true
			s.mu.Unlock()
		}
		// PreToolUse 确定性钩子（在权限确认与执行之前硬校验，exit 2 或 decision="block" 拦截）。
		if hr != nil {
			if hres := hr.Run(ctx, hooks.Payload{
				Event: hooks.EventPreToolUse, SessionID: sid, AgentID: agentID,
				WorkDir: workDir, ToolName: tc.Function.Name, Arguments: tc.Function.Arguments,
			}); hres.Blocked {
				flushReadBatch()
				errCount++
				s.finishToolCall(tc, "错误: [Hook 拦截] "+hres.Reason, "", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
				finished[i] = true
				continue
			}
		}
		if policy == tools.ApprovalStrict && s.tools.IsMutating(tc.Function.Name) {
			flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
			reject := fmt.Sprintf(
				"错误: 当前为只读模式（strict），已禁用 %s。请改用 read_file / search 等读取类工具，或提示用户切换权限模式。",
				tc.Function.Name)
			errCount++
			s.finishToolCall(tc, reject, "", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
			finished[i] = true
			continue
		}
		{
			var prompt string
			if policy != tools.ApprovalAuto {
				prompt = s.tools.Confirm(ctx, tc)
			} else if confirmForcedAuto(tc.Function.Name) {
				prompt = s.tools.ConfirmForced(ctx, tc)
			}
			if prompt != "" {
				flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
				req := &ConfirmRequest{
					ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments, Prompt: prompt,
					DispatchID: dispatchID,
				}
				out, ok := s.awaitConfirm(ctx, req)
				if !ok {
					s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
					return false, false
				}
				if !out.Allow {
					errCount++
					s.finishToolCall(tc,
						"用户拒绝了这次工具调用（未执行）。请改用其他方式完成任务，或向用户说明需要该操作的原因。",
						"", "用户拒绝执行", true, 0, nil, nil, fileChanges, dispatchID, sink)
					finished[i] = true
					continue
				}
			}
		}
		if tc.Function.Name == tools.DispatchToolName {
			flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
			var p struct {
				Agent       string                 `json:"agent"`
				Task        string                 `json:"task"`
				Context     string                 `json:"context"`
				Session     string                 `json:"session"`
				InheritFrom []string               `json:"inherit_from"`
				OwnedPaths  []string               `json:"owned_paths"`
				Isolate     bool                   `json:"isolate"`
				Todos       []sessiondata.TodoItem `json:"todos"`
			}
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &p); err != nil {
				errCount++
				s.finishToolCall(tc,
					fmt.Sprintf("错误: %s 参数解析失败: %v", tools.DispatchToolName, err),
					"", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
				finished[i] = true
				continue
			}
			dispatches = append(dispatches, dispatchJob{idx: i, call: tools.DispatchCall{
				DispatchID: tc.ID, Agent: p.Agent, Task: p.Task, Context: p.Context,
				Session: p.Session, InheritFrom: p.InheritFrom, OwnedPaths: p.OwnedPaths, Isolate: p.Isolate, Todos: p.Todos,
				DispatchSeq:    anchor,
				OwnerSessionID: ownerSessionID,
			}})
			continue
		}
		if tc.Function.Name == tools.RunTaskToolName {
			flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
			var p tools.RunTaskCall
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &p); err != nil {
				errCount++
				s.finishToolCall(tc,
					fmt.Sprintf("错误: %s 参数解析失败: %v", tools.RunTaskToolName, err),
					"", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
				finished[i] = true
				continue
			}
			if p.ProjectID == "" || p.Task == "" {
				errCount++
				s.finishToolCall(tc,
					fmt.Sprintf("错误: %s 必须提供 project_id 与 task（project_id 必须是用户明确指到的项目，不确定先问）", tools.RunTaskToolName),
					"", "", true, 0, nil, nil, fileChanges, dispatchID, sink)
				finished[i] = true
				continue
			}
			runTasks = append(runTasks, runTaskJob{idx: i, call: p, tcID: tc.ID})
			continue
		}
		// 连续的无副作用只读工具自动攒批并发执行，大幅提速多文件勘察。
		if !s.tools.IsMutating(tc.Function.Name) &&
			tc.Function.Name != tools.AskUserToolName &&
			tc.Function.Name != "todo" &&
			tc.Function.Name != tools.SessionFactToolName &&
			tc.Function.Name != tools.TaskBoardToolName &&
			tc.Function.Name != tools.AgentMessageToolName &&
			tc.Function.Name != tools.MemoryToolName &&
			tc.Function.Name != tools.ToolSearchToolName {
			readJobs = append(readJobs, readJob{idx: i, tc: tc})
			continue
		}
		flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}
		started := time.Now()
		collector := &tools.AttachmentCollector{}
		images := &tools.ImageCollector{}
		execCtx := tools.WithImageCollector(tools.WithAttachmentCollector(ctx, collector), images)
		out := s.tools.Execute(execCtx, tc)
		isErr := strings.HasPrefix(out, "错误: ")
		out = runPostHook(tc, out, isErr)
		if !isErr {
			s.turnCounters.add(anchor, countExternal(tc.Function.Name, s.tools.IsMutating(tc.Function.Name), out))
		} else {
			errCount++
		}
		if hint := s.sessionRepeat.observe(tc.Function.Name, tc.Function.Arguments); hint != "" {
			out = hint + "\n" + out
		}
		s.finishToolCall(tc, out, "", "", isErr, msSince(started), collector.Take(), images.Take(), fileChanges, dispatchID, sink)
		finished[i] = true
	}
	flushReadBatch()
	if ctx.Err() != nil {
		s.sinkSkippedToolResults(sink, pendingCalls(calls, finished), dispatchID, skippedCancelNote)
		return false, false
	}

	if len(dispatches) > 0 {
		execOne := func(j dispatchJob) {
			started := time.Now()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("派发子会话 panic（已转为失败工具结果，进程继续运行）: %v\n%s",
						r, debug.Stack())
					dispatched[j.idx] = toolOutcome{
						result:  fmt.Sprintf("错误: 派发的子任务因内部错误中断（%v）", r),
						isError: true, executed: true, durationMs: msSince(started),
					}
				}
			}()
			res := s.runDispatch(ctx, j.call)
			elapsed := msSince(started)
			out := res.Output
			footer := ""
			if res.SessionID != "" {
				footer = fmt.Sprintf("\n\n[子会话 id: %s —— 本轮已完成；不要同轮重复派同一问题。若后续在同一主题上追问、深挖或交叉核对，优先填进 session 参数续跑以保留上下文；跨角色移交（如调研→编码/测试）时可将其填入 inherit_from 原文直传]", res.SessionID)
			}
			if hint := s.sessionRepeat.observe(tools.DispatchToolName, calls[j.idx].Function.Arguments); hint != "" {
				out = hint + "\n" + out
			}
			s.turnCounters.add(anchor, res.ExternalCount)
			dispatched[j.idx] = toolOutcome{result: out, footer: footer, isError: res.IsError, executed: true, durationMs: elapsed, attachments: res.Attachments}
		}

		// 读全并行、写防互踩：只读子任务（如多个 researcher）恒全速并发；
		// 同批存在 >=2 个写类子任务（白名单含 edit/write_file）时，仅当全部显式声明了互不重叠的
		// owned_paths 才并行，否则自动串行化写类任务（仍与只读任务并发），防止同工作目录互相覆盖。
		var parallelJobs []dispatchJob
		var writeJobs []dispatchJob
		for _, j := range dispatches {
			if j.call.Isolate {
				// isolate=true 使用独立临时 git worktree，安全真并行写码
				parallelJobs = append(parallelJobs, j)
				continue
			}
			if ac, err := s.resolveAgent(j.call.Agent); err == nil && isWriteAgent(ac) {
				writeJobs = append(writeJobs, j)
			} else {
				parallelJobs = append(parallelJobs, j)
			}
		}
		s.mu.Lock()
		wd := s.workDir
		s.mu.Unlock()
		writeCalls := make([]tools.DispatchCall, 0, len(writeJobs))
		for _, j := range writeJobs {
			writeCalls = append(writeCalls, j.call)
		}
		serializeWrites := len(writeJobs) > 1 && !writeDispatchPathsDisjoint(wd, writeCalls)
		if !serializeWrites {
			parallelJobs = append(parallelJobs, writeJobs...)
			writeJobs = nil
		}

		var wg sync.WaitGroup
		for _, j := range parallelJobs {
			wg.Add(1)
			go func(j dispatchJob) {
				defer wg.Done()
				execOne(j)
			}(j)
		}
		if len(writeJobs) > 0 {
			wg.Add(1)
			go func(seq []dispatchJob) {
				defer wg.Done()
				for _, j := range seq {
					if ctx.Err() != nil {
						dispatched[j.idx] = toolOutcome{result: skippedCancelNote, isError: true, executed: true}
						continue
					}
					j.call.SerializedWrite = true
					execOne(j)
				}
			}(writeJobs)
		}
		wg.Wait()
	}

	if len(runTasks) > 0 {
		execOneRunTask := func(j runTaskJob) {
			started := time.Now()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("run_task 子会话 panic（已转为失败工具结果，进程继续运行）: %v\n%s",
						r, debug.Stack())
					dispatched[j.idx] = toolOutcome{
						result:  fmt.Sprintf("错误: 项目任务因内部错误中断（%v）", r),
						isError: true, executed: true, durationMs: msSince(started),
					}
				}
			}()
			res, err := s.runProjectTaskCall(ctx, j.call, j.tcID)
			out := res.Output
			if out == "" && err != nil {
				out = err.Error()
			}
			if hint := s.sessionRepeat.observe(tools.RunTaskToolName, calls[j.idx].Function.Arguments); hint != "" {
				out = hint + "\n" + out
			}
			elapsed := msSince(started)
			s.turnCounters.add(anchor, res.ExternalCount)
			dispatched[j.idx] = toolOutcome{
				result: out, isError: res.IsError || err != nil, executed: true,
				durationMs: elapsed, attachments: res.Attachments,
			}
		}

		// 与 agent_dispatch 同一条「读全并行、同项目写防互踩」调度纪律：
		// 只读任务与跨项目写任务全部并发；同项目 >=2 个写类任务仅当全部声明互不重叠的
		// owned_paths 才并发，否则按项目分桶串行执行（不同项目之间仍全速并发）。
		var parallelRT []runTaskJob
		writesByProj := map[string][]runTaskJob{}
		projDirs := map[string]string{}
		s.mu.Lock()
		st := s.st
		s.mu.Unlock()
		for _, j := range runTasks {
			if j.call.Isolate {
				parallelRT = append(parallelRT, j)
				continue
			}
			aid := j.call.Agent
			if aid == "" {
				aid = s.defaultProjectAgent()
			}
			ac, err := s.resolveAgent(aid)
			if err != nil || !isWriteAgent(ac) {
				parallelRT = append(parallelRT, j)
				continue
			}
			projKey := strings.ToLower(strings.TrimSpace(j.call.ProjectID))
			if st != nil && j.call.ProjectID != "" {
				if meta, ok, merr := st.ProjectByID(j.call.ProjectID); merr == nil && ok {
					projKey = meta.ID
					projDirs[projKey] = meta.Path
				} else if byName, nerr := st.ProjectsByName(j.call.ProjectID); nerr == nil && len(byName) == 1 {
					projKey = byName[0].ID
					projDirs[projKey] = byName[0].Path
				}
			}
			writesByProj[projKey] = append(writesByProj[projKey], j)
		}

		var serialBuckets [][]runTaskJob
		for projKey, jobs := range writesByProj {
			if len(jobs) <= 1 {
				parallelRT = append(parallelRT, jobs...)
				continue
			}
			dcalls := make([]tools.DispatchCall, 0, len(jobs))
			for _, j := range jobs {
				dcalls = append(dcalls, tools.DispatchCall{OwnedPaths: j.call.OwnedPaths})
			}
			if writeDispatchPathsDisjoint(projDirs[projKey], dcalls) {
				parallelRT = append(parallelRT, jobs...)
			} else {
				serialBuckets = append(serialBuckets, jobs)
			}
		}

		var wg sync.WaitGroup
		for _, j := range parallelRT {
			wg.Add(1)
			go func(j runTaskJob) {
				defer wg.Done()
				execOneRunTask(j)
			}(j)
		}
		for _, bucket := range serialBuckets {
			wg.Add(1)
			go func(seq []runTaskJob) {
				defer wg.Done()
				for _, j := range seq {
					if ctx.Err() != nil {
						dispatched[j.idx] = toolOutcome{result: skippedCancelNote, isError: true, executed: true}
						continue
					}
					j.call.SerializedWrite = true
					execOneRunTask(j)
				}
			}(bucket)
		}
		wg.Wait()
	}

	for _, j := range dispatches {
		if !dispatched[j.idx].executed {
			continue
		}
		if dispatched[j.idx].isError {
			errCount++
		}
		s.finishToolCall(calls[j.idx], dispatched[j.idx].result, dispatched[j.idx].footer, dispatched[j.idx].uiText,
			dispatched[j.idx].isError, dispatched[j.idx].durationMs,
			dispatched[j.idx].attachments, nil, fileChanges, dispatchID, sink)
		finished[j.idx] = true
	}
	for _, j := range runTasks {
		if !dispatched[j.idx].executed {
			continue
		}
		if dispatched[j.idx].isError {
			errCount++
		}
		s.finishToolCall(calls[j.idx], dispatched[j.idx].result, dispatched[j.idx].footer, dispatched[j.idx].uiText,
			dispatched[j.idx].isError, dispatched[j.idx].durationMs,
			dispatched[j.idx].attachments, nil, fileChanges, dispatchID, sink)
		finished[j.idx] = true
	}
	return true, totalCount > 0 && errCount == totalCount
}

func (s *Session) finishToolCall(tc llm.ToolCall, result, footer, uiText string, isError bool, durationMs int64, atts []llm.AttachmentRef, imgs []llm.ImageRef, fileChanges *[]FileChange, dispatchID string, sink func(llm.Message)) {
	if !isError {
		collectFileChange(fileChanges, tc, result)
	}
	result = boundToolOutput(s.SessionID(), tc.ID, tc.Function.Name, result, footer)
	if uiText == "" {
		uiText = result
	}
	sink(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: result, DurationMs: durationMs, Attachments: atts, Images: imgs})
	s.emit(ToolResultEvent{
		ID: tc.ID, Name: tc.Function.Name, Content: uiText,
		IsError: isError, DispatchID: dispatchID, Attachments: atts,
	})
}

// pendingCalls 收集还没落结果的调用（按原下标顺序）——取消时给它们补合成结果。
// 为什么不能只从断点往后取：并行 dispatch 之前登记、还没轮到跑的调用也在断点之前。
func pendingCalls(calls []llm.ToolCall, finished []bool) []llm.ToolCall {
	var out []llm.ToolCall
	for i := range calls {
		if !finished[i] {
			out = append(out, calls[i])
		}
	}
	return out
}

// toolOutcome 是一次工具调用的结果：正文落历史、短文案发事件（空 = 用正文）、
// 是否错误、是否真的执行过（取消中断的没执行 → 补合成结果）、执行耗时（会话统计用）。
type toolOutcome struct {
	result     string
	footer     string
	uiText     string
	isError    bool
	executed   bool
	durationMs int64
	// attachments 是子会话共享到对话的附件（dispatch 回流的展示元数据）。
	attachments []llm.AttachmentRef
}

// 未执行调用的合成结果文案（取消与流式失败两条路径的口径）。写成常量是为了
// 单测能按语义断言，而不是按某处拼出来的字符串。
const (
	skippedCancelNote  = "已取消，未执行——用户中断了这次生成。需要时请重新发起该调用。"
	skippedFailureNote = "本轮生成失败，该调用未执行。需要时请重新发起。"
)

// sinkSkippedToolResults 给「不会执行」的调用补上合成结果。
//
// 为什么必须补：历史里 assistant 声明的每个 tool_call 都要有配对的 tool 结果。
// 缺配对不只是"不好看"——严格端点会直接 400 拒收整轮（assistant 的 tool_calls
// 必须有配对结果），而且 AnalyzeToolPairing 的游标在缺配对处之后再不平衡，
// 压缩的切点会永久卡在它之前：那个会话从此再也压不动，上下文一路涨到撞窗口。
// 取消（用户点停止）与流式失败两条路径共用这一份补齐逻辑——理由与「工具被拒绝
// 也要回填结果」完全相同（见上面白名单/strict/用户拒绝三处的同款写法）。
//
// **合成结果落在历史末尾**（append 语义）：结果与调用之间隔着若干条消息也是
// 合法的——配对判定按 id 不按相邻性（toolpair.go 的 consumeID），严格端点也
// 只要求每个 id 有对应结果、不要求它紧跟调用。压缩入口的自愈（panic_repair.go
// 的 repairUnpairedAtCompaction）依赖这一点：存量悬空调用的结果补在末尾即可，
// 不需要把结果插回调用原位（那要重建整段历史，成本与风险都不值得）。
func (s *Session) sinkSkippedToolResults(sink func(llm.Message), calls []llm.ToolCall, dispatchID, note string) {
	for _, tc := range calls {
		sink(llm.Message{Role: "tool", ToolCallID: tc.ID, Content: note})
		s.emit(ToolResultEvent{
			ID: tc.ID, Name: tc.Function.Name, Content: note, IsError: true, DispatchID: dispatchID,
		})
	}
}

// sanitizeToolCallArgs 保证写进历史的工具调用参数是合法 JSON。
//
// 为什么必须在写边界做（2026-09-23 线上事故）：模型输出被 max_tokens 截断时，
// arguments 会是半截 JSON（字符串与括号都没闭合）。这种消息一旦落进历史，之后
// **每一次**请求都会在组装阶段被端点适配器拒绝（anthropic 适配器对此是硬校验：
// `工具 X 的 arguments 不是合法 JSON`）——整个会话永久发不出请求，用户只能新开
// 会话。与「取消时补配对」是同一类不变量：历史必须始终良构。
//
// 策略：先保守修复（internal/jsonrepair，与 tools / llm 适配器同一份实现），
// 修不动就降级成 "{}"。**不删调用**——删掉会让它的结果变成孤儿 tool 消息（配对
// 不变量更硬），降级成空参数至少保住结构合法，模型也能看出参数丢了。where 只用于
// 日志（说明是哪条路径修的）。
func sanitizeToolCallArgs(calls []llm.ToolCall, where string) {
	for i := range calls {
		args := calls[i].Function.Arguments
		if strings.TrimSpace(args) == "" || json.Valid([]byte(args)) {
			continue
		}
		next, how := "{}", "降级为空参数"
		if repaired, ok := jsonrepair.Repair(args); ok {
			next, how = repaired, "保守补全"
		}
		calls[i].Function.Arguments = next
		log.Printf("工具调用参数不是合法 JSON，写历史前已%s：%s（%s，原参数 %d 字节）",
			how, calls[i].Function.Name, where, len(args))
	}
}

// collectFileChange 从 edit/write_file 调用提取改动摘要（同文件多次改动
// 逐步合并——产物卡按文件聚合，行数累计，diff 追加最新块）。
func collectFileChange(out *[]FileChange, tc llm.ToolCall, _ string) {
	var path, oldStr, newStr string
	switch tc.Function.Name {
	case "edit":
		var a struct {
			Path      string `json:"path"`
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		}
		if json.Unmarshal([]byte(tc.Function.Arguments), &a) != nil || a.Path == "" {
			return
		}
		path, oldStr, newStr = a.Path, a.OldString, a.NewString
	case "write_file":
		var a struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if json.Unmarshal([]byte(tc.Function.Arguments), &a) != nil || a.Path == "" {
			return
		}
		path, newStr = a.Path, a.Content
	default:
		return
	}
	added, deleted := 0, 0
	if oldStr != "" {
		deleted = len(strings.Split(strings.TrimSuffix(oldStr, "\n"), "\n"))
	}
	if newStr != "" {
		added = len(strings.Split(strings.TrimSuffix(newStr, "\n"), "\n"))
	}
	var diff strings.Builder
	diff.WriteString("@@ " + path + "\n")
	for _, l := range strings.Split(oldStr, "\n") {
		diff.WriteString("-" + l + "\n")
	}
	for _, l := range strings.Split(newStr, "\n") {
		diff.WriteString("+" + l + "\n")
	}
	// 同文件合并：行数累计 + diff 换块
	for i := range *out {
		if (*out)[i].Path == path {
			(*out)[i].Added += added
			(*out)[i].Deleted += deleted
			(*out)[i].Diff += "\n" + diff.String()
			return
		}
	}
	*out = append(*out, FileChange{Path: path, Added: added, Deleted: deleted, Diff: diff.String()})
}
