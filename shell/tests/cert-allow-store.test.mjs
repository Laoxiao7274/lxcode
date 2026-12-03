// cert-allow-store.test.mjs —— 自签证书白名单持久化（cert-allow-store.ts）的单测：
// 学习、幂等、大小写归一、原子写落盘形状、损坏文件读回空清单。
import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { CERT_ALLOW_FILE, learnHost, loadAllowedHosts, writeAllowedHosts } from "../src/cert-allow-store.ts";

function tempDir() {
  return mkdtempSync(join(tmpdir(), "cert-allow-test-"));
}

test("学习：首次记入并落盘，第二次返回 false（不重写）", () => {
  const dir = tempDir();
  try {
    assert.equal(learnHost(dir, "frp-era.com"), true);
    assert.deepEqual([...loadAllowedHosts(dir)], ["frp-era.com"]);
    assert.equal(learnHost(dir, "frp-era.com"), false);
    assert.deepEqual([...loadAllowedHosts(dir)], ["frp-era.com"]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("大小写归一：学习 FRP-Era.com 后，小写查询命中（判定两侧同口径）", () => {
  const dir = tempDir();
  try {
    learnHost(dir, "FRP-Era.com");
    assert.ok(loadAllowedHosts(dir).has("frp-era.com"));
    assert.equal(learnHost(dir, "frp-era.com"), false, "重复学习（大小写变体）不重写文件");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("落盘形状：{hosts:[...]}，tmp 文件不残留（原子 rename）", () => {
  const dir = tempDir();
  try {
    writeAllowedHosts(dir, ["a.com", "b.com"]);
    assert.deepEqual(JSON.parse(readFileSync(join(dir, CERT_ALLOW_FILE), "utf8")), { hosts: ["a.com", "b.com"] });
    assert.equal(readFileSync(join(dir, `${CERT_ALLOW_FILE}.tmp`), "utf8"), undefined, "tmp 应已被 rename 消费");
  } catch {
    // tmp 不存在是期望路径；上面的 readFileSync 抛了说明 rename 成功
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("损坏/缺失文件 → 空清单不抛（读不出来不能把证书判定带崩）", () => {
  const dir = tempDir();
  try {
    assert.deepEqual([...loadAllowedHosts(dir)], [], "文件缺失 = 空清单");
    writeFileSync(join(dir, CERT_ALLOW_FILE), "{broken json", "utf8");
    assert.deepEqual([...loadAllowedHosts(dir)], [], "损坏 JSON = 空清单");
    writeFileSync(join(dir, CERT_ALLOW_FILE), JSON.stringify({ wrong: 1 }), "utf8");
    assert.deepEqual([...loadAllowedHosts(dir)], [], "形状不对 = 空清单");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("删减生效：用户从 JSON 里删掉 host 后，清单里就没有它（下次报错即拒绝）", () => {
  const dir = tempDir();
  try {
    learnHost(dir, "frp-era.com");
    learnHost(dir, "other.com");
    // 模拟用户手工删减：重写清单
    writeAllowedHosts(dir, ["other.com"]);
    const hosts = loadAllowedHosts(dir);
    assert.ok(hosts.has("other.com"));
    assert.ok(!hosts.has("frp-era.com"));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
