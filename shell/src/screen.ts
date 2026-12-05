// screen.ts —— 壳侧屏幕捕获模块（投屏第一阶段：只看）。
//
// 角色划分（internal/protocol/screen.go）：lxcode 后端跑在 SCM 服务（session 0）
// 抓不了用户桌面——ffmpeg 由本模块（壳，用户会话内）拉起；后端只做调度与转发。
// 通道：本模块 1s 轮询后端 GET /screen/ctl（命令电平：want/monitor/quality +
// 自身状态上报），按命令起停 ffmpeg；ffmpeg stdout（H.264 Annex B 裸流）按
// 访问单元（AU）切帧、加 13 字节帧头（FrameHeader，internal/protocol/screen.go）
// 后 POST 到 /screen/stream。
//
// ffmpeg 命令（GDI Desktop Duplication via lavfi ddagrab → NVENC/QSV/AMF/x264）：
//   ffmpeg -hide_banner -loglevel error -f lavfi
//     -i ddagrab=output_idx=N:framerate=30:draw_mouse=1
//     -c:v <encoder> <编码器分支码控参数，见 ffmpegArgs> 
//     -bf 0 -g 60 -f h264 pipe:1
// 回落链 h264_nvenc → h264_qsv → h264_amf → libx264（libx264 追加
// -x264-params keyint=60:repeat-headers=1 保证 SPS/PPS 周期重发；**且依赖
// -vf hwdownload,format=bgra,format=yuv420p**——ddagrab 出 D3D11 硬件帧，
// libx264 只吃系统内存帧且 high profile 只收 4:2:0，改动回落链/新增软编候选
// 时记得带这条下载+转换链，见 probeArgs 注释）。
//   * 码控参数按编码器分支发：qsv/amf 不认 NVENC 风格参数（详见 ffmpegArgs 注释）：
//     nvenc  -preset p1 -tune ull -rc constqp -qp X
//     qsv    -preset veryfast -low_power 0 -async_depth 1 -global_quality X（CQP）
//     amf    -usage ultralowlatency -rc cqp -qp_i X -qp_p X + 每 2s 强制 IDR
//           （本机驱动实测：ultralowlatency 抑制周期性 IDR 与 SPS/PPS 重发，
//           -g 不生效——黑屏根因，见 ffmpegArgs AMF 分注释）
//     x264   -preset veryfast -tune zerolatency -qp X + repeat-headers
//   * bf=0：无 B 帧 → 解码端零重排序延迟（安卓低延迟解码的关键参数）；
//   * g=60：2 秒一个关键帧——手机断线重连最多 2s 恢复画面；
//   * libx264 的 repeat-headers 让每个关键帧 AU 自带 SPS/PPS（MediaCodec 的
//     csd-0/csd-1 从它提取；NVENC 系默认在每个关键帧前写 SPS/PPS，同效）。
// 画质映射：qp 22（medium）/ 26（low）/ 18（high）——constqp 下码率随内容浮动，
// 「档位」表现为 qp 档位（Stage 1 不做逐内容码率控制）。
//
// 桌面轻提示（隐私）：投屏运行期间托盘 tooltip 变为「Lxcode — 正在投屏…」+
// displayBalloon 一次性气泡；主窗口侧经 pushToRenderer('screen:capturing', …)
// 推状态（渲染层自行决定怎么轻量展示）。
import { spawn, type ChildProcess } from "node:child_process";
import { accessSync } from "node:fs";
import { join } from "node:path";
import { request as httpRequest } from "node:http";
import type { Socket } from "node:net";
import { screen, type Tray } from "electron";
import { getTray } from "./tray";
import { IS_DEV_SHELL } from "./main";
import { cachedToken } from "./backend-remote";
import { adminSecret } from "./sidecar";
import { feedAnnexB, flushAu, resetAu, FRAME_FLAG_KEYFRAME } from "./screen-au";
import {
  restartTripped, shellReportsRunning, afterRestartAttempt, attemptSucceeded, newStartIntent, tripMessage,
  MAX_CONSECUTIVE_ERRORS, isAccessLostExit, highFpsHintMessage, FFMPEG_MIN_ALIVE_MS,
  ACCESS_LOST_SHORT_BACKOFF_MS, ACCESS_LOST_BACKOFF_MAX_MS, accessLostBackoffMs,
  fallbackParamChangeExempt, fallbackCaptureActive, HIGH_FPS_HINT_THRESHOLD,
  emptyAccessLostBudget, accessLostFail, accessLostRestartIssued, accessLostOnSuccess,
  accessLostFallbackDue, accessLostBudgetSurvivesParamChange, accessLostFallbackMessage,
  fallbackActiveMessage, FALLBACK_FPS, FALLBACK_ENCODER_CHAIN, gdigrabArgs,
  graceUntil, graceExempt, type AccessLostBudget,
} from "./screen-restart";
import { normalizeFps, normalizeQuality, gopSize, h264Level, backpressureBytes, bitrateBudget, QUALITY_QP } from "./screen-params";
import { setTrayHint } from "./tray";
import { lastInputInjectedAt } from "./input";
import {
  probeFailureKind,
  probeFailureKindOf,
  probeFailMessage,
  probeFailCacheHit,
  encodersListOutcome,
  type ProbeFailureKind,
  type ProbeFailMemory,
} from "./screen-probe";
export type { ProbeFailureKind } from "./screen-probe";
export { probeFailureKind };

const BACKEND = process.env.LXCODE_ADDR ?? "127.0.0.1:7789";

// ---- 观测：screen 模块的日志出口（可被 main.ts 接线到 renderer.log）----
// 主进程 console.log 不经过 webContents（main.ts 的 console-message 捕获不到
// 它），壳在打包形态下 stdout 不可见——探测/启动失败的原因就丢了。默认仍走
// console；main.ts 在装配时 SetScreenLogFn 注入 renderer.log 通道（与
// SetProjectCreate 同款模式），诊断不再依赖用户在终端里盯着 stdout。

/** screen 模块日志函数（默认 console.log；可被 SetScreenLogFn 替换）。 */
let screenLog: (line: string) => void = (line) => console.log(line);

/** 注入日志出口（main.ts 接线 appendRendererLog 用；传 null 回落 console）。 */
export function SetScreenLogFn(fn: ((line: string) => void) | null): void {
  screenLog = fn ?? ((line) => console.log(line));
}

/** screen 模块内部统一日志出口（前缀 [screen] 由调用方自带）。 */
function log(line: string): void {
  screenLog(line);
}

/** 壳↔后端屏端点用的 token（与 /rpc 同一份 remote.json 门）。每次现取缓存：
 *  token 轮换/开关后下一次轮询即生效——不要在模块加载时快照。 */
function token(): string {
  return cachedToken() ?? "";
}
/** 导出给 input.ts（投屏控制的注入通道与命令轮询同一份后端地址/凭证）。 */
export { BACKEND, token as screenToken };
const POLL_ONLINE_MS = 1000;
const POLL_OFFLINE_MS = 5000;
// 清晰度档 → qp 表移到 screen-params.ts（纯函数、可单测）；此处 re-export 供既有引用。
export { QUALITY_QP };

/** 帧头（与 Go protocol.FrameHeader 一致）：1 版本 + 1 flags + 3 保留 + 8 ts。 */
interface ShellState {
  running: boolean;
  monitor: number;
  encoder: string;
  width: number;
  height: number;
  // P1-1：当前命令档位随轮询上报——后端 screenState 填 ScreenState.Quality，
  // 手机端 UI 与 setScreenMonitor/setScreenQuality 的「沿用当前档」以此为准；
  // 不上报的话切显示器会用 quality 缺省值重置清晰度。
  quality?: string;
  // 当前执行帧率（screen-params 的 fps 链路；0 = 老协议，按 30 对待）。
  fps?: number;
  // ACCESS_LOST 预算耗尽后的 GDI 兼容模式兜底态（诊断面板可见「兼容模式
  // 捕获中」；后端不识别该键时忽略，不影响协议兼容）。
  fallback_active?: boolean;
  error?: string;
  err_kind?: "reason" | "ffmpeg_missing" | "encoder_unavailable";
  monitors: Array<{ id: number; name: string; primary: boolean; width: number; height: number; attached: boolean }>;
}

interface Command {
  want: boolean;
  monitor: number;
  quality: string;
  /** 目标帧率（30/60/120/144；0/缺席 = 默认 30——老后端不带该键）。 */
  fps?: number;
  /** P1-5：开始意图代数（后端每次 screen.start 递增；老后端无此键）。 */
  start_epoch?: number;
}

let ffmpeg: ChildProcess | null = null;
let ffmpegMonitor = -1;
let ffmpegEncoder = "";
let ffmpegQuality = "";
/** 当前 ffmpeg 的帧率（reconcile 参数变化判定 + 背压阈值 + 状态上报用）。 */
let ffmpegFps = 0;
let lastError = "";
let lastErrKind: ShellState["err_kind"] = undefined;
/** ffmpeg stderr 尾行环形缓冲（每次起进程清空）——崩溃时并入错误上报，
 *  「异常退出」必须带原因（真机教训：只报 code 时手机端完全无从排查）。 */
const STDERR_TAIL_MAX = 8;
const stderrTail: string[] = [];

/** 取 stderr 最后几行（拼成单行，去掉换行避免上报 JSON 里串行）。 */
function stderrTailText(): string {
  return stderrTail.slice(-STDERR_TAIL_MAX).join(" | ");
}
let wantCmd: Command = { want: false, monitor: 0, quality: "medium", fps: 0 };
/** 上一轮 reconcile 见过的 want 电平快照（参数变化判定的基准，0.3.68 Bug A）。
 *  兜底存续期间（runningFallback）豁免参数变化重启的判据 = want 电平轮间
 *  未变（不是与兜底进程的降级参数比）。 */
