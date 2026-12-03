// updater.ts —— 自更新编排（AGENTS.md §2.1 的 zip 产物契约）：
//   manifest.json {version,url,sha256,size,files{逐文件 sha256}}
//   update-<version>.zip 内路径 = 安装目录相对路径（resources/app.asar、
//   resources/bin/lxcode.exe、resources/app.asar.unpacked/**——asarUnpack 的
//   原生模块等运行时依赖全量，用户拍板 2026-12：应用内更新必须自足；本文件的
//   校验/暂存/替换链路全是相对路径语义，子目录文件天然支持，无需特判）
// 更新链路（2026-12 重构拍板：**独立 bat 完成全部替换与拉起**）：
//   下载校验 → 全部待换文件暂存到 update-pending/staged（与安装目录同构）
//   → 生成 apply-update.bat（幂等自包含：等 PID 退出 → 原件挪 .old → 落位 →
//   certutil sha256 校验 → 失败整体回滚拉旧壳 / 成功清理拉新壳自删除）
//   → wscript 隐藏启动（GUI 子系统进程零窗口，见 apply-update.ts 头注）
//   → app.quit()（后端随 stdin EOF 自行退出，不参与更新）。
// 旧链路（壳热替换 bin + 后端引导换 asar，cmd/lxcode/applyupdate.go）已退役：
//   0.2.14 事故（bin 半写损坏 + asar 等待超时 + 两边状态不一致）的根因是两个
//   进程各自做一半替换、状态无法对齐——新链路一个批处理进程完成全部替换，
//   与被更新对象完全解耦（Chrome/Edge/Squirrel 的本质做法）。
//   update-pending 下旧格式残留（manifest.json v1 / apply-update.ps1 /
//   apply-update.log）在新链路排程时一并清除。
// 解压用系统自带 bsdtar（与 scripts/build.mjs 造 zip 同一套零依赖纪律）。
//
// manifest 按平台分文件（2026-12 拍板，契约见 update-platform.ts 头注与
// scripts/build.mjs 的 mac 更新包段）：Windows 拉同目录的 manifest.json
// （老契约一字不动），mac 拉同目录的 manifest-mac.json——两份 manifest 字段
// 同构、更新包内容不同（lxcode.exe vs lxcode）。site-backend 发版时两份都要
// 上传。平台守卫（assertStagedPlatform）在排程前把关 staged 清单的平台匹配——
// 最后一道闸，防 mac 拉到 Windows 包把 exe 替换进 .app。
import { spawnSync } from "node:child_process";
import { appendFileSync, createWriteStream, mkdirSync, renameSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { dirname, isAbsolute, join, relative } from "node:path";
import { pipeline } from "node:stream/promises";
import { Readable, Transform } from "node:stream";
import { app, BrowserWindow, ipcMain } from "electron";
import { managedBackendPid } from "./sidecar";
import { buildApplyBat, buildApplyFileEntries, buildApplyManifest, buildApplySh, buildApplyVbs, toCrlf, type ApplyFileEntry, type ApplyPlan } from "./apply-update";
import { assertStagedPlatform, platformManifestUrl } from "./update-platform";
import { createUpdatePoller, manualCheckOutcome, nextCheckDelayMs, type UpdatePoller } from "./update-poll";
import { notifyTrayUpdate } from "./tray";

/** 更新源（env 覆盖；默认 = 官网更新服务器的 manifest——site-backend 按契约生成，
 *  url 为相对文件名，按 manifest 所在目录解析）。
 *  manifest 按平台分文件：Windows 用 manifest.json（老契约不变）；darwin 把
 *  base 的末段文件名替换为 manifest-mac.json（同目录，目录与 env 覆盖语义都
 *  不变——env 指向完整 manifest 路径时只换文件名）。纯函数与契约说明在
 *  update-platform.ts。 */
function manifestUrl(): string {
  const base = process.env.LXCODE_UPDATE_URL ?? "https://api.r96314722.nyat.app:15714/site/manifest.json";
  return platformManifestUrl(base, process.platform);
}

export interface UpdateManifest {
  version: string;
  url: string;
  sha256: string;
  size: number;
  notes?: string[];
  files?: Record<string, string>;
}

/** 下载进度事件（update:progress）的载荷。stage 让渲染层区分「下载中」与
 *  「校验中」——整包 sha256 + 解压 + 逐文件校验可能持续数秒，进度条停在 100%
 *  却没有任何说明会被当成卡死。新增字段向后兼容：老渲染层只读
 *  percent/downloaded/total。 */
export interface UpdateProgress {
  stage: "downloading" | "verifying";
  percent: number;
  downloaded: number;
  total: number;
}

/** 语义化版本比较（负数 = a<b）。逐段数值比较，段数不齐补零（0.2 vs 0.2.1）。 */
export function compareVersions(a: string, b: string): number {
  const pa = a.replace(/^v/i, "").split(/[.-]/).map((x) => parseInt(x, 10) || 0);
  const pb = b.replace(/^v/i, "").split(/[.-]/).map((x) => parseInt(x, 10) || 0);
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (pa[i] ?? 0) - (pb[i] ?? 0);
    if (d !== 0) return d < 0 ? -1 : 1;
  }
  return 0;
}

const sha256 = (p: string): string => createHash("sha256").update(loadOriginalFs().readFileSync(p)).digest("hex");

// ---- 日志与错误包装 ----
// 2026-10-09 EPERM 事故：Node 的 rmSync 在 Windows 上删被占用的目录时，报错只有
// 裸 `EPERM ... \\?\C:\...\update-staging`——路径指向顶层目录而不是被锁的具体文件，
// 用户既看不出卡在哪一步也读不懂原因。两条对策：每一步落日志 + 所有 fs 错误包人话。
//
// 2026-10-10 根因定位（0.2.0 升级再次 EPERM）：占用者是**应用自身进程**——Electron
// 给 fs 打了 asar 补丁，`readFileSync/copyFileSync/existsSync` 碰到 `*.asar` 路径会把
// 整个路径当「归档+内部路径」解析：readFileSync 直接抛 `ENOENT: not found in <asar>`
// （内部路径为空，实测），打包态还会把打开的归档句柄缓存在 ArchiveCache 里常驻到
// 进程退出——于是逐文件校验必挂，且之后同一会话里任何对 update-staging 的删除都
// EPERM，重试多久都没用。对策：所有可能触碰 *.asar 的 fs 调用一律走 originalFs
// （Electron 注入的未打补丁 Node fs，读的是原始字节）；staging 同时改为唯一子目录
// 兜底（见 downloadAndStage）。

