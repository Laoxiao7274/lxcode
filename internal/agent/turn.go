// 一轮生成的回合循环：压缩触发、流式调用、上下文计账。
// 与 tools.go 的分工：这里只负责「调用模型并处理流事件」，工具的执行在 tools.go。

package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/moyunteng/lxcode/internal/config"
	"github.com/moyunteng/lxcode/internal/hooks"
	"github.com/moyunteng/lxcode/internal/llm"
	"github.com/moyunteng/lxcode/internal/sessiondata"
	"github.com/moyunteng/lxcode/internal/tools"
)

// SystemNoticePrefix 标注「这条消息是系统对模型的注记，不是用户说的，也不要给用户
// 看」——前端按它识别后**不渲染任何块**（用户气泡与提示条都不出），模型侧照常入
// 历史/注入/落库（与 protocol.JobNoticePrefix、agent.RepeatNoticePrefix 同一套
// 文本前缀机制，见 notify.go）。常量放在 agent 而不是 protocol：分层守卫禁止
// agent import protocol（AGENTS.md §4），与 RepeatNoticePrefix 同一条理由；前端的
// 同名常量由 frontend/tests 的对照测试钉住逐字一致。
const SystemNoticePrefix = "[系统通告] "

// userAbortedNotice 是「用户主动停止」时入队的通告（turn.go 的 aborted 分支 /
// dispatch.go 的取消分支）：模型必须知道这轮是被用户停的——半截回答不是完整
// 结论，不要自行续写，等用户的下一条指示。文案用中性的「生成被用户中断」，
// 不区分「用户停的是本会话」与「用户停了父轮导致本子会话连带被停」：
// 对模型来说两者的行动指令一致（停下、别续写、听下一条指示），强分没有收益。
//
// 带 SystemNoticePrefix：对用户隐藏（不渲染成用户气泡/提示条），模型照常可见——
// 三处入队写点（runTurn 的 aborted 分支 + dispatch.go 的三个取消分支）都用本
// 常量，前缀在这里拼一次即全覆盖。
const userAbortedNotice = SystemNoticePrefix + "用户中断了这次生成（刚才算到一半的回答没有完成）。不要自行续写或重试刚才的任务；等用户的下一条指示，按新指示行动。"

const (
	// defaultReasoningMaxOutputTokens 思考模型未配置 max_output_tokens 时的默认输出上限：
	// 推理 token 与正文共享 max_tokens，缺省不传会被部分代理静默卡在 4096 导致思考未收敛就截断。
	defaultReasoningMaxOutputTokens = 32768
	// defaultStandardMaxOutputTokens 非思考模型未配置 max_output_tokens 时的默认输出上限。
	defaultStandardMaxOutputTokens = 8192
)

// effectiveMaxOutputTokens 解析请求应发送的输出上限：用户显式配置优先；未配置时按模型是否具备
// reasoning 能力给全局最优默认值，并按已知上下文窗口的 1/4 钳制以防小窗口模型超限。
func effectiveMaxOutputTokens(m config.ModelConfig) int {
	if m.MaxOutputTokens > 0 {
		return m.MaxOutputTokens
	}
	target := defaultStandardMaxOutputTokens
	if m.Capabilities.Reasoning {
		target = defaultReasoningMaxOutputTokens
	}
	if m.ContextWindow > 0 {
		if capByWin := m.ContextWindow / 4; capByWin > 0 && target > capByWin {
			target = capByWin
		}
	}
	return target
}

type llmClientKey struct {
	baseURL     string
	apiKey      string
	model       string
	format      string
	streamTools bool
	promptCache int8 // -1=nil(auto), 0=false, 1=true
}

var (
	llmClientCacheMu sync.RWMutex
	llmClientCache   = map[llmClientKey]*llm.Client{}
)

func getOrCreateLLMClient(m config.ModelConfig) (*llm.Client, error) {
	var pc int8 = -1
	if m.Capabilities.PromptCache != nil {
		if *m.Capabilities.PromptCache {
			pc = 1
		} else {
			pc = 0
		}
	}
	key := llmClientKey{
		baseURL:     m.BaseURL,
		apiKey:      m.APIKey,
		model:       m.Model,
		format:      m.EffectiveFormat(),
		streamTools: m.Capabilities.StreamTools,
		promptCache: pc,
	}
	llmClientCacheMu.RLock()
	if c, ok := llmClientCache[key]; ok {
		llmClientCacheMu.RUnlock()
		return c, nil
	}
	llmClientCacheMu.RUnlock()

	c, err := llm.New(llm.Config{
		BaseURL:     m.BaseURL,
		APIKey:      m.APIKey,
		Model:       m.Model,
		Format:      key.format,
		StreamTools: m.Capabilities.StreamTools,
		PromptCache: m.Capabilities.PromptCache,
	})
	if err != nil {
		return nil, err
	}
	llmClientCacheMu.Lock()
	if len(llmClientCache) >= 64 {
		clear(llmClientCache)
	}
	llmClientCache[key] = c
	llmClientCacheMu.Unlock()
	return c, nil
}

// streamWithLLM 默认 LLM 调用：按配置缓存复用 llm.Client，经 ChatAuto
// （anthropic 永远流式；openai 带工具默认走非流式回放，见 llm.ChatAuto 注释——
// 该策略来自真机端点实测：部分 openai 兼容端点的流式会丢 tool_calls；
// capabilities.stream_tools 显式开启的模型走流式直通，GLM-5.3-Flash 实测可用）。
func streamWithLLM(ctx context.Context, m config.ModelConfig, msgs []llm.Message, opts []llm.Option) (<-chan llm.StreamEvent, error) {
	client, err := getOrCreateLLMClient(m)
	if err != nil {
		return nil, err
	}
	return client.ChatAuto(ctx, msgs, opts...)
}

// idleDeadlineOverride 是 idle 看门狗时值的测试钩子：单测注入毫秒级 deadline
// （真实配置域是分钟，等不动）。nil = 生产路径（deadline = N 分钟）。
var idleDeadlineOverride func(minutes int) time.Duration

func streamIdleTimeoutOf(minutes int) time.Duration {
	if idleDeadlineOverride != nil {
		return idleDeadlineOverride(minutes)
	}
	return time.Duration(minutes) * time.Minute
}

// drainDeadline 是用户取消后排空模式的兜底上限：适配器约定「取消后必发终态」，
// 但挂死的端点不兑现——排空超过这个时长仍无终态/关流就强制收尾（busy 复位、
// errDrainTimeout 呈人话）。取 30s：远大于正常适配器的收尾延迟（毫秒级），
// 又远小于用户「点了停止还被卡住」的容忍线。
const drainDeadline = 30 * time.Second

// drainDeadlineForTest 是排空兜底时值的测试钩子（nil = 生产路径用 drainDeadline）。
// 单测等不动 30s，注入毫秒级值——收尾路径与生产共用同一份代码。
var drainDeadlineForTest func() time.Duration