let lastWant: Command | null = null;
/** 当前 ffmpeg 是否为 GDI 兜底（gdigrab）进程：startFallbackFfmpeg 置位、
 *  stopFfmpeg 清位。兜底进程的参数（monitor=-1/fps=30）是降级语义、与命令
 *  电平天然不一致——0.3.68 Bug A 修：reconcile 的参数变化分支据此豁免
 *  （want 电平未变不杀兜底；电平变了/显式重试仍回主路径）。 */
let runningFallback = false;
/** ffmpeg 意外退出且即将由 reconcile 自动重启/切 GDI 恢复期间为 true，防止重启空窗向手机端抖动上报 running=false。 */
let recoveringRestart = false;
let pollTimer: NodeJS.Timeout | null = null;
let pollingActive = false;
let streamSocket: Socket | null = null;
let streamConnecting = false;
let monitorsCache: ShellState["monitors"] = [];

/** 当前是否正在投屏捕获（main.ts 托盘 tooltip 合流用，避免未投屏时误标「正在投屏」）。 */
export function isScreenCapturing(): boolean {
  return !!ffmpeg;
}

// ---- AU 切帧 → 帧头封装 → 推流（实现见 screen-au.ts；此处只留传输策略）----

let auTs = 0;
/** GOP 原子背压丢弃门：推流连接断连或背压跳过任意 P 帧后置 true，跳过残缺 GOP 剩余 P 帧，
 *  直到下一个完整 IDR 到达才恢复放行（杜绝花屏与 10Mbps 隧道浪费）。 */
let streamDropUntilKey = false;

/** 把一块 ffmpeg stdout 并进 AU 切帧器，产出的每帧（13 字节头 + AU）直接
 *  写进推流连接。时间戳在 emitFrame 里统一加（切帧器对时间戳无感）。 */
function feedStdout(chunk: Buffer): void {
  feedAnnexB(chunk, emitFrame);
}

/** emitFrame：帧 → 推流连接（GOP 原子背压丢帧：一旦背压或断流跳过任意非关键帧，
 *  跳过同一 GOP 后续所有 P 帧直到下一 IDR 恢复；关键帧永远放行重建参考链）。 */
function emitFrame(frame: Buffer): void {
  if (!streamSocket || streamSocket.destroyed || streamSocket.writableEnded) {
    streamDropUntilKey = true;
    // 后端重启或瞬断导致推流连接断开而 ffmpeg 仍在跑：自动重建推流连接
    if (ffmpeg && !streamConnecting) void startStreamSocket();
    return;
  }
  const isKey = (frame[1] & FRAME_FLAG_KEYFRAME) !== 0;
  auTs += Math.round(1000 / normalizeFps(ffmpegFps)); // 恒定帧距（诊断用；手机端不依赖它做解码时序）
  frame.writeBigUInt64BE(BigInt(auTs % 0xffffffffffff), 5);
  if (isKey) {
    streamDropUntilKey = false;
  } else {
    if (streamDropUntilKey) return;
    if (streamSocket.writableLength > backpressureBytes(ffmpegFps)) {
      streamDropUntilKey = true;
      return;
    }
  }
  streamSocket.write(frame);
}

// ---- ffmpeg 进程管理 ----

/** 编码器探测预热：投屏未启动时提前在后台把 probeEncoders 跑完（每个候选
 *  ~1s，串行最长 4 个 ≈ 数秒），真机「点开始要等好几秒」的根因之一——
 *  首次 startFfmpeg 现场探测把 start→出流的空窗拉长数秒，用户以为没点上
 *  又点。壳进程常驻，预热一次终身受益（结果模块级缓存）。
 *  **预热失败不置 lastError**（0.3.61「一直存在」误报的另一半根因）：用户没
 *  点投屏就开始报错，且渲染层 st.error 非空即显示——失败只进失败记忆
 *  （probeFailMemory，TTL 复述机制不变），等用户真点开始（startFfmpeg →
 *  probeEncoders 的 reportFailure=true 路径）时再以真实原因上报。
 *
 *  0.3.68 Bug B 修：预热改为**兜底重探**语义——首次预热失败（驱动瞬时故障）
 *  原实现壳启动后就再也不试，空闲段 probeFailMemory TTL 过期也没有触发者，
 *  成功结果可能永远缺席；现在空闲时每 PROBE_FAIL_TTL_MS 过后后台重探一次
 *  （全部在 `void` 链上，不阻塞轮询心跳，probeInFlight 去重防叠加）。
 *  main.ts 的显式调用保留为**首次触发**入口（首启 3s 那次预热），成功后
 *  ensureEncoderProbe 幂等短路。 */
export function warmUpEncoderProbe(): void {
  if (!SCREEN_SUPPORTED) return; // mac：无 ffmpeg 捕获链，探测无从谈起
  setTimeout(() => {
    void ensureEncoderProbe(false).then((list) => {
      log(`[screen] 编码器探测预热完成: ${list.join(", ") || "（无）"}`);
    });
  }, 3_000); // 壳启动稳定后 3s 再跑（不与启动期 IO 抢）
}

/** 探测失败重探间隔：空闲预热按它后台重试（失败记忆 TTL 同款节奏）。 */
const PROBE_WARM_RETRY_MS = 60_000;
/** 后台预热是否已排程（幂等：main.ts 显式调用 + 轮询环触发只排一次）。 */
let warmRetryScheduled = false;

/** 确保编码器探测结论可用（screen.ts 各 spawn 路径统一入口）：
 *  - 成功缓存（encoderProbe 非空）→ 同步返回，不 spawn 不等待；
 *  - 失败记忆 TTL 内 → 同步复述（doProbeEncoders 内部），不真实例化；
 *  - 其余 → 现场探测（probeInFlight 去重），完成后若仍失败**且**失败是新的
 *    （记忆时间戳前进 = 这次真实跑过），排一次后台重探（空闲段自愈）。
 *  report=false（预热语义）失败不置 lastError，只进失败记忆。 */
async function ensureEncoderProbe(report: boolean): Promise<string[]> {
  const bin = ffmpegPath();
  if (!bin) return [];
  const before = probeFailMemory?.at ?? 0;
  const list = await probeEncoders(bin, { reportFailure: report });
  if (list.length === 0 && (probeFailMemory?.at ?? 0) > before) {
    scheduleWarmRetry(); // 这次是真跑失败（非 TTL 复述）：空闲段后台重探一次
  }
  return list;
}

/** 失败后的一次性后台重探排程：延迟 = 失败 TTL（到期重试，不白跑）；
 *  probeInFlight 在途时跳过（自愈重探与用户触发的探测天然共用去重）。 */
function scheduleWarmRetry(): void {
  if (warmRetryScheduled || probeInFlight) return;
  warmRetryScheduled = true;
  setTimeout(() => {
    warmRetryScheduled = false;
    if (encoderProbe) return; // 已被别的路径探成
    void ensureEncoderProbe(false).then((list) => {
      log(`[screen] 编码器探测预热完成: ${list.join(", ") || "（无）"}`);
    });
  }, PROBE_WARM_RETRY_MS);
}

/** ffmpeg 可执行文件：LXCODE_FFMPEG 覆盖 → bundled（resources/bin/ffmpeg.exe，
 *  精简构建随壳打包，见 docs/ffmpeg-build.md）→ PATH（用户自装的 full 版）。 */
function ffmpegPath(): string | null {
  const override = process.env.LXCODE_FFMPEG;
  if (override) {
    return existsExecutable(override) ? override : null;
  }
  // 打包形态：extraResources 的 bin/ 里带了 bundled ffmpeg（开发模式无此目录，跳过）
  try {
    const bundled = join(process.resourcesPath ?? "", "bin", "ffmpeg.exe");
    if (bundled && existsExecutable(bundled)) return bundled;
  } catch {
    /* 开发模式 process.resourcesPath 不存在或不可用 → 走 PATH */
  }
  for (const dir of (process.env.PATH ?? "").split(";")) {
    if (!dir) continue;
    const p = join(dir.trim(), "ffmpeg.exe");
    if (existsExecutable(p)) return p;
  }
  // Git Bash 形态下 PATH 分隔是 ":"；兜底再按 ":" 扫一遍
  for (const dir of (process.env.PATH ?? "").split(":")) {
    if (!dir || !dir.includes("/")) continue;
    const p = join(dir.trim(), "ffmpeg.exe");
    if (existsExecutable(p)) return p;
  }
  return null;
}

function existsExecutable(p: string): boolean {
  try {
    accessSync(p, 1 /* X_OK */);
    return true;
  } catch {
    return false;
  }
}

/** 探测编码器可用性——**真实例化**，不是 `-encoders` 文本匹配：
 *  `-encoders` 列出的是编译进 exe 的编码器名，与机器上有没有对应显卡无关
 *  （2026-10 真机：AMD 卡上 `-encoders` 照列 h264_nvenc → 回落链选中它 →
 *  运行时 `Cannot load nvcuda.dll` → 立即异常退出，手机端只见「ffmpeg 异常
 *  退出」）。所以先用 `-encoders` 预筛掉编译期就缺的候选（零成本、同时支撑
 *  「真的缺编码器」的判定），再对剩下的逐个跑最小真实管线（同款参数 +
 *  -frames:v 1，只开路到 muxer 就收，~1s），实际能出帧的才进回落链。
 *  缓存：成功终身（显卡能力不会中途消失）；全失败带 TTL（60s，驱动瞬时
 *  故障不该把投屏钉死），且失败时按原因写 lastError（见 probeEncoders）。 */
let encoderProbe: string[] | null = null;
const PROBE_CHAIN = ["h264_nvenc", "h264_qsv", "h264_amf", "libx264"] as const;

// 探测失败记忆（真实原因 + TTL 起点）：类型与纯逻辑在 screen-probe.ts。
// TTL 内不能只返回 []——reconcile 每次 start 前会清 lastError，TTL 命中若
// 不复述原因，startFfmpeg 会落到「缺编码器」方向的兜底文案（0.3.56 实撞：
// 驱动问题被误报成重装 ffmpeg）。TTL 命中时以它重建 lastError/lastErrKind。
let probeFailMemory: ProbeFailMemory | null = null;

