// cert-allow.ts —— certificate-error 的自签放行判定（纯函数 + userData 白名单
// 存储，main.ts 的 handler 调它；独立成模块是因为 main.ts 顶部 import electron，
// 测试没法整体引入）。
//
// 背景：樱花frp 隧道节点对外 TLS 终结用 frpc **自签**证书，渲染层 WsConnection 的
// WebSocket 走 Chromium 网络栈，自签证书默认直接拒绝且无任何可跳过的 UI——
// 同一张配对二维码在桌面端扫（或手填 wss:// 地址）必然连接失败，故按事件定向
// 放行而不是全局 ignore-certificate-errors。
//
// 放行条件（**四条**取交集，尽量窄）：
//  * URL 是 wss:// 或 https://（隧道入口的 WS / 附件 origin 两种形态——
//    wsURL 会把 wss 地址用于 WS，httpOrigin 会把它换成 https 用于附件下载）；
//  * host 非回环（回环 = 本机后端，永远是 ws:// 明文，不该走到这里）；
//  * 错误属于自签特征（信任链无效 / 主机名不匹配——frpc 自签证书两者都会中）。
//    Electron 40 实测：事件给的 error 带 `net::` 前缀（wss 握手错误与导航同源
//    报 net::ERR_*），比对前必须剥掉——2026-11 用户「一直重连」的根因就是
//    白名单里存裸名、`Set.has()` 恒 false，放行条件从未命中。
//  * **host 在白名单内**（2026-12 信任边界收窄）：此前任何主机的自签错误都
//    放行——同网 MITM 可对任意 host 递自签证书搭隧道窃听（含 token）。现在
//    只放行清单内的 host；首次遇到某 host 的自签错误时「学习」记入白名单并
//    放行（console.warn 落审计行，行为与旧版一致但机制就位），清单持久化在
//    userData/cert-allow.json，用户可手工查看/删减（删掉某 host 后它再报自签
//    错误即被拒绝）。判定是纯函数、存储注入——白名单的读写与 IPC 都在
//    cert-allow-store.ts（不 import electron，可单测）。
// 其余证书错误（app:// 主帧、公网导航、过期证书等）照常拒绝，行为不变。

/** 自签特征错误名（裸名，不含 net:: 前缀——事件值剥前缀后比对）。 */
export const SELF_SIGNED_CERT_ERRORS = new Set([
  "ERR_CERT_AUTHORITY_INVALID",
  "ERR_CERT_COMMON_NAME_INVALID",
]);

/** certificate-error 事件里的 error 值是否落在自签白名单（剥 net:: 前缀后比对）。 */
export function isSelfSignedCertError(error: string): boolean {
  return SELF_SIGNED_CERT_ERRORS.has(error.replace(/^net::/, ""));
}

/** 从 URL 提取比对用 host（剥 IPv6 方括号；非法 URL 返回 null）。 */
export function certErrorHost(url: string): string | null {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  const host = u.hostname.replace(/^\[|\]$/g, "");
  return host || null;
}

/** 完整放行判定：url / error / 回环判断都按事件原样传入；allowed = 持久化
 *  白名单（main.ts 每次事件现读——文件小，手工删减即时生效）。
 *  返回判定结果；「首次学习」的放行决策**不在函数里做**（它有写盘副作用）——
 *  返回 `{ allow: false, host, learnable: true }`，由调用方（main.ts handler）
 *  决定是否学习放行并落审计行，纯函数保持可测。 */
export interface CertCheckResult {
  allow: boolean;
  /** 命中的 host（判定走到的分支才有；解析失败为 null）。 */
  host: string | null;
  /** 四条基础条件全过、仅差白名单——调用方可选择「学习」这个 host 后放行。 */
  learnable: boolean;
}

export function checkSelfSignedCert(
  url: string,
  error: string,
  allowed: ReadonlySet<string>,
): CertCheckResult {
  // 非法 URL：不放行
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return { allow: false, host: null, learnable: false };
  }
  // IPv6 字面量的 hostname 保留方括号（"[::1]"），剥掉再比——原实现只比
  // "::1"，IPv6 回环的 https/wss 会被漏放行（2026-11 补测试时暴露）。
  const host = u.hostname.replace(/^\[|\]$/g, "");
  const loopback = host === "localhost" || host === "127.0.0.1" || host === "::1";
  if (
    (u.protocol === "wss:" || u.protocol === "https:") &&
    !loopback &&
    isSelfSignedCertError(error)
  ) {
    if (allowed.has(host)) return { allow: true, host, learnable: false };
    return { allow: false, host, learnable: true };
  }
  return { allow: false, host, learnable: false };
}

/** 旧签名兼容包装：不走学习，直接判「协议+非回环+错误类型+白名单内」。
 *  生产路径（main.ts handler）用 checkSelfSignedCert + learnHost 三段式；
 *  这个包装供既有调用/测试验证「清单内 host 放行」的纯判定。 */
export function shouldAllowSelfSigned(url: string, error: string, allowed: ReadonlySet<string> = new Set()): boolean {
  return checkSelfSignedCert(url, error, allowed).allow;
}
