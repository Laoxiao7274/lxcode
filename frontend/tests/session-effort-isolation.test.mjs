import test from 'node:test';
import assert from 'node:assert/strict';
import { reduceSessionStates } from '../src/shared/reduce.ts';
import { initial } from '../src/shared/blocks.ts';
import { turnStatParts } from '../src/shared/turn-stats.ts';
import { subscribeApprovalSync } from '../src/shared/approval.ts';
import { mapEvent } from '../src/agent/ws/events.ts';

test('effortChanged 按 sessionId 严格隔离，互不串台', () => {
  let states = {
    s1: { ...initial, currentId: 's1', effort: 'medium' },
    s2: { ...initial, currentId: 's2', effort: 'low' },
  };
  states = reduceSessionStates(states, { type: 'effortChanged', sessionId: 's1', effort: 'high' });
  assert.equal(states.s1.effort, 'high');
  assert.equal(states.s2.effort, 'low');
});

test('chat.done 与 historyLoaded 保留实际发出的 effort，并在 turnStatParts 中展示', () => {
  const ev = mapEvent('chat.done', {
    session_id: 's1',
    usage_tokens: 400,
    finish_reason: 'stop',
    first_token_ms: 400,
    duration_ms: 1400,
    model: 'MYT',
    effort: 'high',
  });
  assert.equal(ev.type, 'done');
  assert.equal(ev.effort, 'high');

  let states = { s1: { ...initial, currentId: 's1' } };
  states = reduceSessionStates(states, { type: 'delta', sessionId: 's1', kind: 'text', text: 'hello' });
  states = reduceSessionStates(states, ev);
  const last = states.s1.blocks[states.s1.blocks.length - 1];
  assert.equal(last.kind, 'assistant');
  assert.equal(last.effort, 'high');

  const withEffort = turnStatParts(last);
  assert.ok(withEffort.includes('推理:高'), `应包含 推理:高，实得 ${JSON.stringify(withEffort)}`);

  const withoutEffort = turnStatParts({ model: 'plain', firstTokenMs: 400, durationMs: 1400, usageTokens: 400 });
  assert.ok(!withoutEffort.some((p) => p.startsWith('推理:')), '未传 effort 时不应显示推理标签');
});

test('subscribeApprovalSync 后台会话改档记入 known 且 backendReset 清空记忆复位 confirm', () => {
  const listeners = new Set();
  const fakeSource = {
    subscribe: (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
  };
  const emit = (ev) => { for (const fn of listeners) fn(ev); };

  const applied = [];
  const unsub = subscribeApprovalSync(fakeSource, (mode) => applied.push(mode));

  emit({ type: 'sessionFocused', id: 's1' });
  emit({ type: 'approvalChanged', sessionId: 's1', approval: 'auto' });
  assert.equal(applied.at(-1), 'auto');

  // 后台 s2 改成 strict → 记入 known，不串改当前 s1；切到 s2 时直接对齐 strict
  emit({ type: 'approvalChanged', sessionId: 's2', approval: 'strict' });
  assert.equal(applied.at(-1), 'auto');
  emit({ type: 'sessionFocused', id: 's2' });
  assert.equal(applied.at(-1), 'strict');

  // 助手域事件不污染主域 approval 镜像
  emit({ type: 'approvalChanged', sessionId: 's2', approval: 'auto', space: 'assistant' });
  assert.equal(applied.at(-1), 'strict');

  // 换主机 backendReset → 清空记忆并复位 confirm
  emit({ type: 'backendReset' });
  assert.equal(applied.at(-1), 'confirm');
  unsub();
});
