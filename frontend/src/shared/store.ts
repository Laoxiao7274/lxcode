// useAgent：订阅 AgentSource 并归约成 UI 状态（会话 id 与操作错误也在这里——
// 单一事实源，消灭 App 的并行订阅）。归约逻辑已按职责拆到 blocks.ts /
// history.ts / reduce.ts；这里只留 React 绑定，并把公共名字重新导出，调用方
// （组件与测试）的 import 路径不变。
//
// resolve：确认裁决后把对应卡片定格（allow/deny 徽标）——裁决是本地 UI 状态
//（后端事件流没有「卡片已裁决」事件，toolResult 才是回执）。
// send/resolve 身份稳定：下游 React.memo(Block) 依赖 onConfirm 稳定。
//
// 事件处理本体在 handleAgentEvent（导出供测试直接驱动——驱动的是真实现，
// 复刻副本的断言在真实现漂移时不会红）。它经 AgentEventController 进出状态：
// React 侧把 setState 包装成 controller（写口同步刷新 ref——同一 tick 内
// 连续事件读到的是最新值），测试侧用可变对象直填。
//
// operationError 之外还维护 operationErrors 环形缓冲（最近 50 条带时间戳，
// 2026-12 桌面错误日志查看器）：设置页「日志」分区的数据源——提示条是
// 一次性提示（从末条取，行为不变），环形缓冲让用户回头翻看连续失败的历史。
// **所有写点收敛在 controller 的 setOperationError 一个口**（事件侧、
// reportError、失败回滚共用它），缓冲不会漏记。
//
// 两份**独立于归约流**的会话级状态也挂在这里（都是键值表，事件只读不写、
// 用户操作只写不读，互不干扰）：
// - childParents：子→父会话映射（子会话视图的标题反查 + 双投路由，见
//   workspace-tabs.ts）；数据源 = dispatchStart 事件自带的 owner_session_id，
//   以及 historyLoaded 回放时对 blocks 的一次性扫描；
// - sendQueues：发送缓冲区（busy 时 chat.send 被后端拒收，排队等空闲再发，
//   见 send-queue.ts）。自动发送的挂点就在 handleAgentEvent 的 busy 分支——
//   **绝不在归约器里做副作用**。
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { AgentEvent, AgentSource, SendAttachments, SendOptions } from "./types";
import { type UIState, initial } from "./blocks";
import { reduceSessionStates, allowAllPendingConfirms, resolveConfirm, resolveConfirmEverywhere, removeOldestPending } from "./reduce";
import { childLinksFromBlocks, emptyChildLinks, recordChildLink, type ChildLinks, type ChildParents } from "./workspace-tabs";
import {
  evictableSessionIds,
  pruneActivity,
  pruneChildLinksFor,
  pruneSessionKeys,
  skeletonizeState,
  touchActivity,
  touchActivityMany,
} from "./state-retention";
import {
  autoSendPick,
  enqueueSend as enqueueSendItem,
  moveQueuedToFront as moveQueuedToFrontItem,
  newQueueId,
  removeQueuedSend as removeQueuedSendItem,
  type SendQueueItem,
} from "./send-queue";
import type { ChatSendFile, ChatSendImage } from "./types";

export type { AssistantBlock, ThreadBlock, UIState } from "./blocks";
export { checkpointBody } from "./blocks";
export { reduce, reduceSessionStates, pendingConfirmIds, allowAllPendingConfirms, resolveConfirm, resolveConfirmEverywhere } from "./reduce";
export type { ChildLinks, ChildParents } from "./workspace-tabs";
export type { SendQueueItem } from "./send-queue";

/** 一条操作错误的历史记录（operationErrors 环形缓冲的条目）。
 *  at 是发生时刻（ISO 字符串——设置页「日志」分区按它展示时间）。 */
export interface OperationErrorEntry {
  message: string;
  at: string;
}

/** operationErrors 环形缓冲的容量（最近 50 条——设置页翻得动的量）。 */
export const OPERATION_ERRORS_MAX = 50;

/** 追加一条操作错误进环形缓冲（纯函数——写点收敛与测试共用这一份逻辑）。
 *  超 50 条丢最旧（末条永远最新，提示条从末条取的行为不受影响）。 */
export function pushOperationError(buf: OperationErrorEntry[], message: string, at = new Date().toISOString()): OperationErrorEntry[] {
  const next = [...buf, { message, at }];
  return next.length > OPERATION_ERRORS_MAX ? next.slice(next.length - OPERATION_ERRORS_MAX) : next;
}

/** sendRejectedBusy 的状态自愈归约（主域/助手域共用）：busy=true、sending=false
 *  （直发已被拒绝终止，不会有回执；sending 收尾由调用方在 pending 块收尾处一并
 *  做——busyRequeueStates 的 sending=false 只兜 state 缺席的口）、busySince 起算
 *  （busySummary/假忙自愈的本地基线与真 busy=true 同形态）。pending 不动：busy
 *  拒绝时本会话不可能有属于这条 send 的挂起确认（后端 send 只在 busy 时拒绝，
 *  确认槽是另一条拒绝源）。 */
function busyRequeueStates(states: Record<string, UIState>, sessionId: string): Record<string, UIState> {
  const cur = states[sessionId] ?? { ...initial, currentId: sessionId };
  return { ...states, [sessionId]: { ...cur, busy: true, sending: false, busySince: new Date().toISOString() } };
}

/** 事件处理的进出状态口。React 侧的写口**同步刷新 ref**（同一 tick 内连续事件
 *  读到最新值——自动发送逐条发出就靠这个：队首移除后立刻可见）；测试侧用
 *  可变对象直填（get 返回可变对象本身、set 原地覆盖字段）。 */