func drainDeadlineOf() time.Duration {
	if drainDeadlineForTest != nil {
		return drainDeadlineForTest()
	}
	return drainDeadline
}

// streamIdleNote 是流式 idle 看门狗中断时的错误文案（X 分钟无任何流事件）。
// 走 runTurn 的错误路径：partial 保留、busy 复位、TurnError 到前端——用户看到
// 的是「这一轮被看门狗掐了」，而不是「怎么发都没用」（busy 假死的链路根因）。
func streamIdleNote(minutes int) string {
	return fmt.Sprintf("生成无响应，已中断（%d 分钟无输出；可在设置里调整流式空闲超时）", minutes)
}

// idleWatchdogError 标记「本轮被 idle 看门狗中断」：runTurn 的错误分支用它区分
// 「用户取消」（aborted 语义——入队「用户中断」被动通告）与「端点挂死被掐」
// （不是用户停的，不该对模型说"用户中断了"）。errors.As 判定，不搞字符串匹配。
type idleWatchdogError struct{ minutes int }

func (e *idleWatchdogError) Error() string { return streamIdleNote(e.minutes) }

// errDrainTimeout 是用户取消后排空超时的哨兵（P1-B）：端点挂死时取消，
// 适配器「取消后必发 emitFinal」的约定不兑现——排空 deadline 到点仍无终态，
// 用它收尾。不包装 context.Canceled（runTurn 的 aborted 判定靠 ctx.Err()
// 自己命中——用户取消场景 ctx 本就已断），但必须是独立哨兵而不是裸
// 「流意外结束」：用户要看到的是「取消后超时收尾」，不是含糊的断流。
var errDrainTimeout = errors.New("已取消，但端点长时间未收尾生成（排空超时，已强制中断）")

// wrapIdleWatchdog 把流的收尾错误包装成看门狗错误：判定依据是**本函数内层**的
// ctx（watchdog 派生的那份）已因超时被取消，而会话级 ctx 没断（用户没取消）。
// 两者都用 context.Canceled 的话会撞 aborted 分支——模型会被喂一条假的
// 「用户中断了这次生成」通告。
func wrapIdleWatchdog(innerCtx, sessionCtx context.Context, err error, idleMinutes int) error {
	if idleMinutes > 0 && innerCtx.Err() != nil && sessionCtx.Err() == nil {
		return &idleWatchdogError{minutes: idleMinutes}
	}
	return err
}

// recordContextUsage 记录一次主轮请求的占用：res 带 prompt_tokens 就用真实值
// 锚定（分类等比归一），否则保留估算值（Estimated=true）。history 是**这次请求实际
// 发出去的那段历史**——它的估算量当采样基线存下来，供 projectedUsage 算"之后长了多少"。
//
// 为什么顺带落库：占用原先**只在内存里**——后端一重启，重启前跑过的会话打开时
// 指示器就是空的（用户实测「查看会话，他的上下文信息怎么是空的」）。占用是**已知事实**
// （那条会话的历史就摆在那里），不该因为进程重启就变成未知。落库之后 chat.history 的
// 回放与 chat.done 的实时是同一份数字（本仓库为"两条路径分叉"吃过三次亏）。
//
// 每个会话记**自己**的占用：s 是这条会话自己的 Session（子会话是一个真 Session，
// 见 AGENTS.md §2.3），所以子轮记进的是子会话自己的 s.context——主会话的指示器
// 不会被它碰到（那是另一个 Session 对象）。落库也按 s.id（子会话自己的行）。
//
// 2026-09-30 修正：这里原先是 `dispatchID == ""` 才记，理由是"子上下文有自己的窗口"
// ——但**跳过记录**并不能保护主会话（主会话本来就读不到子会话的 s.context），
// 只是让子会话自己的指示器永远空着（用户报「子Agent的会话里…上下文 会话信息这些
// 展示没有」）。正确的收口是"各记各的"，不是"子轮不记"。
//
// 请求失败（res 为 nil 或没回报用量）时**保留既有真实锚点**：这次失败轮没有产生
// 任何新的测量，把它掉成估算值等于丢掉上次的真实读数（指示器严重低估）。只有
// 没有任何真实锚点（s.context 还是零值/估算，本会话还没跑过成功轮）时才回落估算。
func (s *Session) recordContextUsage(window int, est ContextUsage, res *llm.ChatResult, history []llm.Message) {
	used := 0
	if res != nil {
		used = res.PromptTokens
	}
	s.mu.Lock()
	prev := s.context
	st, id := s.st, s.id
	s.mu.Unlock()
	if used <= 0 {
		// 真实锚点 = used>0 且 Estimated=false（这是唯一能把 Estimated 清成假的地方，
		// 见 anchoredUsage）。有它就原样保留，只把采样基线跟上当前历史——锚点代表的
		// 请求仍以旧基线为准，但失败的这轮历史确实又长了（投影按新基线算增量）。
		if prev.Used > 0 && !prev.Estimated {
			u := prev
			u.SampledTokens = historyTokens(history)
			s.mu.Lock()
			s.context = u
			s.mu.Unlock()
			persistContextUsage(st, id, u)
			return
		}
		// 没有真实锚点（初始状态/库回落）：才回落估算，保证指示器可用。
	}
	u := anchoredUsage(est, used)
	u.Window = window
	u.SampledTokens = historyTokens(history)
	s.mu.Lock()
	s.context = u
	s.mu.Unlock()
	persistContextUsage(st, id, u)
}

// persistContextUsage 把一次占用测量落库（调用方**不持锁**——写盘不该占着会话锁）。
// st 为 nil（纯内存模式）或 id 为空（会话还没建行）时是 no-op。
//
// 失败只记日志：占用是展示信息，不是业务不变量——落库失败不该让整轮对话失败
// （内存才是运行真源，最坏情况是重启后回落成估算值，而不是"这一轮白跑"）。
func persistContextUsage(st Persistence, id string, u ContextUsage) {
	if st == nil || id == "" {
		return
	}
	if err := st.SaveContextUsage(id, u); err != nil {
		log.Printf("上下文占用落库失败（继续运行）: %v", err)
	}
}

