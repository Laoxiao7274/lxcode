// 宿主访问器：后端远程访问（token / 开关 / 局域网地址）——渲染层唯一入口。
// 浏览器模式无宿主桥 → 全部返回 null（连接域回落演示数据）。
export interface RemoteControlState {
  enabled: boolean;
  token: string;
  /** 投屏控制开关（remote.json 的 allow_control；默认关）。 */
  allowControl: boolean;
  /** 本机局域网地址 lanIp:port（无可用网卡时为空串）。 */
  lanAddr: string;
}

export interface RemoteControlBridge {
  get(): Promise<RemoteControlState>;
  enable(): Promise<RemoteControlState>;
  disable(): Promise<RemoteControlState>;
  rotate(): Promise<RemoteControlState>;
  refresh(): Promise<RemoteControlState>;
  /** 投屏控制开关（allow_control）。 */
  allowControl(on: boolean): Promise<RemoteControlState>;
}

interface RawBridge {
  tokenSync(): string | null;
  get(): Promise<unknown>;
  enable(): Promise<unknown>;
  disable(): Promise<unknown>;
  rotate(): Promise<unknown>;
  refresh(): Promise<unknown>;
  allowControl(on: boolean): Promise<unknown>;
}

/** WS 连接用的后端 token（同步——主进程启动时已缓存）。
 *  优先级：壳桥 > URL `?token=`。URL 兜底只服务浏览器 dev/局域网调试
 *  （浏览器无 __LX__ 桥，拿不到 tokenSync）；壳内正常取桥不读 URL。
 *  null = 无桥且 URL 未带 token。 */
export function backendToken(): string | null {
  if (typeof window === "undefined") return null;
  const h = (window as unknown as { __LX__?: { backendRemote?: RawBridge } }).__LX__;
  const bridged = h?.backendRemote?.tokenSync() ?? null;
  if (bridged) return bridged;
  const url = new URLSearchParams(window.location.search).get("token");
  return url && url.length > 0 ? url : null;
}

export function getRemoteControlBridge(): RemoteControlBridge | null {
  if (typeof window === "undefined") return null;
  const s = (window as unknown as { __LX__?: { backendRemote?: RawBridge } }).__LX__?.backendRemote;
  if (!s) return null;
  const cast = <T,>(p: Promise<unknown>): Promise<T> => p as Promise<T>;
  return {
    get: () => cast<RemoteControlState>(s.get()),
    enable: () => cast<RemoteControlState>(s.enable()),
    disable: () => cast<RemoteControlState>(s.disable()),
    rotate: () => cast<RemoteControlState>(s.rotate()),
    refresh: () => cast<RemoteControlState>(s.refresh()),
    allowControl: (on: boolean) => cast<RemoteControlState>(s.allowControl(on)),
  };
}

// ---- 自更新（壳主进程编排——manifest 拉取/校验/替换全不经过渲染层） ----

export interface UpdateManifestView {
  version: string;
  size: number;
  notes: string[];
}

/** 下载进度（update:progress 事件载荷；stage 区分下载与校验两个阶段）。
 *  stage 可选：老壳只推 percent/downloaded/total，缺省按 downloading 处理。 */
export interface UpdateProgressView {
  percent: number;
  downloaded: number;
  total: number;
  stage: "downloading" | "verifying";
}

export interface UpdateBridge {
  /** 当前壳版本（= shell/package.json，版本三方同源）。 */
  version(): Promise<string>;
  /** 检查更新：available = manifest.version > 当前。 */
  check(): Promise<{ available: boolean; manifest: UpdateManifestView | null }>;
  /** 下载 + 整包/逐文件校验 + 暂存（不碰运行中的文件）。进度走 onProgress。 */
  download(): Promise<{ ok: boolean }>;
  /** 应用已暂存的更新（排程独立 bat：壳退出后完成全部替换与拉起）；download 之后调用。 */
  apply(): Promise<{ ok: boolean; needsRestart: boolean }>;
  /** 退出壳（apply-update.bat 等进程退出后完成全部替换并拉起新版）。 */
  restart(): void;
  onProgress(cb: (p: UpdateProgressView) => void): () => void;
  /** 运行期周期检查发现新版本（主进程推送，见 shell updater.ts 的
   *  startUpdatePolling）。可选：浏览器演示模式无此通道。 */
  onAvailable?(cb: (m: UpdateManifestView) => void): () => void;
  /** 上次更新失败（apply-update.bat 失败标记）：渲染层挂载后一次性拉取消费。 */
  takeFailure?(): Promise<string | null>;
  onUpdateFailed?(cb: (message: string) => void): () => void;
}

interface RawUpdateBridge {
  version(): Promise<unknown>;
  check(): Promise<unknown>;
  download(): Promise<unknown>;
  apply(): Promise<unknown>;
  restart(): void;
  onProgress(cb: (p: unknown) => void): () => void;
  onAvailable?(cb: (m: unknown) => void): () => void;
  takeFailure?(): Promise<unknown>;
  onUpdateFailed?(cb: (e: unknown) => void): () => void;
}

