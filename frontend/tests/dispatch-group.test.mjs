import test from 'node:test';
import assert from 'node:assert/strict';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { groupThreadBlocks, summarizeDispatchGroup } from '../src/components/thread/blocks/dispatch-group.ts';
import { DispatchGroupBlock } from '../src/components/thread/blocks/DispatchGroupBlock.tsx';
import { AgentsProvider } from '../src/shared/agents.tsx';
import { SettingsProvider } from '../src/shared/settings.tsx';
import { reduce } from '../src/shared/store.ts';
import { historyBlocks } from '../src/shared/history.ts';

function fakeSource() {
  return {
    subscribe: () => () => {},
    send: () => {}, setApproval: async () => {}, confirm: async () => {}, answer: async () => {},
    cancel: () => {}, compact: async () => ({ compacted: false }), rewind: async () => ({ removed: 0 }),
    newSession: async () => 's1', mergeRequest: async () => 'j1',
    resumeSession: () => {}, renameSession: () => {}, archiveSession: async () => ({ ok: true }),
    childHistory: async () => ({ messages: [] }),
    sessions: () => [], projects: () => [], addProject: () => {},
    readInstructions: async () => ({ content: '', exists: false }),
    saveInstructions: async () => {}, label: 'demo',
  };
}

const mkDispatch = (uid, over = {}) => ({
  kind: 'dispatch',
  uid,
  id: `d-${uid}`,
  sessionId: `child-${uid}`,
  agentId: 'researcher',
  agentName: '调研 Agent',
  agentColor: '#10a37f',
  task: `调研任务 ${uid}`,
  status: 'running',
  subBlocks: [],
  ...over,
});

test('groupThreadBlocks 把连续的 dispatch 块合并为单个 dispatchGroup', () => {
  const blocks = [
    { kind: 'user', uid: 1, text: 'hi' },
    mkDispatch(2),
    mkDispatch(3),
    mkDispatch(4),
    { kind: 'answer', uid: 5, text: 'done' },
    mkDispatch(6, { status: 'done' }),
  ];
  const grouped = groupThreadBlocks(blocks);
  assert.equal(grouped.length, 4);
  assert.equal(grouped[0].kind, 'block');
  assert.equal(grouped[1].kind, 'dispatchGroup');
  assert.equal(grouped[1].blocks.length, 3);
  assert.equal(grouped[2].kind, 'block');
  assert.equal(grouped[3].kind, 'dispatchGroup');
  assert.equal(grouped[3].blocks.length, 1);
});

test('summarizeDispatchGroup 生成 Antigravity 风格极简文案', () => {
  const allRunning = summarizeDispatchGroup([mkDispatch(1), mkDispatch(2), mkDispatch(3), mkDispatch(4)]);
  assert.equal(allRunning.lead, '4 个子代理');
  assert.equal(allRunning.accent, '运行中');
  assert.equal(allRunning.running, true);

  const partial = summarizeDispatchGroup([mkDispatch(1, { status: 'done' }), mkDispatch(2, { status: 'running' })]);
  assert.equal(partial.lead, '1/2 个子代理');
  assert.equal(partial.accent, '运行中');

  const allDone = summarizeDispatchGroup([mkDispatch(1, { status: 'done' }), mkDispatch(2, { status: 'done' })]);
  assert.equal(allDone.lead, '2 个子代理');
  assert.equal(allDone.accent, '已完成');
  assert.equal(allDone.running, false);

  const hasFail = summarizeDispatchGroup([
    mkDispatch(1, { status: 'done' }),
    mkDispatch(2, { status: 'done', isError: true, result: 'boom' }),
  ]);
  assert.equal(hasFail.lead, '2 个子代理');
  assert.equal(hasFail.accent, '1 个失败');
  assert.equal(hasFail.hasError, true);
});

test('DispatchGroupBlock 静态渲染极简触发行，且待裁决确认卡与成果文件就地保留', () => {
  const html = renderToStaticMarkup(
    createElement(SettingsProvider, { source: fakeSource() },
      createElement(AgentsProvider, { source: fakeSource() },
        createElement(DispatchGroupBlock, {
          blocks: [
            mkDispatch(1, {
              attachments: [{ name: 'report.png', path: 'child-1/a.png', kind: 'image', size: 123 }],
            }),
            mkDispatch(2),
          ],
          onConfirm: () => {},
          onOpenChild: () => {},
        }))),
  );
  assert.ok(html.includes('2 个子代理'), html);
  assert.ok(html.includes('运行中'), html);
  assert.ok(html.includes('成果文件'), html);
  assert.ok(!html.includes('dispatch-popover'), '未悬停/未点击时浮层默认收起');
});

test('run_task 与 agent_dispatch 统一走 dispatch 块：实时不建重复工具行、附件回流挂卡、历史回放保留派发与附件', () => {
  const base = { blocks: [], streaming: null, busy: false, pending: null, todos: [], currentId: 'a1', operationError: null, context: null, historyReady: true };
  const att = { path: 'c1/a.png', name: 'shot.png', size: 100, mime: 'image/png', kind: 'image', caption: '截图' };
  let s = reduce(base, { type: 'toolCall', sessionId: 'a1', id: 'rt-1', name: 'run_task', arguments: '{"project_id":"p1","agent":"coder","task":"发图"}' });
  assert.equal(s.blocks.length, 0, 'run_task 的 toolCall 不建重复 tool 块');
  s = reduce(s, {
    type: 'dispatchStart', sessionId: 'a1', dispatchId: 'rt-1', childSessionId: 'c1',
    agentId: 'coder', agentName: '代码 Agent', agentColor: '#3b82f6', task: '发图', projectName: 'demo',
  });
  s = reduce(s, {
    type: 'dispatchEnd', sessionId: 'a1', dispatchId: 'rt-1', childSessionId: 'c1', result: '已发图', isError: false,
  });
  s = reduce(s, {
    type: 'toolResult', sessionId: 'a1', id: 'rt-1', name: 'run_task', content: '已发图', isError: false, attachments: [att],
  });
  assert.equal(s.blocks.length, 1);
  assert.equal(s.blocks[0].kind, 'dispatch');
  assert.equal(s.blocks[0].attachments?.length, 1);
  assert.equal(s.blocks[0].attachments?.[0].name, 'shot.png');

  const replayed = historyBlocks({
    sessionId: 'a1', busy: false, pending: null, todos: [],
    messages: [
      { role: 'user', content: '发图' },
      { role: 'assistant', content: '', tool_calls: [{ id: 'rt-1', function: { name: 'run_task', arguments: '{"project_id":"p1","agent":"coder","task":"发图"}' } }] },
      { role: 'tool', tool_call_id: 'rt-1', content: '已发图\n\n[子会话 id: c1 —— 本轮已完成]', attachments: [att] },
    ],
  });
  const d = replayed.find((b) => b.kind === 'dispatch');
  assert.ok(d, '历史回放中 run_task 应重建为 dispatch 块而非裸工具行');
  assert.equal(d.sessionId, 'c1');
  assert.equal(d.attachments?.length, 1);
});
