// 助手页签（助手模式 P1 前端接线）：助手域（assistant.* 方法域）的独立会话时间线。
//
// 布局与主会话聊天页同款（thread + Composer），数据源是**助手域 state**
//（store 的 assistantStates——assistant.* 事件归约的独立 map，与主域空间隔离）；
// 输入走 assistant.send，确认卡/派发卡/任务块复用现有 Block 组件（事件 payload
// 与 chat 同构——一份渲染代码两域共用，AGENTS.md §2 前端一栏的既有纪律）。
//
// 会话管理（P1 最小）：后端 P0 没有暴露助手会话列表方法（store.AssistantSessions
// 是库函数、协议面未挂），页签持有**一个**当前助手会话 id——首次进入建一个
//（assistant.new），「新对话」按钮再建一个并切换。历史由这里装载
//（source.assistant.history 发 historyLoaded，space 标记进助手域 state），
// 之后 assistant.* 事件由 store 的助手域归约实时续上——与 ChildSessionPage 的
// 「装载 + 实时流」同一条契约。
//
// boot 与 StrictMode：boot 流程抽成 createBootRunner（in-flight promise 共享）——
// 语义是**纯装载**（2026-12 拍板：进入助手模式不再自动 assistant.new）：sessionId
// 非空时装载历史（historyLoaded → store 建助手域 state），空 = 中性态「未选择」
// （AssistantWorkspace 渲染提示，本组件不渲染——仍保留空 id 的静默处理以稳住
// boot runner 的契约）。重挂/重复 effect await 同一个 promise，结果照常写 state；
// 失败的 boot 清掉缓存，显式重试（reset + nonce）能重新走。
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { AgentSource, ChatSendFile, ChatSendImage, SendAttachments, SessionMeta } from "../../shared/types";
import type { UIState } from "../../shared/store";
import { useSendQueue } from "../../app-hooks/use-send-queue";
import { Button } from "../form";
import { AssistantInput } from "./AssistantInput";
import { Block, ReadGroupBlock, DispatchGroupBlock, groupThreadBlocks } from "../thread/blocks";
import { ScrollToBottom } from "../thread/ScrollToBottom";
import { ThinkingState } from "../../aicss/ThinkingState";
import { WindowSentinel } from "../thread/Thread";
import { HistoricalSegments, type SegmentRevealTarget } from "../thread/HistoricalSegments";
import { GoalBanner } from "../thread/GoalBanner";
import { useWindowedHistory } from "../thread/useWindowedHistory";
import { useLoadOlderHistory, loadOlderLabel } from "../thread/useLoadOlderHistory";
import { useStickyFollow } from "../thread/useStickyFollow";
import { useCompaction } from "../../app-hooks/use-compaction";
import { useBusyStuckUnlock } from "../../app-hooks/use-busy-stuck-unlock";
import { useSessionTree } from "../../app-hooks/use-session-tree";
import { SessionTreePanel } from "../panels/SessionTreePanel";
import type { TreeRow } from "../panels/tree-model";
import { BUSY_STUCK_MS as BUSY_STUCK_MS_REF } from "../../shared/busy-stuck";
import { useSettings } from "../../shared/settings";
import { visionBlockNotice } from "../../shared/attachments";
import { SLASH_HELP_TEXT_ASSISTANT } from "../../shared/slash-help";

const ASSISTANT_TREE_STORAGE_KEY = "lxcode.assistant.treeOpen";
const DRAFT_SAVE_DEBOUNCE_MS = 400;

function readAssistantTreeOpen(): boolean {
  if (typeof window === "undefined") return false;
  try {
    const saved = window.localStorage.getItem(ASSISTANT_TREE_STORAGE_KEY);
    if (saved === "1") return true;
    if (saved === "0") return false;
  } catch { /* ignore storage errors */ }
  return window.innerWidth >= 1120;
}

export type AssistantUIState = UIState;

// 假忙自愈阈值与 busySince 解析已抽到 shared/busy-stuck.ts（主域/助手域共用——
// 主域 2026-12 补「假忙解锁」入口时收编，避免第二份复制漂移）。这里不再导出；
// 既有引用方（本文件的自愈链）经 use-busy-stuck-unlock 间接使用。

/** 尾块是流式中的 assistant：与主时间线同一判定（state.streaming 恒为逻辑尾块）。 */
function lastIsStreamingAssistant(state?: AssistantUIState): boolean {
  return Boolean(state?.streaming);
}

/** 连接类错误判定（boot 自动重试的门槛）：与 connection.ts 的三类失败串同源
 *  （「后端未连接」= call 的 WS 未 open 同步 reject；「后端连接已断开」= 断连
 *  rejectAllPending；「切换后端连接」= setBackend rejectAllPending）。
 *  「请求超时」不在此列——后端活着、只是慢/挂了，自动重试时机不可预判，
 *  留给手动重试。 */
export function isConnectionError(message: string): boolean {
  return message === "后端未连接"
    || message === "后端连接已断开"
    || message === "切换后端连接";
}