/** 未打补丁的 Node fs：优先 electron.originalFs，回落 Electron 内置模块 original-fs
 *  （构建时 external，见 build.mjs；运行时由 Electron 注入）。 */
function loadOriginalFs(): typeof import("node:fs") {
  const ef = require("electron") as { originalFs?: typeof import("node:fs") };
  if (ef.originalFs) return ef.originalFs;
  return require("original-fs");
}

/** 更新器日志：主进程 console + userData/update.log（产线主进程 console 不可见，落文件才能事后对账）。 */
function ulog(step: string, detail = ""): void {
  const line = `[update] ${new Date().toISOString()} ${step}${detail ? ` — ${detail}` : ""}`;
  console.log(line);
  try {
    appendFileSync(join(app.getPath("userData"), "update.log"), line + "\n");
  } catch {
    // 日志写不进去不影响更新流程
  }
}

/** fs 错误 → 人话（按错误码分类：占用/权限/磁盘满；裸消息只在未知错误时兜底透出）。 */
function humanFsError(e: unknown, what: string): Error {
  const code = (e as NodeJS.ErrnoException | null)?.code ?? "";
  const raw = e instanceof Error ? e.message : String(e);
  if (code === "EPERM" || code === "EACCES") {
    return new Error(`${what}：文件被占用或权限不足（常见是杀毒软件正在扫描刚下载/解压的文件）。` +
      `本次下载已改用独立的暂存子目录，直接重试通常可以成功；若反复失败，退出 Lxcode（注意托盘也要退出）等十几秒再打开重试，` +
      `仍不行则手动删除 Roaming\\lxcode 下的 update-staging / update-pending 目录后再试（删除它们不影响现有安装与数据）。`);
  }
  if (code === "EBUSY") return new Error(`${what}：文件正被其他程序使用，请稍后重试。`);
  if (code === "ENOSPC") return new Error(`${what}：磁盘空间不足，请清理后重试。`);
  return new Error(`${what}失败：${raw}`);
}

/** rmSync 带自实现指数退避（总窗 ~10s）。Node 自带的 maxRetries 在 Windows 上对目录树
 *  EPERM 不生效（实测 v24 1ms 内直接抛，一次都不重试）。0.1.4 的 8×250ms≈2s 实测不够：
 *  0.2.0 升级时占用持续超过 2s（杀软扫描 19MB exe / asar 归档句柄常驻）。指数退避
 *  500ms→8s，总窗 10s 封顶；bestEffort=true 时超窗不抛错只记日志（清理类调用：删不掉
 *  就留着，下次下载/再清），非占用类错误立即包装上抛。 */
const RM_RETRY_DELAYS_MS = [500, 1000, 2000, 4000, 8000];
const RM_RETRY_WINDOW_MS = 10_000;

async function rmWithRetry(path: string, what: string, recursive: boolean, bestEffort = false): Promise<void> {
  const fs = loadOriginalFs(); // 补丁版 rmSync 对含 *.asar 段的路径有归档特判（update-pending/staged 里就是真实 app.asar）——与 copyTree 同一纪律，删除也走 originalFs
  const t0 = Date.now();
  for (let i = 0; ; i++) {
    try {
      fs.rmSync(path, { recursive, force: true });
      return;
    } catch (e) {
      const code = (e as NodeJS.ErrnoException)?.code ?? "";
      const transient = code === "EPERM" || code === "EBUSY" || code === "ENOTEMPTY";
      const waited = Date.now() - t0;
      if (!transient || waited >= RM_RETRY_WINDOW_MS) {
        if (bestEffort) {
          ulog(`${what}——跳过（不影响本次更新，之后重清）`, `code=${code || "unknown"}，已退避 ${(waited / 1000).toFixed(1)}s`);
          return;
        }
        throw humanFsError(e, what);
      }
      const delay = Math.min(RM_RETRY_DELAYS_MS[Math.min(i, RM_RETRY_DELAYS_MS.length - 1)], RM_RETRY_WINDOW_MS - waited);
      ulog("删除被占用，退避重试", `${what}（第 ${i + 1} 次，code=${code}，已等 ${(waited / 1000).toFixed(1)}s）`);
      await new Promise((r) => setTimeout(r, delay));
    }
  }
}

// 状态：检查到的可用更新（download 消费）+ 下载完成并校验通过的暂存目录（apply 消费）
let lastManifest: UpdateManifest | null = null;
let stagedDir: string | null = null; // dl-<ts>/payload——apply 取文件的地方
let stagedRoot: string | null = null; // dl-<ts>——apply 完成后整体清理的单位
let stagedManifest: UpdateManifest | null = null; // 暂存对应的清单（apply 校验逐文件哈希用）
let downloading = false; // 并发防护：下载中再点下载，第二次的 rmSync 会撞上第一次打开中的 zip 句柄 → EPERM

/** 装配 IPC 面（main.ts 启动时调一次）。manifest 由主进程持有——渲染层不传
 *  更新元数据（防伪造：url/哈希只来自主进程拉取的 manifest）。 */
