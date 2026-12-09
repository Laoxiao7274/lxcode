// sidecar.ts —— Go 后端生命周期（壳主进程唯一"业务"）：
// 探测 7789 → 已在线则直连（SCM 服务/旧实例，绝不重复 spawn）→
// 离线才拉起捆绑的后端 exe。优雅退出由 main 的 will-quit 触发；
// 壳被强杀的兜底是 --stdin-watch：后端监视 stdin，壳死亡即管道 EOF →
// 后端优雅退出（零原生模块的 Job Object 等价物——Electron 主进程没有
// Win32 API 面，见 cmd/lxcode/main.go）。
//
// 纪律（AGENTS.md §2.1）：必须显式传 --config/--sessions 指向 userData——
// 否则后端配置解析顺序会落到 %ProgramData% 安装形态配置，两形态数据串台。
import { spawn, type ChildProcess } from "node:child_process";
import { randomBytes } from "node:crypto";
import { closeSync, existsSync, mkdirSync, openSync } from "node:fs";
import { join } from "node:path";
import { app, dialog } from "electron";
import { buildBackendFailureMessage, extractBackendError, readBackendLogTail, type BackendExitInfo } from "./backend-failure";
import { rotateLogIfNeeded } from "./log-rotate";

const ADDR = process.env.LXCODE_ADDR ?? "127.0.0.1:7789";
const HEALTH_URL = `http://${ADDR}/health`;
const HEALTH_TIMEOUT_MS = 800;
const START_TIMEOUT_MS = 20_000;

/** 本壳会话唯一本地管理密钥（注入给自拉起后端的 LXCODE_ADMIN_SECRET，保护
 *  /remote-access 与 /screen/* 不被 frpc 回环转发越权调用）。 */
const ADMIN_SECRET = process.env.LXCODE_ADMIN_SECRET || randomBytes(32).toString("hex");

export function adminSecret(): string {
  return ADMIN_SECRET;
}

let child: ChildProcess | null = null;
let managed = false; // 是否由本壳拉起（退出时才杀；直连的服务/旧实例不动）
let shuttingDown = false;
let startingUp = false;
let autoRestartAttempts = 0;
let onRestarted: (() => void) | null = null;
const MAX_AUTO_RESTARTS = 2;

export function onBackendRestarted(cb: () => void): void {
  onRestarted = cb;
}
/** 最近一次壳拉起的后端早退记录（waitBackendUp 失败呈现用；运行中/未拉起 = null）。 */
let lastExit: BackendExitInfo | null = null;
/** 本轮 spawn 的时刻：之后写进 backend.log 的行才算本次失败的原因候选。
 *  初始 = 壳启动时刻——首次 spawn 前走到失败路径（找不到 exe）时，壳启动前
 *  留在磁盘上的旧 backend.log 不能拿来当本次失败的原因（dev 形态日志根本
 *  不落盘，磁盘上那份只可能是上一次打包运行的遗留）。 */
let spawnStartedAt = Date.now();

/** 本壳拉起的后端 PID（更新器写 apply-update 清单用；未拉起 = null——
 *  直连的 SCM 服务不在更新等待名单里，它的二进制不在安装目录）。 */
export function managedBackendPid(): number | null {
  return managed && child ? child.pid ?? null : null;
}

/** 探测 + 必要时拉起后端，返回是否可用。 */
export async function ensureBackend(): Promise<boolean> {
  if (await probeHealth()) {
    console.log(`[shell] 后端已在线（${ADDR}），直连不拉起`);
    return true;
  }
  const exe = backendExePath();
  if (!exe) {
    showFailure();
    return false;
  }
  startingUp = true;
  try {
    await spawnBackend(exe);
    const ok = await waitBackendUp();
    if (ok) {
      autoRestartAttempts = 0;
      console.log(`[shell] 后端已拉起: ${exe}`);
    } else {
      showFailure();
    }
    return ok;
  } finally {
    startingUp = false;
  }
}

/** 优雅收尾：只杀自己拉起的后端（直连的 SCM 服务不归壳管）。 */
export function shutdownBackend(): void {
  shuttingDown = true;
  if (managed && child) {
    child.kill();
    console.log("[shell] 已请求后端退出");
  }
}

/** 后端二进制名按平台（Windows 保留 .exe；darwin/linux 无后缀——
 *  2026-10 用户翻案：macOS 壳列入支持，Go 交叉编译产物命名同步）。 */
export function backendBinaryName(): string {
  return process.platform === "win32" ? "lxcode.exe" : "lxcode";
}

/** 后端 exe 路径（供更新器热替换用）：dev 由 dev.mjs 注入；产线取 extraResources。 */
export function backendExePath(): string | null {
  const dev = process.env.LXCODE_BACKEND_EXE;
  if (dev && existsSync(dev)) return dev;
  if (app.isPackaged) {
    const bundled = join(process.resourcesPath, "bin", backendBinaryName());
    if (existsSync(bundled)) return bundled;
  }
  return null;
}