// runTurn 跑完整一轮：流式生成 → 工具调用 → 确认 → 执行 → 回填续轮。
// 文件改动（edit/write_file）被收集，轮末汇总发 FilesChangedEvent（产物视图）。
// ac 是本轮 Agent 载荷（nil = 旧语境——全局默认提示词与 default 模型）。
func (s *Session) runTurn(ctx context.Context, cfg sendConfig, ac *sessiondata.AgentContext) {
	// 快照工作目录并注入工具执行（busy 期间不可变——切换与归属入口
	// 都有 busy 守卫，这是单会话架构下的一致性来源）：项目会话的相对
	// 路径、bash 默认目录、确认门解析基准全部对齐项目根。
	s.mu.Lock()
	workDir := s.workDir
	ownedPaths := append([]string(nil), s.ownedPaths...)
	readState := s.readState
	workspace := s.workspace
	jobNotify := s.jobNotify
	st := s.st
	sid := s.id
	s.dispatchRoot = ac // 主 Agent 载荷（dispatch 的委派名校验读它）
	// 推理强度优先取请求级显式值，未传时回落本会话持久化的 effort（再空则默认 medium）。
	if cfg.effort == "" {
		cfg.effort = normalizeEffort(s.effort)
	}
	s.turnEffort = cfg.effort
	s.mu.Unlock()
	ctx = tools.WithWorkDir(ctx, workDir)
	if len(ownedPaths) > 0 {
		ctx = tools.WithOwnedPaths(ctx, ownedPaths)
	}
	ctx = tools.WithReadState(ctx, readState)
	// 会话 id 也进 ctx：后台任务（bash 的 run_in_background）要记**归属会话**，
	// 唤醒投递按它找回会话。注册表是进程级单例，多会话并发时不能把归属
	// 挂在注册表上（与 workdir / todo sink 同一条理由）。
	ctx = tools.WithSessionID(ctx, sid)
	// 时间线归属也进 ctx：子会话起的后台任务要记在**父会话**名下（通告投给父
	// 会话才有人能行动），job 事件也按它路由到父会话的时间线。
	ctx = tools.WithOwnerSessionID(ctx, s.OwnerSessionID())
	// 会话归属项目也进 ctx（session_search 的默认扫描范围「当前项目」取它）。
	// 子会话走同一条路径拿到**自己行上的** workspace（CreateChild 拷贝父的值、
	// AttachTo 恢复进 s.workspace）——不在 dispatch 里特判；未分组会话是空串，
	// session_search 据此退回全库（「当前项目」不存在）。
	ctx = tools.WithWorkspace(ctx, workspace)
	// 会话域也进 ctx（session_search 的助手语境范围注明取它）：助手会话
	// （space=assistant）的全库扫描实际是「全部主域会话」，要在结果头部注明
	// 域归属——不注明的话助手会把主域会话的内容当成自己与用户的对话。
	if ac != nil {
		ctx = tools.WithSessionSpace(ctx, ac.Def.Space)
	}
	// 后台任务结束通告的**执行会话**投递口（2026-12 修订）：通告按时间线归属
	// 投给父会话（server 广播路径），子会话自己收不到「它等的那个任务结束了」
	// ——于是 sleep 盲等（真库实锤：验收子会话 sleep 累计 53.5 分钟）。注入
	// server 的投递回调（会话级状态，与 todo sink 同一条 ctx 注入理由），让
	// job_output(wait=true) 订阅到 settle 时把通告转进**本会话**（唤醒开新轮/
	// 轮边界注入，复用内核的 Notify 机制）。nil = 未注入（纯内核调用方，无通道）。
	if jobNotify != nil {
		ctx = tools.WithJobNotify(ctx, jobNotify)
	}

	// 本轮技能目录注入 read_skill（渐进披露的取数源）：模型按 id 取
	// 完整正文，只暴露白名单内的——没在 ac.Skills 里的它当没有。
	// 经 ctx 注入（不是注册表）：父会话与子会话各有自己的白名单。
	if ac != nil {
		entries := make([]tools.SkillEntry, 0, len(ac.Skills))
		for i := range ac.Skills {
			entries = append(entries, tools.SkillEntry{ID: ac.Skills[i].ID, Desc: ac.Skills[i].Desc, Body: ac.Skills[i].Body})
		}
		ctx = tools.WithSkillSource(ctx, func(context.Context) []tools.SkillEntry { return entries })
	}
	// 本轮 todo 清单的写回口（清单状态归会话，UI 的 TodoList 数据源）。
	// todo 契约：清单同时落库（重启恢复读回，计划条还在）——失败只记日志，
	// 内存才是运行真源（与占用/审批档落库同一条纪律）。
	ctx = tools.WithTodoSink(ctx, func(items []tools.TodoItem) {
		s.mu.Lock()
		s.todos = items
		st, id := s.st, s.id
		s.mu.Unlock()
		if st != nil && id != "" {
			if err := st.SaveTodos(id, items); err != nil {
				log.Printf("任务清单落库失败（继续运行）: %v", err)
			}
		}
		s.emit(TodoUpdatedEvent{Items: items})
	})
	// 本轮的提问通道（ask_user 工具的等待端）：向用户提问 = 一张 ask 形态的
	// 确认卡，走 awaitConfirm 的既有挂起槽位。经 ctx 注入（与 todo sink /
	// 技能目录同一条理由）：「能不能问、答案给谁」是会话级状态，注册表是
	// 进程级单例——父子会话各有各的提问归属。
	ctx = tools.WithAsker(ctx, s.askUser)
	// 本轮共享事实账本（指向顶层 owner 会话）：父子 Agent 读写同一份事实账本。
	ctx = tools.WithFactStore(ctx, s.factStoreFor(ac))
	// 本轮长任务目标控制（/goal）：注入读写控制接口。
	ctx = tools.WithGoalStore(ctx, s.goalStore())
	// 本轮共享多 Agent 协作总线（任务板 DAG + 进程内邮箱）与延迟工具按需激活器。
	ctx = tools.WithTeamBus(ctx, s.teamCoordinator())
	ctx = tools.WithToolActivator(ctx, &sessionToolActivator{s: s, allow: s.effectiveAgentTools(ac)})

	// 本轮附件共享的落盘口（share_file 工具的登记端）：经 ctx 注入（与上面
	// 同一条理由）——「文件落进哪个会话的附件目录」是会话级状态，注册表是
	// 进程级单例，父子会话各有各的目录。归属会话 id 取**本会话**的（子会话
	// 共享的文件落进子会话自己的目录——与子会话的历史/占用同一条归属纪律）。
	if st != nil {
		ctx = tools.WithAttachmentSave(ctx, func(name string, data []byte) (llm.AttachmentRef, error) {
			return st.SaveSharedAttachment(sid, name, data)
		})
	}

	// 本轮的视觉能力门控（read_image 的读图前提）：按本轮实际会用的模型判定
	//（与 modelFor 同一条解析路径——Agent 绑定优先，回落 default 角色）。
	// 解析失败（没绑模型等）按不支持处理：那一轮本来就发不出请求，门控 fail-closed
	// 让 read_image 给出人话错误而不是把图塞给发不出去的端点。开轮时快照一次
	//（轮中不重算——模型热切换本来就到下一轮才生效）。
	if m, err := s.modelFor(ac); err == nil {
		ctx = tools.WithVisionCapable(ctx, m.Capabilities.Vision)
	}

	var fileChanges []FileChange
	defer func() {
		panicked := recover()
		s.mu.Lock()
		s.busy = false
		s.busySince = time.Time{}
		s.cancel = nil
		s.pending = nil
		s.confirm = nil
		s.dispatchRoot = nil
		s.turnEffort = ""
		done := s.turnDone
		s.turnDone = nil
		ended := s.turnEnded
		s.turnEnded = nil
		s.mu.Unlock()
		// panic 恢复必须在 close(done) 之前完成：先补齐配对并广播 TurnErrorEvent，
		// 再通知 SendWait/父会话收尾，消除父会话误判正常结束的竞态。
		if panicked != nil {
			log.Printf("会话 %s 本轮生成 panic（已转为本轮错误，进程继续运行）: %v\n%s",
				s.id, panicked, debug.Stack())
			s.repairUnpairedAfterPanic()
			s.emit(TurnErrorEvent{Message: "本轮生成失败（内部错误），请重试；若反复出现请查看后端日志。"})
		}
		s.emit(BusyEvent{Busy: false})
		if len(fileChanges) > 0 {
			s.emit(FilesChangedEvent{Files: fileChanges})
		}
		if done != nil {
			close(done)
		}
		if ended != nil {
			close(ended)
		}
		s.flushNotices()
	}()

	guard := &repeatGuard{}
	var repeatHint string
	phaseTools := 0
	phaseNudged := false
	autoResets := 0
	for round := 0; ; round++ {
		overflowRetried := false
		imageOffloadRetried := false
		s.injectNotices()
		if round == 0 {
			s.injectTodoSnapshot()
		}
		if repeatHint != "" {
			m := llm.Message{Role: "user", Content: repeatHint, Notice: true}
			s.append(m)
			s.emit(UserMsgEvent{Message: m})
			repeatHint = ""
		}
		// round == 0 也检压缩：上轮结束时上下文已逼近窗口时先压缩再发，省去一次必吃 400 溢出的往返。
		s.maybeCompact(ctx, ac, workDir)
		s.injectFactsSnapshot()
		s.injectGoalSnapshot()
	retryRound:
		s.mu.Lock()
		histSnap := append([]llm.Message(nil), s.history...)
		s.mu.Unlock()
		res, err := s.streamRound(ctx, workDir, cfg.effort, cfg.model, ac, histSnap, "", cfg.streamIdleMinutes)
		if err != nil {
			// 多模态图片超限：优先卸载历史旧图片再重试本轮，不误伤文字历史。
			if !imageOffloadRetried && llm.IsImageBudgetError(err) {
				imageOffloadRetried = true
				if n := s.offloadImages(); n > 0 {
					goto retryRound
				}
			}
			// 端点报上下文超长：本轮强制压一次（保留预算归零）再重试同一轮。
			if !overflowRetried && llm.IsContextOverflow(err) {
				overflowRetried = true
				s.offloadImages()
				if r, cerr := s.runCompaction(ctx, ac, workDir, 0); cerr == nil {
					log.Printf("端点报上下文超长：已压缩 %d 条历史（%d → %d tokens），重试本轮",
						r.Shadowed, r.Before, r.After)
					s.emit(CompactedEvent{Result: r})
					if hr := s.hooksRunner(); hr != nil {
						if hres := hr.Run(ctx, hooks.Payload{
							Event: hooks.EventPostCompact, SessionID: s.SessionID(),
							AgentID: agentIDOf(ac), WorkDir: workDir,
						}); hres.Feedback != "" {
							_ = s.QueueNoticePassive(SystemNoticePrefix + "[PostCompact Hook] " + hres.Feedback)
						}
					}
					goto retryRound
				} else {
					log.Printf("端点报上下文超长，但压缩失败: %v", cerr)
				}
			}
			aborted := errors.Is(err, context.Canceled) || ctx.Err() != nil
			note := err.Error()
			if aborted {
				note = "已取消（保留已生成部分）"
			}
			// 排空超时（P1-B：用户取消后端点长时间不吐终态）——覆盖上面的
			// 泛化「已取消」文案：用户要知道的是「取消后排空超时被强制收尾」，
			// 而不是一笔带过的「已取消」。aborted 语义照旧（确实是用户停的）。
			if errors.Is(err, errDrainTimeout) {
				note = err.Error()
			}
			// idle 看门狗中断（端点挂死被掐）：呈人话原因，且**不**走 aborted
			// 语义——模型收到的被动通告不能是「用户中断」（不是用户停的；
			// idleWatchdogError 不包装 context.Canceled，errors.Is 判不出 aborted）。
			var idleErr *idleWatchdogError
			if errors.As(err, &idleErr) {
				note = idleErr.Error()
				aborted = false
				log.Printf("会话 %s 流式 idle 看门狗中断: %v", s.id, err)
			}
			// 中断也保留已生成的部分内容：入历史并随事件带给宿主
			var partial *llm.Message
			if res != nil {
				// 半截轮的统计口径（2026-12，对齐 DSH 的「取消的 step 不产出统计」）：
				// 这条 assistant 消息**没有完整跑完**——给它盖 interrupted 位。数字
				// 本身（首字/耗时/用量四桶）照常落库（「这轮跑到一半断了」是历史展示的
				// 有效观测），但会话统计的折叠把整行排除——停得快≠模型吐字快，把半截
				// 轮的耗时算进模型时间会把速度拉成另一件事。写边界的一位标记：判定
				// 在这里，store 谁都不能 import agent（分层规则，与 notice 位同款）。
				res.Message.Interrupted = true
				// 半截 JSON 的调用参数（流被打断、输出被截断）绝不能进历史——
				// 一条坏参数会让这个会话之后每次请求都发不出去，见 sanitizeToolCallArgs
				sanitizeToolCallArgs(res.Message.ToolCalls, "流中断保留的部分内容")
				s.append(res.Message)
				// 这条 assistant 消息可能已经声明了工具调用，而流在这里断了——
				// 那些调用永远不会有执行结果。补上配对结果，否则历史里留下没有
				// 回应的喊话：严格端点会 400，压缩的切点也会永久卡在它之前。
				if len(res.Message.ToolCalls) > 0 {
					skipNote := skippedCancelNote
					if !aborted {
						skipNote = skippedFailureNote
					}
					s.sinkSkippedToolResults(func(m llm.Message) { s.append(m) }, res.Message.ToolCalls, "", skipNote)
				}
				m := res.Message
				partial = &m
			}
			s.emit(TurnErrorEvent{Message: note, Aborted: aborted, Partial: partial})
			// 让模型知道是**用户**停的（而不是端点故障）：被动通告入队，下一轮
			// 真的开始时（用户说话 / 下一次派发）由轮边界注入——runTurn 收尾的
			// flushNotices 不会把它开成新一轮（那是主动通告的语义；中断注记
			// 自动开轮 = 用户刚点停止模型又自言自语一段）。主会话与子会话走
			// 同一条 runTurn 路径，一处覆盖两类；子会话经父取消（ctx 传播）也
			// 走到这里——runDispatch 只对「没走 aborted 收尾」的取消（确认门
			// 等待期被断）补队，不会重复。
			if aborted {
				_ = s.QueueNoticePassive(userAbortedNotice)
			}
			return
		}
		// 落库前先清洗参数确保历史 wire 合法；若输出被 max_tokens 截断，禁止执行半截工具调用。
		sanitizeToolCallArgs(res.Message.ToolCalls, "本轮工具调用")
		roundSeq := s.append(res.Message)

		roundCtx := ctx
		if s.st != nil && roundSeq > 0 {
			toolsCtx := tools.WithSnapshotAnchor(roundCtx, roundSeq)
			if ownerID, ownerSeq, ok := s.snapshotOwnerFor(roundSeq); ok {
				toolsCtx = tools.WithSnapshotOwner(toolsCtx, ownerID, ownerSeq)
			}
			if fn := s.snapshotter(toolsCtx); fn != nil {
				toolsCtx = tools.WithFileSnapshotter(toolsCtx, fn)
			}
			roundCtx = toolsCtx
		}
		s.emit(TurnDoneEvent{
			Message: res.Message, UsageTokens: res.UsageTokens, FinishReason: res.FinishReason,
			Context: s.ProjectedContextUsage(),
		})
		if len(res.Message.ToolCalls) == 0 {
			s.auditTodosAtRoundEnd()
			s.maybeAutoTitle(workDir)
			if hr := s.hooksRunner(); hr != nil {
				_ = hr.Run(ctx, hooks.Payload{
					Event: hooks.EventStop, SessionID: s.SessionID(),
					AgentID: agentIDOf(ac), WorkDir: workDir, Output: res.Message.Content,
				})
			}
			return
		}
		// 拦截 FinishReason == "length" 的截断工具调用：绝不盲目执行半截 write_file/edit/dispatch。
		if res.FinishReason == llm.FinishLength {
			const truncatedNote = "错误: 本轮输出达到模型 max_tokens 上限被截断，工具调用参数可能不完整，系统已拒绝执行。请缩小单次写入/编辑范围或拆分成更小的步骤后重试。"
			s.sinkSkippedToolResults(func(m llm.Message) { s.append(m) }, res.Message.ToolCalls, "", truncatedNote)
			if hint, stop := guard.observeOutcome(true); stop {
				s.runGracefulHandoff(ctx, workDir, cfg, ac, hint)
				s.emit(TurnErrorEvent{Message: hint})
				return
			} else if hint != "" {
				repeatHint = hint
			}
			continue
		}
		ok, allErrors := s.runTools(roundCtx, res.Message.ToolCalls, &fileChanges, ac, "", roundSeq, func(m llm.Message) { s.append(m) }, s.id)
		if !ok {
			return // 取消
		}
		phaseTools += len(res.Message.ToolCalls)
		if handoff, wantReset := s.consumeGoalResetRequest(); wantReset {
			if autoResets < maxAutoGoalResetsPerTurn {
				if err := s.resetContextForGoalPhase(handoff); err != nil {
					log.Printf("会话 %s /goal 自动换段失败（继续当前段）: %v", s.id, err)
				} else {
					autoResets++
					phaseTools = 0
					phaseNudged = false
					guard = &repeatGuard{}
					repeatHint = ""
					continue
				}
			} else {
				if cur := s.Goal(); cur != nil {
					cur.Status = sessiondata.GoalStatusPaused
					cur.BlockedReason = "单轮自动换段已达上限（12 次），已暂停等待用户确认后 /goal resume 继续"
					cur.UpdatedAt = time.Now().Format(time.RFC3339)
					_ = s.commitGoal(cur, true)
				}
				repeatHint = goalResetCapNotice
				continue
			}
		} else if g := s.Goal(); g != nil && g.Status == sessiondata.GoalStatusActive && !phaseNudged {
			ctxThreshold := goalPhaseContextThreshold(s.ContextUsage().Window)
			if (ctxThreshold > 0 && s.ContextUsage().Used >= ctxThreshold) || phaseTools >= goalPhaseToolBudget {
				phaseNudged = true
				repeatHint = goalPhaseNudgeNotice
			}
		}
		if hint, stop := guard.observe(res.Message.ToolCalls); stop {
			s.runGracefulHandoff(ctx, workDir, cfg, ac, hint)
			s.emit(TurnErrorEvent{Message: hint})
			return
		} else if hint != "" && repeatHint == "" {
			repeatHint = hint
		}
		if hint, stop := guard.observeOutcome(allErrors); stop {
			s.runGracefulHandoff(ctx, workDir, cfg, ac, hint)
			s.emit(TurnErrorEvent{Message: hint})
			return
		} else if hint != "" && repeatHint == "" {
			repeatHint = hint
		}
	}
}