export function updateHandlers(): void {
  ipcMain.handle("update:version", () => app.getVersion());
  // 手动检查走三态结局（latest/available/error）——error 带人话原因（网络差、
  // manifest 格式坏），渲染层直接展示，不静默（manualCheck 的容错语义与自动检查不同）。
  ipcMain.handle("update:check", () => manualCheckOutcome(checkUpdate));
  ipcMain.handle("update:download", () => downloadAndStage());
  // apply 失败必须落日志：2026-10-20 排查时 update.log 停在「暂存就绪，等待应用」，
  // 真正的失败原因（暂存路径异常）只在渲染层的错误提示里出现过一次——事后无迹可查，
  // 只能靠 update-pending 的 mtime 反推。这里把失败原因也写进 update.log。
  ipcMain.handle("update:apply", async () => {
    try {
      return await applyUpdate();
    } catch (e) {
      ulog("更新排程失败", e instanceof Error ? e.message : String(e));
      throw e;
    }
  });
  ipcMain.handle("update:restart", () => {
    // 退出重启：applyUpdate 已排程 apply-update.bat（独立 bat 进程完成全部替换
    // 与拉起），壳退出即触发。无排程时这就是一次普通重启（现状语义）。
    ulog("用户请求重启（壳退出后由 apply-update.bat 完成替换与拉起）");
    app.quit();
  });
  // 渲染层挂载后按需拉取上次更新失败标记（一次性消费），彻底消除 loadURL 前
  // 推送导致的竞态丢失。
  ipcMain.handle("update:takeFailure", () => consumePendingUpdateFailure());
}

/** 检查更新：拉 manifest → 版本比较。网络失败如实上抛（UI 显示检查失败）。 */
async function checkUpdate(): Promise<{ available: boolean; manifest: UpdateManifest | null }> {
  const res = await fetch(manifestUrl(), { signal: AbortSignal.timeout(8_000) });
  if (!res.ok) throw new Error(`manifest 拉取失败：HTTP ${res.status}`);
  const manifest = (await res.json()) as UpdateManifest;
  if (typeof manifest.version !== "string" || typeof manifest.url !== "string" || typeof manifest.sha256 !== "string") {
    throw new Error("manifest 格式不合法（缺 version/url/sha256）");
  }
  const available = compareVersions(manifest.version, app.getVersion()) > 0;
  ulog("检查更新", `当前 ${app.getVersion()}，远端 ${manifest.version}，${available ? "有更新" : "已是最新"}`);
  lastManifest = available ? manifest : null;
  return { available, manifest: lastManifest };
}

/** 陈旧暂存清理（best-effort，单次尝试不重试）：0.2.1 起 staging 用唯一子目录
 *  dl-<ts>，旧目录被锁不再阻断新下载，但目录会堆积——下载开始时顺带清一遍：
 *  非 dl-* 的旧布局残留（0.2.0 及更早的平铺 update.zip/payload）直接清；dl-* 只清
 *  超过 24h 的。锁住就跳过（下次下载再清），绝不抛错、不阻塞下载。 */
async function cleanupStaleStaging(staging: string): Promise<void> {
  const fs = loadOriginalFs(); // 暂存树遍历与 copyTree 同一纪律：不走补丁版 fs（dl-* 里就躺着 payload 的 app.asar）
  let names: string[] = [];
  try {
    names = fs.readdirSync(staging);
  } catch {
    return; // 目录不存在 = 没有残留
  }
  for (const name of names) {
    const p = join(staging, name);
    try {
      const stale = !name.startsWith("dl-") || Date.now() - fs.statSync(p).mtimeMs > 24 * 3600_000;
      if (!stale) continue;
      fs.rmSync(p, { recursive: true, force: true });
      ulog("陈旧暂存已清理", name);
    } catch (e) {
      const code = (e as NodeJS.ErrnoException)?.code ?? "";
      ulog("陈旧暂存清理跳过（仍被占用，下次再清）", `${name}（code=${code}）`);
    }
  }
}

