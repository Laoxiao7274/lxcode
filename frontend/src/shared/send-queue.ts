// 发送缓冲区（体验修复批次 5）：busy 时 chat.send 会被后端拒收（ErrBusy，
// 消息不入历史），而 Composer 先清空输入框——被拒的文本就丢了。缓冲区把
// busy 期间提交的文本**排进队列**，等会话空闲（busy true→false）再逐条发出。
//
// 独立于 reduce 流的原因：归约流是「事件重放安全」的（同一条事件重复归约
// 幂等），而队列是**用户操作态**——入队/删除/置顶是本地动作，不是后端事实，
// 混进归约会被事件重放或会话切换搅乱。所以它按 sessionId 键独立存放，
// 生命周期 = 应用会话（页面刷新丢失，可接受：没发出去的话本来也没落库）。
//
// 本文件全部是纯函数（无 React、无 I/O）——队列的每一步变换都可单测。

import type { ChatSendFile, ChatSendImage } from "./types";
import { CODE_BUSY } from "./protocol-codes";

/** 队列条目：本地生成的 id（删除/置顶/直接发送的寻址凭据）+ 原文 + 附件。
 *
 *  附件（图片批次 B）：busy 时带图/带文件的消息入队必须**携带附件**，否则
 *  自动发出时附件就丢了。images/files 与 SendOptions 同形，且**引用同一数组**
 *  ——base64 在队列里是必须的（发送要用），但绝不复制多份。 */
export interface SendQueueItem {
  id: string;
  text: string;
  images?: ChatSendImage[];
  files?: ChatSendFile[];
}

/** 本地 id：单调计数器（同毫秒多次入队也不撞；不引 crypto 依赖）。 */
let queueSeq = 0;
export function newQueueId(): string {
  queueSeq += 1;
  return `q-${Date.now().toString(36)}-${queueSeq}`;
}

/** 入队（追加到尾部——先提交的先发）。附件按引用携带（不复制）。 */
export function enqueueSend(
  queue: SendQueueItem[],
  id: string,
  text: string,
  atts?: { images?: ChatSendImage[]; files?: ChatSendFile[] },
): SendQueueItem[] {
  const item: SendQueueItem = { id, text };
  if (atts?.images?.length) item.images = atts.images;
  if (atts?.files?.length) item.files = atts.files;
  return [...queue, item];
}

/** 从队列移除一条（删除 / 编辑取出 / 发出后的清理共用）。没有该 id 时原样返回。 */
export function removeQueuedSend(queue: SendQueueItem[], id: string): SendQueueItem[] {
  const next = queue.filter((item) => item.id !== id);
  return next.length === queue.length ? queue : next;
}

/** 把一条移到队首（「直接发送」在忙时按下：本轮结束后第一个发它）。没有该 id 时原样返回。 */
export function moveQueuedToFront(queue: SendQueueItem[], id: string): SendQueueItem[] {
  const item = queue.find((entry) => entry.id === id);
  if (!item) return queue;
  return [item, ...removeQueuedSend(queue, id)];
}

/** 队首（下一条该发的）；空队列返回 null。 */
export function queuedHead(queue: SendQueueItem[] | undefined): SendQueueItem | null {
  return queue && queue.length > 0 ? queue[0] : null;
}

// ---- 两处 UI 决策门（纯函数——Composer 的 submit 与队列的「直接发送」都驱动
// 真实现，测试直接驱动同一份判定，不复刻副本）----

/** Composer submit 的去向：send = 正常发送路径（乐观气泡照常）；queue = 入发送
 *  缓冲区（busy/sending/压缩中——这些窗口里后端都会拒收或作废 chat.send）；
 *  none = 不发（空文本/锁定视图/斜杠命令——命令由面板接管，不进对话流）。
 *  hasQueue = 调用方接了缓冲区（onQueue 传了）；没接的调用方保持旧语义：忙时不发。
 *  hasAttachments = 输入框里挂了附件（图片批次 B）：只附件没文本也允许发送
 *  （后端把附件落盘并以「[附件]」行充当消息正文）——锁定与斜杠命令的门不变。
 *  compacting = 历史压缩进行中（chat.compacting 事件归约态）：压缩改写历史，
 *  这期间发出的 chat.send 会撞「压缩期间被改动」防线让整次压缩作废（prefill
 *  白跑）——与 busy 同判：入队，等 compacting=false 边界再发。 */
