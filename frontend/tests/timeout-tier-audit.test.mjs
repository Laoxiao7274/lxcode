// 降级审计修复批二（2026-12）超时档钉子：四处漏档补齐——
// ① search.test 独立 65s 档（后端单渠道搜索上限 60s：bocha/brightdata/kagi/mistral
//    均为 60s，mistral 要等模型跑完一轮检索+生成）；
// ② model.catalog.list / model.discover 走 30s heavy 档（modelcatalog 的
//    fetchTimeout = 15s：目录拉取与端点探测共用一个 http.Client）；
// ③ catalog.mcp.add/update/remove 走 35s 独立档（后端 mcpSyncTimeout = 30s：
//    写库 + 同步 MCP 连接）。
// 手法同 send-timeout-tier.test.mjs（mock timers + FakeSocket）；这些方法的
// 超时 reject 由 UI 层消费（不发 operationError），直接断言 promise 的拒绝时点。
import test from 'node:test';
import assert from 'node:assert/strict';
import { WSAgent } from '../src/agent/ws/index.ts';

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
  const agent = new WSAgent('localhost:1234');
  const off = agent.subscribe(() => {});
  t.after(off);
  return agent;
}
const flush = () => new Promise((resolve) => setImmediate(resolve));

// 档位断言：到 atMs 时仍未拒绝 = 没有被更快的档误判。
async function notTimedOutAt(agent, p, t, atMs) {
  let err = null;
  p.catch((e) => { err = e; });
  t.mock.timers.tick(atMs);
  await flush();
  assert.equal(err, null, `应在 ${atMs}ms 前不超时`);
  return () => err;
}

test('search.test 走 65s 独立档：10s/30s/60s 均不误判，65s 才超时', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const agent = setup(t);
  let err = null;
  const p = agent.searchAdmin.testChannel('chan-1').catch((e) => { err = e; });
  await notTimedOutAt(agent, p, t, 10_000);
  t.mock.timers.tick(20_000); // 累计 30s
  await flush();
  assert.equal(err, null, '30s heavy 档不应误判 search.test');
  t.mock.timers.tick(30_000); // 累计 60s（最长渠道的上限）
  await flush();
  assert.equal(err, null, '60s（后端最长搜索上限）不应误判');
  t.mock.timers.tick(5_000); // 累计 65s
  await flush();
  assert.match(String(err), /请求超时/, '65s 档才超时');
});

test('model.catalog.list / model.discover 走 30s heavy 档', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const agent = setup(t);
  let errList = null, errDisc = null;
  const p1 = agent.modelAdmin.catalogProviders(false).catch((e) => { errList = e; });
  const p2 = agent.modelAdmin.discoverModels({ baseUrl: 'https://x', apiKey: 'k' }).catch((e) => { errDisc = e; });
  await notTimedOutAt(agent, Promise.all([p1, p2]), t, 10_000);
  t.mock.timers.tick(20_000); // 累计 30s
  await flush();
  assert.match(String(errList), /请求超时/, 'catalog.list 30s 档超时');
  assert.match(String(errDisc), /请求超时/, 'discover 30s 档超时');
});

test('catalog.mcp.add/update/remove 走 35s 独立档（不落 30s heavy）', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const agent = setup(t);
  let errAdd = null, errUpd = null, errRm = null;
  const p1 = agent.agentAdmin.addMcServer({ id: 's1' }).catch((e) => { errAdd = e; });
  const p2 = agent.agentAdmin.updateMcServer({ id: 's1' }).catch((e) => { errUpd = e; });
  const p3 = agent.agentAdmin.removeMcServer('s1').catch((e) => { errRm = e; });
  await notTimedOutAt(agent, Promise.all([p1, p2, p3]), t, 30_000);
  assert.equal(errAdd, null, '30s（后端 mcpSyncTimeout 上限）不应误判');
  assert.equal(errUpd, null, '30s 不应误判');
  assert.equal(errRm, null, '30s 不应误判');
  t.mock.timers.tick(5_000); // 累计 35s
  await flush();
  assert.match(String(errAdd), /请求超时/, 'mcp.add 35s 档超时');
  assert.match(String(errUpd), /请求超时/, 'mcp.update 35s 档超时');
  assert.match(String(errRm), /请求超时/, 'mcp.remove 35s 档超时');
});

test('对照：普通方法仍在 10s 档（新档位不外溢）', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const agent = setup(t);
  let err = null;
  agent.setRole('default', 'model-a').catch((e) => { err = e; });
  t.mock.timers.tick(10_000);
  await flush();
  assert.match(String(err), /请求超时/, '普通方法 10s 应超时（新档位不外溢）');
});