export interface AgentEventController {
  getCurrentId(): string;
  getSessionStates(): Record<string, UIState>;
  /** 助手域的会话状态表（assistant.* 事件归约的目标 map——与主域空间隔离，
   *  reducer 复用同一份 reduceSessionStates）。 */
  getAssistantStates(): Record<string, UIState>;
  getChildLinks(): ChildLinks;
  getSendQueues(): Record<string, SendQueueItem[]>;
  getPrevBusy(): Record<string, boolean>;
  setCurrentId(id: string): void;
  setSessionStates(next: Record<string, UIState>): void;
  setAssistantStates(next: Record<string, UIState>): void;
  /** 报一条操作错误（**所有写点的收敛口**）：提示条照旧置末条，同时追加进
   *  operationErrors 环形缓冲（设置页「日志」分区读它）。 */
  setOperationError(message: string): void;
  /** 读取环形缓冲（同一 tick 内连续事件读到最新值——ref 镜像同款纪律）。 */
  getOperationErrors(): OperationErrorEntry[];
  clearOperationError?(): void;
  bumpRevision(): void;
  setChildLinks(next: ChildLinks): void;
  setSendQueues(next: Record<string, SendQueueItem[]>): void;
  setPrevBusy(next: Record<string, boolean>): void;
  /** 压缩信号的边沿基线（per-session）：compacting true→false 触发缓冲区补发。 */
  getPrevCompacting(): Record<string, boolean>;
  setPrevCompacting(next: Record<string, boolean>): void;
  /** 助手域的边沿基线（per-session，与主域 prevBusy 同一套机制、同一个 map 键域
   *  ——两域会话 id 空间隔离，同键不冲突）：助手会话的 busy true→false 触发
   *  助手队列补发。可缺席：旧测试桩不实现时跳过边沿检测（行为同引入前）。 */
  getPrevAssistantBusy?(): Record<string, boolean>;
  setPrevAssistantBusy?(next: Record<string, boolean>): void;
  /** drain 队首的暂存槽（per-session）：drainQueueHead 移除队首去发，被后端以
   *  busy 拒收时 sendRejectedBusy 分支按它把**原条目**回队首（保持原顺序）。
   *  会话 id 键域与 sendQueues 同一张（两域隔离靠会话 id 不相交）。可缺席：
   *  旧测试桩不实现时 drain 被拒回落「追加队尾」（顺序变化的兜底，消息不丢）。 */
  getStagedBusy?(): Record<string, SendQueueItem | undefined>;
  setStagedBusy?(next: Record<string, SendQueueItem | undefined>): void;
  /** ---- 保留策略（S3：states 表的 LRU 淘汰）----
   *  active = 会话 id → 最后活跃毫秒（sessionFocused / 任何带 sessionId 的事件
   *  刷新，handleAgentEvent 维护）；keep = 豁免集合（当前活跃会话、打开的标签、
   *  AssistantWorkspace 常驻挂载层——App / AssistantWorkspace 经 retainSessions
   *  批量喂进来）。两个域（project / assistant）各一份。
   *  **可缺席**：手搭 controller 的旧测试桩可以不实现这组槽——handleAgentEvent
   *  对缺席的 controller 跳过保留策略（行为与引入前一致），不炸事件流。 */
  getActive?(space: "project" | "assistant"): Record<string, number>;
  setActive?(space: "project" | "assistant", next: Record<string, number>): void;
  getKeep?(space: "project" | "assistant"): ReadonlySet<string>;
  setKeep?(space: "project" | "assistant", ids: readonly string[]): void;
  /** 主域淘汰通知（useAgent 里桥接到 source.forgetLoadedSessions——把连接层的
   *  loadedSessions 记忆一并清掉，被淘汰的会话重进时走全量装载而不是「本地
   *  秒回」到一份空 state）。助手域不需要：AssistantPage 的 boot 与子会话视图
   *  的装载 effect 本就按 state 缺失重拉。 */
  forgetLoaded?(ids: readonly string[]): void;
  /** 缓冲区自动发送的出口（App 的 sendWithOptions 经 ref 桥接）。
   *  atts = 队首条目携带的附件（按引用透传——不复制 base64）。 */
  autoSend(sessionId: string, text: string, atts?: SendAttachments): void;
  /** 助手域版本的自动发送出口（App 接线到 assistant.send——drainQueueHead 按
   *  space 分流，助手队列绝不能走 onAutoSend 的主域 chat.send，串域必报错）。
   *  可缺席：旧测试桩不实现时助手域 drain 静默跳过（与 keep 组同款的宽松约定）。 */
  autoSendAssistant?(sessionId: string, text: string, atts?: SendAttachments): void;
  /** 发送失败时把文本与附件装回输入框的出口（App 的 onSendFailed 经 ref 桥接）：
   *  文本与附件一起回——用户改完重发不该重打一遍全文（busy 拒绝不经此路径：
   *  它由 sendRejectedBusy 分支转发送队列，不需要用户手动重发）。 */
  sendFailed(sessionId: string, text: string, atts: SendAttachments): void;
  /** 重挂订阅（source 变化）时清运行态——与旧版 useEffect 的清理语义一致。 */
  reset(): void;
}

/** 从缓冲区发出队首：先移除（发出即移除——重复触发空队列无副作用），再喊出口。
 *
 *  发送被拒（断连/超时等非 busy 拒绝）时：队首已移除、剩余队列保留、busy 维持
 *  false（不再有 true→false 的轮次边界）→ 自动发送就此停止，剩余队列等
 *  用户手动处理（直接发送/编辑/删除都可用）。
 *
 *  被**后端以 busy 拒收**时（本地 busy 过期 → 直发竞态）：队首条目先暂存进
 *  stagedBusy 槽再发出——sendRejectedBusy 分支按它把原条目回队首（原顺序），
 *  并自愈 busy 位（下一条 busy=false 边沿重新触发补发）。staged 槽在两种时机
 *  清账：发送成功（下一条 drain 前）或拒绝回队（分支内清）。 */
export function drainQueueHead(c: AgentEventController, sessionId: string, space: "project" | "assistant" = "project"): void {
  const queue = c.getSendQueues()[sessionId];
  if (!queue || queue.length === 0) return;
  const head = queue[0];
  c.setStagedBusy?.({ ...c.getStagedBusy?.(), [sessionId]: head });
  c.setSendQueues({ ...c.getSendQueues(), [sessionId]: removeQueuedSendItem(queue, head.id) });
  // 附件按引用透传（不复制 base64——队列条目与发送参数共享同一数组）
  const atts: SendAttachments | undefined =
    head.images?.length || head.files?.length
      ? { images: head.images ?? [], files: head.files ?? [] }
      : undefined;
  // 出口按域分流：onAutoSend 是主域 chat.send 的发送配置（App 的 sendWithOptions
  // 补 effort/agent），助手会话走它会串域（chat.send 寻址助手会话报错）——助手域
  // 走 autoSendAssistant（App 接线到 assistant.send）。
  if (space === "assistant") c.autoSendAssistant?.(sessionId, head.text, atts);
  else c.autoSend(sessionId, head.text, atts);
}

