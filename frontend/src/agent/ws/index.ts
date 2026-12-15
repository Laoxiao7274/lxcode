// WSAgent：真实后端对接的门面（WS JSON-RPC，默认 127.0.0.1:7789——协议与 Go
// internal/protocol 一致）。AgentSource + ModelAdminSource + AgentAdminSource +
// SearchAdminSource + JobAdminSource + TodoPromptSource 六能力实现。
//
// 分层（2026-12 前端重构 M4）：连接层（重连/心跳/请求配对/超时/事件分发）在
// connection.ts；五个管理域的请求编排各自成文件（model-admin / agent-admin /
// search-admin / job-admin / todo-prompt）；delta 合帧在 coalesce.ts。本类只做
// 装配与转发——对外接口（AgentSource 等六个）签名与 DemoAgent 完全一致，App 与
// 其他调用方零改动。
//
// 错误纪律：生成类失败（chat.error）走 error 事件（会话状态由 reducer
// 收敛）；请求类失败（拒绝/断连/超时）走 operationError 事件——UI 只提示，
// 不动 blocks/pending。
import type {
  AgentAdminEntry, AgentAdminMcServer, AgentAdminModule, AgentAdminSource, AgentAdminTool, AgentEvent, AgentSource,
  ApprovalMode, ArchiveOutcome, AssistantSource, CatalogModelList, CatalogProviderList, ChatClearResult, ChatSegmentResult, ChatTreeResult, CompactOutcome, DiscoverResult,
  FileRestoreResult, FulltextResult, FulltextSource, GitCommitDetail, GitLogResult, GitOverview, HistorySnapshot, JobAdminSource, JobInfo, JobLogResult, LogsSource, LogsTailResult, ModelAdminSource, ModelEntry,
  ProjectInstructions, ProjectMeta, QQBotSource, RewindOutcome, ScreenSource, SearchAdminSource, SearchChannel, SearchChannelsSnapshot,
  SearchTestResult, SendAttachments, SendOptions, SessionMeta, SetLeafOutcome, TodoItem, TodoPromptMode,
  TodoPromptSource,
} from "../../shared/types";
import { rewindParams, setLeafParams } from "../../shared/blocks";
import { normalizeApproval } from "../../shared/approval";
import { hasPathAtts, isPathReadError, readAttsAsBase64, wireFile, wireImage } from "../../shared/attachment-send";
import { setAttachmentRevealer } from "../../shared/attachments";
import { isBusySendRejection } from "../../shared/send-queue";
import { WsConnection, sendUnknownOutcomeMessage, type Listener } from "./connection";
import { deriveTailPaging, historyParams, HISTORY_TAIL, snapshotFromWire } from "./history-snapshot";
import { ModelAdmin } from "./model-admin";
import { AgentAdminDomain } from "./agent-admin";
import { SearchAdmin } from "./search-admin";
import { JobAdminDomain } from "./job-admin";
import { LogsAdmin } from "./logs-admin";
import { QQBotAdmin } from "./qqbot-admin";
import { TodoPrompt } from "./todo-prompt";
import { AssistantDomain } from "./assistant";
import { ScreenDomain } from "./screen";
import { treeFromWire } from "./tree";

export { wsURL } from "./connection";

/** 本端 rewind 的回声窗口（leafChanged 判重）：发起撤回之后这么长时间内到达的同
 *  会话 leafChanged 视为本次 rewind 的回声，跳过全量重拉。给得比应答链路宽
 *  （后端 rewind 应答含整段日志折叠统计，大会话 1~2s），又不至于把「撤回之后
 *  马上有别的来源动叶」的正常重拉吞掉。 */
const REWIND_ECHO_WINDOW_MS = 5000;

/** 助手域闸门错误的判定（后端 session_ops 的域闸门拒绝文案）：busy 快照补拉链
 *  的域分流依据——快照只有 id 清单，前端无法预判助手域，只有后端拒绝时才知道。 */
export function isAssistantDomainError(e: unknown): boolean {
  const msg = e instanceof Error ? e.message : String(e);
  return msg.includes("属于助手域") && msg.includes("assistant.history");
}

