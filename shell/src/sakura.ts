// sakura.ts —— 樱花frp 公网穿透（壳主进程领域模块）。
//
// 职责（docs/sakurafrp-integration.md §4 架构决策）：API 请求从壳发（渲染层
// 无 CORS/无密钥暴露面）、frpc 由壳 spawn 并挂在壳的退出路径上、访问密钥只
// 存本机 userData（0600，不进日志）、隧道打本地后端端口（Go 后端零改动——
// 它不知道自己在被穿透）。API 形状依据 natfrp 官方 OpenAPI v4（仅调用，不分发）。
//
// 状态机：主进程持有唯一真相（SakuraState），每次变更经回调推给渲染层；
// 渲染层只发意图（login/create/start/...），不自己拼 API。
// 测试注入口：LXCODE_SAKURA_API 覆盖 API 基址（e2e 指向本地 mock）。
//
// 节点选择（2026-12）：列表 + 实测延迟（TCP connect，见 sakura-nodes.ts 头注）
// 经 sakura:listNodes 拉、延迟结果经 sakura:nodeLatency 异步推；创建隧道可带
// 显式 nodeId（校验在候选列表里且可用），不传则沿用自动选（负载最低）。
import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { createHash } from "node:crypto";
import { hostname } from "node:os";
import {
  chmodSync,
  createWriteStream,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { app } from "electron";
import {
  AUTO_HTTPS_EXTRA,
  autoHttpsConfigured,
  candidateNodes,
  createLatencyProber,
  resolveNodeChoice,
  withAutoHttps,
  type NodeCandidate,
  type RawNode,
} from "./sakura-nodes";
import {
  defaultTunnelName,
  extractFrpcFromArchive,
  isFrpcArchive,
  isOwnTunnel,
  parseSakuraCreds,
  pickAutoStartTunnel,
  pickFrpcArchKey,
} from "./sakura-arch";
import {
  createLineSplitter,
  isSakuraRateLimitError,
  parseFrpcLogLine,
} from "./sakura-frpc-log";

const API_BASE = process.env.LXCODE_SAKURA_API ?? "https://api.natfrp.com/v4";
/**
 * 本机默认隧道名：lxcode-<净化hostname>（2026-12 防两端互认——恒名
 * lxcode-backend 时两台机器会互相认走对方的隧道；归属判定见 sakura-arch.ts
 * 的 isOwnTunnel）。LEGACY_TUNNEL_NAME（lxcode-backend）只为历史遗留认领。
 */
export const TUNNEL_NAME = defaultTunnelName(hostname());
const POLL_MS = 60_000; // API 限频：轮询不低于 60s（文档 §7）
const CONNECT_TIMEOUT_MS = 10_000;
const RATE_LIMIT_BACKOFF_MS = 65_000;
const NODES_CACHE_TTL_MS = 5 * 60_000;

// ---- 对渲染层的状态视图 ----

export interface SakuraAccountView {
  name: string;
  avatar: string | null;
  /** [本日消耗字节, 总剩余字节]。 */
  traffic: [number, number];
  speed: string;
  /** 用户组名称（与渲染层 SakuraAccount.group 同形）。 */
  group: string;
}

export interface SakuraTunnelView {
  id: number;
  name: string;
  nodeName: string;
  /** 公网连接地址 host:port。 */
  addr: string;
  /** 节点端确认在线（/tunnels 的 x.online——服务端真实在线态，不与 running 合并）。 */
  online: boolean;
  /** 本机 frpc 正在服务这条隧道（runningId===id）。 */
  running: boolean;
  /**
   * 本机 frpc 在跑但节点端还没确认在线（starting = running && !online，渲染层
   * 可自行推导；壳里直接给出省得两端各推一遍）。此窗口内公网地址扫了连不上
   * ——二维码入口只认 online。
   */
  starting?: boolean;
  /**
   * 节点报在线但本机 frpc 没在跑（foreignBusy = online && !running，渲染层
   * 可自行推导；壳里直接给出省得两端各推一遍）——真在线的是**其它设备**
   * （natfrp 同一条隧道只允许一个 frpc 连接，本机再启动会撞 proxy conflict）。
   * UI 显示「其它设备使用中」并禁启停（删除仍走两步确认）。
   */
  foreignBusy?: boolean;
  /** 节点负载百分比（/node/stats 拉不到时为 null——UI 显示「—」，不是 0%）。 */
  load: number | null;
  /** 隧道累计用量（字节，双向计费）。 */
  used: number | null;
  /** 自动 HTTPS 已配置（extra.auto_https 非空）——未配置的隧道 WS 流量会被内地节点 501。 */
  autoHttps: boolean;
  /**
   * 隧道归属（2026-12 防两端互认）：true = 本机创建（名字 === lxcode-<本机
   * hostname> 或历史遗留 lxcode-backend）；false = 疑似其它设备创建——UI 应
   * 标注归属提示且不允许默认操作（启动/停止打到别人隧道上）。
   */
  owned: boolean;
}

/** 节点选择列表项（渲染层投影：候选节点 + 已测出的延迟）。 */
export interface SakuraNodeView {
  id: number;
  name: string;
  host: string;
  /** 负载百分比（null = 未知）。 */
  load: number | null;
  /** 能否用来创建隧道。 */
  usable: boolean;
  /** 不可用原因（可用时 null）：需更高等级 / 离线 / 不可创建隧道 / 节点地址缺失。 */
  reason: string | null;
  /** 已测延迟（ms；null = 还没测出/测不出）。 */
  latency: number | null;
}

export interface SakuraNodeList {
  nodes: SakuraNodeView[];
  /** 当前用户组等级（UI 标注「需更高等级」的依据）。 */
  groupLevel: number;
  /** 延迟是否会在随后异步补（列表先出、延迟逐个推）。 */
  probing: boolean;
}

/** 单节点延迟探测结果（IPC 推送：列表先出，延迟异步填）。 */
export interface SakuraLatencyEvent {
  host: string;
  latency: number | null;
}

export interface SakuraState {
  loggedIn: boolean;
  account: SakuraAccountView | null;
  /** 账户冻结（/user/info 冻结形态）——展示后应引导退出。 */
  ban: { title: string; reason: string } | null;
  tunnels: SakuraTunnelView[];
  /** frpc 正在服务的隧道 id（null = 没在跑）。 */
  runningId: number | null;
  /** frpc 二进制是否就绪（不可用时 frpcHint 说明原因）。 */
  frpcReady: boolean;
  frpcHint: string | null;
  /** 进行中的操作描述（前端据此禁按钮；null = 空闲）。 */
  busy: string | null;
  /** 最近一次用户触发操作的失败原因（后台轮询失败不写这里）。 */
  error: string | null;
}

let state: SakuraState = emptyState();
let token: string | null = null;
/** 重启后需自动恢复的隧道 ID（用户启动隧道时落盘；显式停止/删隧道/退出登录时清空；应用退出时不清空）。 */
let autoStartTunnelId: number | null = null;
let autoStartInFlight = false;
let groupLevel = 0; // 用户组等级（选节点过滤 VIP 专属用，不进渲染层）
let pollTimer: ReturnType<typeof setInterval> | null = null;
let frpc: ChildProcess | null = null;
/** 本机 frpc 日志已明确确认「隧道启动成功」的隧道 id（不依赖易限频的 HTTP API 才翻在线）。 */
let frpcOnlineId: number | null = null;
let refreshInFlight: Promise<void> | null = null;
let rateLimitUntil = 0;
let cachedNodes: { at: number; nodes: Map<number, RawNode & { load: number | null }> } | null = null;
let notify: ((s: SakuraState) => void) | null = null;
let notifyLatency: ((e: SakuraLatencyEvent) => void) | null = null;
/** 延迟探测（TCP connect 到 frps 控制端口，结果 5 分钟缓存）。 */
const prober = createLatencyProber();

function emptyState(): SakuraState {
  return { loggedIn: false, account: null, ban: null, tunnels: [], runningId: null, frpcReady: false, frpcHint: null, busy: null, error: null };
}

function snapshot(): SakuraState {
  return state;
}

function setState(patch: Partial<SakuraState>): void {
  state = { ...state, ...patch };
  notify?.(state);
}

// ---- API 客户端 ----

class SakuraError extends Error {}

/** 统一请求：Bearer 认证（POST 同时带 form body）；错误归一为 {code,msg}。 */
async function api<T>(path: string, opts: { token?: string | null; form?: Record<string, string>; raw?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: opts.raw ? "text/plain, text/toml, application/json" : "application/json" };
  if (opts.token) headers.Authorization = `Bearer ${opts.token}`;
  const init: RequestInit = { headers, signal: AbortSignal.timeout(CONNECT_TIMEOUT_MS) };
  if (opts.form) {
    headers["Content-Type"] = "application/x-www-form-urlencoded";
    init.method = "POST";
    init.body = new URLSearchParams(opts.form).toString();
  }
  const res = await fetch(`${API_BASE}${path}`, init).catch((e) => {
    throw new SakuraError(`网络请求失败: ${e instanceof Error ? e.message : String(e)}`);
  });
  if (res.status === 429) {
    rateLimitUntil = Date.now() + RATE_LIMIT_BACKOFF_MS;
    throw new SakuraError("请求过于频繁（API 限频），稍后再试");
  }
  if (opts.raw) {
    // 配置文件端点：文本直返；但错误仍是 JSON {code,msg}
    const ct = res.headers.get("content-type") ?? "";
    const text = await res.text();
    if (!res.ok || ct.includes("application/json")) {
      throw jsonError(text, res.status);
    }
    return text as unknown as T;
  }
  const body = (await res.json().catch(() => null)) as unknown;
  if (!res.ok) throw jsonError(JSON.stringify(body ?? ""), res.status);
  // 成功响应没有 code 字段；{code,msg} 形态即错误（ ErrorResponse 全局形状）
  const err = body as { code?: number; msg?: string } | null;
  if (err && typeof err.code === "number" && typeof err.msg === "string") throw new SakuraError(err.msg);
  return body as T;
}

function jsonError(text: string, status: number): SakuraError {
  try {
    const parsed = JSON.parse(text) as { code?: number; msg?: string };
    if (parsed?.msg) return new SakuraError(parsed.msg);
  } catch { /* 非 JSON，走状态码兜底 */ }
  return new SakuraError(`API 返回 HTTP ${status}`);
}

// ---- 领域读取 ----

interface RawUserInfo {
  name?: string;
  avatar?: string;
  speed?: string;
  token?: string;
  traffic?: number[];
  group?: { name?: string; level?: number };
  ban?: { title?: string; reason?: string };
}

interface RawTunnel {
  id?: number;
  name?: string;
  node?: number;
  online?: boolean;
  remote?: string;
  /** ini 风格键值串（auto_https 等）；缺失 = 未配置任何扩展项。 */
  extra?: string;
}

async function fetchAccount(t: string): Promise<{ account: SakuraAccountView | null; ban: SakuraState["ban"] }> {
  const u = await api<RawUserInfo>("/user/info", { token: t });
  if (u.ban) {
    return { account: null, ban: { title: u.ban.title ?? "账户已被冻结", reason: u.ban.reason ?? "" } };
  }
  groupLevel = u.group?.level ?? 0;
  return {
    account: {
      name: u.name ?? "未知用户",
      avatar: u.avatar ?? null,
      traffic: [u.traffic?.[0] ?? 0, u.traffic?.[1] ?? 0],
      speed: u.speed ?? "未知限速",
      group: u.group?.name ?? "普通用户",
    },
    ban: null,
  };
}

/** 节点字典（id → 名称/地址）+ 负载表。allowCache=true 时 5 分钟内复用缓存以减少 API 频次。 */
async function fetchNodes(t: string, allowCache = false): Promise<{ nodes: Map<number, RawNode & { load: number | null }> }> {
  if (allowCache && cachedNodes && Date.now() - cachedNodes.at < NODES_CACHE_TTL_MS) {
    return { nodes: cachedNodes.nodes };
  }
  const list = await api<Record<string, RawNode>>("/nodes", { token: t });
  let loads = new Map<number, number>();
  try {
    const stats = await api<{ nodes?: { id?: number; load?: number }[] }>("/node/stats", { token: t });
    loads = new Map((stats.nodes ?? []).filter((n) => typeof n.id === "number").map((n) => [n.id as number, n.load ?? 0]));
  } catch { /* 负载表拉不到不挡隧道列表 */ }
  const nodes = new Map<number, RawNode & { load: number | null }>();
  for (const [id, n] of Object.entries(list)) {
    nodes.set(Number(id), { ...n, load: loads.get(Number(id)) ?? null });
  }
  cachedNodes = { at: Date.now(), nodes };
  return { nodes };
}

// ---- 本地隧道缓存：lxcode 建过/管理过的隧道 id ----
// 用户拍板：不按名字过滤（服务端会把名字规范化，面板自建的也会混进来），
// 而是**创建时拿回显缓存 id**；首次迁移按 lxcode 前缀模糊播种一轮（兼容
// 历史创建的 lxcode-backend / lxcode_backend）。缓存文件缺失 = 首次运行；
// 文件存在但空 = 用户确实全删了（展示空列表，不再播种）。

function managedPath(): string {
  return join(app.getPath("userData"), "sakurafrp-tunnels.json");
}

let managedLoaded = false;
let managedIds: number[] = [];

function loadManaged(): void {
  if (managedLoaded) return;
  try {
    const raw = JSON.parse(readFileSync(managedPath(), "utf-8")) as { ids?: unknown };
    managedIds = Array.isArray(raw.ids) ? raw.ids.filter((n): n is number => typeof n === "number") : [];
    managedLoaded = true;
  } catch {
    managedLoaded = false; // 文件缺失/坏 = 尚未播种，交给 fetchTunnels 按名播种
  }
}

function saveManaged(): void {
  try {
    mkdirSync(app.getPath("userData"), { recursive: true });
    writeFileSync(managedPath(), JSON.stringify({ ids: managedIds }), { encoding: "utf-8", mode: 0o600 });
  } catch (e) {
    console.log(`[sakura] 隧道缓存写入失败（不影响本次展示）: ${errMsg(e)}`);
  }
}

/** 展示 = 本地缓存的隧道集合 ∩ 账户实际存在的隧道。
 *
 *  首次播种（2026-12 收紧）：只认「本机隧道」（isOwnTunnel——名字 ===
 *  lxcode-<本机hostname> 或历史遗留 lxcode-backend）。原实现按 /^lxcode/i
 *  前缀播种，两台机器登同一账户时会互相认走对方的隧道（启动/停/删都打到
 *  别人头上）。播种结果为空 = 缓存文件缺但没有任何本机隧道——展示空列表。 */
async function fetchTunnels(t: string, nodes: Map<number, RawNode & { load: number | null }>): Promise<SakuraTunnelView[]> {
  const list = await api<RawTunnel[]>("/tunnels", { token: t });
  loadManaged();
  if (!managedLoaded) {
    managedIds = list
      .filter((x) => typeof x.id === "number" && isOwnTunnel(x.name, hostname()))
      .map((x) => x.id as number);
    managedLoaded = true;
    if (managedIds.length > 0) saveManaged();
  }
  const ours = list.filter((x) => typeof x.id === "number" && managedIds.includes(x.id as number));
  const views: SakuraTunnelView[] = [];
  for (const x of ours) {
    const node = nodes.get(x.node ?? -1);
    const port = parseInt(x.remote ?? "", 10);
    const running = state.runningId === x.id;
    // 在线真值 = 服务端报告在线 或 本机 frpc 握手日志已确认「隧道启动成功」；
    // 绝不把刚 spawn（runningId===id）直接当 online，从而保留启动中窗口且不受 API 429 卡死。
    const online = Boolean(x.online) || (running && frpcOnlineId === x.id);
    views.push({
      id: x.id as number,
      name: x.name ?? TUNNEL_NAME,
      nodeName: node?.name ?? `节点 ${x.node ?? "?"}`,
      addr: node?.host && Number.isFinite(port) ? `${node.host}:${port}` : (x.remote || "待分配"),
      online,
      running,
      starting: running && !online,
      foreignBusy: online && !running,
      load: node?.load ?? null,
      used: null,
      autoHttps: autoHttpsConfigured(x.extra),
      // 归属：缓存里的 id 恒为本机认领的（播种/创建时已过滤）；历史遗留的
      // lxcode-backend 可能实际属于别的设备——它进了缓存（老机播种过）但
      // 在新机上不该能操作。名字判定给 UI 归属提示。
      owned: isOwnTunnel(x.name, hostname()),
    });
  }
  // 隧道流量：每条一次请求，条数少时直取；失败不挡列表（used 留 null）
  if (views.length > 0 && views.length <= 5) {
    await Promise.all(views.map(async (v) => {
      try {
        const hist = await api<Record<string, number>>(`/tunnel/traffic?id=${v.id}`, { token: t });
        v.used = Object.values(hist).reduce((a, b) => a + b, 0);
      } catch { /* 用量缺省 */ }
    }));
  }
  return views;
}

/** 按当前本机 runningId / frpcOnlineId 立即同步隧道视图（不发网络请求，零延迟）。 */
function syncLocalTunnelFlags(extraPatch: Partial<SakuraState> = {}): void {
  const nextTunnels = state.tunnels.map((v) => {
    const running = state.runningId === v.id;
    const online = running
      ? (frpcOnlineId === v.id)
      : (v.foreignBusy ? true : false);
    return {
      ...v,
      running,
      online,
      starting: running && !online,
      foreignBusy: online && !running,
    };
  });
  setState({ ...extraPatch, tunnels: nextTunnels });
}

/** 全量刷新：账户 + 节点 + 隧道。后台轮询与用户刷新共用（quiet 不覆盖用户操作错误）。 */
async function refresh(quiet: boolean): Promise<void> {
  if (!token) return;
  // 限频退避期内跳过静默后台轮询，防止反复撞 429 越拉越久
  if (quiet && Date.now() < rateLimitUntil) return;
  if (refreshInFlight) return refreshInFlight;
  const run = (async () => {
    try {
      const { account, ban } = await fetchAccount(token!);
      if (ban) {
        setState({ loggedIn: true, account: null, ban, tunnels: [] });
        return;
      }
      const { nodes } = await fetchNodes(token!, quiet);
      const tunnels = await fetchTunnels(token!, nodes);
      setState({ loggedIn: true, account, ban: null, tunnels, error: quiet ? (isSakuraRateLimitError(state.error) ? null : state.error) : null });
    } catch (e) {
      if (!quiet) setState({ error: errMsg(e) });
      else console.log(`[sakura] 后台刷新失败（保留上次数据）: ${errMsg(e)}`);
    } finally {
      refreshInFlight = null;
    }
  })();
  refreshInFlight = run;
  return run;
}

// ---- 节点列表与延迟探测 ----

/**
 * 候选节点列表（含已测延迟，未知为 null）+ 当前用户组等级。
 *
 * 首屏只带**缓存里已知**的延迟（点开面板立即有数），随后按 hosts 异步探测并
 * 逐个推 sakura:nodeLatency——列表不被探测阻塞（70 个节点全测完要十几秒）。
 * 探测本身用 5 分钟缓存 + 并发 6，面板反复开关不会刷屏式 connect。
 */
async function listNodes(): Promise<SakuraNodeList> {
  const t = requireToken();
  const { nodes } = await fetchNodes(t);
  const cands = candidateNodes(nodes.entries(), groupLevel);
  const views: SakuraNodeView[] = cands.map((c) => {
    const cached = c.host ? prober.peek(c.host) : { known: false, ms: null };
    return {
      id: c.id,
      name: c.name,
      host: c.host,
      load: c.load,
      usable: c.usable,
      reason: c.reason,
      latency: cached.known ? cached.ms : null,
    };
  });
  // 只探可用且未缓存的节点：不可用的选了也建不了，别浪费连接
  const hosts = cands.filter((c) => c.usable).map((c) => c.host);
  void prober
    .probeAll(hosts, (host, ms) => notifyLatency?.({ host, latency: ms }))
    .catch((e) => console.log(`[sakura] 延迟探测中断: ${errMsg(e)}`));
  return { nodes: views, groupLevel, probing: true };
}

// ---- 隧道操作 ----

/**
 * 选节点：候选列表由 candidateNodes 给出（与 sakura:listNodes 同一份判定），
 * nodeId 传了就校验它当前可用，不传就自动选（负载最低）。
 */
async function chooseNode(t: string, nodeId: number | null | undefined): Promise<NodeCandidate> {
  const { nodes } = await fetchNodes(t);
  const cands = candidateNodes(nodes.entries(), groupLevel);
  const choice = resolveNodeChoice(cands, nodeId);
  if (!choice.ok) throw new SakuraError(choice.error);
  return choice.node;
}

async function createTunnel(nodeId?: number | null): Promise<void> {
  const t = requireToken();
  setState({ busy: "正在创建隧道" });
  try {
    const node = await chooseNode(t, nodeId);
    // extra 带 auto_https = auto（ini 键值串，官方示例同款）：内地节点对 TCP
    // 隧道上的 HTTP（WS 升级）流量回 501（官方 FAQ 建站条件表：内地节点 +
    // TCP + HTTP 流量 = 需配置自动 HTTPS）。auto 模式下 frpc 不碰流量、节点
    // 按 SNI 自动签证书并在节点侧终结 TLS。passthrough 模式（更接近纯 TCP）
    // 官方未承诺同样免除 501 判定——待真机验证后再考虑。
    const created = await api<{ id?: number; name?: string; remote?: string }>(`/tunnels`, {
      token: t,
      form: {
        // 名字带本机 hostname（2026-12 防两端互认）——归属判定靠它；
        // Windows 上同样生效（名字变化无害，remote 端口独立分配）。
        name: TUNNEL_NAME, type: "tcp", node: String(node.id),
        local_ip: "127.0.0.1", local_port: String(localBackendPort()), remote: "",
        extra: AUTO_HTTPS_EXTRA,
      },
    });
    // 回显 id 入缓存：这就是「这条是 lxcode 建的」的事实源（不依赖名字）
    if (typeof created?.id === "number") {
      loadManaged();
      if (!managedIds.includes(created.id)) {
        managedIds.push(created.id);
        saveManaged();
      }
    }
    await refresh(true);
  } catch (e) {
    setState({ error: errMsg(e) });
    throw e;
  } finally {
    setState({ busy: null });
  }
}

async function removeTunnel(id: number): Promise<void> {
  const t = requireToken();
  setState({ busy: "正在删除隧道" });
  try {
    if (state.runningId === id) stopFrpc();
    if (autoStartTunnelId === id) {
      autoStartTunnelId = null;
      if (token) saveStoredCreds(token, null);
    }
    await api(`/tunnel/delete`, { token: t, form: { ids: String(id) } });
    // 删除成功 → 出缓存（服务端列表已无它，留在集合里也无害，但保持干净）
    loadManaged();
    if (managedIds.includes(id)) {
      managedIds = managedIds.filter((x) => x !== id);
      saveManaged();
    }
    await refresh(true);
  } catch (e) {
    setState({ error: errMsg(e) });
    throw e;
  } finally {
    setState({ busy: null });
  }
}

// ---- auto_https 自愈 ----
//
// 存量隧道（extra 没带 auto_https）在启动前补一次 edit：缺失/不对 →
// POST /tunnel/edit（保留原有其他键，写回 auto_https = auto）→ 已配置则
// 跳过（幂等）。改完 extra 后 frpc 重启即生效——frpc 每次启动都从服务端拉
// 配置，所以放在 spawn 之前检查即可，无需 /tunnel/config。

/**
 * 确保隧道的 auto_https 已配置；已配置（幂等）返回 false，做了 edit 返回 true。
 * 失败**不阻断启动**（edit 挂了隧道照常能跑，只是内地节点可能 501）——错误
 * 记日志并回 false，由调用方决定要不要提示。
 */
async function ensureAutoHttps(t: string, id: number, currentExtra: unknown): Promise<boolean> {
  if (autoHttpsConfigured(currentExtra)) return false;
  const extra = withAutoHttps(currentExtra);
  await api(`/tunnel/edit`, { token: t, form: { id: String(id), extra } });
  console.log(`[sakura] 隧道 ${id} 已补 auto_https = auto（/tunnel/edit）`);
  return true;
}

/** 手动触发口（IPC sakura:repairTunnel）：按当前列表补一遍 auto_https。 */
async function repairTunnels(): Promise<SakuraState> {
  const t = requireToken();
  let repaired = 0;
  try {
    const raw = await api<RawTunnel[]>("/tunnels", { token: t });
    for (const x of raw) {
      if (typeof x.id !== "number") continue;
      try {
        if (await ensureAutoHttps(t, x.id, x.extra)) repaired++;
      } catch (e) {
        console.log(`[sakura] 隧道 ${x.id} auto_https 修复失败: ${errMsg(e)}`);
      }
    }
    await refresh(true);
  } catch (e) {
    setState({ error: errMsg(e) });
    throw e;
  }
  console.log(`[sakura] auto_https 修复完成：${repaired} 条`);
  return snapshot();
}

// ---- frpc 生命周期 ----

function frpcDir(): string {
  return join(app.getPath("userData"), "frpc");
}

function frpcExeName(): string {
  return process.platform === "win32" ? "frpc.exe" : "frpc";
}

/** 本地后端端口（隧道指向它；与壳直连的同一个后端，LXCODE_ADDR 可覆盖）。 */
function localBackendPort(): number {
  const addr = process.env.LXCODE_ADDR ?? "127.0.0.1:7789";
  const port = Number(addr.split(":").pop());
  return Number.isFinite(port) && port > 0 ? port : 7789;
}

/** frpc 可执行文件：env 覆盖 → userData（曾下载/手动放置）→ 打包 extraResources → 自动下载。 */
async function ensureFrpc(): Promise<string> {
  const exeName = frpcExeName();
  const envPath = process.env.LXCODE_FRPC_PATH;
  if (envPath && existsSync(envPath)) return envPath;
  const userPath = join(frpcDir(), exeName);
  if (existsSync(userPath)) return userPath;
  if (app.isPackaged) {
    const bundled = join(process.resourcesPath, "frpc", exeName);
    if (existsSync(bundled)) return bundled;
  }
  return downloadFrpc(userPath);
}

/** 从 /system/clients 取下载信息（无鉴权）并校验哈希落盘。失败抛人话错误。
 *
 *  archKey 匹配与压缩包判定在 sakura-arch.ts（纯函数，单测钉住）：win 侧沿用
 *  原判定（行为不变）；非 win 侧宽松匹配 darwin/mac + 架构词——natfrp 的
 *  darwin 键真实命名未验证，匹配不到给出可手动放置的出路（frpcHint 同款）。
 *
 *  落盘（2026-12 mac 修复）：
 *  - 直接二进制：非 Windows 补 chmodSync 0o755——writeFileSync 默认 0644，
 *    spawn 直接 EACCES（第二个坑）；
 *  - 压缩包（.tar.gz/.tgz/.zip 后缀或 content-type 判断）：spawnSync tar 解包
 *    （mac 自带 bsdtar，两种格式通吃），取出其中的 frpc 再落 userData/frpc/
 *    并补执行位；Windows 保持「直接落盘 exe」不变（历史行为，tar 分支不进）。 */
async function downloadFrpc(dest: string): Promise<string> {
  const clients = await api<Record<string, { ver?: string; archs?: Record<string, { url?: string; hash?: string; size?: number }> }>>("/system/clients");
  const categoryKey = Object.keys(clients).find((k) => /frpc/i.test(k));
  if (!categoryKey) throw new SakuraError("无法获取 frpc 下载信息（/system/clients 无 frpc 分类）");
  const archs = clients[categoryKey].archs ?? {};
  const archKey = pickFrpcArchKey(Object.keys(archs), { platform: process.platform, arch: process.arch });
  if (!archKey) {
    throw new SakuraError(
      process.platform === "win32"
        ? "无法获取 frpc 的 Windows 下载项"
        : `无法获取 ${process.platform}/${process.arch} 的 frpc 下载项（可手动放置 frpc 到 ${frpcDir()} 后重试）`,
    );
  }
  const { url, hash } = archs[archKey];
  if (!url) throw new SakuraError("frpc 下载链接缺失");
  const res = await fetch(url, { signal: AbortSignal.timeout(120_000) });
  if (!res.ok) throw new SakuraError(`frpc 下载失败: HTTP ${res.status}`);
  const buf = Buffer.from(await res.arrayBuffer());
  if (hash) {
    const algo = hash.length === 64 ? "sha256" : "md5"; // 官方示例为 32 位十六进制（MD5）
    const actual = createHash(algo).update(buf).digest("hex");
    if (actual.toLowerCase() !== hash.toLowerCase()) throw new SakuraError(`frpc 下载校验失败（${algo} 不匹配）——可能被篡改，已丢弃`);
  }
  mkdirSync(frpcDir(), { recursive: true });
  // Windows 行为一字不变：直接落盘 exe（无 mode 参数——NTFS 无 POSIX 位）。
  if (process.platform === "win32") {
    writeFileSync(dest, buf);
    return dest;
  }
  // 非 Windows：压缩包则解包取 frpc，直接二进制则原样落盘；两者都补执行位。
  const isArchive = isFrpcArchive(url, res.headers.get("content-type"));
  if (!isArchive) {
    writeFileSync(dest, buf, { mode: 0o755 });
    chmodSync(dest, 0o755); // writeFileSync 的 mode 受 umask 影响，chmod 显式补齐
    return dest;
  }
  // 压缩包：落临时文件 → tar 解包 → 找 frpc → 移到 dest。sha256 校验的是
  // **压缩包本身**（服务端清单对压缩包算哈希），解包后的二进制无从校验——
  // 与「信任服务端清单」的现有口径一致。
  const tmp = mkdtempSync(join(tmpdir(), "lx-frpc-"));
  try {
    const archivePath = join(tmp, "frpc-pkg");
    writeFileSync(archivePath, buf);
    const extracted = extractFrpcFromArchive(archivePath, join(tmp, "unpacked"));
    if (!extracted) {
      throw new SakuraError("frpc 压缩包里没找到 frpc 可执行文件——可手动解包放置到 userData/frpc/ 后重试");
    }
    const buf2 = readFileSync(extracted);
    writeFileSync(dest, buf2, { mode: 0o755 });
    chmodSync(dest, 0o755);
    return dest;
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
}

/** 启动隧道 = spawn natfrp frpc（官方姿势，frpc 用户手册 /frpc/manual）。
 *
 *  启动参数走**环境变量**而不是命令行：NATFRP_TOKEN + NATFRP_TARGET
 *  （v0.39.1-sakura-1.1 起支持）——访问密钥不进进程列表；`-n` 跳过更新检查
 *  （无人值守 spawn，别让 frpc 自己拉新版本）。frpc 自己从服务器拉配置，
 *  不需要 /tunnel/config。
 *  防重入：同一条隧道已在跑就直接回读状态（用户看不到反馈会连点——
 *  实测连点 5 次产生 5 个 frpc 实例互相打架）。 */
async function startTunnel(id: number): Promise<void> {
  const t = requireToken();
  if (state.runningId === id && frpc !== null) {
    // 已在跑：不重复 spawn，回读一次让行内状态立即反映
    await refresh(true);
    return;
  }
  setState({ busy: "正在启动隧道" });
  try {
    // 启动前自愈：仅当当前已知隧道未配置 auto_https 时才查并补上（避免每次启动额外打 /tunnels 撞 429）
    const existingView = state.tunnels.find((x) => x.id === id);
    if (!existingView || !existingView.autoHttps) {
      try {
        const raw = await api<RawTunnel[]>("/tunnels", { token: t });
        const current = raw.find((x) => x.id === id);
        await ensureAutoHttps(t, id, current?.extra);
      } catch (e) {
        console.log(`[sakura] 隧道 ${id} auto_https 检查/修复失败（继续启动）: ${errMsg(e)}`);
      }
    }
    const exe = await ensureFrpc();
    // darwin spawn 前执行位兜底：下载链路已 chmod，但「手动放置」的文件可能
    // 落成 0644（zip 解压工具行为不定）。忽略错误——chmod 失败时 spawn 会以
    // EACCES 失败并走既有错误呈现，不该在这里多一层失败形态。Windows 不做。
    if (process.platform === "darwin") {
      try {
        chmodSync(exe, 0o755);
      } catch (e) {
        console.log(`[sakura] frpc 执行位兜底失败（继续尝试启动）: ${errMsg(e)}`);
      }
    }
    if (state.runningId !== null && state.runningId !== id) stopFrpc();
    mkdirSync(frpcDir(), { recursive: true });
    // frpc 日志落文件 + 实时管道解析：节点握手成功（「隧道启动成功」）毫秒级翻在线，
    // 不再被 Sakura HTTP API 429 限频卡死在「启动中…」。
    const logPath = join(frpcDir(), `frpc-${id}.log`);
    const logStream = createWriteStream(logPath, { flags: "a" });
    const child = spawn(exe, ["-n"], {
      cwd: frpcDir(), // 工作目录约定：frpc 的更新检查/配置缓存都在这里
      env: { ...process.env, NATFRP_TOKEN: t, NATFRP_TARGET: String(id) },
      windowsHide: true,
      stdio: ["ignore", "pipe", "pipe"],
    });
    frpc = child;
    frpcOnlineId = null;
    autoStartTunnelId = id;
    saveStoredCreds(t, id);
    state = { ...state, runningId: id, frpcReady: true, frpcHint: null };
    syncLocalTunnelFlags();

    const handleLine = (line: string) => {
      if (frpc !== child) return;
      const parsed = parseFrpcLogLine(line);
      if (parsed.signal === "online") {
        if (frpcOnlineId !== id) {
          frpcOnlineId = id;
          syncLocalTunnelFlags({
            frpcHint: null,
            error: isSakuraRateLimitError(state.error) ? null : state.error,
          });
        }
      } else if (parsed.signal === "reconnecting") {
        if (frpcOnlineId === id) {
          frpcOnlineId = null;
          syncLocalTunnelFlags({ frpcHint: parsed.detail ?? null });
        }
      } else if (parsed.signal === "failed") {
        frpcOnlineId = null;
        syncLocalTunnelFlags({ frpcHint: parsed.detail ?? "隧道启动失败" });
      }
    };
    const splitOut = createLineSplitter(handleLine);
    const splitErr = createLineSplitter(handleLine);
    child.stdout?.on("data", (chunk: Buffer) => {
      try { logStream.write(chunk); } catch { /* ignore */ }
      splitOut(chunk);
    });
    child.stderr?.on("data", (chunk: Buffer) => {
      try { logStream.write(chunk); } catch { /* ignore */ }
      splitErr(chunk);
    });

    child.on("error", (err) => {
      try { logStream.end(); } catch { /* ignore */ }
      if (frpc === child) {
        frpc = null;
        frpcOnlineId = null;
        state = { ...state, runningId: null };
        syncLocalTunnelFlags({ frpcHint: `frpc 启动失败：${err.message}` });
      }
    });
    child.on("exit", (code) => {
      try { logStream.end(); } catch { /* ignore */ }
      if (frpc === child) {
        frpc = null;
        frpcOnlineId = null;
        state = { ...state, runningId: null };
        console.log(`[sakura] frpc 退出（码 ${code}），日志见 frpc-${id}.log`);
        let hint: string | null = state.frpcHint;
        // 非零退出 = 连接失败之类：把日志尾巴带到 UI（frpc 原话比状态码有用）
        if (code !== 0) {
          try {
            const tail = readFileSync(logPath, "utf-8").split(/\r?\n/).filter(Boolean).slice(-3).join(" | ");
            hint = tail ? `frpc 退出（码 ${code}）：${tail}` : `frpc 退出（码 ${code}）`;
          } catch {
            hint = `frpc 退出（码 ${code}）`;
          }
        }
        syncLocalTunnelFlags({ frpcHint: hint });
        void refresh(true); // 节点端下线状态在非限频窗口回读
      }
    });
    // frpc 管道已提供毫秒级在线确认；12s 后做一次静默同步补流量/负载（受限频退避保护）
    setTimeout(() => { if (frpc === child) void refresh(true); }, 12_000);
  } catch (e) {
    setState({ error: errMsg(e), frpcHint: "可手动放置 frpc（0.51.0-sakura-14+）到 userData/frpc/ 后重试" });
    throw e;
  } finally {
    setState({ busy: null });
  }
}

function stopFrpc(): void {
  if (frpc) {
    frpc.kill();
    frpc = null;
    frpcOnlineId = null;
    state = { ...state, runningId: null };
    syncLocalTunnelFlags();
  }
}

async function stopTunnel(): Promise<void> {
  if (autoStartTunnelId !== null) {
    autoStartTunnelId = null;
    if (token) saveStoredCreds(token, null);
  }
  if (frpc || state.runningId !== null) {
    stopFrpc();
    await refresh(true);
  }
}

// ---- 登录态与重启恢复 ----

function tokenPath(): string {
  return join(app.getPath("userData"), "sakurafrp.json");
}

function saveStoredCreds(t: string, autoId: number | null): void {
  mkdirSync(app.getPath("userData"), { recursive: true });
  // 0600：密钥文件只归当前用户（凭证哲学——本机保管，不进日志不进渲染层）
  const payload = autoId !== null ? { token: t, autoStartTunnelId: autoId } : { token: t };
  writeFileSync(tokenPath(), JSON.stringify(payload), { encoding: "utf-8", mode: 0o600 });
}

function loadStoredCreds(): { token: string; autoStartTunnelId: number | null } | null {
  try {
    return parseSakuraCreds(JSON.parse(readFileSync(tokenPath(), "utf-8")));
  } catch {
    return null;
  }
}

/** 重启自动恢复：若退出前有运行中的本机隧道且尚未拉起，自动启动 frpc。 */
async function maybeAutoStartTunnel(): Promise<void> {
  if (!token || frpc !== null || autoStartInFlight) return;
  const target = pickAutoStartTunnel(state.tunnels, autoStartTunnelId);
  if (target === null) return;
  autoStartInFlight = true;
  try {
    console.log(`[sakura] 重启自动恢复上次开启的隧道 ${target}`);
    await startTunnel(target);
  } catch (e) {
    console.log(`[sakura] 重启自动恢复隧道 ${target} 失败（将在后续轮询重试）: ${errMsg(e)}`);
  } finally {
    autoStartInFlight = false;
  }
}

function requireToken(): string {
  if (!token) throw new SakuraError("未登录");
  return token;
}

async function login(key: string): Promise<void> {
  const t = key.trim();
  if (!t) throw new SakuraError("访问密钥不能为空");
  setState({ busy: "正在校验访问密钥" });
  try {
    const { account, ban } = await fetchAccount(t);
    if (ban) throw new SakuraError(`${ban.title}${ban.reason ? `：${ban.reason}` : ""}`);
    token = t;
    saveStoredCreds(t, autoStartTunnelId);
    setState({ loggedIn: true, account, ban: null, error: null });
    startPolling();
    await refresh(true);
    void refreshFrpcReadiness();
  } catch (e) {
    setState({ error: errMsg(e) });
    throw e;
  } finally {
    setState({ busy: null });
  }
}

function logout(): void {
  stopFrpc();
  stopPolling();
  token = null;
  autoStartTunnelId = null;
  try { unlinkSync(tokenPath()); } catch { /* 本来就没有 */ }
  state = emptyState();
  notify?.(state);
}

function startPolling(): void {
  stopPolling();
  pollTimer = setInterval(() => {
    void refresh(true).then(() => maybeAutoStartTunnel());
  }, POLL_MS);
}

function stopPolling(): void {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

function errMsg(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// ---- 装配 ----

/** 初始化：读回密钥与上次开启的隧道（有则自动恢复登录态并自动拉起 frpc）+ 注册状态推送。 */
export function initSakura(onState: (s: SakuraState) => void, onLatency?: (e: SakuraLatencyEvent) => void): void {
  notify = onState;
  notifyLatency = onLatency ?? null;
  const saved = loadStoredCreds();
  if (saved) {
    token = saved.token;
    autoStartTunnelId = saved.autoStartTunnelId;
    setState({ loggedIn: true, busy: "正在恢复登录" });
    void refresh(true)
      .finally(() => setState({ busy: null }))
      .then(() => maybeAutoStartTunnel());
    startPolling();
    void refreshFrpcReadiness();
  }
}

async function refreshFrpcReadiness(): Promise<void> {
  try {
    await ensureFrpc();
    setState({ frpcReady: true, frpcHint: null });
  } catch (e) {
    setState({ frpcReady: false, frpcHint: errMsg(e) });
  }
}

export function shutdownSakura(): void {
  stopFrpc();
  stopPolling();
}

/** IPC handler 表（main.ts 逐个注册——invoke 请求-应答语义）。 */
export const sakuraHandlers = {
  "sakura:getState": (): SakuraState => snapshot(),
  "sakura:login": (_e: unknown, key: string): Promise<SakuraState> => login(String(key ?? "")).then(snapshot),
  "sakura:logout": (): SakuraState => { logout(); return snapshot(); },
  "sakura:refresh": (): Promise<SakuraState> => refresh(false).then(snapshot),
  "sakura:listNodes": (): Promise<SakuraNodeList> => listNodes(),
  // nodeId 可选：不传（或非数字）= 自动选（负载最低），传了就校验候选与可用性
  "sakura:createTunnel": (_e: unknown, nodeId?: number | null): Promise<SakuraState> =>
    createTunnel(typeof nodeId === "number" && Number.isFinite(nodeId) ? nodeId : null).then(snapshot),
  "sakura:removeTunnel": (_e: unknown, id: number): Promise<SakuraState> => removeTunnel(Number(id)).then(snapshot),
  "sakura:startTunnel": (_e: unknown, id: number): Promise<SakuraState> => startTunnel(Number(id)).then(snapshot),
  "sakura:stopTunnel": (): Promise<SakuraState> => stopTunnel().then(snapshot),
  // 手动兜底口：对账户里 lxcode 管理的存量隧道补 auto_https（幂等；前端暂未接）。
  "sakura:repairTunnel": (): Promise<SakuraState> => repairTunnels(),
};
