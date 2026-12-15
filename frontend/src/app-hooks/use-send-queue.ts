// 发送缓冲区（体验修复批次 5）：busy 时提交的消息在这里排队。
// 审查 M5 前端重构：从 App.tsx 纯移动，语义零改动。
//
// submit 入队走 Composer 的 onQueue（→ enqueueSend，仍在 AppBody——它直通
// store）；这里管队列条目的三个动作与一次性提示：
// 编辑 = 取出回填输入框（改完再发，或再入队）；删除 = 移除；直接发送 =
// 空闲立即按正常路径发（乐观气泡照常），忙时把该条置顶等本轮结束。
import { useCallback, useEffect, useRef, useState } from "react";
import { queueSendAction, type SendQueueItem } from "../shared/send-queue";
import type { SendAttachments } from "../shared/types";

/** 队列条目的附件形态（与发送参数同构——按引用共享，不复制 base64）。 */
function attsOf(item: SendQueueItem): SendAttachments | undefined {
  return item.images?.length || item.files?.length
    ? { images: item.images ?? [], files: item.files ?? [] }
    : undefined;
}

/** 发送缓冲区条目的三个动作（编辑/删除/直接发送）+ 一次性提示。 */
export function useSendQueue({ sendQueues, currentId, removeQueuedSend, moveQueuedToFront, injectDraft, sendWithOptions, busy, sending, compacting = false }: {
  sendQueues: Record<string, SendQueueItem[]>;
  currentId: string;
  removeQueuedSend: (sessionId: string, id: string) => void;
  moveQueuedToFront: (sessionId: string, id: string) => void;
  /** 队列「编辑」把文本/附件装回输入框：注入当前会话的草稿（文本 + 附件记账
   *  一并落——原实现就是 injectDraft 一处写两份语义）。 */
  injectDraft: (sid: string, text: string, atts?: SendAttachments) => void;
  sendWithOptions: (text: string, atts?: SendAttachments) => void;
  busy: boolean;
  sending: boolean;
  /** 压缩进行中（会话级归约态）：与 busy 同判——压缩期间后端会作废并发的
   *  chat.send，「直接发送」也走置顶（等 compacting=false 边界补发）。 */
  compacting?: boolean;
}) {
  // 一次性提示（「已置顶，本轮结束后立即发送」）——按会话归属，4s 自动消失，切会话不串台。
  const [queueNoticeState, setQueueNoticeState] = useState<{ sid: string; text: string } | null>(null);
  const queueNoticeTimerRef = useRef<number | null>(null);
  const flashQueueNotice = useCallback((sid: string, text: string) => {
    setQueueNoticeState({ sid, text });
    if (queueNoticeTimerRef.current !== null) window.clearTimeout(queueNoticeTimerRef.current);
    queueNoticeTimerRef.current = window.setTimeout(() => setQueueNoticeState(null), 4000);
  }, []);
  useEffect(() => () => {
    if (queueNoticeTimerRef.current !== null) window.clearTimeout(queueNoticeTimerRef.current);
  }, []);
  const queueNotice = queueNoticeState?.sid === currentId ? queueNoticeState.text : "";

  const handleQueueEdit = useCallback((id: string) => {
    const item = sendQueues[currentId]?.find((entry) => entry.id === id);
    if (!item) return;
    removeQueuedSend(currentId, id);
    // 附件随文本一并装回输入框（图片批次 B：编辑 = 文本 + 附件都回 Composer）
    injectDraft(currentId, item.text, attsOf(item));
  }, [sendQueues, currentId, removeQueuedSend, injectDraft]);

  const handleQueueDelete = useCallback((id: string) => {
    removeQueuedSend(currentId, id);
  }, [currentId, removeQueuedSend]);

  const handleQueueSend = useCallback((id: string) => {
    const item = sendQueues[currentId]?.find((entry) => entry.id === id);
    if (!item) return;
    // 附件按引用透传（队列条目与发送参数共享同一数组——不复制 base64）
    // 去向判定在 send-queue.ts 的 queueSendAction（纯函数，测试直测同一份）：
    // 空闲 → 立即按正常路径发（乐观气泡照常）；忙/发送中/压缩中 → 置顶（自动
    // 发送在 busy true→false 或 compacting true→false 边界先发它）+ 一次性提示。
    if (queueSendAction({ busy, sending, compacting }) === "send-now") {
      removeQueuedSend(currentId, id);
      sendWithOptions(item.text, attsOf(item));
      return;
    }
    moveQueuedToFront(currentId, id);
    flashQueueNotice(currentId, "当前会话正在生成，已置顶，本轮结束后立即发送");
  }, [sendQueues, currentId, busy, sending, compacting, removeQueuedSend, sendWithOptions, moveQueuedToFront, flashQueueNotice]);

  /** 当前会话的队列（Composer 直读）。 */
  const currentQueue = sendQueues[currentId] ?? [];

  return { queueNotice, handleQueueEdit, handleQueueDelete, handleQueueSend, currentQueue };
}
