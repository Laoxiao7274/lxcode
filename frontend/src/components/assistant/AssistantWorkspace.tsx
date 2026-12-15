// 助手模式顶层容器（助手模式 P2）：助手域的独立工作区——会话列表 + 时间线。
//
// 与项目模式的分工（AppMode = "project" | "assistant"，shared/app-mode.ts）：
// 项目模式的 Sidebar/TabBar/主时间线由 App 渲染；切到助手模式时整块让位给
// 本组件——它自己持 workspaceState（与主域同构：会话列表视图 + 子会话临时
// 视图）、自己拉 assistant.list、自己的子会话域判定（App.tsx 的连带迁移三组
// 在这里安家）。两个模式各持状态，互不覆盖。
//
// 数据源：source.assistant（AssistantSource 域能力口）。缺省时显示说明——
// 不炸（与 AssistantPage 的旧约定一致）。
//
// 子会话视图（run_task 派发卡点进）：键 child:<sessionId> 的临时视图，判定、
// 装载（assistant.childHistory）、取消、裁决（assistant.confirm 按 dispatch_id
// 反查父——原 App.tsx 的 resolveAssistantChildOwner 组迁移至此）全部在助手域内。
//
// 拓展页内嵌视图（2026-12 用户拍板）：侧栏「拓展」在助手模式内开二级视图
// （secondaryView = "catalog"）挂 CatalogPage，返回按钮回对话视图。
// 助手配置独立成页（2026-12 用户拍板）：侧栏「助手配置」不再借道 CatalogPage
// 的 assistant 页签——secondaryView = "assistant-config" 直接渲染独立页面壳
// （返回头 + AssistantConfigTab 自包含组件）。两个二级视图互斥语义由单 state
// 的枚举取值天然保证（点会话行/新对话/派发卡清一切二级视图）。
//
// **保活常驻（2026-12 卸载竞态防御）**：本组件不再随模式切换卸载——App.tsx
// 的两个模式分支都常驻渲染，显隐由 CSS display:none 承担（workspace-view-panel
// 的冻结保活先例）。切走/切回是纯显示切换，内部订阅（refreshList、
// session.changed、use-done-notify 的 hasFocus 判定）与全部组件状态（含时间线
// 流式渲染的中间态）跨模式存活——「切模式后生成停掉」一类卸载竞态整类消灭。
import { lazy, memo, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { AgentSource, SessionMeta } from "../../shared/types";
import type { UIState } from "../../shared/store";
import type { AppMode } from "../../shared/app-mode";
import { useDismissal } from "../../shared/popover";
import { childTabSession, type WorkspaceView } from "../../shared/workspace-tabs";
import {
  SESSION_TAB_LIMIT,
  appendSessionTab,
  closeOtherSessionTabs,
  pruneSessionTabs,
  seedSessionTabs,
  sessionTabFallback,
  visibleSessionTabs,
} from "../../shared/session-tabs";
import { readLastAssistantSession, writeLastAssistantSession } from "../../shared/app-mode";
import { restoreTabStrip, writeTabClosed, writeTabOrder } from "../../shared/tab-strip";
import { useAssistantConfirm } from "../../app-hooks/use-assistant-confirm";
import { takeAssistantChildPref } from "./assistant-child-pref";
import { AssistantChildPage } from "./AssistantChildPage";
import { AssistantPage } from "./AssistantPage";
import { AssistantTabStrip, type AssistantTabItem as AssistantTabStripItem } from "./AssistantTabStrip";
const CatalogPage = lazy(() => import("../catalog/CatalogPage").then((m) => ({ default: m.CatalogPage })));
import { AssistantConfigTab } from "../catalog/AssistantConfigTab";
import { setCatalogTabPref } from "../catalog/catalog-tab-pref";
import { AssistantSessionList } from "./AssistantSessionList";
import { Button } from "../form";
import { OpNotice } from "../op-notice";
import { childTabTitle } from "../../shared/workspace-tabs";
import { timelineOf } from "../../shared/blocks";
/** 助手模式的工作区视图：会话列表（恒在）+ 当前会话时间线 + 子会话临时视图。 */
export type AssistantWorkspaceView = WorkspaceView;

type AssistantNavEntry =
  | { kind: "list" }
  | { kind: "session"; id: string }
  | { kind: "child"; id: string; sessionId: string }
  | { kind: "secondary"; view: "catalog" | "assistant-config"; sessionId: string };

const ASSISTANT_NAV_LIMIT = 50;

function makeAssistantNavEntry(
  sessionId: string,
  childViewId: string | null,
  secondaryView: "catalog" | "assistant-config" | null,
): AssistantNavEntry {
  if (secondaryView !== null) return { kind: "secondary", view: secondaryView, sessionId };
  if (childViewId !== null) return { kind: "child", id: childViewId, sessionId };
  if (sessionId) return { kind: "session", id: sessionId };
  return { kind: "list" };
}

function sameAssistantNavEntry(a: AssistantNavEntry, b: AssistantNavEntry): boolean {
  if (a.kind !== b.kind) return false;
  if (a.kind === "list" && b.kind === "list") return true;
  if (a.kind === "session" && b.kind === "session") return a.id === b.id;
  if (a.kind === "child" && b.kind === "child") return a.id === b.id && a.sessionId === b.sessionId;
  if (a.kind === "secondary" && b.kind === "secondary") return a.view === b.view && a.sessionId === b.sessionId;
  return false;
}

export const AssistantWorkspace = memo(function AssistantWorkspace({
  source,
  assistantStates,
  resolveAssistant,
  childParents,
  reportError,
  operationError,
  clearError,
  onOpenSettings,
  mode,
  retainAssistant,
  sendQueues,
  enqueueSend,
  removeQueuedSend,
  moveQueuedToFront,
}: {
  source: AgentSource;
  /** 助手域 states（store 双投——assistant.* 事件的归约目标）。 */
  assistantStates: Record<string, UIState>;
  /** 助手域的两处定格（store.resolveAssistant——确认卡裁决的本地定格）。 */
  resolveAssistant: (sessionId: string, id: string, outcome: "allow" | "deny", answer?: string) => void;
  /** 子会话 id → 父会话 id（dispatch 块反查——临时视图标题与父判定）。 */
  childParents: Record<string, string>;
  reportError: (message: string) => void;
  /** 操作错误条的双模式共享（P0-2）：状态与关闭口都由 App 持有（store 的
   *  operationError / clearError 经 props 注入——两域同一条错误通道，不各写一份）。 */
  operationError?: string | null;
  clearError?: () => void;
  /** 侧栏底部设置行（主域 Sidebar 同款入口——SettingsPanel 由 App 持有）。 */
  onOpenSettings: () => void;
  /** 顶层模式（App 的 appMode 直传）：本组件保活常驻、不随模式卸载，侧键探针
   *  的注册/注销不能以挂载为准——以「助手模式可见」为准（mode === "assistant"）。 */
  mode: AppMode;
  /** S3 保留集合的挂载层入口：把 mountedIds（常驻挂载的会话页）+ 子会话临时
   *  视图喂进 store 的豁免表——这些会话的 states 不参与淘汰（淘汰 = 正看着的
   *  时间线变空白，AssistantPage 的 boot 闸门不会重跑）。App 传入（useAgent 的
   *  retainSessions 部分应用——身份稳定）。 */
  retainAssistant?: (ids: string[]) => void;
  /** ---- 发送缓冲区（2026-12 助手域接入——App 从 store 透传给 AssistantPage）----
   *  可缺席：未传 = 助手域不接队列（AssistantPage 保持旧语义）。 */
  sendQueues?: Record<string, import("../../shared/send-queue").SendQueueItem[]>;
  enqueueSend?: (sessionId: string, text: string, atts?: { images?: import("../../shared/types").ChatSendImage[]; files?: import("../../shared/types").ChatSendFile[] }) => void;
  removeQueuedSend?: (sessionId: string, id: string) => void;
  moveQueuedToFront?: (sessionId: string, id: string) => void;
}) {
  const assistant = source.assistant;
  /** 当前助手会话 id（"" 起始 = 中性态「未选择」；进入助手模式恢复上次会话
   *  记忆——lastAssistantSession，app-mode.ts 的 localStorage 记忆层）。
   *  方案 B（2026-12 多标签）：它同时是**活跃标签**——lastAssistantSession 的
   *  语义自动升级为「活跃标签记忆」（启动恢复 = 开单标签）。 */
  const [sessionId, setSessionId] = useState(() => readLastAssistantSession());
  /** 记忆的最新 sessionId（handleNewSession 读它取「新建前的活跃会话」——闭包
   *  里的 sessionId 在 setState 之后不可靠，ref 每渲染对齐是本仓库的既有惯例）。 */
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;
  // ---- 会话标签条（方案 B）----
  // order = 标签打开顺序（新标签追加在右，容量满丢最老——session-tabs 纯函数）；
  // closed = 用户关掉的标签（纯 UI 态：会话本体留在侧栏，可从侧栏再开）。
  // **持久化**（2026-12 两域一致）：恢复走 restoreTabStrip（与真实会话列表取
  // 交集——归档/删除的不复活）；无记忆才 seed。活跃会话以 lastAssistantSession
  // 为准（sessionId-state 已恢复，append effect 会把它补进最右）。
  const [tabOrder, setTabOrder] = useState<string[]>([]);
  const [tabClosed, setTabClosed] = useState<Set<string>>(new Set());
  const tabSeededRef = useRef(false);
  // handleCloseTab 读最新值用（useCallback 不进依赖——回调身份稳定）。
  const tabOrderRef = useRef(tabOrder);
  tabOrderRef.current = tabOrder;
  const tabClosedRef = useRef(tabClosed);
  tabClosedRef.current = tabClosed;
  /** 常驻挂载的会话页集合（点开过才挂—— AssistantPage 实例 key=sessionId，
   *  boot 只跑一次；隐藏标签 display:none + 冻结渲染，流式 delta 不逐帧重渲染
   *  所有标签）。frozenRef 复用 App WorkspaceViewPanels 的先例：隐藏页缓存上一次
   *  渲染的元素对象，React 对同引用元素跳过整棵子树协调。 */
  const [mountedIds, setMountedIds] = useState<string[]>([]);
  const frozenRef = useRef(new Map<string, ReactNode>());
  /** 记账：本工作区见过的助手会话 id（子会话域判定的依据——与 App 旧
   *  assistantIdsRef 同语义，只是收进助手模式内部）。 */
  const knownIdsRef = useRef<Set<string>>(new Set());
  /** 会话列表（assistant.list；enter 时与 session.changed 刷新）。 */
  const [sessionList, setSessionList] = useState<SessionMeta[]>([]);
  /** 列表加载失败（可见、可重试——不静默降级成空列表）。 */
  const [listError, setListError] = useState("");
  /** 侧栏搜索框（按标题过滤助手会话——主域 Sidebar 的 search-box 同款交互）。 */
  const [query, setQuery] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);

  // 子会话临时视图（与主域 focusChildView 同语义：只切 active，不进列表）。
  // **外部注入（2026-12「来自助手」跳转）**：项目模式侧栏点了任务行 → App 切
  // 助手模式 → 本组件挂载，useState 初始化器 take 一次性偏好——直接落在该任务
  // 的子会话视图（历史由 AssistantChildPage → assistant.childHistory 装载）。
  // 消费即清：之后用户在助手模式里的常规导航不再受影响。
  const [childViewId, setChildViewId] = useState<string | null>(() => takeAssistantChildPref());
  // 保活渲染（2026-12 卸载竞态防御）下的运行期消费：本组件常驻不随模式卸载，
  // 「挂载时初始化消费」只发生在应用启动——运行期「来自助手」跳转（App 的
  // openAssistantChild 先 setAssistantChildPref 再切模式）引发 App 重渲染，
  // 本组件随之重渲染，渲染后检查并 take 待消费的偏好。无偏好时 take 返回
  // null、不 setState（无自激循环）。
  useEffect(() => {
    const pending = takeAssistantChildPref();
    if (pending !== null) {
      setChildViewId(pending);
      setSecondaryView(null);
    }
  });
  /** 助手模式内的二级视图（形态照抄 childViewId）："catalog" = 拓展页
   *  （CatalogPage），"assistant-config" = 助手配置独立页（AssistantConfigTab
   *  直接挂载，不经 CatalogPage）。null = 无二级视图。单 state 枚举：三个值
   *  天然互斥，互跳时直接覆盖，不存在两个布尔交叉的中间态。 */
  const [secondaryView, setSecondaryView] = useState<"catalog" | "assistant-config" | null>(null);

  const knownTick = useCallback((id: string) => {
    if (id) knownIdsRef.current.add(id);
  }, []);

  const refreshList = useCallback(async () => {
    if (!assistant) return;
    try {
      const list = await assistant.list();
      setSessionList(list);
      setListError("");
    } catch (e) {
      setListError(e instanceof Error ? e.message : String(e));
    }
  }, [assistant]);

  // 初始装载（挂载时拉一次列表）+ 事件驱动对账（2026-12 运行状态显示修复）：
  // ① session.changed：助手会话的新建/首条消息落库/归档/压缩都会广播（后端
  //    emit.go 的两域共用广播，助手域换 assistant.* 前缀但全局事件原样）——
  //    列表是共享状态，别的端建的助手会话也要立刻看见；
  // ② sessionsChanged（P1b）：hello 握手的 busy_sessions 快照（双域并入）到达
  //    = 一次权威快照——重拉 assistant.list 让 running 位对齐（对齐主域
  //    busyInit 快照兜底模式；防抖靠 list() 的在途请求天然合并不设闸）；
  // ③ busy 翻转（P1a）：轮次边界 assistant.busy → chat.busy 同构事件带
  //    space 标记——**就地更新**对应行的 running 位（事件驱动的对账信号，
  //    不触发整列表重拉：跑起来立刻转圈、跑完立刻停，不粘滞不延迟）。
  //    带 dispatchId 的子会话忙闲不碰列表（那不是助手会话自己的 busy；
  //    子会话也不进 assistant.list——按 sessionId 匹配天然过滤，仍显式
  //    判掉防归属误翻）。
  useEffect(() => {
    void refreshList();
    return source.subscribe((ev) => {
      if (ev.type === "backendReset") {
        // 切换后端/主机：清掉旧主机的助手会话列表、标签页、常驻挂载页与子视图，避免跨主机残留。
        setSessionId("");
        setTabOrder([]);
        setTabClosed(new Set());
        tabSeededRef.current = false;
        setMountedIds([]);
        frozenRef.current.clear();
        knownIdsRef.current.clear();
        setSessionList([]);
        setListError("");
        setChildViewId(null);
        setSecondaryView(null);
        void refreshList();
        return;
      }
      if (ev.type === "sessionChanged" || ev.type === "sessionsChanged") {
        void refreshList();
        if (ev.type === "sessionChanged" && ev.reason === "deleted" && ev.id) {
          const delId = ev.id;
          setTabOrder((prev) => prev.filter((x) => x !== delId));
          setMountedIds((prev) => prev.filter((x) => x !== delId));
          setTabClosed((prev) => {
            if (!prev.has(delId)) return prev;
            const next = new Set(prev);
            next.delete(delId);
            return next;
          });
        }
        return;
      }
      if (ev.type === "busy" && !ev.dispatchId && (ev as { space?: string }).space === "assistant") {
        setSessionList((prev) => {
          let touched = false;
          const next = prev.map((s) => {
            if (s.id !== ev.sessionId) return s;
            touched = true;
            return s.running === ev.busy ? s : { ...s, running: ev.busy };
          });
          return touched ? next : prev;
        });
      }
    });
  }, [source, refreshList]);

  // 连接恢复后重拉列表（2026-12「每次点开都显示后端未连接」修复；2026-12
  // 运行状态修复放宽为**无条件重拉一次**，对齐主域重连恢复链）：本组件保活
  // 常驻、启动即拉 assistant.list——启动时 WS 还没 open，connection.call 同步
  // reject「后端未连接」，listError 落地常驻；而连接层的握手初始化链不含
  // assistant.list，恢复后无人重拉。挂在 AgentSource 的 connectionChanged 事件上
  //（WSAgent 的 open/close 翻转；DemoAgent 订阅即发 true——恰好像挂载刷新一样
  // 补一次拉取）：①只在 connected 翻 true 时发（断线路径不发请求）；②恢复即拉
  // ——不要求挂着 listError：重连期间错过的运行态翻转（busy 广播一次丢失）
  // 只有重拉才对得上，列表已有数据时多拉一次是廉价的对账（与 session.changed
  // 的刷新撞车也只是多一次幂等请求）；③connectedRef 去重（同一次连接里 onopen
  // 可能连发）；④失败静默落回 listError——弹层已有的错误不需要再报一次。
  const connectedRef = useRef(false);
  const listErrorRef = useRef(listError);
  listErrorRef.current = listError;
  useEffect(() => {
    return source.subscribe((ev) => {
      if (ev.type !== "connectionChanged") return;
      if (!ev.connected) {
        connectedRef.current = false;
        return;
      }
      if (connectedRef.current) return;
      connectedRef.current = true;
      void refreshList().catch(() => undefined);
    });
  }, [source, refreshList]);

  // 切入助手模式的兜底重拉（2026-12「每次点开都显示后端未连接」修复的第三条
  // 路径）：mode 变为 "assistant" 时若仍挂着 listError 就再拉一次——覆盖前面
  // 两条路径没覆盖到的时序（如「应用离线期间启动 → 用户在重连成功前切进助手
  // 模式」）。廉价：只在有错误时发一次请求；静默失败（弹层已有错误提示）。
  useEffect(() => {
    if (mode !== "assistant") return;
    if (!listErrorRef.current) return;
    void refreshList().catch(() => undefined);
  }, [mode, refreshList]);

  // 卸载取证（一次性，2026-12「切回项目模式生成停掉」排查）：组件挂载起一个
  // 一次性标志，cleanup 触发时打日志。保活改造后正常使用永不卸载——这条日志
  // 出现即意味着真的发生了卸载（React 严格模式的双挂载例外：dev 下挂载→卸载
  // →重挂载各打一条，属预期），可据此区分「组件被卸载」与「仅隐藏」。
  const everMountedRef = useRef(false);
  useEffect(() => {
    if (!everMountedRef.current) {
      everMountedRef.current = true;
      console.log("[asst-ws] mounted");
    }
    return () => {
      if (everMountedRef.current) {
        everMountedRef.current = false;
        console.warn("[asst-ws] unmounted @", new Date().toISOString());
      }
    };
  }, []);

  // ---- 标签条规则（方案 B：session-tabs 纯函数收口）----
  // 首次拿到会话列表铺开标签：有持久化记忆则恢复（restoreTabStrip 已与列表取
  // 交集——归档/删除的会话不复活、被关掉的不重现）；无记忆走 seed 原路径
  //（后端序最近在前 → 反转成「新的在右」）。只铺一次——之后顺序由用户操作决定。
  // 活跃会话记忆（lastAssistantSession）恢复时它已经过 append effect 补进最右
  //（restoreTabStrip 不保证含活跃会话——活跃标签以 lastAssistantSession 为准）。
  const sessionListRef = useRef(sessionList);
  sessionListRef.current = sessionList;
  const assistantStatesRef = useRef(assistantStates);
  assistantStatesRef.current = assistantStates;
  useEffect(() => {
    if (tabSeededRef.current || sessionList.length === 0) return;
    tabSeededRef.current = true;
    const restored = restoreTabStrip("asst", sessionList);
    if (restored) {
      setTabOrder(restored.order);
      setTabClosed(new Set(restored.closed));
    } else {
      setTabOrder(seedSessionTabs(sessionList, SESSION_TAB_LIMIT, sessionIdRef.current));
    }
  }, [sessionList]);

  // 标签条状态落 localStorage（两域一致）：order/closed 每次变化即写。
  useEffect(() => { writeTabOrder("asst", tabOrder); }, [tabOrder]);
  useEffect(() => { writeTabClosed("asst", [...tabClosed]); }, [tabClosed]);

  // 活跃会话不在标签条（侧栏点进来/新建/容量挤出）→ 追加到右侧 + 挂载实例。
  // 已在列表则不动（点标签不重排——浏览器语义）。运行中会话受保护不被挤出。
  useEffect(() => {
    if (!sessionId) return;
    const protectedIds = new Set<string>();
    for (const [id, st] of Object.entries(assistantStatesRef.current)) {
      if (st?.busy) protectedIds.add(id);
    }
    for (const s of sessionListRef.current) {
      if (s.running) protectedIds.add(s.id);
    }
    setTabOrder((prev) => appendSessionTab(prev, sessionId, SESSION_TAB_LIMIT, protectedIds));
    setMountedIds((prev) => (prev.includes(sessionId) ? prev : [...prev, sessionId]));
  }, [sessionId]);

  // 死标签不占容量：归档/关闭后从 order 剔掉（无变化时返回同一引用——不触发循环）。
  useEffect(() => {
    setTabOrder((prev) => pruneSessionTabs(prev, sessionList, tabClosed, sessionId));
  }, [sessionList, tabClosed, sessionId]);

  // 挂载层与标签条同步收敛（OOM 三件套 S2 的归档路径）：会话归档/从列表消失时把
  // mountedIds 里的条目一并摘掉（AssistantPage 实例随之卸载、内存可回收）。口径与
  // pruneSessionTabs 一致：活跃会话恒保留（焦点回退交给侧栏点击，不强切）；列表
  // 还没到（空表）判不出死活，不动。用户关标签的摘除走 handleCloseTab（含焦点
  // 转移时序），这里只是兜底 + 覆盖归档这条不经 handleCloseTab 的路径。
  useEffect(() => {
    setMountedIds((prev) => {
      if (sessionList.length === 0) return prev;
      const next = prev.filter((id) => {
        if (id === sessionId) return true;
        if (tabClosed.has(id)) return false;
        const meta = sessionList.find((s) => s.id === id);
        return Boolean(meta && !meta.archived);
      });
      return next.length === prev.length ? prev : next;
    });
  }, [sessionList, tabClosed, sessionId]);

  // 活跃会话被用户关掉后从 mountedIds 摘除（由 handleClose 走 handleSelect 回退时
  // 自动完成；这里兜 prune 的另一条路径：会话被归档 → 标签消失，若它是活跃的，
  // 焦点回退交给 visibleSessionTabs 的「当前会话恒显示」与侧栏点击，不强切）。
  // 冻结缓存清理：mountedIds 里已消失的会话把 frozenRef 的条目一并摘掉（内存
  // 卫生——挂载层收窄后不会再渲染它）。
  const mountedIdsRef = useRef(mountedIds);
  mountedIdsRef.current = mountedIds;
  useEffect(() => {
    for (const id of [...frozenRef.current.keys()]) {
      if (!mountedIdsRef.current.includes(id)) frozenRef.current.delete(id);
    }
  }, [mountedIds]);

  // S3 保留集合（助手域挂载层的豁免表）：常驻挂载的会话页 + 子会话临时视图的
  // states 不参与淘汰（store 的 evictStaleStates——assistant 域）。App 传入
  // retainAssistant（useAgent 的 retainSessions 部分应用）；缺席（旧调用方/
  // 部分测试桩）静默跳过——淘汰策略本身在 store 收口，这里只是喂豁免名单。
  useEffect(() => {
    if (!retainAssistant) return;
    // 活跃标签的 sessionId 一并豁免：它与 mountedIds 不是同一条路径——未挂载
    // 就先活跃（列表点击瞬间 / 挂载 effect 尚未提交）也存在短暂窗口，而主域
    // store 的豁免集合恒含 getCurrentId()，两域对齐。
    const ids = childViewId !== null ? [...mountedIds, sessionId, childViewId] : [...mountedIds, sessionId];
    retainAssistant(ids);
  }, [mountedIds, childViewId, sessionId, retainAssistant]);

  const handleSessionId = useCallback((id: string) => {
    knownTick(id);
    setSessionId(id);
    void refreshList();
  }, [knownTick, refreshList]);

  // 列表选中一个会话（方案 B 升级：**append 标签 + 切活跃**，不再是「清一切切
  // 单值」）：切 sessionId（活跃标签高亮跟随），收掉子会话临时视图与拓展页内嵌
  // 视图（互斥语义按现语义保留——childView/secondaryView 是全局覆盖层，让位于
  // 会话时间线）；记忆更新（= 活跃标签记忆，启动恢复开单标签）。
  const handleSelect = useCallback((id: string) => {
    knownTick(id);
    writeLastAssistantSession(id);
    setSessionId(id);
    setChildViewId(null);
    setSecondaryView(null);
  }, [knownTick]);

  // 关闭一个标签（× 按钮）：只摘标签（UI 态），会话本体留在侧栏。关掉**当前**
  // 标签：焦点让给最近打开的另一个标签（sessionTabFallback——最右优先），没有
  // 可让对象就不动（最后标签关不掉）——**绝不新建会话**（session-tabs.ts 的
  // 原缺陷①②：关一个冒一个/别的标签一起没，规则已钉在 session-tabs.test.mjs）。
  // **卸载挂载实例**（2026-12 OOM 三件套 S2）：关标签把 mountedIds 里的条目真摘掉
  // ——AssistantPage 实例随之卸载，blocks/定时器/订阅整体可回收；之前只加 tabClosed
  // 导致 mountedIds 只增不删（真泄漏）。摘除在 handleSelect（焦点转移）**之后**跑
  // ——handleSelect 内的 sessionId-effect 会把 fallback 追加进 mountedIds，先摘
  // 再切会被那条 effect 立刻补回。frozenRef 缓存由 mountedIds 同步 effect 统一清
  //（mount 收窄后不会再渲染它）。
  const handleCloseTab = useCallback((id: string) => {
    if (id !== sessionId) {
      // 非当前标签：直接记关并摘实例（卸载该 AssistantPage）。
      setTabClosed((prev) => {
        if (prev.has(id)) return prev;
        const next = new Set(prev);
        next.add(id);
        return next;
      });
      setMountedIds((prev) => prev.filter((m) => m !== id));
      return;
    }
    const fallback = sessionTabFallback(
      visibleSessionTabs(tabOrderRef.current, sessionListRef.current, tabClosedRef.current, sessionId),
      id,
    );
    // 最后一个标签关不掉——不要提前写进 tabClosed，否则持久化状态被污染
    if (!fallback) return;
    setTabClosed((prev) => {
      if (prev.has(id)) return prev;
      const next = new Set(prev);
      next.add(id);
      return next;
    });
    handleSelect(fallback);
    // 焦点已转移（handleSelect → sessionId-effect 已把 fallback 补进 mountedIds），
    // 现在安全摘掉被关标签的实例。
    setMountedIds((prev) => prev.filter((m) => m !== id));
  }, [sessionId, handleSelect]);

  /** 关闭除当前活跃标签外的全部标签（同步摘除已关闭页的挂载实例）。 */
  const handleCloseOtherTabs = useCallback(() => {
    const visible = visibleSessionTabs(tabOrderRef.current, sessionListRef.current, tabClosedRef.current, sessionId);
    const keep = new Set<string>(sessionId ? [sessionId] : visible.slice(-1));
    const toClose = closeOtherSessionTabs(visible, keep);
    if (toClose.length === 0) return;
    const closeSet = new Set(toClose);
    setTabClosed((prev) => {
      const next = new Set(prev);
      for (const id of toClose) next.add(id);
      return next;
    });
    setMountedIds((prev) => prev.filter((m) => !closeSet.has(m)));
  }, [sessionId]);

  // ---- 鼠标侧键（多步导航栈 + 渲染层直截 button 3/4 + __lxNav* 探针去重）----
  // 根因：多数鼠标驱动在 Chromium 里直接向渲染进程派发 mouse button 3/4（Back/Forward）
  // 而不触发 Electron 的 BrowserWindow app-command，导致 window.__lxNavBack 未被调用，
  // 反而由浏览器原生 history.back() 消费了隐藏项目模式的栈。
  // 解法：助手模式内置多步 backStack / fwdStack（支持列表/会话/子会话/二级页任意来回），
  // 在 mode === "assistant" 时同时监听 window 捕获阶段的 mousedown/mouseup（button 3/4 阻止默认
  // history 跳转）并保留 window.__lxNavBack/__lxNavForward（60ms 去重，防止双触发）。
  const leavingAssistantRef = useRef("");
  const currentNavRef = useRef<AssistantNavEntry>(makeAssistantNavEntry(sessionId, childViewId, secondaryView));
  const backStackRef = useRef<AssistantNavEntry[]>([]);
  const fwdStackRef = useRef<AssistantNavEntry[]>([]);
  /** 正在应用中的侧键导航目标队列：连续快速按后退/前进时，React 多个 commit 的
   *  effect 可能按序补跑；按目标队列精准消费，绝不把在途的侧键跳转误判成用户新跳转而清空 fwdStack。 */
  const pendingNavTargetsRef = useRef<AssistantNavEntry[]>([]);
  const lastSideNavRef = useRef<{ dir: "back" | "forward"; source: "mouse" | "probe"; at: number }>({
    dir: "back",
    source: "mouse",
    at: 0,
  });

  useEffect(() => {
    const next = makeAssistantNavEntry(sessionId, childViewId, secondaryView);
    const pending = pendingNavTargetsRef.current;
    if (pending.length > 0) {
      const idx = pending.findIndex((entry) => sameAssistantNavEntry(entry, next));
      if (idx >= 0) {
        pending.splice(0, idx + 1);
        return;
      }
      // 中途发生了非侧键跳转（用户主动点击），丢弃旧待确认目标并正常入栈
      pending.length = 0;
    }
    if (sameAssistantNavEntry(currentNavRef.current, next)) return;
    backStackRef.current.push(currentNavRef.current);
    if (backStackRef.current.length > ASSISTANT_NAV_LIMIT) {
      backStackRef.current.shift();
    }
    fwdStackRef.current = [];
    currentNavRef.current = next;
  }, [sessionId, childViewId, secondaryView]);

  const applyAssistantNav = useCallback((target: AssistantNavEntry) => {
    const leavingSession = sessionIdRef.current;
    const targetSession = target.kind === "list"
      ? ""
      : target.kind === "session"
        ? target.id
        : target.sessionId;
    pendingNavTargetsRef.current.push(target);
    currentNavRef.current = target;
    if (leavingSession && leavingSession !== targetSession) {
      leavingAssistantRef.current = leavingSession;
    }
    if (target.kind === "list") {
      setSecondaryView(null);
      setChildViewId(null);
      setSessionId("");
      return;
    }
    if (target.kind === "session") {
      knownTick(target.id);
      writeLastAssistantSession(target.id);
      setSecondaryView(null);
      setChildViewId(null);
      setSessionId(target.id);
      return;
    }
    if (target.kind === "child") {
      setSecondaryView(null);
      setChildViewId(target.id);
      if (target.sessionId && target.sessionId !== leavingSession) setSessionId(target.sessionId);
      return;
    }
    setChildViewId(null);
    setSecondaryView(target.view);
    if (target.sessionId && target.sessionId !== leavingSession) setSessionId(target.sessionId);
  }, [knownTick]);

  const navigateSide = useCallback((dir: "back" | "forward", source: "mouse" | "probe"): boolean => {
    const now = performance.now();
    // 仅对跨通道双触发（同一物理侧键同时触发 Electron app-command 与 Chromium mouseup）去重；
    // 用户快速连按两次侧键（同通道）绝不吞掉。
    if (
      lastSideNavRef.current.dir === dir &&
      lastSideNavRef.current.source !== source &&
      now - lastSideNavRef.current.at < 80
    ) {
      return true;
    }
    lastSideNavRef.current = { dir, source, at: now };

    const cur = currentNavRef.current;
    if (dir === "back") {
      const prev = backStackRef.current.pop();
      if (prev) {
        fwdStackRef.current.push(cur);
        if (fwdStackRef.current.length > ASSISTANT_NAV_LIMIT) fwdStackRef.current.shift();
        applyAssistantNav(prev);
        return true;
      }
      // 栈空但处于深层视图（例如重启后直接恢复进某会话或外链进子会话）：按层级退一级
      let stepUp: AssistantNavEntry | null = null;
      if (cur.kind === "secondary" || cur.kind === "child") {
        stepUp = cur.sessionId ? { kind: "session", id: cur.sessionId } : { kind: "list" };
      } else if (cur.kind === "session") {
        stepUp = { kind: "list" };
      }
      if (stepUp) {
        fwdStackRef.current.push(cur);
        if (fwdStackRef.current.length > ASSISTANT_NAV_LIMIT) fwdStackRef.current.shift();
        applyAssistantNav(stepUp);
      }
      return true;
    }

    const next = fwdStackRef.current.pop();
    if (!next) return true;
    backStackRef.current.push(cur);
    if (backStackRef.current.length > ASSISTANT_NAV_LIMIT) backStackRef.current.shift();
    applyAssistantNav(next);
    return true;
  }, [applyAssistantNav]);

  useEffect(() => {
    if (mode !== "assistant") return;
    window.__lxNavBack = () => navigateSide("back", "probe");
    window.__lxNavForward = () => navigateSide("forward", "probe");

    const onMouseDown = (e: MouseEvent) => {
      if (e.button === 3 || e.button === 4) {
        e.preventDefault();
        e.stopPropagation();
      }
    };
    const onMouseUp = (e: MouseEvent) => {
      if (e.button === 3) {
        e.preventDefault();
        e.stopPropagation();
        navigateSide("back", "mouse");
      } else if (e.button === 4) {
        e.preventDefault();
        e.stopPropagation();
        navigateSide("forward", "mouse");
      }
    };
    window.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("mouseup", onMouseUp, true);
    return () => {
      window.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("mouseup", onMouseUp, true);
      delete window.__lxNavBack;
      delete window.__lxNavForward;
    };
  }, [mode, navigateSide]);

  // 离场会话的挂载实例摘除（side-key 导航）：effect re-run（sessionId 已变）时，
  // leavingAssistantRef 指向的是**上一个**活跃会话——摘掉它的实例（tabClosed 不动：
  // 标签仍开、内容重进时重建）。先摘再清标记，防止下次 re-run 误摘新活跃会话。
  useEffect(() => {
    const left = leavingAssistantRef.current;
    if (left && left !== sessionId) {
      leavingAssistantRef.current = "";
      setMountedIds((prev) => (prev.includes(left) ? prev.filter((m) => m !== left) : prev));
    }
  }, [sessionId]);

  const handleNewSession = useCallback(async () => {
    if (!assistant) return;
    try {
      const id = await assistant.newSession();
      knownTick(id);
      // 离开的会话在**调用时刻捕获**（不能在 updater 里读 sessionIdRef——
      // setSessionId(id) 已入队，React 并发渲染会重放 updater，重放时 ref 已
      // 对齐到新 id，摘除就变成摘新会话、旧的留下。实锤：偶发的
      // mountedIds=['a1','new-1']——a1 没被摘（wait 计数看到的就是它））。
      const leaving = sessionIdRef.current;
      if (leaving) {
        // 新建 = 离开旧会话：旧标签按用户语义关掉（tabClosed + 摘实例）。焦点
        // 先切（setSessionId(id)），摘除放在其后——顺序与 handleCloseTab 同一条
        // 纪律（sessionId-effect 先把新 id 补进 mountedIds，摘旧的不会被回补）。
        setTabClosed((prev) => (prev.has(leaving) ? prev : new Set(prev).add(leaving)));
        setMountedIds((prev) => prev.filter((m) => m !== leaving));
      }
      writeLastAssistantSession(id);
      setSessionId(id);
      setChildViewId(null);
      setSecondaryView(null);
      void refreshList();
    } catch (e) {
      reportError(`新建助手会话失败: ${e instanceof Error ? e.message : String(e)}`);
    }
  }, [assistant, knownTick, refreshList, reportError]);

  // ---- 子会话临时视图（原 App.tsx 的 isAssistantChild 域判定迁进助手模式）----
  // 助手模式里派发卡的子会话必是助手 run_task 的产物（父会话是助手会话）——
  // state 恒从 assistantStates 取，历史装载/取消恒走 assistant 域。
  const childId = childViewId !== null ? childTabSession(`child:${childViewId}`) : null;

  /** 子会话标题：父会话（childParents 反查）时间线里的 dispatch 块（与主域
   *  childTabTitleOf 同一份纯函数；映射缺失时回落 sessionId 前缀）。
   *  **父 state 必须兜底**（2026-12 白屏修复）：侧栏「助手」节点任务行跳进来时，
   *  父助手会话从未打开过（assistantStates 没有条目）、childParents 也可能没有
   *  映射（主域/助手域的回放扫描只在装载过历史的会话上跑）——parent 落到当前
   *  sessionId 甚至空串，assistantStates[parent] 是 undefined。timelineOf 直接读
   *  state.streaming 会抛 TypeError，React 整树卸载 = 用户看到的白屏。主域
   *  childTabTitleOf 有 `?? state` 兜底，这里补同款（空时间线 → childTabTitle
   *  自己回落「子会话 <id 前 8 位>」，不许空白）。 */
  const childTitleOf = useCallback((id: string) => {
    const parent = childParents[id] ?? sessionId;
    const parentState = assistantStates[parent] ?? { blocks: [], streaming: null };
    return childTabTitle(timelineOf(parentState), id);
  }, [childParents, sessionId, assistantStates]);

  // ---- 助手域子会话的确认裁决（2026-12 方案 A：抽成公共 hook use-assistant-confirm）----
  // 项目模式的 astchild 视图（App 的 renderView 分支）与这里消费**同一个 hook、
  // 同一份数据源**（assistantStates）——裁决恒走助手域口（assistant.confirm +
  // resolveAssistant 两处定格），不许项目侧走主域 chat.confirm（串域实害）。
  const { handleChildConfirm, handleChildAnswer, childConfirmOf, childAnswerOf } = useAssistantConfirm({
    assistant,
    assistantStates,
    resolveAssistant,
    reportError,
  });

  /** 列表数据（搜索过滤 + 归档过滤）：未归档会话进主列表（对齐主域侧栏语义
   *  ——归档了不再挂在列表里）；归档的沉到「已归档」折叠分组。 */
  const filteredSessions = useMemo(() => {
    const q = query.trim().toLowerCase();
    return sessionList.filter((s) => !s.archived && (!q || s.title.toLowerCase().includes(q)));
  }, [sessionList, query]);
  const archivedSessions = useMemo(() => sessionList.filter((s) => s.archived), [sessionList]);

  // ---- 行操作（重命名/归档/恢复，2026-12）：session.rename/archive 不分
  // space，直接走 AgentSource 的现成方法；列表更新靠 session.changed 广播
  // （上面已订阅 refreshList），本地只管菜单/重命名两个 UI 态。归档走
  // SessionRow 的确认弹窗（Promise<ArchiveOutcome>，失败弹窗不关）。 ----
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [menuForId, setMenuForId] = useState<string | null>(null);
  const commitRename = useCallback((s: { id: string; title: string }, value: string) => {
    const t = value.trim();
    if (t && t !== s.title) source.renameSession(s.id, t);
    setRenamingId(null);
  }, [source]);
  const archiveSession = useCallback(
    (id: string) => source.archiveSession(id),
    [source],
  );
  const deleteSession = useCallback(async (id: string) => {
    await source.deleteSession(id);
    setTabOrder((prev) => prev.filter((x) => x !== id));
    setMountedIds((prev) => prev.filter((x) => x !== id));
    setTabClosed((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
    if (sessionIdRef.current === id) {
      const remaining = sessionListRef.current.filter((s) => s.id !== id && !s.archived);
      if (remaining.length > 0) {
        handleSelect(remaining[0].id);
      } else {
        void handleNewSession();
      }
    }
    void refreshList();
  }, [source, handleSelect, handleNewSession, refreshList]);
  const restoreSession = useCallback(
    (id: string) => source.unarchiveSession(id),
    [source],
  );
  // 行菜单点外/Esc 关闭（主域 Sidebar 同款 hook；退场动画在 SessionRow 内部）。
  const sideRef = useRef<HTMLElement>(null);
  useDismissal(sideRef, !!menuForId, () => setMenuForId(null));

  // ---- 标签条可见集合（session-tabs 纯函数：剔除归档与用户关掉的；当前会话恒显示）----
  // busy 位走**签名**依赖（App 的 busyBySession 同款纪律）：流式 delta 每帧换
  // assistantStates[id] 对象但 busy 位不变——签名不变就不重建数组，
  // AssistantTabStrip 的 memo 不被击穿。
  const tabBusySig = useMemo(
    () => visibleSessionTabs(tabOrder, sessionList, tabClosed, sessionId)
      .map((id) => `${id}:${assistantStates[id]?.busy ? 1 : 0}`)
      .join("|"),
    [tabOrder, sessionList, tabClosed, sessionId, assistantStates],
  );
  const stripTabs = useMemo<AssistantTabStripItem[]>(() => {
    const busySet = new Set(
      tabBusySig.split("|").filter((entry) => entry.endsWith(":1")).map((entry) => entry.slice(0, -2)),
    );
    return visibleSessionTabs(tabOrder, sessionList, tabClosed, sessionId).map((id) => ({
      id,
      title: sessionList.find((s) => s.id === id)?.title || "新对话",
      busy: busySet.has(id),
    }));
    // tabBusySig 已完整编码所有可见标签的 busy 位，流式 delta 期间不依赖 assistantStates
  }, [tabBusySig, tabOrder, sessionList, tabClosed, sessionId]);

  if (!assistant) {
    return (
      <div className="assistant-ws">
        <div className="assistant-ws-empty">
          <div className="assistant-ws-empty-title">助手</div>
          <div>当前数据源不支持助手模式（演示模式请升级数据源，或连接后端后重试）。</div>
        </div>
      </div>
    );
  }

  // 操作错误条（P0-2）：请求级失败的一次性提示——主域 chat-main 顶部同一条
  // OpNotice 组件、同一份状态（App 持有）。缺席（未接线）不渲染。
  const errorNotice = operationError ? (
    <OpNotice message={operationError} onClose={clearError ?? (() => {})} />
  ) : null;

  return (
    <div className="assistant-ws">
      {/* 左侧 = 主域 .sidebar 同款骨架（助手域无项目分组）：nav「新对话」→
          搜索框 → 「对话」分组标题 → 会话滚动区 → 底部设置行。全部类名走
          sidebar.css/composer.css 的既有规则，视觉逐像素对齐主域侧栏。 */}
      <aside className="sidebar assistant-ws-side" ref={sideRef}>
        <nav className="nav-list">
          <button type="button" className="nav-item" onClick={() => { void handleNewSession(); }}>
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              <path d="M12 20h9" />
              <path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z" />
            </svg>
            新对话
          </button>
          {/* 助手模式内嵌视图组（2026-12 用户拍板：助手的配置和拓展在助手
              模式内独立呈现，不跳回项目模式）：点开主区二级视图
              （secondaryView），返回按钮回对话视图。助手配置是独立页
              （AssistantConfigTab 直接挂载，不经 CatalogPage）。激活高亮不接
              secondaryView 状态（打开期间侧栏仍被主区盖住一半语义，保持原有
              恒不高亮的形态）。git/remote nav 已摘除（2026-12 用户拍板：模式
              切换入口唯一化——只有 Topbar 的模式切换控件，助手域不再有任何
              跳去项目模式的按钮）。 */}
          <>
            <button
              type="button"
              className="nav-item"
              data-nav="assistant-config"
              onClick={() => {
                setChildViewId(null);
                setSecondaryView("assistant-config");
              }}
              title="助手的性格与拓展绑定"
            >
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="3" />
                <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
              </svg>
              助手配置
            </button>
            <button
              type="button"
              className="nav-item"
              data-nav="catalog"
              onClick={() => {
                // 拓展：不带页签偏好——保持原语义（开默认 tools 页签）。
                setChildViewId(null);
                setSecondaryView("catalog");
              }}
              title="工具、技能、模板与 MCP 的拓展"
            >
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <rect x="3" y="3" width="7" height="7" rx="1" />
                <rect x="14" y="3" width="7" height="7" rx="1" />
                <rect x="3" y="14" width="7" height="7" rx="1" />
                <rect x="14" y="14" width="7" height="7" rx="1" />
              </svg>
              拓展
            </button>
            {/* 占位（与主域同款）：自动化尚未实现——无 onClick，不假装能点 */}
            <button type="button" className="nav-item">
              <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="9" />
                <path d="M12 7v5l3 2" />
              </svg>
              自动化
            </button>
          </>
        </nav>
        <div className="sidebar-pad">
          <div className="search-box">
            <svg className="search-icon" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              <circle cx="11" cy="11" r="7" />
              <path d="m20 20-3.5-3.5" />
            </svg>
            <input
              ref={searchRef}
              value={query}
              placeholder="搜索对话"
              aria-label="搜索助手对话"
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  setQuery("");
                  e.currentTarget.blur();
                }
              }}
            />
            {query ? (
              <button type="button" className="search-clear" aria-label="清除" onClick={() => setQuery("")}>
                <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
                  <path d="M18 6 6 18M6 6l12 12" />
                </svg>
              </button>
            ) : null}
          </div>
          {listError && (
            <div className="assistant-ws-list-error" role="alert">
              <span>{listError}</span>
              <Button onClick={() => { void refreshList(); }}>重试</Button>
            </div>
          )}
        </div>
        <div className="sidebar-label group-head">
          对话
          <span className="group-actions" aria-hidden>
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
              <path d="M3 6h18M6 12h12M10 18h4" />
            </svg>
          </span>
        </div>
        <AssistantSessionList
          sessions={filteredSessions}
          archived={archivedSessions}
          activeId={sessionId}
          renamingId={renamingId}
          menuForId={menuForId}
          onOpenMenu={setMenuForId}
          onCloseMenu={() => setMenuForId(null)}
          onStartRename={setRenamingId}
          onRename={commitRename}
          onArchive={archiveSession}
          onDelete={deleteSession}
          onSelect={handleSelect}
          onRestore={restoreSession}
        />
        <div className="sidebar-footer">
          <div className="settings-row" role="button" tabIndex={0} onClick={onOpenSettings} onKeyDown={(e) => { if (e.key === "Enter") onOpenSettings(); }}>
            <span className="settings-label">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="3" />
                <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
              </svg>
              设置
            </span>
            <span className="ver">助手</span>
          </div>
        </div>
      </aside>
      {secondaryView === "assistant-config" ? (
        <main className="assistant-ws-main">
          {errorNotice}
          {/* 助手配置独立页（2026-12 用户拍板）：不经 CatalogPage——返回头 +
              AssistantConfigTab（自包含组件：assistant.config.get/set 数据源、
              useAgents chips、configChanged 订阅都在组件内）。滚动容器与
              .cg-page 同款内边距（.assistant-config-page 承担）。 */}
          <div className="assistant-ws-child-head">
            <Button
              className="assistant-ws-back"
              onClick={() => setSecondaryView(null)}
              title="返回助手会话"
            >
              ← 返回
            </Button>
            <span className="assistant-ws-child-title">助手配置</span>
          </div>
          <div className="assistant-config-page">
            <AssistantConfigTab
              onOpenCatalog={(tab) => {
                // 「管理技能 / 管理 MCP 服务器」→ 拓展页（现成机制）：
                // 预设目标页签 + 切 secondaryView("catalog")。
                setCatalogTabPref(tab);
                setSecondaryView("catalog");
              }}
            />
          </div>
        </main>
      ) : secondaryView === "catalog" ? (
        <main className="assistant-ws-main">
          {errorNotice}
          {/* 拓展页内嵌视图：返回头复用子会话视图同款类与交互，主区挂
              CatalogPage（纯组件、零项目域依赖——useAgents context 在
              助手模式天然可用）。 */}
          <div className="assistant-ws-child-head">
            <Button
              className="assistant-ws-back"
              onClick={() => setSecondaryView(null)}
              title="返回助手会话"
            >
              ← 返回
            </Button>
            <span className="assistant-ws-child-title">拓展</span>
          </div>
          <Suspense fallback={null}>
            <CatalogPage />
          </Suspense>
        </main>
      ) : childId !== null ? (
        <main className="assistant-ws-main">
          {errorNotice}
          <div className="assistant-ws-child-head">
            <Button
              className="assistant-ws-back"
              onClick={() => setChildViewId(null)}
              title="返回助手会话"
            >
              ← 返回
            </Button>
            <span className="assistant-ws-child-title">{childTitleOf(childId)}</span>
          </div>
          <AssistantChildPage
            key={childId}
            source={source}
            sessionId={childId}
            state={assistantStates[childId]}
            onConfirm={childConfirmOf(childId)}
            onAnswer={childAnswerOf(childId)}
          />
        </main>
      ) : sessionId ? (
        <main className="assistant-ws-main">
          {errorNotice}
          {/* 标签条（方案 B）：多会话并存，点标签 = handleSelect（append + 切活跃）。
              空列表（单会话也可不显——只在 ≥1 个时渲染条）不占高度。 */}
          <AssistantTabStrip
            tabs={stripTabs}
            activeId={sessionId}
            onSelect={handleSelect}
            onClose={handleCloseTab}
            onCloseOthers={handleCloseOtherTabs}
          />
          {/* 常驻挂载层（方案 B 保活）：每个点开过的会话一个 AssistantPage 实例
              （key=sessionId，boot 只跑一次），切标签是纯显示切换（hidden）+
              **冻结渲染**（frozenRef 复用 App WorkspaceViewPanels 的先例：隐藏页
              缓存上一次渲染的元素对象，React 对同引用元素跳过整棵子树协调——
              没有这层，流式 delta 每帧重渲染所有标签）。活跃页每次渲染新内容。 */}
          {mountedIds.map((id) => {
            const isActive = id === sessionId;
            const meta = sessionList.find((s) => s.id === id);
            if (isActive || !frozenRef.current.has(id)) {
              frozenRef.current.set(id, (
                <AssistantPage
                  key={id}
                  source={source}
                  state={assistantStates[id]}
                  sessionId={id}
                  sessionMeta={meta}
                  onSessionId={handleSessionId}
                  onOpenChild={(id) => { setChildViewId(id); setSecondaryView(null); }}
                  sendQueues={sendQueues}
                  enqueueSend={enqueueSend}
                  removeQueuedSend={removeQueuedSend}
                  moveQueuedToFront={moveQueuedToFront}
                  onConfirm={(confirmId, allow) => {
                    resolveAssistant(id, confirmId, allow ? "allow" : "deny");
                    assistant.confirm(id, confirmId, allow).catch((e) =>
                      reportError(`裁决失败: ${e instanceof Error ? e.message : String(e)}`));
                  }}
                  onAnswer={(answerId, text) => {
                    resolveAssistant(id, answerId, "allow", text);
                    assistant.confirm(id, answerId, true, text).catch((e) =>
                      reportError(`回答失败: ${e instanceof Error ? e.message : String(e)}`));
                  }}
                />
              ));
            }
            return (
              <div
                key={id}
                className="asst-tab-page"
                data-asst-session={id}
                hidden={!isActive}
              >
                {frozenRef.current.get(id) ?? null}
              </div>
            );
          })}
          {/* 已卸载页的冻结缓存随 mountedIds 清理（ref 清理不在渲染路径——由
              effect 兜底，见下方 syncedMounted effect）。 */}
        </main>
      ) : (
        /* 中性态：未选择会话——不自动 assistant.new（进入助手模式建空会话
           是旧语义，已废除）。给两条出路：点左侧会话行，或「新对话」。 */
        <main className="assistant-ws-main">
          {errorNotice}
          <div className="assistant-ws-empty">
            <div className="assistant-ws-empty-title">助手</div>
            <div>选择左侧会话继续，或点「新对话」开始。</div>
            <Button onClick={() => { void handleNewSession(); }}>新对话</Button>
          </div>
        </main>
      )}
    </div>
  );
});

// AssistantChildPage / AssistantSessionList 在各自的文件里（避免单文件过长）；
// 这里只 import。
