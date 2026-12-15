// 演示数据源（M3 叙事）：主 Agent 只调度——思考选人 → agent_dispatch →
// dispatch 卡（子 Agent 全套执行：思考/读码/改码/确认门/跑测试）→ 验收
// 汇总。覆盖 UI 全部状态。事件形状与后端协议 1:1——接线换 WSAgent 即可。
import type { AgentEvent, AgentSource, ApprovalMode, ArchiveOutcome, AssistantConfig, AssistantSource, ChatClearResult, ChatSegmentResult, ChatSendFile, ChatSendImage, ChatTreeResult, CompactOutcome, ConfirmRequest, ContextUsage, FulltextSource, GitCommitDetail, GitLogResult, GitOverview, HistoryMessage, HistorySnapshot, JobAdminSource, JobInfo, JobLogResult, LogsSource, LogsTailResult, ProjectInstructions, ProjectMeta, RewindOutcome, SendOptions, SessionMeta, SessionStats, SetLeafOutcome, TodoItem, TreeNode } from "../../shared/types";
import { JOB_NOTICE_PREFIX, sortJobs, upsertJob } from "../../shared/jobs";
import { normalizeApproval } from "../../shared/approval";
import { MAIN_REASONING, SUB_REASONING, SUB_RESULT, MAIN_ANSWER, TODO_INITIAL, TODO_LATER, DISPATCH_TODOS, DISPATCH_TODOS_RUNNING, DISPATCH_TODOS_FINAL, FILES_CHANGED, SESSIONS } from "./data";

/** 演示的子会话 id 与它的模型（子 Agent = 独立会话，AGENTS.md §2.3）。
 *  卡上的子会话 id 徽标、子会话视图、childHistory 三处共用这一个常量——
 *  各写一份字面量的代价是标签页打开的是另一个 id（读不到历史）。 */
const DEMO_CHILD_SESSION = "demo-child-d1";
const DEMO_CHILD_MODEL = "deepseek-chat";
/** 派给子 Agent 的任务说明书（= 子会话历史里的第一条 user 消息）。 */
const SUB_TASK = "给 internal/agent 的工具循环加 per-tool 120s 超时兜底（超时回填错误不中断整轮；bash 超时逻辑不动）。验收：新增回归用例 + 全量测试绿。";

/** 演示的后台任务输出（逐行追加——模拟 go test 的进度）。 */
const DEMO_JOB_LINES = [
  "?   \tgithub.com/moyunteng/lxcode/internal/jobs\t[no test files]",
  "ok  \tgithub.com/moyunteng/lxcode/internal/protocol\t0.412s",
  "ok  \tgithub.com/moyunteng/lxcode/internal/store\t3.882s",
  "ok  \tgithub.com/moyunteng/lxcode/internal/agent\t4.106s",
  "ok  \tgithub.com/moyunteng/lxcode/internal/server\t19.204s",
];

type Listener = (ev: AgentEvent) => void;
type SessionScopedEvent = Extract<AgentEvent, { sessionId: string }>;
type DemoEvent = AgentEvent | {
  [E in SessionScopedEvent as E["type"]]: Omit<E, "sessionId">;
}[SessionScopedEvent["type"]];

/** 演示用的上下文占用（与真实后端同形状：used 优先真实用量，分类是估算拆分
 *  且之和 == used）。演示不接模型注册表，窗口按 128k 假定。 */
function demoContext(used: number): ContextUsage {
  const window = 128_000;
  const system = Math.round(used * 0.22);
  const tools = Math.round(used * 0.05);
  const toolResults = Math.round(used * 0.34);
  const reasoning = Math.round(used * 0.06);
  return { used, window, system, tools, tool_results: toolResults, reasoning, messages: used - system - tools - toolResults - reasoning };
}

/** 演示用的整段会话统计累加（与真后端同一形状：后端读库折叠整段日志，这里按轮
 *  累加内存里的演示事实）。
 *
 *  为什么演示也必须发它：**演示模式要能全量跑 UI**（AGENTS.md §2 前端一栏）——
 *  真后端有统计胶囊而演示没有的话，演示模式就跑不出这个界面，改动它时也没有
 *  可视的验收面。数字本身是演示事实（与 FILES_CHANGED 那些一样），不假装精确。 */
function demoStats(prev: SessionStats | undefined, usage: number, llmMs: number, toolMs: number, ttftMs: number): SessionStats {
  const base: SessionStats = prev ?? {
    turns: 0, steps: 0, llm_ms: 0, tool_ms: 0, ttft_ms: 0, ttft_steps: 0,
    decode_ms: 0, decode_tokens: 0, input_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, output_tokens: 0,
  };
  // 输入侧按输出量的固定倍数假造（演示不接 provider，没有真实分桶）：缓存读占大头，
  // 这样「缓存命中」这一栏在演示里也有意义
  const input = Math.round(usage * 1.2);
  const cacheRead = Math.round(input * 0.72);
  return {
    turns: base.turns + 1,
    steps: base.steps + 3,
    llm_ms: base.llm_ms + llmMs,
    tool_ms: base.tool_ms + toolMs,
    ttft_ms: base.ttft_ms + ttftMs,
    ttft_steps: base.ttft_steps + 3,
    decode_ms: base.decode_ms + Math.max(0, llmMs - ttftMs),
    decode_tokens: base.decode_tokens + usage,
    input_tokens: base.input_tokens + input - cacheRead,
    cache_read_tokens: base.cache_read_tokens + cacheRead,
    cache_write_tokens: base.cache_write_tokens,
    output_tokens: base.output_tokens + usage,
  };
}

export class DemoAgent implements AgentSource, JobAdminSource, LogsSource {
  label = "演示模式";
  readonly jobAdmin: JobAdminSource = this;
  /** 后端日志查看（logs.tail）：演示模式没有后端日志可看——tail 回明确文案，
   *  设置面板「日志」分区原样展示（与真后端「日志不可用」同语义）。 */
  readonly logsAdmin: LogsSource = {
    tail: () => Promise.reject(new Error("演示模式没有后端日志可看")),
  };
  /** logs.tail 的顶层转发（AgentSource.tail——WSAgent 同款双路访问形态）。 */
  tail(): Promise<LogsTailResult> { return this.logsAdmin.tail(); }
  /** 助手域（assistant.*，助手模式 P1）：最小演示实现（一个示例会话 + 固定回复）。 */
  readonly assistant: AssistantSource = {
    list: () => this.assistantList(),
    tasks: (projectId) => this.assistantTasks(projectId),
    newSession: () => this.assistantNewSession(),
    send: (sessionId, text, opts) => this.assistantSend(sessionId, text, opts),
    history: (sessionId, beforeSeq) => this.assistantHistory(sessionId, beforeSeq),
    childHistory: (sessionId, beforeSeq) => this.assistantChildHistory(sessionId, beforeSeq),
    cancel: (sessionId) => this.assistantCancel(sessionId),
    overrideBusy: (sessionId) => { this.emit(this.assistantMark({ type: "busyOverride", sessionId })); },
    confirm: (sessionId, id, allow, answer) => this.assistantConfirm(sessionId, id, allow, answer),
    compact: (sessionId) => this.assistantCompact(sessionId),
    clearContext: (sessionId, handoff) => this.assistantClearContext(sessionId, handoff),
    loadSegment: (sessionId, startSeq, endSeq) => this.assistantLoadSegment(sessionId, startSeq, endSeq),
    setApproval: (sessionId, mode) => this.assistantSetApproval(sessionId, mode),
    setModel: (sessionId, modelId) => this.assistantSetModel(sessionId, modelId),
    setEffort: (sessionId, effort) => this.assistantSetEffort(sessionId, effort),
    getConfig: () => this.assistantGetConfig(),
    setConfig: (cfg) => this.assistantSetConfig(cfg),
  };
  /** 历史消息全文检索（session.fulltext）：演示模式没有后端历史可搜——
   *  拒绝文案如实说明（侧栏据此隐藏「消息命中」区，fulltext 缺席口径）。 */
  readonly fulltext: FulltextSource = {
    searchMessages: () => Promise.reject(new Error("演示模式没有可检索的后端历史")),
  };
  private listeners = new Set<Listener>();
  private timers = new Map<string, ReturnType<typeof setTimeout>[]>();
  private confirmCallbacks = new Map<string, (allow: boolean) => void>();
  private pendingConfirms = new Map<string, ConfirmRequest>();
  private busySessions = new Set<string>();
  private sessions_ = SESSIONS;
  private currentSession = SESSIONS[0].id;
  private pendingNew = new Map<string, string>();
  /** 演示态每会话的权限档（真后端持在会话上；这里只记「用户改过什么」）。 */
  private approvals_ = new Map<string, ApprovalMode>();
  /** 演示态的新会话默认审批档（真后端持在 behavior.json；本地自管同形状）。 */
  private defaultApproval_: ApprovalMode = "confirm";
  /** 演示态每会话**选中的模型**（真后端持在 sessions.model；演示不接注册表，
   *  只记"用户给这条会话选了什么"——模型名直接用 id）。 */
  private models_ = new Map<string, string>();
  private efforts_ = new Map<string, string>();
  private emittingSession = "";
  /** 子会话的消息（演示态的「子会话历史」，见 childEmit / childHistory）。 */
  private childMsgs_: HistoryMessage[] = [];
  /** 主会话的消息（每会话一份——S3 淘汰后的恢复源，见 resumeSession）。 */
  private mainMsgs_ = new Map<string, HistoryMessage[]>();
  /** 演示态每个会话独立计轮（compact 用：累计过几轮就当作有可压区间）。 */
  private turns = new Map<string, number>();
  /** 演示态的整段会话统计（每会话一份——与真后端"整段日志折叠"同形状）。 */
  private stats_ = new Map<string, SessionStats>();
  /** 演示态的 seq 分配器（每会话独立自增）：撤回锚点必须由**产生消息的那一方**
   *  给号，前端不自己编号——真后端也一样（seq 是库里的序号，客户端编不出）。 */
  private seqBySession = new Map<string, number>();
  /** 演示态每会话的叶指针（真后端 = sessions.leaf_seq；0 = 空路径）。
   *  演示态没有分支存储，它只服务树面板的「你在这里」高亮与「回到最新」的落点。 */
  private leaf_ = new Map<string, number>();
  /** 演示的后台任务（内存态：与真实后端同一形状的 JobInfo 快照）。 */
  private jobs_: JobInfo[] = [];
  /** 每会话当前的后台任务 id（runTurn 起、finishDispatch 收尾——中间隔着
   *  确认门，拿不到局部变量）。 */
  private jobBySession_ = new Map<string, string>();
  private jobListeners = new Set<() => void>();
  /** 任务输出（逐行累积——readJobLog 返回「此刻的全量」，与真后端落盘日志同语义）。 */
  private jobOutput_ = new Map<string, string[]>();
  private projects_: ProjectMeta[] = [
    { id: "proj-demo-lxcode", name: "lxcode", path: "C:\\Users\\xzy\\Desktop\\my\\lxcode" },
    { id: "proj-demo-agent", name: "local-myt-agent", path: "C:\\Users\\xzy\\Desktop\\gs\\local-myt-agent" },
  ];