export class WSAgent implements AgentSource, ModelAdminSource, AgentAdminSource, SearchAdminSource, JobAdminSource, TodoPromptSource, LogsSource {
  label = "真实后端";
  readonly modelAdmin: ModelAdminSource;
  readonly agentAdmin: AgentAdminSource;
  readonly searchAdmin: SearchAdminSource;
  readonly jobAdmin: JobAdminSource;
  readonly todoPromptAdmin: TodoPromptSource;
  /** 后端日志查看（logs.tail）——AgentSource.logsAdmin 的实现（无状态直通）。 */
  readonly logsAdmin: LogsSource;
  /** QQ 官方机器人接入（qqbot.*）——AgentSource.qqBotAdmin 的实现。 */
  readonly qqBotAdmin: QQBotSource;
  /** 助手域（assistant.*，助手模式 P1）——AgentSource.assistant 的实现。 */
  readonly assistant: AssistantSource;
  /** 远程桌面控制（screen.* + WS 二进制视频帧）——AgentSource.screen 的实现。 */
  readonly screen: ScreenSource;
  /** 历史消息全文检索（session.fulltext）——AgentSource.fulltext 的实现。 */
  readonly fulltext: FulltextSource = {
    searchMessages: (query, max, sessionId) =>
      this.conn.call("session.fulltext", {
        query,
        ...(max ? { max } : {}),
        ...(sessionId ? { session_id: sessionId } : {}),
      }) as Promise<FulltextResult>,
  };
  /** file.reveal（产物卡「在编辑器打开/显示在文件夹」）：后端路径白名单，
   *  回绝对路径——打开动作由调用方经壳桥执行。 */
  async revealFile(sessionId: string, path: string): Promise<string> {
    const r = await this.conn.call("file.reveal", { session_id: sessionId, path }) as { abs?: string };
    if (!r?.abs) throw new Error("后端未返回绝对路径");
    return r.abs;
  }
  // 管理域转发（implements 六接口——成员在域对象上，这里逐个转发以满足接口
  // 与既有调用方 `agent.modelAdmin.*` / `agent.jobAdmin.*` 两种访问形态）。
  models(): ReturnType<ModelAdminSource["models"]> { return this.modelAdmin.models(); }
  onModelsChanged(l: Parameters<ModelAdminSource["onModelsChanged"]>[0]): () => void { return this.modelAdmin.onModelsChanged(l); }
  addModel(...a: Parameters<ModelAdminSource["addModel"]>): Promise<void> { return this.modelAdmin.addModel(...a); }
  updateModel(...a: Parameters<ModelAdminSource["updateModel"]>): Promise<void> { return this.modelAdmin.updateModel(...a); }
  removeModel(...a: Parameters<ModelAdminSource["removeModel"]>): Promise<void> { return this.modelAdmin.removeModel(...a); }
  setModelEnabled(...a: Parameters<ModelAdminSource["setModelEnabled"]>): Promise<void> { return this.modelAdmin.setModelEnabled(...a); }
  setRole(...a: Parameters<ModelAdminSource["setRole"]>): Promise<void> { return this.modelAdmin.setRole(...a); }
  catalogProviders(...a: Parameters<ModelAdminSource["catalogProviders"]>): Promise<CatalogProviderList> { return this.modelAdmin.catalogProviders(...a); }
  catalogModels(...a: Parameters<ModelAdminSource["catalogModels"]>): Promise<CatalogModelList> { return this.modelAdmin.catalogModels(...a); }
  discoverModels(...a: Parameters<ModelAdminSource["discoverModels"]>): Promise<DiscoverResult> { return this.modelAdmin.discoverModels(...a); }
  agents(): ReturnType<AgentAdminSource["agents"]> { return this.agentAdmin.agents(); }
  modules(): ReturnType<AgentAdminSource["modules"]> { return this.agentAdmin.modules(); }
  tools(): ReturnType<AgentAdminSource["tools"]> { return this.agentAdmin.tools(); }
  mcpServers(): ReturnType<AgentAdminSource["mcpServers"]> { return this.agentAdmin.mcpServers(); }
  onChanged(l: Parameters<AgentAdminSource["onChanged"]>[0]): () => void { return this.agentAdmin.onChanged(l); }
  addAgent(...a: Parameters<AgentAdminSource["addAgent"]>): Promise<void> { return this.agentAdmin.addAgent(...a); }
  updateAgent(...a: Parameters<AgentAdminSource["updateAgent"]>): Promise<void> { return this.agentAdmin.updateAgent(...a); }
  removeAgent(...a: Parameters<AgentAdminSource["removeAgent"]>): Promise<void> { return this.agentAdmin.removeAgent(...a); }
  addModule(...a: Parameters<AgentAdminSource["addModule"]>): Promise<void> { return this.agentAdmin.addModule(...a); }
  updateModule(...a: Parameters<AgentAdminSource["updateModule"]>): Promise<void> { return this.agentAdmin.updateModule(...a); }
  removeModule(...a: Parameters<AgentAdminSource["removeModule"]>): Promise<void> { return this.agentAdmin.removeModule(...a); }
  addTool(...a: Parameters<AgentAdminSource["addTool"]>): Promise<void> { return this.agentAdmin.addTool(...a); }
  updateTool(...a: Parameters<AgentAdminSource["updateTool"]>): Promise<void> { return this.agentAdmin.updateTool(...a); }
  removeTool(...a: Parameters<AgentAdminSource["removeTool"]>): Promise<void> { return this.agentAdmin.removeTool(...a); }
  addMcServer(...a: Parameters<AgentAdminSource["addMcServer"]>): Promise<void> { return this.agentAdmin.addMcServer(...a); }
  updateMcServer(...a: Parameters<AgentAdminSource["updateMcServer"]>): Promise<void> { return this.agentAdmin.updateMcServer(...a); }
  removeMcServer(...a: Parameters<AgentAdminSource["removeMcServer"]>): Promise<void> { return this.agentAdmin.removeMcServer(...a); }
  channels(): ReturnType<SearchAdminSource["channels"]> { return this.searchAdmin.channels(); }
  onChannelsChanged(l: Parameters<SearchAdminSource["onChannelsChanged"]>[0]): () => void { return this.searchAdmin.onChannelsChanged(l); }
  saveChannel(...a: Parameters<SearchAdminSource["saveChannel"]>): Promise<void> { return this.searchAdmin.saveChannel(...a); }
  removeChannel(...a: Parameters<SearchAdminSource["removeChannel"]>): Promise<void> { return this.searchAdmin.removeChannel(...a); }
  setPrimary(...a: Parameters<SearchAdminSource["setPrimary"]>): Promise<void> { return this.searchAdmin.setPrimary(...a); }
  testChannel(...a: Parameters<SearchAdminSource["testChannel"]>): Promise<SearchTestResult> { return this.searchAdmin.testChannel(...a); }
  jobs(): ReturnType<JobAdminSource["jobs"]> { return this.jobAdmin.jobs(); }
  onJobsChanged(l: Parameters<JobAdminSource["onJobsChanged"]>[0]): () => void { return this.jobAdmin.onJobsChanged(l); }
  listJobs(...a: Parameters<JobAdminSource["listJobs"]>): Promise<JobInfo[]> { return this.jobAdmin.listJobs(...a); }
  killJob(...a: Parameters<JobAdminSource["killJob"]>): Promise<JobInfo> { return this.jobAdmin.killJob(...a); }
  readJobLog(...a: Parameters<JobAdminSource["readJobLog"]>): Promise<JobLogResult> { return this.jobAdmin.readJobLog(...a); }
  tail(...a: Parameters<LogsSource["tail"]>): Promise<LogsTailResult> { return this.logsAdmin.tail(...a); }
  mode(): ReturnType<TodoPromptSource["mode"]> { return this.todoPromptAdmin.mode(); }
  onChange(l: Parameters<TodoPromptSource["onChange"]>[0]): () => void { return this.todoPromptAdmin.onChange(l); }
  set(...a: Parameters<TodoPromptSource["set"]>): Promise<void> { return this.todoPromptAdmin.set(...a); }
  /** 连接层：重连/心跳/请求配对/超时/事件分发（见 connection.ts）。 */
  private readonly conn: WsConnection;
  /** 会话域缓存（sessions/projects——AgentSource 自身的数据源）。 */
  private sessionsCache: SessionMeta[] = [];
  private projectsCache: ProjectMeta[] = [];
  /** 本连接内已成功装载过历史的会话 id（resumeSession 的「秒回」依据，见
   *  resumeSession 注释）。握手成功清账（换后端 = 旧会话 id 全部作废）。 */
  private loadedSessions = new Set<string>();
  /** resumeSession 并发切换代次号：快速连续点击多个会话时，丢弃迟到的旧会话 focus 切回。 */
  private resumeSeq = 0;
  /** 本端**刚发起的 rewind**（leafChanged 判重的依据——2026-12「时间线清空又闪回来」）：
   *  键 = 会话 id，值 = 发起时刻 + 目标 seq。rewind 成功后后端会连发
   *  chat.rewound + chat.leafChanged，leafChanged 的无脑重拉会把**已经正确的乐观
   *  截断**全量重建一遍（1~2s 空窗 + 入场动画重播 = 用户看到的「闪回来」）。
   *  发起时记录，leafChanged 到达时按「同会话 + 时间窗内」跳过；窗口过后自动失效
   *  （别的客户端在同会话的后续改动照常重拉）。 */
  private recentRewinds = new Map<string, { at: number; seq: number }>();

  constructor(addr = "127.0.0.1:7789", token?: string | (() => string | null)) {
    this.conn = new WsConnection(addr, token);
    this.modelAdmin = new ModelAdmin(this.conn);
    this.agentAdmin = new AgentAdminDomain(this.conn);
    this.searchAdmin = new SearchAdmin(this.conn);
    this.jobAdmin = new JobAdminDomain(this.conn);
    this.logsAdmin = new LogsAdmin(this.conn);
    this.qqBotAdmin = new QQBotAdmin(this.conn);
    this.todoPromptAdmin = new TodoPrompt(this.conn);
    this.assistant = new AssistantDomain(this.conn, (ev) => this.emit(ev), (m) => this.opError(m));
    this.screen = new ScreenDomain(this.conn);
    setAttachmentRevealer((path) => this.revealFile("", path));
    this.wireAgentSourceSideEffects();
  }