// streamRound 跑一轮流式生成，把增量事件转发给宿主，返回最终结果。
// workDir 是本轮快照的会话工作目录（系统提示词里的工作目录说明用它）。
// effort 是本轮请求的推理强度（模型须声明 reasoning 能力才转成 LLM 选项——
// 对不支持的端点传参会直接 400，能力门控是硬需求）。
// ac 是本轮 Agent 载荷（nil = 旧语境）：模型绑定优先 + 四层组合提示词
// + 工具白名单过滤。
// history 是这轮的消息序列（主轮 = s.history 快照；子轮 = 子上下文的
// 独立历史——隔离的核心）。dispatchID 非空 = 子 Agent 执行（事件带
// 归属标记，前端挂 dispatch 卡）。
// runGracefulHandoff 在子会话触发预算上限/熔断止损时，追加一轮禁用工具的纯文本收尾请求，
// 让子 Agent 产出简洁结构化交接摘要（已完成/未完成/阻塞点/续跑建议），避免前面几十轮工作成果黑盒丢失。
// 若模型仍试图返回 tool_calls（或上下文已取消），直接丢弃不落脏历史。
func (s *Session) runGracefulHandoff(ctx context.Context, workDir string, cfg sendConfig, ac *sessiondata.AgentContext, stopReason string) {
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	isChild := s.protectHead
	s.mu.Unlock()
	if !isChild {
		return
	}
	handoffPrompt := llm.Message{
		Role: "user",
		Content: SystemNoticePrefix + fmt.Sprintf("[系统优雅交接] 本轮因「%s」即将终止，工具调用已禁用。请立即用简洁中文总结交接信息（不要尝试调工具）：\n1. 已完成的核查或改动\n2. 尚未完成的部分\n3. 卡点/风险\n4. 建议下一步如何用本子会话续跑",
			stopReason),
		Notice: true,
	}
	s.mu.Lock()
	histSnap := append([]llm.Message(nil), s.history...)
	s.mu.Unlock()
	histSnap = append(histSnap, handoffPrompt)

	res, err := s.streamRoundCore(ctx, workDir, cfg.effort, cfg.model, ac, histSnap, "", cfg.streamIdleMinutes, true)
	if err != nil || res == nil {
		return
	}
	// 只接受纯文本交接（不含任何 tool_calls），严防把工具开场白或未配对 tool_calls 污染历史。
	if len(res.Message.ToolCalls) > 0 || strings.TrimSpace(res.Message.Content) == "" {
		return
	}
	s.append(handoffPrompt)
	s.emit(UserMsgEvent{Message: handoffPrompt})
	s.append(res.Message)
	s.emit(TurnDoneEvent{
		Message: res.Message, UsageTokens: res.UsageTokens, FinishReason: res.FinishReason,
		Context: s.ProjectedContextUsage(),
	})
}