  subscribe(listener: Listener): () => void {
    this.listeners.add(listener);
    this.emit({ type: "ready", server: "lxcode", version: "2", busy: this.busySessions.has(this.currentSession) });
    this.emit({ type: "connectionChanged", connected: true }); // 本地模拟：恒已连接
    this.emit({ type: "sessionFocused", id: this.currentSession });
    return () => this.listeners.delete(listener);
  }

  send(sessionId: string, text: string, opts?: SendOptions): void {
    // 附件（图片批次 B）：演示模式没有后端可落盘——附件不进演示流水线，
    // 只在乐观呈现层折算成一行摘要文本（「[图片]×N [文件]×M」），保证
    // 附件选择/预览全链路可玩、发送不炸。
    const hasAtts = Boolean(opts?.images?.length || opts?.files?.length);
    const attsText = !hasAtts ? "" : [
      opts?.images?.length ? `[图片]×${opts.images.length}` : "",
      opts?.files?.length ? `[文件]×${opts.files.length}` : "",
    ].filter(Boolean).join(" ");
    const display = text.trim() || attsText;
    if (!sessionId || !display || this.busySessions.has(sessionId)) return;
    // 演示模式**不需要**乐观用户气泡：下面的 userMessage 是同步 emit 的——
    // 没有可感知的空窗，先插 pending 块反而要靠 FIFO 去重兜一层（真后端的
    // 乐观气泡在 ws/index.ts 的 send 里发）。
    this.busySessions.add(sessionId);
    if (this.pendingNew.has(sessionId)) {
      const ws = this.pendingNew.get(sessionId) ?? "";
      this.pendingNew.delete(sessionId);
      this.sessions_ = [
        { id: sessionId, title: display.length > 24 ? display.slice(0, 24) + "…" : display, updatedAt: "刚刚", messages: 1, workspace: ws },
        ...this.sessions_,
      ];
      this.emit({ type: "sessionsChanged" });
    }
    this.emit({ type: "userMessage", sessionId, text: display, seq: this.nextSeq(sessionId) });
    // 主会话历史同步录制（resumeSession 重放的数据源）：userMessage 占一个 seq，
    // 与事件同一条事实——不另编一份。
    this.recordMain(sessionId, { role: "user", content: display, seq: this.seqBySession.get(sessionId) });
    this.emit({ type: "busy", sessionId, busy: true });
    this.runTurn(sessionId, display, this.seqBySession.get(sessionId) ?? 0);
  }

  /** 下一条消息的 seq（每会话自增——与真后端的库内序号同语义：只要求同一会话内
   *  唯一且递增，撤回按它锚定）。 */
  private nextSeq(sessionId: string): number {
    const n = (this.seqBySession.get(sessionId) ?? 0) + 1;
    this.seqBySession.set(sessionId, n);
    // 演示态的历史是一条直线：叶跟着最新的 seq 走（真后端由 store 维护 leaf_seq）。
    this.leaf_.set(sessionId, n);
    return n;
  }

  /** 中途改权限档（演示模式没有后端）：本地记下 + 广播同形状的事件。
   *
   *  广播这一步是刻意的——真后端改档会广播给所有端，演示里照做，那条
   *  「广播 → 设置反向同步」的路径才在演示模式里也走得到（无后端也能验 UI）。 */
  async setApproval(mode: ApprovalMode, sessionId?: string): Promise<void> {
    const target = sessionId && sessionId !== "" ? sessionId : this.currentSession;
    const approval = normalizeApproval(mode);
    this.approvals_.set(target, approval);
    this.emit({ type: "approvalChanged", sessionId: target, approval });
  }

  /** 落库草稿（演示模式没有后端）：no-op。签名与 WS 版对齐（AgentSource 契约），
   *  调用方（use-rewind 的防抖写点）不感知数据来源。 */
  async setDraft(_sessionId: string, _text: string): Promise<void> {}

  /** 改**当前会话**选中的模型（演示态：本地记下 + 广播同形状的事件）。
   *
   *  广播这一步是刻意的——真后端 chat.model 会广播 chat.modelChanged 给所有端，
   *  演示里照做，那条「广播 → 归约层按会话落 model」的路径才在演示模式里也走得到
   *  （无后端也能验 UI）。只改这条会话：其他会话的 model 不受影响（作用域语义）。
   *
   *  **与真实现的差异**：demo 没有子会话运行时与双投，显式传 sessionId 时直接
   *  按它记/广播（真实现是「缺省回落连接焦点」），归约层对收到的
   *  modelChanged 一视同仁——所以「子会话页选模型 → 子会话 state 更新」这条
   *  UI 链路在演示模式里同样走得到。 */
  async setSessionModel(modelId: string, sessionId?: string): Promise<void> {
    if (!modelId) throw new Error("model 不能为空");
    const target = sessionId && sessionId !== "" ? sessionId : this.currentSession;
    this.models_.set(target, modelId);
    this.emit({ type: "modelChanged", sessionId: target, model: modelId });
  }

  async setSessionEffort(effort: string, sessionId?: string): Promise<void> {
    const target = sessionId && sessionId !== "" ? sessionId : this.currentSession;
    const norm = effort || "medium";
    this.efforts_.set(target, norm);
    this.emit({ type: "effortChanged", sessionId: target, effort: norm });
  }

  /** 读「新会话默认审批档」（演示态：本地自管——真后端读 behavior.json）。 */
  async defaultApproval(): Promise<ApprovalMode> {
    return this.defaultApproval_;
  }

  /** 写「新会话默认审批档」（演示态）：本地记下 + 广播同形状的事件——
   *  真后端 set 会广播 settings.defaultApproval.changed，演示里照做，
   *  设置面板的「订阅 changed 对齐显示」路径在演示模式里也走得到。 */
  async setDefaultApproval(mode: ApprovalMode): Promise<void> {
    this.defaultApproval_ = normalizeApproval(mode);
    this.emit({ type: "defaultApprovalChanged", approval: this.defaultApproval_ });
  }