/**
 * boot 流程（装载历史）：从组件里抽出的纯异步函数，让 StrictMode
 * 双挂载场景可以被测试直接驱动（见 tests/assistant-page.test.mjs）。
 *
 * **只装载，不新建**（2026-12 拍板）：sessionId 非空走 assistant.history；
 * 空时直接静默返回（中性态由 AssistantWorkspace 渲染，不发 assistant.new）。
 * 返回 { run, isBooted, reset }：run 发起 boot 并**共享 in-flight promise**
 *（多次调用只装载一次——后到的调用 await 同一个 promise）；isBooted 判断是否
 * 已有 boot（含进行中）；reset 只在显式重试（错误态的「重试」按钮）时调用，
 * 丢掉旧 promise 让下一次 run 重新走一遍。
 *
 * **已装载的会话不重发 assistant.history**（2026-12 会话切换优化批 2）：
 * opts.isLoaded() 为真（该会话的助手域 state.historyReady——历史完成过一次
 * 回放）时 run 直接返回。切走期间 assistant.* 事件仍由 store 双投归约进
 * assistantStates[id]（双投不依赖视图挂载），切回来时增量已经在 state 里——
 * 再拉一次 assistant.history 是一个纯往返 + 整时间线重建，拿到的是同一份事实。
 * 判定放在 runner 里（而不是组件的 effect 外）：StrictMode 双挂载/重复 effect
 * 与切会话重挂（AssistantWorkspace 的 key）走同一条闸门，不会出现「双挂载绕过
 * 判定多拉一次」的口子。失败重试照旧：失败的装载不会让 historyReady 变真，
 * reset + run 能重新走。
 */
export function createBootRunner(opts: {
  source: () => AgentSource;
  sessionId: () => string;
  onSessionId: (id: string) => void;
  /** 该会话的历史是否已装载过（助手域 state.historyReady）——为真时 boot
   *  不再发 assistant.history（秒回路）。缺省恒 false（测试/旧调用方语义不变）。 */
  isLoaded?: () => boolean;
}) {
  let promise: Promise<void> | null = null;
  const run = (): Promise<void> => {
    if (promise) return promise;
    const boot = async (): Promise<void> => {
      const id = opts.sessionId();
      // 空 id = 未选择会话（中性态）：不自动 assistant.new——进入助手模式
      // 建空会话是旧语义（加重「点回会话无内容」的 bug），已废除。
      if (!id) return;
      // 已装载：跳过（实时流没断过——store 双投一直在归约）
      if (opts.isLoaded?.()) return;
      const a = opts.source().assistant;
      if (!a) {
        throw new Error("当前数据源不支持助手（演示模式请升级数据源）");
      }
      await a.history(id);
    };
    promise = boot().catch((e) => {
      // 失败必须说话：静默降级成"空历史"是编结论。吞掉本次错误并清掉
      // 缓存的 promise——失败的 boot 不算数，重试（reset + run）能重新走。
      promise = null;
      throw e;
    });
    return promise;
  };
  return { run, isBooted: () => promise !== null, reset: () => { promise = null; } };
}

