// 假忙自愈口（2026-12 修复批三 A：主域补「假忙解锁」入口）钉子：
//
//   ① 共享覆盖链 use-busy-stuck-unlock：阈值/快照确认/busyOverride 翻位语义
//      两域一致（抽公共 hook——避免第二份复制漂移）；
//   ② 主域接线：AgentSource.sessionBusy（chat.history 只读快照确认）+
//      overrideBusy（本地事件不经后端）→ Composer busy 行的 .busy-unlock 按钮；
//   ③ 受控纪律：确认空闲才覆盖，绝不盲改；解锁不向后端发取消。
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const here = new URL('.', import.meta.url);
const read = (p) => readFileSync(new URL(p, here), 'utf8');

const sharedSrc = read('../src/shared/busy-stuck.ts');
const hookSrc = read('../src/app-hooks/use-busy-stuck-unlock.ts');
const composerSrc = read('../src/components/composer/Composer.tsx');
const appSrc = read('../src/App.tsx');
const sourceSrc = read('../src/shared/types/source.ts');
const wsSrc = read('../src/agent/ws/index.ts');
const demoSrc = read('../src/agent/demo/index.ts');
const assistantSrc = read('../src/components/assistant/AssistantPage.tsx');

test('shared/busy-stuck：阈值常量与 busySince 解析是两域共享的一份', () => {
  assert.match(sharedSrc, /BUSY_STUCK_MS = 10 \* 60 \* 1000/, '阈值 10 分钟（与助手域先例一致）');
  assert.match(sharedSrc, /export function busySinceMs/, 'busySince（RFC3339）解析纯函数');
});

test('use-busy-stuck-unlock：覆盖链受控（先重拉确认再覆盖，绝不盲改；不发取消）', () => {
  assert.match(hookSrc, /snapshotRef\.current\(\)/, '先重拉快照（后端事实源）');
  assert.match(hookSrc, /if \(snapBusy\)/, '快照说忙则不覆盖（真忙合法——重置基线继续等）');
  assert.match(hookSrc, /overrideRef\.current\(\)/, '确认空闲才覆盖（busyOverride 本地事件）');
  assert.match(hookSrc, /busyStuckCheckedRef/, '自动自愈防重入');
  assert.match(hookSrc, /Date\.now\(\) - started < BUSY_STUCK_MS/, '超阈值判定用共享常量');
  // 解锁不向后端发任何东西：hook 全文不出现 cancel/chat.cancel
  assert.doesNotMatch(hookSrc, /cancel/, '解锁只翻本地位，不向后端发取消');
});

test('AgentSource：sessionBusy / overrideBusy 可选能力（主域覆盖链的两个接缝）', () => {
  assert.match(sourceSrc, /sessionBusy\?\(sessionId: string\): Promise<boolean>/, '只读快照确认接口');
  assert.match(sourceSrc, /overrideBusy\?\(sessionId: string\): void/, '受控覆盖接口（本地事件）');
  assert.match(sourceSrc, /\*\*本地事件，不经后端\*\*/, '语义钉住：不是 wire 事件');
});

test('WSAgent / DemoAgent：sessionBusy 只读（不发归约事件）+ overrideBusy 本地事件', () => {
  assert.match(wsSrc, /async sessionBusy\(sessionId: string\): Promise<boolean>/);
  assert.match(wsSrc, /snapshotFromWire\(r\)\.busy/, '从 chat.history 快照读忙闲位');
  assert.match(wsSrc, /\{ type: "busyOverride", sessionId \} as AgentEvent/, '主域路由（不打 space 标记）');
  assert.match(demoSrc, /async sessionBusy\(sessionId: string\): Promise<boolean>/, '演示源也实现（全量跑 UI）');
  assert.match(demoSrc, /this\.busySessions\.has\(sessionId\)/, '演示的忙闲事实源照实回');
});

test('Composer：busy 行的强制解锁入口（stuckBusy 时显示，样式与助手域同一份 .busy-unlock）', () => {
  assert.match(composerSrc, /stuckBusy\??: boolean/, '可疑忙标志位');
  assert.match(composerSrc, /className="busy-unlock" onClick=\{onForceUnlock\}/, '点击走覆盖链');
  assert.match(composerSrc, /等待超时\？点击强制解锁/, '入口文案（与助手域逐字一致）');
});

test('App：接线 use-busy-stuck-unlock（当前会话），快照缺席时宁假忙不盲改', () => {
  assert.match(appSrc, /useBusyStuckUnlock\(/, '主域接入共享 hook');
  assert.match(appSrc, /sessionBusyRef\.current/, '能力缺席回落「不覆盖」（宁假忙不盲改）');
  assert.match(appSrc, /stuckBusy=\{stuckBusy\}/, 'stuck 传给 Composer');
  assert.match(appSrc, /onForceUnlock=\{handleForceUnlock\}/, '解锁走覆盖链');
});

test('AssistantPage：自愈链改接共享 hook（行为不变——先重拉 assistant.history 再覆盖）', () => {
  assert.match(assistantSrc, /useBusyStuckUnlock\(/);
  assert.match(assistantSrc, /a\.history\(sessionId\)\.then\(\(snap\) => snap\.busy\)/, '快照入口仍是 assistant.history');
  assert.match(assistantSrc, /stuckBusy=\{stuckBusy\}/, '可视入口不变');
  assert.match(assistantSrc, /onForceUnlock=\{handleForceUnlock\}/);
});