/** store 订阅回调的本体（每条服务端事件走一次；无 React、无 I/O——可单测）。 */
export function handleAgentEvent(ev: AgentEvent, c: AgentEventController): void {
  // 助手域分流（助手模式 P1）：assistant.* 事件经 mapEvent 归一成 chat 同构形状
  // 后打上 space 标记——归约进**独立的** assistantStates（reducer 复用同一份
  // reduceSessionStates 与同一份 dispatchChild 映射），绝不进主域 sessionStates
  //（两域的会话 id 空间隔离，混流会让侧栏/主时间线被助手会话污染）。
  // 断言说明：AgentEvent 各变体没有逐个声明 space 键（机械地给 20 个变体加可选键
  // 的噪声远大于收益）——标记只在 events.ts 的 assistant 分支写入，运行时判定一处。
  if ((ev as { space?: string }).space === "assistant") {
    handleAssistantEvent(ev, c);
    return;
  }
  if (ev.type === "backendReset") {
    c.reset();
    return;
  }
  if (ev.type === "sessionFocused") {
    c.setCurrentId(ev.id);
    // 切会话时清掉上一会话残留的一次性错误横幅（全局环形错误日志 operationErrors 保留）。
    c.clearOperationError?.();
    const getActive = c.getActive;
    if (getActive && c.setActive) c.setActive("project", touchActivity(getActive("project"), ev.id, Date.now()));
    const all = c.getSessionStates();
    const existed = Boolean(all[ev.id]);
    if (!existed) c.setSessionStates({ ...all, [ev.id]: { ...initial, currentId: ev.id } });
    // 切到有缓冲的会话：**切换前 state 就已存在**且明确报空闲（且未在压缩）才接着发——
    // state 不存在（刚建的默认态忙闲恒是 false）= 忙闲未知，后端可能正在跑，
    // 保守挂起，等 busy 事件或用户手动发。
    if (existed && !all[ev.id].busy && !all[ev.id].sending && !all[ev.id].compacting) drainQueueHead(c, ev.id);
    return;
  }
  if (ev.type === "operationError") {
    c.setOperationError(ev.message);
    return;
  }
  // 发送失败的附件回滚（图片批次 B）：failed 变体带着原附件——装回输入框
  // 附件区，用户改完重发不用重新选文件（文本本来就不回填，附件必须回）。
  // busy 拒绝（sendRejectedBusy）不发 failed 乐观块、不走这里——它的消息由
  // 下面的分支转发送队列（文本不回填，与入队不双动作）。
  if (ev.type === "optimisticUser" && ev.failed) {
    // 文本与附件**一起**回填（2026-12 修复：原先只回附件、文本实打实丢——
    // busy 拒绝走 sendRejectedBusy 分支转发送队列，不丢也不回填）。
    c.sendFailed(ev.sessionId, ev.text, ev.atts ?? { images: [], files: [] });
  }
  // 发送被后端以 busy 拒收（**本地事件**，ws 层判定，见 send-queue.ts 的
  // isBusySendRejection）：状态自愈 + 消息不丢，两条一起做——
  // ① busy 置 true（以后端为准；本地 busy 过期为 false 的直接后果就是这条
  //    拒绝。不修正的话用户继续发继续被拒。置 true 后后续 busy=false 事件
  //    照常解除，并在那条边沿触发下面的补发）；
  // ② 消息入发送队列（文本 + 附件一起）：主域手动直发被拒 = 追加到队尾；
  //    drain 路径被拒 = 回队首（drainQueueHead 是发出即移除，staged 槽把队首
  //    原样放回，保持原顺序）。
  // ③ 一条一次性提示说明「已排队，会话空闲后自动发送」——不是只弹错误。
  // 判定按后端拒绝语义分流：确认挂起等其他拒绝**不进这里**（见 isBusySendRejection
  // 的注释——send 路径不会返回确认挂起错误，且确认后立即发出排队消息与用户
  // 意图脱节，该场景保持既有报错行为）。
  // 边沿基线同步置 true：prevBusy 记的是「上一个已归约事件值」，这里 busy 位
  // 被本分支直接改写，基线不跟着置 true 的话下一条真 busy=false 会判成
  // false→false（丢失补发边沿）。
  if (ev.type === "sendRejectedBusy") {
    // 等价收尾（ws 层 busy 拒绝不发 failed 乐观块——那会让 store 把文本回填
    // 输入框，与入队双动作）：移除本条 send 的乐观 pending 块（FIFO，与成功
    // 路径同一个口径）+ sending 收尾，其余（busy 自愈/入队/提示）在下面。
    const cur = c.getSessionStates()[ev.sessionId];
    if (cur) {
      c.setSessionStates({ ...c.getSessionStates(), [ev.sessionId]: { ...removeOldestPending(cur), sending: false } });
    }
    handleSendRejectedBusy(ev, c, "project");
    return;
  }
  if (ev.type === "sessionsChanged" || ev.type === "projectsChanged" || ev.type === "sessionChanged" || ev.type === "ready") {
    c.bumpRevision();
    return;
  }
  // ---- 子→父映射的记录（在归约之前——双投归属查表要用它）----
  if (ev.type === "dispatchStart" && ev.childSessionId) {
    // dispatchStart 自带归属：sessionId 就是 owner_session_id（父），
    // childSessionId 是子。这是映射最干净的数据源，不用反查任何块。
    c.setChildLinks(recordChildLink(c.getChildLinks(), {
      childId: ev.childSessionId, parentId: ev.sessionId, dispatchId: ev.dispatchId,
    }));
  }
  if (ev.type === "historyLoaded") {
    // 历史回放路径（刷新/冷恢复/切回老会话）：dispatchStart 早于本次连接，
    // 事件侧没有映射可记——从重建的 blocks 里一次性扫出该会话派发的
    // 子会话（dispatch 块的 sessionId 就是子会话 id）。只在回放时跑，
    // 不是逐事件扫描。
    //
    // **归约先行，扫描消费归约产出的 blocks**（2026-12 会话切换优化批 1）：
    // 原实现在这里额外跑一遍 reduceHistory 只为扫接链——两次 O(n)，大会话
    // 装载多一份整时间线的复制。blocks 是不可变共享的（后续事件只 slice /
    // 换对象，绝不改写块对象），扫描直接拿归约结果安全。归约在前、扫接链在后
    // 对语义无影响：historyLoaded 不带 dispatchId，双投路由用不到本次扫出的
    // 映射；扫描范围（含分页前插与 running_dispatches 补卡后的终态 blocks）
    // 是旧扫描范围（纯快照重建）的超集，recordChildLink 幂等——记录的事实一致。
    // 本分支**自己归约并提前 return**：落到底部通用归约会把重建再跑一遍
    //（两份 UIState 各自 rebuiltGen 递增——恰好是要消灭的那份重复）。
    c.setSessionStates(reduceSessionStates(c.getSessionStates(), ev, c.getChildLinks().dispatchChild));
    const rebuilt = c.getSessionStates()[ev.sessionId]?.blocks ?? [];
    // 回放的 dispatch 卡带两把键（子会话 id + 调用 id）——childLinksFromBlocks
    // 一次扫出两张映射，这里全量记（与旧实现逐条 recordChildLink 等价）。
    const scanned = childLinksFromBlocks(ev.sessionId, rebuilt);
    let next = c.getChildLinks();
    for (const [childId, parentId] of Object.entries(scanned.childParents)) {
      next = recordChildLink(next, { childId, parentId });
    }
    for (const [did, childId] of Object.entries(scanned.dispatchChild)) {
      next = recordChildLink(next, { childId, parentId: next.childParents[childId] ?? "", dispatchId: did });
    }
    // **运行中派发快照**（running_dispatches）是回放扫不出来的那部分的补集：
    // 正在跑的派发在历史里没有结果提示行、（回放窗口被截时）也可能没有卡——
    // 后端按此刻的运行中登记导出，dispatch_id → 子会话 id 直接记进映射，
    // 后续带归属的子事件按它路由（「进度消失」的修复）。
    for (const d of ev.history.runningDispatches ?? []) {
      if (!d.childSessionId) continue;
      next = recordChildLink(next, {
        childId: d.childSessionId, parentId: ev.sessionId, dispatchId: d.dispatchId,
      });
    }
    c.setChildLinks(next);
    return;
  }
  // ---- 发送缓冲区的自动发送（busy true→false / compacting true→false 边界）----
  if (ev.type === "busy") {
    // 带归属的 busy = 子会话的忙闲：**不记 prevBusy、不触发自动发送**——
    // 子会话跑完不代表主会话空闲（主会话此刻多半还在等 dispatch 结论），
    // 误触发会把队首那条在主会话忙时发出去、被后端以 busy 拒收。子会话自己的
    // 归约照走（双投，下面那行）——只是边界检测这一份跳过。
    if (!ev.dispatchId) {
      const prev = c.getPrevBusy()[ev.sessionId];
      c.setPrevBusy({ ...c.getPrevBusy(), [ev.sessionId]: ev.busy });
      // done/error 与 busy=false 可能同 tick——这里只消费 busy 事件，且只有
      // true→false 的翻转才算边界（false→false 是重播/重复事件）；队首发出
      // 即移除，重复触发空队列无副作用（幂等）。压缩结束后到达的 busy=false
      //（busy 与 compacting 边沿同 tick）也走这里——与 compacting 分支汇到
      // 同一个出口，不双发。
      const head = autoSendPick(prev, ev.busy, c.getSendQueues()[ev.sessionId],
        c.getPrevCompacting()[ev.sessionId], c.getSessionStates()[ev.sessionId]?.compacting);
      if (head) drainQueueHead(c, ev.sessionId);
    }
    c.setSessionStates(reduceSessionStates(c.getSessionStates(), ev, c.getChildLinks().dispatchChild));
    return;
  }
  if (ev.type === "compacting") {
    // 压缩开始/结束信号：带归属（子会话压缩）不触发主会话补发——子会话自己的
    // 归约照走（双投）。主会话的 compacting true→false 也是发信边界：压缩期间
    // 没有 busy 事件，压缩后排队的消息靠它补发（与 busy 边沿同时到不双发——
    // 发出即移除 + 空队列幂等）。prevCompacting 在归约**之前**读（归约后的新值
    // 是这条事件自己的产物，用它判边沿就永远是 false→false）。
    //
    // busy 读会话**真实**的归约态（2026-12 修复，原先是硬编码 false）：busy=true
    // 期间也可能收到 compacting=false（压缩降级序列在轮间结束时逐级到达）——
    // 那时补发会被后端以 busy 拒收、消息丢失（失败不回队）。还忙就不发，等
    // busy 边沿兜。注意在归约**之前**读（归约后读的是这条事件自己的产物，
    // 已与读 prevCompacting 的理由相同）。
    //
    // 已知边界（不改机制）：压缩降级序列每级发一对 compacting 翻转，中间的
    // false 翻转若恰逢 busy 已 false 且队列非空会立即补发，而下一级压缩随即
    // 又置 compacting=true——补发的消息会撞上那级压缩的「压缩期间被改动」
    // 防线让该级作废（消息不丢，浪费一次压缩）。降级序列罕见且手动压缩才是
    // 主要场景，接受。
    if (!ev.dispatchId) {
      const prevCompacting = c.getPrevCompacting()[ev.sessionId];
      c.setPrevCompacting({ ...c.getPrevCompacting(), [ev.sessionId]: ev.compacting });
      const busyNow = c.getSessionStates()[ev.sessionId]?.busy ?? false;
      const head = autoSendPick(undefined, busyNow, c.getSendQueues()[ev.sessionId], prevCompacting, ev.compacting);
      if (head) drainQueueHead(c, ev.sessionId);
    }
    c.setSessionStates(reduceSessionStates(c.getSessionStates(), ev, c.getChildLinks().dispatchChild));
    return;
  }
  if ("sessionId" in ev) {
    let next = reduceSessionStates(c.getSessionStates(), ev, c.getChildLinks().dispatchChild);
    if (ev.type === "approvalChanged" && ev.approval === "auto") {
      next = allowAllPendingConfirms(next, ev.sessionId);
    }
    c.setSessionStates(next);
    // 流式 delta 每秒 60+ 次，不新增会话键：跳过 touch 与全表淘汰扫描，避免热路径空转。
    if (ev.type === "delta") return;
    touch(c, "project", ev.sessionId);
  }
  evict(c, "project");
}