export function AssistantPage({
  source,
  state,
  sessionId,
  sessionMeta,
  onSessionId,
  onConfirm,
  onAnswer,
  onOpenChild,
  sendQueues,
  enqueueSend,
  removeQueuedSend,
  moveQueuedToFront,
}: {
  source: AgentSource;
  /** 当前助手会话在助手域的 state（assistantStates[sessionId]——还没装载时 undefined）。 */
  state?: AssistantUIState;
  /** 当前助手会话 id（AssistantWorkspace 持有——派发卡的子会话视图要按它反查域归属）。 */
  sessionId: string;
  /** 当前会话的列表条目（assistant.list——页头显示标题/时间；缺席 = 未选择）。 */
  sessionMeta?: SessionMeta;
  /** 助手会话 id 变更（boot 不再自动新建后暂无调用方——契约位保留）。 */
  onSessionId: (id: string) => void;
  /** 裁决助手会话里挂起的确认（assistant.confirm）。 */
  onConfirm: (id: string, allow: boolean) => void;
  /** 回答助手会话里的 ask_user 提问（assistant.confirm 带 answer）。 */
  onAnswer: (id: string, text: string) => void;
  /** 点派发卡打开子会话视图（AssistantWorkspace 的临时视图——助手模式内导航）。 */
  onOpenChild?: (sessionId: string) => void;
  /** ---- 发送缓冲区（2026-12 助手域接入——与主域共用 send-queue 纯函数）----
   *  四件套由 AssistantWorkspace 从 store 透传（sendQueues 键域无关，助手会话
   *  id 直接作键）。可缺席：未传 = 不接队列（旧语义，忙时不发）。 */
  sendQueues?: Record<string, import("../../shared/send-queue").SendQueueItem[]>;
  enqueueSend?: (sessionId: string, text: string, atts?: { images?: ChatSendImage[]; files?: ChatSendFile[] }) => void;
  removeQueuedSend?: (sessionId: string, id: string) => void;
  moveQueuedToFront?: (sessionId: string, id: string) => void;
}) {
  const [status, setStatus] = useState<"loading" | "ready" | "error">("loading");
  const [error, setError] = useState("");
  const [nonce, setNonce] = useState(0);
  // vision 可用性感知（2026-12 助手附件）：与主域 App 同一条判定链
  //（visionBlockNotice 纯函数）——助手会话实际模型（state.model）优先，回落全局
  // default 角色。非空 = 「+」禁用 + title 说明；未知/查不到不禁用（后端兜底）。
  const { settings, providers } = useSettings();
  const visionBlocked = useMemo(
    () => visionBlockNotice(state?.model || settings.model, providers.flatMap((p) => p.models)),
    [state?.model, settings.model, providers],
  );
  // 手动压缩（assistant.compact——assistant.* 方法域；chat.compact 寻址助手
  // 会话会串域报错）。超时尾巴/重入闸/compacting 反馈全在 useCompaction 钩子里
  //（与主域同一份）；事件认账口用 compacted 等价事件（assistant.compacted 归一），
  // 按 sessionId 匹配照常命中。成功后的历史重拉：助手域 history（historyLoaded
  // 会重建本会话时间线、检查点卡落位）。
  const { handleCompact, handleCompactClick, compacting } = useCompaction({
    source,
    currentId: sessionId,
    reportError: (m) => setError(m),
    compact: (id) => {
      const a = sourceRef.current.assistant;
      if (!a) return Promise.reject(new Error("当前数据源不支持助手"));
      return a.compact(id);
    },
    reloadHistory: async (id) => { await sourceRef.current.assistant?.history(id); },
  });
  // source 放 ref：App 重建回调身份不该重新发请求（与 ChildSessionPage 同款纪律）
  const sourceRef = useRef(source);
  sourceRef.current = source;
  // sessionId 也走 ref：boot promise 读的是最新值，不依赖 effect 重跑
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;
  // state（该会话的助手域 UIState）进 ref：boot 的 isLoaded 判定读最新值
  //（state prop 每帧都可能是新对象，闭包里那份是创建 runner 那一帧的旧值）
  const stateRef = useRef(state);
  stateRef.current = state;
  // onSessionId 保留契约位（boot runner 形状不动）：纯装载语义下 boot 不再
  // 回报新 id（不自动新建），回调暂无调用方。
  const onSessionIdRef = useRef(onSessionId);
  onSessionIdRef.current = onSessionId;
  // boot promise 缓存（修 StrictMode 双执行死锁）：bootedRef 布尔闸门 + cleanup
  // 的 alive 吞结果，在 StrictMode 下是死锁组合——第一次 effect 的结果被 cleanup
  // 丢弃、第二次被闸门挡住 → sessionId 永空、status 永 loading。改为共享
  // in-flight promise：第二次 effect await 同一个 promise，结果照常写 state
  //（React 18 StrictMode 双挂载是正常流程，写入安全）；重复装载由
  // promise 共享天然防住（副作用请求只发一次）。
  const bootRef = useRef<ReturnType<typeof createBootRunner> | null>(null);
  if (!bootRef.current) {
    bootRef.current = createBootRunner({
      source: () => sourceRef.current,
      sessionId: () => sessionIdRef.current,
      onSessionId: (id) => onSessionIdRef.current(id),
      // 秒回判定：该会话的助手域 state 已完成过历史回放（historyReady）就不再发
      // assistant.history——state 进 ref（prop 每帧换，判定读最新值）。
      isLoaded: () => Boolean(stateRef.current?.historyReady),
    });
  }

  // 进入（挂载）：sessionId 非空时装载历史（historyLoaded → store 建助手域
  // state），空 = 中性态不发请求（不自动 assistant.new——2026-12 拍板）。
  // StrictMode 重挂时 await 同一个 promise，状态照常落定。组件按 sessionId
  // 重挂（AssistantWorkspace 的 key）——bootRef 随实例新建，每次切换都装载。
  useEffect(() => {
    const runner = bootRef.current!;
    if (runner.isBooted()) return;
    runner.run().then(
      () => setStatus("ready"),
      (e: unknown) => {
        setError(e instanceof Error ? e.message : String(e));
        setStatus("error");
      },
    );
  }, [sessionId, nonce]);

  // boot 失败的连接恢复自动重试（2026-12「每次点开都显示后端未连接」修复）：
  // 记忆的助手会话使本页在启动即 boot assistant.history——WS 未 open 时同步
  // reject「后端未连接」，status 落 error。重试条件按错误类型分：**连接类**
  //（isConnectionError：后端未连接/连接断开/切换后端连接——重连层（固定 5s +
  // 回可见重连）保证连接态一定会翻转回来，恢复后 boot 必然重试且必成功，自动
  // 重试是收尾而非赌博）；**非连接类**（请求超时/会话不存在/业务错误）不自动
  // 重试——盲目重试对不存在会话是无限循环，仍走既有的手动「重试」按钮。
  const [connected, setConnected] = useState(false);
  useEffect(() => source.subscribe((ev) => {
    if (ev.type === "connectionChanged") setConnected(ev.connected);
  }), [source]);
  const retryNonceRef = useRef(nonce);
  useEffect(() => {
    if (status !== "error" || !connected) return;
    if (!isConnectionError(error)) return;
    // 同一个错误只自动重试一次：retryNonceRef 对齐到当前 nonce——连接态翻转的
    // 多次事件（断连→连上→又断→又连上）在同一错误下不反复 reset。
    if (retryNonceRef.current !== nonce) return;
    retryNonceRef.current = nonce + 1;
    bootRef.current?.reset();
    setNonce((n) => n + 1);
    setStatus("loading");
  }, [status, connected, error, nonce]);

  // ---- busy 重拉闸（C 批修复：远程/切走再回来看不到进行中的进度）----
  //
  // 背景：本端曾装载过该会话（historyReady=true）时 boot 的秒回闸挡住了
  // assistant.history——切走期间的实时事件虽由 store 双投归约，但**重连过的
  // 远程客户端**（或本端 state 被淘汰后重建）拿不到「此刻在跑」的事实：本地
  // busy=false 而后端 running=true，时间线停在最后落库的块，用户感知「进度
  // 不见」。这里用列表的 running 位（assistant.list——后端扫运行时的事实源）
  // 做对账：本地 idle、列表说在跑 → 强制重拉一次历史。重拉走 reduce 的冷恢复
  // 重建分支：busySnapshot 置真 + reviveRunningDispatch 恢复运行中派发卡——
  // 随后的实时 delta（连接活着就持续广播）续上流式块。
  //
  // 防抖：只在「事实翻转」时拉一次（busyMismatchRef 记上一次判定——拉过之后
  // state.busy 会翻真，条件自动不再成立，无需额外节流；列表刷新只在
  // session.changed/事件时发生，不会高频）。mismatch 判定随会话走——切会话
  // 时按新 sessionId 清基线（2026-12 修复：不重置会把上一会话的判定残留到
  // 下一会话，首轮翻转被误判为「没变」而错过重拉）。
  const busyMismatchRef = useRef(false);
  useEffect(() => {
    busyMismatchRef.current = false;
    const st = stateRef.current;
    const running = Boolean(sessionMeta?.running);
    const mismatch = Boolean(sessionId) && running && Boolean(st?.historyReady) && !st?.busy;
    if (mismatch === busyMismatchRef.current) return;
    busyMismatchRef.current = mismatch;
    if (!mismatch) return;
    const a = sourceRef.current.assistant;
    if (!a) return;
    a.history(sessionId).catch(() => undefined);
  }, [sessionId, sessionMeta?.running]);

  const handleSend = useCallback((text: string, atts: SendAttachments) => {
    if (!sessionId || !sourceRef.current.assistant) return;
    // 助手域附件 + 会话级推理强度（与主域同口径：按该助手会话自己的模型能力判定）。
    const st = stateRef.current;
    const modelId = st?.model || settings.model;
    const current = providers.flatMap((p) => p.models).find((m) => m.id === modelId);
    const opts: { effort?: string; images?: ChatSendImage[]; files?: ChatSendFile[] } = {};
    if (current && current.efforts.length > 0) opts.effort = st?.effort || "medium";
    if (atts?.images.length) opts.images = atts.images;
    if (atts?.files.length) opts.files = atts.files;
    sourceRef.current.assistant.send(sessionId, text, Object.keys(opts).length ? opts : undefined);
  }, [sessionId, providers, settings.model]);

  // ---- 发送缓冲区（2026-12 助手域接入）----
  // busy 来自助手域 state；压缩中（compacting）与 busy 同判——入队，压缩结束后
  // 由 store 的助手域 busy 边沿补发（store 的 assistant 分支；与主域同一份
  // autoSendPick，出口在 App 的 onAssistantAutoSend → assistant.send）。
  // 「编辑」回填 = 取出 + 重挂 AssistantInput 装初始文本（AssistantInput 没有受控
  // text 通道，key 里带 editNonce——取出一次重挂一次，输入框文本被替换是动作本意）。
  const [editNonce, setEditNonce] = useState(0);
  const [editInitial, setEditInitial] = useState("");
  const {
    queueNotice, handleQueueEdit, handleQueueDelete, handleQueueSend, currentQueue,
  } = useSendQueue({
    sendQueues: sendQueues ?? {},
    currentId: sessionId,
    removeQueuedSend: removeQueuedSend ?? (() => {}),
    moveQueuedToFront: moveQueuedToFront ?? (() => {}),
    injectDraft: (_sid, text) => { setEditInitial(text); setEditNonce((n) => n + 1); },
    sendWithOptions: (text, atts) => handleSend(text, atts ?? { images: [], files: [] }),
    busy: Boolean(state?.busy),
    sending: Boolean(state?.sending),
    compacting: Boolean(state?.compacting),
  });
  const queue = sendQueues ? currentQueue : [];
  const handleEnqueue = useCallback(
    (text: string, atts: SendAttachments) => {
      if (enqueueSend) enqueueSend(sessionId, text, atts);
    },
    [enqueueSend, sessionId],
  );

  const handleCancel = useCallback(() => {
    if (sessionId) sourceRef.current.assistant?.cancel(sessionId);
  }, [sessionId]);

  // 权限档：改档走 assistant.approval（乐观对齐由 assistant.approvalChanged
  // 广播回写助手域 state——与 ChildSessionPage 的 modelChanged 纪律同款）。
  const handlePickApproval = useCallback((mode: string) => {
    if (sessionId) sourceRef.current.assistant?.setApproval(sessionId, mode);
  }, [sessionId]);

  // 模型：切模型走 assistant.model——不乐观改，由 assistant.modelChanged 对齐
  //（同 ChildSessionPage 纪律：模型选择是会话级状态，后端回执是事实源）。
  const handlePickModel = useCallback((id: string) => {
    if (sessionId) sourceRef.current.assistant?.setModel(sessionId, id);
  }, [sessionId]);

  // 推理强度：切强度走 assistant.effort——只改当前助手会话，不污染全局。
  const handlePickEffort = useCallback((effort: string) => {
    if (sessionId) sourceRef.current.assistant?.setEffort?.(sessionId, effort);
  }, [sessionId]);

  // 斜杠命令集（A2 助手域面板）：助手域命令集（无页面导航——域隔离）。
  // /model /effort /approval 走 AssistantInput 的 piBar 控件打开（不直接 RPC——
  // 会话级状态经 chat.model/chat.approval 的助手域等价方法，UI 是唯一入口）。
  const [pickerSignals, setPickerSignals] = useState({ model: 0, effort: 0, approval: 0 });
  const bumpSignal = useCallback((k: keyof typeof pickerSignals) => {
    setPickerSignals((cur) => ({ ...cur, [k]: cur[k] + 1 }));
  }, []);
  const [helpText, setHelpText] = useState("");
  useEffect(() => {
    if (!helpText) return;
    const t = setTimeout(() => setHelpText(""), 10000);
    return () => clearTimeout(t);
  }, [helpText]);
  const handleClearContext = useCallback((handoff?: string) => {
    const clearFn = sourceRef.current.assistant?.clearContext;
    if (!sessionId || !clearFn) return;
    void clearFn(sessionId, handoff).catch((e) => {
      setError(`开启新对话段失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [sessionId]);

  const resolveAssistantEffort = useCallback(() => {
    const st = stateRef.current;
    const modelId = st?.model || settings.model;
    const current = providers.flatMap((p) => p.models).find((m) => m.id === modelId);
    return current && current.efforts.length > 0 ? (st?.effort || "medium") : undefined;
  }, [providers, settings.model]);

  const handleGoalAction = useCallback((action: "pause" | "resume" | "complete" | "clear") => {
    const goalFn = sourceRef.current.assistant?.goal;
    if (!sessionId || !goalFn) return;
    const effort = action === "resume" ? resolveAssistantEffort() : undefined;
    void goalFn(sessionId, action, undefined, effort).catch((e) => {
      setError(`目标操作失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [sessionId, resolveAssistantEffort]);

  const handleGoalCommand = useCallback((raw?: string) => {
    const goalFn = sourceRef.current.assistant?.goal;
    if (!sessionId || !goalFn) return;
    const trimmed = (raw ?? "").trim();
    if (!trimmed) {
      setHelpText("用法：/goal <长任务目标描述>，或 /goal pause | resume | complete | clear");
      return;
    }
    if (trimmed === "pause" || trimmed === "resume" || trimmed === "complete" || trimmed === "clear") {
      handleGoalAction(trimmed);
      return;
    }
    void goalFn(sessionId, "start", trimmed, resolveAssistantEffort()).catch((e) => {
      setError(`开启长任务目标失败: ${e instanceof Error ? e.message : String(e)}`);
    });
  }, [sessionId, handleGoalAction, resolveAssistantEffort]);

  // 会话草稿持久化（assistant.draft）：输入防抖落库，发送清空立即写空，卸载/切会话前 flush；
  // 服务端落库草稿随 historyLoaded 快照到达时自动回填。
  const [serverDraft, setServerDraft] = useState("");
  useEffect(() => {
    setServerDraft("");
    return source.subscribe((ev) => {
      if (ev.type === "historyLoaded" && ev.sessionId === sessionId && typeof ev.history.draft === "string") {
        setServerDraft(ev.history.draft);
      }
    });
  }, [source, sessionId]);
  const draftTimerRef = useRef<number | null>(null);
  const pendingDraftRef = useRef<{ sid: string; text: string } | null>(null);
  const flushDraft = useCallback((sid: string, text: string) => {
    if (draftTimerRef.current !== null) {
      window.clearTimeout(draftTimerRef.current);
      draftTimerRef.current = null;
    }
    pendingDraftRef.current = null;
    if (!sid) return;
    void sourceRef.current.assistant?.saveDraft?.(sid, text).catch(() => undefined);
  }, []);
  const handleDraftChange = useCallback((text: string) => {
    if (!sessionId) return;
    if (text === "") {
      flushDraft(sessionId, "");
      return;
    }
    pendingDraftRef.current = { sid: sessionId, text };
    if (draftTimerRef.current !== null) window.clearTimeout(draftTimerRef.current);
    draftTimerRef.current = window.setTimeout(() => {
      draftTimerRef.current = null;
      const p = pendingDraftRef.current;
      pendingDraftRef.current = null;
      if (p) void sourceRef.current.assistant?.saveDraft?.(p.sid, p.text).catch(() => undefined);
    }, DRAFT_SAVE_DEBOUNCE_MS);
  }, [sessionId, flushDraft]);
  useEffect(() => () => {
    const p = pendingDraftRef.current;
    if (p) flushDraft(p.sid, p.text);
  }, [flushDraft]);

  // 右侧对话目录 / 会话树（复用主域 useSessionTree + SessionTreePanel，按 /clear 分段折叠 + 全文搜索）
  const [treeOpen, setTreeOpen] = useState(readAssistantTreeOpen);
  const [activeSeq, setActiveSeq] = useState<number | null>(null);
  const [revealTarget, setRevealTarget] = useState<SegmentRevealTarget | null>(null);
  const toggleTreeOpen = useCallback(() => {
    setTreeOpen((cur) => {
      const next = !cur;
      try {
        window.localStorage.setItem(ASSISTANT_TREE_STORAGE_KEY, next ? "1" : "0");
      } catch { /* ignore */ }
      return next;
    });
  }, []);
  const treeApi = useSessionTree({ source, sessionId, space: "assistant" });
  const handleTreeJumpSegment = useCallback((startSeq: number, seq: number) => {
    setActiveSeq(seq);
    setRevealTarget((prev) => ({ startSeq, seq, nonce: (prev?.nonce ?? 0) + 1 }));
  }, []);
  const treeTruncation = useMemo(() => {
    if (!treeApi.tree?.truncated) return null;
    const omitted = Math.max(0, treeApi.tree.total - treeApi.tree.nodes.length);
    return {
      count: omitted,
      text: omitted > 0 ? `更早的 ${omitted} 条消息未加载` : "更早的消息未加载",
    };
  }, [treeApi.tree]);

  const assistantSlashCommands = useMemo(() => [
    { name: "goal", desc: "开启或控制长任务目标（如 /goal 目标描述）", acceptsArgs: true, run: (args?: string) => handleGoalCommand(args) },
    { name: "clear", desc: "开启新对话段（清空上下文，可选附一句交接）", acceptsArgs: true, run: (args?: string) => handleClearContext(args) },
    { name: "compact", desc: "压缩早期历史（腾出上下文）", run: () => { void handleCompact(); } },
    { name: "model", desc: "选择本会话的模型（会话级）", run: () => bumpSignal("model") },
    { name: "effort", desc: "调推理强度（请求级）", run: () => bumpSignal("effort") },
    { name: "approval", desc: "改本会话权限档（会话级）", run: () => bumpSignal("approval") },
    { name: "help", desc: "列出全部命令", run: () => setHelpText(SLASH_HELP_TEXT_ASSISTANT) },
  ], [handleGoalCommand, handleClearContext, handleCompact, bumpSignal]);

  // 滚动跟随：与主时间线同一份状态机（useStickyFollow）——scrollRef 由它自己定位
  //（endRef 的祖先），这里的 ref 引用未使用（保持与 ChildSessionPage 同款解构）。
  // onStick → restoreTail 走 ref 间接：useStickyFollow 调用点在 useWindowedHistory
  // 之前，restoreTail（const）彼时还未声明（TDZ）——与 ChildSessionPage 同款。
  const restoreTailRef = useRef<() => void>(() => {});
  const total = (state?.blocks.length ?? 0) + (state?.streaming ? 1 : 0);
  // 浮标让位锚（2026-12 症状 3 修复）：AssistantInput 是流内 flex 项（不是 absolute
  // 浮层），--composer-h 由本页经 ResizeObserver 发布到 .assistant-input-zone
  // ——回到底部浮标按它让位（任务清单展开多高就让多少）。与主域 Composer 的
  // 发布钩子同款（Composer.tsx 的 RO effect）。
  const inputRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // 浮标让位锚：发布到 .assistant-input-zone（见 assistant-mode.css 的规则注释）。
    const el = inputRef.current;
    if (!el) return;
    // 高度取内部真正的输入卡（AssistantInput 根，.pi 白卡容器）
    const card = el.firstElementChild as HTMLElement | null;
    const publish = () => el.style.setProperty("--composer-h", (card?.offsetHeight ?? el.offsetHeight) + "px");
    const ro = new ResizeObserver(publish);
    if (card) ro.observe(card); else ro.observe(el);
    publish();
    return () => ro.disconnect();
  }, [sessionId]);
  const { endRef, stickyRef, scrollRef } = useStickyFollow({
    empty: total === 0,
    composerScope: ".assistant-page",
    sessionKey: sessionId,
    onStick: () => restoreTailRef.current(),
  });
  const handleTreeJump = useCallback((row: TreeRow) => {
    setActiveSeq(row.seq);
    const root = scrollRef.current;
    if (!root) return;
    const target = root.querySelector(`[data-seq="${row.seq}"]`);
    if (target instanceof HTMLElement) {
      target.scrollIntoView({ behavior: "smooth", block: "center" });
    }
  }, [scrollRef]);
  // **窗口化渲染 + 上翻扩窗的滚动锚定**（2026-12 会话切换优化批 2）：助手会话
  // 与主时间线/子会话页共用同一份机制（useWindowedHistory——窗口按会话派生，
  // 切会话首帧就是 40 块；上翻前插按高度差补偿 scrollTop）。之前助手页整列表
  // 全量挂载，大会话切进来一次挂上千个块（markdown 解析 + 工具行全在里面）。
  // S4：窗口有上界，上翻到上界后转滑动窗口（头部补/尾部丢）；滚回底部整备恢复
  //（onStick → restoreTail：滚动本身零渲染，恢复触发器挂在滚动事件的翻转上）。
  const { hidden, end, expandOlder, restoreTail, captureAnchor, clearAnchor, markPagedInsert } = useWindowedHistory({
    sessionKey: sessionId,
    total,
    scrollRef,
    isSticky: () => stickyRef.current,
  });
  restoreTailRef.current = restoreTail;
  // 上翻触顶：先补后端更早一页（assistant.history 的 before_seq 分页，与主域
  // chat.history 同协议），补不到再扩本地窗口——共用 useLoadOlderHistory。
  const loadOlder = useLoadOlderHistory({
    sessionId,
    source,
    hasMore: Boolean(state?.historyMore),
    firstSeq: state?.historyFirstSeq ?? 0,
    hidden,
    expand: expandOlder,
    captureAnchor,
    clearAnchor,
    markPagedInsert,
    // 助手域分页必须走 assistant.history（域隔离：chat.* 寻址助手会话报错）
    load: (beforeSeq: number) =>
      sourceRef.current.assistant?.history(sessionId, beforeSeq).then(() => undefined) ?? Promise.resolve(),
  });

  const sealed = state?.blocks ?? [];
  const streaming = state?.streaming ?? null;
  const busy = Boolean(state?.busy);
  const sending = Boolean(state?.sending);

  // ---- 假忙自愈口（2026-12 busy 假死链的前端受控覆盖）----
  //
  // 实现 2026-12 修复批三 A 起抽到 app-hooks/use-busy-stuck-unlock.ts（主域
  // Composer 的「假忙解锁」入口与助手域共用同一份覆盖链——阈值/快照确认/
  // busyOverride 翻位语义一致，避免两份复制漂移）。这里只接线：快照入口 =
  // assistant.history（后端快照是事实源，绝不盲改）→ 确认空闲才 overrideBusy。
  const { stuck: stuckBusy, forceUnlock: handleForceUnlock } = useBusyStuckUnlock({
    sessionId,
    busy,
    busySince: state?.busySince,
    snapshot: () => {
      const a = sourceRef.current.assistant;
      // 域缺席：resolve true =「真在跑」→ 不覆盖（宁假忙不盲改）。
      return a ? a.history(sessionId).then((snap) => snap.busy) : Promise.resolve(true);
    },
    override: () => sourceRef.current.assistant?.overrideBusy(sessionId),
    notify: setHelpText,
  });
  // 窗口只切已定型块；流式块恒在末尾、永远落在窗口内（hidden 按逻辑时间线算，
  // 已包含那一块——与 Thread/ChildSessionPage 同一条注释）；切片终点 = end
  //（S4 滑动窗口的底部边缘——被丢的尾部块不渲染）。
  const visible = hidden > 0 ? sealed.slice(hidden, Math.min(end, sealed.length)) : sealed.slice(0, Math.min(end, sealed.length));

  // 压缩进行中的可视性（2026-12 busy 假死链批）：主域 App 有 compactingNotice
  //（手动 /compact 与超窗自动压缩共用），助手域此前只把 compacting 折进
  // routeSubmit（入队）——压缩跑几十秒时助手时间线毫无解释。这里给同一条
  // op-notice（归约态 state.compacting = chat.compacting/assistant.compacting
  // 事件——自动压缩的唯一感知通道；措辞与主域一致但独立于 busy-row）。
  const compactingNotice = state?.compacting && (
    <div className="op-notice compacting" role="status">
      <span className="mset-spinner" aria-hidden />
      <span className="op-notice-text">正在压缩上下文，可能需要几分钟…</span>
    </div>
  );

  return (
    <div className="assistant-page">
      <div className="assistant-head">
        <span className="assistant-title">{sessionMeta?.title || "助手"}</span>
        <span className={"s-dot" + (busy ? " live" : "")} aria-hidden />
        <button
          type="button"
          className={"assistant-head-tree-btn" + (treeOpen ? " active" : "")}
          onClick={toggleTreeOpen}
          aria-pressed={treeOpen}
          title={treeOpen ? "收起对话目录" : "展开对话目录与全文搜索"}
        >
          <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M4 6h16M4 12h10M4 18h14" />
          </svg>
          <span>目录</span>
        </button>
      </div>
      <div className="assistant-split">
        <div className="assistant-main-col">
          <GoalBanner goal={state?.goal} busy={busy} onAction={handleGoalAction} />
          <div className="assistant-body">
            {compactingNotice}
            {/* 装载期指示（P0-2）：正在读历史时主区不再空白——照抄 ChildSessionPage
                的 loading 分支形态（同一件事在两处不该只有一处可见）。 */}
            {status === "loading" && total === 0 && (
              <div className="assistant-note-body">正在读取…</div>
            )}
            {status === "ready" && total === 0 && !(state?.segments ?? []).some((s) => !s.active) && (
              <div className="assistant-note-body">把日常事务交给助手——查资料、读文件、跑只读命令；要改代码它会把任务派给项目的 Agent。</div>
            )}
            {status === "error" && (
              <div className="assistant-note-body error" role="alert">
                <span>{error}</span>
                <Button onClick={() => { bootRef.current?.reset(); setNonce((n) => n + 1); setStatus("loading"); }}>重试</Button>
              </div>
            )}
            {(total > 0 || (state?.segments ?? []).some((s) => !s.active)) && (
              <div className="thread">
                {(state?.segments ?? []).some((s) => !s.active) && (
                  <HistoricalSegments
                    sessionId={sessionId}
                    segments={state?.segments}
                    loadSegment={source.assistant?.loadSegment
                      ? (sid, start, end) => source.assistant!.loadSegment!(sid, start, end)
                      : undefined}
                    revealTarget={revealTarget}
                    onOpenChild={onOpenChild}
                  />
                )}
                {total === 0 && (state?.segments ?? []).some((s) => !s.active) && (
                  <div className="seg-fresh-banner" role="status">
                    <span className="seg-fresh-dot" aria-hidden />
                    <span>已开启新对话段 · 模型上下文已清空</span>
                  </div>
                )}
                {/* 与主时间线同一条：本地窗口扩到 0 之后只要后端还有更早的历史，
                 *  哨兵就必须在（否则分页永远触发不了）。 */}
                {(hidden > 0 || state?.historyMore) && (
                  <WindowSentinel onExpand={loadOlder} label={loadOlderLabel(Boolean(state?.historyMore), hidden)} />
                )}
                {groupThreadBlocks(visible).map((item) =>
                  item.kind === "readGroup" ? (
                    <ReadGroupBlock key={`rg-${item.key}`} path={item.path} blocks={item.blocks} />
                  ) : item.kind === "dispatchGroup" ? (
                    <DispatchGroupBlock key={`dg-${item.key}`} blocks={item.blocks} onConfirm={onConfirm} onAnswer={onAnswer} onOpenChild={onOpenChild} data-uid={item.key} />
                  ) : (
                    <Block key={item.block.uid} block={item.block} onConfirm={onConfirm} onAnswer={onAnswer} onOpenChild={onOpenChild} readOnly allowCopy />
                  ),
                )}
                {streaming && (
                  <Block key={streaming.uid} block={streaming} onConfirm={onConfirm} onAnswer={onAnswer} onOpenChild={onOpenChild} readOnly allowCopy />
                )}
                {busy && !streaming && (
                  <div className="msg">
                    <ThinkingState text="正在处理…" />
                  </div>
                )}
                {stuckBusy && (
                  <div className="assistant-note-body" role="status">
                    <span>生成状态疑似卡住（已超过 {Math.round(BUSY_STUCK_MS_REF / 60000)} 分钟）。</span>
                    <Button onClick={handleForceUnlock}>强制解锁</Button>
                  </div>
                )}
                <div ref={endRef} />
              </div>
            )}
          </div>
          {/* 回到底部浮标 */}
          {total > 0 && <ScrollToBottom />}
          {/* 输入区（flex 列尾项）：必须在 .assistant-body 之外 */}
          <div className="assistant-input-zone" ref={inputRef}>
            <AssistantInput
              key={`${sessionId}:${editNonce}`}
              busy={busy}
              disabled={sending}
              stuckBusy={stuckBusy}
              onForceUnlock={handleForceUnlock}
              onSend={handleSend}
              onCancel={handleCancel}
              approval={state?.approval}
              onPickApproval={handlePickApproval}
              model={state?.model}
              onPickModel={handlePickModel}
              effort={state?.effort ?? "medium"}
              onPickEffort={handlePickEffort}
              context={state?.context}
              stats={state?.stats}
              onCompact={handleCompactClick}
              onClearContext={() => handleClearContext()}
              compacting={compacting}
              visionBlocked={visionBlocked}
              todos={state?.todos ?? []}
              queue={queue}
              queueNotice={queueNotice}
              onQueue={sendQueues ? handleEnqueue : undefined}
              onQueueEdit={handleQueueEdit}
              onQueueDelete={handleQueueDelete}
              onQueueSend={handleQueueSend}
              initialText={editInitial}
              serverDraft={serverDraft}
              onDraftChange={handleDraftChange}
              commands={assistantSlashCommands}
              modelSignal={pickerSignals.model}
              effortSignal={pickerSignals.effort}
              approvalSignal={pickerSignals.approval}
              helpNotice={helpText}
              onHelpClose={() => setHelpText("")}
            />
          </div>
        </div>
        {treeOpen && (
          <aside className="assistant-tree-aside" aria-label="助手对话目录">
            <SessionTreePanel
              rows={treeApi.rows}
              segments={treeApi.segments}
              sessionId={sessionId}
              fulltext={source.fulltext}
              activeSeq={activeSeq}
              onJump={handleTreeJump}
              onJumpSegmentSeq={handleTreeJumpSegment}
              onLoadAll={() => { void treeApi.refresh({ loadAll: true }); }}
              loadedAll={treeApi.loadedAll}
              truncation={treeTruncation}
              loading={treeApi.loading}
              error={treeApi.error}
            />
          </aside>
        )}
      </div>
    </div>
  );
}