  /** AgentSource 域自己的事件副作用与握手刷新注册（会话/项目列表缓存）。 */
  private wireAgentSourceSideEffects() {
    this.conn.onInitList("project.list", (r) => this.applyProjectList(r));
    // session.list 的刷新同时服务握手并行组与两条事件副作用（chat.done 主轮 /
    // session.changed——applySessionList 自己会广播 sessionsChanged，这里不重复发）。
    this.conn.onInitList("session.list", (r) => this.applySessionList(r));
    // busy_sessions（hello 握手快照，组件 B）：补拉链的另一半。session.list 的
    // running 位在握手**并行组**才拉（十几个清单之一，最慢一步可能 1~2s），
    // busy_sessions 在握手应答里就有——先到先用：立即发 sessionsChanged 建
    // busy 投影并对 busy 会话补拉 history。两者拉同一次 chat.history 由
    // loadedSessions 判重收敛（先到者装载，后到者跳过），不会双倍装载。
    // 域分流（影子运行时收口，2026-12）：快照只有 id 清单，前端无法预判域——
    // 先按主域拉，后端对助手域顶层会话报「请用 assistant.history」（session_ops
    // 的域闸门）时按错误分流重拉一次助手域装载。助手运行时（后端事实源）不建影子。
    this.conn.onBusySnapshot((busy) => {
      if (busy.length === 0) return;
      this.emit({ type: "sessionsChanged", running: busy });
      for (const id of busy) {
        if (this.loadedSessions.has(id)) continue;
        this.loadHistory(id).catch((e) => {
          // 助手域会话：按错误分流重拉 assistant.history（域闸门拒绝串判定）。
          // 补拉失败**不静默**（2026-12 修复）：console.error 经壳的
          // console-message 链路落盘 renderer.log（打包壳无 DevTools 的取证通道）。
          // 不走 opError——重连补拉失败弹提示条太吵（侧栏亮标签不亮属于降级
          // 而非故障，用户下一轮事件/轮末会话刷新自然对上）。
          if (isAssistantDomainError(e)) {
            void this.assistant.history(id).catch((e2) => {
              console.error(`[busy-snapshot] 助手会话 ${id} 补拉历史失败:`, e2);
            });
            return;
          }
          console.error(`[busy-snapshot] 会话 ${id} 补拉历史失败:`, e);
        });
      }
    });
    // 后端切换清账：握手成功那一刻清旧后端的会话缓存（连接层清焦点，缓存在这里）
    this.conn.onHelloReset(() => {
      this.sessionsCache = [];
      this.projectsCache = [];
      this.loadedSessions.clear();
      // 换后端 = 旧后端的 rewind 回声永远不会再到，记录清掉（防串账）
      this.recentRewinds.clear();
    });
    // 同后端断线重连：清 loadedSessions，保证切回断线期间有改动的会话时重载最新历史
    this.conn.onReconnect(() => {
      this.loadedSessions.clear();
    });
    this.conn.onEventSideEffect((method, _params, ev) => {
      if (method === "chat.done") {
        // 主轮结束——会话列表元数据（标题/时间/消息数）可能变了：重拉
        //（子轮的 done 不触发——dispatchId 归属时不刷列表）
        if (ev?.type === "done" && !ev.dispatchId) this.refreshSessionList();
        return;
      }
      if (method === "session.changed") {
        // 元数据变化不切焦点或重载历史；列表缓存更新后通知 UI 重读
        this.refreshSessionList();
      }
      if (method === "project.changed") {
        // 项目增删是**共享状态**（别的客户端加的，本端也要立刻看见）：后端是
        // 事实源，本端只重拉 project.list（applyProjectList 落缓存并发
        // projectsChanged，侧栏据此重读）。缺这一条时新增项目要重启才出现
        // ——「新增项目要重启 lxcode 才显示」的根因。
        this.refreshProjectList();
        // 会话列表也要重拉：project.remove 会把该项目下会话的归属清空（落进
        // 「未分组」），只刷项目列表的话这些会话在侧栏仍是「属于一个不存在的
        // 项目」——分组消失、会话也跟着看不见。
        this.refreshSessionList();
      }
      if (method === "chat.leafChanged") {
        // 叶指针是**会话的共享状态**（可能是别的客户端动的）：本地没有"该怎么变"
        // 的知识，唯一正确做法是重拉历史（对齐路径/统计/上下文/检查点下标）。
        // 树由 UI 层的 use-session-tree 收到 leafChanged 事件后自行重拉——连接层
        // 不替它缓存树（树是面板的视图数据，不进会话状态归约）。
        //
        // **判重（2026-12「时间线清空又闪回来」）**：本端刚发起过 rewind 时跳过
        //  重拉——乐观截断已经是正确终态（rewind 成功 = 新路径恰好是本地截断出的
        //  前缀），后端把同一件事广播回来（rewind 双事件）不该再触发一次 1~2s 的
        //  全量重建。精确条件 = **同会话 + 时间窗内**（REWRITE_GRACE_MS）：别的
        //  客户端对同一会话的后续改动、setLeaf、窗口过后的任何变化都照常重拉，
        //  判重不会把它们误伤掉。rewind 失败/冲突路径**不走这条副作用**（它们在
        //  rewind() 里显式重拉——那里是纠错，必须拉）。
        if (ev?.type === "leafChanged" && ev.sessionId && !this.ownRewindEcho(ev.sessionId)) {
          void this.loadHistory(ev.sessionId).catch(() => undefined);
        }
      }
    });
  }

  /** leafChanged 是不是**本端刚发起的那次 rewind** 的回声（判重判定）。
   *  条件：同会话在 REWRITE_GRACE_MS 内发起过 rewind——命中即跳过重拉并**消费掉**
   *  记录（一次 rewind 只该跳过一次；窗口内再次到达的 leafChanged 说明还有别的
   *  来源动了叶，照常重拉）。
   *
   *  为什么不按 seq 精确匹配 leafSeq：后端 Rewind 的 seq 是锚点、leafSeq 是它的
   *  父节点（rewind.go），换算多一步容易漂移；「点击后极短窗口内的同会话叶变更」
   *  就是本次 rewind，超出窗口或非本端发起的都放行。 */
  private ownRewindEcho(sessionId: string): boolean {
    const rec = this.recentRewinds.get(sessionId);
    if (!rec) return false;
    this.recentRewinds.delete(sessionId);
    return performance.now() - rec.at < REWIND_ECHO_WINDOW_MS;
  }

  // ---- 连接层转发（连接管理 / 事件订阅） ----

  setBackend(addr: string, token?: string | null): void {
    this.conn.setBackend(addr, token);
  }

  subscribe(listener: Listener): () => void {
    return this.conn.subscribe(listener);
  }