  async confirm(sessionId: string, id: string, allow: boolean): Promise<void> {
    if (this.pendingConfirms.get(sessionId)?.id !== id) throw new Error("确认请求已失效");
    const cb = this.confirmCallbacks.get(sessionId);
    this.pendingConfirms.delete(sessionId);
    this.confirmCallbacks.delete(sessionId);
    cb?.(allow);
  }

  /** 回答 ask_user 的提问（演示模式）：演示脚本不产生 ask_user 调用，这里
   *  按「已回答」放行挂起请求——接口形状与真后端一致（Backend 同构），行为
   *  简化（没有文本可回传，演示流水线也消费不到它）。 */
  async answer(sessionId: string, id: string, _text: string): Promise<void> {
    if (this.pendingConfirms.get(sessionId)?.id !== id) throw new Error("提问请求已失效");
    const cb = this.confirmCallbacks.get(sessionId);
    this.pendingConfirms.delete(sessionId);
    this.confirmCallbacks.delete(sessionId);
    cb?.(true);
  }

  cancel(sessionId: string): void {
    if (!this.busySessions.has(sessionId)) return;
    this.clearTimers(sessionId);
    this.pendingConfirms.delete(sessionId);
    this.confirmCallbacks.delete(sessionId);
    this.emit({ type: "error", sessionId, message: "已取消（保留已生成部分）", aborted: true });
    this.finish(sessionId);
  }

  /** 假忙自愈的快照确认（AgentSource.sessionBusy）：演示态的忙闲事实源就是
   *  busySessions——照实回（不发任何归约事件，与 WSAgent 的只读对账同语义）。 */
  async sessionBusy(sessionId: string): Promise<boolean> {
    return this.busySessions.has(sessionId);
  }

  /** 假忙自愈的受控覆盖（AgentSource.overrideBusy，本地事件不经后端）：发
   *  busyOverride 归约进主域 state（busy=false）——与助手域 overrideBusy 同一条
   *  语义，只是不打 space 标记（主域路由）。 */
  overrideBusy(sessionId: string): void {
    this.emit({ type: "busyOverride", sessionId });
  }

  /** 手动压缩（演示）：每会话独立的轮次与压缩事件。 */
  async compact(sessionId: string): Promise<CompactOutcome> {
    if (this.busySessions.has(sessionId)) throw new Error("生成中不能压缩（先停止）");
    const rounds = this.turns.get(sessionId) ?? 0;
    this.turns.set(sessionId, rounds + 1);
    if (rounds < 1) return { compacted: false };
    const before = 38_400 + rounds * 900;
    const after = Math.round(before * 0.3);
    this.emit({
      type: "compacted", sessionId, before, after, shadowed: rounds * 4, manual: true,
      summary: "## 主要请求与意图\n- 演示：压缩早期历史\n\n## 当前工作\n- 演示模式的压缩标记块",
    });
    return { compacted: true, before, after, shadowed: rounds * 4 };
  }

  async clearContext(sessionId: string, handoff?: string): Promise<ChatClearResult> {
    if (this.busySessions.has(sessionId)) throw new Error("生成中不能开启新对话段（先停止）");
    const seq = this.nextSeq(sessionId);
    const trimmed = handoff?.trim() ?? "";
    const msg: HistoryMessage = { role: "user", content: trimmed, seq, segment_break: true };
    this.recordMain(sessionId, msg);
    this.emit({ type: "cleared", sessionId, breakSeq: seq, handoff: trimmed });
    return { session_id: sessionId, break_seq: seq, handoff: trimmed };
  }

  async loadSegment(sessionId: string, startSeq: number, endSeq: number): Promise<ChatSegmentResult> {
    const msgs = (this.mainMsgs_.get(sessionId) ?? []).filter((m) => (m.seq ?? 0) >= startSeq && (endSeq <= 0 || (m.seq ?? 0) <= endSeq));
    return { session_id: sessionId, start_seq: startSeq, end_seq: endSeq, messages: msgs };
  }

  /** 会话回退（演示模式没有后端）：本地截断 + 广播同形状事件——UI 走的是与真实
   *  链路**完全同一条**归约路径（发 rewound → 归约器 planRewind 截断）。
   *
   *  演示不落库，所以「后端对齐」退化成"内存里本来就只有这一份时间线"，没有
   *  失败路径可对齐（真后端那份对齐见 agent/ws/index.ts 的 rewind）。
   *  `files` 参数在演示态无副作用（没有磁盘可还原）——**如实回空结果**而不是
   *  假装还原了几个文件。 */
  async rewind(sessionId: string, seq: number, files?: boolean): Promise<RewindOutcome> {
    this.emit({ type: "rewound", sessionId, seq, removed: 0 });
    this.leaf_.set(sessionId, Math.max(0, seq - 1));
    this.emit({ type: "leafChanged", sessionId, leafSeq: this.leaf_.get(sessionId) ?? 0, removed: 0 });
    return { removed: 0, leaf_seq: this.leaf_.get(sessionId) ?? 0, branched: true, ...(files ? { files: {} } : {}) };
  }

  /** 切叶（演示态）：移动 leaf 指针 + 广播同形状的 leafChanged。
   *
   *  演示态没有分支存储（seq 是每会话自增的单调计数器，历史只有一条线），所以
   *  「切到某节点」退化成"把 leaf 指到那里"——树面板拿到的是一条直线（见 tree）。
   *  这是**诚实的降级**：演示模式本来就演不出分支，而不是把按钮做成点了没反应。 */
  async setLeaf(sessionId: string, seq: number, files?: boolean): Promise<SetLeafOutcome> {
    const prev = this.leaf_.get(sessionId) ?? 0;
    this.leaf_.set(sessionId, seq);
    this.emit({
      type: "leafChanged", sessionId, leafSeq: seq,
      ...(prev > 0 ? { prevLeafSeq: prev } : {}),
      removed: 0,
      ...(files ? { files: {} } : {}),
    });
    return { leafSeq: seq, removed: 0, ...(files ? { files: {} } : {}) };
  }

  /** 读会话树（演示态）：**按演示事实造**——每轮一条 user 节点（seq = 轮次号，与
   *  `chat.userMessage` 给的 seq 同一套编号），另加一条废弃分支（第 2 轮之后分叉）。
   *
   *  为什么按轮次号而不是另立一套 id：演示态的 seq 分配器每轮 +1（见 nextSeq），
   *  所以「第 N 轮 = seq N」；树节点用同一套号，`setLeaf`/`rewind` 的 seq 才与树上的
   *  节点对得上（两套号会让"点第 3 轮切过去"落到别的轮）。
   *
   *  为什么造一条废弃分支：分支/灰化/「你在这里」是本面板的主要信息，单链直线演示
   *  不出它们（AGENTS.md §2：演示要能全量跑 UI）。分支节点用 `turns + 1` 当 seq
   *  （在演示态里不与任何真实消息冲突——它只活在树里）。
   *
   *  user-only（2026-12 用户拍板）：树上只有 user 节点；文件徽标按演示事实给
   *  （第 3 轮「改了 2 个文件」）。 */
  async tree(sessionId: string, opts?: { maxNodes?: number; include?: "compact" | "full" }): Promise<ChatTreeResult> {
    const turns = this.seqBySession.get(sessionId) ?? 0;
    const leaf = this.leaf_.get(sessionId) ?? turns;
    const branchSeq = turns + 1;
    const raw: TreeNode[] = [];
    for (let t = 1; t <= turns; t++) {
      raw.push({
        seq: t,
        parentSeq: t - 1,
        kind: "user",
        turn: t,
        summary: `演示消息 ${t}`,
        children: 0, // 下面统一按 parent 计数
        onPath: false, // 下面按 leaf 回溯统一算
        // 第 3 轮演「改了 2 个文件（含 1 个子 Agent）」——徽标有内容
        ...(t === 3 ? { files: 2, childFiles: 1 } : {}),
      });
    }
    // 废弃分支：从第 2 轮分叉（轮数够多时才造，否则一个分支点都没有意义）
    if (turns >= 3) {
      raw.push({
        seq: branchSeq,
        parentSeq: 2,
        kind: "user",
        turn: 3,
        summary: "（废弃分支）换个方向试试",
        children: 0,
        onPath: false,
      });
    }
    const bySeq = new Map(raw.map((n) => [n.seq, n]));
    // children：直接子节点数（>1 = 分支点）
    for (const n of raw) {
      if (n.parentSeq > 0) {
        const p = bySeq.get(n.parentSeq);
        if (p) p.children += 1;
      }
    }
    // on_path：沿 parent 链从 leaf 回溯（与真后端同一套判据）
    for (let cur = leaf, guard = 0; cur > 0 && guard <= raw.length + 1; guard++) {
      const n = bySeq.get(cur);
      if (!n) break;
      n.onPath = true;
      cur = n.parentSeq;
    }
    const max = opts?.maxNodes && opts.maxNodes > 0 ? opts.maxNodes : 2000;
    const total = raw.length;
    const nodes = raw.length > max ? raw.slice(raw.length - max) : raw;
    return { leafSeq: leaf, nodes, total, ...(nodes.length < total ? { truncated: true } : {}) };
  }