export type SubmitRoute = "send" | "queue" | "none";
export function routeSubmit(opts: {
  text: string;
  busy: boolean;
  sending: boolean;
  locked: boolean;
  hasQueue: boolean;
  hasAttachments?: boolean;
  compacting?: boolean;
}): SubmitRoute {
  if ((!opts.text && !opts.hasAttachments) || opts.locked) return "none";
  if (opts.text.startsWith("/")) return "none";
  if (opts.busy || opts.sending || Boolean(opts.compacting)) return opts.hasQueue ? "queue" : "none";
  return "send";
}

/** 发送被后端以 busy 拒收的判定（纯函数——ws 层的 catch 与测试共用一份）。
 *
 *  **优先判协议 code**（后端 errorCode：ErrBusy / ErrPendingConfirm / 子会话
 *  派发中拦截三类 busy 语义同 CodeBusy=1003，见 internal/server/session_ops.go
 *  与 dispatch_chat/dispatch_assistant 的 busyChildAnywhere 拦截）；调用方把
 *  RpcError 的 err.code 传进来。**文案匹配留作老后端兼容回落**：Error 未带
 *  code（旧版本后端）时才退回匹配两个 busy 拒绝源文案（`agent.ErrBusy`
 *  「会话正在生成中」与 busyChildAnywhere「正在派发中」）——两套判定并存，
 *  code 命中与文案命中任一即 busy。
 *
 *  刻意**不匹配**「有挂起的确认」文案：那是会话切换（switchGuardLocked）的
 *  拒绝源，send 路径不会返回它；且确认挂起时入队会让消息在裁决后立即发出，
 *  与用户当时的意图脱节——该场景保持既有报错行为。（注意 ErrPendingConfirm
 *  在后端也映射 CodeBusy，但 send 路径不会返回它，code 判定不受影响。） */
export function isBusySendRejection(error: unknown): boolean {
  const code = (error as { code?: unknown } | null | undefined)?.code;
  if (typeof code === "number" && code === CODE_BUSY) return true;
  // 老后端回落：Error 未带 code（或非 RpcError）时按文案判定。
  if (code !== undefined) return false; // 带 code 但不是 busy → 不是 busy 拒绝
  const message = typeof error === "string" ? error : (error as Error | undefined)?.message ?? "";
  return message.includes("会话正在生成中") || message.includes("正在派发中");
}

/** 队列条目「直接发送」的去向：send-now = 会话空闲，立即按正常路径发送；
 *  to-front = 忙（或发送中/压缩中——这些窗口里后端同样拒收），把该条置顶等本轮结束。 */
export function queueSendAction(opts: { busy: boolean; sending: boolean; compacting?: boolean }): "send-now" | "to-front" {
  return opts.busy || opts.sending || Boolean(opts.compacting) ? "to-front" : "send-now";
}

/** 自动发送的**触发判定**（store 订阅层调用——绝不在归约器里做副作用）。
 *
 *  触发条件全部满足才发：
 *  - 这是一条 busy 或 compacting 事件（事件翻转是「可以发下一条」的权威信号）；
 *  - busy：该会话 busy 由 true → false（false → false 是重播/重复事件）；
 *  - compacting：压缩结束（compacting true → false）也是发信边界——压缩期间
 *    没有 busy 事件（手动压缩不持 busy），只靠 busy 边沿的话压缩后排队的消息
 *    要等到下一次轮结束才发。busy 边沿与 compacting 边沿同时到时只发一次
 *    （两条路径汇到同一个「该发了」出口，发出即移除、空队列幂等）；
 *  - 队列非空。
 *
 *  **不看当前活跃会话**（2026-12 修复）：store 的订阅收到的是全部会话的事件
 *  （reduceSessionStates 对所有会话归约），轮次边界对后台会话同样权威——
 *  排队消息的发出必须与「用户正在看哪个会话」解耦（后台会话的轮一结束，
 *  队首立即发出，不等用户切回去）。
 *
 *  返回该发出的队首条目（调用方负责发出并把它从队列移除——发出即移除，
 *  重复触发时空队列无副作用）；返回 null = 不触发。 */
export function autoSendPick(
  prevBusy: boolean | undefined,
  busy: boolean,
  queue: SendQueueItem[] | undefined,
  prevCompacting?: boolean,
  compacting?: boolean,
): SendQueueItem | null {
  const busyEdge = prevBusy === true && busy === false;
  const compactingEdge = prevCompacting === true && compacting === false;
  if (busyEdge) return queuedHead(queue);
  // compacting 边沿只在**当前不忙**时才发：自动压缩发生在轮间（busy=true 中），
  // 那时 compacting=false 到达也不能发（后端 busy 会拒收）——等轮次边界的
  // busyEdge 兜（busy 与 compacting 边沿同 tick 时走上面那支，不双发）。
  if (compactingEdge && !busy) return queuedHead(queue);
  return null;
}