func (s *Session) streamRound(ctx context.Context, workDir, effort, requestedModel string, ac *sessiondata.AgentContext, history []llm.Message, dispatchID string, idleMinutes int) (res *llm.ChatResult, err error) {
	return s.streamRoundCore(ctx, workDir, effort, requestedModel, ac, history, dispatchID, idleMinutes, false)
}

func (s *Session) streamRoundCore(ctx context.Context, workDir, effort, requestedModel string, ac *sessiondata.AgentContext, history []llm.Message, dispatchID string, idleMinutes int, disableTools bool) (res *llm.ChatResult, err error) {
	m, err := s.modelForRequest(ac, requestedModel)
	if err != nil {
		return nil, err
	}
	var opts []llm.Option
	if maxOut := effectiveMaxOutputTokens(m); maxOut > 0 {
		opts = append(opts, llm.WithMaxTokens(maxOut))
	}
	var appliedEffort string
	if effort != "" && m.Capabilities.Reasoning {
		opts = append(opts, llm.WithEffort(effort))
		appliedEffort = effort
	}
	// 快照：快照后新消息（若有）不影响本轮请求。提示词按 Agent 四层
	// 组合（nil = 全局默认）；工具 wire 声明按白名单过滤。
	allow := s.effectiveAgentTools(ac)
	wireAllow, deferredCatalog := s.filterDeferredAllow(allow)
	docs := s.projectDocsFor(workDir)
	wt, isChild := s.worktreeInfo()
	var prompt string
	if ac != nil {
		prompt = ComposeSystemPrompt(s.tools, workDir, ac, allow, wt, isChild, docs, s.projectPanoramaFor(ac), s.TodoPromptMode())
	} else {
		prompt = BuildSystemPrompt(s.tools, workDir, wt, isChild, docs, s.TodoPromptMode())
	}
	if memSection := s.memoryPromptFor(s.workspaceOf()); memSection != "" {
		prompt += "\n\n" + memSection
	}
	if deferredCatalog != "" {
		prompt += deferredCatalog
	}
	msgs := append([]llm.Message{{Role: "system", Content: prompt}}, history...)

	var wireTools []llm.Tool
	if !disableTools {
		wireTools = llmToolsFiltered(s.tools, wireAllow, s.TodoPromptMode())
	}
	// 本轮请求的上下文占用（估算）：provider 回报了真实用量就以它为准，
	// 估算只用于分类拆分（anchoredTo 归一）与「端点不回报 usage」的回落。
	est := estimateContextUsage(prompt, wireTools, history)
	// 记录统一放出口（done / error / 断流多个 return 点）——**子轮也记**：
	// s 是这条会话自己的 Session，记的是它自己的 s.context（主会话是另一个对象，
	// 碰不到它）。不记的后果是子会话页的指示器永远空着（2026-09-30 用户报的）。
	defer func() {
		s.recordContextUsage(m.ContextWindow, est, res, history)
	}()

	opts = append([]llm.Option{llm.WithTools(wireTools)}, opts...)
	// 计时起点 = 请求**发出**前一刻（口径与"未知"的判定见 timing.go）。
	start := time.Now()
	var firstTokenMs int64
	var sawFirstToken bool
	// 计时统一放出口（done / error / 断流多个 return 点）：res 非空就盖章——
	// 流中断保留的部分内容同样带上已测到的数字（"这轮跑到一半断了，首字花了多久"
	// 也是有效观测）。res 为 nil（请求就没发出去）时什么都不写：那是"未知"。
	defer func() {
		if res == nil {
			return
		}
		// 用量簿记从结果盖到消息上（**唯一**落点：output 走 UsageTokens，输入侧
		// 三桶走 json:"-" 的字段）——provider 没回报就是 0（缺席），不估算。
		// 落库与会话统计的折叠都读消息上这一份。
		llm.StampUsage(&res.Message, res)
		stampRoundTiming(&res.Message, m.ID, appliedEffort, start, firstTokenMs)
	}()
	// 泄漏修复（2026-12 正确性审查 B）：泵/解析 goroutine 的投递逃生门 = 本轮
	// ctx。streamRound 返回（所有收尾出口：done/error/看门狗/排空超时/取消）时
	// 派生取消——泵的 emit/emitFinal 走 select 取消分支退出，底层解析的阻塞读
	//（HTTP body）经请求 ctx 取消同步退出。正常收尾时取消是空操作（流已结束，
	// 泵已退出）；本轮 ctx 无 cancel 时（测试直调 streamRound）零开销回落。
	// 用户取消路径：Cancel() 取消的正是本轮 ctx——同一逃生门兜住排空模式。
	pumpCtx, cancelPump := context.WithCancel(ctx)
	defer cancelPump()
	ch, err := s.stream(pumpCtx, m, msgs, opts)
	if err != nil {
		return nil, err
	}
	// ---- 流式 idle 看门狗（2026-12「怎么发都没用」busy 假死链的治本修复）----
	//
	// 根因：流式调用无整体超时（llm/client.go 刻意为之——慢端点长文会被截断），
	// 端点 TCP 挂着不吐字时 `for ev := range ch` 永久阻塞 → 该轮永不收尾 →
	// s.busy 永不复位 → 后续每次 Send 被 ErrBusy 拒绝（前端 4s 一闪而过）→
	// 用户感知「怎么发都没用」，只有开新会话（新 Session busy=false）能逃。
	//
	// 修复：N 分钟（idleMinutes，0 = 不启用）收不到**任何**流事件（delta/
	// tool_call/done/error——每条事件都喂狗，长思考模型的合法间隔是分钟级所以
	// 默认值取得保守）→ 取消本轮 ctx 并中断消费循环。走既有取消收尾：partial
	// 保留、busy 由 runTurn 的 defer 复位、TurnError 带人话原因。与用户手动取消
	// 共存（两条中断源都汇进下面的循环出口）。
	//
	// 喂狗在**消费循环**里做（select + timer），不能开独立 goroutine 读 ch：
	// 两个读者会把事件流劈开（看门狗吃掉 delta/done，消费端只见半截流）。
	var idleTimer *time.Timer
	var idleC <-chan time.Time
	if idle := idleMinutes; idle > 0 {
		idleTimer = time.NewTimer(streamIdleTimeoutOf(idle))
		defer idleTimer.Stop()
		idleC = idleTimer.C
	}
	watchCtx := ctx // 用户取消的判定源（idleMinutes>0 时 ctx 会被看门狗改写，先留一份）
	// watchdogCtx/watchDog：看门狗派生 ctx（P1-A 的判定源）。触发分支显式
	// watchDog() 取消它 → wrapIdleWatchdog 的「派生已断 && 会话未断」才成立。
	// 未启用看门狗时 wrapIdleWatchdog 的 idleMinutes>0 判定本就不通过，
	// 派生省掉（零开销）。
	var watchDog context.CancelFunc = func() {}
	if idleTimer != nil {
		watchCtx, watchDog = context.WithCancel(ctx)
		defer watchDog()
	}
	var lastErr error
	var liveContent, liveReasoning strings.Builder
	var liveTools []llm.ToolCall
	var finalRes *llm.ChatResult
	// handleStreamEvent 处理单条流事件（首字计时 / 增量转发 / 聚合 / 终态），
	// 返回 false = 流已到终态（done/error），消费循环收尾。终态结果记 finalRes、
	// 错误记 lastErr——与原 range 版本逐语义一致。
	handleStreamEvent := func(ev llm.StreamEvent) bool {
		// 首 token = 第一个**文字/思考增量**到达的时刻。刻意不算 tool_call 事件：
		// 它在流里是聚合完成后才下发的（anthropic 要等 content_block_stop），拿它
		// 当"首字"会把延迟报得偏大；而工具轮本来就没有"首字"可言——那时整键
		// 缺席（0），不填 0 冒充"0ms 首字"。
		//
		// Replay（openai 带工具走的非流式回放）不记：那种增量与 done 同一瞬间
		// 到达，记下来就是"首字延迟 == 整轮耗时"的假数据。
		if !sawFirstToken && !ev.Replay && (ev.Type == llm.EventText || ev.Type == llm.EventReasoning) {
			sawFirstToken = true
			firstTokenMs = msSince(start)
		}
		switch ev.Type {
		case llm.EventText:
			liveContent.WriteString(ev.TextDelta)
			s.emit(DeltaEvent{Kind: "text", Text: ev.TextDelta, DispatchID: dispatchID})
		case llm.EventReasoning:
			liveReasoning.WriteString(ev.TextDelta)
			s.emit(DeltaEvent{Kind: "reasoning", Text: ev.TextDelta, DispatchID: dispatchID})
		case llm.EventToolCall:
			liveTools = append(liveTools, ev.ToolCall)
			tc := ev.ToolCall
			s.emit(ToolCallEvent{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments, DispatchID: dispatchID})
		case llm.EventDone:
			finalRes = ev.Result
			return false
		case llm.EventError:
			if ev.Err != nil {
				lastErr = ev.Err
			} else {
				lastErr = errors.New("流式错误")
			}
			finalRes = ev.Result
			return false
		}
		return true
	}
	deadline := streamIdleTimeoutOf(idleMinutes)
	// canceled = 用户已取消（watchCtx.Done 触发过）：进入**排空模式**——继续
	// 消费流直到终态事件/关闭（llm 适配器保证取消后必发 emitFinal 收尾；partial
	// 语义靠它带出）。此前直接 break 会丢掉流的收尾事件（partial/aborted 语义
	// 回归）。排空期间 idle 计时停用（idleC 置 nil——select 里 nil channel 永不
	// 触发）：轮已在收尾，看门狗不该抢在终态事件之前掐断。
	//
	// **已知限制**（取消与流事件的竞争窗口）：取消信号与流事件在同一 select 里
	// 竞争——select 随机选中取消分支后 emit(ctx) 发现 ctx 已断会放弃投递，取消
	// 前一刻已到达但未消费的增量可能丢失（对用户表现为「点停止后最后半句没了」）。
	// 排空模式设计上兜不住这个窗口（要兜就得缓冲取消前的事件，代价大于收益），
	// partial 语义保证的是「保留已消费的部分」，不是「无损」。
	//
	// 排空兜底（P1-B）：适配器「取消后必发 emitFinal」是对正常适配器的约定，
	// 挂死的端点不兑现它——纯 `<-ch` 会永久阻塞、busy 再次卡死（原 bug 在
	// 「挂死流 + 用户取消」场景原样复现）。所以排空模式保留一个兜底 deadline
	//（drainDeadline）：超过它仍无终态，就按看门狗同款收尾——取消派生 ctx 并
	// 退出循环，lastErr 用排空超时哨兵（用户看到的是「取消后排空超时」的人话，
	// busy 由 runTurn 的 defer 正常复位）。
	// drainTimer 只在排空模式启动；nil channel 永不触发，未排空时零开销。
	var drainTimer *time.Timer
	defer func() {
		if drainTimer != nil {
			drainTimer.Stop()
		}
	}()
	canceled := false
feed:
	for {
		if idleTimer == nil || canceled {
			// 未启用看门狗 / 排空模式：纯消费（零额外开销）。排空模式下仍留
			// drainTimer 兜底（P1-B）：端点取消后仍不吐终态也不关流时强制收尾。
			var ev llm.StreamEvent
			var ok bool
			if drainTimer != nil {
				select {
				case ev, ok = <-ch: //nolint:govet // ev/ok 已声明，纯赋值
				case <-drainTimer.C:
					// 排空超时：端点取消后仍不吐终态也不关流——按看门狗同款
					// 收尾。lastErr 用排空超时哨兵（不是 idleWatchdogError：
					// aborted 判定语义不同——取消场景 aborted 本就为 true）。
					lastErr = errDrainTimeout
					break feed
				}
			} else {
				ev, ok = <-ch //nolint:govet // ev/ok 已声明，纯赋值
			}
			if !ok {
				break feed
			}
			if !handleStreamEvent(ev) {
				break feed
			}
			continue
		}
		select {
		case ev, ok := <-ch:
			if !ok {
				break feed // 流结束无 done：走循环后的 partial/错误收尾
			}
			// 喂狗：任何事件都重置空闲计时（长思考的合法间隔以此豁免）。
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(deadline)
			if !handleStreamEvent(ev) {
				break feed // done/error：终态，直接收尾
			}
		case <-idleC:
			// N 分钟无任何流事件：端点挂死——中断消费循环，走循环后的收尾。
			// 必须显式取消看门狗派生的 ctx：wrapIdleWatchdog 判定
			// 「派生 ctx 已断 && 会话 ctx 未断」，只 break 不取消时判定恒
			// false（P1-A 哨兵死代码——TurnError 永远落在「流意外结束」）。
			watchDog()
			break feed
		case <-watchCtx.Done():
			// 用户取消：不立即 break——进入排空模式收流的终态（见 canceled 注释）。
			// 泵的投递逃生门（pumpCtx）已由 runTurn 的会话 ctx 覆盖：Cancel()
			// 取消的正是本轮 ctx（pumpCtx 派生自它）——这里无需重复取消。
			canceled = true
			idleC = nil
			// 排空兜底计时：比 idle 阈值短的一档（30s），端点取消后仍挂死时收尾。
			drainTimer = time.NewTimer(drainDeadlineOf())
		}
	}
	if finalRes != nil || lastErr != nil {
		res = finalRes
		// 判定 ctx 用 watchCtx（看门狗派生那份）：派生 ctx 在触发分支被显式
		// cancel——wrapIdleWatchdog 靠它区分「看门狗掐的」与「用户取消的」。
		// 排空超时（P1-B）没有 finalRes 但已有消费的增量：finalRes 为空时把
		// live 聚合兜成 partial res 返回——runTurn 的错误路径按 res 非 nil
		// 入历史（与「流意外结束」的 partial 出口同款语义）。
		if res == nil &&
			(liveContent.Len() > 0 || liveReasoning.Len() > 0 || len(liveTools) > 0) &&
			errors.Is(lastErr, errDrainTimeout) {
			res = &llm.ChatResult{
				Message: llm.Message{
					Role: "assistant", Content: liveContent.String(),
					ReasoningContent: liveReasoning.String(), ToolCalls: liveTools,
				},
			}
		}
		return res, wrapIdleWatchdog(watchCtx, s.ctxOf(), lastErr, idleMinutes)
	}
	// 流结束无 done 事件：可能是取消（ctx 已断流）——把已生成的部分作为
	// partial 返回给 runTurn 的错误路径（保留部分内容的语义）。
	if liveContent.Len() > 0 || liveReasoning.Len() > 0 || len(liveTools) > 0 {
		partial := &llm.ChatResult{
			Message: llm.Message{
				Role: "assistant", Content: liveContent.String(),
				ReasoningContent: liveReasoning.String(), ToolCalls: liveTools,
			},
		}
		if lastErr == nil {
			lastErr = errors.New("流意外结束（无 done 事件）")
		}
		return partial, wrapIdleWatchdog(watchCtx, s.ctxOf(), lastErr, idleMinutes)
	}
	if lastErr != nil {
		// 排空超时（P1-B）没有已消费的增量也必须带 partial 拆分语义吗？不必：
		// lastErr 非空（排空超时哨兵）就够了——runTurn 的错误路径对 res==nil
		// 照样收尾（TurnError 无 Partial），busy 复位、文案都在。
		return nil, wrapIdleWatchdog(watchCtx, s.ctxOf(), lastErr, idleMinutes)
	}
	return nil, wrapIdleWatchdog(watchCtx, s.ctxOf(), errors.New("流意外结束（无 done 事件）"), idleMinutes)
}

