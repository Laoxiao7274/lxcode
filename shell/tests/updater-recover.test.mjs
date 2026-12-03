// updater-recover.test.mjs —— 半替换自愈（C）与暂存指针恢复（B）的单测
//（2026-12 降级审计修复）。updater.ts 引 electron 不能整模块加载，沿用
// updater-copytree.test.mjs 的手法：按 docstring 边界从源码切出纯函数，
// ts 转译后注入真 fs 执行，在临时目录里模拟半替换状态机。
//
// 场景基线：update-pending/{staged/, update-manifest.json(v2)}；安装位 =
// install/<rel>，替换中断 = 部分 <target>.old 在场 + target 已是新内容。
import test from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, relative, isAbsolute } from "node:path";
import { fileURLToPath } from "node:url";
import { createHash } from "node:crypto";
import ts from "typescript";

const updaterSrc = fs.readFileSync(
  join(fileURLToPath(new URL("../src/", import.meta.url)), "updater.ts"),
  "utf8",
);
const sha = (p) => createHash("sha256").update(fs.readFileSync(p)).digest("hex");
const deps = (log) => ({ fs, sha256File: sha, log: log ?? (() => {}) });

// 从 updater.ts 切出恢复三函数（含 docstring，边界 = 各自的下一个段注释/函数）。
function extractFn(src, startMark, endMark) {
  const start = src.indexOf(startMark);
  const end = src.indexOf(endMark);
  assert.ok(start > 0 && end > start, `能定位 ${startMark}`);
  return src.slice(start, end);
}
function build(modSrc, extraArgs = {}) {
  const { outputText } = ts.transpileModule(modSrc, {
    compilerOptions: { module: ts.ModuleKind.None, target: ts.ScriptTarget.ES2022 },
  });
  const names = ["join", "relative", "isAbsolute", "dirname", "exports", ...Object.keys(extraArgs)];
  return new Function(...names, `${outputText}\nreturn { readApplyManifest, recoverInterruptedApply, restoreStagedFromDisk };`)(
    join, relative, isAbsolute, dirname, {}, ...Object.values(extraArgs),
  );
}
const recoverModule = () => build(
  ["readApplyManifest", "recoverInterruptedApply", "restoreStagedFromDisk"]
    .map((n) => extractFn(updaterSrc, `export function ${n}`, n === "restoreStagedFromDisk" ? "/** 启动链与 applyUpdate 入口" : n === "recoverInterruptedApply" ? "/** 暂存指针恢复" : "/** 半替换自愈："))
    .join("\n"),
);

// 造一个「更新包」场景：两个文件（app.asar、bin/lxcode.exe），pending/staged
// 是新版、install 是旧版；oldAt = 哪些 target 已被 stash（.old 在场），
// deployedAt = 哪些 target 已落新内容（deploy 已完成）。
function makeScene(root, { oldAt = [], deployedAt = [] } = {}) {
  const install = join(root, "install");
  const pending = join(root, "pending");
  const staged = join(pending, "staged");
  const files = [
    { rel: "resources/app.asar", old: "OLD-ASAR", new: "NEW-ASAR" },
    { rel: "resources/bin/lxcode.exe", old: "OLD-EXE", new: "NEW-EXE" },
  ];
  const entries = files.map((f) => {
    mkdirSync(dirname(join(staged, f.rel)), { recursive: true });
    mkdirSync(dirname(join(install, f.rel)), { recursive: true });
    writeFileSync(join(staged, f.rel), f.new);
    const deployed = deployedAt.includes(f.rel);
    writeFileSync(join(install, f.rel), deployed ? f.new : f.old);
    if (oldAt.includes(f.rel)) writeFileSync(`${join(install, f.rel)}.old`, f.old);
    return { staged: join(staged, f.rel), target: join(install, f.rel), sha256: sha(join(staged, f.rel)), rel: f, };
  });
  writeFileSync(join(pending, "update-manifest.json"), JSON.stringify({
    version: 2, app_version: "9.9.9", created_at_unix: 0,
    shell_exe: join(install, "Lxcode.exe"), shell_args: [], pids: [], pid_timeout_sec: 60,
    files: entries.map(({ staged: s, target: t, sha256: h }) => ({ staged: s, target: t, sha256: h })),
  }, null, 2));
  return { install, pending, staged, files, entries };
}

const FAILED_TEXT = "previous version was restored";

