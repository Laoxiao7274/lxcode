// 手动压缩（chat.compact）：请求类失败进一次性提示（不动 blocks）；没有可压
// 收益时给一句人话原因（不是错误——历史还太短是正常态）。压缩成功由
// chat.compacted 事件渲染标记块。
// 审查 M5 前端重构：从 App.tsx 纯移动，语义零改动。
//
// **进行中要有反馈（2026-12 用户报「点了没反应」）**：压缩要同步等一次摘要调用
//（大会话 10~30s，chat.compact 在 HEAVY_METHODS 里放宽到 30s 就是佐证），期间
// 完全无反馈 = 用户以为按钮坏了。compacting state 驱动两处 UI：
//  - ContextIndicator 的按钮（spinner + 「压缩中…」+ 禁用——防重复点击）；
//  - Composer 上方的 op-notice 状态条（/compact 斜杠命令与按钮共用同一条链路，
//    入口在哪触发都能看到）。
//
// **「超时但成功」的尾巴（2026-12 用户报「压缩失败: 请求超时」）**：call 的超时
// 只 reject 前端请求、**不 abort 后端**——后端 Compact 用 context.Background()
// 没有 deadline，30s（现在是独立 5 分钟档）超时后它仍会继续跑完摘要并广播
// chat.compacted。所以超时不能定死失败：发请求前先订阅事件流，超时后监听仍存活
//（兜底窗口 = 压缩超时档同额度），chat.compacted 随后到达就认账为成功并重拉历史
//（检查点卡落位），否则如实提示「仍在后台进行」。重入闸（inFlight）在超时路径上
// 保持到事件到达或兜底过期——不然用户重试会触发第二次全量 prefill（双倍等待）。
import { useCallback, useEffect, useRef, useState } from "react";
import type { AgentSource, CompactOutcome } from "../shared/types";
import { COMPACT_TIMEOUT_MS } from "../agent/ws/connection";

/** 超时后的兜底窗口：与 chat.compact 的请求超时同额度（后端没有 deadline，
 *  正常情况下「超时 + 后端跑完剩余时间」不会超过请求档的两倍；取同档值已是
 *  宽裕的兜底）。期间 inFlight 保持、chat.compacted 到达即认账成功。 */
const COMPACT_TAIL_GRACE_MS = COMPACT_TIMEOUT_MS;

export function useCompaction({ source, currentId, reportError, reloadHistory, compact }: {
  source: AgentSource;
  currentId: string;
  reportError: (message: string) => void;
  /** 压缩成功后重拉历史（落位检查点卡）：压缩把历史前缀换成了摘要检查点，而
   *  chat.compacted 事件只是往**时间线末尾**插一张标记块——被压缩的旧气泡还挂在
   *  屏上、检查点卡也不在其语义位置（前缀处）。重拉后历史应答的 checkpoints 让
   *  检查点卡落到正确位置、旧气泡从时间线消失。缺席（演示源）= 不重拉，行为同旧。 */
  reloadHistory?: (sessionId: string) => Promise<void>;
  /** 压缩入口（缺省 = 主域 source.compact——chat.compact）：助手域传
   *  assistant.compact（assistant.* 方法域——chat.compact 寻址助手会话会串域
   *  报错）。事件认账口不受影响：assistant.compacted 经 events.ts 归一成
   *  chat.compacted 等价事件，subscribe 按 sessionId 匹配照常命中。 */
  compact?: (sessionId: string) => Promise<CompactOutcome>;
} = { currentId: "", source: undefined as unknown as AgentSource, reportError: () => {} }) {
  const doCompact = compact ?? ((id: string) => source.compact(id));
  /** 按会话隔离压缩中状态与重入闸：切去别的会话不会串显「压缩中…」或被锁住。 */
  const [compactingBySession, setCompactingBySession] = useState<Record<string, boolean>>({});
  const inFlightMap = useRef<Map<string, () => void>>(new Map());
  useEffect(() => {
    const map = inFlightMap.current;
    return () => {
      for (const cleanup of map.values()) cleanup();
      map.clear();
    };
  }, []);

  const setSessionCompacting = useCallback((sid: string, active: boolean) => {
    setCompactingBySession((prev) => {
      if (Boolean(prev[sid]) === active) return prev;
      if (!active) {
        const next = { ...prev };
        delete next[sid];
        return next;
      }
      return { ...prev, [sid]: true };
    });
  }, []);

  const handleCompact = useCallback(async () => {
    const sid = currentId;
    if (!sid || inFlightMap.current.has(sid)) return;
    setSessionCompacting(sid, true);

    let settled = false;
    let unsubscribe: (() => void) | null = null;
    let tailTimer: ReturnType<typeof setTimeout> | null = null;
    const cleanup = () => {
      if (unsubscribe) { unsubscribe(); unsubscribe = null; }
      if (tailTimer) { clearTimeout(tailTimer); tailTimer = null; }
    };
    const release = () => {
      cleanup();
      inFlightMap.current.delete(sid);
      setSessionCompacting(sid, false);
    };
    inFlightMap.current.set(sid, cleanup);
    const finishSuccess = async () => {
      if (reloadHistory) {
        try {
          await reloadHistory(sid);
        } catch (e) {
          reportError(`压缩完成，但刷新历史失败: ${e instanceof Error ? e.message : String(e)}`);
        }
      }
    };
    unsubscribe = source.subscribe((ev) => {
      if (settled || ev.type !== "compacted" || ev.sessionId !== sid) return;
      settled = true;
      release();
      void finishSuccess();
    });

    let keepGate = false;
    try {
      const res = await doCompact(sid);
      settled = true;
      cleanup();
      if (!res.compacted) {
        reportError(res.reason ?? "没有可压缩的历史");
        return;
      }
      await finishSuccess();
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      if (msg === "请求超时") {
        keepGate = true;
        tailTimer = setTimeout(() => {
          tailTimer = null;
          release();
          reportError("压缩等待超时，后端可能仍在进行；完成后压缩标记块会出现在时间线（可刷新会话确认）");
        }, COMPACT_TAIL_GRACE_MS);
        reportError("压缩仍在后台进行（大会话摘要耗时较长），完成后会自动出现在时间线");
        return;
      }
      settled = true;
      cleanup();
      reportError(`压缩失败: ${msg}`);
    } finally {
      if (!keepGate) {
        release();
      }
    }
  }, [source, doCompact, reportError, currentId, reloadHistory, setSessionCompacting]);
  const handleCompactClick = useCallback(() => { void handleCompact(); }, [handleCompact]);
  return { handleCompact, handleCompactClick, compacting: Boolean(compactingBySession[currentId]) };
}