/** 活跃时间戳的防御性刷新（controller 的保留策略槽是后加的——手搭 controller
 *  的旧测试桩没有这些方法，缺席就跳过，不炸事件流）。 */
function touch(c: AgentEventController, space: "project" | "assistant", id: string): void {
  const get = c.getActive;
  if (!get || !c.setActive) return;
  c.setActive(space, touchActivity(get(space), id, Date.now()));
}

/** 淘汰的防御性收口（同上——槽位缺席视为该 controller 不参与淘汰）。 */
function evict(c: AgentEventController, space: "project" | "assistant"): void {
  if (!c.getActive || !c.setActive || !c.getKeep || !c.forgetLoaded) return;
  evictStaleStates(c, space);
}

/** states 表的淘汰 + 配套清理（S3，纯逻辑收口——两个域共用这一份）。
 *
 *  时机：每条事件处理完跑一次（表内条目 ≤ 上限 + 豁免，O(条目) 的扫描可忽略）。
 *  豁免 = keep 集合 ∪ 忙着的会话（busy/pending/streaming/sending——增量流需要
 *  落点）∪ 主域的非空发送队列（队列挂着就淘汰，缓冲的文本会跟着丢）。
 *  无淘汰时不产生任何写（引用不变——不触发无谓的重渲染）。
 *
 *  **淘汰 = 骨架化**（2026-12 会话切换优化批 4）：pruneSessionKeys 的「删键」
 *  升级为「换骨架」（skeletonizeState）——被淘汰条目保留元数据、丢弃时间线，
 *  切回不空窗（详见 state-retention.ts 的骨架注释）。配套清理不变：childLinks/
 *  prevBusy/prevCompacting 仍按原 id 清（骨架态的会话重进走全量装载，回放重建
 *  这两张映射）；forgetLoaded 照发（连接层 loadedSessions 记忆清掉，全量装载）。 */