  /** 测试插桩口：直接驱动连接流程（ws.test.mjs 用 agent['connect']()）。 */
  private connect(): void {
    this.conn.connect();
  }

  /** 测试插桩口：断线后 pending 的重连 timer（ws.test.mjs 断言它被清/在）。 */
  private get reconnectTimer(): ReturnType<typeof setTimeout> | null {
    return this.conn.pendingReconnect;
  }

  /** 测试插桩口：按会话拉历史并重放（ws.test.mjs 直接调用私有形态）。
   *  无参调用保持原 wire 形态（params 带 session_id: undefined → JSON 丢键）。
   *  装载成功记入 loadedSessions（resumeSession 的秒回依据——失败不记，
   *  空历史也是一次成功装载）。 */
  private loadHistory(sessionId?: string): Promise<void> {
    // 尾部窗口（见 connection.loadHistory）：无 sessionId 的调用保持原 wire 形态
    //（params 带 session_id: undefined → JSON 丢键），不额外加 tail。
    return this.call("chat.history", sessionId ? historyParams(sessionId) : { session_id: undefined })
      .then((r) => {
        if (sessionId) this.loadedSessions.add(sessionId);
        // 尾部窗口的分页元数据推导（tail 应答不带 has_more/first_seq）
        const history = sessionId ? deriveTailPaging(snapshotFromWire(r), HISTORY_TAIL) : snapshotFromWire(r);
        this.emit({ type: "historyLoaded", sessionId: String(sessionId ?? ""), history });
      }) as Promise<void>;
  }

  /** 发 JSON-RPC 请求（转发连接层；测试可插桩——message-actions.test.mjs）。 */
  private call(method: string, params?: unknown): Promise<unknown> {
    return this.conn.call(method, params);
  }

  /** 事件出闸（经合帧器；测试可插桩——message-actions.test.mjs）。 */
  private emit(ev: AgentEvent): void {
    this.conn.emit(ev);
  }

  /** 请求级失败 → operationError 事件。 */
  private opError(message: string): void {
    this.conn.opError(message);
  }

  /** 连接层的历史重放（boot/resume 链内部用——不经测试插桩口）。
   *  装载成功记入 loadedSessions（与插桩口同一份记忆——新建会话链的秒回；
   *  resumeSession 的并行装载不经过它——那里的记账按 resume+history 双成功
   *  判定，见 resumeSession 注释）。 */
  private loadHistoryConn(sessionId: string): Promise<void> {
    return this.conn.loadHistory(sessionId).then(() => { this.loadedSessions.add(sessionId); });
  }

  /** 切换连接焦点会话（发 sessionFocused）。 */
  private focusSession(id: string): void {
    this.conn.focus(id);
  }

  /** 忘掉一批会话的已装载记忆（S3 states 淘汰的配套，见 AgentSource 注释）。 */
  forgetLoadedSessions(ids: readonly string[]): void {
    for (const id of ids) this.loadedSessions.delete(id);
  }

  // ---- AgentSource 接口 ----

  send(sessionId: string, text: string, opts?: SendOptions): void {
    // 空文本但有附件也放行（图片批次 B）：后端把附件落盘并以「[附件]」行
    // 充当消息正文——只发一个文件不打字是正常用法。
    const hasAtts = Boolean(opts?.images?.length || opts?.files?.length);
    if (!sessionId || (!text.trim() && !hasAtts)) return;
    // 每个请求都标明目标 Session；连接焦点只是旧客户端兼容回退。
    const params: Record<string, unknown> = { session_id: sessionId, text };
    if (opts?.effort) params.effort = opts.effort;
    // 审批档不再随 send 上车：它是后端持久化的会话级状态（chat.approval 改、
    // 新会话按 behavior 默认档初始化）——恒带请求级 approval 会静默覆盖会话档
    // 且不广播（持久化/隔离问题的根因之一）。协议侧参数仍保留（老客户端兼容）。
    if (opts?.agent) params.agent = opts.agent;
    // 附件（图片批次 B + 2026-12 路径优先）：双形态——path 非空 = 本地路径形态
    //（wire 上只有路径，后端按路径读盘；file 对象在 wireImage/wireFile 里剥掉，
    // 绝不上 wire）；path 为空 = base64 形态（粘贴截图/虚拟文件/浏览器模式）。
    if (opts?.images?.length) params.images = opts.images.map(wireImage);
    if (opts?.files?.length) params.files = opts.files.map(wireFile);
    const atts: SendAttachments | undefined = hasAtts
      ? { images: opts?.images ?? [], files: opts?.files ?? [] }
      : undefined;
    // 乐观用户气泡（体验修复批次 2）：请求已发起就立刻给视觉反馈——真正的用户
    // 气泡要等后端 chat.userMessage 回执，而回执排在 worktree 准备等工作之后
    //（新会话首条消息空白等待数百毫秒）。收到回执后由归约器按 FIFO 去重；
    // 请求失败（超时/断连/后端拒绝）在这里发 failed 变体移除 pending 块，
    // 错误文案走既有 operationError 通道。failed 变体带回原附件——store 的
    // onSendFailed 钩子把它装回输入框附件区（文本丢了附件不能丢）。
    this.emit({ type: "optimisticUser", sessionId, text, ...(atts ? { atts } : {}) });
    const degrade = hasPathAtts(opts?.images, opts?.files);
    this.call("chat.send", params).catch((e) => {
      // 降级链路（path 失败 → base64 重发一次）：后端读不到 path（文件在暂存
      // 之后被移动/删除）回 CodeAttachmentRead——用暂存时留在手上的
      // File 对象把同一批文件读成 base64 重发一次。降级成功 = 乐观气泡照常
      // 等回执；降级也失败（File 快照也没了/重发仍被拒）才走失败路径。
      // isPathReadError 优先判 code（RpcError.code），老后端无 code 时回落文案。
      if (degrade && isPathReadError(e)) {
        void this.degradeResend(sessionId, text, opts, atts);
        return;
      }
      // busy 拒绝（后端忙/子会话派发中，本地忙闲过期时的直发竞态）：**消息不丢**
      // ——发 sendRejectedBusy 让 store 把它转入发送队列 + 自愈本地 busy 位
      //（后端是事实源）。判定在 send-queue.ts 的 isBusySendRejection（纯函数，
      // 优先判 CodeBusy，老后端无 code 时回落文案）。
      // **不发** failed 乐观块：它触发 store 的 sendFailed 回填输入框，与入队
      // 双动作（输入框留着已在队列的文本，用户再按发送 → 重复消息）。pending
      // 块的移除与 sending 收尾由 store 的 sendRejectedBusy 分支等价收尾。
      if (isBusySendRejection(e)) {
        this.emit({ type: "sendRejectedBusy", sessionId, text, ...(atts ? { atts } : {}) });
        return;
      }
      this.emit({ type: "optimisticUser", sessionId, text, failed: true, ...(atts ? { atts } : {}) });
      // 超时/断线的失败是「结果未知」（帧可能已送达且后端已受理开轮——否则会把
      // 已送达的消息回填输入框诱导重发），换成明确警告文案；明确的错误应答
      // （参数错/拒收等即回应答）结果确定，保持既有文案。sendUnknownOutcomeMessage
      // 不命中时返回 null，回落原样报错。**不自动重发**：后端可能已受理，重发必重复。
      const msg = e instanceof Error ? e.message : String(e);
      const unknown = sendUnknownOutcomeMessage("chat.send", msg);
      this.opError(unknown ?? `发送失败: ${e.message}`);
    });
  }

