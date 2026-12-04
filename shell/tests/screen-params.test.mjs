// screen-params.test.mjs —— 投屏参数映射纯函数的单测（screen-params.ts，
// 与 screen.ts 的 ffmpegArgs/reconcile 消费同一份判定，测试与生产零漂移）。
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  FPS_OPTIONS, FPS_DEFAULT, normalizeFps,
  QUALITY_QP, QUALITY_OPTIONS, normalizeQuality,
  gopSize, h264Level, isUltra, backpressureBytes, bitrateBudget,
} from "../src/screen-params.ts";

test("normalizeFps: 白名单命中原样返回", () => {
  for (const f of FPS_OPTIONS) assert.equal(normalizeFps(f), f);
});

test("normalizeFps: 144 钳到 120（旧 APK 存量兼容）", () => {
  assert.equal(normalizeFps(144), 120);
});

test("normalizeFps: 未知值/缺席回落默认 30", () => {
  assert.equal(normalizeFps(0), FPS_DEFAULT);
  assert.equal(normalizeFps(90), FPS_DEFAULT);
  assert.equal(normalizeFps(24), FPS_DEFAULT);
  assert.equal(normalizeFps(undefined), FPS_DEFAULT);
  // 缺席（老后端不带 fps 键）= 0 → 默认 30：行为与帧率可配置前一致
  assert.equal(FPS_DEFAULT, 30);
});

test("QUALITY_QP: 四档映射（ultra = qp 14）", () => {
  assert.equal(QUALITY_QP.low, "26");
  assert.equal(QUALITY_QP.medium, "22");
  assert.equal(QUALITY_QP.high, "18");
  assert.equal(QUALITY_QP.ultra, "14");
  assert.deepEqual([...QUALITY_OPTIONS], ["low", "medium", "high", "ultra"]);
});

test("normalizeQuality: ultra 保留、未知回落 medium", () => {
  assert.equal(normalizeQuality("ultra"), "ultra");
  assert.equal(normalizeQuality("high"), "high");
  assert.equal(normalizeQuality("best"), "medium");
  assert.equal(normalizeQuality(undefined), "medium");
});

test("gopSize: 2s GOP 按帧率换算", () => {
  assert.equal(gopSize(30), 60);
  assert.equal(gopSize(60), 120);
  assert.equal(gopSize(120), 240);
  assert.equal(gopSize(0), 60); // 未知按默认 30fps
});

test("h264Level: 1080p@≤60fps = 4.2", () => {
  // 1080p = 8160 MB/帧；60fps = 489,600 MB/s ≤ 522,240（4.2 MaxMBPS）
  assert.equal(h264Level(30, 1920, 1080), "4.2");
  assert.equal(h264Level(60, 1920, 1080), "4.2");
});

test("h264Level: 1080p@120 = 5.1（983k 上限内）", () => {
  // 120×8160 = 979,200 ≤ 983,040 → 5.1
  assert.equal(h264Level(120, 1920, 1080), "5.1");
});

test("h264Level: 1080p@144 按钳制后 120 算 = 5.1（144 已摘档）", () => {
  // h264Level 入口经 normalizeFps：144 钳到 120 → 979,200 ≤ 983,040 → 5.1
  assert.equal(h264Level(144, 1920, 1080), "5.1");
});

test("h264Level: 4K@30 超出 4.2（分辨率维度生效，不只看 fps）", () => {
  // 3840×2160 = 32400 MB/帧 ×30 = 972,000 MB/s → 5.1
  assert.equal(h264Level(30, 3840, 2160), "5.1");
});

test("h264Level: 未知分辨率按 1080p 基准", () => {
  assert.equal(h264Level(30, 0, 0), "4.2");
  assert.equal(h264Level(120, 0, 0), "5.1");
});

test("h264Level: 4K@120 = 5.2（分辨率维度兜底——5.2 分支的可达路径）", () => {
  // 3840×2160 = 32400 MB/帧 ×120 = 3,888,000 > 983,040 → 5.2
  assert.equal(h264Level(120, 3840, 2160), "5.2");
});

test("isUltra: ultra 档判定", () => {
  assert.equal(isUltra("ultra"), true);
  assert.equal(isUltra("high"), false);
});

test("backpressureBytes: 按帧率线性放大、有上限", () => {
  assert.equal(backpressureBytes(30), 400_000); // 基准不变
  assert.equal(backpressureBytes(0), 400_000); // 未知按 30
  assert.equal(backpressureBytes(120), 1_200_000); // 400k×120/30=1.6M → 上限 1.2M
  assert.equal(backpressureBytes(60), 800_000);
});

test("bitrateBudget: medium@30/60 贴合 10Mbps 公网隧道，各档位单调递增", () => {
  const low30 = bitrateBudget("low", 30);
  const med30 = bitrateBudget("medium", 30);
  const med60 = bitrateBudget("medium", 60);
  const high30 = bitrateBudget("high", 30);
  const ultra120 = bitrateBudget("ultra", 120);
  assert.ok(low30.maxKbps < med30.maxKbps);
  assert.ok(med30.maxKbps < high30.maxKbps);
  assert.ok(high30.maxKbps < ultra120.maxKbps);
  assert.ok(med30.maxKbps <= 6000, `medium@30 峰值应 <= 6Mbps: ${med30.maxKbps}`);
  assert.ok(med60.maxKbps <= 8000, `medium@60 峰值应 <= 8Mbps: ${med60.maxKbps}`);
  assert.ok(med30.bufKbps > 0 && med30.bufKbps <= med30.maxKbps);
});