function evictStaleStates(c: AgentEventController, space: "project" | "assistant"): void {
  if (!c.getActive || !c.setActive) return;
  const states = space === "project" ? c.getSessionStates() : c.getAssistantStates();
  const keep = new Set(c.getKeep?.(space) ?? []);
  // 非空发送队列的会话豁免淘汰（两域同一份队列 map——键域隔离，淘汰 = 队列跟着丢）。
  for (const [id, queue] of Object.entries(c.getSendQueues())) {
    if (queue && queue.length > 0) keep.add(id);
  }
  if (space === "project") {
    keep.add(c.getCurrentId());
  }
  const evicted = evictableSessionIds(states, c.getActive(space), { now: Date.now(), keep });
  if (evicted.length === 0) return;
  // 二阶段淘汰：首次淘汰骨架化（丢弃 blocks 保留元数据）；已是骨架态再次被淘汰时彻底删除键，
  // 防止超 48 会话后每条 delta 重复命中同一批骨架条目引发全量重渲染风暴。
  let changed = false;
  const nextStates = { ...states };
  for (const id of evicted) {
    const prev = states[id];
    if (!prev) continue;
    if (prev.lightweight) {
      delete nextStates[id];
      changed = true;
    } else {
      const slim = skeletonizeState(prev);
      if (slim && slim !== prev) {
        nextStates[id] = slim;
        changed = true;
      } else {
        delete nextStates[id];
        changed = true;
      }
    }
  }
  if (!changed) return;
  const nextActive = pruneActivity(c.getActive(space), evicted);
  const nextLinks = pruneChildLinksFor(c.getChildLinks(), evicted);
  if (space === "project") {
    c.setSessionStates(nextStates);
    c.setChildLinks(nextLinks);
    c.setPrevBusy(pruneSessionKeys(c.getPrevBusy(), evicted));
    c.setPrevCompacting(pruneSessionKeys(c.getPrevCompacting(), evicted));
    c.forgetLoaded?.(evicted);
  } else {
    c.setAssistantStates(nextStates);
    c.setChildLinks(nextLinks);
    c.setPrevAssistantBusy?.(pruneSessionKeys(c.getPrevAssistantBusy?.() ?? {}, evicted));
  }
  c.setActive(space, nextActive);
}

/** sendRejectedBusy 的处理本体（主域/助手域共用——ws 层按 space 分流到两个入口）：
 *  状态自愈 + 消息入队 + 一次性提示，见 handleAgentEvent 主分支的长注释。 */
function handleSendRejectedBusy(
  ev: Extract<AgentEvent, { type: "sendRejectedBusy" }>,
  c: AgentEventController,
  space: "project" | "assistant",
): void {
  const atts = ev.atts && (ev.atts.images.length > 0 || ev.atts.files.length > 0) ? ev.atts : undefined;
  const queue = c.getSendQueues()[ev.sessionId] ?? [];
  // drain 被拒：staged 槽里有这条的原始条目 → 回队首（原顺序保持）；手动直发
  // 被拒：追加到队尾（新的本地 id——先提交的先发）。
  const staged = c.getStagedBusy?.()[ev.sessionId];
  const requeue = staged && staged.text === ev.text ? staged : null;
  if (space === "assistant") {
    // 助手域：busy 位进 assistantStates（与该域事件归约同一个 map）。
    c.setPrevAssistantBusy?.({ ...c.getPrevAssistantBusy?.(), [ev.sessionId]: true });
    c.setAssistantStates(busyRequeueStates(c.getAssistantStates(), ev.sessionId));
  } else {
    c.setPrevBusy({ ...c.getPrevBusy(), [ev.sessionId]: true });
    c.setSessionStates(busyRequeueStates(c.getSessionStates(), ev.sessionId));
  }
  c.setOperationError("会话正忙，消息已排队，空闲后自动发送");
  if (requeue) {
    c.setSendQueues({ ...c.getSendQueues(), [ev.sessionId]: [requeue, ...queue] });
    c.setStagedBusy?.({ ...c.getStagedBusy?.(), [ev.sessionId]: undefined });
    return;
  }
  c.setSendQueues({
    ...c.getSendQueues(),
    [ev.sessionId]: enqueueSendItem(queue, newQueueId(), ev.text, atts),
  });
}

/** 助手域事件处理（assistant.*，space 标记已由 events.ts 打上）。
 *
 * 与主域 handleAgentEvent 的差别只有三点，其余语义**逐条对齐**：
 * ① 归约目标是 assistantStates（独立 map，同一份 reducer）；
 * ② 没有 sessionFocused / 发送缓冲区（助手页签自己持有当前会话 id，
 *    assistant.send 显式寻址——不存在「连接焦点」这个概念）；
 * ③ dispatchStart 同样记 childLinks（run_task 子会话与主域子会话共用同一张
 *    子→父映射——child:<id> 临时视图的反查与双投路由都要用）。 */
