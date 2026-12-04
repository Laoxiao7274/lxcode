/** sakura-frpc-log.ts —— natfrp frpc 日志实时解析与 API 限频判定（纯函数，无 Electron 依赖）。
 *
 *  为什么需要实时解析 frpc 输出：
 *  natfrp 的 HTTP OpenAPI（/tunnels）有严格限频（429）且在线状态同步有延迟；
 *  而本机 frpc 与节点握手成功后会立刻在 stdout 输出「隧道启动成功」，断线重连时会
 *  输出「网络波动导致数据连接断开 / 正在重试连接节点」。以此作为本机隧道真实握手态，
 *  既不会把「刚 spawn」假报成在线，也不会因 API 限频导致 UI 永远卡在「启动中…」。
 */

export type FrpcLogSignal = "online" | "reconnecting" | "failed" | null;

export interface FrpcLogParsed {
  signal: FrpcLogSignal;
  detail?: string;
}

/** 解析单行 frpc 日志（UTF-8）。只识别明确状态转换，忽略信息性噪声。 */
export function parseFrpcLogLine(rawLine: string): FrpcLogParsed {
  const line = rawLine.trim();
  if (!line) return { signal: null };

  // 节点握手 + 代理注册成功（中文版 natfrp frpc + 英文上游 frpc）
  if (
    line.includes("隧道启动成功") ||
    /start proxy success/i.test(line)
  ) {
    return { signal: "online" };
  }

  // 启动失败 / 隧道冲突
  if (
    line.includes("隧道启动失败") ||
    line.includes("当前隧道已在线") ||
    /proxy-conflict/i.test(line) ||
    /start proxy error/i.test(line)
  ) {
    return { signal: "failed", detail: line };
  }

  // 节点连接断开并进入重试（注意：仅「新数据连接建立失败」是单次访问波动，不代表控制连接已断）
  if (
    line.includes("正在重试连接节点") ||
    line.includes("网络波动导致数据连接断开") ||
    line.includes("连接节点失败") ||
    /try to reconnect to server/i.test(line)
  ) {
    return { signal: "reconnecting", detail: line };
  }

  return { signal: null };
}

/** 创建流式行拆分器：把任意 chunk 拼成完整行逐行喂给 onLine。 */
export function createLineSplitter(onLine: (line: string) => void): (chunk: Buffer | string) => void {
  let buf = "";
  return (chunk: Buffer | string) => {
    buf += typeof chunk === "string" ? chunk : chunk.toString("utf8");
    const parts = buf.split(/\r?\n/);
    buf = parts.pop() ?? "";
    for (const line of parts) {
      if (line.trim()) onLine(line);
    }
  };
}

/** 判定错误消息是否属于 Sakura API 429 限频。 */
export function isSakuraRateLimitError(msg: string | null | undefined): boolean {
  if (!msg) return false;
  return msg.includes("429") || msg.includes("限频") || msg.includes("请求过于频繁");
}