/** 下载 + 整包 sha256 校验 + 解压 + 逐文件校验 → 暂存目录就绪。 */
async function downloadAndStage(): Promise<{ ok: boolean }> {
  if (!lastManifest) throw new Error("没有待下载的更新（先 check）");
  if (downloading) throw new Error("已有一次更新下载正在进行，请等它结束再试");
  downloading = true;
  const manifest = lastManifest;
  try {
    ulog("开始下载", `目标版本 ${manifest.version}`);
    const staging = join(app.getPath("userData"), "update-staging");
    // 0.2.1 起 staging 改为唯一子目录：每次下载在 dl-<ts>/ 里解压、校验——旧子目录
    // 被占用（杀软扫描、历史泄漏的句柄）完全不影响新下载；旧目录降级为 best-effort
    // 清理（见 cleanupStaleStaging），不再「必须清空才能下载」。
    await cleanupStaleStaging(staging);
    const stageRoot = join(staging, `dl-${Date.now()}`);
    mkdirSync(stageRoot, { recursive: true });
    stagedRoot = stageRoot;
    const zipPath = join(stageRoot, "update.zip");

    // 流式下载（进度经 webContents 广播；节流 100ms——渲染层刷条不要每块都画）。
    // 使用 30s 无进展（stall）超时而非整包总超时：弱网下 40-60MB 更新包可以稳定
    // 续传，只有连续 30s 收不到任何字节时才中止。
    // url 允许是**相对文件名**（lxcode-site 的 manifest 契约：url = update-<v>.zip），
    // 按 manifest 所在目录解析；绝对 URL（本地 e2e 源）原样用。
    const updateUrl = new URL(manifest.url, manifestUrl()).toString();
    const STALL_TIMEOUT_MS = 30_000;
    const dlAbort = new AbortController();
    let stallTimer: NodeJS.Timeout | null = null;
    const resetStall = (): void => {
      if (stallTimer) clearTimeout(stallTimer);
      stallTimer = setTimeout(() => {
        dlAbort.abort(new Error("更新包下载停滞超过 30 秒，已中止"));
      }, STALL_TIMEOUT_MS);
    };
    resetStall();
    let done = 0;
    let total = manifest.size;
    try {
      const res = await fetch(updateUrl, { signal: dlAbort.signal });
      if (!res.ok || !res.body) throw new Error(`更新包下载失败：HTTP ${res.status}`);
      total = manifest.size || Number(res.headers.get("content-length") ?? 0);
      let lastEmit = 0;
      const counter = new Transform({
        transform(chunk, _enc, cb) {
          resetStall();
          done += chunk.length;
          const now = Date.now();
          if (now - lastEmit > 100) {
            lastEmit = now;
            broadcast({ stage: "downloading", percent: total > 0 ? Math.min(99, Math.round((done / total) * 100)) : 0, downloaded: done, total });
          }
          cb(null, chunk);
        },
      });
      await pipeline(Readable.fromWeb(res.body as never), counter, createWriteStream(zipPath));
    } finally {
      if (stallTimer) clearTimeout(stallTimer);
    }
    broadcast({ stage: "downloading", percent: 100, downloaded: done, total });
    ulog("下载完成", `${done} 字节`);

    // 校验/解压/逐文件核对可能要好几秒——进度条已到 100%，必须换成
    // 「正在校验」态，否则渲染层看起来像卡死（弹窗据此显示校验中文案）。
    broadcast({ stage: "verifying", percent: 100, downloaded: done, total });

    // 整包校验
    const actual = sha256(zipPath);
    if (actual !== manifest.sha256) {
      ulog("整包校验失败", `期望 ${manifest.sha256} 实际 ${actual}`);
      throw new Error(`更新包校验失败（sha256 不匹配，疑似下载损坏或被篡改）`);
    }
    ulog("整包校验通过");
    // 解压 + 逐文件校验（zip 内路径 = 安装目录相对路径）
    const extractDir = join(stageRoot, "payload");
    mkdirSync(extractDir, { recursive: true });
    // Windows 显式 System32 的 tar.exe（bsdtar）——裸 "tar" 走 PATH，Git Bash
    // 环境会解析到 GNU tar（不认 zip 语义，造包同款纪律见 scripts/build.mjs
    // 的 bsdtar 选择段）；mac 自带 bsdtar，保持 "tar" 即可。
    const tarBin = process.platform === "win32" ? join(process.env.SystemRoot ?? "C:\\Windows", "System32", "tar.exe") : "tar";
    const r = spawnSync(tarBin, ["-xf", zipPath, "-C", extractDir], { shell: false, windowsHide: true });
    if (r.status !== 0) {
      const stderr = r.stderr?.toString().trim().slice(0, 300) ?? "";
      ulog("解压失败", `tar exit ${r.status} ${stderr}`);
      throw new Error(`更新包解压失败（tar exit ${r.status}）${stderr ? `：${stderr}` : ""}`);
    }
    ulog("解压完成");
    if (manifest.files) {
      for (const [rel, expect] of Object.entries(manifest.files)) {
        const f = join(extractDir, rel);
        if (!loadOriginalFs().existsSync(f)) {
          ulog("逐文件校验失败", `更新包缺文件: ${rel}`);
          throw new Error(`更新包缺文件: ${rel}`);
        }
        if (sha256(f) !== expect) {
          ulog("逐文件校验失败", `${rel}（sha256 不匹配）`);
          throw new Error(`文件校验失败: ${rel}`);
        }
      }
    }
    ulog("逐文件校验通过", `${Object.keys(manifest.files ?? {}).length} 个文件`);
    stagedDir = extractDir;
    stagedManifest = manifest;
    // zip 只服务于解压，删不删都不影响本次更新（它在本次的 dl-<ts> 子目录里，不会
    // 混入下次校验）——被占用（杀软正在扫它）时不应让整个下载报错，降级为日志。
    await rmWithRetry(zipPath, "清理暂存 zip", false, true);
    ulog("暂存就绪，等待应用");
    return { ok: true };
  } finally {
    downloading = false;
  }
}

/** 应用更新（新链路，2026-12 拍板）：暂存全部待换文件到 update-pending/staged
 *  （与安装目录同构）→ 生成 apply-update.bat + apply-update.vbs + 清单 →
 *  wscript 隐藏启动 bat（detached：壳退出后 bat 独立存活）→ app.quit()。
 *  bat 等 PID 退出后完成全部替换与拉起——壳与后端都不参与替换（0.2.14 事故
 *  的双进程协作链路整体退役，见文件头注释）。 */