function handleAssistantEvent(ev: AgentEvent, c: AgentEventController): void {
  if (ev.type === "sendRejectedBusy") {
    handleSendRejectedBusy(ev, c, "assistant");
    return;
  }
  if (ev.type === "dispatchStart" && ev.childSessionId) {
    c.setChildLinks(recordChildLink(c.getChildLinks(), {
      childId: ev.childSessionId, parentId: ev.sessionId, dispatchId: ev.dispatchId,
    }));
  }
  if (ev.type === "historyLoaded") {
    // 助手会话/助手子会话的历史回放：子→父映射同主域一条纪律——**归约先行，
    // 扫描消费归约产出的 blocks**（两域同一条注释、同一份理由，见
    // handleAgentEvent 的 historyLoaded 分支）。回放的 blocks 属于助手域
    // state——映射记录本身是跨域索引（childLinks），照常进同一张表。
    c.setAssistantStates(reduceSessionStates(c.getAssistantStates(), ev, c.getChildLinks().dispatchChild));
    const rebuilt = c.getAssistantStates()[ev.sessionId]?.blocks ?? [];
    const scanned = childLinksFromBlocks(ev.sessionId, rebuilt);
    let next = c.getChildLinks();
    for (const [childId, parentId] of Object.entries(scanned.childParents)) {
      next = recordChildLink(next, { childId, parentId });
    }
    for (const [did, childId] of Object.entries(scanned.dispatchChild)) {
      next = recordChildLink(next, { childId, parentId: next.childParents[childId] ?? "", dispatchId: did });
    }
    for (const d of ev.history.runningDispatches ?? []) {
      if (!d.childSessionId) continue;
      next = recordChildLink(next, {
        childId: d.childSessionId, parentId: ev.sessionId, dispatchId: d.dispatchId,
      });
    }
    if (next !== c.getChildLinks()) c.setChildLinks(next);
    return;
  }
  let nextAst = reduceSessionStates(c.getAssistantStates(), ev, c.getChildLinks().dispatchChild);
  if (ev.type === "approvalChanged" && ev.approval === "auto") {
    nextAst = allowAllPendingConfirms(nextAst, ev.sessionId);
  }
  c.setAssistantStates(nextAst);
  // ---- 助手域的发送缓冲区自动发送（busy true→false 边界）----
  // sendQueues 直接复用主域那张 map（键域无关——两域会话 id 空间隔离）；边沿判定
  // 与主域同一份 autoSendPick，出口经 drainQueueHead(…, "assistant") 分流到
  // assistant.send。**compacting 边沿不单独补发**（shortcut，与主域的差别）：
  // 助手域不为压缩记边沿基线（prevCompactingAssistant 不引入）——压缩结束后
  // 助手会话必收 busy=false（轮收尾），由 busy 边沿兜住补发；压缩期间入队的
  // 消息会晚一小拍发出，可接受。代价何时升级：真机出现「压缩后排队消息不发」
  // 再给助手域加 compacting 基线。子会话归属纪律与主域同一条：带 dispatchId
  //（run_task 子会话自己的忙闲）不触发父会话补发——误触发会被后端 busy 拒收。
  if (ev.type === "busy" && !ev.dispatchId) {
    const id = ev.sessionId;
    const prev = c.getPrevAssistantBusy?.()[id];
    c.setPrevAssistantBusy?.({ ...c.getPrevAssistantBusy?.(), [id]: ev.busy });
    const head = autoSendPick(prev, ev.busy, c.getSendQueues()[id], undefined, c.getAssistantStates()[id]?.compacting);
    if (head) drainQueueHead(c, id, "assistant");
  }
  if (ev.type === "delta") return;
  if ("sessionId" in ev) touch(c, "assistant", ev.sessionId);
  evict(c, "assistant");
}

/** useAgent 的旁路回调。onAutoSend：缓冲区自动发送的出口——store 判定「该发了」
 *  之后只负责喊一声，真正怎么发（带哪些请求级参数）由调用方（App 的
 *  sendWithOptions）决定，store 不碰发送配置。onSendFailed：发送失败时把附件
 *  装回输入框附件区（文本丢了附件不能丢）。 */
export interface AgentHooks {
  onAutoSend?: (sessionId: string, text: string, atts?: SendAttachments) => void;
  onSendFailed?: (sessionId: string, text: string, atts: SendAttachments) => void;
  /** 助手域缓冲区自动发送的出口（App 接线到 assistant.send——drainQueueHead
   *  按 space 分流到此；走主域 onAutoSend 的 chat.send 寻址助手会话会串域报错）。 */
  onAssistantAutoSend?: (sessionId: string, text: string, atts?: SendAttachments) => void;
}

