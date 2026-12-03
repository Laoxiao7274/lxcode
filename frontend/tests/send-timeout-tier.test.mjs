// chat.send / assistant.send 超时档与「结果未知」文案的钉子测试
//（2026-12「发过的消息回到输入框」误判修复）：
// ① send 类方法升入 30s heavy 档（与 chat.history 同档）——后端受理前的同步
//    ensureFullHistory 全量补载在大会话上是秒~几十秒级，10s 快判会把「结果未知」
//    误判成失败、把已送达的文本回填输入框诱导重复发送；
// ② 超时/断线失败的提示改为明确警告（明确错误应答保持既有文案）。
import test from 'node:test';
import assert from 'node:assert/strict';
import { WSAgent } from '../src/agent/ws/index.ts';
import { sendUnknownOutcomeMessage } from '../src/agent/ws/connection.ts';

class FakeSocket {
  static latest;
  readyState = 1; sent = []; onopen = null; onmessage = null; onclose = null; onerror = null;
  constructor(url) { this.url = url; FakeSocket.latest = this; }
  send(data) { this.sent.push(JSON.parse(data)); }
  close() { this.readyState = 3; this.onclose?.(); }
  receive(message) { this.onmessage?.({ data: JSON.stringify({ jsonrpc: '2.0', ...message }) }); }
  reply(result, error) { this.receive({ id: this.sent.at(-1).id, result, error }); }
}
function setup(t) {
  const original = globalThis.WebSocket;
  globalThis.WebSocket = FakeSocket;
  t.after(() => { globalThis.WebSocket = original; });
  const events = [], agent = new WSAgent('localhost:1234');
  const off = agent.subscribe((e) => events.push(e));
  t.after(off);
  return { agent, events, ws: FakeSocket.latest, off };
}
const flush = () => new Promise((resolve) => setImmediate(resolve));

test('chat.send 走 30s heavy 档：10s 不误判，30s 才超时且提示「结果未知」', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { agent, events } = setup(t);
  agent.send('s1', '你好');
  t.mock.timers.tick(10_000);
  await flush();
  assert.equal(
    events.some((e) => e.type === 'operationError'),
    false,
    '10s 档不应误判 chat.send 超时（后端可能在受理中）',
  );
  t.mock.timers.tick(20_000); // 累计 30s
  await flush();
  const err = events.find((e) => e.type === 'operationError');
  assert.ok(err, '30s 档超时应报 operationError');
  assert.match(err.message, /发送结果未知/);
  assert.match(err.message, /请求超时/);
  assert.match(err.message, /避免重复发送/);
});

test('assistant.send 同走 30s heavy 档与「结果未知」文案', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { agent, events } = setup(t);
  agent.assistant.send('asst-1', '你好');
  t.mock.timers.tick(10_000);
  await flush();
  assert.equal(
    events.some((e) => e.type === 'operationError'),
    false,
    '10s 档不应误判 assistant.send 超时',
  );
  t.mock.timers.tick(20_000);
  await flush();
  const err = events.find((e) => e.type === 'operationError');
  assert.ok(err);
  assert.match(err.message, /发送结果未知/);
});

test('对照：普通方法仍在 10s 档（放宽不外溢）', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { agent, events } = setup(t);
  // 普通方法超时只 reject promise（不自动发 operationError——那是各域 catch 的
  // 事），直接断言 10s 被 reject；catch 必须先挂（mock timer 在 tick 里同步 reject）。
  let roleErr = null;
  agent.setRole('default', 'model-a').catch((e) => { roleErr = e; });
  t.mock.timers.tick(10_000);
  await flush();
  assert.ok(roleErr, '普通方法 10s 应超时（放宽不外溢）');
  assert.equal(roleErr.message, '请求超时');
  assert.equal(events.some((e) => e.type === 'operationError'), false, '超时本身不发 operationError');
});

test('明确错误应答保持既有文案（不误报「结果未知」）', async (t) => {
  const { agent, ws, events } = setup(t);
  agent.send('s1', '你好');
  ws.reply(undefined, { code: -1, message: '会话不存在' });
  await flush();
  const err = events.find((e) => e.type === 'operationError');
  assert.equal(err.message, '发送失败: 会话不存在');
});

test('断线时挂起的 chat.send 提示「结果未知」（帧可能已送达）', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] }); // mock 重连 timer（不 tick，不拖测试进程）
  const { agent, ws, events } = setup(t);
  agent.send('s1', '你好');
  ws.close(); // onclose → rejectAllPending('后端连接已断开')
  await flush();
  const err = events.filter((e) => e.type === 'operationError').at(-1);
  assert.match(err.message, /发送结果未知/);
  assert.match(err.message, /后端连接已断开/);
});

// 纯函数钉子：判定收口在 connection.ts 的 sendUnknownOutcomeMessage（一处事实源）。
test('sendUnknownOutcomeMessage：未知结果才改写，明确错误返回 null', () => {
  assert.match(sendUnknownOutcomeMessage('chat.send', '请求超时'), /发送结果未知/);
  assert.match(sendUnknownOutcomeMessage('chat.send', '后端连接已断开'), /发送结果未知/);
  assert.match(sendUnknownOutcomeMessage('chat.send', '后端未连接'), /发送结果未知/);
  assert.match(sendUnknownOutcomeMessage('assistant.send', '请求超时'), /发送结果未知/);
  assert.equal(sendUnknownOutcomeMessage('chat.send', '会话不存在'), null, '明确错误应答保持既有文案');
  assert.equal(sendUnknownOutcomeMessage('chat.send', '会话忙，正在生成'), null, 'busy 拒收不进未知告警（另有入队通道）');
  assert.equal(sendUnknownOutcomeMessage('chat.history', '请求超时'), null, '非 send 方法不改写');
  assert.equal(sendUnknownOutcomeMessage('chat.send', '任意'), null, '非未知原因不改写');
});
