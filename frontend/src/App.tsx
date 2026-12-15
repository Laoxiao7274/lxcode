import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { gsap } from "gsap";
import { motionAllowed } from "./shared/motion";
import { LightboxHost } from "./components/lightbox";
import {
  childTabSession,
  childTabTitle,
  focusHistoryView,
  parentTabChildView,
  type WorkspaceTab,
  type WorkspaceView,
} from "./shared/workspace-tabs";
import { getAgentSource } from "./agent";
import { useAgent, type ThreadBlock } from "./shared/store";
import { timelineOf } from "./shared/blocks";
import { draftOf } from "./shared/session-drafts";
import { visionBlockNotice } from "./shared/attachments";
import { AgentsProvider, useAgents } from "./shared/agents";
import { enterAssistantMode, enterProjectMode, readLastAssistantSession, writeLastAssistantSession, type AppMode } from "./shared/app-mode";
import { astChildSession } from "./shared/workspace-tabs";
import { useAssistantConfirm } from "./app-hooks/use-assistant-confirm";
const AgentsPage = lazy(() => import("./components/agents/AgentsPage").then((m) => ({ default: m.AgentsPage })));
const CatalogPage = lazy(() => import("./components/catalog/CatalogPage").then((m) => ({ default: m.CatalogPage })));
const GitWorkbenchPage = lazy(() => import("./components/git/GitWorkbenchPage").then((m) => ({ default: m.GitWorkbenchPage })));
const RemoteAccessPage = lazy(() => import("./components/remote/RemoteAccessPage").then((m) => ({ default: m.RemoteAccessPage })));
const SettingsPanel = lazy(() => import("./components/settings").then((m) => ({ default: m.SettingsPanel })));
import { Topbar } from "./components/topbar";
import { AppModeSwitch } from "./components/topbar/AppModeSwitch";
import { Sidebar, LOOSE } from "./components/sidebar";
import { Thread } from "./components/thread";
import { GoalBanner } from "./components/thread/GoalBanner";
import type { SegmentRevealTarget } from "./components/thread/HistoricalSegments";
import { Composer } from "./components/composer";
import type { SlashCommand } from "./components/composer/SlashPalette";
import { TabBar } from "./components/topbar/TabBar";
import { Button } from "./components/form";
// 右栏面板：轮次树（TurnPanel）取代了原先并排的 OutlinePanel + SubAgentPanel——
// 那两个组件与它们的测试仍在（回退用），只是不再挂载。
import { TurnPanel } from "./components/panels/TurnPanel";
import { SessionTreePanel } from "./components/panels/SessionTreePanel";
import { markRunningRounds, truncationNote, type TreeRow } from "./components/panels/tree-model";
import { ChildSessionPage } from "./components/panels/ChildSessionPage";
import { OpNotice } from "./components/op-notice";
import { AssistantWorkspace } from "./components/assistant/AssistantWorkspace";
import { AssistantChildPage } from "./components/assistant/AssistantChildPage";
import { SettingsProvider, useSettings } from "./shared/settings";
import { ConnectionsProvider } from "./shared/connections";
import { UpdateProvider } from "./shared/update";
import { SearchAdminProvider } from "./shared/search-admin";
import { JobsProvider } from "./shared/jobs-admin";
import { useConfirmFlow } from "./app-hooks/use-confirm-flow";
import { assistantSendOpts } from "./agent/ws/assistant";
import { SLASH_HELP_TEXT } from "./shared/slash-help";
import { useWorkspaceNav } from "./app-hooks/use-workspace-nav";
import { useTurnOutline } from "./app-hooks/use-turn-outline";
import { useSessionTree } from "./app-hooks/use-session-tree";
import { useSendQueue } from "./app-hooks/use-send-queue";
import { useRewind } from "./app-hooks/use-rewind";
import { useCompaction } from "./app-hooks/use-compaction";
import { useBusyStuckUnlock } from "./app-hooks/use-busy-stuck-unlock";
import { useDoneNotify } from "./app-hooks/use-done-notify";
import { getSakuraBridge } from "./agent/sakura";
import { getTailscaleBridge } from "./agent/tailscale";
import { getRemoteControlBridge } from "./agent/host";
import { UpdateDialog } from "./components/update/UpdateDialog";
import type { AgentSource, SendAttachments, SendOptions, SessionMeta } from "./shared/types";

export default function App() {
  const source = useMemo(() => getAgentSource(), []);
  // 远程访问的桥（壳主进程领域）：浏览器模式 null → 各模式块演示/提示回落
  const sakuraBridge = useMemo(() => getSakuraBridge(), []);
  const tailscaleBridge = useMemo(() => getTailscaleBridge(), []);
  const remoteControlBridge = useMemo(() => getRemoteControlBridge(), []);
  return (
    <SettingsProvider source={source}>
      <AgentsProvider source={source}>
        <ConnectionsProvider source={source} sakuraBridge={sakuraBridge} remoteControlBridge={remoteControlBridge}>
          <UpdateProvider>
            <SearchAdminProvider source={source}>
              {/* 后台任务域：时间线卡片与顶栏面板共用同一份任务清单 */}
              <JobsProvider source={source}>
                <AppBody source={source} sakuraBridge={sakuraBridge} tailscaleBridge={tailscaleBridge} remoteControlBridge={remoteControlBridge} />
                <UpdateDialog />
                {/* 全局灯箱宿主：单实例（openRef 收口），附件缩略图统一入口 */}
                <LightboxHost />
              </JobsProvider>
            </SearchAdminProvider>
          </UpdateProvider>
        </ConnectionsProvider>
      </AgentsProvider>
    </SettingsProvider>
  );
}

