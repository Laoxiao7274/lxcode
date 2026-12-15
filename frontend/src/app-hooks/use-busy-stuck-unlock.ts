// 假忙自愈口（2026-12 busy 假死链的前端受控覆盖链——主域与助手域共用一份实现）：
//
// 背景：内核的流式 idle 看门狗（turn.go）是治本，但**已经**卡死的会话（旧版本
// 后端 / 后端还没升级）本地 busy 位会永久卡 true——发送全被后端 ErrBusy 拒绝
//（opError 4s 一闪而过）或静默进发送缓冲区假等，用户感知「怎么发都没用」。
// 这里给一个受控自愈口：本地 busy 持续超过阈值（BUSY_STUCK_MS，10 分钟）→
// 先重拉快照（后端事实源，绝不盲改）→ 快照确认 busy=false → busyOverride
// 覆盖本地位 + 提示。
//
// 快照说 busy=true（真在跑）则不动——真忙拉长是合法的（长任务/压缩），只重置
// 计时基线继续等。判定依据 busySince（wire busy_since，开轮时刻）：有就以它为准
//（多端一致），缺席回落本地记录的 busy 进入时刻。
//
// 两个出口（语义一致，先重拉确认再覆盖）：
//   - 自动自愈：过阈值由 effect 触发一次对账（busyStuckCheckedRef 防重入）；
//   - 手动「强制解锁」：stuck（可疑忙的可视入口）时 UI 显示按钮，forceUnlock
//     走同一条覆盖链。
// 解锁只翻本地位（busyOverride 本地事件，不经后端、不发取消）——后端若真在跑，
// 后续事件照常到达并覆盖。
import { useCallback, useEffect, useRef, useState } from "react";
import { BUSY_STUCK_MS, busySinceMs } from "../shared/busy-stuck";

export function useBusyStuckUnlock({
  sessionId,
  busy,
  busySince,
  snapshot,
  override,
  notify,
}: {
  /** 目标会话 id（空串 = 未选择，钩子不启动）。 */
  sessionId: string;
  busy: boolean;
  /** wire busy_since（开轮时刻）——有则以服务端时刻为准。 */
  busySince?: string;
  /** 快照确认入口（后端事实源）：resolve **该会话此刻真实忙闲**（true = 真在跑）。
   *  主域 = AgentSource.sessionBusy（chat.history 只读）；助手域 = assistant.history
   *  的快照 busy 位。两域各自适配，hook 只认布尔。 */
  snapshot: (sid: string) => Promise<boolean>;
  /** 受控覆盖（busyOverride 本地事件）：只翻本地位，不向后端发取消。 */
  override: (sid: string) => void;
  /** 一次性提示出口（App = setHelpText；助手域 = setHelpText）。 */
  notify?: (message: string) => void;
}): { stuck: boolean; forceUnlock: () => void } {
  // 回调走 ref（调用方按需 useCallback 或内联——不进依赖，钩子不会因此重跑）。
  const snapshotRef = useRef(snapshot);
  snapshotRef.current = snapshot;
  const overrideRef = useRef(override);
  overrideRef.current = override;
  const notifyRef = useRef(notify);
  notifyRef.current = notify;
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;

  const prevSessionIdRef = useRef(sessionId);
  const busyStartedAtRef = useRef(0);
  const busyStuckCheckedRef = useRef(false);
  useEffect(() => {
    const switched = prevSessionIdRef.current !== sessionId;
    prevSessionIdRef.current = sessionId;
    if (!sessionId) { busyStartedAtRef.current = 0; busyStuckCheckedRef.current = false; return; }
    if (switched) {
      // 切会话必须重置计时基线：否则 A(busy) → B(busy) 会让 B 继承 A 的开轮时刻而提前误判卡死。
      busyStartedAtRef.current = 0;
      busyStuckCheckedRef.current = false;
    }
    if (busy) {
      // busy 上升沿记起点（busySince 可用时以服务端时刻为准）。
      if (!busyStartedAtRef.current) {
        const sinceMs = busySinceMs(busySince);
        busyStartedAtRef.current = sinceMs || Date.now();
      }
      busyStuckCheckedRef.current = false;
      return;
    }
    // 空闲：清基线
    busyStartedAtRef.current = 0;
    busyStuckCheckedRef.current = false;
  }, [sessionId, busy, busySince]);
  // 1s 心跳（仅在 busy 时跑——驱动下面的超时判定与 stuck 可视行；平常零成本，
  // 空闲会话没有 interval）。
  const [tick, setTick] = useState(0);
  useEffect(() => {
    if (!busy) return;
    const t = setInterval(() => setTick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, [busy]);
  useEffect(() => {
    // 自动自愈：过阈值先重拉对账（busyStuckCheckedRef 防重入——一次覆盖链
    // 走完才放开下一次）。
    if (!sessionId || !busy || busyStuckCheckedRef.current) return;
    const started = busyStartedAtRef.current;
    if (!started || Date.now() - started < BUSY_STUCK_MS) return;
    busyStuckCheckedRef.current = true;
    const sid = sessionId;
    snapshotRef.current(sid).then((snapBusy) => {
      if (snapBusy) {
        // 真在跑：仅在仍停留在同一会话时重置基线。
        if (sessionIdRef.current === sid) {
          busyStartedAtRef.current = Date.now();
          busyStuckCheckedRef.current = false;
        }
        return;
      }
      // 显式按发起时的 sid 覆盖，切走也不会误解锁新会话。
      overrideRef.current(sid);
      if (sessionIdRef.current === sid) {
        notifyRef.current?.("会话状态已恢复（后端已空闲，此前本地误报生成中）");
      }
    }).catch(() => {
      // 重拉失败：不覆盖（后端事实拿不到就不猜），下个周期再试。
      if (sessionIdRef.current === sid) busyStuckCheckedRef.current = false;
    });
  }, [sessionId, busy, tick]);
  // 可疑忙的可视入口（busy 行的「等待超时？点击强制解锁」）：与自动自愈共用
  // 同一条覆盖链（先重拉确认再覆盖）。
  const stuck = Boolean(sessionId && busy && busyStartedAtRef.current && Date.now() - busyStartedAtRef.current >= BUSY_STUCK_MS);
  const forceUnlock = useCallback(() => {
    if (!sessionId) return;
    const sid = sessionId;
    snapshotRef.current(sid).then((snapBusy) => {
      if (snapBusy) {
        if (sessionIdRef.current === sid) {
          notifyRef.current?.("后端确认仍在生成，未解锁（长任务请耐心等待或点停止）");
        }
        return;
      }
      overrideRef.current(sid);
      if (sessionIdRef.current === sid) {
        notifyRef.current?.("会话状态已恢复（后端已空闲，此前本地误报生成中）");
      }
    }).catch((e: unknown) => {
      if (sessionIdRef.current === sid) {
        notifyRef.current?.(`解锁失败：${e instanceof Error ? e.message : String(e)}（后端不可达时不解锁）`);
      }
    });
  }, [sessionId]);
  return { stuck, forceUnlock };
}