/** 自更新桥；null = 浏览器模式（演示回落）。 */
export function getUpdateBridge(): UpdateBridge | null {
  if (typeof window === "undefined") return null;
  const s = (window as unknown as { __LX__?: { update?: RawUpdateBridge } }).__LX__?.update;
  if (!s) return null;
  const cast = <T,>(p: Promise<unknown>): Promise<T> => p as Promise<T>;
  const normalize = (m: unknown): UpdateManifestView | null => {
    if (typeof m !== "object" || m === null) return null;
    const r = m as { version?: unknown; size?: unknown; notes?: unknown };
    if (typeof r.version !== "string") return null;
    return {
      version: r.version,
      size: typeof r.size === "number" ? r.size : 0,
      notes: Array.isArray(r.notes) ? r.notes.filter((n): n is string => typeof n === "string") : [],
    };
  };
  return {
    version: () => cast<string>(s.version()),
    check: async () => {
      // IPC 契约 = shell manualCheckOutcome 三态（latest/available/error）：
      // error 抛出（渲染层走 fail 路径显示原因——手动检查不许静默）；
      // available 还原旧形状 {available, manifest}（UpdateProvider 状态机不变）。
      const r = await cast<{ kind?: unknown; version?: unknown; manifest?: unknown; message?: unknown }>(s.check());
      if (r.kind === "error") {
        throw new Error(typeof r.message === "string" ? r.message : "检查更新失败");
      }
      if (r.kind === "available") {
        const manifest = normalize(r.manifest);
        if (manifest) return { available: true, manifest };
      }
      return { available: false, manifest: null };
    },
    download: () => cast<{ ok?: unknown }>(s.download()).then((r) => ({ ok: r.ok === true })),
    apply: () => cast<{ ok?: unknown }>(s.apply()).then((r) => ({ ok: r.ok === true, needsRestart: true })),
    restart: () => s.restart(),
    onProgress: (cb) => s.onProgress((p) => {
      if (typeof p !== "object" || p === null) return;
      const r = p as { percent?: unknown; downloaded?: unknown; total?: unknown; stage?: unknown };
      if (typeof r.percent !== "number") return;
      cb({
        percent: r.percent,
        downloaded: typeof r.downloaded === "number" ? r.downloaded : 0,
        total: typeof r.total === "number" ? r.total : 0,
        // 老壳没有 stage 字段：一律按下载中（行为与升级前一致）
        stage: r.stage === "verifying" ? "verifying" : "downloading",
      });
    }),
    onAvailable: s.onAvailable
      ? (cb) => s.onAvailable!((m) => {
          const normalized = normalize(m);
          if (normalized) cb(normalized);
        })
      : undefined,
    takeFailure: s.takeFailure
      ? () => cast<unknown>(s.takeFailure!()).then((m) => (typeof m === "string" && m ? m : null))
      : undefined,
    onUpdateFailed: s.onUpdateFailed
      ? (cb) => s.onUpdateFailed!((e) => {
          const r = (e ?? {}) as { message?: unknown };
          if (typeof r.message === "string" && r.message) cb(r.message);
        })
      : undefined,
  };
}

// ---- 对话完成系统通知（壳主进程弹 Electron Notification，点击聚焦主窗口） ----

export interface NotifyBridge {
  /** 弹一条系统通知（fire-and-forget：弹不出无需向渲染层回报——通知不参与
   *  生成流程，时间线照常展示结果）。判定（done/error + 失焦 + 开关）在渲染层。 */
  done(n: { title: string; body: string; sessionId?: string }): void;
  /** 失败通知（chat.error 且非取消、非当前焦点会话）——与 done 同一条 IPC 管道，
   *  类型文案由壳侧区分（标题前缀「失败」）。 */
  error(n: { title: string; body: string; sessionId?: string }): void;
}

/** 通知桥；null = 浏览器模式（无壳可弹，静默跳过——demo 模式自然走这里）。 */
// ---- 工作区文件交给系统编辑器/文件管理器（产物卡动作，A4）----
// 路径白名单在后端 file.reveal（净化后在会话工作目录内才回绝对路径）；
// 壳只执行（shell.openPath / showItemInFolder）。null = 无壳桥（浏览器/远程
// 访问——本机文件本来就不在这台机器上，动作不可见）。

export interface FilesBridge {
  /** 在系统文件管理器里显示该文件（选中态）。 */
  reveal(abs: string): Promise<{ ok: boolean; error?: string }>;
  /** 用系统默认应用打开该文件（编辑器/查看器）。 */
  open(abs: string): Promise<{ ok: boolean; error?: string }>;
}

export function getFilesBridge(): FilesBridge | null {
  const h = (typeof window === "undefined" ? undefined : window) as { __LX__?: { files?: { reveal?: (p: string) => Promise<unknown>; open?: (p: string) => Promise<unknown> } } } | undefined;
  const s = h?.__LX__?.files;
  if (!s?.reveal || !s.open) return null;
  return {
    reveal: async (abs) => {
      const r = await s.reveal!(abs) as { ok?: unknown; error?: unknown };
      return { ok: r.ok === true, error: typeof r.error === "string" ? r.error : undefined };
    },
    open: async (abs) => {
      const r = await s.open!(abs) as { ok?: unknown; error?: unknown };
      return { ok: r.ok === true, error: typeof r.error === "string" ? r.error : undefined };
    },
  };
}

export function getNotifyBridge(): NotifyBridge | null {
  if (typeof window === "undefined") return null;
  const s = (window as unknown as { __LX__?: { notify?: { done?: (n: unknown) => void; error?: (n: unknown) => void } } }).__LX__?.notify;
  if (!s?.done) return null;
  return {
    done: (n) => s.done!(n),
    // 老壳没有 error 通道：回落 done（同一 IPC；壳侧文案由调用方 title 表达）。
    error: s.error ? (n) => s.error!(n) : (n) => s.done!(n),
  };
}