// ctxOf 是当前轮会话级 ctx 的存取（watchdog 判定用——见 wrapIdleWatchdog）：
// 与 Send/Cancel 的写点同一把锁，锁内快照避免竞争。busy=false 时是 nil
// （streamRound 只在轮内跑，实际取不到 nil）。
func (s *Session) ctxOf() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnCtx
}

// todoSnapshotNotice / todoConvergedNotice / todoAuditNotice 是 todo 契约的注入
// 通告文案。带 SystemNoticePrefix：对用户隐藏（不渲染成用户气泡/提示条——清单状态
// 用户在计划条上看），模型照常可见。SystemNoticePrefix 的机制见 turn.go 顶部。
const (
	todoSnapshotNotice = SystemNoticePrefix + "[当前任务清单] %s先对照此清单行动：" +
		"完成即更新（当前项 done、下一项 active），状态如实，不要无视它另起炉灶。"
	todoConvergedNotice = SystemNoticePrefix + "[任务清单已完成] 上一轮的清单已全部完成。若本轮是新任务，" +
		"请先用 todo 工具重建清单再动手；纯对话可直接回复。"
	todoAuditNotice = SystemNoticePrefix + "[清单收尾提示] 上一轮结束时清单仍有未完成项：%s。" +
		"若任务实际已完成，请更新清单（全量替换）；若未完成，本轮继续推进。"
)