async function applyUpdate(): Promise<{ ok: boolean; needsRestart: boolean }> {
  if (!stagedDir) {
    // 启动时可能没走到恢复编排（排程后壳被直接重开等）：入口兜底再恢复一次
    // ——staged 与 v2 清单齐全即可续用（「重试 apply 即可」重新成立）；恢复
    // 不了如实报「需重新下载」。
    recoverPendingUpdateState();
  }
  if (!stagedDir) throw new Error("更新尚未暂存（需重新下载更新）");
  // 仅产线排程：dev 形态的 process.resourcesPath 指向 electron 发行包目录，
  // 对它做替换毫无意义且会砸掉开发环境。
  if (!app.isPackaged) throw new Error("开发形态不执行应用内更新（请手动拉取最新构建）");

  // 1) 组装替换计划。待换文件 = 暂存 payload 的全部文件（zip 内路径 = 安装目录
  //    相对路径；resources/app.asar + resources/bin/** + resources/app.asar.unpacked/**
  //    ——asarUnpack 的原生模块全量在更新包里，子目录文件经 :deploy 的 mkdir 落位）。
  //    逐文件哈希以暂存清单为准（下载时已按它校验过 payload——同一哈希在
  //    bat 的 certutil 复核里再次把关，两级都过才收尾）。
  const manifest = stagedManifest;
  const payloadDir = stagedDir;
  if (!manifest?.files) {
    throw new Error("更新包缺少逐文件哈希清单——无法安全替换，更新已中止（现有安装未受影响）");
  }
  // 壳 exe 本体不在更新包里（zip 只装 resources/**）——但 bat 成功/回滚都要
  // 拉起壳，必须先确认它在场（拉不起来就是白换，宁可不更新）。
  // Windows = <Name>.exe（安装根，app.getName() 即安装名）。mac 不能拼：
  // app.getName() 被 main.ts 的 app.setName("lxcode") 定成小写，而
  // electron-builder 的 mac 产物默认 = productName（"Lxcode"）——case-sensitive
  // APFS 上大小写对不上就是 existsSync 失败、更新被误中止；且
  // installDir()+../MacOS 在层级上也是错的（installDir() =
  // <app>.app/Contents，".." 跳出的是 Contents，不是 .app 根）。所以 darwin
  // 直接取 app.getPath("exe") 本身：打包态就是 <app>.app/Contents/MacOS/
  // <真实可执行名>，名字与层级都与实际产物一致。dev 形态走不到这里（上方
  // guard 已 throw）。
  const shellExe =
    process.platform === "darwin"
      ? app.getPath("exe")
      : join(installDir(), `${app.getName()}.exe`);
  if (!loadOriginalFs().existsSync(shellExe)) {
    throw new Error(`壳可执行文件不在场（${shellExe}）——无法安排替换后的拉起，更新已中止（现有安装未受影响）`);
  }

  // 2) 暂存目录 + 清单 + bat + VBS，一次写齐（update-pending 全量重置：
  //    旧链路残留的 manifest.json v1 / apply-update.ps1 / apply-update.log
  //    / 旧 staged 一并清除——旧格式作废，别让旧残留下次又冒出来）。
  const pending = join(app.getPath("userData"), "update-pending");
  await rmWithRetry(pending, "清理 update-pending（含旧链路残留）", true);
  mkdirSync(pending, { recursive: true });

  // 暂存 = payload 整体落到 pending/staged（copyTree，走 originalFs 避开
  // asar 补丁——payload 里有 *.asar）。复制而非移动：dl-<ts> 整体保留，
  // 排程失败时暂存原样在，重试 apply 即可。
  const stagedTarget = join(pending, "staged");
  copyTree(payloadDir, stagedTarget);

  // 计划的 staged 必须指向 **副本**（pending/staged），不是 payload：bat 在
  // 壳退出后才跑，那时 payload（update-staging/dl-<ts>）已被本次收尾清掉。
  // 2026-10-20 事故：这里曾取 payloadDir，导致 verifyStagedFiles 的相对路径
  // 算出 `..\..\update-staging\...` 而抛「暂存路径异常」——更新在排程前就中止
  // （用户看到「找不到」类报错，磁盘上 staged 却已齐全）。见 buildApplyFileEntries。
  const files: ApplyFileEntry[] = buildApplyFileEntries(installDir(), stagedTarget, manifest.files);
  verifyStagedFiles(files, payloadDir, stagedTarget);
  // 平台守卫（最后一道闸，紧随暂存复核、先于任何排程写入）：staged 替换清单
  // 必须与当前平台匹配——mac 上若因故拿到 Windows 的更新包（清单含 .exe 或缺
  // resources/bin/lxcode），把 exe 替换进 .app 就是坏安装，宁可更新失败。失败
  // 时排程从未发生（bat/sh/.app 拉起链一个字节都没写），现有安装不受影响；
  // update-pending/staged 里残留的跨平台包无害（下下次 apply 前守卫会再次拦
  // 截）。Windows 侧对称把关（缺 lxcode.exe / 混入 darwin 产物同样中止）。
  // 纯函数见 update-platform.ts（单测钉住四个方向）。
  assertStagedPlatform(files, process.platform);
  ulog("更新文件已暂存到 update-pending/staged", `${files.length} 个文件（逐文件文件形态+大小复核通过）`);

  const plan: ApplyPlan = {
    pendingDir: pending,
    stagedDir: stagedTarget,
    shellExe,
    shellArgs: [],
    // 等待名单：壳自己 + 壳拉起的后端（直连的 SCM 服务不在列——它不占
    // 安装目录里的文件）。bat 在壳退出后跑，壳 PID 等待是自洽的兜底。
    pids: [process.pid, managedBackendPid()].filter((p): p is number => typeof p === "number"),
    appVersion: lastManifest?.version ?? "",
    files,
  };

  const manifestTmp = join(pending, "update-manifest.json.tmp");
  writeFileSync(manifestTmp, JSON.stringify(buildApplyManifest(plan, Math.floor(Date.now() / 1000)), null, 2), "utf8");
  renameSync(manifestTmp, join(pending, "update-manifest.json"));

  // 3) 先清理本次下载的 dl-<ts>（文件已完整复制到 pending/staged 并复核通过），
  //    再拉起执行器：避免 rmWithRetry（最长 10s）阻塞壳退出而与 bat 5s 宽限窗
  //    taskkill 撞车。
  await rmWithRetry(stagedRoot ?? payloadDir, "清理更新暂存子目录", true, true);
  stagedDir = null;
  stagedRoot = null;
  stagedManifest = null;

  // 4) 隐藏启动执行器（平台分支）：Windows = wscript 隐藏启动 bat（GUI 子系统
  //    进程零窗口，依据见 apply-update.ts 头注）；darwin = /bin/sh 直接跑
  //    apply-update.sh——Unix 没有「控制台窗口」的概念，detached + stdio
  //    ignore + unref 让脚本完全脱离壳的进程组与会话（setsid 等价物），壳退出
  //    不影响它；无需 osascript/nohup 包装（nohup 只防 SIGHUP，对 detached
  //    spawn 是多余的，见 buildApplySh 头注）。bat 路径的 Windows 行为不变。
  const { spawn } = await import("node:child_process");
  if (process.platform === "darwin") {
    const shPath = join(pending, "apply-update.sh");
    // 0o755：/bin/sh <path> 直跑其实不依赖执行位，但保留可执行位让排程现场
    // 可手工复跑（对账/取证时有用）。
    writeFileSync(shPath, buildApplySh(plan), { mode: 0o755 });
    const runner = spawn("/bin/sh", [shPath], { detached: true, stdio: "ignore" });
    runner.unref();
    ulog("apply-update.sh 已排程（/bin/sh detached 启动）", `目标版本 ${plan.appVersion}，等待 PID ${plan.pids.join(",")}`);
  } else {
    const batPath = join(pending, "apply-update.bat");
    const vbsPath = join(pending, "apply-update.vbs");
    // bat 必须 CRLF + ASCII 模板 + chcp 65001（支持中文用户目录路径）。
    writeFileSync(batPath, Buffer.from(toCrlf(buildApplyBat(plan)), "utf8"));
    writeFileSync(vbsPath, buildApplyVbs(batPath), "utf8");
    const vbsRunner = spawn("wscript.exe", [vbsPath], {
      detached: true,
      stdio: "ignore",
      windowsHide: true,
      windowsVerbatimArguments: false,
    });
    vbsRunner.unref();
    ulog("apply-update.bat 已排程（wscript 隐藏启动）", `目标版本 ${plan.appVersion}，等待 PID ${plan.pids.join(",")}`);
  }

  ulog("更新应用完成（壳即将退出，bat 接管）", "needsRestart=true");
  return { ok: true, needsRestart: true };
}

