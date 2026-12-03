// updater-spawn.test.mjs —— 更新链路的结构性钉子（node --test 直读
// 源码文本，updater.ts 引 electron 不能整模块加载）。
//
// 历史：0.2.9→0.2.10 事故（PS 脚本 spawn 的 detached+windowsHide 组合导致
// PowerShell 静默空退、asar 没换、新壳没人拉起）→ PS 冷替换退役；改为后端
// 引导替换后，0.2.13→0.2.14 又出事故（bin 半写损坏 + asar 等待超时 + 壳/
// 后端两边状态不一致）。2026-12 用户拍板重构：**独立 bat 完成全部替换与
// 拉起**（apply-update.ts 生成，wscript 隐藏启动）——壳只下载/暂存/排程，
// 壳与后端都不参与替换。这组钉子保证：旧双进程链路不许复活、新 bat 契约
// 不许悄悄漂移。
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { join } from "node:path";

const src = readFileSync(
  join(fileURLToPath(new URL("../src/", import.meta.url)), "updater.ts"),
  "utf8",
);

test("旧双进程链路已退役（不得热替换后端、不得再引用后端引导清单 v1）", () => {
  // 0.2.13→0.2.14 事故的策源地是壳侧热替换 bin（rename/copy 后端 exe）——
  // 新链路里后端 exe 与 asar 一样交给 bat 统一替换，壳不得再碰它。
  assert.ok(!src.includes("后端热替换"), "updater.ts 不得再有后端热替换段");
  assert.ok(!src.includes("renameSync(currentExe"), "不得 rename 运行中的后端 exe");
  assert.ok(!src.includes("restartBackend"), "壳不得再重启后端（后端随壳退出自行收场）");
  assert.ok(!src.includes("new_asar") && !src.includes("target_asar"), "旧后端引导清单 v1 字段不得复活");
  assert.ok(!src.includes('"powershell"'), "不得 spawn powershell（旧 PS 链路）");
});

test("applyUpdate 必须写 update-manifest.json（v2）且原子落盘", () => {
  assert.ok(src.includes("update-manifest.json"), "必须写 update-manifest.json");
  assert.ok(src.includes("buildApplyManifest"), "清单内容必须来自 apply-update.ts 的纯函数（与 bat 同源）");
  assert.ok(src.includes("update-manifest.json.tmp"), "清单要先写 .tmp 再 rename，原子落盘");
});

test("applyUpdate 必须生成并隐藏启动 apply-update.bat（wscript + VBS 包装）", () => {
  assert.ok(src.includes("buildApplyBat"), "bat 内容必须来自 apply-update.ts 的纯函数");
  assert.ok(src.includes("buildApplyVbs"), "必须有 VBS 隐藏启动包装");
  assert.ok(src.includes('"wscript.exe"'), "启动方式 = wscript（GUI 子系统进程，零窗口）");
  assert.ok(src.includes("detached: true"), "bat 进程必须脱离壳（壳退出后 bat 独立存活）");
});

test("壳退出由 update:restart IPC 承载（applyUpdate 只排程，退出动作在 IPC handler）", () => {
  // applyUpdate 本身不调 app.quit——用户点「立即重启」（或渲染层 apply 成功
  // 后提示重启）才触发 update:restart → app.quit()。这里钉住接线语义。
  const restartIdx = src.indexOf("update:restart");
  const quitIdx = src.indexOf("app.quit()", restartIdx);
  assert.ok(restartIdx > 0 && quitIdx > restartIdx, "update:restart handler 内必须 app.quit()");
  assert.ok(src.includes("update:apply"), "apply 通道存在（渲染层 apply 成功后引导用户重启）");
});

test("排程的等待名单按 PID（壳 + 壳拉起的后端），不含按名匹配", () => {
  assert.ok(src.includes("managedBackendPid()"), "后端 PID 来自 sidecar 的 managedBackendPid");
  assert.ok(src.includes("process.pid"), "壳自身 PID 在等待名单里");
  assert.ok(!src.includes("taskkill /IM") && !src.includes("tasklist /FI \"IM eq\""), "不得按进程名匹配（按名会误杀同名进程）");
});

test("暂存必须与安装目录同构（update-pending/staged + copyTree 到 staged）", () => {
  assert.ok(src.includes('join(pending, "staged")'), "暂存目录 = update-pending/staged");
  assert.ok(src.includes("copyTree(payloadDir, stagedTarget)"), "payload 整体复制进 staged");
  assert.ok(src.includes("originalFs"), "触碰 *.asar 的 fs 必须走 originalFs（Electron 补丁规避）");
});