function AppBody({ source, sakuraBridge, tailscaleBridge, remoteControlBridge }: {
  source: AgentSource;
  sakuraBridge: ReturnType<typeof getSakuraBridge>;
  tailscaleBridge: ReturnType<typeof getTailscaleBridge>;
  remoteControlBridge: ReturnType<typeof getRemoteControlBridge>;
}) {
  // 自动发送的桥：useAgent 在组件顶部调用，而真正会发送的 sendWithOptions 要等
  // 设置/providers 就绪后才定义——经 ref 反转依赖（store 只喊「该发了」，App 决定
  // 怎么发：请求级参数 effort/agent 都在 sendWithOptions 里补齐——approval
  // 不上车（会话级状态，见 sendToSession 的注释）。
  // atts = 队首条目携带的附件（图片批次 B——按引用透传）。
  const autoSendBridgeRef = useRef<(sessionId: string, text: string, atts?: SendAttachments) => void>(() => {});
  /** 助手域队列自动发送的桥（useAgent 的 onAssistantAutoSend → assistant.send）：
   *  ref 反转依赖（同 autoSendBridgeRef 的纪律——useAgent 在顶部、真正会发送的
   *  组装在后面），渲染期同步赋值。 */
  const assistantAutoSendBridgeRef = useRef<(sessionId: string, text: string, atts?: SendAttachments) => void>(() => {});
  /** 顶层应用模式（助手模式 P2）：项目 | 助手——助手不再是主域页签，是并列模式。
   *  切到助手模式时 Sidebar/TabBar/主时间线让位给 AssistantWorkspace；lastProjectView
   *  记忆由 app-mode.ts 承担（切回项目模式恢复离开时的视图）。
   *  handleModeChange 在 useWorkspaceNav 之后定义（要读写工作区状态）。 */
  const [appMode, setAppMode] = useState<AppMode>("project");
  // appMode 的 ref 镜像（回调里读当前模式——state 闭包读到的是旧值；与
  // currentIdRef 同一套「ref 镜像供回调读最新值」的纪律）。
  /** 发送失败的回填（store 钩子 → 草稿域）：文本与附件一起回填输入框。
   *  per-session 记账（drafts）之下它只服务「正看着的那个会话」——失败发生在别的
   *  会话时只落记账键（切回去由初始草稿还原），不装给挂载中的 Composer。 */
  /** 当前会话 id 的 ref：草稿记账的写入点要落在**正确的会话**上——失败回填可能
   *  在用户已切到别的会话之后到达（ws 异步），按 currentId 闭包写会串会话。
   *  初值在下方 useAgent 之后同步（state.currentId）——openProject 的幂等判定
   *  同样读这份 ref（见 currentIdRef 镜像注释）。 */
  const currentIdRef = useRef("");
  const onSendFailedBridgeRef = useRef<(sessionId: string, text: string, atts: SendAttachments) => void>(() => {});
  /** 右侧「会话树」抽屉开合：默认收起不挤占聊天主画面，顶栏按钮一键展开/收起。 */
  const [outlineOpen, setOutlineOpen] = useState(false);
  const toggleOutline = useCallback(() => setOutlineOpen((open) => !open), []);
  const { state, sessionStates, assistantStates, childParents, dispatchChild, sendQueues, send, resolve, resolveAssistant, operationErrors, clearError, reportError, enqueueSend, removeQueuedSend, moveQueuedToFront, retainSessions } = useAgent(source, {
    onAutoSend: (sessionId, text, atts) => autoSendBridgeRef.current(sessionId, text, atts),
    onSendFailed: (sessionId, text, atts) => onSendFailedBridgeRef.current(sessionId, text, atts),
    // 助手域队列的自动发送出口（队列纯函数键域无关、助手分支共用 sendQueues）：
    // 走 assistant.send——assistantSendOpts 是 AssistantPage.handleSend 同一条
    // 参数收敛（SendOptions 的 effort/images/files 透传，agent 是主域概念不接）。
    // ref 反转依赖（assistantSource 与队列 hook 的时序）——渲染期同步。
    onAssistantAutoSend: (sessionId, text, atts) => assistantAutoSendBridgeRef.current(sessionId, text, atts),
  });
  // source 桥给助手域队列的自动发送（useMemo 稳定引用——渲染期同步最新值）。
  const sourceAssistantRef = useRef(source);
  sourceAssistantRef.current = source;
  // 传输层连接态（WSAgent 的 connectionChanged 事件）：顶栏脉冲点的真实数据源。
  // 旁路订阅（useAgent 的主订阅不归约它——那是会话域状态，这是连接域状态）。
  const [wsConnected, setWsConnected] = useState(false);
  useEffect(() => source.subscribe((ev) => {
    if (ev.type === "connectionChanged") setWsConnected(ev.connected);
  }), [source]);
  const { settings, providers } = useSettings();
  // agents：子会话临时视图的标题要按 agentId 回落显示名（回放块的 agentName 是空串）
  const { agents, activeAgentFor } = useAgents();
  // 各会话 state 的 ref：子会话裁决要按 dispatch_id 反查持有挂起确认的那个会话，
  // 而回调身份必须稳定（Block 是 memo 的，每次新建回调会逐帧击穿它）——所以读 ref
  // 而不是把 sessionStates 放进 useCallback 的依赖里。
  const sessionStatesRef = useRef(sessionStates);
  sessionStatesRef.current = sessionStates;
  const assistantStatesRef = useRef(assistantStates);
  assistantStatesRef.current = assistantStates;
  // currentId 的 ref 镜像（与上方草稿记账用的 currentIdRef 是同一个 ref）：
  // openProject（点击项目切换会话）要读**最新**的当前会话——useCallback 依赖
  // currentId 会把回调身份绑到每次切会话，击穿 Sidebar memo（同款问题）。
  currentIdRef.current = state.currentId;
  // ---- 工作区导航（use-workspace-nav：页签状态 + 真实浏览器历史 + 页签/视图回调）----
  const currentId = state.currentId;

  // ---- 会话切换的「装载中」态（防闪烁）----
  // 焦点已切到新会话（currentId 变了）但它的历史还没装载（historyReady=false，
  // blocks 是空数组）：这一帧如果照常渲染，Thread 会画空态（EmptyState「我们做
  // 点什么？」）——先看到旧内容瞬间消失、再看到空态、再被真历史顶掉，就是用户
  // 报的「切换瞬间闪两下」（ws.test.mjs 的帧序注释实测过 +20ms 空态出现 +48ms
  // 内容回来）。装载完成前保留旧内容 + loading 指示（CSS 淡化），装载后一次性
  // 替换——Thread 拿到的还是 state（空 blocks），只是外层在装载期不做视觉替换。
  // 快照未经装载（historyReady=false）时 blocks 恒为空，旧内容在那一帧其实已经
  // 没了（state 已切到新会话）——所以这层保护真正兜的是「渲染什么」：空态换成
  // 保留上次 DOM 的指示条。previousSessionRef 记录上一帧焦点；首轮渲染
  //（previous=""）不算切换。 */
  // 逻辑时间线（已定型块 + 正在流式的那一块）：**只给顺序敏感的派生计算**用
  // （大纲/轮次/标题反查/撤回原文）。渲染路径不拼它——Thread / ChildSessionPage
  // 分两段挂（已定型块 + 流式块），避免每帧 O(块数) 的数组复制。
  // 记忆化：流式期间 state.blocks 引用不变，只有 state.streaming 换对象——拼一次
  // 数组的代价因此按「流式块变化」而不是按帧计（每帧仍会新建一个短数组，
  // 但不再影响渲染路径；见下面的 useMemo 依赖）。
  const timeline = useMemo(() => timelineOf(state), [state.blocks, state.streaming]);
  // 会话树面板的「运行中」指示（2026-12 拍板）：树行只回 user 节点，派发的
  // running 态挂在 dispatch 块上——把「dispatch id → 子会话 id」映射喂给面板，
  // 子会话 state.busy（与 busyBySession 同一数据源）就是行上的 spinner 依据。
  const [switching, setSwitching] = useState(false);
  const prevFocusedRef = useRef(currentId);
  useEffect(() => {
    if (prevFocusedRef.current === currentId) return;
    prevFocusedRef.current = currentId;
    // 装载失败（historyLoadError）时不进 switching 层：错误态自己呈现（Thread 的
    // 装载失败块），永久挂起的装载指示比可见的错误更糟（P0-1）。
    setSwitching(!state.historyReady && state.blocks.length === 0 && !state.historyLoadError);
  }); // 每次渲染检查（state 变化本身不进依赖——ref 已挡住重复处理）
  useEffect(() => {
    if (switching && (state.historyReady || state.historyLoadError)) setSwitching(false);
  }, [switching, state.historyReady, state.historyLoadError]);

  const {
    view, workspaceState, setWorkspaceState, workspaceStateRef, settingsOpen, setSettingsOpen, filter, setFilter, gitProjectId, setGitProjectId,
    closeWorkspace, openWorkspaceTab, openChildView, openAstChildView, openAgents, openCatalog, openGit, openRemote, backToChat, focusSession, openProject, openSettings,
  } = useWorkspaceNav({ source, currentId });

  const [remoteTabSignal, setRemoteTabSignal] = useState(0);
  const openRemoteControl = useCallback(() => {
    setAppMode("project");
    setRemoteTabSignal((n) => n + 1);
    openRemote();
  }, [openRemote]);

  /** S3 保留集合的助手域入口（AssistantWorkspace 的挂载层——部分应用让 prop
   *  身份稳定，retainSessions 本身是 useCallback 稳定引用）。 */
  const retainAssistant = useCallback(
    (ids: string[]) => retainSessions("assistant", ids),
    [retainSessions],
  );

  // ---- S3 保留集合（states 淘汰的豁免表——跨模块入口）----
  // 项目域：打开的子会话标签（workspaceState.tabs 的 child:* 键）——用户正看着
  // 的临时视图时间线不能被淘汰（淘汰 = 视图变空白，装载 effect 不会重跑）。
  // 助手域：项目侧打开的 astchild 临时视图（同一理由，state 源是 assistantStates）。
  // 助手模式的常驻挂载层由 AssistantWorkspace 自己经 retainAssistant 补充。
  useEffect(() => {
    const childIds = workspaceState.tabs
      .map((tab) => childTabSession(tab))
      .filter((id): id is string => Boolean(id));
    retainSessions("project", childIds);
  }, [workspaceState.tabs, retainSessions]);
  const activeAstChildKeep = astChildSession(view);
  useEffect(() => {
    retainSessions("assistant", activeAstChildKeep ? [activeAstChildKeep] : []);
  }, [activeAstChildKeep, retainSessions]);

  // 装载失败的重试（P0-1）：重新 resumeSession 全量（连接层 loadedSessions 不记
  // 失败的会话——失败那趟走的是全量路径，重试自然再全量）。成功清位由
  // historyLoaded 的归约承担；失败再置位（同一份 reducer，重试失败仍可见）。
  const handleRetryLoad = useCallback(() => {
    void source.resumeSession(currentIdRef.current);
  }, [source]);

  // ---- 顶层模式切换（助手模式 P2：useWorkspaceNav 之后定义——要读写工作区状态）----
  const handleModeChange = useCallback((next: AppMode) => {
    setAppMode((cur) => {
      if (cur === next) return cur;
      if (next === "assistant") {
        // 记住项目模式当前视图（app-mode.ts 的模块级记忆——切回时恢复）
        enterAssistantMode(workspaceStateRef.current.active);
      } else {
        // 恢复离开时的视图：focusHistoryView 是项目模式导航的唯一收口（popstate
        // 同款），它处理「chat / 固定页签 / 子会话临时视图」三种键——不各写一份。
        const restored = enterProjectMode().restoredView;
        if (restored !== workspaceStateRef.current.active) {
          setWorkspaceState(focusHistoryView(workspaceStateRef.current, restored as WorkspaceView));
        }
      }
      // 取证日志（复现「切回项目模式生成停掉」用）：模式切换零副作用——本回调
      // 只改显隐状态，不触碰任何 WS/订阅/cancel 路径；配合 connection.ts 的
      // [ws] connect 行一起看：切换之后若出现 [ws] connect（重连），问题在
      // 连接层而不是模式切换本身。
      console.log(`[mode] ${cur} -> ${next} @${new Date().toISOString()}`);
      if (next === "assistant") {
        // 保活渲染下的记忆直写（2026-12 卸载竞态防御）：AssistantWorkspace
        // 常驻不再随模式卸载/挂载，「挂载时读 lastAssistantSession 恢复」只会
        // 发生在应用启动——切走期间用户在助手模式里的会话选择收不进来。由
        // 模式切换统一落 localStorage：写在 setAppMode 之后、会话行点击的
        // writeLastAssistantSession 之后（同一渲染批次内用户最后一次交互是
        // 最新状态），下次启动恢复的就是离开前的选择。
        writeLastAssistantSession(readLastAssistantSession() ?? "");
      }
      return next;
    });
  }, [workspaceStateRef, setWorkspaceState]);

  // 项目模式侧栏「来自助手」任务行 → **留在项目模式**开 astchild 临时视图
  //（2026-12 方案 A，推翻旧的「落一次性偏好 + 切助手模式」跨模式跳转）：与主域
  // 子会话同语义——pushState 进浏览器历史、不进标签栏；渲染与裁决走 App 的
  // astchild 分支（助手域口，见 use-assistant-confirm）。
  const openAssistantChild = useCallback((childId: string) => {
    openAstChildView(childId);
  }, [openAstChildView]);

  // live 写失败桥（AgentsProvider 的乐观更新 WS 调用失败 → 一次性提示）
  useEffect(() => {
    const on = (e: Event) => reportError(String((e as CustomEvent<string>).detail ?? ""));
    window.addEventListener("lx-operation-error", on);
    return () => window.removeEventListener("lx-operation-error", on);
  }, [reportError]);
  // busy 汇总的稳定性（2026-12 渲染性能 Top1）：sessionStates 每条 delta 都换新
  // 对象，直接以它为依赖会每帧产出新 busyBySession → 击穿 Sidebar/TabBar 的 memo。
  // 这里以「每会话 busy 位的签名」为依赖：busy 位没变的帧返回同一份对象。
  // busyInit：会话列表携带的「此刻在跑」快照（session.list 的 running 位 →
  // sessionsChanged.running）——sessionStates 只覆盖**打开过的**会话，冷启动时
  // 正在生成的会话没 state，busy 位永远缺席，列表运行指示要点进会话才亮
  //（安卓端同一问题的桌面版）。事件到达时记下这份初始投影。
  const [busyInit, setBusyInit] = useState<Record<string, boolean>>({});
  useEffect(() => source.subscribe((ev) => {
    if (ev.type === "sessionsChanged" && ev.running) {
      setBusyInit(Object.fromEntries(ev.running.map((id) => [id, true])));
    }
  }), [source]);
  const busySignature = useMemo(
    () => Object.entries(sessionStates).map(([id, s]) => `${id}:${s.busy ? 1 : 0}`).join("|"),
    [sessionStates],
  );
  const busyBySession = useMemo(
    () => Object.fromEntries(Object.entries(sessionStates).map(([id, session]) => [id, session.busy])),
    // 依赖是 busy 签名（上一行）：签名不变就不重建（签名本身已含全部 busy 位）
    [busySignature], // eslint-disable-line react-hooks/exhaustive-deps
  );
  // 合并 busyInit：state 里打开过的会话以实时 busy 位为准（busy=false 的 state
  // 是后端 done/busy 事件收敛后的**事实**，快照是旧值），没 state 的回落快照。
  const busyBySessionMerged = useMemo(
    () => ({ ...busyInit, ...busyBySession }),
    [busyInit, busyBySession],
  );

  // 子会话**临时视图**活跃时（childTabSession(view) 非 null）：TabBar 侧主会话标签
  // 进**视图态**（↳ 子标题 + 描边角标，childView），顶栏标题按这个子会话算（viewTitle）。
  // 正在看子会话临时视图时 currentId 仍是父会话（focusChildView 不改 currentId）。
  const activeChildId = childTabSession(view);

  // 「合并请求」入口已随合并进程退役摘除（2026-10 架构修订：会话直连主检出，
  // 没有分支合并流程）。mergeRequest 的 source 方法与 JobsPanel 的 MergeRow 组件
  // 保留（协议方法在，后端如实回说明），但面板不再渲染这个入口。
  const projects = source.projects();
  useEffect(() => {
    if (view === "git" && !gitProjectId && projects.length > 0) setGitProjectId(projects[0].id);
  }, [view, gitProjectId, projects]);

  // 当前范围的项目名（「未分组」→ 空态不标——无归属不需要声明）
  const filterProjectName =
    filter === LOOSE ? undefined : projects.find((p) => p.id === filter)?.name;

  // 发送时携带请求级参数：effort 只在当前模型声明推理能力时上帧（后端
  // 能力门控会丢弃不匹配档位，不带上帧更诚实）；agent = 当前选用的 Agent
  //（主 Agent 也显式携带——后端按名单语境跑）。**approval 不上车**：它是
  // 后端持久化的会话级状态（chat.approval 改 / 新会话按 behavior 默认档
  // 初始化），请求级恒带会静默覆盖会话档且不广播。
  // atts = 随消息的附件（图片/文件，图片批次 B）：按引用进 opts，不复制 base64。
  // sendToSession：目标会话显式传入——缓冲区的自动发送可能由「当前会话」的
  // busy 翻转触发，但触发瞬间 currentId 与目标一致，显式传参不依赖这个巧合。
  // ---- 会话级模型（模型选择器的作用域 = 当前会话）----
  // 选中态取当前会话的 state.model（chat.history 的 model 键 / chat.modelChanged
  // 广播），**不是**全局 default 角色——后者是「新会话的默认模型」（设置页管）。
  // 没拿到（刚建会话/老后端）才回落全局设置里的值，与改动前的显示一致。
  const sessionModel = state.model || settings.model;
  const sessionEffort = state.effort || "medium";
  const pickSessionModel = useCallback((id: string) => {
    // 切模型走会话级方法（chat.model：落库 + 广播，只改这一条会话）。
    // 选中态不在这里乐观改：后端成功才广播 chat.modelChanged，归约层按它对齐。
    source.setSessionModel(id, currentIdRef.current).catch((e) => reportError(`切换模型失败: ${e instanceof Error ? e.message : String(e)}`));
  }, [source, reportError]);
  const pickSessionEffort = useCallback((effort: string) => {
    // 切推理强度走会话级方法（chat.effort：落库 + 广播，只改当前会话，绝不污染全局）。
    const fn = source.setSessionEffort;
    if (!fn) return;
    fn.call(source, effort, currentIdRef.current).catch((e) => reportError(`切换推理强度失败: ${e instanceof Error ? e.message : String(e)}`));
  }, [source, reportError]);
  const pickSessionApproval = useCallback((mode: import("./shared/types").ApprovalMode) => {
    source.setApproval(mode, currentIdRef.current).catch((e) => reportError(`切换权限档失败: ${e instanceof Error ? e.message : String(e)}`));
  }, [source, reportError]);

  const sendToSession = useCallback((sessionId: string, text: string, atts?: SendAttachments) => {
    // 按**目标 sessionId 自己**的模型、推理强度和 Agent 组装参数：
    // 即使队列在后台自动发送给非当前焦点会话，也绝不会串用当前浏览会话的设置。
    const targetState = sessionStatesRef.current[sessionId];
    const targetModel = targetState?.model || settings.model;
    const targetEffort = targetState?.effort || "medium";
    const current = providers.flatMap((p) => p.models).find((m) => m.id === targetModel);
    const opts: SendOptions = { agent: activeAgentFor(sessionId) };
    if (current && current.efforts.length > 0) opts.effort = targetEffort;
    if (atts?.images.length) opts.images = atts.images;
    if (atts?.files.length) opts.files = atts.files;
    if (sessionId) send(sessionId, text, opts);
  }, [providers, settings.model, send, activeAgentFor]);
  const sendWithOptions = useCallback((text: string, atts?: SendAttachments) => sendToSession(currentId, text, atts), [sendToSession, currentId]);
  // 取消当前会话的生成（Composer 的停止钮）：身份恒定（ref 读当前会话）——
  // inline 箭头每渲染换身份会把 Composer 的 memo 击穿（会话切换优化批 4）。
  const handleCancel = useCallback(() => {
    if (currentIdRef.current) source.cancel(currentIdRef.current);
  }, [source]);
  // busy/sending 时的入队去向（Composer 的 submit 路由）：同上，身份恒定。
  const handleQueueEnqueue = useCallback(
    (text: string, atts?: SendAttachments) => enqueueSend(currentIdRef.current, text, atts),
    [enqueueSend],
  );
  // 桥接（渲染期同步赋值——store 的订阅闭包经 ref 读到最新身份）
  autoSendBridgeRef.current = sendToSession;
  // 助手域队列的自动发送：按目标助手会话自己的模型/推理强度组装参数，与 AssistantPage.handleSend 对齐。
  assistantAutoSendBridgeRef.current = (sessionId, text, atts) => {
    const a = sourceAssistantRef.current.assistant;
    if (!a) return;
    const targetState = assistantStatesRef.current[sessionId];
    const targetModel = targetState?.model || settings.model;
    const current = providers.flatMap((p) => p.models).find((m) => m.id === targetModel);
    const opts: SendOptions = {
      ...(atts?.images.length ? { images: atts.images } : {}),
      ...(atts?.files.length ? { files: atts.files } : {}),
      ...(current && current.efforts.length > 0 ? { effort: targetState?.effort || "medium" } : {}),
    };
    a.send(sessionId, text, assistantSendOpts(opts));
  };

  // ---- 确认门/提问裁决流（use-confirm-flow）----
  const { handleConfirm, handleAnswer, handleChildConfirm, handleChildAnswer } = useConfirmFlow({
    source, resolve, reportError, currentId, sessionStatesRef,
  });

  // ---- 助手域子会话的确认裁决（方案 A）：项目模式的 astchild 临时视图与助手
  // 模式内的 AssistantWorkspace 消费**同一个** hook（use-assistant-confirm）——
  // 裁决恒走助手域口（assistant.confirm + resolveAssistant 两处定格）。绝不能让
  // astchild 视图走主域 use-confirm-flow 的 handleChildConfirm（chat.confirm 寻址
  // 助手域会话 = 串域实害：会话不在主域注册表里，tool.confirm 找不到它）。
  const assistantSource = source.assistant;
  const { childConfirmOf, childAnswerOf } = useAssistantConfirm({
    assistant: assistantSource,
    assistantStates,
    resolveAssistant,
    reportError,
  });

  // ---- 助手域的确认裁决（助手模式 P2）----
  // 已迁进 AssistantWorkspace（顶层模式容器）：助手 run_task 子会话的确认卡
  //（dispatch_id 归属反查父 + assistant.confirm 裁决 + 两处定格）在助手模式
  // 内部闭环——项目模式 App 不再持助手域回调。

  // ---- 手动压缩（use-compaction）----
  // reloadHistory：压缩成功后重拉历史（检查点卡落位 + 旧气泡出时间线 + 上下文环
  // 由历史应答的 context 再对齐一次——与 chat.compacted 事件自带的 context 双保险）。
  const reloadCurrentHistory = useCallback(
    (sessionId: string) => source.reloadHistory ? source.reloadHistory(sessionId) : Promise.resolve(),
    [source],
  );
  const { handleCompact, handleCompactClick, compacting } = useCompaction({ source, currentId, reportError, reloadHistory: reloadCurrentHistory });

  // ---- 对话完成系统通知（use-done-notify：主轮 done + 失焦 + 开关）----
  // 浏览器/demo 模式无壳桥 → hook 内静默跳过。
  useDoneNotify({ source });

  // ---- 用户气泡的编辑/撤回 + 草稿域（use-rewind）----
  const {
    attsDraft, draft, draftsRef, editDraft, injectDraft,
    handleDraftChange, onSendFailed, syncBlocks,
    handleRewind, handleEdit, handleCancelEdit, handleSend,
  } = useRewind({ source, currentId, currentIdRef, reportError, sendWithOptions });
  // Composer 的初始草稿（**ref 读取 + useMemo 钉身份**，2026-12 会话切换优化批 4）：
  // 记账在 ref 里（打字不触发渲染——见 use-rewind 的 draftsRef 注释），这里只在
  // currentId 变化时读一次（此刻 ref 里是全量记账，含刚切离会话的最后一次写入）。
  // 打字期间 App 因流式 delta 重渲染时引用不变 → Composer 的 memo 不被击穿；
  // prop 只在 Composer 挂载那一刻被 useState 初始化器消费，陈旧引用无害。
  const initialDraftMemo = useMemo(() => draftOf(draftsRef.current, currentId), [currentId, draftsRef]);
  // 发送失败的附件回滚（store 钩子 → 草稿域）：桥接（渲染期同步赋值——store 的
  // 订阅闭包经 ref 读到最新身份）
  onSendFailedBridgeRef.current = onSendFailed;
  // 最新时间线的引用（撤回要按锚点取原文）——保持与原实现相同的渲染期同步时机。
  // 用**逻辑时间线**（含正在流式的那一块）：撤回锚点恒是 user 块（在 blocks 里），
  // 但「最新时间线」的语义应当与用户看到的一致（流式块也在屏幕上）。
  syncBlocks(timeline);

  // ---- 发送缓冲区条目动作（use-send-queue）----
  const { queueNotice, handleQueueEdit, handleQueueDelete, handleQueueSend, currentQueue } = useSendQueue({
    sendQueues, currentId, removeQueuedSend, moveQueuedToFront, injectDraft, sendWithOptions,
    busy: state.busy, sending: state.sending, compacting: state.compacting,
  });


  // ---- vision 可用性感知（图片批次 B，尽力而为）----
  // 判定链见 shared/attachments.ts 的 visionBlockNotice（纯函数，测试直测同一份）：
  // 当前会话**实际**模型（state.model——chat.history 的 Model 字段，与后端
  // sendImages 的 ModelFor 同一条解析路径的产物）优先，拿不到回落全局设置的模型。
  const visionBlocked = useMemo(
    () => visionBlockNotice(state.model || settings.model, providers.flatMap((p) => p.models)),
    [state.model, settings.model, providers],
  );

  // ---- 右侧「轮次」大纲面板（use-turn-outline：分组 + 高亮 + 跳转目标）----
  // 大纲只消费已定型的 user/dispatch 块，绝不依赖每帧换引用的 timeline（含 state.streaming），
  // 消除 60fps 流式 delta 期间每帧重算轮次分组与 seqToUid。
  const { groups, dispatchCount, jumpedUid, activeUid, activeSeq, seqToUid, handleOutlineJump } = useTurnOutline({ blocks: state.blocks });

  // ---- 右侧「会话树」面板（use-session-tree：chat.tree + 纯导航）----
  //
  // 老后端没有 chat.tree → `tree === null` → 面板回落 TurnPanel（线性轮次视图，
  // 不报错、不空屏：AGENTS.md §5 坑 11「老后端 + 新前端不许炸」）。
  const sessionTree = useSessionTree({ source, sessionId: currentId });
  const treeTruncation = useMemo(() => truncationNote(sessionTree.tree), [sessionTree.tree]);

  /** dispatch id → 该子会话此刻是否在跑（2026-12 拍板：会话树面板的运行指示）。
   *
   *  数据源与既有 busy 完全同源：dispatchChild（store 维护的 dispatch id → 子会话
   *  id 映射）+ sessionStates[子会话].busy——不新增请求。记忆化按「映射键 + busy
   *  位」的签名：派发进行中 sessionStates 每帧换引用（流式 delta），但 busy 位
   *  不变的帧返回同一份对象（与 busyBySession 的签名纪律同款——不然每帧新建
   *  会击穿 SessionTreePanel 的 memo）。 */
  const dispatchBusySignature = useMemo(
    () => Object.entries(dispatchChild).map(([did, cid]) => `${did}:${sessionStates[cid]?.busy ? 1 : 0}`).join("|"),
    [dispatchChild, sessionStates],
  );
  const dispatchBusy = useMemo(
    () => {
      const out: Record<string, boolean> = {};
      for (const [did, cid] of Object.entries(dispatchChild)) {
        out[did] = sessionStates[cid]?.busy ?? false;
      }
      return out;
    },
    [dispatchChild, dispatchBusySignature], // eslint-disable-line react-hooks/exhaustive-deps
  );
  /** 树行 + 运行指示（markRunningRounds 的接线点）：给「这一轮有子任务在跑」
   *  的 user 行标 running——面板按它补 spinner。空 busy 表时纯函数恒返回原数组
   *  引用（不击穿面板 memo）。 */
  const treeRows = useMemo(
    () => markRunningRounds(sessionTree.rows, state.blocks, dispatchBusy),
    [sessionTree.rows, state.blocks, dispatchBusy],
  );

  /** 树行的单击：**纯前端滚动定位**（2026-12 用户拍板，不改 leaf、不切分支——
   *  点别的分支的行绝不能让时间线整个换掉）。跳转锚点只能落在 user 块上（只有
   *  它带 seq 的块有 data-uid）：树行是 user 节点，它的 userSeq 就是自己。
   *  seqToUid 查不到 = 该块不在当前时间线里（在别的分支上或还没加载）——无副作用，
   *  不报错（灰化样式与「在分支上」的 title 已说明它与当前对话无关）。 */
  const [revealSegment, setRevealSegment] = useState<SegmentRevealTarget | null>(null);
  const revealSegmentNonceRef = useRef(0);
  useEffect(() => { setRevealSegment(null); }, [currentId]);
  const handleJumpSegmentSeq = useCallback((startSeq: number, seq: number) => {
    revealSegmentNonceRef.current += 1;
    setRevealSegment({ startSeq, seq, nonce: revealSegmentNonceRef.current });
  }, []);

  const handleTreeJump = useCallback((row: TreeRow) => {
    if (!row.onPath) return;
    const uid = seqToUid.get(row.userSeq);
    if (uid === undefined) {
      // 在路径上却没有对应的块：可能是被窗口化渲染挡在外面/历史还没重载——只报
      // 一句实话（不编一个"跳了"）。
      reportError("这条消息还没加载到时间线里（可能正在切换会话）");
      return;
    }
    handleOutlineJump(uid);
  }, [seqToUid, handleOutlineJump, reportError]);

  const currentTitle = timeline.length === 0 ? "" : source.sessions().find((s: SessionMeta) => s.id === currentId)?.title ?? "任务";

  /** 子会话临时视图的标题：Agent 名 + 任务摘要（如 `researcher · 通读 internal/agent`）。
   *
   *  数据来自**父会话主时间线里那张 dispatch 块**（childTabTitle 纯函数按 sessionId
   *  命中）。父 = 子→父映射查到的（dispatchStart 的 owner_session_id / 历史回放
   *  各记了一份）；映射缺失时回落 currentId——视图刚打开、父历史还没回放的窗口期。
   *  反查必须用父的 blocks：传当前活跃会话的 blocks 的话，切到别的会话后反查失败，
   *  顶栏标题会回落成「子会话 <id 前 8 位>」（本批修掉的既有缺陷）。
   *  回放块的 agentName 是空串（展示名是 Agent 注册表的知识），所以按 agentId 回落——
   *  与 DispatchCard / TurnPanel 同款。找不到块时 childTabTitle 自己兜底
   *  「子会话 <id 前 8 位>」，**不许空白**。 */
  const childTabTitleOf = useCallback((sessionId: string) => {
    const parent = childParents[sessionId] ?? currentId;
    const parentState = sessionStates[parent] ?? state;
    return childTabTitle(timelineOf(parentState), sessionId, (agentId) => agents.find((a) => a.id === agentId)?.name ?? "");
  }, [childParents, currentId, sessionStates, state, agents]);
  // 助手子会话（astchild 临时视图）的标题：与主域子会话同一份 childTabTitle 纯
  // 函数，父会话反查 childParents + assistantStates（映射缺失时兜底空时间线——
  // 不许 undefined 进 timelineOf 抛 TypeError = 白屏）。
  const astChildTitleOf = useCallback((sessionId: string) => {
    const parent = childParents[sessionId];
    const parentState = assistantStates[parent ?? ""] ?? { blocks: [], streaming: null };
    return childTabTitle(timelineOf(parentState), sessionId);
  }, [childParents, assistantStates]);

  // 顶栏标题与临时视图页头身份走**同一个**函数：各算一次早晚分叉。
  // 子会话标题加「子会话 · 」前缀（用户报「子会话和主会话表明的不明显」）：临时视图
  // 有自己的页头与「返回主会话」按钮，而**顶栏只有一行文字**，所以在这里补一个文字前缀。
  // 标题正文仍来自同一个 childTabTitleOf（不各算一次）。
  const activeAstChildId = astChildSession(view);
  const viewTitle = activeAstChildId !== null
    ? `助手任务 · ${astChildTitleOf(activeAstChildId)}`
    : activeChildId !== null
      ? `子会话 · ${childTabTitleOf(activeChildId)}`
      : view === "agents" ? "Agent 名单" : view === "catalog" ? "拓展" : view === "git" ? "Git 管理" : view === "remote" ? "远程访问" : currentTitle;

  // TabBar 侧主会话标签的「视图态」信息：临时视图活跃时给父会话标签追加
  // 「↳ 子标题」与描边角标（sessionTabAction 让点击 = 返回主会话）。标题与
  // viewTitle 同源（childTabTitleOf），映射缺失时 parentTabChildView 回落信任
  // currentId（视图刚打开、父历史还没回放的窗口期，见 workspace-tabs.ts）。
  const childView = useMemo(
    () => parentTabChildView(view, currentId, (id) => childParents[id], childTabTitleOf),
    [view, currentId, childParents, childTabTitleOf],
  );

  // 壳环境（Electron）= 真实窗口；浏览器 = 保留模拟壳（窗口模拟一层的差异，
  // 内部布局完全一致——同组件，不再两份 JSX）
  const isShell = typeof navigator !== "undefined" && navigator.userAgent.includes("Electron");
  // 操作提示条：请求级失败的一次性提示。渲染收敛进 OpNotice 组件（P0-2 助手域
  // 错误可见——助手模式挂同一份组件，双模式共享层，两处不各写一份标记）。
  const errorNotice = state.operationError && (
    <OpNotice message={state.operationError} onClose={clearError} />
  );

  // 压缩进行中状态条（/compact 斜杠命令与弹层按钮共用同一条链路——入口在哪触发
  // 都能看到）。与 errorNotice 同层同形态，走中性色：它不是失败，是「正在做」。
  // 完成后由 compacting 复位摘除（检查点卡由 chat.compacted 事件 + 历史重拉接管呈现）。
  // 两处反馈态合并（2026-12 阻塞发送）：本地发起态（useCompaction——发起方即时
  // 反馈，超时兜底语义）与归约态（chat.compacting 事件——其它客户端/刷新后的
  // 感知通道）取或；本地发起时归约事件也会到达，两态同值不打架，归约态兜底。
  const compactingNotice = (compacting || state.compacting) && view === "chat" && (
    <div className="op-notice compacting" role="status">
      <span className="mset-spinner" aria-hidden />
      <span className="op-notice-text">正在压缩历史…（要等一次摘要调用，大会话可能要几十秒）</span>
    </div>
  );

  // 选择器打开信号（A2 斜杠命令 /model /effort /approval /jobs）：数值递增
  // 触发对应 picker 打开（命令面板没有这些控件的 DOM 引用，经 prop 信号驱动
  // 是最低侵入的通路——ModelPicker/PermPicker/JobsBadge 各自监听信号变化）。
  const [pickerSignals, setPickerSignals] = useState({ model: 0, effort: 0, approval: 0, jobs: 0 });
  const bumpSignal = useCallback((k: keyof typeof pickerSignals) => {
    setPickerSignals((cur) => ({ ...cur, [k]: cur[k] + 1 }));
  }, []);
  // /help 的一次性清单条（复用 OpNotice 形态——与 operationError 同层）：
  // 命令清单是纯展示，不需要独立弹层；点关闭即摘。
  const [helpText, setHelpText] = useState("");
  useEffect(() => { setHelpText(""); }, [currentId]);
  useEffect(() => {
    if (!helpText) return;
    const t = setTimeout(() => setHelpText(""), 12000);
    return () => clearTimeout(t);
  }, [helpText]);

  // ---- 假忙自愈口（2026-12 主域补「假忙解锁」入口，修复批三 A）----
  // 与助手域共用同一份覆盖链（use-busy-stuck-unlock）：本地 busy 超 10 分钟 →
  // sessionBusy 只读快照确认（后端事实源，绝不盲改）→ 确认空闲才 overrideBusy
  //（busyOverride 本地事件翻位，不发取消；后端真在跑则后续事件照常覆盖）。
  // 只作用于**当前在看**的会话（用户盯着谁就给谁出路——与 busy-row 的可见性
  // 一致）；回调经 ref 进 hook（App 内联箭头身份不稳，hook 内部用 ref 承接）。
  const sessionBusyRef = useRef(source.sessionBusy?.bind(source));
  sessionBusyRef.current = source.sessionBusy?.bind(source);
  const { stuck: stuckBusy, forceUnlock: handleForceUnlock } = useBusyStuckUnlock({
    sessionId: currentId,
    busy: state.busy,
    busySince: state.busySince,
    snapshot: (sid) => {
      const fn = sessionBusyRef.current;
      // 能力缺席（旧桩）：resolve true =「真在跑」→ 不覆盖（宁假忙不盲改）。
      return fn ? fn(sid) : Promise.resolve(true);
    },
    override: (sid) => source.overrideBusy?.(sid),
    notify: setHelpText,
  });

  // /help 清单条（A2）：复用 op-notice 形态走中性色——纯展示清单不是错误。
  const helpNotice = helpText && view === "chat" && (
    <div className="op-notice slash-help" role="status">
      <span className="op-notice-text">
        {helpText.split("\n").map((line, i) => (<span key={i} className="slash-help-line">{line}</span>))}
      </span>
      <Button className="op-notice-close" onClick={() => setHelpText("")}>关闭</Button>
    </div>
  );

  // 开启新对话段（/clear）：在当前会话内清空模型上下文，历史折叠在右侧会话树
  const handleClearContext = useCallback((handoff?: string) => {
    const sid = currentIdRef.current;
    if (!sid || !source.clearContext) return;
    void source.clearContext(sid, handoff).catch((e) => {
      reportError(`开启新对话段失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [source, reportError]);

  const handleClearContextClick = useCallback(() => { handleClearContext(); }, [handleClearContext]);

  const resolveSessionEffort = useCallback((sid: string) => {
    const targetState = sessionStatesRef.current[sid];
    const targetModel = targetState?.model || settings.model;
    const current = providers.flatMap((p) => p.models).find((m) => m.id === targetModel);
    return current && current.efforts.length > 0 ? (targetState?.effort || "medium") : undefined;
  }, [providers, settings.model]);

  const handleGoalAction = useCallback((action: "status" | "pause" | "resume" | "complete" | "clear") => {
    const sid = currentIdRef.current;
    if (!sid || !source.goal) return;
    const effort = action === "resume" ? resolveSessionEffort(sid) : undefined;
    void source.goal(sid, action, undefined, effort).catch((e) => {
      reportError(`目标操作失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [source, reportError, resolveSessionEffort]);

  const handleGoalCommand = useCallback((raw?: string) => {
    const sid = currentIdRef.current;
    if (!sid || !source.goal) return;
    const trimmed = (raw ?? "").trim();
    if (!trimmed) {
      setHelpText("用法：/goal <长任务目标描述>，或 /goal pause | resume | complete | clear");
      return;
    }
    if (trimmed === "pause" || trimmed === "resume" || trimmed === "complete" || trimmed === "clear") {
      handleGoalAction(trimmed);
      return;
    }
    void source.goal(sid, "start", trimmed, resolveSessionEffort(sid)).catch((e) => {
      reportError(`开启长任务目标失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [source, reportError, handleGoalAction, resolveSessionEffort]);

  // 斜杠命令集（命令面板）：页面导航 + 选择器聚焦（A2 补齐）。
  const slashCommands: SlashCommand[] = useMemo(() => [
    { name: "goal", desc: "开启或控制长任务目标（如 /goal 目标描述）", acceptsArgs: true, run: (args?: string) => handleGoalCommand(args) },
    { name: "clear", desc: "开启新对话段（清空上下文，可选附一句交接）", acceptsArgs: true, run: (args?: string) => handleClearContext(args) },
    { name: "new", desc: "开始新对话", run: () => { void source.newSession(filter); backToChat(); } },
    { name: "compact", desc: "压缩早期历史（腾出上下文）", run: () => { void handleCompact(); } },
    { name: "model", desc: "选择本会话的模型（会话级）", run: () => bumpSignal("model") },
    { name: "effort", desc: "调本会话推理强度（会话级）", run: () => bumpSignal("effort") },
    { name: "approval", desc: "改本会话权限档（会话级）", run: () => bumpSignal("approval") },
    { name: "jobs", desc: "打开后台任务面板", run: () => bumpSignal("jobs") },
    { name: "agents", desc: "打开 Agent 名单与组装", run: openAgents },
    { name: "catalog", desc: "打开拓展（工具/技能/模板/MCP）", run: openCatalog },
    { name: "settings", desc: "打开设置", run: () => setSettingsOpen(true) },
    { name: "help", desc: "列出全部命令", run: () => setHelpText(SLASH_HELP_TEXT) },
  ], [source, filter, openAgents, openCatalog, handleCompact, handleClearContext, handleGoalCommand, bumpSignal]);

  const renderView = (activeView: WorkspaceView): ReactNode => {
    if (activeView === "chat") {
      // 左聊天列 + 右大纲栏。分栏而不是把面板浮在时间线上：面板要独立滚动，
      // 且不许把聊天列挤成 0 宽（聊天列 flex:1，面板固定宽度——见 panels.css）。
      return (
        <div className="chat-split">
          <div className="chat-main">
            {errorNotice}
            {helpNotice}
            <GoalBanner goal={state.goal} busy={state.busy} onAction={handleGoalAction} />
            {compactingNotice}
            <div className="thread-scroll" data-switching={switching ? "true" : undefined}>
              <Thread state={state} source={source} onConfirm={handleConfirm} onAnswer={handleAnswer} onSuggestion={handleSend} projectName={filterProjectName} onEdit={handleEdit} onRewind={handleRewind} onOpenChild={openChildView} revealUid={jumpedUid} revealSegment={revealSegment} onRetryLoad={handleRetryLoad} />
            </div>
            {/* key=sessionId：切会话重挂载——输入框/附件区从该会话的草稿记账还原
                （initialDraft），B 的输入框是 B 自己的（没有就是空）。不重挂的话
                Composer 内部 state 跨会话存活，草稿隔离无从谈起。 */}
            <Composer
              key={currentId}
              busy={state.busy}
              sending={state.sending}
              compacting={compacting || state.compacting}
              todos={state.todos}
              context={state.context}
              stats={state.stats}
              onSend={handleSend}
              onCancel={handleCancel}
              stuckBusy={stuckBusy}
              onForceUnlock={handleForceUnlock}
              onCompact={handleCompactClick}
              onClearContext={handleClearContextClick}
              commands={slashCommands}
              // draft 带 sid：守卫在消费时刻——切会话重挂载后陈旧注入 sid 失配，
              // 不会泄进新会话的输入框（React effect 子先于父，仅靠清除 effect 不够）。
              draft={draft && draft.sid === currentId ? draft : null}
              editing={editDraft !== null && editDraft.sid === currentId}
              onCancelEdit={handleCancelEdit}
              queue={currentQueue}
              queueNotice={queueNotice}
              onQueue={handleQueueEnqueue}
              onQueueEdit={handleQueueEdit}
              onQueueDelete={handleQueueDelete}
              onQueueSend={handleQueueSend}
              attsDraft={attsDraft}
              // 初始草稿按会话切换读一次记账（**ref 读取**——记账变化不触发渲染，
              // 见 use-rewind 的 draftsRef 注释；useMemo 钉住引用身份：打字期间
              // App 因其它原因重渲染时，Composer 的 memo 不会被这个 prop 击穿——
              // 它只在挂载那一刻被 useState 初始化器消费，运行中的变化走注入态）。
              initialDraft={initialDraftMemo}
              onDraftChange={handleDraftChange}
              visionBlocked={visionBlocked}
              model={sessionModel}
              onPickModel={pickSessionModel}
              effort={sessionEffort}
              onPickEffort={pickSessionEffort}
              approval={state.approval}
              onPickApproval={pickSessionApproval}
              modelSignal={pickerSignals.model}
              effortSignal={pickerSignals.effort}
              approvalSignal={pickerSignals.approval}
            />
          </div>
          {outlineOpen && (
            <aside className="outline-aside" data-open="true" data-tree={sessionTree.tree !== null ? "true" : "false"}>
              <div className="outline-head">
                <div className="turn-head-text">
                  <span className="outline-title">{sessionTree.tree !== null ? "会话树" : "轮次"}</span>
                  {sessionTree.tree === null && groups.length > 0 && (
                    <span className="turn-count">
                      共 {groups.length} 轮 · {dispatchCount} 次派发
                    </span>
                  )}
                </div>
                <Button
                  className="outline-toggle"
                  aria-expanded={true}
                  aria-label="收起会话树"
                  title="收起会话树"
                  onClick={toggleOutline}
                >
                  <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
                    <path d="M18 6 6 18M6 6l12 12" />
                  </svg>
                </Button>
              </div>
              {sessionTree.tree !== null && (
                <SessionTreePanel
                  rows={treeRows}
                  segments={sessionTree.segments}
                  sessionId={currentId}
                  fulltext={source.fulltext}
                  activeSeq={activeSeq}
                  onJump={handleTreeJump}
                  onJumpSegmentSeq={handleJumpSegmentSeq}
                  onLoadAll={() => { void sessionTree.refresh({ loadAll: true }); }}
                  loadedAll={sessionTree.loadedAll}
                  truncation={treeTruncation}
                  loading={sessionTree.loading}
                  error={sessionTree.error}
                />
              )}
              {sessionTree.tree === null && (
                <TurnPanel groups={groups} activeUid={activeUid} onJump={handleOutlineJump} />
              )}
            </aside>
          )}
        </div>
      );
    }
    if (activeView === "agents") return <AgentsPage />;
    if (activeView === "catalog") return <CatalogPage />;
    if (activeView === "git") {
      return (
        <GitWorkbenchPage
          key={gitProjectId}
          source={source}
          projects={projects}
          projectId={gitProjectId}
          onProjectChange={setGitProjectId}
          onOpenSession={focusSession}
        />
      );
    }
    if (activeView === "remote") {
      return (
        <RemoteAccessPage
          sakuraBridge={sakuraBridge}
          tailscaleBridge={tailscaleBridge}
          remoteControlBridge={remoteControlBridge}
          source={source}
          connected={wsConnected}
          preferredTab={remoteTabSignal > 0 ? "control" : undefined}
          tabSignal={remoteTabSignal}
        />
      );
    }
    // 剩下的只可能是子会话**临时视图**（键 child:<sessionId>，不进标签栏——
    // focusChildView 只切 active）：渲染子会话自己的完整时间线。
    // key=childId：不同子会话各自一份实例（切走再回来不串历史；返回后视图卸载，
    // store 里的子会话 state 与实时流缓存不受影响，重新打开由 ChildSessionPage 重新装载）。
    // 主域子会话的裁决走 use-confirm-flow 的主域口（chat.confirm——父会话代理确认门）。
    // **助手 run_task 的子会话走 astchild 分支**（键 astchild:<sessionId>，方案 A）：
    // 裁决走助手域口（useAssistantConfirm），state 源 = assistantStates——绝不能让
    // 助手域子会话落到主域 ChildSessionPage 的确认链上（chat.confirm 串域实害）。
    const astId = astChildSession(activeView);
    if (astId !== null) {
      return (
        <div className="assistant-ws-main ast-child-view">
          <div className="assistant-ws-child-head">
            <Button
              className="assistant-ws-back"
              onClick={backToChat}
              title="返回主会话"
            >
              ← 返回
            </Button>
            <span className="assistant-ws-child-title">{astChildTitleOf(astId)}</span>
          </div>
          <AssistantChildPage
            key={astId}
            source={source}
            sessionId={astId}
            state={assistantStates[astId]}
            onConfirm={childConfirmOf(astId)}
            onAnswer={childAnswerOf(astId)}
            // 排队条（2026-12 遮挡修复）：助手会话的队列键 = 子会话 id，
            // 队列数据/动作从 App 直取 store（AssistantChildPage/ChildSessionPage
            // 都不直连 store——props 透传纪律）。编辑动作缺席 = 不渲染该按钮
            //（SendQueueBar 的契约）。
            astChildQueue={sendQueues[astId] ?? []}
            onAstChildQueueDelete={(qid) => removeQueuedSend(astId, qid)}
          />
        </div>
      );
    }
    const childId = childTabSession(activeView);
    if (childId === null) return null; // 坏键（不该出现）：不渲染，也不炸
    return (
      <ChildSessionPage
        key={childId}
        sessionId={childId}
        source={source}
        state={sessionStates[childId]}
        onConfirm={(id, allow) => handleChildConfirm(childId, id, allow)}
        onAnswer={(id, text) => handleChildAnswer(childId, id, text)}
        onBack={backToChat}
      />
    );
  };

  const app = (
    <div className="app">
      <Topbar
        taskTitle={viewTitle}
        source={source}
        connected={wsConnected}
        mode={appMode}
        onModeChange={handleModeChange}
        jobsSignal={pickerSignals.jobs}
        outlineOpen={outlineOpen}
        outlineCount={sessionTree.tree !== null ? treeRows.length : groups.length}
        onToggleOutline={appMode === "project" && view === "chat" ? toggleOutline : undefined}
        onOpenRemoteControl={openRemoteControl}
      />
      {/* 模式分支保活（2026-12 卸载竞态防御）：两分支**都常驻渲染**，显隐用
          hidden（CSS display:none——workspace-view-panel 同款机制）。背景：
          条件卸载 AssistantWorkspace 会拆掉其内部全部订阅/状态（AssistantPage
          的 key 防重闸门、AssistantInput 的输入法合成守卫、子会话视图），且
          「切回项目模式生成停掉」一类卸载竞态无法静态定位——保活后模式切换
          变成纯显示切换，整类竞态消失。轻量代价可接受：隐藏时 refreshList
          等订阅照常跑（都是轻量列表调用）。结构形态 = workspace-view-panel
          的先例延伸：*.app 是 grid（rows: 44px auto 1fr），两个分支的顶层元素
          都是它的网格项（assistant-ws 占 row3 两列；project 侧三件套各自定位）——
          包裹层用 display:contents 让子元素保持网格项身份（布局零改动），
          隐藏时由 .app-mode-branch[hidden] 整体 display:none。也解决
          takeAssistantChildPref 的「挂载时消费一次性偏好」语义被保活改变的问题
          ——下方 modeRef 副作用在模式切换时把 pref 落进 state。 */}
      <div
        className="app-mode-branch"
        hidden={appMode !== "assistant"}
        style={{ display: appMode !== "assistant" ? undefined : "contents" }}
      >
        <AssistantWorkspace
          source={source}
          assistantStates={assistantStates}
          resolveAssistant={resolveAssistant}
          childParents={childParents}
          reportError={reportError}
          operationError={state.operationError}
          clearError={clearError}
          onOpenSettings={openSettings}
          mode={appMode}
          retainAssistant={retainAssistant}
          sendQueues={sendQueues}
          enqueueSend={enqueueSend}
          removeQueuedSend={removeQueuedSend}
          moveQueuedToFront={moveQueuedToFront}
        />
      </div>
      <div className="app-mode-branch" hidden={appMode !== "project"} style={{ display: "contents" }}>
        <TabBar
          source={source}
          currentId={currentId}
          busyBySession={busyBySessionMerged}
          onNewChat={() => { void source.newSession(filter); backToChat(); }}
          onFocusSession={focusSession}
          workspaceTabs={workspaceState.tabs}
          activeWorkspaceView={view}
          childView={childView}
          onFocusChat={backToChat}
          onFocusWorkspaceTab={openWorkspaceTab}
          onCloseWorkspaceTab={closeWorkspace}
        />
        <Sidebar
          source={source}
          currentId={currentId}
          busyBySession={busyBySessionMerged}
          filter={filter}
          setFilter={setFilter}
          onOpenProject={openProject}
          onOpenSettings={openSettings}
          agentsActive={view === "agents"}
          onOpenAgents={openAgents}
          onOpenChat={backToChat}
          catalogActive={view === "catalog"}
          onOpenCatalog={openCatalog}
          gitActive={view === "git"}
          onOpenGit={openGit}
          remoteActive={view === "remote"}
          onOpenRemote={openRemote}
          onOpenAssistantChild={openAssistantChild}
        />
        <Suspense fallback={null}>
          <WorkspaceViewPanels
            activeView={view}
            openTabs={workspaceState.tabs}
            renderView={renderView}
          />
        </Suspense>
      </div>
      {settingsOpen && (
        <Suspense fallback={null}>
          <SettingsPanel open={settingsOpen} onClose={() => setSettingsOpen(false)} source={source} operationErrors={operationErrors} />
        </Suspense>
      )}
    </div>
  );

  if (isShell) return app;
  return (
    // 浏览器模式：应用窗口模拟（1440×900 自适应），外层暗底
    <div className="window-stage">
      <div className="app-window">{app}</div>
    </div>
  );
}

function WorkspaceViewPanels({
  activeView,
  openTabs,
  renderView,
}: {
  activeView: WorkspaceView;
  openTabs: WorkspaceTab[];
  renderView: (view: WorkspaceView) => ReactNode;
}) {
  const [displayedView, setDisplayedView] = useState<WorkspaceView>(activeView);
  const panels = useRef(new Map<WorkspaceView, HTMLDivElement>());
  const firstDisplay = useRef(true);

  useLayoutEffect(() => {
    if (displayedView === activeView) return;
    const outgoing = panels.current.get(displayedView);
    if (!outgoing || !motionAllowed()) {
      setDisplayedView(activeView);
      return;
    }
    const context = gsap.context(() => {
      gsap.to(outgoing, {
        opacity: 0,
        y: -5,
        duration: 0.14,
        ease: "power1.in",
        onComplete: () => setDisplayedView(activeView),
      });
    }, outgoing);
    return () => { context.revert(); };
  }, [activeView, displayedView]);

  useLayoutEffect(() => {
    if (firstDisplay.current) {
      firstDisplay.current = false;
      return;
    }
    const incoming = panels.current.get(displayedView);
    if (!incoming || !motionAllowed()) return;
    const context = gsap.context(() => {
      gsap.fromTo(incoming, { opacity: 0, y: 5 }, {
        opacity: 1,
        y: 0,
        duration: 0.18,
        ease: "power2.out",
        clearProps: "transform,opacity",
      });
    }, incoming);
    return () => { context.revert(); };
  }, [displayedView]);

  const renderedViews: WorkspaceView[] = ["chat", ...openTabs];
  if (displayedView !== "chat" && !renderedViews.includes(displayedView)) renderedViews.push(displayedView);

  // 冻结渲染：隐藏面板复用**上一次渲染的同一元素对象**——React 对引用相同的
  // 元素直接跳过整棵子树的协调。没有这层，每个聊天流式 delta 都会把所有
  // 已打开页面（Agents/拓展/Git/远程访问/子会话临时视图）重渲染一遍——「标签页多了
  // 切换就卡」的主因。重新激活时照常渲染新内容（组件状态不丢：同类型同
  // key，只是重渲染）。
  const frozen = useRef(new Map<WorkspaceView, ReactNode>());

  return (
    <main className="main">
      {renderedViews.map((view) => {
        const isActive = displayedView === view;
        // 活动页每次渲染新内容；从未渲染过的页（标签刚开还没轮到显示）也要
        // 先渲染一次，否则挂着空壳。
        if (isActive || !frozen.current.has(view)) {
          frozen.current.set(view, renderView(view));
        }
        return (
          <div
            key={view}
            ref={(element) => {
              if (element) panels.current.set(view, element);
              else {
                panels.current.delete(view);
                frozen.current.delete(view); // 页面关闭：连缓存一起清
              }
            }}
            className={"workspace-view-panel" + (view === "chat" ? " workspace-chat-panel" : "")}
            data-workspace-view={view}
            hidden={displayedView !== view}
          >
            {frozen.current.get(view) ?? null}
          </div>
        );
      })}
    </main>
  );
}