  /** path 形态发送失败的降级重发：全部 path 条目按 File 读成 base64，重发一次。
   *  成功 → 什么都不做（乐观气泡继续等后端回执）；失败 → 原样走失败路径
   * （failed 乐观气泡装回附件区 + operationError 人话文案）。 */
  private async degradeResend(
    sessionId: string,
    text: string,
    opts: SendOptions | undefined,
    atts: SendAttachments | undefined,
  ): Promise<void> {
    try {
      const b64 = await readAttsAsBase64(opts?.images, opts?.files);
      const params: Record<string, unknown> = { session_id: sessionId, text };
      if (opts?.effort) params.effort = opts.effort;
      if (opts?.agent) params.agent = opts.agent;
      if (b64.images.length) params.images = b64.images.map(wireImage);
      if (b64.files.length) params.files = b64.files.map(wireFile);
      await this.call("chat.send", params);
    } catch (e) {
      this.emit({ type: "optimisticUser", sessionId, text, failed: true, ...(atts ? { atts } : {}) });
      // 同主 send：超时/断线的失败是「结果未知」（重发路径同样可能后端已受理），
      // 换成明确警告文案；明确错误应答保持既有文案。不自动重发（理由同主 send）。
      const msg = e instanceof Error ? e.message : String(e);
      const unknown = sendUnknownOutcomeMessage("chat.send", msg);
      this.opError(unknown ?? `发送失败: ${msg}`);
    }
  }

  /** 中途改权限档（chat.approval）：**立刻生效于运行中的那一轮**。
   *
   *  与 chat.send 的 approval 参数分工明确：后者是请求级、要等下一轮才到后端，
   *  用户实测的 bug 正是「改完档还在弹确认」——那一轮早就开跑了，读不到新档。
   *  会话 id 取连接焦点（UI 的操作永远发生在某个已聚焦的会话上）。 */
  setApproval(mode: ApprovalMode, sessionId?: string): Promise<void> {
    const target = sessionId && sessionId !== "" ? sessionId : this.conn.sessionFocus;
    return this.call("chat.approval", { session_id: target, approval: mode }).then(() => undefined);
  }

  /** 落库会话草稿（chat.draft）：显式带 session_id（写哪个会话由调用方决定）。
   *  text 允许空串——发送清空时显式写 '' 清掉落库值。 */
  setDraft(sessionId: string, text: string): Promise<void> {
    if (!sessionId) return Promise.resolve();
    return this.call("chat.draft", { session_id: sessionId, text }).then(() => undefined);
  }

  /** 改**当前会话**选中的模型（chat.model）：后端落库 + 广播 chat.modelChanged，
   *  只改这一条会话（全局 default 角色不受影响——那是「新会话的默认模型」）。
   *
   *  会话 id 取连接焦点（与 setApproval 同一条约定）；**显式传 sessionId 时按它
   *  寻址**——子会话视图打开期间连接焦点仍是父会话，从子会话页切模型必须带上
   *  子会话自己的 id（后端对不在运行的子会话现建临时运行时处理 chat.model，
   *  落库 sessions.model 并按该 id 广播）。选中态不在这里乐观改：
   *  归约层按 modelChanged 广播/chat.history 的 model 对齐——后端没改成功就不会
   *  广播，显示自然停在旧模型上（不假装成功）。 */
  setSessionModel(modelId: string, sessionId?: string): Promise<void> {
    const target = sessionId && sessionId !== "" ? sessionId : this.conn.sessionFocus;
    return this.call("chat.model", { session_id: target, model_id: modelId }).then(() => undefined);
  }

  /** 改**当前会话**的推理强度（chat.effort）：后端落库 + 广播 chat.effortChanged，只改这一条会话。 */
  setSessionEffort(effort: string, sessionId?: string): Promise<void> {
    const target = sessionId && sessionId !== "" ? sessionId : this.conn.sessionFocus;
    return this.call("chat.effort", { session_id: target, effort }).then(() => undefined);
  }

  /** 读「新会话默认审批档」（settings.defaultApproval.get——后端 behavior.json）。 */
  defaultApproval(): Promise<ApprovalMode> {
    return this.call("settings.defaultApproval.get", {}).then((r) =>
      normalizeApproval((r as { approval?: string } | null)?.approval));
  }

  /** 写「新会话默认审批档」（settings.defaultApproval.set：落盘 + 广播）。
   *  只影响之后新建的会话；既有会话的档位是它们自己的落库值。 */
  setDefaultApproval(mode: ApprovalMode): Promise<void> {
    return this.call("settings.defaultApproval.set", { approval: mode }).then(() => undefined);
  }

  /** 裁决确认门。resolve = 后端确认成功（结果随后以 toolResult 到达）；
   *  reject（确认丢失/已终结/断连）向上抛——调用方决定卡片回退与否。 */
  confirm(sessionId: string, id: string, allow: boolean): Promise<void> {
    return this.call("tool.confirm", { session_id: sessionId, id, allow }).then(() => undefined);
  }

  /** 回答 ask_user 的提问（tool.confirm 带 answer）：与 confirm 同一个方法、
   *  同一条路由规则——answer 非空时后端走 Answer 路径（文本答案投进与二元
   *  确认同一个等待通道）。 */
  answer(sessionId: string, id: string, text: string): Promise<void> {
    return this.call("tool.confirm", { session_id: sessionId, id, allow: true, answer: text }).then(() => undefined);
  }

  cancel(sessionId: string): void {
    this.call("chat.cancel", { session_id: sessionId }).catch((e) => {
      this.opError(`取消失败: ${e.message}`);
    });
  }

  compact(sessionId: string): Promise<CompactOutcome> {
    return this.call("chat.compact", { session_id: sessionId }).then((r) => (r ?? { compacted: false }) as CompactOutcome);
  }

  /** 重拉一条会话的历史（AgentSource.reloadHistory）：把私有的 loadHistory 暴露成
   *  操作口——压缩成功后调用方用它让检查点卡落位（历史应答的 checkpoints 让检查点
   *  块落在前缀处、被压缩的旧气泡从时间线消失）。失败向上抛：调用方决定怎么呈现。 */
  reloadHistory(sessionId: string): Promise<void> {
    return this.loadHistory(sessionId);
  }

  /** 假忙自愈的快照确认（AgentSource.sessionBusy）：chat.history 只读一次，回带
   *  该会话此刻的真实忙闲（**不发 historyLoaded**——不发归约事件，纯对账查询）。
   *  覆盖链见 use-busy-stuck-unlock：确认空闲才走 overrideBusy。失败向上抛。 */
  async sessionBusy(sessionId: string): Promise<boolean> {
    const r = await this.call("chat.history", historyParams(sessionId));
    return snapshotFromWire(r).busy;
  }