/** 拉起后端：配置/会话固定在 userData，防串台到安装形态目录。 */
async function spawnBackend(exe: string): Promise<void> {
  const userData = app.getPath("userData");
  const configPath = join(userData, "models.json");
  const sessionsDir = join(userData, "sessions");
  mkdirSync(sessionsDir, { recursive: true });
  // config 文件不存在是合法首跑（config.Load 返回空注册表），不写种子；
  // 后端日志落 userData/backend.log（dev 下打进壳控制台更直观；超限先滚动切分防无限膨胀）
  const logPath = join(userData, "backend.log");
  if (app.isPackaged) {
    rotateLogIfNeeded(logPath);
  }
  const logFd = app.isPackaged ? openSync(logPath, "a") : null;
  // stdin 必须是 pipe：--stdin-watch 靠它的 EOF 兜底（壳强杀 → OS 关句柄 →
  // 后端 EOF 退出）；stdout/stderr 产线落日志文件，dev 泵到壳控制台。
  const spawned = spawn(exe, ["--serve", "--addr", ADDR, "--config", configPath, "--sessions", sessionsDir, "--stdin-watch"], {
    stdio: ["pipe", logFd ?? "pipe", logFd ?? "pipe"],
    env: { ...process.env, LXCODE_ADMIN_SECRET: ADMIN_SECRET },
    windowsHide: true, // 不弹后端控制台窗口
  });
  // 子进程已继承 fd，父进程立即关闭避免句柄泄漏（并防止卸载/更新时占用 backend.log）
  if (logFd !== null) {
    try { closeSync(logFd); } catch { /* ignore */ }
  }
  child = spawned;
  if (logFd === null) {
    spawned.stdout?.on("data", (d: Buffer) => process.stdout.write(d));
    spawned.stderr?.on("data", (d: Buffer) => process.stderr.write(d));
  }
  managed = true;
  lastExit = null;
  spawnStartedAt = Date.now(); // 本轮日志起点：之前的 backend.log 行与本次失败无关
  spawned.on("error", (err) => {
    console.error("[shell] 后端进程启动错误:", err.message);
    lastExit = { code: -1, at: Date.now() };
  });
  // 端口被占（双壳竞态）等早退场景：health 可能由赢的那个实例提供，仍不下
  // 「本进程该活」的结论——但要把早退事实记录下来：后端没就绪且已退出时，
  // waitBackendUp 的剩余等待（最长 20s）是白等，立即中断走失败路径。
  spawned.on("exit", (code) => {
    console.log(`[shell] 后端进程退出码 ${code}`);
    lastExit = { code, at: Date.now() };
    if (child !== spawned || shuttingDown || startingUp) return;
    child = null;
    if (autoRestartAttempts < MAX_AUTO_RESTARTS) {
      autoRestartAttempts++;
      console.log(`[shell] 后端运行期异常退出，尝试自动拉起（第 ${autoRestartAttempts}/${MAX_AUTO_RESTARTS} 次）`);
      setTimeout(() => {
        if (shuttingDown) return;
        void (async () => {
          const nextExe = backendExePath();
          if (!nextExe) return;
          startingUp = true;
          try {
            await spawnBackend(nextExe);
            if (await waitBackendUp()) {
              autoRestartAttempts = 0;
              console.log("[shell] 后端自动恢复成功");
              onRestarted?.();
            }
          } finally {
            startingUp = false;
          }
        })();
      }, 1000);
    }
  });
}

/** 重启后端（更新器热替换后用）：停旧的 → **等它真的退出** → 拉起新的 → 等健康。
 *  不能用 child.killed 判断——kill() 一调用它就为 true，而旧进程还在优雅收尾
 *  （closeAllClients + SQLite 落盘），探活探到的会是它 → 新后端永远拉不起来。 */
export async function restartBackend(): Promise<boolean> {
  const old = child;
  if (managed && old) {
    shutdownBackend();
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, 5_000);
      old.once("exit", () => { clearTimeout(timer); resolve(); });
    });
  }
  const exe = backendExePath();
  if (!exe) return false;
  // shutdownBackend() 将 shuttingDown 置为 true；热重启前必须复位，否则此后若后端意外崩溃将永久失去自动拉起能力。
  shuttingDown = false;
  autoRestartAttempts = 0;
  await spawnBackend(exe);
  return waitBackendUp();
}

// ---- 内部实现 ----

/** 探测 /health（单次）。 */
function probeHealth(): Promise<boolean> {
  return fetch(HEALTH_URL, { signal: AbortSignal.timeout(HEALTH_TIMEOUT_MS) })
    .then((r) => r.ok)
    .catch(() => false);
}

/** 等后端就绪：轮询 /health。进程早退不立即失败——可能另一个实例赢了端口；
 *  但本轮开始后记录到的早退会让等待立即中断（刚 spawn 后的短窗内照旧探一次
 *  健康再放弃，之后没必要空转满 20s）。 */
async function waitBackendUp(): Promise<boolean> {
  const exitAtWaitStart = lastExit?.at ?? 0; // 早于本轮开始的早退不算本轮的证据
  const deadline = Date.now() + START_TIMEOUT_MS;
  // 快启指数退避（25→50→100→150→250ms）：本地 Go 后端常在 40–80ms 内监听就绪，
  // 替代固定 300ms 轮询显著缩短冷启动窗口等待。
  let delayMs = 25;
  while (Date.now() < deadline) {
    if (await probeHealth()) return true;
    if (lastExit && lastExit.at > exitAtWaitStart) return false;
    await sleep(delayMs);
    delayMs = Math.min(250, delayMs < 100 ? delayMs * 2 : delayMs + 50);
  }
  return false;
}

/** 后端不可用时的失败弹窗：带真实原因（日志尾部错误行 / 早退信息），
 *  而不是让用户对着通用指引猜（AGENTS.md：连不上给指引，不放业务）。 */
function showFailure(): void {
  const userData = app.getPath("userData");
  const logPath = join(userData, "backend.log");
  // 日志必须新鲜：dev 形态日志泵进壳控制台、磁盘上可能留着上一次运行的旧文件。
  // spawnBackend 打开 fd 的时刻即本轮日志起点，之前的行与本次失败无关。
  const tail = readBackendLogTail(logPath, spawnStartedAt);
  const reason = tail ? extractBackendError(tail) : null;
  dialog.showErrorBox(
    "无法连接 lxcode 后端",
    buildBackendFailureMessage({
      addr: ADDR,
      reason,
      exitInfo: lastExit,
      logPath,
    }),
  );
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}