  async newSession(workspace?: string): Promise<string> {
    const id = "20260911-" + new Date().toTimeString().slice(0, 8).replaceAll(":", "") + "-n" + Math.floor(Math.random() * 90 + 10);
    this.pendingNew.set(id, workspace ?? "");
    this.currentSession = id;
    this.emit({ type: "sessionFocused", id });
    return id;
  }

  /** git.overview（演示）：简化假数据——保持 Git 管理页在无后端时全量可看，
   *  不假装是真实仓库状态（路径/分支名用演示项目的占位值）。 */
  async gitOverview(projectId?: string): Promise<GitOverview> {
    const project = this.projects_.find((p) => p.id === projectId) ?? this.projects_[0];
    if (!project) throw new Error("演示模式没有可展示的项目");
    return {
      path: project.path,
      branch: "main",
      dirty: [
        { path: "internal/agent/session.go", kind: "modified" },
        { path: "docs/demo-notes.md", kind: "untracked" },
      ],
      branches: [
        { name: "main", current: true, ahead: 0, behind: 0 },
        {
          name: `lxcode/session-${SESSIONS[0]?.id ?? "demo"}`, current: false, ahead: 2, behind: 0,
          session_id: SESSIONS[0]?.id, session_title: SESSIONS[0]?.title,
          has_worktree: true, worktree_path: `${project.path}\\worktrees\\demo`, dirty_count: 1,
        },
        { name: "lxcode/session-demo-archived", current: false, ahead: 1, behind: 0, session_id: "demo-archived", session_title: "已归档的演示会话", archived: true, merged: true },
      ],
      commits: [
        { hash: "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c", message: "演示：接入 Git 管理页真实数据", author: "demo", when: new Date().toISOString() },
        { hash: "1029384756afbccddeeff0011223344556677889", message: "演示：子会话视图实时流", author: "demo", when: new Date(Date.now() - 86_400_000).toISOString() },
      ],
    };
  }

  /** git.diff（演示）：返回一小段演示 diff 文本，渲染链路照常可走。 */
  async gitDiff(_projectId: string, path: string, commit?: string): Promise<string> {
    const label = commit ? `（提交 ${commit.slice(0, 7)}）` : "";
    return `+++ b/${path}\n@@ -1,2 +1,3 @@\n-演示模式没有真实仓库\n+演示 diff${label}：这是演示数据，不是真实文件内容\n+渲染链路与真实模式同一条\n`;
  }

  /** git.commit（演示）：返回演示提交详情。 */
  async gitCommit(_projectId: string, hash: string): Promise<GitCommitDetail> {
    return {
      hash,
      parents: ["0000000000000000000000000000000000000000"],
      message: "演示提交：示例历史详情",
      body: "演示模式下的提交正文示例。\n连接真实后端后将展示仓库真实提交信息与改动文件。",
      author: "demo",
      when: new Date().toISOString(),
      additions: 12,
      deletions: 3,
      files: [
        { path: "src/App.tsx", kind: "modified", additions: 10, deletions: 3 },
        { path: "README.md", kind: "added", additions: 2, deletions: 0 },
      ],
    };
  }

  /** git.log（演示）：返回演示历史列表。 */
  async gitLog(projectId: string, opts?: { skip?: number; limit?: number; query?: string }): Promise<GitLogResult> {
    const overview = await this.gitOverview(projectId);
    const q = (opts?.query ?? "").trim().toLowerCase();
    const filtered = q
      ? overview.commits.filter((c) => c.message.toLowerCase().includes(q) || c.hash.toLowerCase().startsWith(q))
      : overview.commits;
    const skip = opts?.skip ?? 0;
    const limit = opts?.limit ?? 30;
    return {
      commits: filtered.slice(skip, skip + limit),
      has_more: skip + limit < filtered.length,
    };
  }

  /** 起合并进程（演示）：没有后端可发起——回一个演示任务 id，UI 链路照常可走
   *  （入口可用、按钮有反馈），但不假造任何后端事件。 */
  async mergeRequest(_sessionId: string, _targetBranch?: string): Promise<string> {
    return "demo-merge";
  }

  async resumeSession(id: string): Promise<void> {
    this.currentSession = id;
    // 会话级模型：演示态没有库，按记下的选择回带一次（与真链路 chat.history 的
    // model 键同契约）。用 modelChanged 而不是 historyLoaded——后者会按 messages
    // 重建时间线，空快照会把演示的对话流抹掉。
    const picked = this.models_.get(id);
    if (picked) this.emit({ type: "modelChanged", sessionId: id, model: picked });
    // S3 淘汰恢复：demo 没有连接层 loadedSessions 记忆，淘汰通知对它是 no-op；
    // 恢复靠**重放录制的历史**——只在 store 里没有该会话的 state 时发（state 还
    // 在的会话走「本地秒回」语义，重放会把正在跑的时间线重建一遍）。
    const msgs = this.mainMsgs_.get(id) ?? [];
    if (msgs.length > 0) {
      this.emit({ type: "historyLoaded", sessionId: id, history: { sessionId: id, messages: msgs, busy: this.busySessions.has(id), pending: this.pendingConfirms.get(id) ?? null } });
    }
    this.emit({ type: "sessionFocused", id });
  }

  /** S3 淘汰通知（AgentSource 可选能力，接口对齐）：演示没有连接层的
   *  loadedSessions 记忆——淘汰清账对它无事可做；恢复走 resumeSession 的历史
   *  重放（见上）。 */
  forgetLoadedSessions(ids: readonly string[]): void {
    void ids;
  }

  renameSession(id: string, title: string): void {
    const t = title.trim();
    if (!t) return;
    this.sessions_ = this.sessions_.map((s) => (s.id === id ? { ...s, title: t, updatedAt: "刚刚" } : s));
    this.emit({ type: "sessionsChanged" });
  }

  archiveSession(id: string): Promise<ArchiveOutcome> {
    this.sessions_ = this.sessions_.map((s) => (s.id === id ? { ...s, archived: true } : s));
    if (this.currentSession === id) this.newSession();
    this.emit({ type: "sessionsChanged" });
    return Promise.resolve({ archived: true });
  }

  unarchiveSession(id: string): void {
    this.sessions_ = this.sessions_.map((s) => (s.id === id ? { ...s, archived: false } : s));
    this.emit({ type: "sessionsChanged" });
  }

  async deleteSession(id: string): Promise<void> {
    if (this.busySessions.has(id) || (id === this.assistantSessionId && this.assistantBusy)) {
      throw new Error("会话正在运行中，请先停止后再删除");
    }
    if (id === this.assistantSessionId) {
      this.assistantMsgs = [];
      this.assistantSessionId = "";
      this.emit({ type: "sessionChanged", id, reason: "deleted" });
      return;
    }
    this.sessions_ = this.sessions_.filter((s) => s.id !== id);
    this.mainMsgs_.delete(id);
    this.stats_.delete(id);
    this.models_.delete(id);
    this.pendingConfirms.delete(id);
    this.emit({ type: "sessionsChanged" });
    this.emit({ type: "sessionChanged", id, reason: "deleted" });
    if (this.currentSession === id) {
      const next = this.sessions_.find((s) => !s.archived);
      if (next) void this.resumeSession(next.id);
      else void this.newSession();
    }
  }

  sessions(): SessionMeta[] {
    return this.sessions_;
  }

