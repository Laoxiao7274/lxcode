/** backend.log 体积滚动切分（纯 fs、零 Electron 依赖，可单测）。
 *  产线后端日志以追加模式写入，不轮转会涨到数十 MB；启动前超限即滚动保留最近几份。 */
import { existsSync, renameSync, rmSync, statSync } from "node:fs";

export const DEFAULT_LOG_MAX_BYTES = 10 * 1024 * 1024; // 10 MB
export const DEFAULT_LOG_MAX_BACKUPS = 3;

/** 若 logPath 超过 maxBytes，则滚动重命名为 .1 .. .maxBackups，腾出新日志文件。
 *  单次 fs 失败静默忽略——日志轮转是维护动作，绝不阻塞后端拉起。 */
export function rotateLogIfNeeded(
  logPath: string,
  maxBytes = DEFAULT_LOG_MAX_BYTES,
  maxBackups = DEFAULT_LOG_MAX_BACKUPS,
): boolean {
  if (maxBytes <= 0 || maxBackups <= 0) return false;
  try {
    if (!existsSync(logPath)) return false;
    const size = statSync(logPath).size;
    if (size < maxBytes) return false;
    for (let i = maxBackups; i >= 1; i--) {
      const dst = `${logPath}.${i}`;
      const src = i === 1 ? logPath : `${logPath}.${i - 1}`;
      if (i === maxBackups && existsSync(dst)) {
        rmSync(dst, { force: true });
      }
      if (existsSync(src)) {
        renameSync(src, dst);
      }
    }
    return true;
  } catch {
    return false;
  }
}
