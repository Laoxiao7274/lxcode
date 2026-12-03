// 假忙自愈口的共享常量与纯函数（2026-12 修复批三 A：主域补「假忙解锁」入口）。
//
// 背景：内核的流式 idle 看门狗（turn.go）是治本，但**已经**卡死的会话（旧版本
// 后端 / 后端还没升级）本地 busy 位会永久卡 true——发送全被后端 ErrBusy 拒绝或
// 静默进发送缓冲区假等。助手域先有一套受控自愈链（AssistantPage），主域（App →
// Composer busy 行）后来补了同款——两域共用这一份常量与判定，避免第三份复制。
//
// 语义（两域一致，use-busy-stuck-unlock 是唯一实现）：
//   本地 busy 持续超过 BUSY_STUCK_MS → 先重拉一次快照（后端事实源，绝不盲改）
//   → 快照确认 busy=false → busyOverride 覆盖本地位 + 提示。快照说忙（真在跑）
//   则不动——真忙拉长是合法的（长任务/压缩），只重置计时基线继续等。

/** 假忙自愈阈值（毫秒）：本地 busy 持续超过这么久 → 重拉对账。10 分钟 = 长任务/
 *  压缩的合法忙远达不到的量级，而看门狗（默认 5 分钟）即使不生效也早该给用户
 *  一条出路。 */
export const BUSY_STUCK_MS = 10 * 60 * 1000;

/** busySince（RFC3339）→ 毫秒时间戳；缺席/非法 = 0（未知，回落本地基线）。 */
export function busySinceMs(since?: string): number {
  if (!since) return 0;
  const t = Date.parse(since);
  return Number.isFinite(t) ? t : 0;
}