  /** 假忙自愈的受控覆盖（AgentSource.overrideBusy，本地事件不经后端）：发一条
   *  busyOverride 归约进主域 state（busy=false）——与助手域 AssistantDomain 的
   *  同名方法同一条语义，只是不打 space 标记（主域路由）。 */
  overrideBusy(sessionId: string): void {
    this.emit({ type: "busyOverride", sessionId } as AgentEvent);
  }

  /** 会话回退（chat.rewind）：把 leaf 移到 seq 的父节点（**一条不删**，旧分支保留）。
   *
   *  **先本地乐观截断**：等 WS 往返再清，用户会看到一段"点了没反应"。本地发一条
   *  rewound 事件 → 归约器 planRewind 立刻截断；后端广播 chat.rewound 到达时锚点
   *  已不在，是幂等重放（no-op）。乐观回声不知道条数（removed=0）——归约器不拿
   *  它渲染，真值随后端广播到达。
   *
   *  **必须用后端真相对齐的两种情形**（重放历史是唯一的真相来源）：
   *  ① 请求失败——本地已截断而后端没动 = 用户以为回退了、下次刷新又全回来
   *     （比"点了没反应"更坏，是"骗过一次刷新"）。老后端没有 chat.rewind 方法时
   *     走的正是这条路径：报错 + 时间线复原；
   *  ② `files:true` 的**冲突路径**——请求成功、但后端 fail-closed 什么都没改
   *     （`removed=0` + `files.conflicts` 非空），于是**不会有** chat.rewound 事件
   *     来纠正本地那次乐观截断（docs §B.3 的时序坑）。这里主动重拉一次。
   *
   *  树面板的 `chat.tree` 由 leafChanged 副作用统一重拉（见构造函数的事件副作用）。 */
  async rewind(sessionId: string, seq: number, files?: boolean): Promise<RewindOutcome> {
    this.emit({ type: "rewound", sessionId, seq, removed: 0 });
    // 判重记账：本次 rewind 引起的 leafChanged（rewind 双事件）到达时跳过重拉——
    // 乐观截断已是正确终态。成功路径靠这个跳过；失败/冲突路径在下面显式重拉纠错，
    // 与它互不干扰（记录 5s 后自动失效，不发也不留账）。
    this.recentRewinds.set(sessionId, { at: performance.now(), seq });
    let r: { removed?: number; leaf_seq?: number; branched?: boolean; files?: FileRestoreResult } | null;
    try {
      r = (await this.call("chat.rewind", rewindParams(sessionId, seq, files))) as typeof r;
    } catch (e) {
      // 失败 = 本地截断是错的，必须重放历史对齐（重拉**显式**走，不受判重影响——
      // 这不是回声，是纠错）。判重记录一并清掉：失败的 rewind 没有回声可跳，
      // 留着它会误伤窗口内**别的来源**的同会话叶变更重拉。
      this.recentRewinds.delete(sessionId);
      await this.loadHistory(sessionId).catch(() => undefined);
      throw e;
    }
    const outcome: RewindOutcome = {
      removed: Number(r?.removed ?? 0),
      ...(typeof r?.leaf_seq === "number" ? { leaf_seq: r.leaf_seq } : {}),
      ...(r?.branched ? { branched: true } : {}),
      ...(r?.files ? { files: r.files } : {}),
    };
    // 冲突（或后端其实没动）：乐观截断必须回滚——重拉历史把被本地删掉的块拿回来。
    // 判定用两个事实源（removed=0 **或** conflicts 非空）：后端冲突时恒返回 removed=0，
    // 但两个都判一次不依赖"冲突一定伴随 removed=0"这条实现细节。
    // 同上：这是纠错不是回声，显式重拉（且 leafChanged 副作用可能已被本次记录
    // 跳过一次——冲突时后端**不发** rewound/leafChanged，记录会留到窗口结束，
    // 无害：它只影响下一个 5s 内的同会话 leafChanged）。
    if (files && (outcome.removed === 0 || (outcome.files?.conflicts?.length ?? 0) > 0)) {
      this.recentRewinds.delete(sessionId);
      await this.loadHistory(sessionId).catch(() => undefined);
    }
    return outcome;
  }

  /** 切叶（chat.setLeaf）：leaf 直接指向 seq（该节点**留在路径上**）。
   *
   *  与 rewind 的关键差别：**不做乐观截断**——切叶的落点与本地时间线的关系不是
   *  「砍掉一段」那么简单（可能切到另一条分支、可能回到被压缩影子的原文），本地
   *  没有算这个的知识。等应答后重拉 chat.history 是唯一正确的一条路（后端刻意不
   *  在应答里回 messages，就是为了不让客户端拼第二份历史）。
   *
   *  `files:true` 且冲突时后端返回 `removed=0` 且 leaf 未变——那时不需要回滚什么
   *  （本来就没乐观改过），把 conflicts 交给调用方展示。 */
  async setLeaf(sessionId: string, seq: number, files?: boolean): Promise<SetLeafOutcome> {
    const r = (await this.call("chat.setLeaf", setLeafParams(sessionId, seq, files))) as {
      leaf_seq?: number; removed?: number; files?: FileRestoreResult;
    } | null;
    const outcome: SetLeafOutcome = {
      leafSeq: Number(r?.leaf_seq ?? seq),
      removed: Number(r?.removed ?? 0),
      ...(r?.files ? { files: r.files } : {}),
    };
    // 重拉历史（对齐路径/统计/上下文/检查点下标）+ 树（分支结构变了）。历史失败
    // 必须抛：本地没改过任何东西，静默吞掉会让用户看到"切了但时间线没变"。
    await this.loadHistory(sessionId);
    return outcome;
  }

  /** 读会话树骨架（chat.tree）。`maxNodes=0` = 后端缺省（2000）——「加载全部」按钮
   *  也走它（后端没有"无上限"这个选项，见 protocol.ChatTreeParams 的注释）。
   *  老后端没有这个方法 → 抛错，调用方（树面板）据此回落到线性轮次视图。 */
  async tree(sessionId: string, opts?: { maxNodes?: number; include?: "compact" | "full" }): Promise<ChatTreeResult> {
    const params: Record<string, unknown> = { session_id: sessionId };
    if (opts?.maxNodes && opts.maxNodes > 0) params.max_nodes = opts.maxNodes;
    if (opts?.include) params.include = opts.include;
    const r = (await this.call("chat.tree", params)) as {
      leaf_seq?: number; nodes?: unknown[]; total?: number; truncated?: boolean; segments?: unknown[];
    } | null;
    return treeFromWire(r);
  }

  async clearContext(sessionId: string, handoff?: string): Promise<ChatClearResult> {
    return (await this.call("chat.clear", {
      session_id: sessionId,
      ...(handoff?.trim() ? { handoff: handoff.trim() } : {}),
    })) as ChatClearResult;
  }

  async loadSegment(sessionId: string, startSeq: number, endSeq: number): Promise<ChatSegmentResult> {
    return (await this.call("chat.segment", {
      session_id: sessionId,
      start_seq: startSeq,
      end_seq: endSeq,
    })) as ChatSegmentResult;
  }