/** 安装目录（resources 的上级）：产线 = <install>\resources；dev 形态不排程
 *  （applyUpdate 仅在 app.isPackaged 时可达——见入口 guard）。 */
function installDir(): string {
  return join(process.resourcesPath, "..");
}

/** 递归复制目录（**全程 originalFs**——2026-12-0.2.17 事故：此函数曾只把
 *  mkdirSync/copyFileSync 换成 originalFs，readdirSync/statSync 用的却是
 *  顶部 import 的被 Electron 补丁版 fs。补丁版 statSync 把 `app.asar` 报成
 *  **目录**、readdirSync 能列出 asar 虚拟内容（build/icon.png 等），于是递归
 *  进了虚拟目录、originalFs copyFileSync 找不到真实文件报 ENOENT。教训：
 *  复制含 *.asar 的目录树，**每一个** fs 调用都必须绕过 asar 补丁，混用即翻车）。
 *
 *  darwin 执行位兜底：staged 里名为 `lxcode`（无扩展名的后端二进制，即
 *  resources/bin/lxcode）在复制落位后 chmodSync 0o755——copyFileSync 的源
 *  是打包 zip 解出来的文件，NTFS（打包机多为 Windows）不持久 POSIX 执行位、
 *  解出的副本常为 0644，后续 cp 落位链（apply-update.sh 的 do_deploy）虽然
 *  还有第二道 chmod，这里防线前移：staged 里就绪的副本在任何后续流程
 *  （手工复跑 sh、对账取证）里都可直接执行。只在 darwin 下做（chmod 在
 *  Windows 上对无扩展名文件是空转，不做白不做也不做——保持行为零变化）。 */
function copyTree(src: string, dst: string): void {
  const fs = loadOriginalFs();
  fs.mkdirSync(dst, { recursive: true });
  for (const name of fs.readdirSync(src)) {
    const s = join(src, name);
    const d = join(dst, name);
    if (fs.statSync(s).isDirectory()) copyTree(s, d);
    else {
      fs.copyFileSync(s, d);
      if (process.platform === "darwin" && name === "lxcode") {
        try {
          fs.chmodSync(d, 0o755);
        } catch {
          // 执行位兜底失败不阻断暂存（do_deploy 还有一道 chmod）——但保持
          // 静默吞错的语义收窄到 chmod 本身：复制失败照旧抛。
        }
      }
    }
  }
}

/** 暂存防御校验（copyTree 之后、排程之前）：清单里每个文件在 staged 必须以
 *  **普通文件**形态落位且大小与 payload 一致——0.2.17 事故的副本防线：若将来
 *  有人把复制路径换回被 asar 补丁的 fs（app.asar 会被误报成目录并递归出虚拟
 *  内容），这里会以「不是文件 / 大小不符」拦下排程，bat 拿到的 staged 永远是
 *  与安装目录同构的真实文件树。
 *
 *  target 侧同一道包含校验（installRoot 内）：buildApplyFileEntries 已对
 *  manifest 的 rel 做过 fail-closed 校验，这里对**最终计划**再验一遍——
 *  改动此处与 installDir 的任何人都可能悄悄打破「target 必在安装目录内」
 *  的不变式，落位点写了别处 bat 会照单执行（纵深防御，不是重复劳动）。 */
function verifyStagedFiles(files: ApplyFileEntry[], payloadDir: string, stagedRoot: string): void {
  const fs = loadOriginalFs();
  const installRoot = installDir();
  for (const f of files) {
    const rel = relative(stagedRoot, f.staged);
    if (!rel || rel.startsWith("..")) throw new Error(`暂存路径异常（不在 staged 下）: ${f.staged}`);
    const targetRel = relative(installRoot, f.target);
    if (!targetRel || targetRel.startsWith("..") || isAbsolute(targetRel)) {
      throw new Error(`落位路径异常（不在安装目录内）: ${f.target}——更新已中止（现有安装未受影响）`);
    }
    const payloadFile = join(payloadDir, rel);
    const st = (() => {
      try {
        return fs.statSync(f.staged);
      } catch (e) {
        throw humanFsError(e, `暂存缺文件（复制不完整）: ${rel}，更新已中止（现有安装未受影响）`);
      }
    })(); // 不是文件（目录/缺失）直接抛
    if (!st.isFile()) throw new Error(`暂存位不是普通文件: ${f.staged}——更新已中止（现有安装未受影响）`);
    const stPayload = fs.statSync(payloadFile); // payload 侧同样必须真实存在
    if (!stPayload.isFile() || stPayload.size !== st.size) {
      throw new Error(`暂存文件大小不符（payload ${stPayload.isFile() ? stPayload.size : "缺失"} vs staged ${st.size}）: ${rel}——更新已中止（现有安装未受影响）`);
    }
  }
}

// ---- 半替换自愈（C）与暂存指针恢复（B）（2026-12 降级审计修复）----
//
// apply-update.bat 的回滚只覆盖「可捕获失败」：断电/强杀发生在 stash 与收尾
// 之间时，磁盘上留下「.old 备份 + staged + 半替换的安装位」——bat 已经死了，
// 没人再来收尾。对策（启动时与 applyUpdate 入口共用一份编排）：
//   ① recoverInterruptedApply——铁证 = 任一 <target>.old 在场（stash 已开始、
//      替换未收尾）：.old 在的逐文件拷回安装位（拷成功才删 .old——失败留下次
//      启动重试自愈）；无 .old 且内容 == staged 新文件的是「更新新增文件」按
//      bat 回滚语义删除；无 .old 且内容不符的是未被触碰的原件，保持原样。
//      收尾清 staged + 写 apply-update.failed 标记（复用 bat 回滚的同一句
//      标记文本 → 现有 consumePendingUpdateFailure 映射链直接弹「已恢复
//      原版本」，不新增第二套文案）。
//   ② restoreStagedFromDisk——只有 staged 没有 .old = 替换从未开始（排程后
//      壳退出前断电）：从 update-manifest.json（v2）恢复内存暂存指针，「重试
//      apply 即可」的注释重新成立；清单缺失/文件不全 → 如实报「需重新下载」。
// 纯逻辑与 Electron 解耦（deps 注入 fs/sha256/log），单测按半替换状态机模拟
// （同 updater-copytree.test.mjs 的源码切取手法）。