// todoSummary 生成「N 项：done X · 进行 Y · 待办 Z。进行中：…」的摘要（轮首注入
// 与派发结果回传共用一份口径）。
func todoSummary(items []tools.TodoItem) string {
	done, act, pend := sessiondata.CountTodoStatus(items)
	s := fmt.Sprintf("%d 项：done %d · 进行 %d · 待办 %d", len(items), done, act, pend)
	var focus []string
	for _, it := range items {
		if it.Status == "active" {
			focus = append(focus, it.Content)
		}
	}
	if len(focus) > 0 {
		s += "。进行中：" + strings.Join(focus, "、")
	}
	return s
}

// injectTodoSnapshot 轮首把当前清单快照注入上下文（**Notice=true 的 user 消息**，
// 不落用户时间线）。三分支：
//   - off 档：不注入（快照正文是指令性措辞——「先对照此清单行动」，与 off 档
//     「不注入任何清单指令」冲突；工具本身仍可用）；
//   - 无清单：不注入（strict 档提示词负责「必出」，注入空气是噪声）；
//   - 全 done（收敛态）：提示重建——防上一单的旧清单挂着误导本轮；
//   - 未完成：注入现状——「不更新」从模型不知道变成每轮被当面提醒。
func (s *Session) injectTodoSnapshot() {
	if s.TodoPromptMode() == config.TodoPromptOff {
		return
	}
	s.mu.Lock()
	items := append([]tools.TodoItem(nil), s.todos...)
	s.mu.Unlock()
	if len(items) == 0 {
		return
	}
	_, act, pend := sessiondata.CountTodoStatus(items)
	var text string
	if act == 0 && pend == 0 {
		text = todoConvergedNotice
	} else {
		text = fmt.Sprintf(todoSnapshotNotice, todoSummary(items))
	}
	s.mu.Lock()
	if s.lastInjectedTodo == text {
		s.mu.Unlock()
		return
	}
	s.lastInjectedTodo = text
	s.mu.Unlock()
	m := llm.Message{Role: "user", Content: text, Notice: true}
	s.append(m)
	s.emit(UserMsgEvent{Message: m})
}