test("替换计划的 staged 取副本目录而非 payload（2026-10-20「更新失败、找不到」事故钉子）", () => {
  // 事故：files[].staged 曾用 payloadDir（update-staging/dl-<ts>/payload）拼，
  // 而副本在 update-pending/staged——verifyStagedFiles 的 relative() 以 ".."
  // 开头 → 排程前抛「暂存路径异常」，用户只看到更新报错。
  assert.ok(
    src.includes("buildApplyFileEntries(installDir(), stagedTarget, manifest.files)"),
    "staged 必须由 stagedTarget（副本根）拼出，且经纯函数（可单测）",
  );
  assert.ok(
    !/staged:\s*join\(payloadDir/.test(src),
    "不得再用 payloadDir 拼 staged（bat 在壳退出后才跑，payload 那时已被清掉）",
  );
});

test("旧格式残留清理：update-pending 全量重置（v1 清单 / apply-update.ps1 一并清）", () => {
  assert.ok(src.includes('rmWithRetry(pending, "清理 update-pending（含旧链路残留）", true)'), "排程前必须全量清 update-pending");
});

test("暂存防御校验（verifyStagedFiles）：copyTree 后逐文件断言文件形态+大小一致（0.2.17 事故防线）", () => {
  assert.ok(src.includes("verifyStagedFiles"), "必须有暂存防御校验函数");
  const callIdx = src.indexOf("verifyStagedFiles(files");
  const copyIdx = src.indexOf("copyTree(payloadDir, stagedTarget)");
  assert.ok(callIdx > copyIdx, "校验必须插在 copyTree 之后、排程之前");
  assert.ok(src.includes("isFile()"), "staged 里每个文件必须是普通文件形态（asar 被误报成目录时拦下）");
  assert.ok(src.includes("size !== st.size") || /stPayload\.size !== st\.size/.test(src), "staged 大小必须与 payload 一致");
});

test("解压 tar 在 Windows 必须显式 System32 绝对路径（裸 tar 走 PATH 会解析到 GNU tar）", () => {
  // 与 scripts/build.mjs 的 bsdtar 选择同款纪律：Git Bash 的 PATH 里 GNU tar
  // 不认 zip 语义；wscript/bat 的教训同源——PATH 不可信。
  assert.ok(src.includes('process.platform === "win32"'), "tar 路径按平台分流");
  assert.ok(src.includes('"System32", "tar.exe"'), "win32 = System32\\tar.exe（bsdtar）");
  assert.ok(!src.includes('spawnSync("tar"'), "不得裸用 PATH 里的 tar");
  assert.ok(src.includes('spawnSync(tarBin'), "tar 调用走 tarBin 变量");
});

test("asar 防护统一：触碰暂存树/清理链路的 fs 全部走 originalFs，不得用顶部 import 的补丁版", () => {
  // 0.2.17 事故根因是 copyTree 混用（readdir/stat 用补丁版）——整条更新链路
  // （rmWithRetry / cleanupStaleStaging / copyTree / verifyStagedFiles）统一纪律
  for (const fn of ["rmWithRetry", "cleanupStaleStaging", "copyTree", "verifyStagedFiles"]) {
    const m = src.match(new RegExp(`function ${fn}\\([\\s\\S]*?\\n\\}`));
    assert.ok(m, `能定位 ${fn}`);
    const body = m[0];
    assert.ok(body.includes("loadOriginalFs()"), `${fn} 必须取 originalFs`);
    assert.ok(!/[^.\w](readdirSync|statSync|copyFileSync|rmSync|existsSync)\(/.test(body),
      `${fn} 内不得裸调顶部 import 的补丁版 fs（必须 fs.xxx）`);
  }
  // 逐文件校验与 shellExe 探测也碰 payload/安装目录路径，必须走 originalFs
  assert.ok(!src.includes("existsSync(f)") || src.includes("loadOriginalFs().existsSync(f)"), "payload 逐文件校验走 originalFs");
  assert.ok(src.includes("loadOriginalFs().existsSync(shellExe)"), "shellExe 探测走 originalFs（安装目录树含 app.asar）");
  assert.ok(src.includes('readFileSync(p)).digest("hex")') && src.match(/sha256 = \(p[^]*?loadOriginalFs\(\)\.readFileSync/), "哈希读取走 originalFs");
});