export function useAgent(source: AgentSource, hooks?: AgentHooks): {
  state: UIState;
  sessionStates: Record<string, UIState>;
  /** 助手域的会话状态表（assistant.* 事件的归约目标——与主域空间隔离）。 */
  assistantStates: Record<string, UIState>;
  /** 子会话 id → 父会话 id（子会话视图标题反查与双投路由的唯一事实源）。 */
  childParents: ChildParents;
  /** dispatch id → 子会话 id（双投归属映射，与 reduceSessionStates 同源——
   *  会话树面板按它反查子会话 state.busy 给运行中的派发行补 spinner）。 */
  dispatchChild: Record<string, string>;
  /** 发送缓冲区（按会话隔离；busy 期间提交的文本在这里排队）。 */
  sendQueues: Record<string, SendQueueItem[]>;
  send: AgentSource["send"];
  resolve: (sessionId: string, id: string, outcome: "allow" | "deny", answer?: string) => void;
  /** 助手域版本的 resolve（两处定格落在 assistantStates——助手会话与它的
   *  run_task 子会话的确认卡都在助手域）。 */
  resolveAssistant: (sessionId: string, id: string, outcome: "allow" | "deny", answer?: string) => void;
  /** 操作错误环形缓冲（最近 50 条带时间戳——设置页「日志」分区的数据源；
   *  提示条从 state.operationError 末条取，行为不变）。 */
  operationErrors: OperationErrorEntry[];
  clearError: () => void;
  reportError: (message: string) => void;
  /** 入队一条缓冲消息（busy/sending 期间 Composer 的 submit 走这里）。
   *  atts = 随消息的附件（按引用入队——发送时要用，不复制 base64）。 */
  enqueueSend: (sessionId: string, text: string, atts?: { images?: ChatSendImage[]; files?: ChatSendFile[] }) => void;
  /** 从缓冲区移除一条（删除 / 编辑取出共用）。 */
  removeQueuedSend: (sessionId: string, id: string) => void;
  /** 把一条移到队首（「直接发送」在忙时按下：本轮结束后第一个发它）。 */
  moveQueuedToFront: (sessionId: string, id: string) => void;
  /** 声明一组「不可淘汰」的会话（S3 保留集合的跨模块入口）：App 喂打开的
   *  子会话标签 + astchild 临时视图；AssistantWorkspace 喂常驻挂载层
   *  （mountedIds + 子会话临时视图）。身份稳定（ref 写入不触发渲染）。 */
  retainSessions: (space: "project" | "assistant", ids: readonly string[]) => void;
} {
  const [sessionStates, setSessionStates] = useState<Record<string, UIState>>({});
  const [assistantStates, setAssistantStates] = useState<Record<string, UIState>>({});
  const [currentId, setCurrentId] = useState("");
  const [operationError, setOperationError] = useState<string | null>(null);
  const [operationErrors, setOperationErrors] = useState<OperationErrorEntry[]>([]);
  const [childLinks, setChildLinks] = useState<ChildLinks>(emptyChildLinks);
  const [sendQueues, setSendQueues] = useState<Record<string, SendQueueItem[]>>({});
  const [, setRevision] = useState(0);

  // ref 镜像：controller 的写口同步刷 ref（同一 tick 内连续事件读到最新值），
  // 渲染期再同步一次（兜住 React 侧其他 setState 路径——如 resolve 的函数式更新）。
  const sessionStatesRef = useRef(sessionStates);
  const assistantStatesRef = useRef(assistantStates);
  const currentIdRef = useRef(currentId);
  const childLinksRef = useRef(childLinks);
  const sendQueuesRef = useRef(sendQueues);
  const prevBusyRef = useRef<Record<string, boolean>>({});
  /** drain 队首的暂存槽（drainQueueHead 写 / sendRejectedBusy 分支读+清——
   *  被 busy 拒收的自动发送按它回队首。纯运行态：ref 直写即可，无需渲染）。 */
  const stagedBusyRef = useRef<Record<string, SendQueueItem | undefined>>({});
  /** 助手域的 busy 边沿基线（per-session，与主域 prevBusy 同一机制、同一 map
   *  形态——键域隔离靠两域会话 id 空间不相交，不另立表）。 */
  const prevAssistantBusyRef = useRef<Record<string, boolean>>({});
  /** 压缩信号的边沿基线（per-session，与 prevBusy 同一套机制）：compacting
   *  true→false 触发缓冲区补发——压缩期间没有 busy 事件，只靠 busy 边沿的话
   *  压缩后排队的消息要等下一次轮结束。 */
  const prevCompactingRef = useRef<Record<string, boolean>>({});
  // ---- 保留策略（S3）----
  // 活跃表与豁免集合都走 ref（事件侧只写不读 React 态；keep 由 App /
  // AssistantWorkspace 每渲染经 retainSessions 批量刷新——ref 写入不触发渲染）。
  const activeRef = useRef<Record<"project" | "assistant", Record<string, number>>>({
    project: {}, assistant: {},
  });
  const keepRef = useRef<Record<"project" | "assistant", Set<string>>>({
    project: new Set(), assistant: new Set(),
  });
  /** 主域淘汰 → 连接层 forgetLoadedSessions（loadedSessions 记忆清账——被淘汰
   *  会话重进时走全量装载）。source 经 ref 桥（与 autoSendRef 同款纪律）：
   *  ref 每渲染同步 source 本体，热换 source 后读到的是当前源——ref 里存的是
   *  source（可测的查证点），闭包在调用时才解引用，不捕获首渲染的 source。 */
  const forgetLoadedSourceRef = useRef(source);
  forgetLoadedSourceRef.current = source;
  const operationErrorsRef = useRef(operationErrors);
  sessionStatesRef.current = sessionStates;
  assistantStatesRef.current = assistantStates;
  currentIdRef.current = currentId;
  childLinksRef.current = childLinks;
  sendQueuesRef.current = sendQueues;
  operationErrorsRef.current = operationErrors;
  /** 自动发送出口（App 的 sendWithOptions）：身份随设置变化，经 ref 进 controller。 */
  const autoSendRef = useRef(hooks?.onAutoSend);
  autoSendRef.current = hooks?.onAutoSend;
  /** 发送失败时把文本与附件装回输入框的出口（App 经 ref 桥接）：文本与附件
   *  一起回——用户改完重发不该重打一遍全文。 */
  const sendFailedRef = useRef(hooks?.onSendFailed);
  sendFailedRef.current = hooks?.onSendFailed;
  /** 助手域自动发送出口（App 接线到 assistant.send——与 onAutoSend 同款 ref 桥）。 */
  const assistantAutoSendRef = useRef(hooks?.onAssistantAutoSend);
  assistantAutoSendRef.current = hooks?.onAssistantAutoSend;

  // controller 只建一次：setters（useState 的）与 refs 都身份稳定。
  const controllerRef = useRef<AgentEventController | null>(null);
  if (controllerRef.current === null) {
    controllerRef.current = {
      getCurrentId: () => currentIdRef.current,
      getSessionStates: () => sessionStatesRef.current,
      getAssistantStates: () => assistantStatesRef.current,
      getChildLinks: () => childLinksRef.current,
      getSendQueues: () => sendQueuesRef.current,
      getPrevBusy: () => prevBusyRef.current,
      getPrevCompacting: () => prevCompactingRef.current,
      getActive: (space) => activeRef.current[space],
      setActive: (space, next) => { activeRef.current[space] = next; },
      getKeep: (space) => keepRef.current[space],
      setKeep: (space, ids) => {
        const prev = keepRef.current[space];
        const next = new Set(ids);
        const same = prev.size === next.size && [...next].every((id) => prev.has(id));
        if (!same) keepRef.current[space] = next;
      },
      forgetLoaded: (ids) => forgetLoadedSourceRef.current?.forgetLoadedSessions?.(ids),
      setCurrentId: (id) => { currentIdRef.current = id; setCurrentId(id); },
      setSessionStates: (next) => { sessionStatesRef.current = next; setSessionStates(next); },
      setAssistantStates: (next) => { assistantStatesRef.current = next; setAssistantStates(next); },
      setOperationError: (message) => {
        // 写点收敛（2026-12 错误日志查看器）：提示条置末条 + 环形缓冲追加，
        // 同一 tick 内连续事件读 ref——写口先刷 ref 再 setState。
        operationErrorsRef.current = pushOperationError(operationErrorsRef.current, message);
        setOperationErrors(operationErrorsRef.current);
        setOperationError(message);
      },
      clearOperationError: () => setOperationError(null),
      getOperationErrors: () => operationErrorsRef.current,
      bumpRevision: () => setRevision((n) => n + 1),
      setChildLinks: (next) => { childLinksRef.current = next; setChildLinks(next); },
      setSendQueues: (next) => { sendQueuesRef.current = next; setSendQueues(next); },
      setPrevBusy: (next) => { prevBusyRef.current = next; },
      setPrevCompacting: (next) => { prevCompactingRef.current = next; },
      getPrevAssistantBusy: () => prevAssistantBusyRef.current,
      setPrevAssistantBusy: (next) => { prevAssistantBusyRef.current = next; },
      getStagedBusy: () => stagedBusyRef.current,
      setStagedBusy: (next) => { stagedBusyRef.current = next; },
      autoSend: (sessionId, text, atts) => autoSendRef.current?.(sessionId, text, atts),
      autoSendAssistant: (sessionId, text, atts) => assistantAutoSendRef.current?.(sessionId, text, atts),
      sendFailed: (sessionId, text, atts) => sendFailedRef.current?.(sessionId, text, atts),
      reset: () => {
        controllerRef.current?.setSessionStates({});
        controllerRef.current?.setAssistantStates({});
        controllerRef.current?.setCurrentId("");
        setOperationError(null);
        // 重挂订阅（source 变化）清运行态：环形缓冲一并清——缓冲是本连接的
        // 运行态（换后端 = 旧后端的错误历史作废），与 operationError 同语义。
        operationErrorsRef.current = [];
        setOperationErrors([]);
        controllerRef.current?.setPrevBusy({});
        controllerRef.current?.setPrevCompacting({});
        controllerRef.current?.setPrevAssistantBusy?.({});
        controllerRef.current?.setStagedBusy?.({});
        // 换后端/重置源时同步清掉旧主机的发送队列与父子会话映射，防止跨主机泄漏。
        controllerRef.current?.setSendQueues({});
        controllerRef.current?.setChildLinks(emptyChildLinks());
        // 保留策略的运行态一并清：新连接的新会话空间（换后端 = 旧会话 id 作废）。
        activeRef.current = { project: {}, assistant: {} };
        keepRef.current = { project: new Set(), assistant: new Set() };
      },
    };
  }
  const controller = controllerRef.current;

  useEffect(() => {
    controller.reset();
    return source.subscribe((ev) => handleAgentEvent(ev, controller));
  }, [source, controller]);

  const state = useMemo(
    () => ({
      ...(sessionStates[currentId] ?? initial),
      currentId,
      operationError,
    }),
    [sessionStates, currentId, operationError],
  );
  const send = useCallback((sessionId: string, text: string, opts?: SendOptions) => source.send(sessionId, text, opts), [source]);
  const resolve = useCallback((sessionId: string, id: string, outcome: "allow" | "deny", answer?: string) => {
    const all = controller.getSessionStates();
    const base = all[sessionId] ? all : { ...all, [sessionId]: { ...initial, currentId: sessionId } };
    controller.setSessionStates(resolveConfirmEverywhere(base, id, outcome, answer));
  }, [controller]);
  // 助手域版本：确认 id 在助手域可能是跨会话的（父会话卡 + 子会话双投 state 各
  // 一份）——resolveConfirmEverywhere 按持有者逐个定格，跨会话两处同时收口。
  const resolveAssistant = useCallback((sessionId: string, id: string, outcome: "allow" | "deny", answer?: string) => {
    void sessionId; // 参数保留与主域 resolve 同形（调用点一致）；定格按持有者扫全表
    controller.setAssistantStates(resolveConfirmEverywhere(controller.getAssistantStates(), id, outcome, answer));
  }, [controller]);
  const clearError = useCallback(() => setOperationError(null), []);
  const reportError = useCallback((message: string) => controller.setOperationError(message), [controller]);
  const enqueueSend = useCallback((sessionId: string, text: string, atts?: { images?: ChatSendImage[]; files?: ChatSendFile[] }) => {
    if (!sessionId || (!text && !(atts?.images?.length || atts?.files?.length))) return;
    controller.setSendQueues({
      ...controller.getSendQueues(),
      [sessionId]: enqueueSendItem(controller.getSendQueues()[sessionId] ?? [], newQueueId(), text, atts),
    });
  }, [controller]);
  const removeQueuedSend = useCallback((sessionId: string, id: string) => {
    controller.setSendQueues({
      ...controller.getSendQueues(),
      [sessionId]: removeQueuedSendItem(controller.getSendQueues()[sessionId] ?? [], id),
    });
  }, [controller]);
  const moveQueuedToFront = useCallback((sessionId: string, id: string) => {
    controller.setSendQueues({
      ...controller.getSendQueues(),
      [sessionId]: moveQueuedToFrontItem(controller.getSendQueues()[sessionId] ?? [], id),
    });
  }, [controller]);
  /** S3 保留集合的跨模块入口：批量刷新豁免集合 + 活跃时间戳（豁免的会话顺手
   *  视为「刚活跃」——挂在标签条上本身就是访问）。 */
  const retainSessions = useCallback((space: "project" | "assistant", ids: readonly string[]) => {
    controller.setKeep?.(space, ids);
    const get = controller.getActive;
    if (get && controller.setActive) controller.setActive(space, touchActivityMany(get(space), ids, Date.now()));
  }, [controller]);
  return {
    state,
    sessionStates,
    assistantStates,
    childParents: childLinks.childParents,
    /** dispatch id → 子会话 id（store 维护的归属映射——会话树面板按它取
     *  子会话自己的 state.busy，不新增请求；见 reduceSessionStates 同一映射）。 */
    dispatchChild: childLinks.dispatchChild,
    sendQueues,
    send,
    resolve,
    resolveAssistant,
    operationErrors,
    clearError,
    reportError,
    enqueueSend,
    removeQueuedSend,
    moveQueuedToFront,
    retainSessions,
  };
}