/** 恢复逻辑的依赖注入口（main 进程传 originalFs + sha256 + ulog；测试传真身）。 */
export interface RecoverDeps {
  fs: typeof import("node:fs");
  sha256File: (p: string) => string;
  log: (msg: string) => void;
}

/** 读 update-manifest.json（v2）→ { appVersion, files }；不存在/格式坏/字段缺 → null。 */
export function readApplyManifest(
  pendingDir: string,
  deps: RecoverDeps,
): { appVersion: string; files: ApplyFileEntry[] } | null {
  try {
    const raw = deps.fs.readFileSync(join(pendingDir, "update-manifest.json"), "utf8");
    const m = JSON.parse(raw) as { version?: number; app_version?: string; files?: ApplyFileEntry[] };
    if (m.version !== 2 || !Array.isArray(m.files) || m.files.length === 0) return null;
    for (const f of m.files) {
      if (!f || typeof f.staged !== "string" || typeof f.target !== "string" || typeof f.sha256 !== "string") return null;
    }
    return { appVersion: m.app_version ?? "", files: m.files };
  } catch {
    return null;
  }
}

/** 半替换自愈：有 .old 铁证时逐文件回滚 + 清 staged + 写失败标记。 */
export function recoverInterruptedApply(
  pendingDir: string,
  deps: RecoverDeps,
): { recovered: boolean; restored: number; reason: string } {
  const stagedDir = join(pendingDir, "staged");
  const manifest = readApplyManifest(pendingDir, deps);
  if (!deps.fs.existsSync(stagedDir) || !manifest) {
    return { recovered: false, restored: 0, reason: "staged 或清单缺失——无半替换证据" };
  }
  const evidence = manifest.files.filter((f) => deps.fs.existsSync(`${f.target}.old`));
  if (evidence.length === 0) {
    return { recovered: false, restored: 0, reason: "无 .old 备份——替换从未开始（staged 完整，重试 apply 即可）" };
  }
  let restored = 0;
  let failed = 0;
  for (const f of manifest.files) {
    const old = `${f.target}.old`;
    try {
      if (deps.fs.existsSync(old)) {
        deps.fs.mkdirSync(dirname(f.target), { recursive: true });
        deps.fs.copyFileSync(old, f.target); // 拷成功才删 .old——失败留下次启动重试
        deps.fs.rmSync(old, { force: true });
        restored++;
      } else if (
        deps.fs.existsSync(f.target) &&
        deps.sha256File(f.target) === f.sha256 // 内容 == staged = 更新新增文件已落位 → 按回滚语义删除
      ) {
        deps.fs.rmSync(f.target, { force: true });
      }
      // 其余（无 .old 且内容不符）= stash 未触及的原件，保持原样
    } catch (e) {
      failed++;
      deps.log(`回滚 ${f.target} 失败（${e instanceof Error ? e.message : String(e)}）——留下次启动重试`);
    }
  }
  // 只有全部文件均无回滚失败时才删除 stagedDir；否则保留 stagedDir 作为下次启动重入自愈的证据。
  if (failed === 0) {
    try {
      deps.fs.rmSync(stagedDir, { recursive: true, force: true });
    } catch (e) {
      deps.log(`清理 staged 失败（${e instanceof Error ? e.message : String(e)}）——残留无害，下次启动再试`);
    }
  } else {
    deps.log(`尚有 ${failed} 个文件回滚失败，保留 staged 以便下次启动继续恢复`);
  }
  // 标记文本与 bat 回滚分支逐字一致（mapUpdateFailureMessage 命中既有映射，
  // 现有消费链直接弹「已恢复原版本」；apply-update.log 在断电场景可能不存在，
  // 详情指向壳侧 update.log）。
  deps.fs.writeFileSync(
    join(pendingDir, "apply-update.failed"),
    "lxcode update failed: replacement could not be completed and the previous version was restored. See apply-update.log in the update-pending folder.\n",
    "utf8",
  );
  return { recovered: true, restored, reason: `半替换已回滚（${restored}/${manifest.files.length} 个 .old 拷回）` };
}

/** 暂存指针恢复：staged + v2 清单齐全 → 内存指针可恢复的 { version, files }。 */
export function restoreStagedFromDisk(
  pendingDir: string,
  deps: RecoverDeps,
): { version: string; files: Record<string, string> } | null {
  const stagedDir = join(pendingDir, "staged");
  if (!deps.fs.existsSync(stagedDir)) return null;
  const manifest = readApplyManifest(pendingDir, deps);
  if (!manifest) return null;
  const files: Record<string, string> = {};
  for (const f of manifest.files) {
    if (!deps.fs.existsSync(f.staged)) return null; // 暂存不完整 → 不能恢复（调用方报「需重新下载」）
    // 键 = zip 风格正斜杠相对路径（manifest.files 的既有键形；applyUpdate 经
    // buildApplyFileEntries → join 再归一化，两种分隔符都吃，但保持同构）。
    files[relative(stagedDir, f.staged).replace(/\\/g, "/")] = f.sha256;
  }
  return { version: manifest.appVersion, files };
}

/** 启动链与 applyUpdate 入口共用的恢复编排（Electron 侧装配 deps）：
 *  先自愈半替换（有 .old 铁证 → 回滚 + 写 failed 标记，由现有消费链弹提示），
 *  再把幸存的 staged 恢复成内存暂存指针（无 .old = 替换从未开始 → 重试 apply
 *  即可）。返回给启动链的失败提示（无自愈时为 null）。 */