/** 单个编码器的最小真实管线（返回码 0 = 编码器真的能出帧）。
 *  参数与 ffmpegArgs 各分支一致（改码控参数时两处同步）。探测恒按 30fps/
 *  1080p 基准跑——它只验证「编码器能出帧」，与目标帧率/分辨率无关。 */
function probeArgs(encoder: string, qp: string): string[] {
  const br = bitrateBudget("low", 30);
  const args = [
    "-hide_banner", "-loglevel", "error",
    "-f", "lavfi", "-i", "ddagrab=output_idx=0:framerate=30:draw_mouse=1",
    "-c:v", encoder,
  ];
  if (encoder === "h264_nvenc") {
    args.push(
      "-preset", "p1", "-tune", "ull", "-rc", "vbr", "-cq", qp,
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  } else if (encoder === "h264_amf") {
    args.push(
      "-usage", "ultralowlatency", "-rc", "vbr_latency",
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
      "-forced_idr", "1", "-force_key_frames", "expr:gte(t,n_forced*2)",
    );
  } else if (encoder === "h264_qsv") {
    args.push(
      "-preset", "veryfast", "-low_power", "0", "-async_depth", "1",
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  } else {
    // libx264 只吃系统内存帧：ddagrab 输出 D3D11 硬件帧，必须先
    // hwdownload,format=bgra 落回内存，**再 format=yuv420p**——x264 的
    // high profile 只收 4:2:0（BGRA 直灌会报「high profile doesn't support
    // 4:4:4」，本机实测 2026-11）；硬编三路（nvenc/qsv/amf）直接吃 D3D11 帧，
    // 不加。**改动回落链时注意**：新增纯软编候选同样需要这条下载+转换链。
    args.push("-vf", "hwdownload,format=bgra,format=yuv420p",
      "-preset", "veryfast", "-tune", "zerolatency",
      "-x264-params", "keyint=60:min-keyint=60:repeat-headers=1:scenecut=0",
      "-crf", qp, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  }
  // 兼容性约束（与 ffmpegArgs 同步——改这里必须改那里）：显式钉死 profile/level，
  // 不让编码器用默认值（AMF 默认可能报 High 5.2 级别，超出部分手机解码器的
  // profileLevels 支持表 → MediaCodec.configure「该设备不支持此流参数」）。
  // 探测基准 1080p@30 → level 4.2（h264Level 的最小档）。
  args.push("-profile:v", "high", "-level:v", "4.2");
  // 1 帧就收：不落盘、不给壳的 stdout 泵喂帧（走单独子进程）；null 化由
  // "-frames:v 1 -f h264 pipe:1" + 立即 drain 实现（精简构建没有 null muxer）。
  args.push("-bf", "0", "-g", "60", "-frames:v", "1", "-f", "h264", "pipe:1");
  return args;
}

/** 单候选探测 + stderr 尾行收集（probeOne 与崩溃上报共用同款缓冲策略）。 */
interface ProbeOutcome {
  ok: boolean;
  stderrTail: string;
}

function probeOne(bin: string, encoder: string): Promise<ProbeOutcome> {
  return new Promise<ProbeOutcome>((resolve) => {
    const p = spawn(bin, probeArgs(encoder, "26"), {
      stdio: ["ignore", "ignore", "pipe"],
      windowsHide: true,
    });
    const tail: string[] = [];
    p.stderr?.on("data", (d: Buffer) => {
      for (const line of d.toString().split(/\r?\n/)) {
        const msg = line.trim();
        if (msg) tail.push(msg);
      }
      if (tail.length > STDERR_TAIL_MAX * 2) tail.splice(0, tail.length - STDERR_TAIL_MAX);
    });
    let settled = false;
    const done = (ok: boolean): void => {
      if (!settled) { settled = true; try { p.kill(); } catch { /* already dead */ } resolve({ ok, stderrTail: tail.slice(-STDERR_TAIL_MAX).join(" | ") }); }
    };
    p.on("error", () => done(false));
    p.on("close", (code) => done(code === 0));
    setTimeout(() => done(false), 15_000); // x264 1 帧 <1s；15s 是死机/驱动卡死的保险
  });
}

/** `-encoders` 输出的文本匹配预筛：编译期就没编进去的候选直接跳过（不必
 *  再花 1s 真实例化吃一次必然的失败）。**只做预筛不做判定**——在列不代表
 *  机器上能用（AMD 卡照样列 nvenc，运行时才炸），最终仍以真实例化为准。 */
export function parseEncodersList(output: string, candidates: readonly string[]): { present: string[]; missing: string[] } {
  const present: string[] = [];
  const missing: string[] = [];
  for (const e of candidates) {
    // -encoders 行形如「 V....D h264_nvenc  NVIDIA NVENC H.264 encoder (codec h264)」；
    // 用带边界的匹配避免前缀撞名（如未来出现 h264_nvenc2）。
    const re = new RegExp(`^\\s*[VAFS.]+[.\\w]*\\s+${e}\\s`, "m");
    (re.test(output) ? present : missing).push(e);
  }
  return { present, missing };
}

/** `-encoders` 子命令的执行结果。ok=false = ffmpeg 本体都跑不起来（spawn
 *  失败 / 超时且零输出）——此时预筛不可信，**绝不能**拿空输出判「缺编码器」
 *  （0.3.61 实撞：模拟器场景 spawn 失败 → out="" → 四候选全 missing →
 *  encoders_missing 误报「缺编译产物请重装」）。ok=true 但超时截断时 out 可能
 *  是残串——残串按实际内容判定（文本匹配是子串/行首匹配，截断只可能漏、
 *  不会多报）。 */
export interface EncodersListResult {
  ok: boolean;
  out: string;
  /** 进程退出码（spawn error / 超时出口为 null）——list_unavailable 细分
   *  0xC0000135（STATUS_DLL_NOT_FOUND → 「缺运行时 DLL」）要用，见
   *  probeFailMessage。 */
  exitCode: number | null;
}

function listEncoders(bin: string): Promise<EncodersListResult> {
  return new Promise<EncodersListResult>((resolve) => {
    const p = spawn(bin, ["-hide_banner", "-encoders"], { stdio: ["ignore", "pipe", "ignore"], windowsHide: true });
    let out = "";
    p.stdout?.on("data", (d: Buffer) => { out += d.toString(); });
    let settled = false;
    let code0: number | null = null;
    let timer: NodeJS.Timeout | null = null;
    // 判真伪（收口在 screen-probe.ts 的 encodersListOutcome，测试与生产同一份）：
    // 正常零退出 = 成功；spawn error、非零退出、超时只有真的收到了输出才算
    // 成功（残串按实际内容判定）——**退出码必须看**：进程被拉起但非零退出
    // + stdout 空 = ffmpeg 本体坏了/被杀软拦截，判 ok=true 会重演「缺编码器」
    // 误报（0.3.62 复现路径）。
    const done = (ranToCompletion: boolean, exitCode: number | null = null): void => {
      if (settled) return;
      settled = true;
      if (timer) clearTimeout(timer);
      const code = exitCode ?? code0;
      resolve({ ...encodersListOutcome(ranToCompletion, out, code), exitCode: code });
    };
    p.on("error", () => done(false));
    p.on("close", (c) => { code0 = c; done(true, c); });
    timer = setTimeout(() => {
      try { p.kill(); } catch { /* already dead */ }
      done(false);
    }, 10_000);
  });
}

/** reportFailure：失败时是否写 lastError 上报。startFfmpeg 路径（用户点了
 *  开始）= true；warmUp 预热路径 = false——预热失败只进失败记忆不置
 *  lastError，避免用户没点投屏就「一直存在」地报错（0.3.61）。TTL 命中分支
 *  里的复述同样受它约束：预热阶段命中 TTL 复述也不会把错误顶进 lastError。
 *  在途去重：warmUp（壳启动 3s）与轮询循环触发的探测可能并发重入，共用同
 *  一个 promise（settle 时清空）——否则双份 4×15s 的 ffmpeg 实例探测。 */
let probeInFlight: Promise<string[]> | null = null;
/** 探测关键路径打点（0.3.68 Bug B 诊断探针）：探测任务在轮询环上 await 的
 *  真实时长（ticker 启动到结束）。probeEncoders 有多层缓存短路，正常路径
 *  <1ms；打点让「探测拖死轮询心跳」在 renderer.log 里直接可见（>2s 告警），
 *  不用再靠症状猜。*/
let probeBlockMs = 0;
async function probeEncoders(bin: string, opts: { reportFailure?: boolean } = {}): Promise<string[]> {
  const report = opts.reportFailure ?? true;
  probeBlockMs = 0;
  if (encoderProbe) return encoderProbe;
  if (probeInFlight) return probeInFlight;
  const t0 = Date.now();
  probeInFlight = doProbeEncoders(bin, report).finally(() => {
    probeBlockMs = Date.now() - t0;
    probeInFlight = null;
  });
  return probeInFlight;
}

async function doProbeEncoders(bin: string, report: boolean): Promise<string[]> {
  // TTL 命中：复述上次探测的真实失败原因（reconcile 每轮 start 前清了
  // lastError，不复述的话 startFfmpeg 会落「缺编码器」兜底——0.3.56 实撞）。
  const hit = probeFailCacheHit(probeFailMemory, Date.now());
  if (hit) {
    if (report) {
      lastError = hit.message;
      lastErrKind = "encoder_unavailable";
    }
    return [];
  }
  const enc = await listEncoders(bin);
  if (!enc.ok) {
    // ffmpeg 本体跑不起来（spawn 失败/超时零输出）——预筛不可信，**跳过
    // 预筛**：四候选全部送真实例化探测。真实例化同样跑不起来的话按
    // encoders_list_unavailable 报（「ffmpeg 本体执行失败」），与「缺编译
    // 产物」（重装 ffmpeg）明确区分——空输出判 missing 是 0.3.61 的误报根因。
    log("[screen] -encoders 执行失败（无有效输出）——跳过预筛，全部候选走真实例化探测");
    return probeAll(bin, [...PROBE_CHAIN], "encoders_list_unavailable", report, enc.exitCode);
  }
  const { present } = parseEncodersList(enc.out, PROBE_CHAIN);
  const available: string[] = [];
  const failedTails: string[] = [];
  for (const e of present) {
    const r = await probeOne(bin, e);
    if (r.ok) available.push(e);
    else failedTails.push(`${e}: ${r.stderrTail || "无输出"}`);
  }
  if (available.length > 0) {
    encoderProbe = available;
    probeFailMemory = null; // 显卡能力恢复：清掉旧失败记忆，不再复述
    return encoderProbe;
  }
  // 全失败：区分「exe 里根本没编这些编码器」（重装 ffmpeg）与「在列但起不
  // 来」（显卡驱动/桌面复制），并附 ffmpeg 输出摘要。失败带 TTL 缓存，
  // **真实原因与时间戳一起缓存**——TTL 内的重试要报同一真实原因。
  // 分类用 probeFailureKindOf：**全部**候选都缺才判 missing（文案说「都不在
  // 编译产物里」），部分缺失走驱动方向并点名缺失名单——任一缺失就报
  // missing 的旧语义与文案不匹配（0.3.62）。
  return recordProbeFailure(
    probeFailureKindOf(PROBE_CHAIN.filter((e) => !present.includes(e)), PROBE_CHAIN),
    failedTails,
    report,
    PROBE_CHAIN.filter((e) => !present.includes(e)),
  );
}

/** 预筛不可信（-encoders 跑不起来）时的全量探测：四候选全送真实例化；任一
 *  成功即成功缓存，全失败按 fallbackKind（encoders_list_unavailable）收口。
 *  exitCode = 触发失败的 `-encoders` 退出码（list_unavailable 细分
 *  0xC0000135 文案要穿过 recordProbeFailure 到 probeFailMessage）。 */
async function probeAll(
  bin: string, candidates: string[], fallbackKind: ProbeFailureKind, report: boolean,
  exitCode: number | null = null,
): Promise<string[]> {
  const available: string[] = [];
  const failedTails: string[] = [];
  for (const e of candidates) {
    const r = await probeOne(bin, e);
    if (r.ok) available.push(e);
    else failedTails.push(`${e}: ${r.stderrTail || "无输出"}`);
  }
  if (available.length > 0) {
    encoderProbe = available;
    probeFailMemory = null; // 显卡能力恢复：清掉旧失败记忆，不再复述
    return encoderProbe;
  }
  return recordProbeFailure(fallbackKind, failedTails, report, [], exitCode);
}

/** 探测全失败的收口：组装真实原因文案 + 写失败记忆（TTL 起点）+ 按需上报
 *  lastError（warmUp 预热路径 report=false——失败只进记忆，等用户真点开始
 *  再报）。所有失败出口共用（kind 分类与文案不得漂移）。missing=预筛判缺
 *  的候选名单（部分缺失时文案点名，见 probeFailMessage）；exitCode=触发
 *  失败的 `-encoders` 退出码（0xC0000135 → 「缺运行时 DLL」细分文案）。 */
function recordProbeFailure(kind: ProbeFailureKind, failedTails: string[], report: boolean, missing: string[] = [], exitCode: number | null = null): string[] {
  const summary = failedTails.join(" || ");
  const message = probeFailMessage(kind, summary, missing, exitCode);
  probeFailMemory = { kind, message, at: Date.now(), exitCode };
  if (report) {
    lastError = message;
    lastErrKind = "encoder_unavailable";
  }
  log(`[screen] 编码器探测全失败（${kind}${report ? "" : "，预热不上报"}）：${message}`);
  return [];
}

/** 组装 ffmpeg 参数（monitor/quality/encoder/fps + 实际输出分辨率）。码控参数
 *  **按编码器分支**发——qsv/amf 不认 NVENC 风格的 `-preset p1 -tune ull -rc
 *  constqp`（本机 AMD 实测 `Undefined constant or missing '(' in 'p1'`），回落
 *  编码器必须各用各的参数面。清晰度档统一为 qp 档（QUALITY_QP），各分支落到
 *  自己的码控参数：
 *    nvenc  → constqp + -qp；amf → cqp + -qp_i/-qp_p；qsv → CQP + -global_quality
 *    （qsv 顶层无 -rc/-qp_i 选项，CQP 经 AVCodecContext.global_quality 表达）；
 *    libx264 → -qp（zerolatency tune）。
 *  ultra 档（qp 14）不带额外 maxrate 上限——取舍见 screen-params.ts 的
 *  isUltra 注释。
 *
 *  level 自适应：不钉 4.1——按「每秒宏块数」选最小满足档（h264Level）。
 *  原值 4.1 在 1080p@30 下兼容面最广，但 144fps 需要 5.2、4K@30 本身就超
 *  4.1 上限（此前靠编码器宽容度在跑）；安卓端 MediaCodec 拒绝 level 时走
 *  configure 降级链/报错，诊断面板可见 SPS level。 */
function ffmpegArgs(monitor: number, quality: string, encoder: string, fps: number, width = 0, height = 0): string[] {
  const safeMonitor = Number.isInteger(monitor) && monitor >= 0 ? monitor : 0;
  const q = normalizeQuality(quality);
  const qp = QUALITY_QP[q] ?? QUALITY_QP.medium;
  const f = normalizeFps(fps);
  const br = bitrateBudget(q, f);
  const args = [
    "-hide_banner", "-loglevel", "error",
    "-f", "lavfi", "-i", `ddagrab=output_idx=${safeMonitor}:framerate=${f}:draw_mouse=1`,
    "-c:v", encoder,
  ];
  if (encoder === "h264_nvenc") {
    // NVENC 低延迟封顶 VBR：静态桌面省带宽、滚动/窗口切换不超过 maxrate，避免打爆公网隧道
    args.push(
      "-preset", "p1", "-tune", "ull", "-rc", "vbr", "-cq", qp,
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  } else if (encoder === "h264_amf") {
    // 本机 AMD 实测通过：vbr_latency 在 ultralowlatency 模式下受控于 b:v/maxrate/bufsize
    // （实测 1080p@30 高动态输出稳定贴合目标码率，避免纯 CQP 飙到 20~40Mbps 打爆 10Mbps 隧道）；
    // 仍保留 -forced_idr + -force_key_frames 强制每 2s 出完整 SPS+PPS+IDR。
    args.push(
      "-usage", "ultralowlatency", "-rc", "vbr_latency",
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
      "-forced_idr", "1", "-force_key_frames", "expr:gte(t,n_forced*2)",
    );
  } else if (encoder === "h264_qsv") {
    args.push(
      "-preset", "veryfast", "-low_power", "0", "-async_depth", "1",
      "-b:v", `${br.targetKbps}k`, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  } else if (encoder === "libx264") {
    // 同 probeArgs libx264 分支：纯软编只吃系统内存帧，先 hwdownload,format=bgra
    // 落回内存再 format=yuv420p；用 crf + maxrate/bufsize 做 VBV 码率封顶。
    args.push("-vf", "hwdownload,format=bgra,format=yuv420p",
      "-preset", "veryfast", "-tune", "zerolatency",
      "-x264-params", `keyint=${gopSize(f)}:min-keyint=${gopSize(f)}:repeat-headers=1:scenecut=0`,
      "-crf", qp, "-maxrate", `${br.maxKbps}k`, "-bufsize", `${br.bufKbps}k`,
    );
  } else {
    args.push("-qp", qp);
  }
  // 兼容性约束：显式 -profile:v high + level 自适应（不让编码器用默认值；
  // level 按 fps×分辨率算最小满足档——4.2 覆盖 ≤60fps@1080p，120/144fps
  // 或更高分辨率升 5.1/5.2，见 screen-params.ts h264Level。安卓端
  // MediaCodec 不支持所选 level 时 configure 拒绝 → 降级链/诊断可见）。
  args.push("-profile:v", "high", "-level:v", h264Level(f, width, height));
  args.push("-bf", "0", "-g", String(gopSize(f)), "-f", "h264", "pipe:1");
  return args;
}

/** 起 ffmpeg（monitor/quality/encoder/fps 已定）。编码器按可用性回落。 */
async function startFfmpeg(monitor: number, quality: string, fps: number): Promise<void> {
  monitor = Number.isInteger(monitor) && monitor >= 0 ? monitor : 0;
  const bin = ffmpegPath();
  if (!bin) {
    lastError = "找不到 ffmpeg——请安装 ffmpeg 并加入 PATH（或设置 LXCODE_FFMPEG 指向 ffmpeg.exe）";
    lastErrKind = "ffmpeg_missing";
    log(`[screen] ${lastError}`);
    return;
  }
  const available = await ensureEncoderProbe(true);
  // 日志如实化（0.3.68 Bug B）：探测有三层缓存（成功缓存 / TTL / 在途去重），
  // 这里绝大多数时候是**命中**，只有首次才真实例化——「（真实例化）」字样
  // 曾让 0.3.68 的事故取证误判「每次重启都跑 4×~1s 探测」。真实例化耗时
  // 见 probeBlockMs（关键路径打点）。
  log(`[screen] 编码器探测${probeBlockMs > 50 ? `（真实例化 ${probeBlockMs}ms）` : "（缓存命中）"}: ${available.join(", ") || "（无）"}`);
  const chain = ["h264_nvenc", "h264_qsv", "h264_amf", "libx264"];
  const encoder = chain.find((e) => available.includes(e));
  if (!encoder) {
    // 探测失败时 probeEncoders 已按原因写好 lastError（缺编码器 vs 驱动/桌面
    // 复制起不来，附 ffmpeg 输出摘要；TTL 命中分支也会复述上次缓存的真实
    // 原因，见 probeFailCacheHit）——这里只兜「无任何探测记录的极端竞态」
    // （探测与本次判定之间 lastError 被并发清写、或 probeEncoders 走到
    // available 为空却没写 lastError 的不可能路径），不再有 TTL 误报窗口。
    if (!lastError) {
      lastError = "ffmpeg 里没有可用的 H.264 编码器（nvenc/qsv/amf/libx264 都没有）——请重新安装完整版 ffmpeg（见 docs/ffmpeg-build.md）";
      lastErrKind = "encoder_unavailable";
    }
    log(`[screen] ${lastError}`);
    return;
  }
  await startStreamSocket();
  ffmpegQuality = quality;
  ffmpegMonitor = monitor;
  ffmpegEncoder = encoder;
  ffmpegFps = normalizeFps(fps);
  resetAu();
  auTs = 0;
  streamDropUntilKey = false;
  // level 自适应需要输出分辨率：显示器原生素材不缩放（清晰度基线）。枚举表
  // 顺序与 DXGI 不保证一致（见 enumerateMonitors 注释），但 level 只用于量级
  // 判定，近似分辨率足够。
  const mon = monitorsCache.find((m) => m.id === monitor) ?? monitorsCache[monitor];
  const monW = mon?.width ?? 0;
  const monH = mon?.height ?? 0;
  log(`[screen] 启动 ffmpeg: monitor=${monitor} encoder=${encoder} quality=${quality} fps=${ffmpegFps} level=${h264Level(ffmpegFps, monW, monH)}`);
  ffmpeg = spawn(bin, ffmpegArgs(monitor, quality, encoder, ffmpegFps, monW, monH), {
    stdio: ["ignore", "pipe", "pipe"],
    windowsHide: true,
  });
  recoveringRestart = false;
  accessLostBudget = accessLostRestartIssued(accessLostBudget);
  // 重启 grace（2s）：**只在 ACCESS_LOST 链上授予**（窗口未结 = 本次启动是
  // ACCESS_LOST 失败后的重启/参数变化重启——后者窗口内预算保留，同属链上）。
  // 首启/窗口过期后的启动不授予：spawn 即崩的持久故障每次都拿 2s 免计重试
  // 会让通用熔断永远够不着（graceExempt 注释）。grace 内的非 ACCESS_LOST
  // 失败中性处理（不记账不清零），close 回调消费。
  if (accessLostBudget.windowStarted !== 0) {
    graceUntilTs = graceUntil(Date.now());
  }
  const thisSpawn = ffmpeg; // 实例身份：stdout/stderr/close 回调迟到时对照当前实例，严禁旧进程残余字节污染新流
  ffmpegSpawnedAt = Date.now();
  ffmpeg.stdout?.on("data", (d: Buffer) => {
    if (ffmpeg !== thisSpawn) return;
    feedStdout(d);
  });
  stderrTail.length = 0;
  ffmpeg.stderr?.on("data", (d: Buffer) => {
    if (ffmpeg !== thisSpawn) return;
    for (const line of d.toString().split(/\r?\n/)) {
      const msg = line.trim();
      if (!msg) continue;
      log(`[screen][ffmpeg] ${msg}`);
      stderrTail.push(msg);
      if (stderrTail.length > STDERR_TAIL_MAX * 2) stderrTail.splice(0, stderrTail.length - STDERR_TAIL_MAX);
    }
  });
  ffmpeg.on("error", (e) => {
    lastError = `ffmpeg 进程启动失败: ${e.message}`;
    lastErrKind = "reason";
  });
  ffmpeg.on("close", (code) => {
    log(`[screen] ffmpeg 退出 code=${code}`);
    // 实例一致性闸门：close 是异步事件——旧进程被 stopFfmpeg kill（或参数
    // 变化重启被替换）后，它的 close 回调可能迟到，此刻 ffmpeg 已指向新实例
    // 或已置 null。旧实例的退出**不属于当前会话**：不计成败（否则 stop→start
    // 场景下旧进程的短命算到新会话头上，多累加一次连败）、不发错误上报，只做
    // 清理（若它还是当前实例才置 null；不是则绝不能碰新实例的引用）。
    if (ffmpeg !== thisSpawn) {
      log(`[screen] 忽略旧实例退出（已被停止或替换）code=${code}`);
      return;
    }
    // P0-1：按**存活时长**判定本次尝试成败——spawn 成功但存活 < 2s（锁屏/
    // 驱动坏的常态）算失败，连败计数累加，达上限熔断；存活 ≥ 2s 才清零。
    // ACCESS_LOST 补丁（2026-11-24 真机诊断）：存活过门槛但以 ACCESS_LOST
    // 退出（stderr 特征 887a0026/AcquireNextFrame failed）也算**失败**——
    // 否则 144fps 下 ~4.8s 一死的连环重启每次都被清零，熔断永不触发。
    const lifetime = ffmpegSpawnedAt > 0 ? Date.now() - ffmpegSpawnedAt : 0;
    ffmpegSpawnedAt = 0;
    const tail = stderrTailText();
    const accessLost = isAccessLostExit(tail);
    const ok = attemptSucceeded(lifetime, accessLost);
    // grace 豁免：跟随 ACCESS_LOST 重启后 2s 内的非 ACCESS_LOST 失败不计
    // 预算（中性处理——不当成功清零、不当失败累加），区分「存活了」与
    // 「不算失败」；ACCESS_LOST 退出不受豁免（靠预算累计判定的病）。
    const exempted = graceExempt(graceUntilTs, Date.now(), accessLost);
    graceUntilTs = 0;
    if (exempted) {
      log(`[screen] 重启后 grace 窗口内的非 ACCESS_LOST 退出（存活 ${lifetime}ms）——不计入失败预算`);
    } else if (accessLost && !ok) {
      // ACCESS_LOST 时间窗预算：窗口内记账，超预算转 gdigrab 兜底（不停流）。
      accessLostBudget = accessLostFail(accessLostBudget, Date.now());
      // 0.3.68 Bug B 修：退避序列化（500ms → 1s → 2s → 4s → 封顶 8s）——
      // 固定 500ms 的高频 DDA 会话重建本身易诱发瞬态失败（拓扑抖动下的
      // 重启风暴病根之一）；退避逐次拉开失败间隔，10s 窗口预算内给
      // DWM/DXGI 收敛时间。非 AL 路径维持旧节奏（500ms 下限门不动）。
      const backoff = ffmpegFps > 60 ? accessLostBackoffMs(accessLostBudget.attempts) : ACCESS_LOST_SHORT_BACKOFF_MS;
      accessLostRetryAt = Date.now() + backoff;
      const due = accessLostFallbackDue(accessLostBudget);
      const hint = ffmpegFps > 60 && accessLostBudget.attempts >= HIGH_FPS_HINT_THRESHOLD
        ? `（${highFpsHintMessage()}）`
        : "";
      lastError = due
        ? accessLostFallbackMessage()
        : `桌面复制失效（ACCESS_LOST），${backoff}ms 后自动重试（窗口内第 ${accessLostBudget.attempts} 次）${hint}`;
      lastErrKind = "reason";
      if (ffmpegFps > 60 && accessLostBudget.attempts >= HIGH_FPS_HINT_THRESHOLD) {
        log(`[screen] ACCESS_LOST 退避 ${backoff}ms（序列 500ms→${ACCESS_LOST_BACKOFF_MAX_MS / 1000}s 封顶，窗口内第 ${accessLostBudget.attempts} 次）`);
      }
      if (due) log("[screen] ACCESS_LOST 预算耗尽——下次重启切 GDI 兼容模式捕获（gdigrab，30fps）");
    } else if (ok) {
      restartFailures = 0;
      // 真实成功：预算只在窗口自然过期后清（窗口内不清——周期性抖动的
      // 存活空档恰恰呈成功形态，清了预算就永远凑不满，见
      // accessLostOnSuccess 注释）。
      accessLostBudget = accessLostOnSuccess(accessLostBudget, Date.now());
    } else {
      restartFailures = afterRestartAttempt(false, restartFailures);
    }
    ffmpeg = null;
    ffmpegEncoder = "";
    recoveringRestart = wantCmd.want && !restartTripped(wantCmd.want, restartFailures);
    if (wantCmd.want && !(accessLost && !ok)) {
      // 崩溃重启：命令电平还在（手机还要求投屏）→ 下个轮询周期自动重启。
      // stderr 尾行并入上报——手机端「异常退出」要能看到原因（如
      // Cannot load nvcuda.dll），否则轮询环里反复炸一次就-blind 重启一次。
      // ACCESS_LOST 路径的 lastError 已在上面写好（含重试节奏说明），不覆盖。
      lastError =
        restartFailures >= MAX_CONSECUTIVE_ERRORS
          ? tripMessage(restartFailures)
          : `ffmpeg 异常退出（code=${code}）${tail ? `：${tail}` : ""}，正在自动重启`;
      lastErrKind = "reason";
    }
  });
}

/** 兜底重启：预算耗尽后的 GDI 兼容模式捕获（gdigrab，恒 30fps、全桌面）。
 *  与 startFfmpeg 的差异：命令走 gdigrabArgs（内存帧直灌 amf/x264，无
 *  hwdownload）、fps 恒 FALLBACK_FPS（不管原档位）、编码器走兜底回落链
 *  （amf → libx264，无 nvenc/qsv）、spawn 时授予重启 grace（跟随 ACCESS_LOST
 *  失败链的重启，见 graceUntil）。**兜底态不再走 ACCESS_LOST 失败记账**：
 *  gdigrab 不产生 ACCESS_LOST（无 AcquireNextFrame），非 ACCESS_LOST 崩溃
 *  落通用连败通道（兜底下的编码器/参数故障语义）。 */
async function startFallbackFfmpeg(quality: string): Promise<void> {
  const bin = ffmpegPath();
  if (!bin) {
    lastError = "找不到 ffmpeg——请安装 ffmpeg 并加入 PATH（或设置 LXCODE_FFMPEG 指向 ffmpeg.exe）";
    lastErrKind = "ffmpeg_missing";
    log(`[screen] ${lastError}`);
    return;
  }
  // 兜底不再跑主链探测（probeEncoders 探测的是 ddagrab 硬帧管线，与 gdigrab
  // 内存帧管线不是一回事）——按兜底回落链发参，起不来走通用崩溃通道。
  const available = encoderProbe;
  const encoder = FALLBACK_ENCODER_CHAIN.find((e) => !available || available.includes(e))
    ?? FALLBACK_ENCODER_CHAIN[FALLBACK_ENCODER_CHAIN.length - 1];
  await startStreamSocket();
  ffmpegQuality = quality;
  ffmpegMonitor = -1; // 全桌面：不挑显示器（兜底降级语义，见 gdigrabArgs 注释）
  ffmpegEncoder = `${encoder}+gdigrab`; // 上报带捕获方式标记（诊断面板可辨）
  ffmpegFps = FALLBACK_FPS;
  runningFallback = true; // 兜底态：reconcile 的参数变化分支据此豁免（Bug A）
  resetAu();
  auTs = 0;
  streamDropUntilKey = false;
  log(`[screen] 启动 ffmpeg（GDI 兼容模式兜底）: encoder=${encoder} fps=${FALLBACK_FPS} 全桌面`);
  ffmpeg = spawn(bin, gdigrabArgs(encoder, QUALITY_QP[normalizeQuality(quality)] ?? QUALITY_QP.medium, FALLBACK_FPS), {
    stdio: ["ignore", "pipe", "pipe"],
    windowsHide: true,
  });
  recoveringRestart = false;
  accessLostBudget = accessLostRestartIssued(accessLostBudget);
  graceUntilTs = graceUntil(Date.now()); // 跟随 ACCESS_LOST 链的重启：2s 内非 AL 失败不计预算
  const thisSpawn = ffmpeg;
  ffmpegSpawnedAt = Date.now();
  ffmpeg.stdout?.on("data", (d: Buffer) => {
    if (ffmpeg !== thisSpawn) return;
    feedStdout(d);
  });
  stderrTail.length = 0;
  ffmpeg.stderr?.on("data", (d: Buffer) => {
    if (ffmpeg !== thisSpawn) return;
    for (const line of d.toString().split(/\r?\n/)) {
      const msg = line.trim();
      if (!msg) continue;
      log(`[screen][ffmpeg] ${msg}`);
      stderrTail.push(msg);
      if (stderrTail.length > STDERR_TAIL_MAX * 2) stderrTail.splice(0, stderrTail.length - STDERR_TAIL_MAX);
    }
  });
  ffmpeg.on("error", (e) => {
    lastError = `ffmpeg 进程启动失败: ${e.message}`;
    lastErrKind = "reason";
  });
  ffmpeg.on("close", (code) => {
    log(`[screen] ffmpeg（兜底）退出 code=${code}`);
    if (ffmpeg !== thisSpawn) {
      log(`[screen] 忽略旧实例退出（已被停止或替换）code=${code}`);
      return;
    }
    const lifetime = ffmpegSpawnedAt > 0 ? Date.now() - ffmpegSpawnedAt : 0;
    ffmpegSpawnedAt = 0;
    const tail = stderrTailText();
    const exempted = graceExempt(graceUntilTs, Date.now(), false);
    graceUntilTs = 0;
    if (exempted) {
      log(`[screen] 兜底重启后 grace 窗口内的退出（存活 ${lifetime}ms）——不计入失败预算`);
    } else if (lifetime >= FFMPEG_MIN_ALIVE_MS) {
      restartFailures = 0;
      lastError = fallbackActiveMessage(); // 兜底态周期性上报（诊断面板可见）
      lastErrKind = "reason";
    } else {
      restartFailures = afterRestartAttempt(false, restartFailures);
      if (restartFailures >= MAX_CONSECUTIVE_ERRORS) {
        lastError = tripMessage(restartFailures);
      } else {
        lastError = `GDI 兼容模式捕获异常退出（code=${code}）${tail ? `：${tail}` : ""}，正在自动重试（${restartFailures}/${MAX_CONSECUTIVE_ERRORS}）`;
      }
      lastErrKind = "reason";
    }
    ffmpeg = null;
    ffmpegEncoder = "";
    recoveringRestart = wantCmd.want && !restartTripped(wantCmd.want, restartFailures);
  });
}

function stopFfmpeg(): void {
  recoveringRestart = false;
  if (ffmpeg) {
    log("[screen] 停止 ffmpeg");
    const proc = ffmpeg;
    // 先置空 ffmpeg 并摘掉 stdout 监听再 kill，杜绝旧进程退出前残留缓冲污染下一路流的 SPS/PPS/IDR
    ffmpeg = null;
    try { proc.stdout?.removeAllListeners("data"); } catch { /* ignore */ }
    try { proc.kill(); } catch { /* already dead */ }
  }
  resetAu();
  streamDropUntilKey = false;
  ffmpegSpawnedAt = 0;
  ffmpegEncoder = "";
  ffmpegFps = 0;
  runningFallback = false; // 兜底态随进程停止退出（显式重试/显式停投/参数变化重启都经此）
  // ACCESS_LOST 预算与参数变化重启：**预算跨重启保留**（参数变化重启本身
  // 就是 ACCESS_LOST 的最常见诱因——显示器增删的 PnP 抖动，洗掉预算会让
  // 病态循环永远走不到兜底，见 accessLostBudgetSurvivesParamChange）；窗口
  // 已过期才清。stopFfmpeg 的 stopFfmpeg 调用方既有「用户停投」（want=false，
  // clearRestartFailures 全量清）也有「参数变化重启」（预算保留）——这里
  // 按窗口过期与否判定。restartPending 的排程已由进程停止落地，清位。
  if (!accessLostBudgetSurvivesParamChange(accessLostBudget, Date.now())) {
    accessLostBudget = emptyAccessLostBudget();
  } else {
    accessLostBudget = accessLostRestartIssued(accessLostBudget);
  }
  accessLostRetryAt = 0;
  graceUntilTs = 0;
  if (streamSocket) {
    // P1-3：无论 destroyed 与否都 end() 后立即置 null——只 end() 不置 null 时
    // 下一次 startStreamSocket 看到非 destroyed 的半关闭 socket 直接复用，
    // 后续帧写进一个 writableEnded 的连接全部被丢弃（壳重启 ffmpeg 后手机
    // 端收不到新流）。writableEnded 的显式判定双保险（见 startStreamSocket）。
    try { if (!streamSocket.destroyed) streamSocket.end(); } catch { /* already dead */ }
    streamSocket = null;
  }
}

// ---- 推流通道（本地回环 HTTP POST 长体 → 后端 /screen/stream）----
//
// 用 http.request 的 ClientRequest 作可写端（chunked 编码自动处理）：帧到达率
// 30fps，每 AU 一发裸 TCP 最简单，但后端端点统一是 HTTP（复用路由/门/日志），
// chunked POST 一次开路后当纯可写流用，开销可忽略。

async function startStreamSocket(): Promise<void> {
  // P1-3：复用判定加 writableEnded——end() 过的 socket 仍「未 destroyed」，
  // 只判 destroyed 会复用半关闭连接（后续帧全丢）。与 stopFfmpeg 置 null 双保险。
  if (streamSocket && !streamSocket.destroyed && !streamSocket.writableEnded) return;
  if (streamConnecting) return;
  streamConnecting = true;
  try {
    await new Promise<void>((resolve) => {
      const [host, port] = BACKEND.split(":");
      const req = httpRequest({
        host, port: Number(port),
        path: `/screen/stream${token() ? `?token=${encodeURIComponent(token())}` : ""}`,
        method: "POST",
        headers: {
          "Content-Type": "application/octet-stream",
          "Transfer-Encoding": "chunked",
          "X-Lxcode-Admin": adminSecret(),
        },
      }, (res) => {
        res.resume();
      });
      const sock = req as unknown as Socket;
      req.on("error", (e) => {
        log(`[screen] 推流连接失败: ${e.message}`);
        if (streamSocket === sock) streamSocket = null;
        resolve();
      });
      req.on("close", () => {
        if (streamSocket === sock) streamSocket = null;
      });
      // 流式请求对象本身就是可写端——直接当 streamSocket 用（Node http
      // ClientRequest 实现 Writable；chunked 编码自动处理）。
      streamSocket = sock;
      resolve();
    });
  } finally {
    streamConnecting = false;
  }
}

// ---- 显示器枚举 ----
//
// 不引原生模块：ffmpeg 的 ddagrab 拿 output_idx（DirectX 输出索引），与系统
// 显示器序号一致；枚举交给 ffmpeg 一次性子进程（-filter_complex ddagrab=inputs=N
// 探测太重）——直接用 Electron 的 screen API（主进程可用）拿显示器几何 +
// 按坐标系映射 output_idx。Windows 的 DXGI output 枚举顺序与 Electron screen
// API 的顺序**不保证一致**，Stage 1 用 screen.getAllDisplays() 的顺序近似
// （单屏/双屏绝大多数场景一致），并在 UI 上给出名称/分辨率让用户核对。

function enumerateMonitors(): ShellState["monitors"] {
  if (!SCREEN_SUPPORTED) return []; // mac：投屏不存在，空表（手机端按无显示器处理）
  const primary = screen.getPrimaryDisplay();
  return screen.getAllDisplays().map((d, i) => {
    // ddagrab 采集原生输出分辨率（物理像素），高 DPI 屏（如 4K@150%）必须按
    // 物理像素上报以正确选择 H.264 Level（如 5.1 而非 4.2）。
    const sf = d.scaleFactor || 1;
    const width = Math.round(d.size.width * sf);
    const height = Math.round(d.size.height * sf);
    return {
      id: i,
      name: (d.id === primary.id ? "主显示器" : `显示器 ${i + 1}`) + ` (${width}×${height})`,
      primary: d.id === primary.id,
      width,
      height,
      attached: true,
    };
  });
}

// ---- 轮询循环 ----

// ffmpeg 重启连败熔断（判定逻辑在 screen-restart.ts 纯函数，node:test 直测）：
// 连续崩溃重启达 3 次后停止重启并上报错误——否则轮询环里每秒炸一次重启一次
// （编码器坏/驱动崩时无限循环），手机端只见「正在自动重启」闪烁。计数按
// **存活时长**判定（P0-1）：spawn 同步成功不算成功——锁屏/驱动坏时 ffmpeg
// 异步立即退出是常态，spawn 成功即清零会让计数 0↔1 震荡、熔断永不触发；
// 只有存活 ≥ FFMPEG_MIN_ALIVE_MS 的尝试才清零。用户在熔断态点「开始投屏」
// （want 电平 false→true 边沿）= 显式重试：清零并再给一次机会（P1-5）。
let restartFailures = 0;
/** 熔断态日志去重位（模式 D，2026-11-24 取证：熔断态 reconcile 每秒走到
 *  熔断分支一次，同一条「连续失败熔断」日志每秒刷一条——真机 57 连发）。
 *  true = 本段熔断已报过日志；进正常重启路径（退避门之后）时清位，下次
 *  再熔断仍报一次。lastError 上报不走此位——手机端每次轮询都要看到熔断态。 */
let restartTrippedLogged = false;
/** ACCESS_LOST 时间窗预算（RustDesk DxgiRecoveryState 同款四字段，2026-12
 *  重构取代旧 accessLostStreak 连败计数——~5s 周期抖动每次都过 2s 存活门槛、
 *  连败计数永远凑不满；10s 滑动窗 ≤3 次超窗转 gdigrab 兜底而非熔断停流）。
 *  纯函数见 screen-restart.ts；预算跨参数变化重启保留（窗口过期才清，
 *  见 accessLostBudgetSurvivesParamChange）。 */
let accessLostBudget: AccessLostBudget = emptyAccessLostBudget();
/** ACCESS_LOST 短退避门（Date.now() 毫秒）：短于此时刻的重试请求被跳过。
 *  实际重试节奏 = max(轮询间隔, 退避值)——重试仍经 reconcile 的轮询环
 *  单一 spawn 入口（绕过它会有并发 reconcile 双 spawn 竞态），这里只作下限。 */
let accessLostRetryAt = 0;
/** 重启后 grace 截止时刻：grace 内的非 ACCESS_LOST 失败不计预算（中性处理）。
 *  只授予跟随 ACCESS_LOST 失败的重启（见 graceUntil 注释——正常首启/参数
 *  变化重启不授予，否则 spawn 即崩的持久故障拿到无限免计重试）。 */
let graceUntilTs = 0;
/** 最近见过的 start epoch（P1-5：变化 = 用户显式点开始 = 显式重试；老后端
 *  不下发该字段时 undefined === undefined 恒不触发，行为与旧版一致）。 */
let lastStartEpoch: number | undefined = undefined;
/** 探测关键路径被饿计数（0.3.68 Bug B 观测探针）：某轮 tick 里探测阻塞
 *  >2s（即本轮心跳间隔被拖过 shellStale 4s 保鲜窗的一半）+1，心跳补偿
 *  （同一轮 tick 的第二次上报）后清零——诊断面板/renderer.log 可见，验证
 *  「探测不再饿死上报」的长期探针。 */
let probeStallCount = 0;
/** 当前 ffmpeg 的 spawn 时刻（close 回调算存活时长；0 = 无进程在跑）。 */
let ffmpegSpawnedAt = 0;

// ---- 平台门（2026-10 用户拍板：投屏本次不做 macOS）----
// 依据：捕获链是 Windows 专属（lavfi ddagrab 是 Windows GDI Desktop
// Duplication 的 ffmpeg 设备；编码器回落链全是 Windows 显卡栈 nvenc/qsv/amf），
// macOS 上功能按「不存在」处理——轮询循环短路（对 /screen/ctl 的上报恒为
// running=false），main.ts 侧则不再装配轮询。渲染层/手机端 UI 不需要平台
// 特判：后端 screen.go 的 monitor 枚举在 mac 侧为空表，入口自然不可达。
const SCREEN_SUPPORTED = process.platform !== "darwin";

/** 最近见过的后端命令版本序号（用于 /screen/ctl?wait=1&seq=N 长轮询零延迟唤醒）。 */
let lastCmdSeq: number | undefined = undefined;

/** 拼装 /screen/ctl 地址（主循环带 wait=1&seq=N 走长轮询；心跳补偿不带 wait 立即返回）。 */
function ctlUrl(wait: boolean): string {
  const params: string[] = [];
  if (wait) {
    params.push("wait=1");
    if (lastCmdSeq !== undefined) params.push(`seq=${lastCmdSeq}`);
  }
  const tok = token();
  if (tok) params.push(`token=${encodeURIComponent(tok)}`);
  return `http://${BACKEND}/screen/ctl${params.length > 0 ? `?${params.join("&")}` : ""}`;
}

export function startScreenPolling(): void {
  if (!SCREEN_SUPPORTED) {
    log("[screen] macOS 暂不支持投屏（ddagrab/NVENC 捕获链不可用）——功能未装配");
    return;
  }
  if (pollingActive || pollTimer) return;
  pollingActive = true;
  /** 0.3.68 Bug B 修：控制面（上报+拉命令）与数据面（startFfmpeg 的探测/
   *  spawn，秒级）解耦——原实现 `await reconcile()` 跑在 tick 链上，探测
   *  被饿过 shellStale（4s）保鲜窗，后端报壳离线拒绝手机 start。现在：
   *  控制面每轮必走（先上报再拉命令）；reconcile 的耗时段在后台 `void` 跑，
   *  跑的期间额外发一次空 ShellState 心跳（如实在报——探测期没有新事实，
   *  保持 lastSeen 新鲜比编造状态诚实）；跑完下轮 ticker 才对齐新现实。 */
  let reconciling = false;
  const buildShellState = (monitors: ShellState["monitors"]): ShellState => {
    const safeMonIdx = ffmpegMonitor >= 0 ? ffmpegMonitor : (wantCmd.monitor >= 0 ? wantCmd.monitor : 0);
    const activeMon = ffmpeg ? monitors[safeMonIdx] : undefined;
    return {
      running: shellReportsRunning(!!ffmpeg, wantCmd.want, recoveringRestart, restartFailures),
      // GDI 兜底内部使用 ffmpegMonitor=-1 表示全桌面，但对外上报不得泄露 -1，
      // 否则手机端切画质/帧率时会把 -1 回传并落盘，下次进 DXGI 主路径 ddagrab=output_idx=-1 秒崩。
      monitor: safeMonIdx,
      encoder: ffmpegEncoder,
      width: activeMon?.width ?? 0,
      height: activeMon?.height ?? 0,
      quality: wantCmd.quality || undefined,
      fps: ffmpeg ? ffmpegFps : undefined,
      fallback_active: fallbackCaptureActive(runningFallback, accessLostFallbackDue(accessLostBudget)),
      error: lastError,
      err_kind: lastErrKind,
      monitors,
    };
  };
  const tick = async (): Promise<void> => {
    if (!pollingActive) return;
    let nextDelay = POLL_ONLINE_MS;
    try {
      const monitors = enumerateMonitors();
      monitorsCache = monitors;
      const state = buildShellState(monitors);
      const res = await fetch(ctlUrl(true), {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Lxcode-Admin": adminSecret(),
        },
        body: JSON.stringify(state),
        signal: AbortSignal.timeout(4500),
      });
      if (!pollingActive) return;
      if (res.ok) {
        const body = (await res.json()) as { cmd: Command; seq?: number; poll_ms: number; idle_poll_ms: number };
        wantCmd = body.cmd;
        if (typeof body.seq === "number") {
          lastCmdSeq = body.seq;
          // 后端已支持 /screen/ctl?wait=1 长轮询（服务端空闲 hold 2s / 投屏中 hold 1s，
          // 任意 start/stop/切参立即广播唤醒）：短间隔 120ms 重新挂起即可兼顾极低请求率与 <10ms 响应。
          nextDelay = 120;
        } else {
          const interval = wantCmd.want ? (body.poll_ms ?? POLL_ONLINE_MS) : (body.idle_poll_ms ?? POLL_OFFLINE_MS);
          nextDelay = interval;
        }
        if (reconciling) {
          // 上一轮的 reconcile 还在跑（探测/重连链 >1s）：直接对齐——重复
          // 入队会在同一条异步链上叠 spawn 竞态，与"单一 spawn 入口"纪律冲突。
        } else {
          reconciling = true;
          const t0 = Date.now();
          const prevRunning = !!ffmpeg;
          const prevErr = lastError;
          void reconcile().finally(() => {
            reconciling = false;
            if (!pollingActive) return;
            const dt = Date.now() - t0;
            if (dt > 2000) {
              // 探测/重连链拖了本轮 >2s：补一次心跳把 lastSeen 推进保鲜窗 + 探针计数。
              probeStallCount++;
              void postState(buildShellState(monitorsCache));
            } else if (!!ffmpeg !== prevRunning || lastError !== prevErr) {
              // 进程起停或错误变化时立刻上报（不带 wait=1），避免在下一轮长轮询 hold 期间延迟广播 screen.changed。
              void postState(buildShellState(monitorsCache));
            }
          });
        }
      } else {
        lastCmdSeq = undefined;
        nextDelay = POLL_OFFLINE_MS;
      }
    } catch {
      lastCmdSeq = undefined;
      nextDelay = POLL_OFFLINE_MS; // 后端不可达：退避，不折腾 ffmpeg
    }
    if (pollingActive) {
      pollTimer = setTimeout(tick, nextDelay);
    }
  };
  void tick();
}

/** 上报一次壳状态（POST /screen/ctl；探测期心跳补偿与主轮询共用同款门）。 */
async function postState(state: ShellState): Promise<void> {
  try {
    await fetch(`http://${BACKEND}/screen/ctl${token() ? `?token=${encodeURIComponent(token())}` : ""}`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Lxcode-Admin": adminSecret(),
      },
      body: JSON.stringify(state),
      signal: AbortSignal.timeout(3000),
    });
  } catch {
    /* 心跳补偿失败不折腾：主轮询下一轮还会再报 */
  }
}

export function stopScreenPolling(): void {
  pollingActive = false;
  lastCmdSeq = undefined;
  if (pollTimer) clearTimeout(pollTimer);
  pollTimer = null;
  if (!SCREEN_SUPPORTED) return; // mac：轮询从未起过，stopFfmpeg 也没有可杀的进程
  stopFfmpeg();
}

/** reconcile：把命令电平对齐到进程现实（start/stop/参数变化重启）。 */
async function reconcile(): Promise<void> {
  // P1-5：start epoch 变化 = 用户在手机端显式点了「开始投屏」（后端每次
  // screen.start 递增 start_epoch）——即使熔断态（want 保持 true、电平不变）
  // 也视为显式重试：清零连败计数再给一次机会。原实现只在 want=false 清零，
  // 熔断态点开始被熔断门挡回，恢复指引走不通。
  if (wantCmd.want && newStartIntent(lastStartEpoch, wantCmd.start_epoch)) {
    if (restartFailures > 0 || accessLostBudget.attempts > 0 || accessLostFallbackDue(accessLostBudget) || runningFallback) {
      log(`[screen] 用户显式重新开始投屏（epoch ${lastStartEpoch}→${wantCmd.start_epoch}）——全量清零失败账（通用 ${restartFailures}，ACCESS_LOST 预算 ${accessLostBudget.attempts}${accessLostFallbackDue(accessLostBudget) || runningFallback ? "，退出 GDI 兼容模式回 DXGI 主路径" : ""}）重试`);
      restartFailures = 0;
      accessLostBudget = emptyAccessLostBudget(); // 显式重试 = 人的明确意图，兜底态一并退出
      runningFallback = false;
      accessLostRetryAt = 0;
      lastError = "";
      lastErrKind = undefined;
    }
  }
  if (wantCmd.start_epoch !== undefined) lastStartEpoch = wantCmd.start_epoch;
  // 参数变化判定基准（0.3.68 Bug A）：上一轮 vs 本轮的 want 电平。在入口
  // 捕获并记忆本轮——兜底豁免分支（fallbackParamChangeExempt）据此判断
  // 「电平未变」；与 want 电平比较而不是与兜底进程参数比较，是整条修法的
  // 核心（兜底参数本来就是降级语义）。
  const wantParamsUnchanged = lastWant !== null &&
    lastWant.monitor === wantCmd.monitor &&
    lastWant.quality === wantCmd.quality &&
    normalizeFps(lastWant.fps ?? 0) === normalizeFps(wantCmd.fps ?? 0);
  lastWant = { ...wantCmd };
  if (wantCmd.want) {
    const q = wantCmd.quality || "medium";
    const f = normalizeFps(wantCmd.fps);
    if (!ffmpeg) {
      if (restartTripped(wantCmd.want, restartFailures)) {
        recoveringRestart = false;
        // 通用熔断（非 ACCESS_LOST 短命失败 3 次）：不再自动重启，错误保持
        // 上报（err_kind=reason），手机端可见；恢复路径 = 用户在手机端再点
        // 一次「开始投屏」→ 后端递增 start_epoch → 本函数入口的 epoch 变化
        // 判定（P1-5）清零计数后走到这里正常重试。
        // ACCESS_LOST 不再熔断停流——预算耗尽转 gdigrab 兜底（下方）。
        // 模式 D 去重（2026-11-24 取证：renderer.log 同一条熔断日志每秒刷 57
        // 次）——熔断态 reconcile 每轮都会走到这里，日志只在状态切换时打
        // 一次（上一轮非熔断 → 本轮熔断）；退出熔断（显式重试/停投）时清位，
        // 下次再熔断仍会如实报一次。
        if (!restartTrippedLogged) {
          restartTrippedLogged = true;
          log(`[screen] 连续失败熔断（通用 ${restartFailures}）——等待用户重新开始投屏`);
        }
        updateCapturingHint(true);
        return;
      }
      // ACCESS_LOST 短退避门：退避期内的再次 spawn 跳过本轮（实际重试节奏 =
      // max(轮询间隔, 退避值)——快速重试仍走轮询环单一 spawn 入口，只是轮询
      // 比 500ms 快时被这道门压住节奏）。退避期间 lastError 保持
      // 「…后自动重试」上报，手机端状态不闪变。
      if (Date.now() < accessLostRetryAt) {
        return;
      }
      restartTrippedLogged = false; // 正常重启路径：熔断已解除，允许下次再报
      lastError = "";
      lastErrKind = undefined;
      if (accessLostFallbackDue(accessLostBudget)) {
        // 兜底：预算耗尽不停流——gdigrab 软捕获重启（GDI 兼容模式）。
        await startFallbackFfmpeg(q);
      } else {
        await startFfmpeg(wantCmd.monitor, q, f);
      }
      // P0-1：此处**只对 spawn 本身失败**（缺 ffmpeg/缺编码器，lastError 非空）
      // 计数——spawn 同步成功不判成功也不清零：存活时长未到 2s 前无从判定，
      // 在这里清零会让「spawn 成功→立即退出」的震荡把熔断计数 0↔1 打平
      // （熔断永不触发）。存活判定统一在 close 回调按存活时长做（≥2s 清零）。
      if (!ffmpeg || lastError) {
        recoveringRestart = false;
        restartFailures = afterRestartAttempt(false, restartFailures);
      }
      updateCapturingHint(true);
    } else if (fallbackParamChangeExempt(runningFallback, accessLostFallbackDue(accessLostBudget), wantParamsUnchanged)) {
      // 0.3.68 Bug A 修：GDI 兜底存续期间豁免参数变化重启——兜底进程的
      // monitor=-1（全桌面）/fps=30 是降级语义、与 want 电平天然不一致，
      // 按字面比较会在兜底起来 ~1s 后把它当「参数变化」杀掉重启主链
      // （ddagrab 预算已耗尽又记账 → 死循环，兜底从未供帧）。want 电平
      // 未变 = 不是真实意图，兜底继续；电平变了/显式重试 = 真实意图，
      // 走下方参数变化分支回主路径。
    } else if (wantCmd.monitor !== ffmpegMonitor || q !== ffmpegQuality || f !== ffmpegFps) {
      // 参数变化：重启（Stop 再 Start，下一轮询周期生效）
      stopFfmpeg();
      await startFfmpeg(wantCmd.monitor, q, f);
    }
  } else if (ffmpeg) {
    stopFfmpeg();
    clearRestartFailures();
    lastError = "";
    lastErrKind = undefined;
    updateCapturingHint(false);
  } else {
    recoveringRestart = false;
    // want=false 且未在跑：计数清零（下次 start 是全新尝试）。
    // 熔断态的 lastError 保留上报——手机端要能看到「为什么停了」。
    // 编码器探测类错误（err_kind=encoder_unavailable）例外：它是 probeEncoders
    // （含 TTL 复述）写的，只该在「用户真点开始」的尝试里出现。用户没点
    // 投屏（want 恒 false，如模拟器场景只在观看页停留）时它不该报——预热
    // 失败已不再置 lastError（0.3.61），这里清掉的是历史残留/TTL 复述的
    // 旧错误：want=false 意味着没有任何 start 尝试在等待展示原因。
    clearRestartFailures();
    if (lastErrKind === "encoder_unavailable") {
      lastError = "";
      lastErrKind = undefined;
    }
  }
}

/** 用户显式重新开始投屏时清零失败账（命令 want 电平 false→true 边沿）。
 *  显式重试 = 人的明确意图：通用连败、ACCESS_LOST 预算（含兜底态）全量
 *  清零——兜底态借此退出、回 DXGI 主路径。 */
function clearRestartFailures(): void {
  restartFailures = 0;
  accessLostBudget = emptyAccessLostBudget();
  accessLostRetryAt = 0;
}

/** 最近 3s 内有过输入注入 = 手机正在控制（input.ts 的长轮询循环在注入事件）。
 *  3s 阈值：人手连续操作事件间隔远小于它，停手 3s 即回「仅投屏」态。 */
function isRemoteControlling(): boolean {
  const last = lastInputInjectedAt();
  return last > 0 && Date.now() - last < 3000;
}

// ---- 桌面轻提示（隐私指示）----

let hintShown = false;

/** 托盘 tooltip 基名：dev 壳带 dev 后缀（与 main.ts 窗口 title 同一套判定）。 */
const BASE_TOOLTIP = IS_DEV_SHELL ? "Lxcode dev" : "Lxcode";

/** 投屏运行指示：托盘 tooltip + 一次性气泡；主窗口状态经 console 转发由
 *  渲染层 Toast 自行展示（Stage 1 最小化：托盘是必显的，窗口提示是增强）。 */
function updateCapturingHint(on: boolean): void {
  if (on === hintShown) return;
  hintShown = on;
  const tray: Tray | null = getTray();
  if (!tray) return;
  try {
    // tooltip 合流到 tray.ts 的 setTrayHint（被控制态优先级更高，input.ts 也写它）
    setTrayHint(on, isRemoteControlling());
    if (on) {
      tray.displayBalloon({
        title: "Lxcode 正在投屏",
        content: "你的手机正在查看此电脑的屏幕。投屏由手机端控制，停止后自动结束。",
      });
    }
  } catch {
    // 气泡/tooltip 失败不影响捕获本身
  }
}

// ---- 导出（诊断/测试）----

export function screenStateSnapshot(): ShellState {
  return {
    running: shellReportsRunning(!!ffmpeg, wantCmd.want, recoveringRestart, restartFailures),
    monitor: ffmpegMonitor,
    encoder: ffmpegEncoder,
    width: 0,
    height: 0,
    quality: wantCmd.quality || undefined,
    fps: ffmpeg ? ffmpegFps : undefined,
    fallback_active: fallbackCaptureActive(runningFallback, accessLostFallbackDue(accessLostBudget)),
    error: lastError,
    err_kind: lastErrKind,
    monitors: monitorsCache,
  };
}