// auditTodosAtRoundEnd 轮自然收尾时的清单校验：仍有 active/pending 项 → 被动通告
// 入队（QueueNoticePassive——只在下一轮真的开始时注入，绝不自动开轮）。全 done 或
// 无清单是干净的收尾态，什么都不做。off 档整个跳过（「清单收尾提示」是催促性
// 注入，与 off 档语义冲突）。
//
// 为什么不硬阻塞：跨轮长任务轮轮收尾都欠着清单是常态，阻塞会把正常节奏卡死；
// 被动通告 = 下一轮模型必然看到 + 用户在通告条上也看得到（清单本身在计划条上实时可见）。
func (s *Session) auditTodosAtRoundEnd() {
	if s.TodoPromptMode() == config.TodoPromptOff {
		return
	}
	s.mu.Lock()
	items := append([]tools.TodoItem(nil), s.todos...)
	s.mu.Unlock()
	if len(items) == 0 {
		return
	}
	_, act, pend := sessiondata.CountTodoStatus(items)
	if act == 0 && pend == 0 {
		return // 全 done：干净收尾
	}
	// 列出未完成项（active 优先——那正是「漂着」最扎眼的）
	var unfinished []string
	for _, it := range items {
		if it.Status != "done" {
			unfinished = append(unfinished, it.Content+"（"+map[string]string{"active": "进行中", "pending": "待办"}[it.Status]+"）")
		}
	}
	_ = s.QueueNoticePassive(fmt.Sprintf(todoAuditNotice, strings.Join(unfinished, "、")))
}