  async goal(sessionId: string, action: string, objective?: string, effort?: string): Promise<import("../../shared/types").GoalResult> {
    return (await this.call("chat.goal", {
      session_id: sessionId,
      action,
      ...(objective?.trim() ? { objective: objective.trim() } : {}),
      ...(effort?.trim() ? { effort: effort.trim() } : {}),
    })) as import("../../shared/types").GoalResult;
  }

  async newSession(workspace?: string): Promise<string> {
    try {
      const result = await this.call("session.new", workspace ? { workspace } : undefined) as { session_id?: string };
      const id = String(result?.session_id ?? "");
      if (!id) throw new Error("服务端未返回 session_id");
      // 本地插一份空会话进缓存头部（去重）：点「新对话」的当下侧栏立即有这一行，
      // 不等首条消息的 session.changed("started") 重拉。**权衡（有意接受「闪现又
      // 消失」）**：后端契约是「没发过消息的会话不算历史会话」（store.List 按
      // messages 表有无行过滤），且 session.new 的 created 广播随即触发一次重拉——
      // 用户没发消息就切走的话，这一行会在重拉应答到达时消失。语义正确（空会话
      // 本就不该占侧栏），消失窗口只有一次 WS 往返；用户发了消息则由 started
      // 事件的重拉把它带回并留下。去重防的是重连/快速连点场景下的重复插入。
      if (!this.sessionsCache.some((s) => s.id === id)) {
        this.sessionsCache = [
          { id, title: "", updatedAt: "", messages: 0, ...(workspace ? { workspace } : {}) },
          ...this.sessionsCache,
        ];
        this.emit({ type: "sessionsChanged" });
      }
      // 空会话也拉一次历史（**历史先到、焦点后切**，与 resumeSession 同一条帧序
      // 纪律）：chat.history 回带该会话的初始审批档（behavior 默认档）——不拉的
      // 话显示端沿用上一会话的档位镜像（串台），用户在新会话里看到的权限档是假的。
      try {
        await this.loadHistoryConn(id);
      } catch {
        // 空会话读历史失败不挡建会话：显示层回落缺省档，下次装载历史会对齐
      }
      this.focusSession(id);
      return id;
    } catch (e) {
      this.opError(`新建会话失败: ${e instanceof Error ? e.message : String(e)}`);
      return "";
    }
  }

  /** git.overview：项目主检出的只读快照（Git 管理页数据源）。 */
  async gitOverview(projectId?: string): Promise<GitOverview> {
    const result = await this.call("git.overview", projectId ? { project_id: projectId } : undefined);
    return result as GitOverview;
  }

  /** git.diff：单文件差异（commit 缺席 = 工作区相对 HEAD；非空 = 指定提交内该文件差异）。 */
  async gitDiff(projectId: string, path: string, commit?: string): Promise<string> {
    const params: Record<string, string> = { project_id: projectId, path };
    if (commit) params.commit = commit;
    const result = await this.call("git.diff", params) as { diff?: string } | null;
    return String(result?.diff ?? "");
  }

  /** git.commit：单条提交的完整说明与改动文件清单。 */
  async gitCommit(projectId: string, hash: string): Promise<GitCommitDetail> {
    const result = await this.call("git.commit", { project_id: projectId, hash });
    return result as GitCommitDetail;
  }

  /** git.log：分页或关键字检索提交历史。 */
  async gitLog(projectId: string, opts?: { skip?: number; limit?: number; query?: string }): Promise<GitLogResult> {
    const params: Record<string, unknown> = { project_id: projectId };
    if (opts?.skip) params.skip = opts.skip;
    if (opts?.limit) params.limit = opts.limit;
    if (opts?.query) params.query = opts.query;
    const result = await this.call("git.log", params);
    return result as GitLogResult;
  }

  /** 起一个后台合并进程（chat.mergeRequest）：**遗留**——合并流程已退役，后端
   *  如实回说明并以错误码拒绝。保留方法签名便于将来恢复隔离模式。 */
  async mergeRequest(sessionId: string, targetBranch?: string): Promise<string> {
    const params: Record<string, string> = { session_id: sessionId };
    if (targetBranch && targetBranch.trim()) params.target_branch = targetBranch.trim();
    const r = (await this.call("chat.mergeRequest", params)) as { job_id?: string } | null;
    const id = String(r?.job_id ?? "");
    if (!id) throw new Error("服务端未返回任务 id");
    return id;
  }

  async resumeSession(id: string): Promise<void> {
    const mySeq = ++this.resumeSeq;
    if (this.loadedSessions.has(id) && this.conn.sessionFocus !== id) {
      this.focusSession(id);
      return;
    }
    const resume = this.call("session.resume", { id }).then(
      () => undefined,
      (e) => ({ resumeError: e instanceof Error ? e.message : String(e) }),
    );
    const history = this.conn.loadHistory(id).then(
      () => undefined,
      (e) => ({ historyError: e instanceof Error ? e.message : String(e) }),
    );
    const [r, h] = await Promise.all([resume, history]);
    if (r && "resumeError" in r) {
      this.opError(`恢复会话失败: ${r.resumeError}`);
      this.emit({ type: "historyLoadError", sessionId: id, message: `恢复会话失败: ${r.resumeError}` });
      return;
    }
    if (h && "historyError" in h) {
      this.opError(`读取会话历史失败: ${h.historyError}`);
      this.emit({ type: "historyLoadError", sessionId: id, message: `读取会话历史失败: ${h.historyError}` });
    } else {
      this.loadedSessions.add(id);
    }
    if (this.resumeSeq !== mySeq) return; // 已有更新的切换请求，放弃陈旧焦点覆盖
    this.focusSession(id);
  }

  renameSession(id: string, title: string): void {
    const t = title.trim();
    if (!t) return;
    // 列表更新走 session.changed 广播（后端事实源），这里只发请求
    this.call("session.rename", { id, title: t })
      .then(() => undefined)
      .catch((e) => this.opError(`重命名失败: ${e.message}`));
  }

  async archiveSession(id: string): Promise<ArchiveOutcome> {
    const result = await this.call("session.archive", { id, archived: true }) as {
      archived?: boolean;
    } | null;
    return { archived: Boolean(result?.archived ?? true) };
  }

  unarchiveSession(id: string): void {
    this.call("session.archive", { id, archived: false })
      .then(() => undefined)
      .catch((e) => this.opError(`恢复归档失败: ${e.message}`));
  }

  async deleteSession(id: string): Promise<void> {
    await this.call("session.delete", { id });
    this.loadedSessions.delete(id);
    this.sessionsCache = this.sessionsCache.filter((s) => s.id !== id);
    this.emit({ type: "sessionsChanged" });
    if (this.conn.sessionFocus === id) {
      const next = this.sessionsCache.find((s) => !s.archived);
      if (next) void this.resumeSession(next.id);
      else void this.newSession();
    }
  }

  sessions(): SessionMeta[] {
    return this.sessionsCache;
  }

  projects(): ProjectMeta[] {
    return this.projectsCache;
  }