test("C：半替换（.old + staged 同在）→ 启动自愈把 .old 拷回、清 staged、写失败标记", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-recover-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, { oldAt: ["resources/app.asar"], deployedAt: ["resources/app.asar"] });
    const log = [];
    const r = m.recoverInterruptedApply(s.pending, deps((x) => log.push(x)));
    assert.equal(r.recovered, true, "半替换证据成立 → 自愈执行");
    assert.equal(r.restored, 1, "1 个 .old 拷回");
    assert.equal(readFileSync(join(s.install, "resources", "app.asar"), "utf8"), "OLD-ASAR", "半替换的新内容被 .old 覆盖回旧版");
    assert.ok(!existsSync(`${join(s.install, "resources", "app.asar")}.old`), "拷回成功后 .old 删除");
    assert.ok(!existsSync(s.staged), "staged 已清理");
    const failed = readFileSync(join(s.pending, "apply-update.failed"), "utf8");
    assert.match(failed, new RegExp(FAILED_TEXT), "失败标记与 bat 回滚同文 → 现有消费链弹「已恢复原版本」");
    // 未被 stash 触及的第二个文件保持旧版原样
    assert.equal(readFileSync(join(s.install, "resources", "bin", "lxcode.exe"), "utf8"), "OLD-EXE");
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("C：更新新增文件（无 .old 且内容 == staged）按回滚语义删除", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-recover-add-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, { oldAt: ["resources/app.asar"], deployedAt: ["resources/app.asar", "resources/bin/lxcode.exe"] });
    // 第二个文件：模拟「更新新增」——install 原本没有它，是 deploy 落的新内容
    //（makeScene 已写入旧版，这里改成新内容并去掉旧语义：删掉旧文件重写新内容）
    writeFileSync(join(s.install, "resources", "bin", "lxcode.exe"), "NEW-EXE");
    const r = m.recoverInterruptedApply(s.pending, deps());
    assert.equal(r.recovered, true);
    assert.ok(!existsSync(join(s.install, "resources", "bin", "lxcode.exe")), "新增文件按回滚语义删除（无 .old 可还原）");
    assert.equal(readFileSync(join(s.install, "resources", "app.asar"), "utf8"), "OLD-ASAR");
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("C：只有 staged 没有 .old（替换从未开始）→ 不自愈、不写标记（保留重试 apply 的可能）", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-recover-clean-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, {});
    const r = m.recoverInterruptedApply(s.pending, deps());
    assert.equal(r.recovered, false);
    assert.ok(existsSync(s.staged), "staged 保留（B 路径恢复指针用）");
    assert.ok(!existsSync(join(s.pending, "apply-update.failed")), "不写失败标记");
    assert.equal(readFileSync(join(s.install, "resources", "app.asar"), "utf8"), "OLD-ASAR", "安装位未被触碰");
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("C：staged 缺失或清单缺失 → 无证据，不自愈", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-recover-none-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, { oldAt: ["resources/app.asar"] });
    rmSync(s.staged, { recursive: true, force: true });
    assert.equal(m.recoverInterruptedApply(s.pending, deps()).recovered, false, "staged 缺失不自愈");
    rmSync(join(s.pending, "update-manifest.json"), { force: true });
    mkdirSync(dirname(join(s.staged, "resources", "app.asar")), { recursive: true });
    writeFileSync(join(s.staged, "resources", "app.asar"), "NEW-ASAR");
    assert.equal(m.recoverInterruptedApply(s.pending, deps()).recovered, false, "清单缺失不自愈");
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("B：staged 完整无 .old → restoreStagedFromDisk 恢复 { version, files }，键为 zip 风格相对路径", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-restore-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, {});
    const r = m.restoreStagedFromDisk(s.pending, deps());
    assert.ok(r, "staged + 清单齐全 → 指针可恢复");
    assert.equal(r.version, "9.9.9");
    assert.deepEqual(Object.keys(r.files).sort(), ["resources/app.asar", "resources/bin/lxcode.exe"]);
    assert.equal(r.files["resources/app.asar"], sha(join(s.staged, "resources", "app.asar")));
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("B：staged 缺文件（暂存不完整）→ 返回 null（调用方报「需重新下载」）", () => {
  const root = mkdtempSync(join(tmpdir(), "lxcode-restore-partial-"));
  try {
    const m = recoverModule();
    const s = makeScene(root, {});
    rmSync(join(s.staged, "resources", "bin", "lxcode.exe"), { force: true });
    assert.equal(m.restoreStagedFromDisk(s.pending, deps()), null, "暂存不完整不能恢复指针");
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test("源码钉子：恢复链 fs 全走 deps.fs（注入的 originalFs），落盘标记与 bat 回滚同文", () => {
  const seg = ["readApplyManifest", "recoverInterruptedApply", "restoreStagedFromDisk"]
    .map((n) => extractFn(updaterSrc, `export function ${n}`, n === "restoreStagedFromDisk" ? "/** 启动链与 applyUpdate 入口" : n === "recoverInterruptedApply" ? "/** 暂存指针恢复" : "/** 半替换自愈："))
    .join("\n");
  assert.ok(!/[^.\w](readFileSync|existsSync|copyFileSync|rmSync|writeFileSync|mkdirSync)\(/.test(seg),
    "恢复函数内不得裸调补丁版 fs（全部 deps.fs.*）");
  assert.ok(seg.includes("previous version was restored"), "失败标记与 bat 回滚分支同文（复用既有映射）");
  assert.ok(updaterSrc.includes("recoverPendingUpdateState();") || updaterSrc.includes("recoverPendingUpdateState()"),
    "启动/apply 入口已接入恢复编排");
});
