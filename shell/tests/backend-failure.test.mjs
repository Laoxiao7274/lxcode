// backend-failure.test.mjs —— 后端拉起失败的呈现（backend-failure.ts 纯函数
// + sidecar.ts 接线钉子）。接线钉子沿 updater-spawn.test.mjs 的既有风格：
// sidecar.ts 引 electron 不能整模块加载，node --test 直读源码文本断言。
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, mkdtempSync, utimesSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import {
  buildBackendFailureMessage,
  extractBackendError,
  readBackendLogTail,
} from "../src/backend-failure.ts";

const sidecarSrc = readFileSync(
  join(dirname(fileURLToPath(import.meta.url)), "..", "src", "sidecar.ts"),
  "utf8",
);

// ---- readBackendLogTail：尾部截取 + 陈旧日志拒绝 ----

test("readBackendLogTail：取尾部 N 行，\\r\\n 归一", () => {
  const dir = mkdtempSync(join(tmpdir(), "bfl-"));
  const p = join(dir, "backend.log");
  writeFileSync(p, Array.from({ length: 50 }, (_, i) => `行${i}`).join("\r\n") + "\r\n");
  const tail = readBackendLogTail(p, 0, 30);
  const lines = tail.split("\n");
  assert.equal(lines.length, 30);
  assert.equal(lines[0], "行21"); // 尾部 30 个切片 = 行21..行49 + 末尾空行
  assert.equal(lines[28], "行49");
});

test("readBackendLogTail：读不到（不存在）返回 null，不抛", () => {
  assert.equal(readBackendLogTail(join(tmpdir(), "bfl-不存在-xyz", "backend.log")), null);
});

test("readBackendLogTail：mtime 早于 notBeforeMs 视为陈旧返回 null（旧日志不得冒充本次失败原因）", () => {
  const dir = mkdtempSync(join(tmpdir(), "bfl-"));
  const p = join(dir, "backend.log");
  writeFileSync(p, "监听 127.0.0.1:7789 失败");
  const past = Date.now() - 60_000;
  utimesSync(p, new Date(past), new Date(past));
  assert.equal(readBackendLogTail(p, Date.now()), null, "陈旧日志被拒");
  assert.ok(readBackendLogTail(p, past - 1)?.includes("监听"), "新鲜日志照读");
});

// ---- extractBackendError：最后一条错误行（跳过警告） ----

test("extractBackendError：取最后一条含「失败/错误/panic」的行", () => {
  const log = [
    "2026/12/30 10:00:00 后端 WS 服务监听 127.0.0.1:7789/rpc",
    "2026/12/30 10:00:01 警告: 搜索渠道配置加载失败（web_search 将不可用）",
    "2026/12/30 10:00:02 监听 127.0.0.1:7789 失败: listen tcp 127.0.0.1:7789: bind: Only one usage",
  ].join("\n");
  assert.ok(extractBackendError(log)?.includes("监听 127.0.0.1:7789 失败"));
});

test("extractBackendError：从后往前——只取最后一条，忽略更早的错误", () => {
  const log = [
    "第一次 初始化会话存储失败: disk I/O error",
    "重试成功后正常输出",
    "第二次 监听失败: address already in use",
  ].join("\n");
  assert.ok(extractBackendError(log)?.includes("监听失败"));
  assert.ok(!extractBackendError(log)?.includes("disk I/O"));
});

test("extractBackendError：跳过「警告:」前缀行（后端纪律：加载失败不拒绝启动，告警不是退出原因）", () => {
  assert.equal(extractBackendError("警告: 搜索渠道配置加载失败（web_search 将不可用）"), null);
  assert.equal(extractBackendError("普通日志行\n"), null);
});

// ---- buildBackendFailureMessage：三分支文案 ----