  /** 读子会话历史（演示态：由**录制的事件序**重建，见 childEmit）。
   *
   *  子 Agent = 独立会话（AGENTS.md §2.3）：真实后端把它的 messages 落进库，
   *  演示数据源不落库——所以派发过程一边发事件一边记进 childMsgs_，这里按同一个
   *  子会话 id 返回。经 historyBlocks 映射后与真实链路的回放**共用一份映射**。
   *
   *  别的 id（不存在/老调用方）返回**空快照**，不编内容；也不抛错：演示模式里
   *  根本没有那个子会话，报错会把"演示没有后端"说成"读取失败"。 */
  async childHistory(sessionId: string, beforeSeq?: number): Promise<HistorySnapshot> {
    void beforeSeq; // 演示数据源没有更早的历史：ignored（不分页）
    const snapshot: HistorySnapshot = sessionId !== DEMO_CHILD_SESSION
      ? { sessionId, messages: [], busy: false, pending: null }
      : {
        sessionId,
        messages: this.childMsgs_,
        busy: false,
        // 挂起确认挂在**父会话**（确认门代理，AGENTS.md §2.3）——子会话自己没有 pending，
        // 所以这里如实报 null；子会话视图里那张待裁决卡来自实时事件（store 的双投）。
        pending: null,
        // todos 整键缺席 = 未知（wire 统一约定）：演示子会话的清单来自实时
        // todo.updated 双投，快照不编一份（键缺席时前端保留本地已显示的清单）。
        model: DEMO_CHILD_MODEL,
        // 子会话**自己的**两份读数（与真链路的 chat.history{子会话} 同契约）：
        // 真后端按子会话自己的 id 折叠它的日志、并把子会话自己的 context 挂上
        //（session_ops.go 的 history / emit.go 的 sessionStatsOf）。
        // 缺席时子会话页会显示中性态（"—" / 不渲染统计胶囊）——演示要能跑出这个界面。
        context: demoContext(9_800),
        stats: this.stats_.get(sessionId) ?? demoStats(undefined, 730, 2_400, 1_100, 380),
      };
    // child 标记（与 WSAgent.childHistory 同一份契约）：子会话历史里非通告的 user
    // 消息 = 主 Agent 派发的任务说明书，historyBlocks 据此渲染「任务」块而不是用户气泡。
    snapshot.child = true;
    // 与 WSAgent.childHistory **同一份契约**：发 historyLoaded（sessionId 是子会话自己的），
    // 让 store 把子会话自己的 state 建起来——子会话视图要看到实时流，就得先有它自己的
    // state（历史是基线、随后的事件是增量）。漏了这一条的后果在真链路上就是用户报的
    //「点开之后他里面就没有接着思考」；在演示态就是标签页永远显示"没有可显示的历史"。
    this.emit({ type: "historyLoaded", sessionId, history: snapshot });
    return snapshot;
  }

  /** 子会话消息的录制（演示态的「子会话历史」）。
   *
   *  录的时机就是事件发出的时机——记的是"子 Agent 真产出过什么"，不预先编一份：
   *    delta(reasoning/text) → 续写当前 assistant 消息（reasoning_content / content）；
   *    toolCall             → 新起一条带 tool_calls 的 assistant 消息；
   *    toolResult           → 一条 tool 消息（按 tool_call_id 配对）。
   *  其余事件（confirmRequest / done）不是消息，只发不记。 */
  private childEmit(ev: DemoEvent) {
    const last = this.childMsgs_[this.childMsgs_.length - 1];
    if (ev.type === "delta") {
      if (last && last.role === "assistant" && !last.tool_calls) {
        if (ev.kind === "text") last.content += ev.text;
        else last.reasoning_content = (last.reasoning_content ?? "") + ev.text;
      } else {
        this.childMsgs_.push({
          role: "assistant",
          content: ev.kind === "text" ? ev.text : "",
          reasoning_content: ev.kind === "reasoning" ? ev.text : "",
        });
      }
    } else if (ev.type === "toolCall") {
      this.childMsgs_.push({
        role: "assistant", content: "",
        tool_calls: [{ id: ev.id, function: { name: ev.name, arguments: ev.arguments } }],
      });
    } else if (ev.type === "toolResult") {
      this.childMsgs_.push({ role: "tool", tool_call_id: ev.id, content: ev.content });
    }
    this.emit(ev);
  }

  projects(): ProjectMeta[] {
    return this.projects_;
  }

  /** 演示模式的项目守则（内存态：项目 id → 内容）。 */
  private instructions_ = new Map<string, string>();

  /** 添加项目（演示模式：本地数组操作——可验；不真碰文件系统/git）。
   *  与真实现同契约：resolve 新项目的 ProjectMeta（含 id），失败 reject。 */
  async addProject(name: string, path: string): Promise<ProjectMeta> {
    const meta: ProjectMeta = { id: "proj-" + Math.random().toString(36).slice(2, 8), name, path };
    this.projects_ = [meta, ...this.projects_];
    this.emit({ type: "projectsChanged" });
    return meta;
  }

  /** 移除项目（演示模式：只从列表拿掉——不删会话、不碰磁盘，与真后端同语义）。 */
  async removeProject(id: string): Promise<void> {
    this.projects_ = this.projects_.filter((p) => p.id !== id);
    this.emit({ type: "projectsChanged" });
  }

  /** 读项目守则（演示模式：内存态——可编辑可保存，刷新即失）。 */
  async readInstructions(projectId: string): Promise<ProjectInstructions> {
    const p = this.projects_.find((x) => x.id === projectId);
    const path = p ? `${p.path}\\AGENTS.md` : "AGENTS.md";
    const content = this.instructions_.get(projectId) ?? "";
    return { path, content, exists: content !== "" };
  }

  /** 写项目守则（演示模式：内存态）。 */
  async saveInstructions(projectId: string, content: string): Promise<void> {
    this.instructions_.set(projectId, content);
  }

  get currentId(): string {
    return this.currentSession;
  }

  // ---- JobAdminSource（后台任务——演示也要能全量跑 UI） ----

  jobs(): JobInfo[] {
    return this.jobs_;
  }

  onJobsChanged(listener: () => void): () => void {
    this.jobListeners.add(listener);
    return () => this.jobListeners.delete(listener);
  }

  async listJobs(sessionId?: string): Promise<JobInfo[]> {
    return sessionId ? this.jobs_.filter((j) => j.session_id === sessionId) : this.jobs_;
  }

  /** 用户点「结束」：与真后端同语义（Manager.Kill(id, EndedUser)）——
   *  置 killed/ended_by=user 并广播 settled，唤醒语义由后端负责（演示不唤醒）。 */
  async killJob(id: string): Promise<JobInfo> {
    const job = this.jobs_.find((j) => j.id === id);
    if (!job) throw new Error("任务不存在（可能已结束）");
    return this.settleDemoJob(id, "killed", "user", "用户请求结束");
  }

  /** 读全量输出（演示：内存里累积到此刻的行）。 */
  async readJobLog(id: string): Promise<JobLogResult> {
    const job = this.jobs_.find((j) => j.id === id);
    if (!job) throw new Error("任务不存在（可能已结束）");
    return { data: (this.jobOutput_.get(id) ?? []).join("\n"), truncated: false };
  }

  /** 起一个演示后台任务（runTurn 里调用——「顶栏角标点亮 + 面板出现任务」由此而来；
   *  时间线不再出任务卡，事件 emit 只喂面板缓存与通告链路）。 */
  private startDemoJob(sessionId: string): string {
    const id = "job-demo-" + Math.random().toString(36).slice(2, 7);
    this.jobOutput_.set(id, []);
    const job: JobInfo = {
      id,
      kind: "bash",
      label: "go test ./... -count=1",
      status: "running",
      ended_by: "",
      detail: "",
      session_id: sessionId,
      // 演示没有派发（没有子会话），时间线归属就是当前会话
      owner_session_id: sessionId,
      started_at: new Date().toISOString(),
      finished_at: "",
      output_tail: "",
      output_path: `sessions/jobs/${id}.log`,
    };
    this.applyJob(job);
    this.emit({ type: "jobStarted", sessionId, job });
    return id;
  }

  /** 追加一行输出（时间线卡片与面板都不轮询——点「查看输出」拉此刻的全量）。 */
  private appendDemoJobOutput(id: string, line: string) {
    const lines = this.jobOutput_.get(id);
    if (!lines) return;
    lines.push(line);
  }