export function recoverPendingUpdateState(): string | null {
  const deps: RecoverDeps = {
    fs: loadOriginalFs(),
    sha256File: sha256,
    log: (msg) => ulog("更新恢复", msg),
  };
  const pending = join(app.getPath("userData"), "update-pending");
  const rec = recoverInterruptedApply(pending, deps);
  if (rec.recovered) {
    ulog("检测到上次更新半替换，已回滚", rec.reason);
    return mapUpdateFailureMessage(
      "lxcode update failed: replacement could not be completed and the previous version was restored. See apply-update.log in the update-pending folder.",
    );
  }
  ulog("启动恢复检查", rec.reason);
  const restored = restoreStagedFromDisk(pending, deps);
  if (restored && !stagedDir) {
    // 指针落回 update-staging/dl-<ts>/payload（复制而非直接指 pending/staged）：
    // applyUpdate 的编排是「rm pending → copyTree(payload → pending/staged)」，
    // 源若就是 pending/staged 会先被 rm 掉、再自拷——复制一份让既有编排原封不动。
    const staging = join(app.getPath("userData"), "update-staging");
    const stageRoot = join(staging, `dl-${Date.now()}`);
    const payload = join(stageRoot, "payload");
    copyTree(join(pending, "staged"), payload);
    stagedDir = payload;
    stagedRoot = stageRoot; // apply 收尾的 dl-<ts> 清理照常生效
    stagedManifest = { version: restored.version, url: "", sha256: "", size: 0, files: restored.files };
    ulog("暂存指针已从磁盘恢复", `${Object.keys(restored.files).length} 个文件（重试 apply 即可）`);
  } else if (!restored && deps.fs.existsSync(join(pending, "staged"))) {
    ulog("暂存不完整，无法恢复指针", "需重新下载更新");
  }
  return null;
}

function broadcast(progress: UpdateProgress): void {
  for (const win of BrowserWindow.getAllWindows()) {
    // 退出路径也会广播最后一次进度：窗口已销毁时 send 会抛「Object has
    // been destroyed」（与 main.ts pushToRenderer 同一条纪律），跳过即可。
    if (win.isDestroyed() || win.webContents.isDestroyed()) continue;
    win.webContents.send("update:progress", progress);
  }
}

/** 上次更新失败标记：apply-update.bat 失败/回滚时写入（ASCII 单行，见
 *  apply-update.ts）。壳启动时消费：24h 内有效 → 返回文本并删除（一次性，
 *  每个失败只打扰一次）；超 24h 或读失败 → 删除/忽略并返回 null（不抛）。
 *
 *  bat 只会写两条英文标记（2026-12 修复：原样透传给用户是英文硬伤）：
 *  * 文件锁（stash 重试耗尽）→ 映射中文人话——最常见根因是应用刚被重新打开；
 *  * 回滚（其它失败路径的兜底）→ 映射中文人话 + 指向 apply-update.log。
 *  映射做在这里（主进程）而不是渲染层：标记的英文原文只存在于 bat 源，
 *  消费口径单处收口，UpdateDialog 只展示 message 无需感知来源。 */
const FAILURE_MARKERS = [
  {
    match: "install files are locked",
    message: "安装文件被占用（应用可能被重新打开）；请关闭所有 Lxcode 窗口后重试",
  },
  {
    match: "previous version was restored",
    message: "替换未能完成，已恢复原版本；详情见 update-pending/apply-update.log",
  },
] as const;

function mapUpdateFailureMessage(raw: string): string {
  const marker = FAILURE_MARKERS.find((m) => raw.includes(m.match));
  return marker ? marker.message : raw;
}

export function consumePendingUpdateFailure(): string | null {
  const FAILED_FILE = "apply-update.failed";
  const MAX_AGE_MS = 24 * 60 * 60 * 1000;
  try {
    const fs = loadOriginalFs();
    const path = join(app.getPath("userData"), "update-pending", FAILED_FILE);
    if (!fs.existsSync(path)) return null;
    const text = fs.readFileSync(path, "utf8").trim();
    let message: string | null = null;
    if (text) {
      const age = Date.now() - fs.statSync(path).mtimeMs;
      if (age >= 0 && age < MAX_AGE_MS) message = mapUpdateFailureMessage(text);
      else ulog("丢弃过期更新失败标记", `${Math.round(age / 3600_000)}h 前`);
    }
    fs.rmSync(path, { force: true }); // 一次性：读过就删，下次启动不再打扰
    if (message) ulog("消费上次更新失败标记", message);
    return message;
  } catch (e) {
    // 标记读不出来不该挡住启动——留日志即可（下次启动会再试删）
    ulog("读取更新失败标记失败", e instanceof Error ? e.message : String(e));
    return null;
  }
}

// ---- 运行期周期检查（update-poll.ts 的装配；纯逻辑在 update-poll.ts 单测） ----

let poller: UpdatePoller | null = null;

/** 启动运行期周期检查（main.ts 装配时调一次）：
 *  - 首次检查延迟一个完整周期（6h+抖动）——启动时的检查由渲染层负责，不重复；
 *  - 发现新版本：update:available 推给渲染层（统一更新弹窗 UpdateDialog 消费，
 *    与「启动/手动检查发现新版本」走同一个弹窗）+ 托盘气泡；manifest 已留在
 *    lastManifest，渲染层走既有 download/apply 管线，语义不变；
 *  - 检查失败静默（网络差不能烦人；checkUpdate 已落 update.log 有迹可查）。
 *  与「更新必须重启才生效」的既有语义协调：提示文案由渲染层/托盘给出
 *  （「安装会重启应用」），这里只负责发现与通知。 */
export function startUpdatePolling(): void {
  if (poller) return;
  poller = createUpdatePoller({
    check: () => checkUpdate(),
    nextDelay: () => nextCheckDelayMs(),
    onAvailable: () => {
      const m = lastManifest;
      if (!m) return;
      const view = { version: m.version, size: m.size, notes: m.notes ?? [] };
      for (const win of BrowserWindow.getAllWindows()) {
        if (win.isDestroyed() || win.webContents.isDestroyed()) continue; // 同 broadcast：退出时窗口可能已销毁
        win.webContents.send("update:available", view);
      }
      notifyTrayUpdate(m.version);
      ulog("周期检查发现新版本", `${m.version}（已通知渲染层与托盘）`);
    },
    setTimer: (fn, ms) => setTimeout(fn, ms),
    clearTimer: (h) => clearTimeout(h as NodeJS.Timeout),
  });
  poller.start();
}

/** 停止周期检查（will-quit 收尾——不留悬挂定时器）。 */
export function stopUpdatePolling(): void {
  poller?.stop();
  poller = null;
}