test("buildBackendFailureMessage：有日志原因 → 原因 + backend.log 指引", () => {
  const msg = buildBackendFailureMessage({
    addr: "127.0.0.1:7789",
    reason: "监听 127.0.0.1:7789 失败: bind: Only one usage",
    exitInfo: { code: 1, at: Date.now() },
    logPath: "C:\\u\\backend.log",
  });
  assert.ok(msg.includes("监听 127.0.0.1:7789 失败"));
  assert.ok(msg.includes("backend.log"));
  assert.ok(msg.includes("C:\\u\\backend.log"));
  assert.ok(!msg.includes("重新安装"), "有原因时不再给通用重装指引");
});

test("buildBackendFailureMessage：无日志但有早退 → 退出码 + 日志路径", () => {
  const msg = buildBackendFailureMessage({
    addr: "127.0.0.1:7789",
    reason: null,
    exitInfo: { code: 1, at: new Date("2026-12-30T10:00:00").getTime() },
    logPath: "C:\\u\\backend.log",
  });
  assert.ok(msg.includes("退出码 1"));
  assert.ok(msg.includes("日志：C:\\u\\backend.log"));
});

test("buildBackendFailureMessage：读不到日志退回通用指引且补日志路径", () => {
  const msg = buildBackendFailureMessage({
    addr: "127.0.0.1:7789",
    reason: null,
    exitInfo: null,
    logPath: "C:\\u\\backend.log",
  });
  assert.ok(msg.includes("壳内没有可用的后端二进制"), "通用指引保留");
  assert.ok(msg.includes("sc start lxcode") && msg.includes("重新安装"), "原排查建议不丢");
  assert.ok(msg.includes("日志：C:\\u\\backend.log"), "但必须补日志路径（本次改动的最低要求）");
});

// ---- sidecar 接线钉子（源码文本断言，风格同 updater-spawn.test.mjs） ----

test("sidecar：子进程早退即停等——exit 记录 lastExit，waitBackendUp 见本轮早退立即返回 false", () => {
  assert.ok(sidecarSrc.includes("lastExit = { code, at: Date.now() }"), "exit 回调必须记录退出码与退出时间");
  assert.ok(sidecarSrc.includes("lastExit && lastExit.at > exitAtWaitStart"), "waitBackendUp 必须检查本轮早退并中断");
  const waitIdx = sidecarSrc.indexOf("async function waitBackendUp");
  const returnFalseIdx = sidecarSrc.indexOf("return false", waitIdx);
  assert.ok(returnFalseIdx > 0, "早退路径存在");
  // 断言早退检查在 sleep 之前（不等满 300ms 才反应即可——本轮开始前的早退不算证据）
  assert.ok(sidecarSrc.indexOf("exitAtWaitStart = lastExit?.at ?? 0") > 0, "以本轮开始时刻为早退证据基线");
});

test("sidecar：失败弹窗必须先读 backend.log 尾部提取原因，读不到也要给日志路径", () => {
  assert.ok(sidecarSrc.includes('readBackendLogTail(logPath, spawnStartedAt)'), "弹窗前读日志尾部（新鲜度基线 = 本轮 spawn 时刻）");
  assert.ok(sidecarSrc.includes("extractBackendError(tail)"), "提取错误行");
  assert.ok(sidecarSrc.includes("buildBackendFailureMessage("), "文案来自纯函数（与单测同源）");
  assert.ok(!sidecarSrc.includes("showGuidance"), "旧的误导性通用弹窗不得残留");
  assert.ok(sidecarSrc.includes('join(userData, "backend.log")'), "日志路径 = userData/backend.log");
});

test("sidecar：陈旧日志防线——spawn 时打时间戳，初始为壳启动时刻", () => {
  assert.ok(sidecarSrc.includes("spawnStartedAt = Date.now()"), "spawn 时记录本轮日志起点");
  assert.ok(/let spawnStartedAt = Date\.now\(\)/.test(sidecarSrc), "初始值 = 壳启动时刻（首跑前旧日志不得冒充原因）");
});