  /** 收尾（定时收尾与用户点「结束」共用一条路径——与后端一致）。
   *  **已结束的任务不再被改写**：契约里 Settle 重复调用是 no-op，用户先点了
   *  「结束」之后脚本的定时收尾不能把它改回「正常结束」（否则「你停的」会
   *  在几秒后自己变成「正常结束」，用户会以为按钮没生效）。 */
  private settleDemoJob(id: string, status: JobInfo["status"], by: JobInfo["ended_by"], detail: string): JobInfo {
    const job = this.jobs_.find((j) => j.id === id);
    if (!job) throw new Error("任务不存在（可能已结束）");
    if (job.status !== "running" && job.status !== "stopping") return job;
    const lines = this.jobOutput_.get(id) ?? [];
    const next: JobInfo = {
      ...job,
      status,
      ended_by: by,
      detail,
      finished_at: new Date().toISOString(),
      output_tail: lines.join("\n"),
    };
    this.applyJob(next);
    this.emit({ type: "jobSettled", sessionId: next.session_id, job: next });
    return next;
  }

  /** 任务快照 → 缓存 + 通知（与 WSAgent 的 applyJob 同款：面板订阅这份缓存）。 */
  private applyJob(job: JobInfo) {
    this.jobs_ = sortJobs(upsertJob(this.jobs_, job));
    this.jobListeners.forEach((l) => l());
  }

  // ---- 编排（M3：主 Agent 调度叙事） ----

  private emit(ev: DemoEvent) {
    const global = ["ready", "sessionFocused", "operationError", "sessionChanged", "sessionsChanged", "projectsChanged"].includes(ev.type);
    const scoped = "sessionId" in ev || !this.emittingSession || global
      ? ev
      : { ...ev, sessionId: this.emittingSession };
    this.listeners.forEach((l) => l(scoped as unknown as AgentEvent));
  }

  private at(sessionId: string, ms: number, fn: () => void) {
    const timers = this.timers.get(sessionId) ?? [];
    const timer = setTimeout(() => {
      this.timers.set(sessionId, (this.timers.get(sessionId) ?? []).filter((item) => item !== timer));
      const previous = this.emittingSession;
      this.emittingSession = sessionId;
      try { fn(); } finally { this.emittingSession = previous; }
    }, ms);
    timers.push(timer);
    this.timers.set(sessionId, timers);
  }

  private clearTimers(sessionId: string) {
    for (const timer of this.timers.get(sessionId) ?? []) clearTimeout(timer);
    this.timers.delete(sessionId);
  }

  private finish(sessionId: string) {
    this.busySessions.delete(sessionId);
    this.turns.set(sessionId, (this.turns.get(sessionId) ?? 0) + 1);
    this.emit({ type: "busy", sessionId, busy: false });
  }

  // ---- 主会话历史录制/重放（S3 淘汰的恢复源，见 resumeSession / forgetLoadedSessions）----

  /** 录一条主会话消息（按会话分表；与真实链路的「事件序即历史」对齐——这里录的
   *  就是 emit 过的事件，不预先编一份）。 */
  private recordMain(sessionId: string, msg: HistoryMessage): void {
    const list = this.mainMsgs_.get(sessionId) ?? [];
    list.push(msg);
    this.mainMsgs_.set(sessionId, list);
  }

  /** 续写指定会话历史最后一条 assistant 消息（delta 流的录制形态——与 childEmit
   *  同一份映射：无正文先开一条，续写补 content）。 */
  private appendMainText(sessionId: string, text: string): void {
    const list = this.mainMsgs_.get(sessionId) ?? [];
    const last = list[list.length - 1];
    if (last && last.role === "assistant" && !last.tool_calls) last.content += text;
    else list.push({ role: "assistant", content: text });
    this.mainMsgs_.set(sessionId, list);
  }

  private runTurn(sessionId: string, task: string, seq: number) {
    // ---- 主 Agent：思考（选人与拟任务）----
    let t = 300;
    MAIN_REASONING.forEach((line) => {
      this.at(sessionId, t, () => this.emit({ type: "delta", kind: "reasoning", text: line + "\n" }));
      t += 480 + Math.random() * 260;
    });

    // ---- 主 Agent：任务清单（调度视角）----
    this.at(sessionId, t + 300, () => {
      this.recordMain(sessionId, { role: "assistant", reasoning_content: "", content: "", tool_calls: [{ id: "d1", function: { name: "agent_dispatch", arguments: JSON.stringify({ agent: "coder", task: "给 internal/agent 的工具循环加 per-tool 120s 超时兜底" }) } }] });
      this.emit({ type: "todoUpdated", items: TODO_INITIAL });
    });

    // ---- 主 Agent：派发（dispatch 卡开）----
    this.at(sessionId, t + 900, () => {
      this.appendMainText(sessionId, "这个任务边界清晰，我派**代码 Agent**去做，稍等。\n\n");
      this.emit({ type: "delta", kind: "text", text: "这个任务边界清晰，我派**代码 Agent**去做，稍等。\n\n" });
    });
    // 事件序与真实后端一致：模型先发工具调用（agent_dispatch），内核再开
    // 子上下文。store 对 agent_dispatch 不建工具行（卡才是它的渲染形态）
    // ——这里照发，保证 demo 复现真实链路的事件序（重复渲染类回归可测）。
    this.at(sessionId, t + 1500, () => {
      this.emit({
        type: "toolCall", id: "d1", name: "agent_dispatch",
        arguments: JSON.stringify({ agent: "coder", task: "给 internal/agent 的工具循环加 per-tool 120s 超时兜底" }),
      });
    });
    this.at(sessionId, t + 1600, () => {
      // 子会话的任务说明书 = 它历史里的第一条 **user** 消息（真实后端同样如此：
      // openChildSession 把任务作为 history[0] 投进去）。先记再发——childHistory
      // 打开标签页时要能读到它。
      this.childMsgs_ = [{ role: "user", content: SUB_TASK }];
      this.emit({
        type: "dispatchStart", dispatchId: "d1", childSessionId: DEMO_CHILD_SESSION,
        agentId: "coder", agentName: "代码 Agent",
        agentColor: "#3b82f6",
        task: SUB_TASK,
        // todo 契约：主 Agent 预拆的清单初稿（卡上第一秒显示计划）
        todos: DISPATCH_TODOS,
      });
    });

    // ---- 后台任务（jobs）：长命令走 run_in_background，不占这一轮 ----
    // 起任务挂在时间轴上（与真实链路一致：工具返回 job id 是在那一轮的中段，
    // 不是轮一开始就凭空多出一个任务），输出随进程推进逐行增长——点「查看输出」
    // 能拉到此刻的全量。用户点「结束」也能提前收尾。
    this.at(sessionId, t + 2000, () => {
      const id = this.startDemoJob(sessionId);
      this.jobBySession_.set(sessionId, id);
      let jt = 400;
      for (const line of DEMO_JOB_LINES) {
        this.at(sessionId, jt, () => this.appendDemoJobOutput(id, line));
        jt += 320 + Math.random() * 260;
      }
    });

    // ---- 子 Agent：思考（进子会话自己的时间线；卡里只有状态摘要）----
    let s = t + 2800;
    SUB_REASONING.forEach((line) => {
      this.at(sessionId, s, () => this.childEmit({ type: "delta", kind: "reasoning", text: line + "\n", dispatchId: "d1" }));
      s += 460 + Math.random() * 240;
    });

    // ---- 子 Agent：读代码（低危自动）----
    this.at(sessionId, s + 300, () => {
      this.childEmit({ type: "toolCall", dispatchId: "d1", id: "d-c1", name: "read_file", arguments: JSON.stringify({ path: "internal/agent/session.go", offset: 296, limit: 40 }) });
    });
    this.at(sessionId, s + 1300, () => {
      this.childEmit({
        type: "toolResult", dispatchId: "d1", id: "d-c1", name: "read_file", isError: false,
        content: "296→// runTools 执行本轮工具调用（高危先确认）；返回 false 表示被取消。\n297→func (s *Session) runTools(ctx context.Context, calls []llm.ToolCall) bool {\n…（共 548 行，已显示 296-335 行）",
      });
      // todo 契约：子会话执行中更新清单（带 dispatch_id 上抛——双投：子会话页
      // 计划条 + 主时间线卡徽标同步走）。与真实链路一致：todo.updated 是子会话
      // 的工具调用触发的。
      this.childEmit({ type: "todoUpdated", dispatchId: "d1", items: DISPATCH_TODOS_RUNNING });
    });

    // ---- 子 Agent：改代码（edit，低危自动——diff 呈现）----
    this.at(sessionId, s + 2300, () => {
      this.childEmit({
        type: "toolCall", dispatchId: "d1", id: "d-c2", name: "edit",
        arguments: JSON.stringify({
          path: "internal/agent/session.go",
          old_string: "func (s *Session) runTools(ctx context.Context, calls []llm.ToolCall) bool {\n\tfor _, tc := range calls {\n\t\tif ctx.Err() != nil {\n\t\t\treturn false\n\t\t}",
          new_string: "func (s *Session) runTools(ctx context.Context, calls []llm.ToolCall) bool {\n\tfor _, tc := range calls {\n\t\tif ctx.Err() != nil {\n\t\t\treturn false\n\t\t}\n\t\t// per-tool 超时兜底：单工具卡死不让整轮挂住（tools 层超时不动，这层管循环）\n\t\ttoolCtx, cancel := context.WithTimeout(ctx, 120*time.Second)\n\t\tdefer cancel()",
        }),
      });
    });
    this.at(sessionId, s + 3400, () => {
      this.childEmit({ type: "toolResult", dispatchId: "d1", id: "d-c2", name: "edit", isError: false, content: "已替换 internal/agent/session.go（1 处唯一匹配）" });
    });

    // ---- 子 Agent：跑测试（高危 → 确认门，带 dispatchId 归属）----
    // 注意：confirmRequest 之前必须先发配对的 toolCall——真实后端就是这样
    //（streamRound 先发 toolCall，runTools 的确认门再发 confirmRequest）。
    // 早期 demo 只为 d-c3 发 confirmRequest，掩盖了「确认卡与工具行同 id 并存」
    // 导致的重复行（批准后一条永远停在"执行中…"），故此处还原真实顺序。
    this.at(sessionId, s + 4000, () => {
      this.childEmit({ type: "toolCall", dispatchId: "d1", id: "d-c3", name: "bash", arguments: JSON.stringify({ command: "go test ./internal/agent/ -count=1" }) });
    });
    this.at(sessionId, s + 4400, () => {
      const req: ConfirmRequest = {
        id: "d-c3",
        name: "bash",
        arguments: JSON.stringify({ command: "go test ./internal/agent/ -count=1" }),
        prompt: "将执行命令: go test ./internal/agent/ -count=1",
        dispatch_id: "d1",
      };
      this.pendingConfirms.set(sessionId, req);
      this.emit({ type: "confirmRequest", request: req });
      // 等用户裁决（confirm 回调里续播）；演示模式不设自动超时。
      // 结果**延迟**发出：真实后端是 ack 返回 → 工具真跑（bash 起进程）→ 才发
      // toolResult，所以正常顺序是「卡先定格成工具行、结果随后回填」。同步 emit
      // 会把顺序倒过来（结果早于 ack），那是竞态而非正常路径。
      this.confirmCallbacks.set(sessionId, (allow) => {
        this.at(sessionId, 500, () => {
          if (allow) {
            this.childEmit({ type: "toolResult", dispatchId: "d1", id: "d-c3", name: "bash", isError: false, content: "ok  github.com/moyunteng/lxcode/internal/agent\t2.081s\nPASS" });
            this.finishDispatch(sessionId, true);
          } else {
            this.childEmit({
              type: "toolResult", dispatchId: "d1", id: "d-c3", name: "bash", isError: true,
              content: "用户拒绝执行。改用读测试源码核对的方式验证。",
            });
            this.finishDispatch(sessionId, false);
          }
        });
      });
    });
  }

