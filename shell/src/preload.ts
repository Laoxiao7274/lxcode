// preload.ts —— 渲染层壳桥（唯一 IPC 面）。
// Topbar 窗口控制按 window.__LX__.{minimize,toggleMaximize,close} 调用；
// 项目添加需要系统目录选择器（selectDirectory）；樱花frp 经 sakurafrp 命名
// 空间发意图/收状态（API 与 frpc 进程全在主进程，密钥不过渲染层）。
// 刻意保持最小面：不给渲染层任何 Node/文件/进程能力（AGENTS.md Electron 纪律）。
import { contextBridge, ipcRenderer, webUtils } from "electron";

contextBridge.exposeInMainWorld("__LX__", {
  minimize: () => ipcRenderer.send("win:minimize"),
  toggleMaximize: () => ipcRenderer.send("win:toggleMaximize"),
  close: () => ipcRenderer.send("win:close"),
  // 主题偏好（跟随系统/深色/浅色）→ 主进程 nativeTheme.themeSource：
  // 壳侧原生控件（滚动条、对话框、titlebar 区域）跟随渲染层主题。fire-and-forget。
  setThemePreference: (pref: string) => ipcRenderer.send("theme:prefer", pref),
  // 打开系统目录选择器，返回选中路径（取消返回 null）。async 形式
  // 经 invoke（请求-应答语义，不是事件广播）。
  selectDirectory: (): Promise<string | null> => ipcRenderer.invoke("dialog:selectDirectory"),
  // 附件读入的磁盘回退通道：渲染层 blob 快照失效（拖拽虚拟文件/原文件被移动
  // ——FileReader 报 NotFoundError）时按真实路径重读。webUtils.getPathForFile
  // 必须在 preload 侧调（File 可过 contextBridge，Electron 官方用法）；主进程
  // 只读单个文件、限 20MB——不给渲染层任何通用 fs 能力（保持最小 IPC 面）。
  readFileBase64: (file: File): Promise<string> =>
    ipcRenderer.invoke("file:readBase64", webUtils.getPathForFile(file)),
  // 附件的路径解析通道（2026-12 路径优先）：staging 阶段解析 File 的真实磁盘
  // 路径——解析得出就直接把路径交给后端读盘（WS 帧里没有文件内容），解析不出
  // （虚拟文件/无壳）回落 base64。只读元数据不读内容；失败返回 null（调用方
  // 走 base64 通道），不给渲染层任何通用 fs 能力。
  getPathForFile: (file: File): string | null => {
    try {
      return webUtils.getPathForFile(file) || null;
    } catch {
      return null;
    }
  },
  // 樱花frp：invoke 发意图（返回最新状态快照；失败 reject 人话错误消息），
  // onState 订阅主进程推送（登录恢复/轮询刷新/frpc 退出都走它）。
  sakurafrp: {
    getState: (): Promise<unknown> => ipcRenderer.invoke("sakura:getState"),
    login: (key: string): Promise<unknown> => ipcRenderer.invoke("sakura:login", key),
    logout: (): Promise<unknown> => ipcRenderer.invoke("sakura:logout"),
    refresh: (): Promise<unknown> => ipcRenderer.invoke("sakura:refresh"),
    // 节点选择：列表（含已缓存的实测延迟）+ 当前用户组等级；延迟结果另经
    // sakura:nodeLatency 逐个异步推（列表不被探测阻塞）。nodeId 可选：
    // 不传 = 自动选（负载最低），传了主进程会校验它在候选列表里且可用。
    listNodes: (): Promise<unknown> => ipcRenderer.invoke("sakura:listNodes"),
    createTunnel: (nodeId?: number | null): Promise<unknown> => ipcRenderer.invoke("sakura:createTunnel", nodeId),
    startTunnel: (id: number): Promise<unknown> => ipcRenderer.invoke("sakura:startTunnel", id),
    stopTunnel: (): Promise<unknown> => ipcRenderer.invoke("sakura:stopTunnel"),
    removeTunnel: (id: number): Promise<unknown> => ipcRenderer.invoke("sakura:removeTunnel", id),
    // 存量隧道 auto_https 手动修复口（幂等；前端暂未接，留作兜底）。
    repairTunnels: (): Promise<unknown> => ipcRenderer.invoke("sakura:repairTunnel"),
    onState: (cb: (s: unknown) => void): (() => void) => {
      const listener = (_e: unknown, s: unknown): void => cb(s);
      ipcRenderer.on("sakura:state", listener as never);
      return () => ipcRenderer.removeListener("sakura:state", listener as never);
    },
    onNodeLatency: (cb: (e: unknown) => void): (() => void) => {
      const listener = (_e: unknown, ev: unknown): void => cb(ev);
      ipcRenderer.on("sakura:nodeLatency", listener as never);
      return () => ipcRenderer.removeListener("sakura:nodeLatency", listener as never);
    },
  },
  // Tailscale 模式：status 检测 + serve 发布开关（与樱花frp 同构）
  tailscale: {
    getState: (): Promise<unknown> => ipcRenderer.invoke("tailscale:getState"),
    serveOn: (): Promise<unknown> => ipcRenderer.invoke("tailscale:serveOn"),
    serveOff: (): Promise<unknown> => ipcRenderer.invoke("tailscale:serveOff"),
    refresh: (): Promise<unknown> => ipcRenderer.invoke("tailscale:refresh"),
    onState: (cb: (s: unknown) => void): (() => void) => {
      const listener = (_e: unknown, s: unknown): void => cb(s);
      ipcRenderer.on("tailscale:state", listener as never);
      return () => ipcRenderer.removeListener("tailscale:state", listener as never);
    },
  },
  // 后端远程访问：token 同步取（sendSync，主进程启动时已缓存）+ 开关/轮换
  backendRemote: {
    tokenSync: (): string | null => ipcRenderer.sendSync("backendRemote:tokenSync") as string | null,
    get: (): Promise<unknown> => ipcRenderer.invoke("backendRemote:get"),
    enable: (): Promise<unknown> => ipcRenderer.invoke("backendRemote:enable"),
    disable: (): Promise<unknown> => ipcRenderer.invoke("backendRemote:disable"),
    rotate: (): Promise<unknown> => ipcRenderer.invoke("backendRemote:rotate"),
    refresh: (): Promise<unknown> => ipcRenderer.invoke("backendRemote:refresh"),
    allowControl: (on: boolean): Promise<unknown> => ipcRenderer.invoke("backendRemote:allowControl", on),
  },
  // 对话完成系统通知：渲染层判定（主轮 done + 失焦 + 开关）后经这里发
  // fire-and-forget 意图，主进程弹 Electron Notification（点击聚焦主窗口）。
  // 不用 invoke——弹通知没有应答语义，弹不出也无需向渲染层回报。
  notify: {
    done: (n: { title: string; body: string; sessionId?: string }) =>
      ipcRenderer.send("notify:done", n),
    // 失败通知（chat.error 且非取消/非焦点）：与 done 同一条管道（主进程同一
    // 个 handler 弹 Notification——kind 只影响文案，不影响路径）。
    error: (n: { title: string; body: string; sessionId?: string }) =>
      ipcRenderer.send("notify:error", n),
  },
  // 工作区文件交给系统编辑器/文件管理器（产物卡动作）：路径白名单在后端
  // （file.reveal——净化后必须仍在会话工作目录内），这里只执行打开。
  // invoke 有应答语义（打开失败要回报：文件被删/系统拒绝），与 notify 不同。
  files: {
    reveal: (abs: string): Promise<{ ok: boolean; error?: string }> =>
      ipcRenderer.invoke("files:reveal", abs),
    open: (abs: string): Promise<{ ok: boolean; error?: string }> =>
      ipcRenderer.invoke("files:open", abs),
  },
  // 自签证书白名单（certificate-error 学习机制的查看/删减口，主进程侧
  // cert-allow-store；设置面板 UI 后续接）：list 返回 host 数组，removeHost
  // 删一个。不提供「添加」口——添加只发生在主进程的学习路径上（防渲染层
  // 任意扩白名单）。
  cert: {
    list: (): Promise<string[]> => ipcRenderer.invoke("cert:list"),
    removeHost: (host: string): Promise<{ ok: boolean; error?: string }> =>
      ipcRenderer.invoke("cert:removeHost", host),
  },
  // 自更新：check/download(含校验+暂存)/apply(热替换+排程冷替换)/restart；
  // 下载进度经 update:progress 事件推送；运行期周期检查发现新版本经
  // update:available 推送（主进程编排，见 updater.ts 的 startUpdatePolling）
  update: {
    version: (): Promise<string> => ipcRenderer.invoke("update:version"),
    check: (): Promise<unknown> => ipcRenderer.invoke("update:check"),
    download: (): Promise<unknown> => ipcRenderer.invoke("update:download"),
    apply: (): Promise<unknown> => ipcRenderer.invoke("update:apply"),
    restart: (): void => { void ipcRenderer.invoke("update:restart"); },
    onProgress: (cb: (p: unknown) => void): (() => void) => {
      const listener = (_e: unknown, p: unknown): void => cb(p);
      ipcRenderer.on("update:progress", listener as never);
      return () => ipcRenderer.removeListener("update:progress", listener as never);
    },
    onAvailable: (cb: (m: unknown) => void): (() => void) => {
      const listener = (_e: unknown, m: unknown): void => cb(m);
      ipcRenderer.on("update:available", listener as never);
      return () => ipcRenderer.removeListener("update:available", listener as never);
    },
    // 上次更新失败标记：渲染层挂载后按需一次性拉取（消除启动推送竞态）
    takeFailure: (): Promise<string | null> => ipcRenderer.invoke("update:takeFailure"),
    onUpdateFailed: (cb: (e: unknown) => void): (() => void) => {
      const listener = (_e: unknown, ev: unknown): void => cb(ev);
      ipcRenderer.on("update:failed", listener as never);
      return () => ipcRenderer.removeListener("update:failed", listener as never);
    },
  },
});
