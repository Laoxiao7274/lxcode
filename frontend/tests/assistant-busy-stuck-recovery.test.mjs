// 假忙自愈口（2026-12 busy 假死链批）钉子：
//
// 根因链：流式轮无超时 → 端点挂死 → busy 永久卡 true → assistant.send 全被
// CodeBusy 拒绝（opError 4s 一闪）或消息静默进队列假等——「怎么发都没用」。
// 修复三层（本文件钉前端两层 + wire 一层）：
//   ① busyOverride 本地事件（不经后端）：受控覆盖——归约器把本地 busy 翻 false；
//   ② AssistantPage 自愈链的源码接缝：busy 超 BUSY_STUCK_MS → 先重拉
//      assistant.history（快照是事实源）→ 确认后端空闲才 overrideBusy；
//   ③ AssistantInput 的「强制解锁」手动入口走同一条覆盖链。
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { reduce, reduceSessionStates } from '../src/shared/store.ts';
import { handleAgentEvent } from '../src/shared/store.ts';

const here = new URL('.', import.meta.url);
const read = (p) => readFileSync(new URL(p, here), 'utf8');

const pageSrc = read('../src/components/assistant/AssistantPage.tsx');
const inputSrc = read('../src/components/assistant/AssistantInput.tsx');
const eventsSrc = read('../src/shared/types/events.ts');
const sourceSrc = read('../src/shared/types/source.ts');

const busyState = (busy) => ({
  ...reduce(undefined, { type: 'ready', server: 'x', version: '2', busy: false }),
  busy, historyReady: true, currentId: 'asst-1',
});

test('reduce：busyOverride 受控覆盖——busy 翻 false、sending 收尾、busySince 清位', () => {
  let st = busyState(true);
  st = reduce(st, { type: 'busy', sessionId: 'asst-1', busy: true });
  assert.equal(st.busy, true);
  st = reduce(st, { type: 'busyOverride', sessionId: 'asst-1' });
  assert.equal(st.busy, false, 'busy 位被服务端事实推翻');
  assert.equal(st.sending, false, 'sending 一并收尾（发送路径解除阻塞）');
  assert.equal(st.busySince, undefined, '开轮时刻基线清位');
});

test('reduce：busyOverride 对子会话事件（带 dispatchId 的双投）不可达——覆盖只作用于目标会话', () => {
  // busyOverride 不带 dispatchId，但带 sessionId——归约按会话路由，其它会话不动。
  const states = { 'asst-1': busyState(true), 'asst-2': busyState(true) };
  const next = reduceSessionStates(states, { type: 'busyOverride', sessionId: 'asst-1' });
  assert.equal(next['asst-1'].busy, false);
  assert.equal(next['asst-2'].busy, true, '无关会话不受覆盖影响');
});

test('AssistantPage：自愈链受控（先重拉确认再覆盖，绝不盲改）', () => {
  // 覆盖链 2026-12 抽到 use-busy-stuck-unlock（主域/助手域共用一份实现）——
  // 阈值常量与受控语义的钉子迁去 busy-stuck-unlock.test.mjs；这里钉接线形态。
  assert.match(pageSrc, /useBusyStuckUnlock\(/, '自愈链 = 共享 hook');
  assert.match(pageSrc, /a\.history\(sessionId\)\.then\(\(snap\) => snap\.busy\)/, '先重拉 assistant.history');
  assert.match(pageSrc, /overrideBusy\(sessionId\)/, '确认空闲才覆盖');
  // 手动入口与自动自愈共用同一条覆盖链（hook 的 forceUnlock）
  assert.match(pageSrc, /forceUnlock: handleForceUnlock/);
});

test('AssistantInput：busy-row 的强制解锁入口（stuckBusy 时显示）', () => {
  assert.match(inputSrc, /stuckBusy/, '可疑忙标志位');
  assert.match(inputSrc, /等待超时\？点击强制解锁/, '入口文案');
  assert.match(inputSrc, /onClick=\{onForceUnlock\}/, '点击走 AssistantPage 的覆盖链');
});

test('AssistantSource：overrideBusy 在能力接口上（本地事件，不经后端）', () => {
  assert.match(sourceSrc, /overrideBusy\(sessionId: string\): void/, '接口声明');
  assert.match(eventsSrc, /type: "busyOverride"; sessionId: string \}/, '本地事件类型');
  assert.match(eventsSrc, /\*\*本地事件，不经后端\*\*/, '语义钉住：不是 wire 事件');
});

test('数据面：historyLoaded 快照带 busy_since → state.busySince（多端一致的判定依据）', () => {
  function makeController() {
    return {
      currentId: '',
      sessionStates: {},
      assistantStates: {},
      childLinks: { childParents: {}, dispatchChild: {} },
      sendQueues: {},
      prevBusy: {},
      revisions: 0,
      getCurrentId() { return this.currentId; },
      getSessionStates() { return this.sessionStates; },
      getAssistantStates() { return this.assistantStates; },
      getChildLinks() { return this.childLinks; },
      getSendQueues() { return this.sendQueues; },
      getPrevBusy() { return this.prevBusy; },
      setCurrentId() {},
      setSessionStates() {},
      setAssistantStates(next) { this.assistantStates = next; },
      setOperationError() {},
      bumpRevision() { this.revisions += 1; },
      setChildLinks(next) { this.childLinks = next; },
      setSendQueues() {},
      setPrevBusy() {},
      autoSend() {},
      sendFailed() {},
      reset() {},
    };
  }
  const c = makeController();
  handleAgentEvent({
    type: 'historyLoaded', sessionId: 'asst-1', space: 'assistant',
    history: {
      sessionId: 'asst-1', busy: true, busySince: '2026-12-01T00:00:00Z', blocks: [],
      messages: [], todos: [], historyReady: true, currentId: 'asst-1',
      operationError: null, context: null, runningDispatches: [],
    },
  }, c);
  assert.equal(c.assistantStates['asst-1'].busySince, '2026-12-01T00:00:00Z',
    '快照的开轮时刻带进 state（假忙判定以服务端时刻为准）');
});
