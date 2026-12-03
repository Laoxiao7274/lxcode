// 自动压缩失败的用户感知（2026-12 修复批三 B）钉子：
//
//   ① 后端：非 forced 自动压缩失败借 compacted 通道带 failed 标记（此前只进日志，
//      用户唯一间接信号是占用指示器偏高）；无收益（ErrNothingToCompact）不发。
//   ② wire：CompactedParams.failed（omitempty）——golden 样本与 Go 测试钉住
//    （protocol-golden.test.mjs 的 compactedParamsFailed 是另一侧）。
//   ③ 前端：mapChatEvent 读 failed → reduceCompacted 渲染一次性提示条
//     （不画检查点卡、不刷新占用——历史未改动，改了就是在编）。
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { reduce } from '../src/shared/store.ts';
import { mapEvent } from '../src/agent/ws/events.ts';

const here = new URL('.', import.meta.url);
const read = (p) => readFileSync(new URL(p, here), 'utf8');

const goCompactionSrc = read('../../internal/agent/compaction.go');
const goEventsSrc = read('../../internal/agent/events.go');
const protoSrc = read('../../internal/protocol/chat.go');
const emitSrc = read('../../internal/server/emit.go');
const reduceSrc = read('../src/shared/reduce.ts');
const wsEventsSrc = read('../src/agent/ws/events.ts');
const tsEventsSrc = read('../src/shared/types/events.ts');

const base = reduce(undefined, { type: 'ready', server: 'x', version: '2', busy: false });

test('Go：非 forced 自动压缩失败发 Failed 通告（无收益不发——正常边界不是故障）', () => {
  assert.match(goCompactionSrc, /s\.emit\(CompactedEvent\{Failed: true, Reason: err\.Error\(\)\}\)/,
    '失败分支借 compacted 通道带失败标记');
  assert.match(goEventsSrc, /Failed bool/, 'CompactedEvent.Failed 字段');
  assert.match(protoSrc, /Failed bool `json:"failed,omitempty"`/, 'wire failed 键（omitempty）');
  assert.match(emitSrc, /Failed: e\.Failed/, 'emit 透传失败标记');
  // 无收益路径不升级为错误也不发通告：ErrNothingToCompact 分支保持原样
  assert.match(goCompactionSrc, /errors\.Is\(err, ErrNothingToCompact\)[\s\S]{0,400}compactEscalation|errors\.Is\(err, ErrNothingToCompact\)[\s\S]{0,400}return/,
    '无收益照旧静默（只进日志）');
});

test('wire：chat.compacted 带 failed → 前端事件映射（老后端/正常收尾缺席 = false）', () => {
  assert.match(tsEventsSrc, /failed\?: boolean/, '事件类型声明');
  assert.match(wsEventsSrc, /\.\.\.\(p\.failed === true \? \{ failed: true \} : \{\}\)/, '键在才写');
  const ev = mapEvent('chat.compacted', { session_id: 's1', failed: true, reason: '摘要失败（历史未改动）: 请求超时' });
  assert.equal(ev.failed, true);
  assert.equal(ev.reason, '摘要失败（历史未改动）: 请求超时');
  const normal = mapEvent('chat.compacted', { session_id: 's1', before: 8000, after: 2400, shadowed: 12, summary: '摘要' });
  assert.equal(normal.failed, undefined, '正常收尾不带 failed 键');
});

test('reduce：failed 通告渲染一次性提示条，不画检查点卡、不刷新占用', () => {
  const st = { ...base, context: { used: 90000 }, blocks: [] };
  const next = reduce(st, {
    type: 'compacted', sessionId: 's1', before: 0, after: 0, shadowed: 0, summary: '',
    failed: true, reason: '摘要失败（历史未改动）: 请求超时',
  });
  // 一次性提示（notice 块），不是 compacted 标记块
  assert.equal(next.blocks.length, 1);
  assert.equal(next.blocks[0].kind, 'notice');
  assert.match(next.blocks[0].text, /自动压缩失败/, '提示正文');
  assert.match(next.blocks[0].text, /上下文占用未释放/, '说明占用没有释放');
  assert.equal(next.context, st.context, '占用保持旧值（历史未改动——改了就是在编）');
});

test('reduce：failed 通告对子会话压缩归属进 dispatch 卡（与正常压缩同一条归属纪律）', () => {
  const st = { ...base, blocks: [{ kind: 'dispatch', uid: 1, id: 'd1', subBlocks: [], agentName: 'worker' }] };
  const next = reduce(st, {
    type: 'compacted', sessionId: 's1', before: 0, after: 0, shadowed: 0, summary: '',
    dispatchId: 'd1', failed: true, reason: '原因',
  });
  const card = next.blocks[0];
  assert.equal(card.kind, 'dispatch');
  assert.equal(card.subBlocks.length, 1, '提示条进卡内子时间线');
  assert.equal(card.subBlocks[0].kind, 'notice');
});

test('reduce：正常压缩（无 failed）行为不变——仍画检查点卡', () => {
  const st = { ...base, context: null, blocks: [] };
  const next = reduce(st, {
    type: 'compacted', sessionId: 's1', before: 8000, after: 2400, shadowed: 12,
    summary: '## 摘要', manual: false,
  });
  assert.equal(next.blocks.length, 1);
  assert.equal(next.blocks[0].kind, 'compacted');
  assert.match(reduceSrc, /if \(ev\.failed\)/, '失败分支的归约接缝');
});