  /** 添加项目：成功 resolve 新项目的 ProjectMeta（后端 project.add 本来就回，
   *  此前 fire-and-forget 丢弃了它——「创建后立即进入该项目」需要这个 id）。
   *  失败 reject（原样上抛，调用方显示原因），不再吞成 opError。
   *  project.changed 广播回来时刷新列表（后端事实源，见 wireAgentSourceSideEffects）；
   *  这里同步插一份进 projectsCache（去重）——广播重拉是一次 WS 往返，「创建成功 →
   *  立即进入」的链路不等它（侧栏项目行立即可见）。 */
  async addProject(name: string, path: string): Promise<ProjectMeta> {
    const r = (await this.call("project.add", { name, path })) as { id?: string; name?: string; path?: string } | null;
    const meta: ProjectMeta = {
      id: String(r?.id ?? ""),
      name: String(r?.name ?? name),
      path: String(r?.path ?? path),
    };
    if (!meta.id) throw new Error("服务端未返回项目 id");
    this.projectsCache = [meta, ...this.projectsCache.filter((p) => p.id !== meta.id)];
    this.emit({ type: "projectsChanged" });
    return meta;
  }

  /** 从项目列表移除注册（**只解绑，不删磁盘文件、不删会话**）。
   *  该项目的会话留在库里（侧栏按 workspace 找不到项目时会话仍可经「未分组」
   *  / 搜索找回），失败原样抛（活跃会话在跑 → 后端拒绝，调用方显示原因）。 */
  removeProject(id: string): Promise<void> {
    return this.call("project.remove", { project_id: id }).then(() => undefined);
  }

  /** 读项目守则（项目根 AGENTS.md——项目级「自定义指令」）。 */
  async readInstructions(projectId: string): Promise<ProjectInstructions> {
    const r = (await this.call("project.instructions.get", { project_id: projectId })) as {
      path?: string; content?: string; exists?: boolean; note?: string;
    };
    return {
      path: r.path ?? "",
      content: r.content ?? "",
      exists: Boolean(r.exists),
      note: r.note ?? "",
    };
  }

  /** 写项目守则（后端原子写；下一轮提示词就会读到新内容）。 */
  async saveInstructions(projectId: string, content: string): Promise<void> {
    await this.call("project.instructions.save", { project_id: projectId, content });
  }

  /** 重拉项目列表（project.changed 广播——后端是事实源）。 */
  private refreshProjectList() {
    this.call("project.list")
      .then((r) => this.applyProjectList(r))
      .catch((e) => this.opError(`刷新项目列表失败: ${e.message}`));
  }

  /** 重拉会话列表（chat.done 主轮 / session.changed 共用）。 */
  private refreshSessionList() {
    this.call("session.list")
      .then((r) => this.applySessionList(r))
      .catch((e) => this.opError(`刷新会话列表失败: ${e.message}`));
  }

  /** 后端 session.list 结果 → 缓存（协议 snake_case → 前端 camelCase 映射）。 */
  private applySessionList(result: unknown) {
    const list = result as Array<{ id: string; title: string; updated_at: string; messages: number; archived?: boolean; workspace?: string; running?: boolean }>;
    if (!Array.isArray(list)) return;
    // 此刻在跑的会话 id（事件载荷——App 据此初始化 busyBySession 投影，冷启动
    // /重连后项目行运行指示立即亮，不等点进会话的 chat.history）。
    const running = list.filter((s) => s.running).map((s) => s.id);
    this.sessionsCache = list.map((s) => ({
      id: s.id,
      title: s.title,
      updatedAt: s.updated_at,
      messages: s.messages,
      archived: Boolean(s.archived),
      workspace: s.workspace ?? "",
      // 此刻是否在生成（老后端缺席 = false/undefined，不编状态）：
      // 新连上的客户端错过 busy=true 广播时，列表据此直接亮运行指示。
      running: Boolean(s.running),
    }));
    this.emit({ type: "sessionsChanged", running });
    // **busy 会话补拉历史**（2026-12「第二客户端看不到会话实时执行过程」修复，组件 B）：
    // running 位只让列表亮运行指示；正点开看到的时间线要点进会话（触发
    // chat.history）才有——第二客户端（远程/新开窗口）切换后没点进去，busy 会话
    // 的实时流（delta/toolCall）归约进一个不存在的 state，全被丢弃，执行完
    // session.list 刷新才见结果。这里对**此刻在跑**且尚未装载的会话各补拉一次
    // chat.history：快照带 busy=true + running_dispatches——store 的
    // historyLoaded 分支据此建「正在跑」投影（reviveRunningDispatch 回填卡、
    // 扫 runningDispatches 记 dispatch→子会话映射），之后的实时事件就有着落点。
    // 已装载的跳过（焦点会话的 boot 链已拉过；重复拉只会重放一遍动画）。
    for (const id of running) {
      if (this.loadedSessions.has(id)) continue;
      this.loadHistory(id).catch(() => undefined);
    }
  }

  /** 后端 project.list 结果 → 缓存。 */
  private applyProjectList(result: unknown) {
    const list = result as Array<{ id: string; name: string; path: string }>;
    if (!Array.isArray(list)) return;
    this.projectsCache = list.map((p) => ({ id: p.id, name: p.name, path: p.path }));
    this.emit({ type: "projectsChanged" });
  }

  // ---- 子会话历史（childHistory 在 AgentSource 上，历史映射在连接层） ----

  /** 读子会话的历史（AGENTS.md §2.3：子 Agent = 独立会话，它自己的 messages 与
   *  压缩检查点在库里另存一份，父会话历史里没有这些明细）。
   *
   *  与 loadHistory 走同一条协议方法（chat.history 按 session_id 寻址），也**发
   *  historyLoaded**（2026-09-30 用户拍板：子会话视图要看到实时流，所以它得先有
   *  自己的 state —— 历史是基线、随后的事件是增量）。
   *
   *  与 loadHistory 的**关键差别是事件里的 sessionId 是子会话的那个**（快照的
   *  session_id 就是按它查的）：store 按 sessionId 路由，重建的是**子会话自己**
   *  的 state，主时间线一个块都不动。早先不发这个事件是因为那时子会话没有自己的
   *  state（子历史只是卡内的只读补充），发它只会白白重建一份没人看的状态。
   *
   *  失败原样抛（断连/超时/子会话不存在）：调用方（App 打开标签、卡片的懒加载）
   *  必须把原因显示出来——静默吞掉会让用户以为"子会话本来就是空的"。 */
  async childHistory(sessionId: string, beforeSeq?: number): Promise<HistorySnapshot> {
    return this.conn.childHistory(sessionId, beforeSeq);
  }

  /** 上翻分页（主时间线与子会话页共用）：拉 beforeSeq 之前的一页历史并归约。
   *  失败向上抛——调用方（Thread / ChildSessionPage）据此显示「加载更早失败」
   *  而不是把「没补上」说成「已经到头」。 */
  async historyBefore(sessionId: string, beforeSeq: number): Promise<void> {
    await this.conn.historyBefore(sessionId, beforeSeq);
  }
}
