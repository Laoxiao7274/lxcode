// 「上翻到顶：先补后端历史，再扩本地窗口」（主时间线与子会话页**共用**）。
//
// 为什么需要这一层（2026-12 装载性能）：首屏只拉**尾部窗口**（chat.history 的
// tail=HISTORY_TAIL，见 agent/ws/history-snapshot.ts）。用户上翻越过这份窗口的
// 头部之后，本地扩窗就没有更早的块可挂了——必须按 before_seq 向后端要更早一页
// （协议 ChatHistoryParams.before_seq + tail，应答带 has_more/first_seq）。
//
// 四条语义：
// ① **顺序**：还有后端历史就先补一页；补不到（已经到头 / 没有分页能力）才扩
//    本地窗口。反过来做的话，一次上翻会先白扩一批不存在的窗口（没有新块，
//    视口不动），用户感觉「滑了没反应」。
// ② **滚动锚定复用 useWindowedHistory 的同一套**：分页请求发出前记 scrollTop/
//    scrollHeight（captureAnchor），应答经 historyLoaded 前插进时间线后，由那个
//    hook 的 useLayoutEffect 按高度差补回 scrollTop——**在绘制前**，视口内容不动。
//    分页是异步的，所以锚点必须在请求前记（不能等应答）。
// ③ **在途锁 + 冷却**：滚动触发的调用可能同一批里连发（IO 交叉进出 / 布局
//    重评）——不锁就是一次上滑连发好几页（与 WindowSentinel 同一条纪律）。
// ④ **失败必须收敛**：请求失败 = 这一页没补上，但**不能**把 historyMore 误置
//    false（那等于宣布"已经到头"）；锁在 finally 里释放，用户再滑一次可以重试。
//    失败时丢弃锚点：没有前插发生，留着它会让下一次无关的布局变化错补一次。
import { useCallback, useRef } from "react";
import type { AgentSource } from "../../shared/types";

/** 同一批里的重复触发在这个时间窗内被吞掉（毫秒）。与 WindowSentinel 的
 *  REARM_MS 同量级：一帧 IO 回调 + 一次布局重评都在 120ms 内。 */
const REARM_MS = 120;

export function useLoadOlderHistory(opts: {
  /** 会话 id（主会话 / 子会话——同一个 chat.history 方法，按 id 寻址）。 */
  sessionId: string;
  source: AgentSource;
  /** 后端还有更早的历史（state.historyMore——只有 before_seq 应答会置真）。 */
  hasMore: boolean;
  /** 已装载历史里最旧一条消息的 seq（下一次 before_seq 的 anchor；0 = 没有）。 */
  firstSeq: number;
  /** 本地已加载但被窗口化隐藏的块数（优先展开本地块，再向后端要更早一页）。 */
  hidden?: number;
  /** 本地扩窗（优先展开本地窗口）。 */
  expand: () => void;
  /** 记滚动锚点（请求发出前；见 useWindowedHistory 的 captureAnchor）。 */
  captureAnchor: () => void;
  /** 丢弃锚点（请求失败、没有前插发生）。 */
  clearAnchor: () => void;
  /** 自定义装载器（缺省 = source.historyBefore）。 */
  load?: (beforeSeq: number) => Promise<void>;
  /** front-insert 信号（分页成功后调——useWindowedHistory 的 markPagedInsert）。 */
  markPagedInsert?: () => void;
}) {
  const { sessionId, source, hasMore, firstSeq, hidden = 0, expand, captureAnchor, clearAnchor, load, markPagedInsert } = opts;
  const latest = useRef({ sessionId, source, hasMore, firstSeq, hidden, expand, captureAnchor, clearAnchor, load, markPagedInsert });
  latest.current = { sessionId, source, hasMore, firstSeq, hidden, expand, captureAnchor, clearAnchor, load, markPagedInsert };
  /** 按 sessionId 隔离在途锁：切到别的会话不会被旧会话未完成的分页请求卡死。 */
  const inflightBySession = useRef<Map<string, boolean>>(new Map());
  const lastAt = useRef(-1e9);

  const loadOlder = useCallback(() => {
    const now = performance.now();
    const cur = latest.current;
    const sid = cur.sessionId;
    if (now - lastAt.current < REARM_MS) return;
    // ① 优先展开本地窗口内已装载但隐藏的块（零网络请求、瞬时响应）
    if (cur.hidden > 0) {
      lastAt.current = now;
      cur.expand();
      return;
    }
    if (inflightBySession.current.get(sid)) return;
    const loader = cur.load ?? (cur.source.historyBefore
      ? (seq: number) => cur.source.historyBefore!(cur.sessionId, seq)
      : null);
    if (!cur.hasMore || cur.firstSeq <= 0 || !loader) {
      cur.expand();
      return;
    }
    inflightBySession.current.set(sid, true);
    lastAt.current = now;
    cur.captureAnchor();
    void loader(cur.firstSeq)
      .then(() => {
        if (latest.current.sessionId === sid) {
          latest.current.markPagedInsert?.();
        }
      })
      .catch(() => {
        if (latest.current.sessionId === sid) {
          latest.current.clearAnchor();
        }
        lastAt.current = performance.now();
      })
      .finally(() => {
        inflightBySession.current.delete(sid);
      });
  }, []);

  return loadOlder;
}

/** 顶部哨兵的文案：有本地隐藏块优先提示本地，再提示向后端加载更早一页。 */
export function loadOlderLabel(hasMore: boolean, hidden: number): string {
  if (hidden > 0) return `前面还有 ${hidden} 条…`;
  if (hasMore) return "加载更早的历史…";
  return "已加载全部历史";
}