  /** dispatch 收尾 → 主 Agent 验收汇总（allow = 测试是否真跑了）。 */
  private finishDispatch(sessionId: string, allow: boolean) {
    // 子 Agent 最终回复（进子会话自己的时间线）+ dispatchEnd（卡上的结果回填）
    this.at(sessionId, 600, () => this.childEmit({ type: "delta", kind: "text", text: allow ? "全量绿了，没有回归。" : "按源码核对，改动路径正确。", dispatchId: "d1" }));
    this.at(sessionId, 1400, () => {
      // 子会话**自己的**统计 + 占用：真后端在子会话 done 时按它自己的 session_id 折叠
      // 它的日志、并把子会话自己的 context 挂上（emit.go / turn.go），演示按同一契约在
      // 它自己的 id 上记一份——子会话视图的「会话统计」与上下文环读的就是这一份。
      const childStats = demoStats(this.stats_.get(DEMO_CHILD_SESSION), 730, 2_400, 1_100, 380);
      this.stats_.set(DEMO_CHILD_SESSION, childStats);
      this.childEmit({
        type: "done", usageTokens: 730, finishReason: "stop",
        // dispatchId **必须带**：它是子事件的归属键（store 双投按它分流——带 dispatch_id
        // 才同时进卡与子会话自己的 state；不带就会被当成主会话的事件，把主指示器写脏）
        dispatchId: "d1",
        context: demoContext(9_800),
        stats: childStats,
      });
      this.emit({
        type: "dispatchEnd", dispatchId: "d1", isError: false, usageTokens: 730,
        result: allow ? SUB_RESULT : "已完成（源码核对版）：改动与回归用例如上；测试未执行——用户拒绝了 bash，需要时可以说一声我再跑。",
        // todo 契约：派发结束清单定格（卡上徽标定格为终态）
        finalTodos: DISPATCH_TODOS_FINAL,
      });
      // 真实后端在子上下文收尾后还会回填一条工具结果（id = 主轮的
      // agent_dispatch 调用 id）。store 对 agent_dispatch 不建工具行，
      // 这条结果会被安全丢弃（卡的结果来自 dispatchEnd）——照发以保证
      // demo 与真实链路的事件序完全一致。
      this.emit({
        type: "toolResult", id: "d1", name: "agent_dispatch", isError: false,
        content: allow ? SUB_RESULT : "已完成（源码核对版）",
      });
      this.emit({ type: "todoUpdated", items: TODO_LATER });
    });

    // ---- 主 Agent：验收汇总 ----
    this.at(sessionId, 2600, () => {
      this.appendMainText(sessionId, "代码 Agent 完成了，我核对过结果：\n\n");
      this.emit({ type: "delta", kind: "text", text: "代码 Agent 完成了，我核对过结果：\n\n" });
    });
    let t = 3200;
    MAIN_ANSWER.forEach((p) => {
      this.at(sessionId, t, () => {
        const text = (p === "" ? "\n" : p) + "\n";
        this.appendMainText(sessionId, text);
        this.emit({ type: "delta", kind: "text", text });
      });
      t += 240 + p.length * 6;
    });
    // 产物汇总（子 Agent 的改动——验收视图）+ 轮完成
    this.at(sessionId, t + 300, () => {
      this.emit({ type: "filesChanged", files: FILES_CHANGED });
    });
    this.at(sessionId, t + 800, () => {
      // 后台任务收尾（与真后端一致：进程退出 → settle → 广播 job.settled）。
      // 用户若已经点过「结束」，这里是 no-op——不会把「你停的」改写成「正常结束」。
      const jobId = this.jobBySession_.get(sessionId);
      if (jobId) {
        const settled = this.settleDemoJob(jobId, "completed", "self", "退出码 0");
        // 唤醒通告：后端在 settle 后把通告作为**真实 user 角色消息**投进归属会话
        //（模型要当作用户回合才能回应），前端按文本前缀识别、对用户隐藏（hidden：
        // 不上对话时间线——任务状态只在 Jobs 面板）。
        // 措辞对齐契约 §5：EndedBy=self → 结束通告；EndedBy=user → 「不要重启」。
        const noticeText = JOB_NOTICE_PREFIX + (settled.ended_by === "user"
          ? `用户主动结束了后台任务 ${settled.label}。这不是失败，不要重启它；等用户指示。`
          : `后台任务 ${settled.label} 结束（退出码 0）。用 job_output 读输出。`);
        this.emit({
          type: "userMessage",
          sessionId,
          // 通告在历史里是**真实 user 角色消息**（模型要当作用户回合才能回应），
          // 所以它同样占一个 seq——撤回一条更早的消息会把它一起带走。
          seq: this.nextSeq(sessionId),
          text: noticeText,
        });
        this.recordMain(sessionId, { role: "user", content: noticeText, seq: this.seqBySession.get(sessionId) });
      }
      const usage = 2545 + Math.floor(Math.random() * 400);
      // 整段统计按轮累加（演示事实——与真后端的「读库折叠整段日志」同形状）
      const stats = demoStats(this.stats_.get(sessionId), usage, 3_200, 1_100, 420);
      this.stats_.set(sessionId, stats);
      this.emit({ type: "done", usageTokens: usage, finishReason: "stop", context: demoContext(38_400 + usage), stats });
      this.finish(sessionId);
    });
  }

