// backend-failure.ts —— 后端拉起失败时的原因提取与文案（纯函数，无 Electron
// 依赖，可单测）。sidecar 的失败呈现专用：后端早退时 backend.log 尾部就是真实
// 原因（端口被占 →「监听 … 失败」、会话库损坏 →「会话存储初始化失败」等），
// 原弹窗只说「未在线」，用户无从知道要去翻日志。
import { readFileSync, statSync } from "node:fs";

export interface BackendExitInfo {
  code: number | null;
  at: number;
}

/** 读日志尾部（最多 tailLines 行）。读不到返回 null。notBeforeMs > 0 时，
 *  文件修改时间早于它视为陈旧（dev 形态日志泵进壳控制台，磁盘上可能是上一次
 *  打包运行留下的旧文件——拿旧日志当本次失败原因是误导）。 */
export function readBackendLogTail(path: string, notBeforeMs = 0, tailLines = 30): string | null {
  try {
    if (notBeforeMs > 0 && statSync(path).mtimeMs < notBeforeMs) return null;
    const text = readFileSync(path, "utf8");
    return text.split(/\r?\n/).slice(-tailLines).join("\n");
  } catch {
    return null;
  }
}

/** 从日志尾部提取最后一条错误行（从后往前，跳过「警告:」类非致命行——
 *  后端纪律是加载失败不拒绝启动，那些告警不是本次退出的原因）。 */
export function extractBackendError(tail: string): string | null {
  const lines = tail.split(/\r?\n/);
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim();
    if (!line) continue;
    if (/^警告[:：]/.test(line)) continue;
    if (/(失败|错误|panic|PANIC|FATAL|fatal)/.test(line)) return line;
  }
  return null;
}

/** 失败弹窗正文：有原因说原因（含退出信息），读不到日志退回通用指引并补日志路径。 */
export function buildBackendFailureMessage(opts: {
  addr: string;
  reason: string | null;
  exitInfo: BackendExitInfo | null;
  logPath: string | null;
}): string {
  if (opts.reason) {
    return `${opts.addr} 未在线：${opts.reason}\n\n详细日志见 backend.log（${opts.logPath ?? "?"}）`;
  }
  if (opts.exitInfo) {
    const at = new Date(opts.exitInfo.at).toLocaleTimeString();
    return (
      `${opts.addr} 未在线：后端进程已退出（退出码 ${opts.exitInfo.code ?? "未知"}，${at}）\n\n` +
      `日志：${opts.logPath ?? "不可用"}`
    );
  }
  return (
    `${opts.addr} 未在线，且壳内没有可用的后端二进制。\n\n` +
    `排查建议：\n` +
    `1. 若装了服务形态：管理员 PowerShell 跑 sc start lxcode\n` +
    `2. 开发形态：node scripts/dev.mjs --electron\n` +
    `3. 安装包可能不完整，重新安装试试\n` +
    `日志：${opts.logPath ?? "不可用"}`
  );
}