  // ---- 助手域（assistant.*，助手模式 P1——演示 stub：最小实现） ----
  //
  // 演示模式的助手页签要能全量跑 UI（无后端不炸）：一个示例助手会话 + 一轮
  // 固定文案回复。事件直接 emit（不经 mapEvent——演示源是事件的源头），**必须
  // 自带 space 标记**（store 按它分流到助手域 assistantStates——与 WS 侧
  // events.ts 的 assistant 分支同一份约定）。

  /** 演示的助手会话 id（页签进入时建立；新对话再建一个）。 */
  private assistantSessionId = "";
  /** 演示助手会话的消息（assistant.history 的回放——发送时同步记录）。 */
  private assistantMsgs: HistoryMessage[] = [];
  private assistantSeq = 0;
  private assistantBusy = false;

  private assistantMark<T extends Record<string, unknown>>(ev: T): AgentEvent {
    return { ...ev, space: "assistant" } as unknown as AgentEvent;
  }

  /** 助手域会话列表（演示态）：assistantMsgs 有内容 = 有一个会话（单会话演示——
   *  与真后端的多会话列表同形状，但如实只出演示态里存在的那条；空 = 空列表）。 */
  async assistantList(): Promise<SessionMeta[]> {
    if (this.assistantMsgs.length === 0) return [];
    return [{
      id: this.assistantSessionId,
      title: "演示助手对话",
      updatedAt: "刚刚",
      messages: this.assistantMsgs.length,
      running: this.assistantBusy,
    }];
  }

  /** 某项目的助手任务（演示态）：演示助手会话不派发 run_task——如实回空列表
   *  （项目侧栏不渲染「来自助手」小节），不编演示任务。 */
  async assistantTasks(_projectId: string): Promise<SessionMeta[]> {
    return [];
  }

  async assistantNewSession(): Promise<string> {
    this.assistantSessionId = "assistant-demo-" + Math.random().toString(36).slice(2, 8);
    this.assistantMsgs = [];
    this.assistantSeq = 0;
    return this.assistantSessionId;
  }

  assistantSend(sessionId: string, text: string, opts?: { effort?: string; images?: ChatSendImage[]; files?: ChatSendFile[] }): void {
    if (!sessionId || (!text.trim() && !(opts?.images?.length || opts?.files?.length)) || this.assistantBusy) return;
    this.assistantBusy = true;
    this.assistantSeq += 1;
    // 附件（2026-12 助手附件，本次补齐文件入口）：演示源没有落盘后端，图片/
    // 文件引用不编造——只在用户气泡的乐观计数（atts）与正文标记里如实呈现数量。
    const n = opts?.images?.length ?? 0;
    const m = opts?.files?.length ?? 0;
    const marker = [
      ...(n > 0 ? [`[图片]×${n}（演示模式：图片未真实落盘）`] : []),
      ...(m > 0 ? [`[文件]×${m}（演示模式：文件未真实落盘）`] : []),
    ].join("\n");
    this.assistantMsgs.push({ role: "user", content: text + (marker ? (text ? "\n\n" : "") + marker : ""), seq: this.assistantSeq });
    this.emit(this.assistantMark({ type: "userMessage", sessionId, text: text + (marker ? (text ? "\n\n" : "") + marker : ""), seq: this.assistantSeq }));
    this.emit(this.assistantMark({ type: "busy", sessionId, busy: true }));
    // 一轮固定文案（演示事实——不假装调了模型）：两段 delta + done。
    setTimeout(() => {
      this.emit(this.assistantMark({ type: "delta", sessionId, kind: "text", text: "收到（演示模式：助手没有接模型，这里是固定回复）。\n\n" }));
      this.emit(this.assistantMark({
        type: "delta", sessionId, kind: "text",
        text: "接上真实后端（?mode=live 或壳内）后，助手会自己用只读工具处理日常事务，项目任务经 run_task 派给项目的 Agent。\n",
      }));
      this.assistantSeq += 1;
      this.assistantMsgs.push({
        role: "assistant",
        content: "收到（演示模式：助手没有接模型，这里是固定回复）。\n\n接上真实后端（?mode=live 或壳内）后，助手会自己用只读工具处理日常事务，项目任务经 run_task 派给项目的 Agent。",
        seq: this.assistantSeq,
      });
      this.emit(this.assistantMark({ type: "busy", sessionId, busy: false }));
      this.emit(this.assistantMark({ type: "done", sessionId, usageTokens: 128, finishReason: "stop", context: demoContext(4_200) }));
      this.assistantBusy = false;
    }, 600);
  }

  async assistantHistory(sessionId: string, beforeSeq?: number): Promise<HistorySnapshot> {
    void beforeSeq; // 演示源没有更早的历史（不分页）
    const snapshot: HistorySnapshot = {
      sessionId,
      messages: [...this.assistantMsgs],
      busy: this.assistantBusy,
      pending: null,
      context: demoContext(4_200),
    };
    this.emit(this.assistantMark({ type: "historyLoaded", sessionId, history: snapshot }));
    return snapshot;
  }

  async assistantChildHistory(sessionId: string, beforeSeq?: number): Promise<HistorySnapshot> {
    void beforeSeq;
    // 演示助手会话不派发（run_task 的演示在主域叙事里）——如实回空快照，不编内容。
    const snapshot: HistorySnapshot = { sessionId, messages: [], busy: false, pending: null };
    snapshot.child = true;
    this.emit(this.assistantMark({ type: "historyLoaded", sessionId, history: snapshot }));
    return snapshot;
  }

  assistantCancel(sessionId: string): void {
    if (!this.assistantBusy) return;
    this.assistantBusy = false;
    this.emit(this.assistantMark({ type: "error", sessionId, message: "已取消（演示）", aborted: true }));
    this.emit(this.assistantMark({ type: "busy", sessionId, busy: false }));
  }

  async assistantConfirm(sessionId: string, id: string, _allow: boolean, _answer?: string): Promise<void> {
    // 演示助手会话不产生确认门（回复是固定文案）——如实报失效。
    void sessionId;
    throw new Error(`确认请求已失效（${id}）：演示模式的助手没有挂起确认`);
  }

  async assistantCompact(sessionId: string): Promise<CompactOutcome> {
    if (this.assistantBusy) throw new Error("生成中不能压缩（先停止）");
    return { compacted: false, reason: "演示助手会话还没有可压缩的历史" };
  }

  async assistantClearContext(sessionId: string, handoff?: string): Promise<ChatClearResult> {
    if (this.assistantBusy) throw new Error("生成中不能开启新对话段（先停止）");
    this.assistantSeq += 1;
    const seq = this.assistantSeq;
    const trimmed = handoff?.trim() ?? "";
    this.assistantMsgs.push({ role: "user", content: trimmed, seq, segment_break: true });
    this.emit(this.assistantMark({ type: "cleared", sessionId, breakSeq: seq, handoff: trimmed }));
    return { session_id: sessionId, break_seq: seq, handoff: trimmed };
  }

  async assistantLoadSegment(sessionId: string, startSeq: number, endSeq: number): Promise<ChatSegmentResult> {
    const msgs = this.assistantMsgs.filter((m) => (m.seq ?? 0) >= startSeq && (endSeq <= 0 || (m.seq ?? 0) <= endSeq));
    return { session_id: sessionId, start_seq: startSeq, end_seq: endSeq, messages: msgs };
  }

  /** 改助手会话执行档位（演示态）：广播同形状的 approvalChanged（带 space 标记
   *  归约进助手域 assistantStates——「广播 → 状态对齐」的路径演示模式也走得到）。 */
  assistantSetApproval(sessionId: string, mode: string): void {
    this.emit(this.assistantMark({ type: "approvalChanged", sessionId, approval: normalizeApproval(mode) }));
  }

  /** 切助手会话模型（演示态）：广播同形状的 modelChanged（带 space 标记）。
   *  演示没有模型注册表，如实不校验——归约层照常落 model。 */
  async assistantSetModel(sessionId: string, modelId: string): Promise<void> {
    this.emit(this.assistantMark({ type: "modelChanged", sessionId, model: modelId }));
  }

  assistantSetEffort(sessionId: string, effort: string): void {
    this.emit(this.assistantMark({ type: "effortChanged", sessionId, effort: effort || "medium" }));
  }

  /** 演示态的助手配置（内存自管——真后端持在 assistant.json）。 */
  private assistantCfg_: AssistantConfig = {};

  async assistantGetConfig(): Promise<AssistantConfig> {
    return { ...this.assistantCfg_ };
  }

  async assistantSetConfig(cfg: AssistantConfig): Promise<void> {
    this.assistantCfg_ = { ...cfg };
  }
}
